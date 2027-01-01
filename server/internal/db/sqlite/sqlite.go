// Package sqlite provides a SQLite implementation of the db.Service interface.
//
//nolint:revive // Methods implement db.Service interface
package sqlite

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/sqlitedialect"
	"github.com/uptrace/bun/migrate"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/migrationguard"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/db/sloghook"
	"github.com/fclairamb/solidping/server/internal/db/sqlbase"
	"github.com/fclairamb/solidping/server/internal/db/sqlitedriver"
	"github.com/fclairamb/solidping/server/internal/prommetrics"
)

// backendLabel is the value used for the "backend" label on
// SQLite-flavored Prometheus metrics.
const backendLabel = "sqlite"

//go:embed migrations/*.sql
var migrationsFS embed.FS

// errNoSQLiteDriver signals a build with neither SQLite driver linked: cgo off
// on a platform modernc.org/sqlite does not support. Every other backend still
// works, so this is an open-time error naming the fix rather than a link
// failure.
var errNoSQLiteDriver = errors.New(
	"this build links no SQLite driver (cgo is off and modernc.org/sqlite does not support this platform) — " +
		"rebuild with CGO_ENABLED=1 -tags cgosqlite, or use the postgres backend")

// errForeignKeysNotEnabled signals that a freshly opened SQLite connection is
// not enforcing foreign keys, which would let a hard delete leave orphaned
// results rows and permanently halt aggregation (spec 2026-07-12-01 §4).
var errForeignKeysNotEnabled = errors.New("sqlite foreign key enforcement is not active on a fresh connection")

// Config holds SQLite configuration.
type Config struct {
	// DataDir is the directory where the database file will be stored
	DataDir string

	// InMemory creates an in-memory database (for testing)
	InMemory bool

	// LogSQL enables SQL query logging using slog
	LogSQL bool

	// RunMode determines the database filename suffix (e.g., "test" -> "solidping-test.db")
	RunMode string

	// Reset deletes the database file before creating (only for test/demo run modes)
	Reset bool

	// GuardMode controls the migration guard's behavior on a checksum
	// mismatch: migrationguard.ModeStrict (default, fails boot) or
	// migrationguard.ModeWarn (logs and continues). The zero value behaves as
	// ModeStrict.
	GuardMode migrationguard.Mode

	// SlowQueryThreshold logs a successful query at WARN once it takes at
	// least this long (see internal/db/sloghook). 0 disables slow-query
	// logging.
	SlowQueryThreshold time.Duration

	// QueryHooks are extra query hooks installed with the logging one, when
	// the connection is opened: adding one later to the live *bun.DB races
	// with the queries in flight (issue #1188). Tests only.
	QueryHooks []bun.QueryHook
}

// Service implements db.Service for SQLite.
type Service struct {
	*sqlbase.Store

	db        *bun.DB
	dataDir   string
	inMemory  bool
	guardMode migrationguard.Mode

	// dbPath is the database file (empty for in-memory and for the temporary
	// first-boot database); migrations overrides the embedded files in tests.
	dbPath     string
	migrations fs.FS

	// compactFailpoint, when non-nil, is invoked inside CompactResults after the
	// rollup upsert and before the source delete. It exists only so same-package
	// tests can prove the transaction rolls the upsert back when a later step
	// fails; production never sets it.
	compactFailpoint func(context.Context) error
}

// Compile-time assertion that Service implements db.Service.
var _ db.Service = (*Service)(nil)

const dataDirPerm = 0o750

// slowVacuum is the startup VACUUM duration past which its completion is worth
// an INFO line. A fast one (every small or fresh database) is DEBUG.
const slowVacuum = time.Second

// vacuumLogLevel is the level of the "SQLite vacuum complete" line.
func vacuumLogLevel(duration time.Duration) slog.Level {
	if duration >= slowVacuum {
		return slog.LevelInfo
	}

	return slog.LevelDebug
}

// DatabaseFilename is the SQLite file name inside the data directory for a run
// mode: solidping.db, or solidping-<runMode>.db when a run mode is set.
func DatabaseFilename(runMode string) string {
	if runMode != "" {
		return fmt.Sprintf("solidping-%s.db", runMode)
	}

	return "solidping.db"
}

// resolveDatabasePath determines the database path and handles reset if needed.
func resolveDatabasePath(cfg *Config) (string, error) {
	if cfg.InMemory {
		return ":memory:", nil
	}

	if err := os.MkdirAll(cfg.DataDir, dataDirPerm); err != nil {
		return "", fmt.Errorf("failed to create data directory: %w", err)
	}

	dbPath := filepath.Join(cfg.DataDir, DatabaseFilename(cfg.RunMode))

	if err := checkDataDirWritable(cfg.DataDir, dbPath); err != nil {
		return "", err
	}

	// Reset database if requested and in test/demo mode
	if cfg.Reset && (cfg.RunMode == "test" || cfg.RunMode == "demo") {
		if err := resetSQLiteDatabase(dbPath); err != nil {
			return "", fmt.Errorf("failed to reset database: %w", err)
		}
	}

	return dbPath, nil
}

// New creates a new SQLite service.
//
// A database that does not exist yet is built under a temporary name
// (solidping.db.init), fully migrated, and only then renamed to its real name:
// a process stopped during the first start leaves no half-migrated solidping.db
// behind (spec 2026-10-13-01).
//
//nolint:gocritic // hugeParam: by value for its 500+ callers; copied once per database.
func New(ctx context.Context, cfg Config) (*Service, error) {
	return newService(ctx, &cfg, nil)
}

// newService is New with an optional override of the migration files, which
// same-package tests use to run failing migrations. Files live under a
// "migrations/" directory, like the embedded FS. nil means the embedded set.
func newService(ctx context.Context, cfg *Config, migrations fs.FS) (*Service, error) {
	dbPath, err := resolveDatabasePath(cfg)
	if err != nil {
		return nil, err
	}

	if !cfg.InMemory {
		// A leftover can only come from an interrupted first boot.
		removeInitFiles(ctx, dbPath)

		if _, statErr := os.Stat(dbPath); errors.Is(statErr, os.ErrNotExist) {
			if bootErr := bootstrapDatabase(ctx, cfg, dbPath, migrations); bootErr != nil {
				return nil, bootErr
			}
		}
	}

	bunDB, err := openPool(ctx, cfg, dbPath, !cfg.InMemory)
	if err != nil {
		return nil, err
	}

	// Expose connection-pool stats via /metrics. Cheap — the collector
	// only calls sql.DB.Stats() at scrape time. Idempotent per backend
	// label, so a test re-opening the DB after a reset is safe.
	prommetrics.RegisterDB(bunDB.DB, backendLabel)

	svc := &Service{
		Store:      sqlbase.New(bunDB),
		db:         bunDB,
		dataDir:    cfg.DataDir,
		inMemory:   cfg.InMemory,
		guardMode:  cfg.GuardMode,
		migrations: migrations,
	}
	if !cfg.InMemory {
		svc.dbPath = dbPath
	}

	return svc, nil
}

// openPool opens the connection pool on dbPath: DSN parameters, single-writer
// pool, foreign-key check, optional startup VACUUM, query hook.
func openPool(ctx context.Context, cfg *Config, dbPath string, vacuum bool) (*bun.DB, error) {
	// Build connection string with SQLite parameters. Foreign keys go into the
	// DSN so EVERY connection — including ones database/sql re-opens after an
	// error — enforces them; a per-pool one-shot PRAGMA is silently skipped by
	// such recycled connections and let hard deletes orphan results rows (spec
	// 2026-07-12-01 §4). The :memory: DSN carries no query string, so the
	// one-shot PRAGMA below is its (single-connection) belt-and-braces.
	connStr := dbPath
	if !cfg.InMemory {
		// Only add parameters for file-based databases (not :memory:)
		connStr = fmt.Sprintf("file:%s?cache=shared&mode=rwc&_journal_mode=WAL&_busy_timeout=30000&%s",
			dbPath, foreignKeysDSNParam())
	}

	if sqlitedriver.Name == "" {
		return nil, errNoSQLiteDriver
	}

	sqldb, err := sql.Open(sqlitedriver.Name, connStr)
	if err != nil {
		return nil, fmt.Errorf("failed to open sqlite database: %w", err)
	}

	// Configure connection pool for SQLite's single-writer model
	sqldb.SetMaxOpenConns(1)    // SQLite performs better with a single writer
	sqldb.SetMaxIdleConns(1)    // Keep one connection alive
	sqldb.SetConnMaxLifetime(0) // No connection expiration

	// Enable foreign keys (belt-and-braces; the DSN param above is the
	// connection-safe enforcement for file-based databases).
	if _, err := sqldb.ExecContext(ctx, "PRAGMA foreign_keys = ON"); err != nil {
		_ = sqldb.Close()

		return nil, fmt.Errorf("failed to enable foreign keys: %w", err)
	}

	// Fail fast if foreign keys are not actually being enforced.
	if err := verifyForeignKeysEnabled(ctx, sqldb, cfg.InMemory); err != nil {
		_ = sqldb.Close()

		return nil, err
	}

	// Vacuum to reclaim unused space on startup
	if vacuum {
		slog.DebugContext(ctx, "Vacuuming SQLite database...")
		vacuumStart := time.Now()

		if _, err := sqldb.ExecContext(ctx, "VACUUM"); err != nil {
			slog.WarnContext(ctx, "Failed to vacuum SQLite database", "error", err)
		} else {
			vacuumDuration := time.Since(vacuumStart)
			slog.Log(ctx, vacuumLogLevel(vacuumDuration), "SQLite vacuum complete", "duration", vacuumDuration)
		}
	}

	bunDB := bun.NewDB(sqldb, sqlitedialect.New())

	// Query hook is always installed: it emits Prometheus histograms
	// (solidping_db_query_duration_seconds) regardless of cfg.LogSQL.
	// Verbose slog logging stays opt-in to avoid leaking secrets.
	bunDB.AddQueryHook(sloghook.New(cfg.LogSQL, backendLabel, cfg.SlowQueryThreshold))

	for _, hook := range cfg.QueryHooks {
		bunDB.AddQueryHook(hook)
	}

	return bunDB, nil
}

// foreignKeysDSNParam returns the connection-string parameter that turns on
// foreign-key enforcement for the SQLite driver this build linked. The choice
// lives in internal/db/sqlitedriver, which links exactly one driver rather than
// both.
func foreignKeysDSNParam() string {
	return sqlitedriver.ForeignKeysDSNParam()
}

// verifyForeignKeysEnabled reads PRAGMA foreign_keys back and fails fast if
// enforcement is off — the exact silent state that let hard deletes orphan
// results rows and halt aggregation (spec 2026-07-12-01 §4).
//
// For a file-based database it first drops idle connections so the read lands
// on a genuinely fresh connection, exercising the DSN-level enforcement rather
// than the one-shot PRAGMA the pool's current connection already ran — a
// malformed DSN param is caught here. For :memory: the read stays on the
// existing connection: each :memory: connection is a separate database, so
// dropping it would both destroy the schema and (there being no DSN param for
// :memory:) read back a fresh connection with foreign keys off.
func verifyForeignKeysEnabled(ctx context.Context, sqldb *sql.DB, inMemory bool) error {
	if !inMemory {
		sqldb.SetMaxIdleConns(0)
		defer sqldb.SetMaxIdleConns(1)
	}

	var enabled int
	if err := sqldb.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&enabled); err != nil {
		return fmt.Errorf("failed to read foreign_keys pragma: %w", err)
	}

	if enabled != 1 {
		return fmt.Errorf("%w (PRAGMA foreign_keys=%d)", errForeignKeysNotEnabled, enabled)
	}

	return nil
}

// resetSQLiteDatabase removes the database file and its WAL/SHM files to reset the database.
func resetSQLiteDatabase(dbPath string) error {
	// Remove the main database file and WAL/SHM files
	filesToRemove := []string{
		dbPath,
		dbPath + "-wal",
		dbPath + "-shm",
	}

	for _, file := range filesToRemove {
		if _, err := os.Stat(file); err == nil {
			slog.Info("Resetting database: removing file", "file", file)
			if err := os.Remove(file); err != nil {
				return fmt.Errorf("failed to remove %s: %w", file, err)
			}
		}
	}

	slog.Info("Database reset complete", "path", dbPath)

	return nil
}

// Initialize sets up the database schema using migrations.
//
// The integrity guard runs twice on purpose: once BEFORE migrating, to verify
// (and, on a database that predates the guard, to backfill) the checksums of
// what is already applied, and once after, to record what this boot just
// applied. Verifying first is what turns a rewritten-after-apply migration into
// a loud startup failure instead of a database that silently lacks the DDL
// (spec 2026-08-18-02).
func (s *Service) Initialize(ctx context.Context) error {
	if !s.inMemory {
		return s.migrate(ctx)
	}

	return s.initializeInMemory(ctx)
}

