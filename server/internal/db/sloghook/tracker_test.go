package sloghook

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/sqlitedialect"
)

// newTestBun returns a bun.DB that only builds queries: it has no connection.
func newTestBun() *bun.DB {
	return bun.NewDB(&sql.DB{}, sqlitedialect.New())
}

func TestStatementTracker_FollowsTheHook(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	_ = captureLogs(t) // AfterQuery logs on the default logger, which other tests swap
	hook := &QueryHook{Backend: "sqlite"}
	ctx, tracker := WithStatementTracker(t.Context())

	r.Equal(StatementSnapshot{}, tracker.Snapshot())

	now := time.Now()
	older := &bun.QueryEvent{
		IQuery:    newTestBun().NewUpdate().Table("checks"),
		StartTime: now.Add(-2 * time.Second),
	}
	newer := &bun.QueryEvent{Query: "SELECT 1", StartTime: now.Add(-time.Second)}

	r.Equal(ctx, hook.BeforeQuery(ctx, newer))
	hook.BeforeQuery(ctx, older)

	snapshot := tracker.Snapshot()
	r.Equal(2, snapshot.Running)
	r.Zero(snapshot.Done)
	r.Equal("UPDATE", snapshot.Operation)
	r.Equal("checks", snapshot.Table)
	r.GreaterOrEqual(snapshot.Elapsed, 2*time.Second)

	hook.AfterQuery(ctx, older)

	snapshot = tracker.Snapshot()
	r.Equal(1, snapshot.Running)
	r.Equal(1, snapshot.Done)
	r.Equal("SELECT", snapshot.Operation)
	r.Empty(snapshot.Table)
}

// The deadline interrupts the statements, so they are over by the time the line
// is written: the state at the deadline is the one that explains the timeout.
func TestStatementTracker_FreezesAtTheDeadline(t *testing.T) {
	t.Parallel()

	r := require.New(t)

	deadline := time.Now().Add(-time.Second)
	ctx, cancel := context.WithDeadline(t.Context(), deadline)
	defer cancel()

	_, tracker := WithStatementTracker(ctx)

	interrupted := &bun.QueryEvent{Query: "COMMIT", StartTime: deadline.Add(-3 * time.Second)}
	tracker.begin(interrupted)

	want := StatementSnapshot{Running: 1, Operation: "COMMIT", Elapsed: 3 * time.Second}
	r.Equal(want, tracker.Snapshot())

	tracker.end(interrupted)
	r.Equal(want, tracker.Snapshot(), "ending after the deadline changes nothing")

	late := &bun.QueryEvent{Query: "ROLLBACK", StartTime: deadline.Add(time.Millisecond)}
	tracker.begin(late)
	tracker.end(late)
	r.Equal(want, tracker.Snapshot(), "a statement that starts after the deadline is ignored")
}

func TestStatementTracker_ConcurrentQueries(t *testing.T) {
	t.Parallel()

	const workers, queries = 8, 200

	r := require.New(t)
	_ = captureLogs(t)
	ctx, tracker := WithStatementTracker(t.Context())
	hook := &QueryHook{Backend: "sqlite"}

	var group sync.WaitGroup

	for range workers {
		group.Go(func() {
			for range queries {
				event := &bun.QueryEvent{Query: "SELECT 1 FROM checks", StartTime: time.Now()}
				queryCtx := hook.BeforeQuery(ctx, event)
				event.Err = nil // bun writes to the event while the snapshot is read
				_ = tracker.Snapshot()
				hook.AfterQuery(queryCtx, event)
			}
		})
	}

	group.Wait()
	r.Equal(StatementSnapshot{Done: workers * queries}, tracker.Snapshot())
}

//nolint:paralleltest // testing.AllocsPerRun must not run in parallel
func TestStatementTracker_NoTrackerNoAllocation(t *testing.T) {
	ctx := WithCallsite(t.Context(), "jobs")
	event := &bun.QueryEvent{Query: "SELECT 1", StartTime: time.Now()}
	hook := &QueryHook{Backend: "sqlite"}

	require.Zero(t, testing.AllocsPerRun(100, func() {
		hook.BeforeQuery(ctx, event)
		trackerFromContext(ctx).end(event)
	}))
}

// TestStatementTracker_Describe pins what names a statement, and that an
// argument never does.
func TestStatementTracker_Describe(t *testing.T) {
	t.Parallel()

	const secret = "s3cr3t"

	database := newTestBun()

	cases := []struct {
		name      string
		event     bun.QueryEvent
		operation string
		table     string
	}{
		{"builder", bun.QueryEvent{IQuery: database.NewDelete().Table("results")}, "DELETE", "results"},
		{"alias", bun.QueryEvent{IQuery: database.NewSelect().TableExpr("results AS r")}, "SELECT", "results"},
		{
			"expression with an argument",
			bun.QueryEvent{IQuery: database.NewSelect().TableExpr("json_each(?) AS j", secret)},
			"SELECT", "",
		},
		{
			"raw query",
			bun.QueryEvent{IQuery: database.NewRaw("?", secret), Query: "\n\tupdate \"checks\" SET name = '" + secret + "'"},
			"UPDATE", "checks",
		},
		{
			"argument that looks like SQL",
			bun.QueryEvent{Query: "SELECT 'it''s FROM " + secret + "' WHERE EXISTS (SELECT 1 FROM checks)"},
			"SELECT", "checks",
		},
		{
			"common table expression",
			bun.QueryEvent{Query: "WITH a AS (SELECT 1 FROM results) SELECT 1 FROM a"},
			"WITH", "results",
		},
		{"insert", bun.QueryEvent{Query: "INSERT INTO results (a) VALUES ('" + secret + "')"}, "INSERT", "results"},
		{"no keyword", bun.QueryEvent{Query: "'" + secret + "'"}, "", ""},
	}

	for i := range cases {
		tc := &cases[i]

		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			_, tracker := WithStatementTracker(t.Context())

			tc.event.StartTime = time.Now()
			tracker.begin(&tc.event)

			snapshot := tracker.Snapshot()
			r.Equal(tc.operation, snapshot.Operation)
			r.Equal(tc.table, snapshot.Table)
			r.NotContains(fmt.Sprintf("%+v", snapshot), secret)
		})
	}
}
