package postgres

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/migrate"

	"github.com/fclairamb/solidping/server/internal/db/dbfault"
)

const (
	// migrationLockTimeout bounds how long a statement of a transactional
	// migration waits for a lock. The transaction may already hold ACCESS
	// EXCLUSIVE on other tables, which blocks the processes still running the
	// previous version. It must stay below pgdriver's 10 s read timeout.
	migrationLockTimeout = 3 * time.Second

	// migrationMaxAttempts is how many times one migration may start before a
	// lock conflict fails the boot.
	migrationMaxAttempts = 6

	// The pause between two attempts doubles from the first value to the second.
	// It is what lets the blocked queries go through.
	migrationRetryMinDelay = time.Second
	migrationRetryMaxDelay = 5 * time.Second
)

// lockRetryMigrator runs the migrations next to processes that still use the
// tables. A transactional migration that cannot get a lock, or that Postgres
// cancels to break a deadlock, rolls back, releases its locks and starts again.
//
// A migration outside a transaction keeps the server's lock_timeout and is not
// retried: CREATE INDEX CONCURRENTLY waits for older transactions by design, and
// the statements that already ran would not be undone.
type lockRetryMigrator struct {
	migrator *migrate.Migrator

	// The migration being run, set by beforeMigration.
	current       string
	transactional bool
	attempt       int
}

func newLockRetryMigrator(db *bun.DB, migrations *migrate.Migrations) *lockRetryMigrator {
	runner := &lockRetryMigrator{}

	// Mark a migration applied only once it succeeded (spec 2026-10-13-01). A
	// migration that failed half way is retried on the next boot; statements
	// that already ran may then fail with "already exists", a loud startup error
	// naming the migration instead of a silently missing column.
	runner.migrator = migrate.NewMigrator(db, migrations,
		migrate.WithMarkAppliedOnSuccess(true),
		migrate.BeforeMigration(runner.beforeMigration))

	return runner
}

// beforeMigration runs on the connection of each migration, just before it.
func (m *lockRetryMigrator) beforeMigration(ctx context.Context, conn bun.IConn, migration *migrate.Migration) error {
	if migration.Name != m.current {
		m.current = migration.Name
		m.attempt = 0
	}

	m.attempt++

	_, m.transactional = conn.(bun.Tx)
	if !m.transactional {
		return nil
	}

	// SET LOCAL ends with the transaction: the pooled connection is unchanged.
	if _, err := conn.ExecContext(ctx,
		fmt.Sprintf("set local lock_timeout = %d", migrationLockTimeout.Milliseconds())); err != nil {
		return fmt.Errorf("failed to set lock_timeout: %w", err)
	}

	return nil
}

// migrate runs the pending migrations. A retry resumes at the migration that
// failed: the ones before it are recorded as applied.
func (m *lockRetryMigrator) migrate(ctx context.Context) error {
	for {
		_, err := m.migrator.Migrate(ctx)
		if err == nil {
			return nil
		}

		if !m.transactional || !dbfault.IsLockConflict(err) || m.attempt >= migrationMaxAttempts {
			return fmt.Errorf("failed to run migrations: %w", err)
		}

		delay := min(migrationRetryMinDelay<<(m.attempt-1), migrationRetryMaxDelay)

		slog.WarnContext(ctx, "Migration blocked by a lock: rolled back, retrying",
			"migration", m.current, "attempt", m.attempt, "max_attempts", migrationMaxAttempts,
			"retry_in", delay.String(), "error", err)

		select {
		case <-ctx.Done():
			return fmt.Errorf("failed to run migrations: %w", ctx.Err())
		case <-time.After(delay):
		}
	}
}
