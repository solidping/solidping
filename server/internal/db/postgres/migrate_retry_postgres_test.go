package postgres

import (
	"context"
	"io/fs"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/testsupport"
)

// TestMigrationRetriesOnLockConflict_Postgres: a rollout migrates while the
// previous version still works on the same tables. A migration that cannot lock
// check_jobs gives up the locks it holds, then succeeds once the other
// transaction ends.
//
//nolint:tparallel // the cases migrate the same database, in order
func TestMigrationRetriesOnLockConflict_Postgres(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("skipping embedded-postgres test in -short mode")
	}

	ctx := t.Context()
	r := require.New(t)

	svc, err := New(ctx, &Config{Embedded: true, Port: testsupport.FreePort(t), RunMode: runModeTest})
	if err != nil {
		testsupport.PostgresUnavailable(t, err)
	}

	t.Cleanup(func() { _ = svc.Close() })

	if initErr := svc.Initialize(ctx); initErr != nil {
		testsupport.PostgresInitFailed(t, initErr)
	}

	fsys := fstest.MapFS{}

	r.NoError(fs.WalkDir(migrationsFS, "migrations", func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return walkErr
		}

		data, readErr := fs.ReadFile(migrationsFS, path)
		fsys[path] = &fstest.MapFile{Data: data}

		return readErr
	}))

	cases := []struct {
		name      string
		migration string
		// deadlock: the transaction that blocks the migration then needs workers
		// itself. Otherwise an unrelated query does, and only lock_timeout helps.
		deadlock bool
	}{
		{name: "deadlock", migration: "900", deadlock: true},
		{name: "lock timeout", migration: "901"},
	}

	//nolint:paralleltest // see above
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r = require.New(t)
			column := "lock_retry_" + tc.migration

			// Locks workers first, then waits for check_jobs.
			fsys["migrations/"+tc.migration+"_test_lock_retry.tx.up.sql"] = &fstest.MapFile{Data: []byte(
				"alter table workers add column " + column + " text;\n" +
					"--bun:split\nalter table check_jobs add column " + column + " text;")}
			svc.migrations = fsys

			claim, err := svc.DB().BeginTx(ctx, nil)
			r.NoError(err)

			defer func() { _ = claim.Rollback() }()

			// The migration's deadlock check fires first, so it is the victim.
			_, err = claim.ExecContext(ctx, "set local deadlock_timeout = '60s'")
			r.NoError(err)
			_, err = claim.ExecContext(ctx, "lock table check_jobs in row exclusive mode")
			r.NoError(err)

			migrated := make(chan error, 1)

			go func() { migrated <- svc.Initialize(ctx) }()

			r.Eventually(func() bool {
				var waiting int

				scanErr := svc.DB().QueryRowContext(ctx, "select count(*) from pg_locks "+
					"where relation = 'check_jobs'::regclass and not granted").Scan(&waiting)

				return scanErr == nil && waiting == 1
			}, 30*time.Second, 20*time.Millisecond, "the migration never waited for check_jobs")

			// The migration now holds workers: this waits until it gives up.
			stepCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()

			const needsWorkers = "select 1 from workers for key share"
			if tc.deadlock {
				_, err = claim.ExecContext(stepCtx, needsWorkers)
			} else {
				_, err = svc.DB().ExecContext(stepCtx, needsWorkers)
			}

			r.NoError(err, "the migration must release workers")

			select {
			case initErr := <-migrated:
				r.Failf("migration ended early", "while check_jobs was still locked: %v", initErr)
			default:
			}

			r.NoError(claim.Commit())
			r.NoError(<-migrated)

			var recorded, columns int

			r.NoError(svc.DB().QueryRowContext(ctx,
				"select count(*) from bun_migrations where name = ?", tc.migration).Scan(&recorded))
			r.Equal(1, recorded)
			r.NoError(svc.DB().QueryRowContext(ctx,
				"select count(*) from information_schema.columns where column_name = ?", column).Scan(&columns))
			r.Equal(2, columns)
		})
	}

	r = require.New(t)

	// The timeout must not leak into the pooled connections.
	var lockTimeout string

	r.NoError(svc.DB().QueryRowContext(ctx, "show lock_timeout").Scan(&lockTimeout))
	r.Equal("0", lockTimeout)
}
