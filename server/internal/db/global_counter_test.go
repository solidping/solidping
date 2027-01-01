package db_test

import (
	"context"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/db/postgres"
	"github.com/fclairamb/solidping/server/internal/db/sqlite"
	"github.com/fclairamb/solidping/server/internal/testsupport"
)

// portGlobalCounterPG is distinct from every other embedded-Postgres port
// claimed in the repo (see the port-numbering note in
// postgres_headroom_postgres_test.go).
const portGlobalCounterPG = 15760

// globalCounterBurst is how many goroutines race one counter: well above the
// limit, so a lost update would admit more than `limit` of them.
const globalCounterBurst = 40

// TestBumpGlobalCounter_SQLite proves the atomic global counter on SQLite.
func TestBumpGlobalCounter_SQLite(t *testing.T) {
	t.Parallel()

	tempDir, err := os.MkdirTemp("", "sqlite-global-counter-*")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(tempDir) })

	svc, err := sqlite.New(t.Context(), sqlite.Config{DataDir: tempDir})
	require.NoError(t, err)
	t.Cleanup(func() { _ = svc.Close() })
	require.NoError(t, svc.Initialize(t.Context()))

	testBumpGlobalCounter(t, svc)
	testRaiseGlobalCounter(t, svc)
	testReturnGlobalCounter(t, svc)
	testBumpGlobalCounterInWindow(t, svc)
}

// TestBumpGlobalCounter_Postgres is the real-engine twin: Postgres has a
// connection pool with real concurrency, so serialization there rests on the
// per-key advisory lock rather than on a single connection.
func TestBumpGlobalCounter_Postgres(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("skipping embedded-postgres test in -short mode")
	}

	ctx := t.Context()

	svc, err := postgres.New(ctx, &postgres.Config{
		Embedded: true,
		Port:     portGlobalCounterPG,
		RunMode:  "test",
	})
	if err != nil {
		testsupport.PostgresUnavailable(t, err)
	}

	t.Cleanup(func() { _ = svc.Close() })

	if initErr := svc.Initialize(ctx); initErr != nil {
		testsupport.PostgresInitFailed(t, initErr)
	}

	testBumpGlobalCounter(t, svc)
	testRaiseGlobalCounter(t, svc)
	testReturnGlobalCounter(t, svc)
	testBumpGlobalCounterInWindow(t, svc)
}

// burstGlobalCounter fires n concurrent bumps and returns how many were
// admitted and how many refused.
func burstGlobalCounter(
	ctx context.Context, t *testing.T, svc db.Service, key string, limit, n int,
) (int, int) {
	t.Helper()

	var (
		wg       sync.WaitGroup
		admitted atomic.Int32
		refused  atomic.Int32
		errCount atomic.Int32
	)

	start := make(chan struct{})

	for range n {
		wg.Add(1)

		go func() {
			defer wg.Done()

			<-start

			limited, err := svc.BumpGlobalCounter(ctx, key, limit, time.Minute)

			switch {
			case err != nil:
				errCount.Add(1)
			case limited:
				refused.Add(1)
			default:
				admitted.Add(1)
			}
		}()
	}

	close(start)
	wg.Wait()

	require.Zero(t, errCount.Load(), "no concurrent bump may fail")

	return int(admitted.Load()), int(refused.Load())
}

// liveCounterRows lists the live global rows of key.
func liveCounterRows(ctx context.Context, t *testing.T, svc db.Service, key string) []*models.StateEntry {
	t.Helper()

	entries, err := svc.ListStateEntries(ctx, nil, key)
	require.NoError(t, err)

	live := make([]*models.StateEntry, 0, len(entries))

	for _, entry := range entries {
		if entry.Key == key && entry.DeletedAt == nil &&
			(entry.ExpiresAt == nil || entry.ExpiresAt.After(time.Now())) {
			live = append(live, entry)
		}
	}

	return live
}

