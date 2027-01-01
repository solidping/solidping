// Package postgres provides a PostgreSQL implementation of the db.Service interface.
//
//nolint:revive // Methods implement db.Service interface
package postgres

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
	"github.com/uptrace/bun/driver/pgdriver"
	"github.com/uptrace/bun/migrate"
	"golang.org/x/sync/errgroup"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/dblock"
	"github.com/fclairamb/solidping/server/internal/db/migrationguard"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/db/postgres/embeddedpg"
	"github.com/fclairamb/solidping/server/internal/db/sloghook"
	"github.com/fclairamb/solidping/server/internal/db/sqlbase"
	"github.com/fclairamb/solidping/server/internal/prommetrics"
)

// backendLabel is the value used for the "backend" label on
// Postgres-flavored Prometheus metrics.
const backendLabel = "postgres"

// runModeTest is the RunMode value that permits a destructive database
// reset (alongside runModeDemo) and, for embedded-Postgres tests in this
// package, selects the test-oriented startup path.
const runModeTest = "test"

// runModeDemo is the RunMode value that permits a destructive database
// reset alongside runModeTest.
const runModeDemo = "demo"

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Config holds PostgreSQL connection configuration.
type Config struct {
	// DSN is the PostgreSQL connection string (used when not using embedded)
	DSN string

	// Embedded configuration (for testing)
	Embedded bool
	Port     uint32

	// LogSQL enables SQL query logging using slog
	LogSQL bool

	// RunMode is the run mode (test, demo, etc.)
	RunMode string

	// Reset drops all tables before running migrations (only for test/demo run modes)
	Reset bool

	// GuardMode controls the migration guard's behavior on a checksum
	// mismatch: migrationguard.ModeStrict (default, fails boot) or
	// migrationguard.ModeWarn (logs and continues). The zero value behaves as
	// ModeStrict. Not threaded through the Embedded branch's positional
	// NewEmbedded — New sets it on the returned Service afterward instead, so
	// NewEmbedded's signature (and its other test callers) stays unchanged.
	GuardMode migrationguard.Mode

	// Connection-pool bounds. Zero values leave database/sql's defaults
	// (MaxOpenConns unlimited, MaxIdleConns 2, no lifetime), so an unset config
	// behaves exactly as before.
	MaxOpenConns    int
	MaxIdleConns    int
	ConnMaxLifetime time.Duration
	// ConnMaxIdleTime reaps connections that have sat idle this long, even if
	// MaxIdleConns hasn't been reached. Without it, a quiet fleet pins
	// MaxIdleConns × replica-count connections against the Postgres role's
	// rolconnlimit indefinitely. See spec 2026-07-05-09 (D2).
	ConnMaxIdleTime time.Duration
	// ReadTimeout is pgdriver's socket read timeout. 0 keeps the driver
	// default (10 s).
	ReadTimeout time.Duration

	// SlowQueryThreshold logs a successful query at WARN once it takes at
	// least this long (see internal/db/sloghook). 0 disables slow-query
	// logging.
	SlowQueryThreshold time.Duration
}

// applyPoolLimits bounds the connection pool. Left unbounded, a burst can open
// arbitrarily many Postgres connections, each consuming client- and server-side
// memory; the cap trades a little queueing for a predictable ceiling.
func applyPoolLimits(sqldb *sql.DB, cfg *Config) {
	if cfg.MaxOpenConns > 0 {
		sqldb.SetMaxOpenConns(cfg.MaxOpenConns)
	}
	if cfg.MaxIdleConns > 0 {
		sqldb.SetMaxIdleConns(cfg.MaxIdleConns)
	}
	if cfg.ConnMaxLifetime > 0 {
		sqldb.SetConnMaxLifetime(cfg.ConnMaxLifetime)
	}
	if cfg.ConnMaxIdleTime > 0 {
		sqldb.SetConnMaxIdleTime(cfg.ConnMaxIdleTime)
	}
}

// checkRoleConnLimitHeadroom warns, once at startup, when this process's
// MaxOpenConns alone is enough to exhaust the connecting role's
// rolconnlimit — before any other process sharing the role (other replicas,
// migrations, a debugging session, a rolling-deploy surge pod) opens even one
// connection. rolconnlimit <= 0 means unlimited, so no warning is possible or
// needed. A single process cannot know the fleet size, so this is a signal,
// not a hard failure: any query error (including permission errors on
// pg_roles/pg_stat_activity, which some managed Postgres setups restrict) is
// swallowed silently — this must never fail startup. See spec 2026-07-05-09
// (D3).
func checkRoleConnLimitHeadroom(ctx context.Context, bunDB *bun.DB, maxOpenConns int) {
	if maxOpenConns <= 0 {
		return // Unbounded pool: nothing to compare against rolconnlimit.
	}

	var rolConnLimit int
	if err := bunDB.NewSelect().
		ColumnExpr("rolconnlimit").
		TableExpr("pg_roles").
		Where("rolname = current_user").
		Scan(ctx, &rolConnLimit); err != nil {
		return // Permission error or transient failure: skip silently.
	}

	if rolConnLimit <= 0 || maxOpenConns < rolConnLimit {
		return // Unlimited role, or this process's ceiling fits comfortably.
	}

	var currentUsage int
	if err := bunDB.NewSelect().
		ColumnExpr("count(*)").
		TableExpr("pg_stat_activity").
		Where("usename = current_user").
		Scan(ctx, &currentUsage); err != nil {
		return // Same fallback: never block startup on this diagnostic.
	}

	slog.WarnContext(ctx, roleConnLimitHeadroomWarning,
		"maxOpenConns", maxOpenConns,
		"rolConnLimit", rolConnLimit,
		"currentUsage", currentUsage,
		"hint", "rolconnlimit must cover every process sharing this role "+
			"(API pods + region workers + migrations + rolling-deploy surge pods) plus operator headroom")
}