// migrate runs the migrations (guarded by the checksum guard) and the data
// steps that must follow them. It is the whole of Initialize for a file
// database; an in-memory one may be restored from memTemplate instead.
func (s *Service) migrate(ctx context.Context) error {
	migrations := migrate.NewMigrations()
	if err := migrations.Discover(s.migrationFS()); err != nil {
		return fmt.Errorf("failed to discover migrations: %w", err)
	}

	guard, err := newMigrationGuard(s.db, s.migrationFS())
	if err != nil {
		return err
	}

	// Mark a migration applied only once it succeeded: with bun's default (mark
	// first, then run) a migration that fails or is interrupted half way stays
	// recorded and is skipped forever (spec 2026-10-13-01).
	migrator := migrate.NewMigrator(s.db, migrations, migrate.WithMarkAppliedOnSuccess(true))
	if initErr := migrator.Init(ctx); initErr != nil {
		return fmt.Errorf("failed to init migrator: %w", initErr)
	}

	mismatches, err := guard.Reconcile(ctx, s.guardMode)
	if err != nil {
		return err
	}

	if applyErr := s.guardMode.Apply(mismatches); applyErr != nil {
		return applyErr
	}

	migrationguard.LogMismatches(ctx, mismatches)

	backupPath := s.backupBeforeMigrating(ctx, migrator)

	if _, migrateErr := migrator.Migrate(ctx); migrateErr != nil {
		if backupPath != "" {
			return fmt.Errorf("failed to run migrations (database backed up to %s before this upgrade): %w",
				backupPath, migrateErr)
		}

		return fmt.Errorf("failed to run migrations: %w", migrateErr)
	}

	if dataErr := db.RunMigrationDataSteps(ctx, s.db); dataErr != nil {
		return dataErr
	}

	mismatches, err = guard.Reconcile(ctx, s.guardMode)
	if err != nil {
		return err
	}

	if applyErr := s.guardMode.Apply(mismatches); applyErr != nil {
		return applyErr
	}

	return nil
}

// RepairMigrationChecksums re-records checksums for every applied migration
// this binary ships — inserting a missing row or updating a drifted one to
// the current file checksum — without running any migration. Used by the
// `solidping migrate repair` CLI command; see internal/db/migrationguard.
func (s *Service) RepairMigrationChecksums(ctx context.Context) ([]migrationguard.RepairResult, error) {
	guard, err := newMigrationGuard(s.db, s.migrationFS())
	if err != nil {
		return nil, err
	}

	return guard.Repair(ctx)
}

// newMigrationGuard builds the checksum guard over the embedded SQL migrations.
func newMigrationGuard(db *bun.DB, fsys fs.FS) (*migrationguard.Guard, error) {
	expected, err := migrationguard.Checksums(fsys, "migrations")
	if err != nil {
		return nil, fmt.Errorf("failed to checksum migrations: %w", err)
	}

	return migrationguard.New(db, expected).WithSuperseded(supersededMigrations()...), nil
}

// supersededMigrations lists released migration files that were edited after
// they shipped. v0.38.4 carried a 027 with the 028 sections appended to it.
func supersededMigrations() []migrationguard.Superseded {
	return []migrationguard.Superseded{
		{Name: "027", Checksum: "aaca5b1dcc1e940e27a34471f37d49c2c001e25296e26cfdbeca0f5902aa3b9e", Covers: []string{"028"}},
	}
}

// migrationFS returns the migration files: the embedded ones, or a test override.
func (s *Service) migrationFS() fs.FS {
	if s.migrations != nil {
		return s.migrations
	}

	return migrationsFS
}

// Close closes the database connection.
func (s *Service) Close() error {
	return s.db.Close()
}

func (s *Service) UpdateUser(ctx context.Context, uid string, update *models.UserUpdate) error {
	query := s.db.NewUpdate().
		Model((*models.User)(nil)).
		Where("uid = ?", uid).
		Where("deleted_at IS NULL").
		Set("updated_at = ?", time.Now())

	if update.Email != nil {
		query = query.Set("email = ?", *update.Email)
	}

	if update.Name != nil {
		query = query.Set("name = ?", *update.Name)
	}

	if update.AvatarURL != nil {
		query = query.Set("avatar_url = ?", *update.AvatarURL)
	}

	if update.PasswordHash != nil {
		query = query.Set("password_hash = ?", *update.PasswordHash)
	}

	if update.ClearEmailVerifiedAt {
		query = query.Set("email_verified_at = NULL")
	} else if update.EmailVerifiedAt != nil {
		query = query.Set("email_verified_at = ?", *update.EmailVerifiedAt)
	}

	if update.SuperAdmin != nil {
		query = query.Set("super_admin = ?", *update.SuperAdmin)
	}

	query = sqlbase.SetUsername(query, update)
	query = sqlbase.SetSuperAdminSource(query, update)

	if update.TOTPSecret != nil {
		query = query.Set("totp_secret = ?", *update.TOTPSecret)
	}

	if update.TOTPEnabled != nil {
		query = query.Set("totp_enabled = ?", *update.TOTPEnabled)
	}

	if update.MustChangePassword != nil {
		query = query.Set("must_change_password = ?", *update.MustChangePassword)
	}

	if update.Demo != nil {
		query = query.Set("demo = ?", *update.Demo)
	}

	query, err := setUserJSONColumns(query, update)
	if err != nil {
		return err
	}

	if update.LastActiveAt != nil {
		query = query.Set("last_active_at = ?", *update.LastActiveAt)
	}

	_, err = query.Exec(ctx)

	return err
}

// setUserJSONColumns adds the JSON-column assignments of a user update.
func setUserJSONColumns(query *bun.UpdateQuery, update *models.UserUpdate) (*bun.UpdateQuery, error) {
	if update.TOTPRecoveryCodes != nil {
		codesJSON, err := json.Marshal(*update.TOTPRecoveryCodes)
		if err != nil {
			return nil, fmt.Errorf("failed to marshal recovery codes: %w", err)
		}

		query = query.Set("totp_recovery_codes = ?", string(codesJSON))
	}

	if update.Preferences == nil {
		return query, nil
	}

	if update.Preferences.IsEmpty() {
		return query.Set("preferences = NULL"), nil
	}

	prefsJSON, err := json.Marshal(update.Preferences)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal preferences: %w", err)
	}

	return query.Set("preferences = ?", string(prefsJSON)), nil
}

func (s *Service) GetOrganizationMember(ctx context.Context, uid string) (*models.OrganizationMember, error) {
	member := new(models.OrganizationMember)

	err := s.db.NewSelect().
		Model(member).
		Where("uid = ?", uid).
		Where("deleted_at IS NULL").
		Scan(ctx)
	if err != nil {
		return nil, err
	}

	return member, nil
}

func (s *Service) DeleteOrganizationMember(ctx context.Context, uid string) error {
	_, err := s.RemoveOrganizationMember(ctx, uid)

	return err
}

// RemoveOrganizationMember soft-deletes a membership together with the user's
// contacts and notification routes in that org, in one transaction.
func (s *Service) RemoveOrganizationMember(ctx context.Context, uid string) (int, error) {
	removed := 0
	now := time.Now()

	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		// One statement, no separate read: RETURNING hands back whose
		// membership it was.
		member := new(models.OrganizationMember)
		if err := tx.NewUpdate().
			Model(member).
			Where("uid = ?", uid).
			Set("deleted_at = ?", now).
			Returning("user_uid, organization_uid").
			Scan(ctx); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}

			return fmt.Errorf("soft-delete membership: %w", err)
		}

		if _, err := tx.NewDelete().
			Model((*models.UserNotificationRoute)(nil)).
			Where("user_uid = ?", member.UserUID).
			Where("org_uid = ?", member.OrganizationUID).
			Exec(ctx); err != nil {
			return fmt.Errorf("delete notification routes: %w", err)
		}

		res, err := tx.NewUpdate().
			Model((*models.UserContact)(nil)).
			Where("user_uid = ?", member.UserUID).
			Where("organization_uid = ?", member.OrganizationUID).
			Where("deleted_at IS NULL").
			Set("deleted_at = ?", now).
			Set("updated_at = ?", now).
			Exec(ctx)
		if err != nil {
			return fmt.Errorf("soft-delete contacts: %w", err)
		}

		if n, rowsErr := res.RowsAffected(); rowsErr == nil {
			removed = int(n)
		}

		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("remove organization member: %w", err)
	}

	return removed, nil
}

// GetCheckByEmailToken looks up an email check by its random token. Tokens
// are server-minted, 24 random bytes (48 hex chars), and unique among live
// email checks (idx_checks_email_token_unique), so org scoping is unnecessary.
// Two matches can only mean corruption: ErrDuplicateEmailToken, never a pick
// of whichever row comes first (spec 2026-11-14-01).
func (s *Service) GetCheckByEmailToken(ctx context.Context, token string) (*models.Check, error) {
	var found []*models.Check

	if err := s.db.NewSelect().
		Model(&found).
		// A deleted org keeps its checks live (DeleteOrganization only
		// soft-deletes the org row), so its tokens must read as unknown here
		// or inbound mail keeps writing results into it (spec 2026-11-15-03).
		Join("JOIN organizations AS o ON o.uid = ?TableAlias.organization_uid").
		Where("?TableAlias.type = ?", string(checkerdef.CheckTypeEmail)).
		Where("?TableAlias.deleted_at IS NULL").
		Where("o.deleted_at IS NULL").
		Where("json_extract(?TableAlias.config, '$.token') = ?", token).
		Limit(2).
		Scan(ctx); err != nil {
		return nil, err
	}

	switch len(found) {
	case 0:
		return nil, sql.ErrNoRows
	case 1:
		return found[0], nil
	default:
		return nil, db.ErrDuplicateEmailToken
	}
}

// ListChecksByTunnelCheckUID returns the org's non-deleted checks whose config
// references the given SSH check as their tunnel. Mirrors the Postgres JSONB
// query with SQLite's json_extract.
func (s *Service) ListChecksByTunnelCheckUID(
	ctx context.Context, orgUID, tunnelCheckUID string,
) ([]*models.Check, error) {
	var checks []*models.Check

	if err := s.db.NewSelect().
		Model(&checks).
		Where("organization_uid = ?", orgUID).
		Where("deleted_at IS NULL").
		Where("json_extract(config, ?) = ?", "$."+checkerdef.TunnelCheckUIDConfigKey, tunnelCheckUID).
		Order("slug ASC").
		Scan(ctx); err != nil {
		return nil, err
	}

	return checks, nil
}

// ListChecksByConnectionUID returns the org's non-deleted checks of checkType
// whose config names the given integration as their connectionUid.
func (s *Service) ListChecksByConnectionUID(
	ctx context.Context, orgUID, checkType, connectionUID string,
) ([]*models.Check, error) {
	var checks []*models.Check

	if err := s.db.NewSelect().
		Model(&checks).
		Where("organization_uid = ?", orgUID).
		Where("type = ?", checkType).
		Where("deleted_at IS NULL").
		Where("json_extract(config, '$.connectionUid') = ?", connectionUID).
		Order("slug ASC").
		Scan(ctx); err != nil {
		return nil, err
	}

	return checks, nil
}

// ListChecksByBrokerCheckUID returns the org's non-deleted checks whose config
// references the given broker check (spec 2026-12-13-07).
func (s *Service) ListChecksByBrokerCheckUID(
	ctx context.Context, orgUID, brokerCheckUID string,
) ([]*models.Check, error) {
	var checks []*models.Check

	if err := s.db.NewSelect().
		Model(&checks).
		Where("organization_uid = ?", orgUID).
		Where("deleted_at IS NULL").
		Where("json_extract(config, ?) = ?", "$."+checkerdef.BrokerCheckUIDConfigKey, brokerCheckUID).
		Order("slug ASC").
		Scan(ctx); err != nil {
		return nil, err
	}

	return checks, nil
}

// targetHostSortKeyExpr is the effective ordering key for sort=targetHost: the
// check's config `host`, else `url`, else `target` (as raw text — NOT the
// hostname-parsed value the response's targetHost field carries, since
// portably parsing a hostname out of a URL in SQL is impractical across both
// backends), or a sentinel that sorts strictly last for checks with none of
// those fields. A same-host prefix (the common case: same scheme, same host,
// differing path) still sorts contiguously, which is all this ordering needs
// to do — clients bucket by the exact `targetHost` field from each response,
// not by this key. Kept byte-identical in spirit to the postgres twin
// (differs only in the json_extract vs JSONB accessor) for the same reason as
// GroupSortKeyExpr.
const targetHostSortKeyExpr = `COALESCE(` +
	`NULLIF(json_extract(config, '$.host'), ''), ` +
	`NULLIF(json_extract(config, '$.url'), ''), ` +
	`NULLIF(json_extract(config, '$.target'), ''), ` +
	"'￿￿￿￿￿￿￿￿￿￿')"

// attentionNameKeyExpr is the second sort=attention key (the first one is
// sqlbase.AttentionBucketExpr): the row label compared without case. Kept in step
// with the postgres one, which adds COLLATE "C" so both stores compare it bytewise.
const attentionNameKeyExpr = `LOWER(COALESCE(NULLIF(name, ''), slug, ''))`

func attentionSortExprs() db.AttentionSortExprs {
	return db.AttentionSortExprs{Bucket: sqlbase.AttentionBucketExpr, NameKey: attentionNameKeyExpr}
}