// testBumpGlobalCounter is the engine-agnostic contract.
func testBumpGlobalCounter(t *testing.T, svc db.Service) {
	t.Helper()

	ctx := t.Context()
	expired := -time.Minute

	tests := []struct {
		name string
		run  func(t *testing.T, key string)
	}{
		{
			name: "burst on a fresh key admits exactly limit",
			run: func(t *testing.T, key string) {
				t.Helper()

				admitted, refused := burstGlobalCounter(ctx, t, svc, key, 5, globalCounterBurst)
				require.Equal(t, 5, admitted)
				require.Equal(t, globalCounterBurst-5, refused)

				live := liveCounterRows(ctx, t, svc, key)
				require.Len(t, live, 1, "a burst on a fresh key must create exactly one row")
				require.Equal(t, 5, models.CounterValue(live[0]))
			},
		},
		{
			name: "burst on an existing row admits only the remaining budget",
			run: func(t *testing.T, key string) {
				t.Helper()

				ttl := time.Minute
				require.NoError(t, svc.SetStateEntry(ctx, nil, key, models.NewCounterValue(2), &ttl))

				admitted, refused := burstGlobalCounter(ctx, t, svc, key, 5, globalCounterBurst)
				require.Equal(t, 3, admitted)
				require.Equal(t, globalCounterBurst-3, refused)

				live := liveCounterRows(ctx, t, svc, key)
				require.Len(t, live, 1)
				require.Equal(t, 5, models.CounterValue(live[0]))
			},
		},
		{
			name: "expired row counts as zero",
			run: func(t *testing.T, key string) {
				t.Helper()

				require.NoError(t, svc.SetStateEntry(ctx, nil, key, models.NewCounterValue(5), &expired))

				limited, err := svc.BumpGlobalCounter(ctx, key, 5, time.Minute)
				require.NoError(t, err)
				require.False(t, limited)

				live := liveCounterRows(ctx, t, svc, key)
				require.Len(t, live, 1)
				require.Equal(t, 1, models.CounterValue(live[0]))
			},
		},
		{
			name: "soft-deleted row counts as zero",
			run: func(t *testing.T, key string) {
				t.Helper()

				ttl := time.Minute
				require.NoError(t, svc.SetStateEntry(ctx, nil, key, models.NewCounterValue(5), &ttl))

				deleted, err := svc.DeleteStateEntry(ctx, nil, key)
				require.NoError(t, err)
				require.True(t, deleted)

				limited, err := svc.BumpGlobalCounter(ctx, key, 5, time.Minute)
				require.NoError(t, err)
				require.False(t, limited)

				live := liveCounterRows(ctx, t, svc, key)
				require.Len(t, live, 1)
				require.Equal(t, 1, models.CounterValue(live[0]))
			},
		},
		{
			name: "legacy duplicate rows: the largest count wins and all are rewritten",
			run: func(t *testing.T, key string) {
				t.Helper()

				// SetStateEntry upserts, so duplicates are planted the way the
				// old read-modify-write left them: two plain inserts.
				for _, n := range []int{3, 4} {
					ttl := time.Now().Add(time.Minute)
					entry := models.NewStateEntry(nil, key)
					entry.Value = models.NewCounterValue(n)
					entry.ExpiresAt = &ttl
					require.NoError(t, insertRawStateEntry(ctx, svc, entry))
				}

				limited, err := svc.BumpGlobalCounter(ctx, key, 5, time.Minute)
				require.NoError(t, err)
				require.False(t, limited)

				live := liveCounterRows(ctx, t, svc, key)
				require.Len(t, live, 2)

				for _, entry := range live {
					require.Equal(t, 5, models.CounterValue(entry))
				}

				limited, err = svc.BumpGlobalCounter(ctx, key, 5, time.Minute)
				require.NoError(t, err)
				require.True(t, limited)
			},
		},
		{
			name: "sequential bumps admit exactly limit then refuse",
			run: func(t *testing.T, key string) {
				t.Helper()

				for i := range 3 {
					limited, err := svc.BumpGlobalCounter(ctx, key, 3, time.Minute)
					require.NoError(t, err)
					require.False(t, limited, "bump %d must be admitted", i+1)
				}

				limited, err := svc.BumpGlobalCounter(ctx, key, 3, time.Minute)
				require.NoError(t, err)
				require.True(t, limited)

				live := liveCounterRows(ctx, t, svc, key)
				require.Len(t, live, 1)
				require.Equal(t, 3, models.CounterValue(live[0]), "a refused bump writes nothing")
			},
		},
	}

	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tt.run(t, "global-counter-test:"+string(rune('a'+i)))
		})
	}
}

