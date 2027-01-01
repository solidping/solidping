package sqlcheck

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite" // the SQL server of these tests

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
)

var errOpen = errors.New("bad address")

func openDB(t *testing.T) *sql.DB {
	t.Helper()

	conn, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	return conn
}

func TestRun(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		query      string
		wantStatus checkerdef.Status
		wantResult string
		wantError  string
	}{
		{
			name: "first value", query: "SELECT 'ok' UNION ALL SELECT 'next'",
			wantStatus: checkerdef.StatusUp, wantResult: "ok",
		},
		{name: "no row", query: "SELECT 1 WHERE 1 = 0", wantStatus: checkerdef.StatusUp},
		{
			name: "invalid query", query: "SELECT nope",
			wantStatus: checkerdef.StatusDown, wantError: "query failed: ",
		},
		{
			name: "two columns", query: "SELECT 1, 2",
			wantStatus: checkerdef.StatusDown, wantError: "failed to scan result: ",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := require.New(t)

			res := Run(t.Context(), openDB(t), tt.query, time.Now(), map[string]any{checkerdef.OutputKeyHost: "db"})

			r.Equal(tt.wantStatus, res.Status)
			r.Contains(res.Metrics, "connection_time_ms")

			if tt.wantError != "" {
				r.Contains(res.Output[checkerdef.OutputKeyError], tt.wantError)

				return
			}

			r.Equal(map[string]any{
				checkerdef.OutputKeyHost: "db", "query": tt.query, "result": tt.wantResult,
			}, res.Output)
			r.Contains(res.Metrics, "total_time_ms")
		})
	}
}

// query_time_ms of the PostgreSQL check used to be negative.
func TestRunMeasuresTheQuery(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	const query = `WITH RECURSIVE c(n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM c WHERE n < 20000)
		SELECT max(n) FROM c`

	res := Run(t.Context(), openDB(t), query, time.Now(), map[string]any{})

	r.Equal(checkerdef.StatusUp, res.Status)
	r.Greater(res.Metrics["query_time_ms"], 0.0)
	r.GreaterOrEqual(res.Metrics["total_time_ms"], res.Metrics["query_time_ms"])
}

func TestRunFailures(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	closed := openDB(t)
	r.NoError(closed.Close())

	res := Run(t.Context(), closed, "SELECT 1", time.Now(), map[string]any{})
	r.Equal(checkerdef.StatusDown, res.Status)
	r.Contains(res.Output[checkerdef.OutputKeyError], "ping failed: ")

	expired, cancel := context.WithCancel(t.Context())
	cancel()

	res = Run(expired, openDB(t), "SELECT 1", time.Now(), map[string]any{})
	r.Equal(checkerdef.StatusTimeout, res.Status)
	r.Equal("connection timeout", res.Output[checkerdef.OutputKeyError])

	res = OpenError(time.Now(), errOpen)
	r.Equal(checkerdef.StatusError, res.Status)
	r.Equal("failed to open connection: bad address", res.Output[checkerdef.OutputKeyError])
}

func TestRunQueryTimeout(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()

	const endless = `WITH RECURSIVE c(n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM c) SELECT max(n) FROM c`

	res := Run(ctx, openDB(t), endless, time.Now(), map[string]any{})
	r.Equal(checkerdef.StatusTimeout, res.Status)
	r.Equal("query timeout", res.Output[checkerdef.OutputKeyError])
	r.Contains(res.Metrics, "connection_time_ms")
}