// applyChecksCursor adds the keyset cursor predicate to the ListChecks row
// query. sort=group uses a composite (group key, created_at, uid) tuple;
// sort=targetHost uses a composite (target host key, name, uid) tuple; the
// default ordering keeps the two-part (created_at, uid) cursor.
func applyChecksCursor(query *bun.SelectQuery, filter *models.ListChecksFilter) *bun.SelectQuery {
	if filter.SortByAttention {
		return db.ApplyAttentionCursor(query, filter, attentionSortExprs())
	}

	if filter.SortByGroup {
		if filter.CursorGroupSortKey == nil || filter.CursorCreatedAt == nil || filter.CursorUID == nil {
			return query
		}

		return query.Where(
			"("+sqlbase.GroupSortKeyExpr+" > ?"+
				" OR ("+sqlbase.GroupSortKeyExpr+" = ? AND created_at < ?)"+
				" OR ("+sqlbase.GroupSortKeyExpr+" = ? AND created_at = ? AND uid < ?))",
			*filter.CursorGroupSortKey,
			*filter.CursorGroupSortKey, *filter.CursorCreatedAt,
			*filter.CursorGroupSortKey, *filter.CursorCreatedAt, *filter.CursorUID,
		)
	}

	if filter.SortByTargetHost {
		if filter.CursorTargetHostKey == nil || filter.CursorTargetHostName == nil || filter.CursorUID == nil {
			return query
		}

		return query.Where(
			"("+targetHostSortKeyExpr+" > ?"+
				" OR ("+targetHostSortKeyExpr+" = ? AND COALESCE(name, '') > ?)"+
				" OR ("+targetHostSortKeyExpr+" = ? AND COALESCE(name, '') = ? AND uid > ?))",
			*filter.CursorTargetHostKey,
			*filter.CursorTargetHostKey, *filter.CursorTargetHostName,
			*filter.CursorTargetHostKey, *filter.CursorTargetHostName, *filter.CursorUID,
		)
	}

	if filter.CursorCreatedAt != nil && filter.CursorUID != nil {
		return query.Where(
			"(created_at < ? OR (created_at = ? AND uid < ?))",
			*filter.CursorCreatedAt, *filter.CursorCreatedAt, *filter.CursorUID,
		)
	}

	return query
}

// applyChecksOrdering applies the row ordering. sort=group loads in display
// order (group sort_order asc, ungrouped last via the COALESCE sentinel, then
// created_at DESC / uid DESC within a bucket) and selects the effective key so
// the service can encode it into the composite cursor. sort=targetHost loads
// targetHost ascending (checks with none of host/url/target last via the
// COALESCE sentinel), then name ascending, then uid ascending as the final
// tiebreaker. Default is unchanged.
func applyChecksOrdering(query *bun.SelectQuery, filter *models.ListChecksFilter) *bun.SelectQuery {
	if filter != nil && filter.SortByAttention {
		return db.ApplyAttentionOrdering(query, attentionSortExprs())
	}

	if filter != nil && filter.SortByGroup {
		return query.
			ColumnExpr("*").
			ColumnExpr(sqlbase.GroupSortKeyExpr+" AS group_sort_key").
			OrderExpr(sqlbase.GroupSortKeyExpr+" ASC").
			Order("created_at DESC", "uid DESC")
	}

	if filter != nil && filter.SortByTargetHost {
		return query.
			ColumnExpr("*").
			ColumnExpr(targetHostSortKeyExpr + " AS target_host_sort_key").
			OrderExpr(targetHostSortKeyExpr + " ASC").
			OrderExpr("COALESCE(name, '') ASC").
			Order("uid ASC")
	}

	return query.Order("created_at DESC", "uid DESC")
}

func (s *Service) ListChecks(
	ctx context.Context, orgUID string, filter *models.ListChecksFilter,
) ([]*models.Check, int64, error) {
	var checks []*models.Check

	query := s.db.NewSelect().
		Model(&checks).
		Where("organization_uid = ?", orgUID).
		Where("deleted_at IS NULL")

	countQuery := s.db.NewSelect().
		Model((*models.Check)(nil)).
		Where("organization_uid = ?", orgUID).
		Where("deleted_at IS NULL")

	if filter != nil {
		query = sqlbase.ApplyChecksFilter(query, orgUID, filter)
		countQuery = sqlbase.ApplyChecksFilter(countQuery, orgUID, filter)

		// Apply cursor (keyset) — composite for sort=group, two-part otherwise.
		query = applyChecksCursor(query, filter)

		// Apply limit
		if filter.Limit > 0 {
			query = query.Limit(filter.Limit + 1)
		}
	}

	query = applyChecksOrdering(query, filter)

	total, err := countQuery.Count(ctx)
	if err != nil {
		return nil, 0, err
	}

	err = query.Scan(ctx)

	return checks, int64(total), err
}

// UpdateCheck applies a partial update. A write touching the definition runs
// in a transaction that also records the check's version history (spec
// 2026-10-03-06); runtime- and secret-only writes skip it.
func (s *Service) UpdateCheck(ctx context.Context, uid string, update *models.CheckUpdate) error {
	if !db.CheckDefinitionTouched(update) {
		return s.updateCheck(ctx, s.db, uid, update)
	}

	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := db.EnsureCheckVersionBaseline(ctx, tx, uid); err != nil {
			return err
		}

		// A renamed template takes the checks made from it along, in the
		// same transaction (spec 2026-12-17-30).
		if update.Slug != nil {
			if err := db.FollowTemplateRename(ctx, tx, uid, *update.Slug); err != nil {
				return err
			}
		}

		if err := s.updateCheck(ctx, tx, uid, update); err != nil {
			return err
		}

		_, err := db.RecordCheckVersion(ctx, tx, uid)

		return err
	})
}

//nolint:cyclop,gocognit // long but flat: one branch per optional column
func (s *Service) updateCheck( //nolint:funlen // PATCH builder spans many optional fields
	ctx context.Context, idb bun.IDB, uid string, update *models.CheckUpdate,
) error {
	query := idb.NewUpdate().
		Model((*models.Check)(nil)).
		Where("uid = ?", uid).
		Where("deleted_at IS NULL").
		Set("updated_at = ?", time.Now())

	if update.CheckGroupUID != nil {
		if *update.CheckGroupUID == "" {
			query = query.Set("check_group_uid = NULL")
		} else {
			query = query.Set("check_group_uid = ?", *update.CheckGroupUID)
		}
	}

	if update.Name != nil {
		query = query.Set("name = ?", *update.Name)
	}

	if update.Slug != nil {
		query = query.Set("slug = ?", *update.Slug)
	}

	if update.Description != nil {
		query = query.Set("description = ?", *update.Description)
	}

	if update.Type != nil {
		query = query.Set("type = ?", *update.Type)
	}

	if update.Config != nil {
		query = query.Set("config = ?", *update.Config)
	}

	if update.ConfigPrivate != nil {
		query = query.Set("config_private = ?", *update.ConfigPrivate)
	} else if update.ClearConfigPrivate {
		query = query.Set("config_private = NULL")
	}

	if update.ConfigPrivateKeys != nil {
		query = query.Set("config_private_keys = ?", *update.ConfigPrivateKeys)
	} else if update.ClearConfigPrivate {
		query = query.Set("config_private_keys = NULL")
	}

	if update.ConfigSealed != nil {
		query = query.Set("config_sealed = ?", *update.ConfigSealed)
	} else if update.ClearConfigSealed {
		query = query.Set("config_sealed = NULL")
	}

	if update.Enabled != nil {
		query = sqlbase.SetCheckEnabled(query, *update.Enabled)
	}

	if update.Internal != nil {
		query = query.Set("internal = ?", *update.Internal)
	}

	if update.Period != nil {
		query = query.Set("period = ?", *update.Period)
	}

	if update.Regions != nil {
		regionsJSON, jsonErr := json.Marshal(*update.Regions)
		if jsonErr != nil {
			return fmt.Errorf("failed to marshal regions: %w", jsonErr)
		}
		query = query.Set("regions = ?", string(regionsJSON))
	}

	if update.Placement != nil {
		query = query.Set("placement = ?", *update.Placement)
	}

	switch {
	case update.ClearRegionCount:
		query = query.Set("region_count = NULL")
	case update.RegionCount != nil:
		query = query.Set("region_count = ?", *update.RegionCount)
	}

	switch {
	case update.ClearRegionPool:
		query = query.Set("region_pool = NULL")
	case update.RegionPool != nil:
		poolJSON, jsonErr := json.Marshal(*update.RegionPool)
		if jsonErr != nil {
			return fmt.Errorf("failed to marshal region pool: %w", jsonErr)
		}

		query = query.Set("region_pool = ?", string(poolJSON))
	}

	// Multi-region quorum (spec 2026-09-25-10).
	switch {
	case update.ClearSampleState:
		query = query.Set("sample_state = NULL")
	case update.SampleState != nil:
		query = query.Set("sample_state = ?", *update.SampleState)
	}

	switch {
	case update.ClearFailQuorum:
		query = query.Set("fail_quorum = NULL")
	case update.FailQuorum != nil:
		query = query.Set("fail_quorum = ?", *update.FailQuorum)
	}

	switch {
	case update.ClearAgentUID:
		query = query.Set("agent_uid = NULL")
	case update.AgentUID != nil:
		query = query.Set("agent_uid = ?", *update.AgentUID)
	}

	switch {
	case update.ClearRegionSpread:
		query = query.Set("region_spread = NULL")
	case update.RegionSpread != nil:
		query = query.Set("region_spread = ?", *update.RegionSpread)
	}

	if update.ClearTracerouteOnFailure {
		query = query.Set("traceroute_on_failure = NULL")
	} else if update.TracerouteOnFailure != nil {
		query = query.Set("traceroute_on_failure = ?", *update.TracerouteOnFailure)
	}

	if update.ClearReminderInterval {
		query = query.Set("reminder_interval_seconds = NULL")
	} else if update.ReminderIntervalSeconds != nil {
		query = query.Set("reminder_interval_seconds = ?", *update.ReminderIntervalSeconds)
	}

	if update.ReopenCooldownMultiplier != nil {
		query = query.Set("reopen_cooldown_multiplier = ?", *update.ReopenCooldownMultiplier)
	}

	if update.FlappingWindowSeconds != nil {
		query = query.Set("flapping_window_seconds = ?", *update.FlappingWindowSeconds)
	}

	if update.FlapBackoffFactor != nil {
		query = query.Set("flap_backoff_factor = ?", *update.FlapBackoffFactor)
	}

	if update.MaxRecoveryMultiplier != nil {
		query = query.Set("max_recovery_multiplier = ?", *update.MaxRecoveryMultiplier)
	}

	if update.ConfirmationPeriodSeconds != nil {
		query = query.Set("confirmation_period_seconds = ?", *update.ConfirmationPeriodSeconds)
	}
	if update.RecoveryPeriodSeconds != nil {
		query = query.Set("recovery_period_seconds = ?", *update.RecoveryPeriodSeconds)
	}

	switch {
	case update.ClearEscalationPolicyUID:
		query = query.Set("escalation_policy_uid = NULL")
	case update.EscalationPolicyUID != nil:
		query = query.Set("escalation_policy_uid = ?", *update.EscalationPolicyUID)
	}

	query = applyDegradedFieldsSQLite(query, update)

	_, err := query.Exec(ctx)

	return err
}

// applyDegradedFieldsSQLite is the SQLite twin of applyDegradedFieldsPg — the
// degraded-detection configuration plus the two evaluator-owned state columns
// (spec 2026-09-22-03), each pointer-gated so a PATCH only writes what it names.
func applyDegradedFieldsSQLite(query *bun.UpdateQuery, update *models.CheckUpdate) *bun.UpdateQuery {
	if update.DegradedFailures != nil {
		query = query.Set("degraded_failures = ?", *update.DegradedFailures)
	}
	if update.DegradedFailuresWindow != nil {
		query = query.Set("degraded_failures_window = ?", *update.DegradedFailuresWindow)
	}
	if update.DegradedSlow != nil {
		query = query.Set("degraded_slow = ?", *update.DegradedSlow)
	}
	if update.DegradedSlowWindow != nil {
		query = query.Set("degraded_slow_window = ?", *update.DegradedSlowWindow)
	}
	if update.SlowThresholdMs != nil {
		query = query.Set("slow_threshold_ms = ?", *update.SlowThresholdMs)
	}
	if update.DegradedEnabled != nil {
		query = query.Set("degraded_enabled = ?", *update.DegradedEnabled)
	}
	if update.SlowAuto != nil {
		query = query.Set("slow_auto = ?", *update.SlowAuto)
	}
	if update.SlowBaselineAt != nil {
		query = query.Set("slow_baseline = ?", update.SlowBaseline).
			Set("slow_baseline_at = ?", *update.SlowBaselineAt)
	}
	if update.Inverted != nil {
		query = query.Set("inverted = ?", *update.Inverted)
	}
	if update.QuietIncidents != nil {
		query = query.Set("quiet_incidents = ?", *update.QuietIncidents)
	}

	query = db.ApplyHeartbeatUpdate(query, update)

	if update.DegradedEvaluatedAt != nil {
		query = query.Set("degraded_evaluated_at = ?", *update.DegradedEvaluatedAt)
	}

	return query
}