// insertRawStateEntry inserts a state entry as-is, without SetStateEntry's
// update-first upsert, to plant the duplicates older code could leave behind.
func insertRawStateEntry(ctx context.Context, svc db.Service, entry *models.StateEntry) error {
	_, err := svc.DB().NewInsert().Model(entry).Exec(ctx)

	return err
}

// testRaiseGlobalCounter proves the compare-and-set behind single-use TOTP
// codes (spec 2026-11-03-03): a value is accepted once, a lower or equal one
// is refused, a higher one is accepted, and a concurrent burst raising to the
// same value admits exactly one caller.
func testRaiseGlobalCounter(t *testing.T, svc db.Service) {
	t.Helper()

	ctx := t.Context()
	r := require.New(t)
	key := "test_raise:" + t.Name()

	raised, err := svc.RaiseGlobalCounter(ctx, key, 100, time.Minute)
	r.NoError(err)
	r.True(raised, "first value is accepted")

	for _, value := range []int{100, 99} {
		raised, err = svc.RaiseGlobalCounter(ctx, key, value, time.Minute)
		r.NoError(err)
		r.False(raised, "value %d at or below the recorded one is refused", value)
	}

	raised, err = svc.RaiseGlobalCounter(ctx, key, 101, time.Minute)
	r.NoError(err)
	r.True(raised, "a higher value is accepted")

	rows := liveCounterRows(ctx, t, svc, key)
	r.Len(rows, 1)
	r.Equal(101, models.CounterValue(rows[0]))

	// Concurrent callers raising to one value: exactly one wins.
	burstKey := key + ":burst"

	var (
		wg      sync.WaitGroup
		winners atomic.Int32
		errs    atomic.Int32
	)

	for range globalCounterBurst {
		wg.Go(func() {
			ok, raiseErr := svc.RaiseGlobalCounter(ctx, burstKey, 7, time.Minute)
			if raiseErr != nil {
				errs.Add(1)

				return
			}

			if ok {
				winners.Add(1)
			}
		})
	}

	wg.Wait()
	r.Equal(int32(1), winners.Load(), "exactly one concurrent raise wins")
	r.Equal(int32(0), errs.Load())

	// An expired record no longer blocks.
	expiredKey := key + ":expired"
	raised, err = svc.RaiseGlobalCounter(ctx, expiredKey, 5, time.Millisecond)
	r.NoError(err)
	r.True(raised)
	time.Sleep(1100 * time.Millisecond)

	raised, err = svc.RaiseGlobalCounter(ctx, expiredKey, 5, time.Minute)
	r.NoError(err)
	r.True(raised, "an expired record is ignored")
}

