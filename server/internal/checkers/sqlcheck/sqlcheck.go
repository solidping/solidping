// Package sqlcheck runs the part the SQL checks share once their driver has
// opened a *sql.DB: ping, query, and the result with its timings.
package sqlcheck

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
)

const microsecondsPerMilli = 1000.0

// Run pings conn, then runs query and reads the first column of its first row.
// start is when the check began. output holds what the check already knows about
// its target, and is completed with the query and its result.
func Run(
	ctx context.Context, conn *sql.DB, query string, start time.Time, output map[string]any,
) *checkerdef.Result {
	metrics := map[string]any{}

	pingStart := time.Now()

	if err := conn.PingContext(ctx); err != nil {
		return failure(ctx, start, nil, "connection timeout", "ping failed: "+err.Error())
	}

	metrics["connection_time_ms"] = durationMs(time.Since(pingStart))

	queryStart := time.Now()

	value, err := firstValue(ctx, conn, query)
	if err != nil {
		return failure(ctx, start, metrics, "query timeout", err.Error())
	}

	metrics["query_time_ms"] = durationMs(time.Since(queryStart))
	metrics["total_time_ms"] = durationMs(time.Since(start))

	output["query"] = query
	output["result"] = value

	return &checkerdef.Result{
		Status:   checkerdef.StatusUp,
		Duration: time.Since(start),
		Metrics:  metrics,
		Output:   output,
	}
}

// OpenError is the result of a check whose connection could not be prepared.
func OpenError(start time.Time, err error) *checkerdef.Result {
	return &checkerdef.Result{
		Status:   checkerdef.StatusError,
		Duration: time.Since(start),
		Output:   map[string]any{checkerdef.OutputKeyError: "failed to open connection: " + err.Error()},
	}
}

func firstValue(ctx context.Context, conn *sql.DB, query string) (string, error) {
	rows, err := conn.QueryContext(ctx, query)
	if err != nil {
		return "", fmt.Errorf("query failed: %w", err)
	}

	defer func() { _ = rows.Close() }()

	var value string

	if rows.Next() {
		if err := rows.Scan(&value); err != nil {
			return "", fmt.Errorf("failed to scan result: %w", err)
		}
	}

	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("row iteration error: %w", err)
	}

	return value, nil
}

// failure is a timeout when the check ran out of time, and down otherwise.
func failure(
	ctx context.Context, start time.Time, metrics map[string]any, timeoutMsg, downMsg string,
) *checkerdef.Result {
	status, msg := checkerdef.StatusDown, downMsg
	if ctx.Err() != nil {
		status, msg = checkerdef.StatusTimeout, timeoutMsg
	}

	return &checkerdef.Result{
		Status:   status,
		Duration: time.Since(start),
		Metrics:  metrics,
		Output:   map[string]any{checkerdef.OutputKeyError: msg},
	}
}

func durationMs(d time.Duration) float64 {
	return float64(d.Microseconds()) / microsecondsPerMilli
}