// CaptureCheckConfigBaseline stores a region's first change-detection
// baseline (spec 2026-10-03-04). See the db.Service contract.
func (s *Service) CaptureCheckConfigBaseline(
	ctx context.Context, checkUID, key string, values []string,
) (bool, error) {
	if key == "" || strings.ContainsAny(key, `"\\`) {
		return false, fmt.Errorf("%w: %q", db.ErrInvalidBaselineKey, key)
	}

	encoded, err := json.Marshal(values)
	if err != nil {
		return false, fmt.Errorf("encode baseline: %w", err)
	}

	path := `$."` + key + `"`

	var written bool

	err = s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		res, execErr := tx.NewRaw(
			"UPDATE checks SET config = json_set(COALESCE(config, '{}'), '$.baseline', "+
				"json_set(CASE WHEN json_type(config, '$.baseline') = 'object' "+
				"THEN json_extract(config, '$.baseline') ELSE '{}' END, ?, json(?))), updated_at = ? "+
				"WHERE uid = ? AND deleted_at IS NULL AND json_extract(config, '$.detect_changes') = 1 "+
				"AND COALESCE(json_array_length(config, ?), 0) = 0",
			path, string(encoded), time.Now(), checkUID, "$.baseline"+path[1:],
		).Exec(ctx)
		if execErr != nil {
			return fmt.Errorf("capture baseline: %w", execErr)
		}

		rows, rowsErr := res.RowsAffected()
		if rowsErr != nil {
			return rowsErr
		}

		if rows == 0 {
			return nil
		}

		written = true

		// The jobs hold a materialized copy of the config. Copying the row's
		// CURRENT config (not a value computed here) keeps every job in step
		// whatever order concurrent captures commit in.
		if _, execErr = tx.NewRaw(
			"UPDATE check_jobs SET config = (SELECT config FROM checks WHERE uid = ?), updated_at = ? "+
				"WHERE check_uid = ?",
			checkUID, time.Now(), checkUID,
		).Exec(ctx); execErr != nil {
			return fmt.Errorf("propagate baseline to check jobs: %w", execErr)
		}

		return nil
	})

	return written, err
}

// PatchCheckConfig adds the absent keys of a result's config patch to a check's
// config. See the db.Service contract.
func (s *Service) PatchCheckConfig(ctx context.Context, checkUID string, patch map[string]any) (bool, error) {
	var written bool

	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var check models.Check

		query := tx.NewSelect().Model(&check).Column("uid", "config").
			Where("uid = ?", checkUID).Where("deleted_at IS NULL")

		if err := query.Scan(ctx); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}

			return fmt.Errorf("read check config: %w", err)
		}

		merged, changed := db.MergeConfigPatch(check.Config, patch)
		if !changed {
			return nil
		}

		if _, err := tx.NewUpdate().Model((*models.Check)(nil)).
			Set("config = ?", models.JSONMap(merged)).Set("updated_at = ?", time.Now()).
			Where("uid = ?", checkUID).Exec(ctx); err != nil {
			return fmt.Errorf("patch check config: %w", err)
		}

		if _, err := tx.NewRaw(
			"UPDATE check_jobs SET config = (SELECT config FROM checks WHERE uid = ?), updated_at = ? "+
				"WHERE check_uid = ?",
			checkUID, time.Now(), checkUID,
		).Exec(ctx); err != nil {
			return fmt.Errorf("propagate config patch to check jobs: %w", err)
		}

		written = true

		return nil
	})

	return written, err
}

// ListDistinctLabelKeys returns distinct label keys used by checks in the org,
// sorted by usage count DESC then key ASC. SQLite uses LOWER(...) + LIKE since
// it has no ILIKE.
func (s *Service) ListDistinctLabelKeys(
	ctx context.Context, orgUID, query string, limit int, filter *models.ListChecksFilter,
) ([]models.LabelSuggestion, error) {
	type row struct {
		Value string `bun:"value"`
		Count int    `bun:"count"`
	}

	stmt := s.db.NewSelect().
		TableExpr("labels AS label").
		ColumnExpr("label.key AS value").
		ColumnExpr("COUNT(DISTINCT cl.check_uid) AS count").
		Join("JOIN check_labels cl ON cl.label_uid = label.uid").
		Where("label.organization_uid = ?", orgUID).
		Where("label.deleted_at IS NULL").
		GroupExpr("label.key").
		OrderExpr("count DESC, label.key ASC").
		Limit(limit)

	stmt = sqlbase.RestrictToMatchingChecks(s.db, stmt, orgUID, filter)

	if query != "" {
		stmt = stmt.Where("LOWER(label.key) LIKE LOWER(?)", query+"%")
	}

	var rows []row
	if err := stmt.Scan(ctx, &rows); err != nil {
		return nil, fmt.Errorf("failed to list distinct label keys: %w", err)
	}

	out := make([]models.LabelSuggestion, len(rows))
	for i, r := range rows {
		out[i] = models.LabelSuggestion{Value: r.Value, Count: r.Count}
	}

	return out, nil
}

// ListDistinctLabelValues returns distinct values for a given label key in
// the org, sorted by usage count DESC then value ASC. SQLite variant.
func (s *Service) ListDistinctLabelValues(
	ctx context.Context, orgUID, key, query string, limit int, filter *models.ListChecksFilter,
) ([]models.LabelSuggestion, error) {
	type row struct {
		Value string `bun:"value"`
		Count int    `bun:"count"`
	}

	stmt := s.db.NewSelect().
		TableExpr("labels AS label").
		ColumnExpr("label.value AS value").
		ColumnExpr("COUNT(DISTINCT cl.check_uid) AS count").
		Join("JOIN check_labels cl ON cl.label_uid = label.uid").
		Where("label.organization_uid = ?", orgUID).
		Where("label.key = ?", key).
		Where("label.deleted_at IS NULL").
		GroupExpr("label.value").
		OrderExpr("count DESC, label.value ASC").
		Limit(limit)

	stmt = sqlbase.RestrictToMatchingChecks(s.db, stmt, orgUID, filter)

	if query != "" {
		stmt = stmt.Where("LOWER(label.value) LIKE LOWER(?)", query+"%")
	}

	var rows []row
	if err := stmt.Scan(ctx, &rows); err != nil {
		return nil, fmt.Errorf("failed to list distinct label values: %w", err)
	}

	out := make([]models.LabelSuggestion, len(rows))
	for i, r := range rows {
		out[i] = models.LabelSuggestion{Value: r.Value, Count: r.Count}
	}

	return out, nil
}

// HasRawResultWithMessageID reports whether a raw result for the check already
// carries output.messageId == messageID, among rows with period_start >=
// since. Mirrors the Postgres JSONB query with SQLite's json_extract; see the
// db.Service doc for why the caller must bound the window (spec
// 2026-08-22-01).
//
// The leading organization_uid / check_uid / period_start clauses match
// results_raw_idx exactly. SQLite has no skip-scan to fall back on, so without
// the org column this would be a full scan of `results` on every inbound
// email.
func (s *Service) HasRawResultWithMessageID(
	ctx context.Context, orgUID, checkUID, messageID string, since time.Time,
) (bool, error) {
	if messageID == "" {
		return false, nil
	}

	return s.db.NewSelect().
		Model((*models.Result)(nil)).
		Where("organization_uid = ?", orgUID).
		Where("check_uid = ?", checkUID).
		Where("period_type = ?", models.PeriodTypeRaw).
		Where("period_start >= ?", since).
		Where("json_extract(output, ?) = ?", "$.messageId", messageID).
		Exists(ctx)
}

// CompactResults implements db.Service — see that interface for the full
// contract. Fetch → aggregate (Go) → upsert rollup → delete sources all run in
// one transaction, so any failure rolls the whole thing back and the bucket
// stays fully raw.
func (s *Service) CompactResults(
	ctx context.Context, filter *models.ListResultsFilter, aggregate models.AggregateResultsFunc,
) (models.CompactResultsOutcome, error) {
	var outcome models.CompactResultsOutcome

	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		// 1. Read the source rows for this bucket inside the transaction, using
		// exactly the same filter as ListResults.
		var sources []*models.Result
		if scanErr := sqlbase.ApplyResultsFilter(tx.NewSelect().Model(&sources), filter).Scan(ctx); scanErr != nil {
			return scanErr
		}

		outcome = models.CompactResultsOutcome{Fetched: len(sources)}
		if len(sources) == 0 {
			return nil // Nothing to compact.
		}

		// 2. Compute the rollup and the source UIDs to delete (pure Go).
		rollup, sourceUIDs, aggErr := aggregate(sources)
		if aggErr != nil {
			return aggErr
		}

		outcome.SourceCount = len(sourceUIDs)

		// A marker-only bucket (no measurable rows) has nothing to roll up: leave
		// the sources in place and commit without writing.
		if rollup == nil || len(sourceUIDs) == 0 {
			return nil
		}

		// 3. Upsert the rollup idempotently on the bucket key.
		if upErr := sqlbase.UpsertAggregatedResultTx(ctx, tx, rollup); upErr != nil {
			return upErr
		}

		// Test-only: prove the transaction rolls the upsert back on a later error.
		if s.compactFailpoint != nil {
			if fpErr := s.compactFailpoint(ctx); fpErr != nil {
				return fpErr
			}
		}

		// 4. Delete exactly the measurable source rows read in this transaction.
		res, delErr := tx.NewDelete().
			Model((*models.Result)(nil)).
			Where("organization_uid = ?", filter.OrganizationUID).
			Where("uid IN (?)", bun.List(sourceUIDs)).
			Exec(ctx)
		if delErr != nil {
			return delErr
		}

		deleted, raErr := res.RowsAffected()
		if raErr != nil {
			return raErr
		}

		outcome.DeletedCount = deleted
		outcome.Compacted = true

		return nil
	})
	if err != nil {
		return models.CompactResultsOutcome{}, err
	}

	return outcome, nil
}

// lastResultForChecksQuery is the SQL behind GetLastResultForChecks, kept as a
// package constant so the index-usage test can EXPLAIN QUERY PLAN exactly what
// production runs.
//
// The status filter excludes only ResultStatusCreated (spec 2026-08-18-03): a
// "created" row means an attempt started, not that the check was checked, so
// it must never win "last checked" over an older terminal row — or leave a
// fresh check reading "Last checked" at all when the only row it has is its
// own creation marker (CreateCheck's one-time "Check created" row, the
// observed source of the bug).
//
// ResultStatusRunning is deliberately NOT excluded here despite also being a
// models.ResultStatus.IsLifecycleMarker() value: heartbeat checks
// (handlers/heartbeat) use "running" as a legitimate, externally-reported,
// possibly long-lived status — "the monitored job started and hasn't pinged
// again yet" — that the API is meant to surface as the check's current/last
// result, not hide (spec 2026-08-18-03 discovered this via
// TestReceiveHeartbeat*RunningStatus regressing). Excluding it here would
// wrongly hide a heartbeat's genuine "running" report. Nothing else in the
// codebase ever writes a raw row with status=running, so this exclusion is
// narrower than IsLifecycleMarker() on purpose, for this one call site only —
// availability math (RawAvailability, the hour rollup, the uptimebar union)
// is unaffected and still excludes Running via IsLifecycleMarker() as before.
//
// A reaped row (ResultStatusAbandoned, written by the reaper) is
// also deliberately NOT excluded: once terminal it is a legitimate, if
// uninformative, last-checked entry. Only an OPEN `created` marker is
// hidden here — "an attempt started" is not "the check was checked".
const lastResultForChecksQuery = `
	WITH winners AS (
		SELECT (
			SELECT r2.uid
			FROM results r2
			WHERE r2.organization_uid = ?
				AND r2.check_uid = c.uid
				AND r2.period_type = 'raw'
				AND (r2.status IS NULL OR r2.status != ?)
			ORDER BY r2.period_start DESC
			LIMIT 1
		) AS uid
		FROM checks c
		WHERE c.uid IN (?)
	)
	SELECT r.*
	FROM results r
	JOIN winners w ON w.uid = r.uid
`

func (s *Service) GetLastResultForChecks(
	ctx context.Context, orgUID string, checkUIDs []string,
) (map[string]*models.Result, error) {
	if len(checkUIDs) == 0 {
		return make(map[string]*models.Result), nil
	}

	var results []*models.Result

	// SQLite has neither DISTINCT ON nor LATERAL, so the Postgres per-check
	// index descent (spec 2026-08-09-07) is mirrored with a correlated scalar
	// subquery: for each requested check, pick the uid of its newest raw row,
	// then join those winners back to the base table so the final SELECT can
	// use r.* without leaking helper columns into the models.Result scan
	// target. The correlated subquery's (organization_uid, check_uid)
	// equality + ORDER BY period_start DESC LIMIT 1 matches results_raw_idx
	// (organization_uid, check_uid, period_start desc) WHERE period_type =
	// 'raw', so SQLite satisfies both the filter and the ordering from the
	// index instead of ranking every raw row of the organization. Same rows
	// as before (sync-pg-to-sqlite convention): the newest raw row per check,
	// at most one each.
	//
	// The driver side reads the requested uids from `checks` (soft-deleted
	// rows are still present, so a deleted check's last result stays
	// reachable exactly as it was) because SQLite has no unnest().
	err := s.db.NewRaw(lastResultForChecksQuery, orgUID,
		int(models.ResultStatusCreated), bun.List(checkUIDs)).Scan(ctx, &results)
	if err != nil {
		return nil, err
	}

	// Convert to map for easy lookup — one winning uid per check already
	// guarantees at most one row per check_uid.
	resultMap := make(map[string]*models.Result)
	for _, result := range results {
		resultMap[result.CheckUID] = result
	}

	return resultMap, nil
}