// Service implements db.Service for PostgreSQL.
type Service struct {
	*sqlbase.Store

	db        *bun.DB
	embedded  *embeddedpg.Instance
	reset     bool   // Reset database before migrations
	runMode   string // Run mode (test, demo, etc.)
	guardMode migrationguard.Mode

	// migrations overrides the embedded migration files (same-package tests only).
	migrations fs.FS

	// compactFailpoint, when non-nil, is invoked inside CompactResults after the
	// rollup upsert and before the source delete. It exists only so same-package
	// tests can prove the transaction rolls the upsert back when a later step
	// fails; production never sets it.
	compactFailpoint func(context.Context) error
}

// roleConnLimitHeadroomWarning is logged once at startup when the configured
// pool ceiling for this process alone can already exhaust the shared Postgres
// role's connection limit. See checkRoleConnLimitHeadroom.
const roleConnLimitHeadroomWarning = "Postgres role connection limit may be too low for this pool size"

// Compile-time assertion that Service implements db.Service.
var _ db.Service = (*Service)(nil)

// New creates a new PostgreSQL service with an external database.
func New(ctx context.Context, cfg *Config) (*Service, error) {
	if cfg.Embedded {
		// Only the Postgres test suites reach this branch: the
		// postgres-embedded database type was removed from the server.
		//
		// cfg's pool fields (MaxOpenConns, MaxIdleConns, ConnMaxLifetime,
		// ConnMaxIdleTime) are ignored on this branch ON PURPOSE: NewEmbedded
		// applies its own fixed, conservative bound (see applyPoolLimits call
		// there) sized against the embedded Postgres server's own
		// max_connections=10, which this same process also starts and
		// controls. That ceiling, not whatever a caller happened to set on
		// Config, is the binding constraint — honoring a larger
		// cfg.MaxOpenConns here would just reopen the 53300 "too many clients
		// already" failure the fixed bound exists to prevent. Raising
		// embedded throughput requires raising both the client pool bound
		// (NewEmbedded's applyPoolLimits call) and the server's
		// max_connections together; changing only one reintroduces the bug in
		// one direction or the other. So silently dropping cfg's pool fields
		// is intentional rather than an oversight. (It used to be an
		// oversight: see spec 2026-09-04-04, including its amendment — this
		// is a real production code path, not test-only.)
		suite := cfg.RunMode
		if suite == "" {
			suite = "app"
		}

		svc, err := NewEmbedded(ctx, suite, cfg.Port, cfg.LogSQL, cfg.RunMode, cfg.Reset, cfg.SlowQueryThreshold)
		if err != nil {
			return nil, err
		}

		// NewEmbedded's signature is shared with several test callers that
		// all want the strict default, so GuardMode travels via the returned
		// Service instead of an extra positional parameter.
		svc.guardMode = cfg.GuardMode

		return svc, nil
	}

	if SocketOverridesAuthorityHost(cfg.DSN) {
		// pg_hba.conf matches `local` and `host` connections differently: say
		// which one this DSN gets rather than switching silently.
		slog.InfoContext(ctx, "Postgres DSN has both a host and a host= socket parameter: connecting via the Unix socket")
	}

	installDriverLogger()

	opts := []pgdriver.Option{pgdriver.WithDSN(DriverDSN(cfg.DSN))}
	if cfg.ReadTimeout > 0 {
		opts = append(opts, pgdriver.WithReadTimeout(cfg.ReadTimeout))
	}

	sqldb := sql.OpenDB(pgdriver.NewConnector(opts...))
	applyPoolLimits(sqldb, cfg)
	bunDB := bun.NewDB(sqldb, pgdialect.New())

	// Query hook is always installed: it emits Prometheus histograms
	// (solidping_db_query_duration_seconds) regardless of cfg.LogSQL.
	bunDB.AddQueryHook(sloghook.New(cfg.LogSQL, backendLabel, cfg.SlowQueryThreshold))

	// Expose connection-pool stats via /metrics. Idempotent per backend.
	prommetrics.RegisterDB(sqldb, backendLabel)

	// Startup-only headroom check (D3, spec 2026-07-05-09): warn if this
	// process's pool ceiling alone can exhaust the role's connection limit.
	// Best-effort — never fails startup.
	checkRoleConnLimitHeadroom(ctx, bunDB, cfg.MaxOpenConns)

	return &Service{
		Store:     sqlbase.New(bunDB),
		db:        bunDB,
		reset:     cfg.Reset,
		runMode:   cfg.RunMode,
		guardMode: cfg.GuardMode,
	}, nil
}

// NewEmbedded creates a new PostgreSQL service with an embedded server (for
// testing). suite labels the embedded-postgres data directory for debugging
// (e.g. "test", "notifier") — the directory itself, its owner marker, the
// startup sweep, and the parent-death watchdog are all owned by the
// embeddedpg package; callers no longer manage their own data directory.
// embeddedReadTimeout bounds how long NewEmbedded's connections wait for a
// reply from the local embedded server (see the comment at its use).
const embeddedReadTimeout = time.Minute