// testReturnGlobalCounter proves that an attempt can be given back, that the
// window keeps its end, and that no concurrent write is lost.
func testReturnGlobalCounter(t *testing.T, svc db.Service) {
	t.Helper()

	ctx := t.Context()
	r := require.New(t)
	key := "test_return:" + t.Name()

	r.NoError(svc.ReturnGlobalCounter(ctx, key), "no counter: nothing to give back")
	r.Empty(liveCounterRows(ctx, t, svc, key))

	for range 2 {
		limited, err := svc.BumpGlobalCounter(ctx, key, 2, time.Minute)
		r.NoError(err)
		r.False(limited)
	}

	before := liveCounterRows(ctx, t, svc, key)
	r.Len(before, 1)
	r.NoError(svc.ReturnGlobalCounter(ctx, key))

	after := liveCounterRows(ctx, t, svc, key)
	r.Len(after, 1)
	r.Equal(1, models.CounterValue(after[0]))
	r.Equal(before[0].ExpiresAt.UnixMilli(), after[0].ExpiresAt.UnixMilli(), "the window keeps its end")

	limited, err := svc.BumpGlobalCounter(ctx, key, 2, time.Minute)
	r.NoError(err)
	r.False(limited, "the attempt given back can be spent again")

	for range 4 {
		r.NoError(svc.ReturnGlobalCounter(ctx, key))
	}

	r.Zero(models.CounterValue(liveCounterRows(ctx, t, svc, key)[0]), "never below zero")

	// A window that ended stays ended.
	expired := -time.Minute
	expiredKey := key + ":expired"
	r.NoError(svc.SetStateEntry(ctx, nil, expiredKey, models.NewCounterValue(5), &expired))
	r.NoError(svc.ReturnGlobalCounter(ctx, expiredKey))
	r.Empty(liveCounterRows(ctx, t, svc, expiredKey))

	// Concurrent pairs of bump and return cancel out.
	burstKey := key + ":burst"

	_, err = svc.BumpGlobalCounter(ctx, burstKey, 2*globalCounterBurst, time.Minute)
	r.NoError(err)

	var (
		wg   sync.WaitGroup
		errs atomic.Int32
	)

	for range globalCounterBurst {
		wg.Go(func() {
			if _, bumpErr := svc.BumpGlobalCounter(ctx, burstKey, 2*globalCounterBurst, time.Minute); bumpErr != nil {
				errs.Add(1)
			}

			if returnErr := svc.ReturnGlobalCounter(ctx, burstKey); returnErr != nil {
				errs.Add(1)
			}
		})
	}

	wg.Wait()
	r.Zero(errs.Load())
	r.Equal(1, models.CounterValue(liveCounterRows(ctx, t, svc, burstKey)[0]))

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	r.ErrorIs(svc.ReturnGlobalCounter(canceled, key), context.Canceled)
}

// testBumpGlobalCounterInWindow proves that a fixed window keeps its end
// whatever is counted or given back, and that an empty one starts again.
func testBumpGlobalCounterInWindow(t *testing.T, svc db.Service) {
	t.Helper()

	ctx := t.Context()
	r := require.New(t)
	key := "test_window:" + t.Name()

	bump := func(window time.Duration) (bool, time.Time) {
		limited, err := svc.BumpGlobalCounterInWindow(ctx, key, 2, window)
		r.NoError(err)

		rows := liveCounterRows(ctx, t, svc, key)
		r.Len(rows, 1)

		return limited, *rows[0].ExpiresAt
	}

	limited, end := bump(time.Minute)
	r.False(limited)
	r.WithinDuration(time.Now().Add(time.Minute), end, 10*time.Second)

	limited, next := bump(time.Hour)
	r.False(limited)
	r.Equal(end.UnixMilli(), next.UnixMilli(), "a later attempt does not move the end")
	r.NoError(svc.ReturnGlobalCounter(ctx, key))

	limited, next = bump(time.Hour)
	r.False(limited)
	r.Equal(end.UnixMilli(), next.UnixMilli(), "nor does one given back")

	limited, _ = bump(time.Hour)
	r.True(limited)

	r.NoError(svc.ReturnGlobalCounter(ctx, key))
	r.NoError(svc.ReturnGlobalCounter(ctx, key))

	limited, next = bump(time.Hour)
	r.False(limited)
	r.WithinDuration(time.Now().Add(time.Hour), next, 10*time.Second, "nothing was counted any more")

	// An expired window starts again.
	expired := -time.Minute
	r.NoError(svc.SetStateEntry(ctx, nil, key, models.NewCounterValue(2), &expired))

	limited, next = bump(time.Hour)
	r.False(limited)
	r.WithinDuration(time.Now().Add(time.Hour), next, 10*time.Second)
}