// lastSignalForChecksQuery is the SQL behind GetLastSignalForChecks, kept as a
// package constant so the EXPLAIN QUERY PLAN test can plan exactly what
// production runs. Mirrors postgres.lastSignalForChecksQuery one-for-one
// (sync-pg-to-sqlite convention), in the same correlated-scalar-subquery form
// lastResultForChecksQuery uses because SQLite has neither DISTINCT ON nor
// LATERAL.
//
// It is lastResultForChecksQuery plus one predicate, `r2.worker_uid IS NULL`,
// and that predicate is the whole point (spec 2026-09-02-03): signal rows
// (handlers/heartbeat recordBeat, handlers/emailcheck) never set worker_uid,
// while the passive evaluator's own rows always do via
// DirectBackend.SubmitResult. Reading "the newest raw row of any origin" made
// checkworker.PassiveEvaluator re-anchor on its own previous output, turning
// overdue detection into a per-tick coin flip on claim jitter, reporting the
// previous evaluation's timestamp as lastSignalAt, and making the stale-run
// (2×period) branch unreachable.
//
// `created` stays excluded for the same reason as in lastResultForChecksQuery:
// CreateCheck's one-time "Check created" marker also has no worker_uid, and
// "created" is not a signal.
//
// The correlated subquery's (organization_uid, check_uid) equality + ORDER BY
// period_start DESC LIMIT 1 matches results_raw_idx (organization_uid,
// check_uid, period_start desc) WHERE period_type = 'raw', so the index
// supplies the filter and the ordering — but not the worker_uid predicate,
// which is applied as the index is walked. The lookup therefore costs one row
// visited per evaluation row written since the last signal: nothing at all
// for a check that is beating normally, and a walk that grows with the
// silence for one that has stopped, bounded by raw retention.
//
// There is deliberately NO dedicated partial index carrying worker_uid; see
// postgres.lastSignalForChecksQuery for the measurements (prod walk depth 0 /
// 0.12 ms; dev's worst silent check 1118 rows / 10.5 ms / 477 page reads) and
// the exact index to add if passive checks ever become numerous or routinely
// silent.
const lastSignalForChecksQuery = `
	WITH winners AS (
		SELECT (
			SELECT r2.uid
			FROM results r2
			WHERE r2.organization_uid = ?
				AND r2.check_uid = c.uid
				AND r2.period_type = 'raw'
				AND r2.worker_uid IS NULL
				AND (r2.status IS NULL OR r2.status != ?)
				AND (CASE WHEN r2.output IS NOT NULL AND json_valid(r2.output)
					THEN coalesce(json_extract(r2.output, '$.evaluation'), 0)
					ELSE 0 END) != 1
			ORDER BY r2.period_start DESC
			LIMIT 1
		) AS uid
		FROM checks c
		WHERE c.uid IN (?)
	)
	SELECT r.*
	FROM results r
	JOIN winners w ON w.uid = r.uid
`

// GetLastSignalForChecks returns the newest inbound-signal raw row per
// requested check. See the db.Service interface doc and
// lastSignalForChecksQuery for why this is deliberately not the same thing as
// GetLastResultForChecks.
func (s *Service) GetLastSignalForChecks(
	ctx context.Context, orgUID string, checkUIDs []string,
) (map[string]*models.Result, error) {
	if len(checkUIDs) == 0 {
		return make(map[string]*models.Result), nil
	}

	var results []*models.Result

	err := s.db.NewRaw(lastSignalForChecksQuery, orgUID,
		int(models.ResultStatusCreated), bun.List(checkUIDs)).Scan(ctx, &results)
	if err != nil {
		return nil, err
	}

	// One winning uid per check already guarantees at most one row per
	// check_uid.
	resultMap := make(map[string]*models.Result)
	for _, result := range results {
		resultMap[result.CheckUID] = result
	}

	return resultMap, nil
}

// CreateIncidentOnLiveCheck inserts the incident only if its check is live,
// serialized against DeleteCheck (spec 2026-12-03-02). See withLiveCheckLock.
func (s *Service) CreateIncidentOnLiveCheck(ctx context.Context, incident *models.Incident) (bool, error) {
	return s.withLiveCheckLock(ctx, incident.CheckUID, func(ctx context.Context, tx bun.Tx) error {
		return sqlbase.CreateIncidentOn(ctx, tx, incident)
	})
}

// ReopenIncidentOnLiveCheck applies a reopen update only if the check is live,
// serialized against DeleteCheck (spec 2026-12-03-02). See withLiveCheckLock.
func (s *Service) ReopenIncidentOnLiveCheck(
	ctx context.Context, checkUID, incidentUID string, update *models.IncidentUpdate,
) (bool, error) {
	return s.withLiveCheckLock(ctx, checkUID, func(ctx context.Context, tx bun.Tx) error {
		return sqlbase.UpdateIncidentOn(ctx, tx, incidentUID, update)
	})
}

// withLiveCheckLock runs locked in a transaction that first checks the check
// row is not soft-deleted. It reports whether the check was live (false:
// locked was not called, no error). Mirrors the PostgreSQL row lock (spec 2026-12-03-02).
//
// SQLite: the service runs on ONE connection (SetMaxOpenConns(1)), so this
// transaction holds it from its read to its commit and DeleteCheck cannot
// interleave: the read and the write are atomic. Two processes sharing a file
// are not serialized by that, but WAL rejects the write of a transaction whose
// snapshot went stale (SQLITE_BUSY): the open fails, it never lands on a
// deleted check.
//
// locked must only use tx: the pool's single connection is held by it.
func (s *Service) withLiveCheckLock(
	ctx context.Context, checkUID string, locked func(ctx context.Context, tx bun.Tx) error,
) (bool, error) {
	live := false

	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var one int

		query := tx.NewSelect().
			Model((*models.Check)(nil)).
			ColumnExpr("1").
			Where("uid = ?", checkUID).
			Where("deleted_at IS NULL")

		if err := query.Scan(ctx, &one); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}

			return err
		}

		live = true

		return locked(ctx, tx)
	})
	if err != nil {
		return false, err
	}

	return live, nil
}

func (s *Service) FindRecentlyResolvedIncidentByCheckUID(
	ctx context.Context, checkUID string, since time.Time,
) (*models.Incident, error) {
	incident := new(models.Incident)

	err := s.db.NewSelect().
		Model(incident).
		// Check incidents only — see FindActiveIncidentByCheckUID.
		Where("kind = ?", models.IncidentKindCheck).
		// A declared incident (spec 2026-11-29-04) is a human's: the check pipeline
		// never matches, bumps, reopens or auto-resolves it.
		Where("source = ?", models.IncidentSourceCheck).
		Where("check_uid = ?", checkUID).
		Where("check_group_uid IS NULL").
		Where("state = ?", models.IncidentStateResolved).
		Where("resolved_at >= ?", since).
		// DeleteCheck resolved it: the check is gone, it must never come back
		// (spec 2026-12-03-02).
		Where("resolution_type IS NOT ?", models.ResolutionTypeCheckDeleted).
		Where("deleted_at IS NULL").
		Order("resolved_at DESC").
		Limit(1).
		Scan(ctx)
	if err != nil {
		return nil, err
	}

	return incident, nil
}

// ListEventsAcrossOrganizations is ListEvents without the organization
// predicate: the forward read of a server-wide audit stream. It runs on
// idx_events_created (created_at), like the org-scoped read without its
// leading column.
func (s *Service) ListEventsAcrossOrganizations(
	ctx context.Context, filter *models.ListEventsFilter,
) ([]*models.Event, error) {
	across := *filter
	across.AcrossOrganizations = true

	return s.ListEvents(ctx, &across)
}

func (s *Service) ListEvents(ctx context.Context, filter *models.ListEventsFilter) ([]*models.Event, error) {
	var events []*models.Event

	query := s.db.NewSelect().Model(&events)

	if !filter.AcrossOrganizations {
		query = query.Where("organization_uid = ?", filter.OrganizationUID)
	}

	// uid is part of the sort key, not decoration: the keyset cursor's
	// predicate is (created_at < ? OR (created_at = ? AND uid < ?)), which
	// only works if rows sharing a created_at have a DEFINED order. Without
	// this tie-break an audit trail — which bulk-inserts within the same
	// microsecond constantly — could skip events at a page boundary.
	if filter.Ascending {
		query = query.Order("created_at ASC", "uid ASC")
	} else {
		query = query.Order("created_at DESC", "uid DESC")
	}

	query = applyEventFilters(query, filter)

	if filter.CursorTimestamp != nil {
		cmp := "<"
		if filter.Ascending {
			cmp = ">"
		}

		if filter.CursorUID != nil {
			query = query.Where("(created_at "+cmp+" ? OR (created_at = ? AND uid "+cmp+" ?))",
				*filter.CursorTimestamp, *filter.CursorTimestamp, *filter.CursorUID)
		} else {
			query = query.Where("created_at "+cmp+" ?", *filter.CursorTimestamp)
		}
	}

	if filter.SettledBefore != nil {
		query = query.Where("created_at < ?", *filter.SettledBefore)
	}

	if filter.Limit > 0 {
		query = query.Limit(filter.Limit)
	}

	err := query.Scan(ctx)

	return events, err
}

// applyEventFilters folds the ListEvents predicates onto the query. Split out
// of ListEvents so that function stays inside the cyclomatic-complexity budget
// as the audit trail's filter set grows; it is a straight-line list of
// independent `if`s and carries no logic of its own.
func applyEventFilters(query *bun.SelectQuery, filter *models.ListEventsFilter) *bun.SelectQuery {
	if filter.IncidentUID != nil {
		query = query.Where("incident_uid = ?", *filter.IncidentUID)
	}

	if filter.CheckUID != nil {
		query = query.Where("check_uid = ?", *filter.CheckUID)
	}

	query = applyEventIncludes(query, filter)

	// Exclusions are ANDed on top and therefore cannot be argued away by any
	// caller-supplied include filter — this is what makes "auth events are
	// admin-only" hold for `?type=auth` as well as for an unfiltered listing.
	query = applyEventExclusions(query, filter)
	query = sqlbase.ApplyEventStreamFilters(query, filter)

	if filter.ActorType != nil {
		query = query.Where("actor_type = ?", *filter.ActorType)
	}

	if filter.ActorUID != nil {
		query = query.Where("actor_uid = ?", *filter.ActorUID)
	}

	if filter.SourceIP != nil {
		query = query.Where("source_ip = ?", *filter.SourceIP)
	}

	// The SQLite half of the polymorphic target predicate. `payload` is TEXT
	// holding JSON here, so json_extract does what Postgres's ->> does.
	query = applyEventTargetFilters(query, filter)

	return query
}

// applyEventIncludes ORs the type include predicates inside one AND group:
// "?eventType=check.created&type=auth" means "either", not "both", which
// would be unsatisfiable. The AlsoTarget branch is how an audit stream always
// carries the events about its own integration (spec 2026-12-16-02 §5).
func applyEventIncludes(query *bun.SelectQuery, filter *models.ListEventsFilter) *bun.SelectQuery {
	alsoTarget := filter.AlsoTargetUID != "" && len(filter.AlsoTargetEventTypes) > 0
	if len(filter.EventTypes) == 0 && len(filter.EventTypePrefixes) == 0 && !alsoTarget {
		return query
	}

	return query.WhereGroup(" AND ", func(group *bun.SelectQuery) *bun.SelectQuery {
		if len(filter.EventTypes) > 0 {
			group = group.WhereOr("event_type IN (?)", bun.List(filter.EventTypes))
		}

		for _, prefix := range filter.EventTypePrefixes {
			group = group.WhereOr("event_type LIKE ? ESCAPE ?",
				models.EventTypeLikePattern(prefix), models.EventTypeLikeEscape)
		}

		if alsoTarget {
			group = group.WhereGroup(" OR ", func(own *bun.SelectQuery) *bun.SelectQuery {
				return own.
					Where("event_type IN (?)", bun.List(filter.AlsoTargetEventTypes)).
					Where("json_extract(payload, '$.target_uid') = ?", filter.AlsoTargetUID)
			})
		}

		return group
	})
}