func NewEmbedded(
	_ context.Context, suite string, port uint32, logSQL bool, runMode string, reset bool,
	slowQueryThreshold time.Duration,
) (*Service, error) {
	// contextcheck: the watchdog subprocess embeddedpg.Start spawns is
	// intentionally detached from any request/caller context — it must
	// outlive it.
	inst, err := embeddedpg.Start(&embeddedpg.Options{ //nolint:contextcheck
		Suite: suite,
		Port:  port,
		StartParameters: map[string]string{
			"dynamic_shared_memory_type": "posix",
			"shared_buffers":             "128kB",
			"max_connections":            "10",
		},
	})
	if err != nil {
		return nil, fmt.Errorf("failed to start embedded postgres: %w", err)
	}

	// Wait for server to be ready
	time.Sleep(1 * time.Second)

	// pgdriver's default 10 s read timeout is a network guard; this server is a
	// local child process, so a slow answer means a loaded machine, not a lost
	// peer. The Postgres test layer runs packages concurrently, and an EXPLAIN
	// ANALYZE that takes 10 s alone crossed that line under load and failed
	// with "i/o timeout" (2026-10-11).
	installDriverLogger()

	sqldb := sql.OpenDB(pgdriver.NewConnector(
		pgdriver.WithDSN(inst.DSN()),
		pgdriver.WithReadTimeout(embeddedReadTimeout),
	))

	// Bound the pool by default: the embedded server above is started with
	// max_connections=10, three of which Postgres reserves for superusers,
	// leaving 7 available. Left unbounded (database/sql's default is
	// unlimited), a 50-goroutine concurrency test asks for ~50 backends and
	// everything past the 7th is refused with `53300 sorry, too many clients
	// already` — a test-infrastructure failure that reads exactly like a
	// product bug (spec 2026-09-04-04). Reuse applyPoolLimits, the same
	// function the non-embedded New path uses, so there is exactly one place
	// that bounds a pool. NewEmbedded's positional signature is shared by many
	// callers and intentionally not widened for this — the default lives here
	// instead of another parameter; a caller needing a different bound can
	// still call sqldb.SetMaxOpenConns via the returned Service's DB().
	applyPoolLimits(sqldb, &Config{MaxOpenConns: 5, MaxIdleConns: 2})

	bunDB := bun.NewDB(sqldb, pgdialect.New())

	// Query hook is always installed for metrics; verbose slog logging is opt-in.
	bunDB.AddQueryHook(sloghook.New(logSQL, backendLabel, slowQueryThreshold))

	// Expose connection-pool stats via /metrics. Idempotent per backend.
	prommetrics.RegisterDB(sqldb, backendLabel)

	return &Service{
		Store:    sqlbase.New(bunDB),
		db:       bunDB,
		embedded: inst,
		reset:    reset,
		runMode:  runMode,
	}, nil
}

// Initialize sets up the database schema using migrations.
func (s *Service) Initialize(ctx context.Context) error {
	// Reset database if requested and in test/demo mode
	if s.reset && (s.runMode == runModeTest || s.runMode == runModeDemo) {
		if err := s.resetDatabase(ctx); err != nil {
			return fmt.Errorf("failed to reset database: %w", err)
		}
	}

	migrations := migrate.NewMigrations()
	if err := migrations.Discover(s.migrationFS()); err != nil {
		return fmt.Errorf("failed to discover migrations: %w", err)
	}

	guard, err := newMigrationGuard(s.db, s.migrationFS())
	if err != nil {
		return err
	}

	runner := newLockRetryMigrator(s.db, migrations)
	if initErr := runner.migrator.Init(ctx); initErr != nil {
		return fmt.Errorf("failed to init migrator: %w", initErr)
	}

	// Verify (and, on a database that predates the guard, backfill) what is
	// already applied BEFORE migrating: a migration rewritten after it was
	// applied must fail the boot, not be silently skipped (spec 2026-08-18-02).
	mismatches, err := guard.Reconcile(ctx, s.guardMode)
	if err != nil {
		return err
	}

	if applyErr := s.guardMode.Apply(mismatches); applyErr != nil {
		return applyErr
	}

	migrationguard.LogMismatches(ctx, mismatches)

	if migrateErr := runner.migrate(ctx); migrateErr != nil {
		return migrateErr
	}

	if dataErr := db.RunMigrationDataSteps(ctx, s.db); dataErr != nil {
		return dataErr
	}

	// Record what this boot just applied.
	mismatches, err = guard.Reconcile(ctx, s.guardMode)
	if err != nil {
		return err
	}

	if applyErr := s.guardMode.Apply(mismatches); applyErr != nil {
		return applyErr
	}

	return nil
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
		{Name: "027", Checksum: "7e1a1bc2901cc6f1cd971bd0ac64e2724bfdcd366cad96a6b80483eb4ea0dd1a", Covers: []string{"028"}},
	}
}