// applyEventExclusions ANDs the hidden families onto the query. With
// OwnFailedLoginEmail set, the exclusion becomes
// `(NOT LIKE … AND NOT LIKE …) OR (auth.login_failed AND email = ?)`, wrapped
// in its own AND group: the one exception a member gets (their own failed
// sign-ins) stays an exception every other filter still narrows.
func applyEventExclusions(query *bun.SelectQuery, filter *models.ListEventsFilter) *bun.SelectQuery {
	if len(filter.ExcludeEventTypePrefixes) == 0 {
		return query
	}

	exclude := func(group *bun.SelectQuery) *bun.SelectQuery {
		for _, prefix := range filter.ExcludeEventTypePrefixes {
			group = group.Where("event_type NOT LIKE ? ESCAPE ?",
				models.EventTypeLikePattern(prefix), models.EventTypeLikeEscape)
		}

		return group
	}

	if filter.OwnFailedLoginEmail == "" {
		return exclude(query)
	}

	return query.WhereGroup(" AND ", func(group *bun.SelectQuery) *bun.SelectQuery {
		return group.
			WhereGroup(" AND ", exclude).
			WhereGroup(" OR ", func(own *bun.SelectQuery) *bun.SelectQuery {
				return own.
					Where("event_type = ?", models.EventTypeAuthLoginFailed).
					Where("lower(json_extract(payload, '$.email')) = lower(?)", filter.OwnFailedLoginEmail)
			})
	})
}

// applyEventTargetFilters folds the polymorphic target predicates onto the
// query. Separate from applyEventFilters purely to keep both inside the
// cyclomatic-complexity budget; these are the ones that reach INTO the
// payload rather than into a column.
func applyEventTargetFilters(query *bun.SelectQuery, filter *models.ListEventsFilter) *bun.SelectQuery {
	if filter.TargetUID != nil {
		query = query.Where("json_extract(payload, '$.target_uid') = ?", *filter.TargetUID)
	}

	if filter.TargetType != nil {
		query = query.Where("json_extract(payload, '$.target_type') = ?", *filter.TargetType)
	}

	// SQLite half of the free-text target filter. SQLite's LIKE is already
	// case-insensitive for ASCII, but lower() on both sides makes that
	// explicit rather than dialect trivia the next reader has to know.
	if filter.TargetSearch != nil && *filter.TargetSearch != "" {
		query = query.WhereGroup(" AND ", func(group *bun.SelectQuery) *bun.SelectQuery {
			return group.
				WhereOr("json_extract(payload, '$.target_uid') = ?", *filter.TargetSearch).
				WhereOr("lower(json_extract(payload, '$.target_name')) LIKE lower(?) ESCAPE ?",
					models.LikeContainsPattern(*filter.TargetSearch), models.EventTypeLikeEscape)
		})
	}

	if filter.Since != nil {
		query = query.Where("created_at >= ?", *filter.Since)
	}

	if filter.Until != nil {
		query = query.Where("created_at < ?", *filter.Until)
	}

	return query
}

// GetStateEntry retrieves a state entry by organization and key.
func (s *Service) GetStateEntry(ctx context.Context, orgUID *string, key string) (*models.StateEntry, error) {
	entry := new(models.StateEntry)

	query := s.db.NewSelect().
		Model(entry).
		Where("key = ?", key).
		Where("deleted_at IS NULL").
		Where("(expires_at IS NULL OR expires_at > datetime('now'))")

	if orgUID != nil {
		query = query.Where("organization_uid = ?", *orgUID)
	} else {
		query = query.Where("organization_uid IS NULL")
	}

	err := query.Scan(ctx)

	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil //nolint:nilnil // Entry not found is not an error
	}

	if err != nil {
		return nil, fmt.Errorf("failed to get state entry: %w", err)
	}

	return entry, nil
}

// GetUserStateEntry retrieves a user-scoped state entry by user and key.
//
// The org-scoped GetStateEntry above cannot serve this: passing a nil orgUID
// selects on `organization_uid IS NULL`, which matches every user's row at
// once. Scoping on user_uid is what makes one user's UI state invisible to
// another's.
func (s *Service) GetUserStateEntry(ctx context.Context, userUID, key string) (*models.StateEntry, error) {
	entry := new(models.StateEntry)

	err := s.db.NewSelect().
		Model(entry).
		Where("user_uid = ?", userUID).
		Where("organization_uid IS NULL").
		Where("key = ?", key).
		Where("deleted_at IS NULL").
		Where("(expires_at IS NULL OR expires_at > datetime('now'))").
		Scan(ctx)

	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil //nolint:nilnil // Entry not found is not an error
	}

	if err != nil {
		return nil, fmt.Errorf("failed to get user state entry: %w", err)
	}

	return entry, nil
}

// ListStateEntries returns all entries matching the key prefix.
func (s *Service) ListStateEntries(
	ctx context.Context, orgUID *string, keyPrefix string,
) ([]*models.StateEntry, error) {
	var entries []*models.StateEntry

	query := s.db.NewSelect().
		Model(&entries).
		Where("deleted_at IS NULL").
		Where("(expires_at IS NULL OR expires_at > datetime('now'))").
		Order("key")

	if orgUID != nil {
		query = query.Where("organization_uid = ?", *orgUID)
	} else {
		query = query.Where("organization_uid IS NULL")
	}

	if keyPrefix != "" {
		query = query.Where("key LIKE ?", keyPrefix+"%")
	}

	err := query.Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list state entries: %w", err)
	}

	return entries, nil
}

// BumpGlobalCounter atomically counts one attempt against the global counter
// at key (spec 2026-10-16-13).
//
// SQLite: the service runs on ONE connection (SetMaxOpenConns(1)), so this
// transaction holds the only connection from its read to its commit and no
// other statement can interleave — the same guarantee AdmitFixedWindows uses.
// Two processes sharing one file (split node roles) are not serialized by
// that, but WAL still forbids the lost update: the transaction that read a
// stale snapshot gets SQLITE_BUSY on its write, so the counter fails closed
// (an error) and never admits past the limit.
func (s *Service) BumpGlobalCounter(
	ctx context.Context, key string, limit int, ttl time.Duration,
) (bool, error) {
	return s.bumpGlobalCounter(ctx, key, limit, ttl, false)
}

// BumpGlobalCounterInWindow is BumpGlobalCounter with a window that starts at
// the first attempt still counted and keeps its end.
func (s *Service) BumpGlobalCounterInWindow(
	ctx context.Context, key string, limit int, window time.Duration,
) (bool, error) {
	return s.bumpGlobalCounter(ctx, key, limit, window, true)
}

// bumpGlobalCounter counts one attempt. keepEnd leaves the end of a window that
// already counts something alone, instead of moving it to now+ttl.
func (s *Service) bumpGlobalCounter(
	ctx context.Context, key string, limit int, ttl time.Duration, keepEnd bool,
) (bool, error) {
	limited := false

	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		now := time.Now()

		var live []*models.StateEntry
		if err := tx.NewSelect().Model(&live).
			Where("organization_uid IS NULL").
			Where("key = ?", key).
			Where("deleted_at IS NULL").
			Where("(expires_at IS NULL OR expires_at > datetime('now'))").
			Scan(ctx); err != nil {
			return fmt.Errorf("read counter %q: %w", key, err)
		}

		count := 0
		expiresAt := now.Add(ttl)

		for _, entry := range live {
			value := models.CounterValue(entry)
			if keepEnd && value > count && entry.ExpiresAt != nil {
				expiresAt = *entry.ExpiresAt
			}

			count = max(count, value)
		}

		if count >= limit {
			limited = true

			return nil
		}

		value := models.NewCounterValue(count + 1)

		res, err := tx.NewUpdate().Model((*models.StateEntry)(nil)).
			Where("organization_uid IS NULL").
			Where("key = ?", key).
			Set("value = ?", value).
			Set("expires_at = ?", expiresAt).
			Set("updated_at = ?", now).
			Set("deleted_at = NULL").
			Exec(ctx)
		if err != nil {
			return fmt.Errorf("bump counter %q: %w", key, err)
		}

		if rows, _ := res.RowsAffected(); rows > 0 {
			return nil
		}

		entry := models.NewStateEntry(nil, key)
		entry.Value = value
		entry.ExpiresAt = &expiresAt

		if _, err := tx.NewInsert().Model(entry).Exec(ctx); err != nil {
			return fmt.Errorf("seed counter %q: %w", key, err)
		}

		return nil
	})
	if err != nil {
		return false, err
	}

	return limited, nil
}

// ReturnGlobalCounter atomically takes one attempt back from the global counter
// at key. Serialized like BumpGlobalCounter.
func (s *Service) ReturnGlobalCounter(ctx context.Context, key string) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		now := time.Now()

		var live []*models.StateEntry
		if err := tx.NewSelect().Model(&live).
			Where("organization_uid IS NULL").
			Where("key = ?", key).
			Where("deleted_at IS NULL").
			Where("(expires_at IS NULL OR expires_at > datetime('now'))").
			Scan(ctx); err != nil {
			return fmt.Errorf("read counter %q: %w", key, err)
		}

		count := 0
		for _, entry := range live {
			count = max(count, models.CounterValue(entry))
		}

		if count == 0 {
			return nil
		}

		// expires_at is left alone: the window neither grows nor restarts.
		if _, err := tx.NewUpdate().Model((*models.StateEntry)(nil)).
			Where("organization_uid IS NULL").
			Where("key = ?", key).
			Set("value = ?", models.NewCounterValue(count-1)).
			Set("updated_at = ?", now).
			Exec(ctx); err != nil {
			return fmt.Errorf("return counter %q: %w", key, err)
		}

		return nil
	})
}

// RaiseGlobalCounter atomically raises the global counter at key to value
// when its live value is below it (spec 2026-11-03-03). Serialized like
// BumpGlobalCounter.
func (s *Service) RaiseGlobalCounter(
	ctx context.Context, key string, value int, ttl time.Duration,
) (bool, error) {
	raised := false

	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		now := time.Now()

		var live []*models.StateEntry
		if err := tx.NewSelect().Model(&live).
			Where("organization_uid IS NULL").
			Where("key = ?", key).
			Where("deleted_at IS NULL").
			Where("(expires_at IS NULL OR expires_at > datetime('now'))").
			Scan(ctx); err != nil {
			return fmt.Errorf("read counter %q: %w", key, err)
		}

		for _, entry := range live {
			if models.CounterValue(entry) >= value {
				return nil
			}
		}

		raised = true
		newValue := models.NewCounterValue(value)
		expiresAt := now.Add(ttl)

		res, err := tx.NewUpdate().Model((*models.StateEntry)(nil)).
			Where("organization_uid IS NULL").
			Where("key = ?", key).
			Set("value = ?", newValue).
			Set("expires_at = ?", expiresAt).
			Set("updated_at = ?", now).
			Set("deleted_at = NULL").
			Exec(ctx)
		if err != nil {
			return fmt.Errorf("raise counter %q: %w", key, err)
		}

		if rows, _ := res.RowsAffected(); rows > 0 {
			return nil
		}

		entry := models.NewStateEntry(nil, key)
		entry.Value = newValue
		entry.ExpiresAt = &expiresAt

		if _, err := tx.NewInsert().Model(entry).Exec(ctx); err != nil {
			return fmt.Errorf("seed counter %q: %w", key, err)
		}

		return nil
	})
	if err != nil {
		return false, err
	}

	return raised, nil
}

// AdmitFixedWindows atomically counts one event against every window, or
// against none (spec 2026-09-25-34, "Capture now").
//
// SQLite: the service runs on ONE connection (SetMaxOpenConns(1)), so this
// transaction holds the only connection from its first read to its commit and
// no other statement can interleave.
func (s *Service) AdmitFixedWindows(
	ctx context.Context, orgUID string, windows []models.FixedWindow, now time.Time,
) (int, time.Duration, error) {
	order := make([]int, len(windows))
	for i := range order {
		order[i] = i
	}

	// A stable lock order across callers, so two admissions sharing counters
	// can never deadlock.
	slices.SortFunc(order, func(a, b int) int { return strings.Compare(windows[a].Key, windows[b].Key) })

	refused := -1

	var retryAfter time.Duration

	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		entries := make([]*models.StateEntry, len(windows))

		for _, idx := range order {
			placeholder := models.NewStateEntry(&orgUID, windows[idx].Key)
			placeholder.ExpiresAt = &now

			if _, err := tx.NewInsert().Model(placeholder).
				On("CONFLICT (organization_uid, key) DO NOTHING").Exec(ctx); err != nil {
				return fmt.Errorf("seed window %q: %w", windows[idx].Key, err)
			}

			entry := new(models.StateEntry)
			query := tx.NewSelect().Model(entry).
				Where("organization_uid = ?", orgUID).
				Where("key = ?", windows[idx].Key)

			if err := query.Scan(ctx); err != nil {
				return fmt.Errorf("lock window %q: %w", windows[idx].Key, err)
			}

			entries[idx] = entry
		}

		counts := make([]int, len(windows))
		starts := make([]time.Time, len(windows))

		for idx := range windows {
			window := &windows[idx]
			counts[idx], starts[idx] = window.FixedWindowState(entries[idx], now)

			if counts[idx] >= window.Limit {
				refused = idx
				retryAfter = starts[idx].Add(window.Window).Sub(now)

				return nil
			}
		}

		for idx := range windows {
			window := &windows[idx]
			value := models.FixedWindowValue(counts[idx]+1, starts[idx])
			expiresAt := starts[idx].Add(window.Window)

			if _, err := tx.NewUpdate().Model((*models.StateEntry)(nil)).
				Set("value = ?", &value).
				Set("expires_at = ?", expiresAt).
				Set("updated_at = ?", now).
				Set("deleted_at = NULL").
				Where("uid = ?", entries[idx].UID).
				Exec(ctx); err != nil {
				return fmt.Errorf("count window %q: %w", window.Key, err)
			}
		}

		return nil
	})
	if err != nil {
		return 0, 0, err
	}

	return refused, retryAfter, nil
}

// DeleteExpiredStateEntries removes entries past their expires_at.
func (s *Service) DeleteExpiredStateEntries(ctx context.Context) (int64, error) {
	res, err := s.db.NewUpdate().
		Model((*models.StateEntry)(nil)).
		Set("deleted_at = ?", time.Now()).
		Where("expires_at < datetime('now')").
		Where("expires_at IS NOT NULL").
		Where("deleted_at IS NULL").
		Exec(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to delete expired state entries: %w", err)
	}

	count, _ := res.RowsAffected()

	return count, nil
}

// GetChannelByPropertyForOrg is the org-scoped variant of
// GetChannelByPropertyForOrg retrieves a connection by a settings property,
// filtered to a single organization so a workspace connected to several
// orgs resolves to that org's own row.
func (s *Service) GetChannelByPropertyForOrg(
	ctx context.Context, orgUID, connType, propertyName, propertyValue string,
) (*models.Integration, error) {
	conn := new(models.Integration)

	jsonPath := "$." + propertyName

	err := s.db.NewSelect().
		Model(conn).
		Where("organization_uid = ?", orgUID).
		Where("type = ?", connType).
		Where("json_extract(settings, ?) = ?", jsonPath, propertyValue).
		Where("deleted_at IS NULL").
		Scan(ctx)
	if err != nil {
		return nil, err
	}

	return conn, nil
}

// ListChannelsByProperty returns every non-deleted connection matching a
// settings property, across ALL organizations, ordered created_at ASC
// (oldest first). See db.Service for the callers (uninstall fan-out and the
// inbound-routing deterministic fallback).
func (s *Service) ListChannelsByProperty(
	ctx context.Context, connType, propertyName, propertyValue string,
) ([]*models.Integration, error) {
	conns := make([]*models.Integration, 0)

	jsonPath := "$." + propertyName

	err := s.db.NewSelect().
		Model(&conns).
		Where("type = ?", connType).
		Where("json_extract(settings, ?) = ?", jsonPath, propertyValue).
		Where("deleted_at IS NULL").
		Order("created_at ASC").
		Scan(ctx)
	if err != nil {
		return nil, err
	}

	return conns, nil
}

// ApplyStatusPageAccessColumns adds the visibility-adjacent columns (spec
// 2026-08-21-07) to an UpdateStatusPage query. Split out of UpdateStatusPage
// purely to keep that already-long one-branch-per-column function under the
// statement budget.
// applyStatusPagePublicationColumns sets the incident-publication settings: the
// auto-publish trio (spec 2026-08-19-08) and the degraded-incident opt-in (spec
// 2026-09-22-03). Split out of UpdateStatusPage to keep it under the funlen cap.
func applyStatusPagePublicationColumnsSQLite(
	query *bun.UpdateQuery, update *models.StatusPageUpdate,
) *bun.UpdateQuery {
	if update.AutoPublish != nil {
		query = query.Set("auto_publish = ?", *update.AutoPublish)
	}

	if update.AutoPublishDelaySeconds != nil {
		query = query.Set("auto_publish_delay_seconds = ?", *update.AutoPublishDelaySeconds)
	}

	if update.AutoResolve != nil {
		query = query.Set("auto_resolve = ?", *update.AutoResolve)
	}

	if update.PublishDegraded != nil {
		query = query.Set("publish_degraded = ?", *update.PublishDegraded)
	}

	if update.MaintenanceUpcomingDays != nil {
		query = query.Set("maintenance_upcoming_days = ?", *update.MaintenanceUpcomingDays)
	}

	if update.MaintenancePastDays != nil {
		query = query.Set("maintenance_past_days = ?", *update.MaintenancePastDays)
	}

	return query
}

// UpdateStatusPage updates a status page by UID. The optional-column branches
// that used to make this exceed the complexity cap now live in the
// applyStatusPage*Columns helpers below.
func (s *Service) UpdateStatusPage(ctx context.Context, uid string, update *models.StatusPageUpdate) error {
	query := s.db.NewUpdate().
		Model((*models.StatusPage)(nil)).
		Where("uid = ?", uid).
		Where("deleted_at IS NULL").
		Set("updated_at = ?", time.Now())

	if update.Name != nil {
		query = query.Set("name = ?", *update.Name)
	}

	if update.Slug != nil {
		query = query.Set("slug = ?", *update.Slug)
	}

	if update.Description != nil {
		query = query.Set("description = ?", *update.Description)
	}

	if update.Visibility != nil {
		query = query.Set("visibility = ?", *update.Visibility)
	}

	if update.IsDefault != nil {
		query = query.Set("is_default = ?", *update.IsDefault)
	}

	if update.Enabled != nil {
		query = query.Set("enabled = ?", *update.Enabled)
	}

	if update.ShowAvailability != nil {
		query = query.Set("show_availability = ?", *update.ShowAvailability)
	}

	if update.ShowResponseTime != nil {
		query = query.Set("show_response_time = ?", *update.ShowResponseTime)
	}

	query = sqlbase.SetOptionalInt(query, "refresh_interval_seconds", update.RefreshIntervalSeconds)

	if update.HistoryDays != nil {
		query = query.Set("history_days = ?", *update.HistoryDays)
	}

	if update.HistoryPeriod != nil {
		query = query.Set("history_period = ?", *update.HistoryPeriod)
	}

	query = sqlbase.ApplyStatusPageLanguage(query, update)

	if update.ManagedBy != nil {
		query = query.Set("managed_by = ?", *update.ManagedBy)
	}

	query = applyStatusPagePublicationColumnsSQLite(query, update)

	query = sqlbase.ApplyStatusPageAccessColumns(query, update)

	if update.CustomCSS != nil {
		// An empty stylesheet is stored as NULL, not '': the appearance editor
		// clears the field by submitting an empty textarea, and "no custom CSS"
		// must read back as nil so status0 renders no <style> element at all.
		if *update.CustomCSS == "" {
			query = query.Set("custom_css = NULL")
		} else {
			query = query.Set("custom_css = ?", *update.CustomCSS)
		}
	}

	query = applyStatusPageSettings(query, update)

	_, err := query.Exec(ctx)

	return err
}

// applyStatusPageSettings writes the `settings` column for an update.
//
// HideBranding lives in `settings -> branding -> hideBranding`, so it and a
// whole-column Settings overwrite target the SAME column. Assigning a column
// twice in one UPDATE is an error on Postgres and last-write-wins on SQLite —
// neither is a behavior to rely on, so when both are present the flag is
// folded into the value in Go and written once.
func applyStatusPageSettings(
	query *bun.UpdateQuery, update *models.StatusPageUpdate,
) *bun.UpdateQuery {
	if update.Settings != nil {
		// The service layer has already applied the no-deep-merge
		// section-replace-or-reset semantics; this is a whole-column overwrite.
		return query.Set("settings = ?", sqlbase.FoldHideBranding(*update.Settings, update.HideBranding))
	}

	if update.HideBranding == nil {
		return query
	}

	return query.Set(brandingSettingsMergeSQLite, models.HideBrandingSettingsPatch(*update.HideBranding))
}

// brandingSettingsMergeSQLite writes a `settings`-rooted RFC 7386 merge patch.
// json_patch is already recursive, so unlike the Postgres `||` no explicit
// second level is needed — but the two DISAGREE physically on a null: json_patch
// REMOVES the key, `||` STORES null. Both decode to a nil *string, which is
// pinned by a parity test rather than trusted.
const brandingSettingsMergeSQLite = "settings = json_patch(settings, ?)"

// UpdateStatusPageBranding replaces the `branding` section of settings in one
// write. Every transition (upload, replace, clear, white-label opt-in) goes
// through here, and the section is written WHOLE — a nil file UID travels as an
// explicit JSON null rather than being omitted, which is what guarantees a
// cleared asset stops being publicly reachable immediately.
//
// The merge happens in SQL, never as a read-modify-write in Go: reading
// StatusPageSettings, mutating .Branding and writing the struct back would
// clobber a concurrent `availability` threshold change.
func (s *Service) UpdateStatusPageBranding(
	ctx context.Context, uid string, update *models.StatusPageBrandingUpdate,
) error {
	patch, err := update.SettingsPatchJSON()
	if err != nil {
		return err
	}

	_, err = s.db.NewUpdate().
		Model((*models.StatusPage)(nil)).
		Set(brandingSettingsMergeSQLite, patch).
		Set("updated_at = ?", time.Now()).
		Where("uid = ?", uid).
		Where("deleted_at IS NULL").
		Exec(ctx)

	return err
}

// UpdateStatusPageSection updates a section by UID.
func (s *Service) UpdateStatusPageSection(
	ctx context.Context, uid string, update *models.StatusPageSectionUpdate,
) error {
	query := s.db.NewUpdate().
		Model((*models.StatusPageSection)(nil)).
		Where("uid = ?", uid).
		Where("deleted_at IS NULL").
		Set("updated_at = ?", time.Now())

	if update.Name != nil {
		query = query.Set("name = ?", *update.Name)
	}

	if update.Slug != nil {
		query = query.Set("slug = ?", *update.Slug)
	}

	if update.Position != nil {
		query = query.Set("position = ?", *update.Position)
	}

	if update.Settings != nil && update.Settings.CollapsedByDefault != nil {
		query = query.Set("collapsed_by_default = ?", *update.Settings.CollapsedByDefault)
	}

	if update.Settings != nil {
		query = query.Set("settings = json_patch(settings, ?)", update.Settings.PatchJSON())
	}

	// SetSelector is what distinguishes "leave the membership rule alone" from
	// "clear it" — a nil Selector with SetSelector true turns a dynamic section
	// back into a hand-curated one.
	if update.SetSelector {
		query = query.Set("selector = ?", update.Selector)
	}

	_, err := query.Exec(ctx)

	return err
}

// GetStatusPageResourceMemberStatusCounts returns, per aggregate resource, a
// count of its enabled non-deleted member checks by public status: the same filters
// as GetCheckGroupStatusCounts, so an aggregate rolls up exactly like a group.
func (s *Service) GetStatusPageResourceMemberStatusCounts(
	ctx context.Context, orgUID string, resourceUIDs []string,
) (map[string]map[models.CheckStatus]int, error) {
	counts := make(map[string]map[models.CheckStatus]int)
	if len(resourceUIDs) == 0 {
		return counts, nil
	}

	type row struct {
		ResourceUID string             `bun:"resource_uid"`
		Status      models.CheckStatus `bun:"status"`
		Count       int                `bun:"count"`
	}

	var rows []row

	err := s.db.NewSelect().
		TableExpr("status_page_resource_members AS m").
		Join("JOIN checks AS c ON c.uid = m.check_uid").
		ColumnExpr("m.resource_uid AS resource_uid").
		ColumnExpr("? AS status", checkStatusExpr(models.CheckStatusViewPublic)).
		ColumnExpr("COUNT(*) AS count").
		Where("m.resource_uid IN (?)", bun.List(resourceUIDs)).
		Where("c.organization_uid = ?", orgUID).
		Where("c.deleted_at IS NULL").
		Where("c.enabled = ?", true).
		GroupExpr("1, 2").
		Scan(ctx, &rows)
	if err != nil {
		return nil, fmt.Errorf("get status page resource member status counts: %w", err)
	}

	for i := range rows {
		r := &rows[i]
		if counts[r.ResourceUID] == nil {
			counts[r.ResourceUID] = make(map[models.CheckStatus]int)
		}

		counts[r.ResourceUID][r.Status] = r.Count
	}

	return counts, nil
}

// GetCheckGroupStatusCounts returns, per check group, a count of enabled
// non-deleted member checks by status (spec 2026-08-01-01). One GROUP BY
// query over checks, dialect-neutral (no ILIKE, no Postgres-only syntax) so
// the same implementation works against PostgreSQL.
func (s *Service) GetCheckGroupStatusCounts(
	ctx context.Context, orgUID string, view models.CheckStatusView,
) (map[string]map[models.CheckStatus]int, error) {
	type row struct {
		CheckGroupUID string             `bun:"check_group_uid"`
		Status        models.CheckStatus `bun:"status"`
		Count         int                `bun:"count"`
	}

	var rows []row

	// A check counts for its group and for every group above it (spec
	// 2026-12-08-02): with 3 levels at most, those are its group, the
	// group's parent and the parent's parent.
	err := s.db.NewSelect().
		TableExpr("checks AS c").
		Join("JOIN check_groups AS g ON g.uid = c.check_group_uid").
		Join("LEFT JOIN check_groups AS p ON p.uid = g.parent_uid").
		Join("JOIN check_groups AS a ON a.uid IN (g.uid, g.parent_uid, p.parent_uid)").
		ColumnExpr("a.uid AS check_group_uid").
		ColumnExpr("? AS status", checkStatusExpr(view)).
		ColumnExpr("COUNT(*) AS count").
		Where("c.organization_uid = ?", orgUID).
		Where("c.deleted_at IS NULL").
		Where("c.enabled = ?", true).
		Where("a.deleted_at IS NULL").
		GroupExpr("1, 2").
		Scan(ctx, &rows)
	if err != nil {
		return nil, fmt.Errorf("get check group status counts: %w", err)
	}

	counts := make(map[string]map[models.CheckStatus]int)

	for i := range rows {
		r := &rows[i]
		if counts[r.CheckGroupUID] == nil {
			counts[r.CheckGroupUID] = make(map[models.CheckStatus]int)
		}

		counts[r.CheckGroupUID][r.Status] = r.Count
	}

	return counts, nil
}