// migrationFS returns the migration files: the embedded ones, or a test override.
func (s *Service) migrationFS() fs.FS {
	if s.migrations != nil {
		return s.migrations
	}

	return migrationsFS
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

// resetDatabase drops all tables in the database.
func (s *Service) resetDatabase(ctx context.Context) error {
	slog.InfoContext(ctx, "Resetting PostgreSQL database: dropping all tables")

	// Drop all tables in the public schema
	_, err := s.db.ExecContext(ctx, `
		DO $$ DECLARE
			r RECORD;
		BEGIN
			FOR r IN (SELECT tablename FROM pg_tables WHERE schemaname = 'public') LOOP
				EXECUTE 'DROP TABLE IF EXISTS ' || quote_ident(r.tablename) || ' CASCADE';
			END LOOP;
		END $$;
	`)
	if err != nil {
		return fmt.Errorf("failed to drop tables: %w", err)
	}

	slog.InfoContext(ctx, "Database reset complete")

	return nil
}

// Close closes the database connection and stops embedded server if running.
func (s *Service) Close() error {
	if err := s.db.Close(); err != nil {
		return err
	}

	if s.embedded != nil {
		return s.embedded.Stop()
	}

	return nil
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

		query = query.Set("totp_recovery_codes = ?::jsonb", string(codesJSON))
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

	return query.Set("preferences = ?::jsonb", string(prefsJSON)), nil
}

func (s *Service) GetOrganizationMember(ctx context.Context, uid string) (*models.OrganizationMember, error) {
	// uid is a uuid-typed column: Postgres refuses any other value instead of
	// matching no row, and the UID comes straight from the URL.
	if !db.IsCanonicalUID(uid) {
		return nil, sql.ErrNoRows
	}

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
			Where("user_uid::text = ?", member.UserUID).
			Where("org_uid::text = ?", member.OrganizationUID).
			Exec(ctx); err != nil {
			return fmt.Errorf("delete notification routes: %w", err)
		}

		res, err := tx.NewUpdate().
			Model((*models.UserContact)(nil)).
			Where("user_uid::text = ?", member.UserUID).
			Where("organization_uid::text = ?", member.OrganizationUID).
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
		Where("?TableAlias.config->>'token' = ?", token).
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
// references the given SSH check as their tunnel. The JSONB key is queried
// directly (`config->>'tunnelCheckUid'`) — the reference lives on the public
// side of the config split, never in the encrypted private side, precisely so
// it stays queryable.
func (s *Service) ListChecksByTunnelCheckUID(
	ctx context.Context, orgUID, tunnelCheckUID string,
) ([]*models.Check, error) {
	var checks []*models.Check

	if err := s.db.NewSelect().
		Model(&checks).
		Where("organization_uid = ?", orgUID).
		Where("deleted_at IS NULL").
		Where("config->>? = ?", checkerdef.TunnelCheckUIDConfigKey, tunnelCheckUID).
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
		Where("config->>'connectionUid' = ?", connectionUID).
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
		Where("config->>? = ?", checkerdef.BrokerCheckUIDConfigKey, brokerCheckUID).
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
// not by this key.
//
// Forced to COLLATE "C": Postgres's default database collation is locale-aware
// (e.g. en_US.UTF-8, via ICU/glibc) and does NOT guarantee the sentinel's
// U+FFFF noncharacter bytes compare greater than ordinary hostname text —
// under that collation the sentinel sorted FIRST instead of last, silently
// breaking the "none of host/url/target sorts last" contract (caught by
// TestListChecksSortByTargetHostOrdering_Postgres). "C" collation is always a
// raw byte comparison, matching SQLite's default (non-locale) BINARY
// collation, so both stores behave identically — the reason this is NOT kept
// byte-identical in spirit to the sqlite twin's raw expression the way
// GroupSortKeyExpr is (that one is numeric and has no collation to fight).
const targetHostSortKeyExpr = `(COALESCE(` +
	`NULLIF(config->>'host', ''), NULLIF(config->>'url', ''), NULLIF(config->>'target', ''), ` +
	`'￿￿￿￿￿￿￿￿￿￿') COLLATE "C")`

// attentionNameKeyExpr is the second sort=attention key (the first one is
// sqlbase.AttentionBucketExpr): the row label compared without case. Forced to
// COLLATE "C" for the same reason as targetHostSortKeyExpr: the default database
// collation is locale-aware, SQLite compares bytes, and both stores must return
// the same order. The case is folded with translate() on ASCII letters only:
// SQLite's LOWER() leaves non-ASCII letters alone while PostgreSQL's would fold
// them ("É" to "é"), and the key must be the same string on both stores.
const attentionNameKeyExpr = `(translate(COALESCE(NULLIF(name, ''), slug, ''), ` +
	`'ABCDEFGHIJKLMNOPQRSTUVWXYZ', 'abcdefghijklmnopqrstuvwxyz') COLLATE "C")`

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

//nolint:cyclop // long but flat: one branch per optional column
func (s *Service) updateCheck(ctx context.Context, idb bun.IDB, uid string, update *models.CheckUpdate) error {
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

	query = applyPlacementPg(query, update)
	query = applyAdaptiveAndIncidentTrackingPg(query, update)

	switch {
	case update.ClearEscalationPolicyUID:
		query = query.Set("escalation_policy_uid = NULL")
	case update.EscalationPolicyUID != nil:
		query = query.Set("escalation_policy_uid = ?", *update.EscalationPolicyUID)
	}

	_, err := query.Exec(ctx)

	return err
}

// applyPlacementPg sets the region list and the placement-intent columns
// (spec 2026-09-25-06).
func applyPlacementPg(query *bun.UpdateQuery, update *models.CheckUpdate) *bun.UpdateQuery {
	if update.Regions != nil {
		query = query.Set("regions = ?", pgdialect.Array(*update.Regions))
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
		query = query.Set("region_pool = ?", pgdialect.Array(*update.RegionPool))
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

	return query
}

// applyAdaptiveAndIncidentTrackingPg sets the adaptive-resolution and
// time-based incident-tracking columns on an UpdateCheck query. Extracted
// from UpdateCheck to keep that function under the funlen lint cap.
func applyAdaptiveAndIncidentTrackingPg(
	query *bun.UpdateQuery, update *models.CheckUpdate,
) *bun.UpdateQuery {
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

	return applyDegradedFieldsPg(query, update)
}

// applyDegradedFieldsPg sets the degraded-detection configuration and the two
// evaluator-owned state columns (spec 2026-09-22-03). Every one of them is
// explicitly pointer-gated: a PATCH that does not mention degraded_failures must
// not rewrite it, and the evaluator's stamp writes must not disturb the config.
func applyDegradedFieldsPg(query *bun.UpdateQuery, update *models.CheckUpdate) *bun.UpdateQuery {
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

	var written bool

	err = s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		res, execErr := tx.NewRaw(
			"UPDATE checks SET config = jsonb_set(COALESCE(config, '{}'::jsonb), '{baseline}', "+
				"(CASE WHEN jsonb_typeof(config->'baseline') = 'object' THEN config->'baseline' "+
				"ELSE '{}'::jsonb END) || jsonb_build_object(?::text, ?::jsonb)), updated_at = ? "+
				"WHERE uid = ? AND deleted_at IS NULL AND config->>'detect_changes' = 'true' "+
				"AND (CASE WHEN jsonb_typeof(config->'baseline'->?::text) = 'array' "+
				"THEN jsonb_array_length(config->'baseline'->?::text) ELSE 0 END) = 0",
			key, string(encoded), time.Now(), checkUID, key, key,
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
			Where("uid = ?", checkUID).Where("deleted_at IS NULL").
			For("UPDATE")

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
// sorted by usage count DESC then key ASC. Filters by case-insensitive prefix
// on key when query != "". Excludes orphaned (un-attached) labels.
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
		stmt = stmt.Where("label.key ILIKE ?", query+"%")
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
// the org, sorted by usage count DESC then value ASC. Filters by
// case-insensitive prefix on value when query != "". Excludes orphaned labels.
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
		stmt = stmt.Where("label.value ILIKE ?", query+"%")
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
// since. The migration-free idempotency backstop for inbound email (spec
// 2026-08-22-01); see the db.Service doc for why the caller must bound the
// window. `output->>'messageId'` is the JSONB twin of SQLite's json_extract.
//
// The leading organization_uid / check_uid / period_start clauses match
// results_raw_idx exactly, so the JSONB comparison only ever runs over the
// check's recent rows — it is not an index the planner can reach without the
// org column, which is why the caller passes one.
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
		Where("output->>'messageId' = ?", messageID).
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

func (s *Service) GetLastResultForChecks(
	ctx context.Context, orgUID string, checkUIDs []string,
) (map[string]*models.Result, error) {
	if len(checkUIDs) == 0 {
		return make(map[string]*models.Result), nil
	}

	var results []*models.Result

	// One index descent per check, instead of one scan of the org's whole raw
	// history. The driving side unnests the requested uids; the LATERAL side
	// is an (organization_uid, check_uid) equality lookup ordered by
	// period_start DESC LIMIT 1, which is exactly the leading-column shape of
	// results_raw_idx (organization_uid, check_uid, period_start desc) WHERE
	// period_type = 'raw' — so the index supplies both the filter and the
	// ordering and nothing is ever sorted.
	//
	// The former DISTINCT ON form could not use that index at scale: with a
	// check_uid IN (...) list covering most of the table the planner correctly
	// preferred a sequential scan, then sorted every matching raw row to disk
	// (spec 2026-08-09-07: 1690 ms and 24 MB of temp spill for 356 checks,
	// versus 47 ms and zero spill here). The returned rows are identical: the
	// newest raw row per requested check, at most one each.
	//
	// The status filter excludes only ResultStatusCreated (spec 2026-08-18-03):
	// a "created" row means an attempt started, not that the check was
	// checked, so it must never win "last checked" over an older terminal
	// row — or leave a fresh check reading "Last checked" at all when the only
	// row it has is its own creation marker (CreateCheck's one-time "Check
	// created" row, the observed source of the bug).
	//
	// ResultStatusRunning is deliberately NOT excluded here despite also being
	// a models.ResultStatus.IsLifecycleMarker() value: heartbeat checks
	// (handlers/heartbeat) use "running" as a legitimate, externally-reported,
	// possibly long-lived status — "the monitored job started and hasn't
	// pinged again yet" — that the API is meant to surface as the check's
	// current/last result, not hide (spec 2026-08-18-03 discovered this via
	// TestReceiveHeartbeat*RunningStatus regressing). Excluding it here would
	// wrongly hide a heartbeat's genuine "running" report. Nothing else in the
	// codebase ever writes a raw row with status=running, so this exclusion is
	// narrower than IsLifecycleMarker() on purpose, for this one call site
	// only — availability math (RawAvailability, the hour rollup, the
	// uptimebar union) is unaffected and still excludes Running via
	// IsLifecycleMarker() as before.
	//
	// A reaped row (ResultStatusAbandoned, written by the reaper) is
	// also deliberately NOT excluded: once terminal it is a legitimate, if
	// uninformative, last-checked entry. Only an OPEN `created` marker is
	// hidden here — "an attempt started" is not "the check was checked".
	query := `
		SELECT r.*
		FROM unnest(?::uuid[]) AS cu(uid)
		CROSS JOIN LATERAL (
			SELECT res.*
			FROM results AS res
			WHERE res.organization_uid = ?
				AND res.check_uid = cu.uid
				AND res.period_type = 'raw'
				AND (res.status IS NULL OR res.status != ?)
			ORDER BY res.period_start DESC
			LIMIT 1
		) AS r
	`

	err := s.db.NewRaw(query, pgdialect.Array(checkUIDs), orgUID, int(models.ResultStatusCreated)).Scan(ctx, &results)
	if err != nil {
		return nil, err
	}

	// Convert to map for easy lookup — the LATERAL LIMIT 1 already guarantees
	// at most one row per check_uid.
	resultMap := make(map[string]*models.Result)
	for _, result := range results {
		resultMap[result.CheckUID] = result
	}

	return resultMap, nil
}

// lastSignalForChecksQuery is the SQL behind GetLastSignalForChecks, kept as a
// package constant so the EXPLAIN test plans exactly what production runs.
//
// It is GetLastResultForChecks's query plus one predicate,
// `res.worker_uid IS NULL`, and that single predicate is the whole point
// (spec 2026-09-02-03). A passive check's raw history interleaves two kinds
// of row:
//
//   - SIGNAL rows, written at ingest by handlers/heartbeat's recordBeat and
//     handlers/emailcheck — neither constructor sets worker_uid or region;
//   - EVALUATION rows, written every period by
//     the jobs node's checkworker.PassiveEvaluator through DirectBackend.SubmitResult, which
//     always stamps worker_uid.
//
// The evaluator asks "when did the last beat land?". Answering it with the
// newest row of ANY origin makes the evaluator read its own previous output
// from the second tick after a beat onwards: `elapsed` then measures the gap
// between two consecutive evaluations (≈ period ± claim jitter) instead of
// the gap since the beat, so overdue detection is a coin flip, lastSignalAt
// reports the previous evaluation's timestamp, and the stale-run branch
// (elapsed > 2×period on a Running row) can never be reached because each
// evaluation re-anchors the Running timestamp on itself.
//
// A second predicate, on `output.evaluation`, backs the first up (spec
// 2026-09-25-04). Evaluations are written by the jobs node's
// checkworker.PassiveEvaluator, whose own workers row stamps worker_uid, but
// results.worker_uid is ON DELETE SET NULL: an evaluation whose worker row
// was deleted used to read back as a signal. Every evaluation row declares
// itself with `evaluation: true` and no ingest path ever writes it, so the
// pair holds even for those orphans. It is applied as the index is walked,
// like the worker_uid one.
//
// `created` is excluded for the same reason as in lastResult: CreateCheck's
// one-time "Check created" marker has no worker_uid either, and "the check
// was created" is not a signal. Reaper rows (ResultStatusAbandoned) are
// worker-written and drop out via the worker_uid predicate on their own.
//
// The descent rides results_raw_idx (organization_uid, check_uid,
// period_start desc) WHERE period_type = 'raw', which supplies the equality
// and the ordering but NOT the worker_uid predicate: that is applied as the
// index is walked, so the lookup costs one row visited per evaluation row
// written since the last signal. A check that is beating normally pays
// nothing (the newest raw row IS the beat); a check that has gone silent pays
// a walk that grows with its silence, bounded by raw retention.
//
// There is deliberately NO dedicated partial index on (…) WHERE
// worker_uid IS NULL, because measurement said the walk is not costing
// anything yet: on prod the walk depth was 0 (0.12 ms), and even the worst
// silent check on dev walked 1118 rows at 10.5 ms and 477 page reads. Weighed
// against another index on `results` — the hottest insert path in the
// product — that was not worth paying for one check. Revisit when passive
// checks are numerous or routinely silent for long stretches: the fix is one
// migration adding
//
//	create index results_raw_signal_idx
//	  on results (organization_uid, check_uid, period_start desc)
//	  where period_type = 'raw' and worker_uid is null;
//
// which is tiny (it holds only ingest rows and creation markers) and makes
// this lookup O(1) regardless of how long the check has been silent.
const lastSignalForChecksQuery = `
	SELECT r.*
	FROM unnest(?::uuid[]) AS cu(uid)
	CROSS JOIN LATERAL (
		SELECT res.*
		FROM results AS res
		WHERE res.organization_uid = ?
			AND res.check_uid = cu.uid
			AND res.period_type = 'raw'
			AND res.worker_uid IS NULL
			AND (res.status IS NULL OR res.status != ?)
			AND NOT coalesce(res.output @> '{"evaluation": true}'::jsonb, false)
		ORDER BY res.period_start DESC
		LIMIT 1
	) AS r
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

	err := s.db.NewRaw(lastSignalForChecksQuery, pgdialect.Array(checkUIDs), orgUID,
		int(models.ResultStatusCreated)).Scan(ctx, &results)
	if err != nil {
		return nil, err
	}

	// The LATERAL LIMIT 1 already guarantees at most one row per check_uid.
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

// withLiveCheckLock runs locked in a transaction that first takes a FOR SHARE
// lock on the check row, provided the check is not soft-deleted. It reports
// whether the check was live (false: locked was not called, no error).
//
// DeleteCheck's UPDATE checks takes the row's exclusive lock, so the two
// serialize: an open that arrives during a delete waits for its commit and
// then no longer sees a live row; a delete that arrives during an open waits
// for the open's commit, and its following incident UPDATE (a later statement,
// a fresh snapshot at READ COMMITTED) sees and resolves the new incident. A
// plain read before the insert, or an INSERT ... WHERE EXISTS, leaks an
// active incident on a deleted check (spec 2026-12-03-02).
//
// locked must only use tx: a write to the check row through the pool would wait on
// this very lock.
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
			Where("deleted_at IS NULL").
			For("SHARE")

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
		Where("resolution_type IS DISTINCT FROM ?", models.ResolutionTypeCheckDeleted).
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
			// The redundant `created_at >= cursor` bound is what lets the planner
			// start an index range scan at the cursor: the OR alone is opaque to
			// it and a stream far behind the head scanned (and discarded) every
			// older row (measured on 3M rows, spec 2026-12-16-07).
			cmpEq := cmp + "="
			query = query.Where("created_at "+cmpEq+" ?", *filter.CursorTimestamp).
				Where("(created_at "+cmp+" ? OR (created_at = ? AND uid "+cmp+" ?))",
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

	// The target is polymorphic, so it lives in the payload rather than in a
	// column of its own. jsonb's ->> is the Postgres half; the SQLite store
	// spells the identical predicate with json_extract.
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
					Where("payload->>'target_uid' = ?", filter.AlsoTargetUID)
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
					Where("lower(payload->>'email') = lower(?)", filter.OwnFailedLoginEmail)
			})
	})
}

// applyEventTargetFilters folds the polymorphic target predicates onto the
// query. Separate from applyEventFilters purely to keep both inside the
// cyclomatic-complexity budget; these are the ones that reach INTO the
// payload rather than into a column.
func applyEventTargetFilters(query *bun.SelectQuery, filter *models.ListEventsFilter) *bun.SelectQuery {
	if filter.TargetUID != nil {
		query = query.Where("payload->>'target_uid' = ?", *filter.TargetUID)
	}

	if filter.TargetType != nil {
		query = query.Where("payload->>'target_type' = ?", *filter.TargetType)
	}

	// One box, two things an operator might paste into it: the exact UID from
	// a URL, or the name they remember. ILIKE on the name half is what makes
	// the "name or UID" label true.
	if filter.TargetSearch != nil && *filter.TargetSearch != "" {
		query = query.WhereGroup(" AND ", func(group *bun.SelectQuery) *bun.SelectQuery {
			return group.
				WhereOr("payload->>'target_uid' = ?", *filter.TargetSearch).
				WhereOr("payload->>'target_name' ILIKE ? ESCAPE ?",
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
		Where("(expires_at IS NULL OR expires_at > NOW())")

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
		Where("(expires_at IS NULL OR expires_at > NOW())").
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
		Where("(expires_at IS NULL OR expires_at > NOW())").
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
// Postgres: the global rows have a NULL organization_uid, so the
// unique (organization_uid, key) constraint never fires for them and a
// SELECT … FOR UPDATE cannot lock a row that does not exist yet. The
// increment is therefore serialized per key with a transaction advisory lock
// (two-int4 form, class dblock.ClassGlobalCounter), released at commit.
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
		if _, err := tx.NewRaw("SELECT pg_advisory_xact_lock(?, hashtext(?))",
			dblock.ClassGlobalCounter, key).Exec(ctx); err != nil {
			return fmt.Errorf("lock counter %q: %w", key, err)
		}

		now := time.Now()

		var live []*models.StateEntry
		if err := tx.NewSelect().Model(&live).
			Where("organization_uid IS NULL").
			Where("key = ?", key).
			Where("deleted_at IS NULL").
			Where("(expires_at IS NULL OR expires_at > ?)", now).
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
		if _, err := tx.NewRaw("SELECT pg_advisory_xact_lock(?, hashtext(?))",
			dblock.ClassGlobalCounter, key).Exec(ctx); err != nil {
			return fmt.Errorf("lock counter %q: %w", key, err)
		}

		now := time.Now()

		var live []*models.StateEntry
		if err := tx.NewSelect().Model(&live).
			Where("organization_uid IS NULL").
			Where("key = ?", key).
			Where("deleted_at IS NULL").
			Where("(expires_at IS NULL OR expires_at > ?)", now).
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
		if _, err := tx.NewRaw("SELECT pg_advisory_xact_lock(?, hashtext(?))",
			dblock.ClassGlobalCounter, key).Exec(ctx); err != nil {
			return fmt.Errorf("lock counter %q: %w", key, err)
		}

		now := time.Now()

		var live []*models.StateEntry
		if err := tx.NewSelect().Model(&live).
			Where("organization_uid IS NULL").
			Where("key = ?", key).
			Where("deleted_at IS NULL").
			Where("(expires_at IS NULL OR expires_at > ?)", now).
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
// Postgres: every counter row is created if missing (ON CONFLICT DO NOTHING),
// then locked with SELECT … FOR UPDATE in key order, so concurrent admissions
// on the same counter queue behind each other and each sees the previous one's
// write.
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
			query = query.For("UPDATE")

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
		Where("expires_at < NOW()").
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

	err := s.db.NewSelect().
		Model(conn).
		Where("organization_uid = ?", orgUID).
		Where("type = ?", connType).
		Where("settings->>? = ?", propertyName, propertyValue).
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

	err := s.db.NewSelect().
		Model(&conns).
		Where("type = ?", connType).
		Where("settings->>? = ?", propertyName, propertyValue).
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
func applyStatusPagePublicationColumnsPg(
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

	query = applyStatusPagePublicationColumnsPg(query, update)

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
// whole-column Settings overwrite target the SAME column. Postgres refuses two
// assignments to one column in a single UPDATE, so when both are present the
// flag is folded into the value in Go and written once — which makes the
// illegal statement unreachable rather than merely unlikely.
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

	return query.Set(brandingSettingsMergePG, models.HideBrandingSectionPatch(*update.HideBranding))
}

// brandingSettingsMergePG is the two-level JSON merge that writes the
// `branding` section without touching its siblings.
//
// The nesting is load-bearing. A one-level `settings || '{"branding": ...}'`
// would REPLACE the whole branding object — the same last-write-wins clobber
// this merge exists to avoid, just one level down. `||` is shallow in Postgres,
// so the inner concatenation has to be spelled out.
const brandingSettingsMergePG = "settings = settings || jsonb_build_object(" +
	"'branding', coalesce(settings->'branding', '{}'::jsonb) || ?::jsonb)"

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
	patch, err := update.BrandingPatchJSON()
	if err != nil {
		return err
	}

	_, err = s.db.NewUpdate().
		Model((*models.StatusPage)(nil)).
		Set(brandingSettingsMergePG, patch).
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
		query = query.Set("settings = settings || ?::jsonb", update.Settings.PatchJSON())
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
// the same implementation works against SQLite.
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
// TWO tier-aligned SQL aggregates, run concurrently, mirroring uptimebar's split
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

	tiers := orgAvailabilityTiers(s.db, orgUID, checkScope, now.Add(-widest), now)

	for _, window := range windows {
		since := now.Add(-window)

		for i := range tiers {
			tiers[i].query = tiers[i].addWindow(tiers[i].query, since)
		}
	}

	sums, err := scanAvailabilityTiers(ctx, tiers, len(windows))
	if err != nil {
		return nil, err
	}

	for idx := range windows {
		lo, hi := 2*idx, 2*idx+1
		out[idx] = models.AvailabilityCounts{
			Success:      sums[tierRollup][lo] + sums[tierRaw][lo],
			Total:        sums[tierRollup][hi] + sums[tierRaw][hi],
			MaintSuccess: sums[tierRollupMaint][lo] + sums[tierRawMaint][lo],
			MaintTotal:   sums[tierRollupMaint][hi] + sums[tierRawMaint][hi],
		}
	}

	return out, nil
}

// The four aggregates behind GetOrgAvailability, in orgAvailabilityTiers order.
const (
	tierRollup = iota
	tierRaw
	tierRollupMaint
	tierRawMaint
)

// availabilityTier is one aggregate of GetOrgAvailability: its base query and
// how it adds the (success, total) pair of one window.
type availabilityTier struct {
	name      string
	query     *bun.SelectQuery
	addWindow func(query *bun.SelectQuery, since time.Time) *bun.SelectQuery
}

// orgAvailabilityTiers builds GetOrgAvailability's four aggregates over
// [start, end). Each rides its own partial covering index, so each is an
// index-only scan:
//
//   - rollup / raw: every countable row (results_aggregated_org_period_idx /
//     results_raw_org_period_idx, migration 048);
//   - rollup / raw maintenance: the subset recorded during an active
//     maintenance window (results_aggregated_org_maint_idx /
//     results_raw_org_maint_idx, migration 057), tiny next to the others.
//
// The maintenance subset is read by its own queries rather than as more sums
// of the first two: those would need the maintenance columns, which the 048
// indexes do not carry, and turn both index-only scans into heap scans. Whether
// the subset counts is the caller's uptimebar.Policy (spec 2026-12-10-01).
func orgAvailabilityTiers(
	db bun.IDB, orgUID string, checkScope any, start, end time.Time,
) []availabilityTier {
	base := func(rawTier bool) *bun.SelectQuery {
		query := db.NewSelect().
			TableExpr("results").
			Where("organization_uid = ?", orgUID).
			Where("period_start >= ?", start).
			Where("period_start < ?", end)

		// A check subset (GetChecksAvailability, or the sub-select of
		// GetMatchingChecksAvailability) still rides the same indexes: they
		// all start with (organization_uid, check_uid).
		if checkScope != nil {
			query = query.Where("check_uid IN (?)", checkScope)
		}

		if rawTier {
			// Same rows the CASE sums skip; stated so the partial index is eligible.
			return query.Where("period_type = ?", models.PeriodTypeRaw).
				Where("status NOT IN (?, ?, ?)", int(models.ResultStatusCreated),
					int(models.ResultStatusRunning), int(models.ResultStatusAbandoned))
		}

		return query.Where("period_type != ?", models.PeriodTypeRaw)
	}

	rollupSums := func(success, total string) func(*bun.SelectQuery, time.Time) *bun.SelectQuery {
		return func(query *bun.SelectQuery, since time.Time) *bun.SelectQuery {
			return query.
				ColumnExpr("COALESCE(SUM(CASE WHEN period_start >= ? THEN "+success+" ELSE 0 END), 0)", since).
				ColumnExpr("COALESCE(SUM(CASE WHEN period_start >= ? THEN "+total+" ELSE 0 END), 0)", since)
		}
	}

	rawSums := func(query *bun.SelectQuery, since time.Time) *bun.SelectQuery {
		return query.
			ColumnExpr(
				"COALESCE(SUM(CASE WHEN period_start >= ? AND status IN (?, ?) THEN 1 ELSE 0 END), 0)",
				since, int(models.ResultStatusUp), int(models.ResultStatusWarning),
			).
			ColumnExpr("COALESCE(SUM(CASE WHEN period_start >= ? THEN 1 ELSE 0 END), 0)", since)
	}

	return []availabilityTier{
		tierRollup: {
			name: "rollup",
			// Redundant for the sums (a row without checks adds 0) but it is what
			// makes the partial results_aggregated_org_period_idx eligible.
			query:     base(false).Where("total_checks > 0"),
			addWindow: rollupSums("successful_checks", "total_checks"),
		},
		tierRaw: {name: "raw", query: base(true), addWindow: rawSums},
		tierRollupMaint: {
			name:      "rollup maintenance",
			query:     base(false).Where("maintenance_checks > 0"),
			addWindow: rollupSums("maintenance_successful_checks", "maintenance_checks"),
		},
		tierRawMaint: {
			name:      "raw maintenance",
			query:     base(true).Where("maintenance = ?", true),
			addWindow: rawSums,
		},
	}
}

// scanAvailabilityTiers runs GetOrgAvailability's aggregates concurrently and
// returns each one's sums (two per window). They are independent scans of
// `results`: on a large org the first two take seconds
// (fclairamb/solidping-business#140), and the wait is their max, not their sum.
func scanAvailabilityTiers(ctx context.Context, tiers []availabilityTier, windows int) ([][]int64, error) {
	sums := make([][]int64, len(tiers))
	group, groupCtx := errgroup.WithContext(ctx)

	for i := range tiers {
		sums[i] = make([]int64, 2*windows)
		dest := make([]any, 0, 2*windows)

		for j := range sums[i] {
			dest = append(dest, &sums[i][j])
		}

		group.Go(func() error {
			if err := tiers[i].query.Scan(groupCtx, dest...); err != nil {
				return fmt.Errorf("get org %s availability: %w", tiers[i].name, err)
			}

			return nil
		})
	}

	if err := group.Wait(); err != nil {
		return nil, err
	}

	return sums, nil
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
		query = query.Where("name ILIKE ?", "%"+filter.Q+"%")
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
		Where("details->>'checkUid' = ?", checkUID).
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
			" WHERE e.uid::text = substr(?TableAlias.topic, ?, 36)"+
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