// GetOrgAvailability returns the org's combined (success, countable-total)
// tally over each trailing window [now-window, now), in the order of windows
// (spec 2026-08-26-09, extended by 2026-11-09-02 for the dashboard's 24h / 7d /
// 30d selector). It is the query behind the dashboard's availability KPI.
//
// TWO tier-aligned SQL aggregates, mirroring uptimebar's split
// (uptimebar/window.go) and for the same reason: `results` has exactly two
// useful indexes and both are PARTIAL (period_type = 'raw' vs. <> 'raw'), so a
// predicate straddling both tiers forces a full scan. Each half rides its own
// partial index and computes every window at once with one conditional SUM per
// window, so asking for three windows still costs two queries:
//
//   - rollup rows (hour, day, month) already encode CountsAsUp into
//     successful_checks/total_checks (the aggregation job folds warning into
//     "up" when it writes the bucket), so this tier is a plain SUM. With the
//     default retention a 24h window only meets hour rows, a 7d one hour rows
//     and possibly the newest day rows, a 30d one day rows as well.
//   - `raw` rows are folded with the same predicate as models.RawAvailability
//     (ExcludedFromAvailability excludes lifecycle markers + abandoned;
//     CountsAsUp counts up + warning) — done in SQL, not by loading rows into
//     Go, because an org's trailing day of raw data can be the bulk of
//     everything it has.
//
// A rollup row counts iff its period_start falls inside the window, the same
// edge rule as uptimebar.WindowAvailability: a day row straddling the left
// edge of a 7d or 30d window is left out.
//
// The tiers are disjoint by construction — the aggregation job deletes the
// rows it rolls up in the same transaction — so summing them never
// double-counts.
func (s *Service) GetOrgAvailability(
	ctx context.Context, orgUID string, now time.Time, windows []time.Duration,
) ([]models.AvailabilityCounts, error) {
	return s.availabilityCounts(ctx, orgUID, nil, now, windows)
}

// GetChecksAvailability is GetOrgAvailability restricted to the given checks
// of the org (spec 2026-12-16-21). An empty list reads nothing.
func (s *Service) GetChecksAvailability(
	ctx context.Context, orgUID string, checkUIDs []string, now time.Time, windows []time.Duration,
) ([]models.AvailabilityCounts, error) {
	if len(checkUIDs) == 0 {
		return make([]models.AvailabilityCounts, len(windows)), nil
	}

	return s.availabilityCounts(ctx, orgUID, bun.List(checkUIDs), now, windows)
}

// GetMatchingChecksAvailability is GetOrgAvailability restricted to the
// non-deleted, non-internal checks matching filter (spec 2026-12-18-12). The
// restriction is a sub-select on checks with ApplyChecksFilter, the predicate
// of ListChecks, never a literal list of UIDs.
func (s *Service) GetMatchingChecksAvailability(
	ctx context.Context, orgUID string, filter *models.ListChecksFilter, now time.Time, windows []time.Duration,
) ([]models.AvailabilityCounts, error) {
	matching := s.db.NewSelect().
		TableExpr("checks").
		Column("uid").
		Where("organization_uid = ?", orgUID).
		Where("deleted_at IS NULL")

	matching = sqlbase.ApplyChecksFilter(matching, orgUID, db.CheckStatsScope(filter))

	return s.availabilityCounts(ctx, orgUID, matching, now, windows)
}

// availabilityCounts is GetOrgAvailability's body; a non-nil checkScope (a
// bun.List of UIDs or a sub-select of check UIDs) restricts both tiers to
// those checks.
func (s *Service) availabilityCounts(
	ctx context.Context, orgUID string, checkScope any, now time.Time, windows []time.Duration,
) ([]models.AvailabilityCounts, error) {
	out := make([]models.AvailabilityCounts, len(windows))
	if len(windows) == 0 {
		return out, nil
	}

	widest := windows[0]
	for _, window := range windows[1:] {
		widest = max(widest, window)
	}

	rollup := s.db.NewSelect().
		TableExpr("results").
		Where("organization_uid = ?", orgUID).
		Where("period_type != ?", models.PeriodTypeRaw).
		Where("period_start >= ?", now.Add(-widest)).
		Where("period_start < ?", now)

	raw := s.db.NewSelect().
		TableExpr("results").
		Where("organization_uid = ?", orgUID).
		Where("period_type = ?", models.PeriodTypeRaw).
		Where("period_start >= ?", now.Add(-widest)).
		Where("period_start < ?", now)

	if checkScope != nil {
		rollup = rollup.Where("check_uid IN (?)", checkScope)
		raw = raw.Where("check_uid IN (?)", checkScope)
	}

	// Four sums per window (availabilityWindowColumns). Whether the maintenance
	// subset counts is the caller's uptimebar.Policy, not this query's (spec
	// 2026-12-10-01).
	const sumsPerWindow = 4

	rollupDest := make([]any, 0, sumsPerWindow*len(windows))
	rawDest := make([]any, 0, sumsPerWindow*len(windows))
	rollupSums := make([]int64, sumsPerWindow*len(windows))
	rawSums := make([]int64, sumsPerWindow*len(windows))

	for idx, window := range windows {
		since := now.Add(-window)

		rollup, raw = availabilityWindowColumns(rollup, raw, since)

		base := sumsPerWindow * idx
		for offset := range sumsPerWindow {
			rollupDest = append(rollupDest, &rollupSums[base+offset])
			rawDest = append(rawDest, &rawSums[base+offset])
		}
	}

	if err := rollup.Scan(ctx, rollupDest...); err != nil {
		return nil, fmt.Errorf("get org rollup availability: %w", err)
	}

	if err := raw.Scan(ctx, rawDest...); err != nil {
		return nil, fmt.Errorf("get org raw availability: %w", err)
	}

	for idx := range windows {
		base := sumsPerWindow * idx
		out[idx] = models.AvailabilityCounts{
			Success:      rollupSums[base] + rawSums[base],
			Total:        rollupSums[base+1] + rawSums[base+1],
			MaintSuccess: rollupSums[base+2] + rawSums[base+2],
			MaintTotal:   rollupSums[base+3] + rawSums[base+3],
		}
	}

	return out, nil
}

// availabilityWindowColumns adds GetOrgAvailability's four sums for the window
// starting at since to each tier: (success, total) and their maintenance
// subsets. The maintenance columns are NULL on rollup rows written before the
// tagging existed, hence the inner COALESCE.
func availabilityWindowColumns(
	rollup, raw *bun.SelectQuery, since time.Time,
) (*bun.SelectQuery, *bun.SelectQuery) {
	upStatuses := []any{int(models.ResultStatusUp), int(models.ResultStatusWarning)}
	counted := []any{
		int(models.ResultStatusCreated), int(models.ResultStatusRunning), int(models.ResultStatusAbandoned),
	}

	rollup = rollup.
		ColumnExpr("COALESCE(SUM(CASE WHEN period_start >= ? THEN successful_checks ELSE 0 END), 0)", since).
		ColumnExpr("COALESCE(SUM(CASE WHEN period_start >= ? THEN total_checks ELSE 0 END), 0)", since).
		ColumnExpr("COALESCE(SUM(CASE WHEN period_start >= ? "+
			"THEN COALESCE(maintenance_successful_checks, 0) ELSE 0 END), 0)", since).
		ColumnExpr("COALESCE(SUM(CASE WHEN period_start >= ? "+
			"THEN COALESCE(maintenance_checks, 0) ELSE 0 END), 0)", since)

	raw = raw.
		ColumnExpr("COALESCE(SUM(CASE WHEN period_start >= ? AND status IN (?, ?) THEN 1 ELSE 0 END), 0)",
			append([]any{since}, upStatuses...)...).
		ColumnExpr("COALESCE(SUM(CASE WHEN period_start >= ? AND status NOT IN (?, ?, ?) THEN 1 ELSE 0 END), 0)",
			append([]any{since}, counted...)...).
		ColumnExpr("COALESCE(SUM(CASE WHEN period_start >= ? AND maintenance = ? AND status IN (?, ?) "+
			"THEN 1 ELSE 0 END), 0)", append([]any{since, true}, upStatuses...)...).
		ColumnExpr("COALESCE(SUM(CASE WHEN period_start >= ? AND maintenance = ? AND status NOT IN (?, ?, ?) "+
			"THEN 1 ELSE 0 END), 0)", append([]any{since, true}, counted...)...)

	return rollup, raw
}

// ListFiles returns files for an organization with optional substring search on name.
func (s *Service) ListFiles(
	ctx context.Context, orgUID string, filter models.ListFilesFilter,
) ([]*models.File, int64, error) {
	var files []*models.File

	query := s.db.NewSelect().
		Model(&files).
		Where("organization_uid = ?", orgUID).
		Where("deleted_at IS NULL").
		Order("created_at DESC")

	if filter.Q != "" {
		query = query.Where("name LIKE ?", "%"+filter.Q+"%")
	}

	query = sqlbase.ApplyFileTopicFilter(query, filter)

	total, err := query.Count(ctx)
	if err != nil {
		return nil, 0, err
	}

	if filter.Limit > 0 {
		query = query.Limit(filter.Limit)
	}

	if filter.Offset > 0 {
		query = query.Offset(filter.Offset)
	}

	err = query.Scan(ctx)

	return files, int64(total), err
}

// ListCheckScreenshotFiles returns a check's live screenshots (incident and
// check-scoped), newest first, capped at limit.
//
// The checkUid expression is spelled EXACTLY as in the index definition
// (json_extract(details, '$.checkUid')): SQLite only uses an expression index
// for a query that repeats the expression verbatim.
func (s *Service) ListCheckScreenshotFiles(
	ctx context.Context, orgUID, checkUID string, limit int,
) ([]*models.File, error) {
	var files []*models.File

	if err := s.checkScreenshotFilesQuery(&files, orgUID, checkUID, limit).Scan(ctx); err != nil {
		return nil, err
	}

	return files, nil
}

// checkScreenshotFilesQuery is ListCheckScreenshotFiles' SELECT, split out so
// the plan test EXPLAINs the exact statement production runs.
func (s *Service) checkScreenshotFilesQuery(
	dest *[]*models.File, orgUID, checkUID string, limit int,
) *bun.SelectQuery {
	query := s.db.NewSelect().
		Model(dest).
		Where("organization_uid = ?", orgUID).
		Where("deleted_at IS NULL").
		Where("topic IS NOT NULL").
		Where("json_extract(details, '$.checkUid') = ?", checkUID).
		WhereGroup(" AND ", func(q *bun.SelectQuery) *bun.SelectQuery {
			return q.
				WhereOr("topic LIKE ?", "incidents/%/screenshot").
				WhereOr("topic = ?", "checks/"+checkUID+"/screenshot")
		}).
		Order("created_at DESC")

	if limit > 0 {
		query = query.Limit(limit)
	}

	return query
}

// ListOrphanAttachments returns live attachments whose entity row is gone,
// filtered by an anti-join so live entities never fill the page.
func (s *Service) ListOrphanAttachments(
	ctx context.Context, entity string, before time.Time, limit int,
) ([]*models.File, error) {
	table, ok := sqlbase.OrphanAttachmentTables[entity]
	if !ok {
		return nil, fmt.Errorf("%w: %q", db.ErrUnknownAttachmentEntity, entity)
	}

	var files []*models.File

	// The uid segment starts right after "<entity>/" (1-based substr).
	uidStart := len(entity) + 2

	query := s.db.NewSelect().
		Model(&files).
		Where("?TableAlias.topic LIKE ?", entity+"/"+sqlbase.UuidSegmentPattern+"/%").
		Where("?TableAlias.deleted_at IS NULL").
		Where("?TableAlias.created_at < ?", before).
		Where("NOT EXISTS (SELECT 1 FROM "+table+" AS e"+
			" WHERE e.uid = substr(?TableAlias.topic, ?, 36)"+
			" AND e.organization_uid = ?TableAlias.organization_uid"+
			" AND e.deleted_at IS NULL)", uidStart).
		Order("created_at ASC")

	if limit > 0 {
		query = query.Limit(limit)
	}

	if err := query.Scan(ctx); err != nil {
		return nil, err
	}

	return files, nil
}
