package checkworker

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/lib/pq/pqerror"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/checkworker/backend"
	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/prommetrics"
)

var errClosedConn = errors.New("write tcp: use of closed network connection")

// errWriteTimeout is a driver deadline that reached us as text only.
var errWriteTimeout = errors.New("write tcp 10.0.0.1:5432: i/o timeout")

func abandonedCount(checkType, reason string) float64 {
	return testutil.ToFloat64(prommetrics.CheckRunnerAbandoned.WithLabelValues(checkType, reason))
}

func countLevel(logs, level string) int {
	return strings.Count(logs, "level="+level)
}

// TestConnLossDuringClaimLogsOneWarn: repeated claim failures carrying the
// agent connection-lost sentinel yield no ERROR and exactly one WARN; the
// recovery is summarized once the connection is back.
func TestConnLossDuringClaimLogsOneWarn(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	fake := newClaimFailBackend(fmt.Errorf("claim: %w", backend.ErrConnLost))
	worker := newCheckWorker(&config.Config{}, fake)
	worker.setWorker(models.NewWorker("w", "W"))
	worker.availableRunners.Store(1)

	logs := &bytes.Buffer{}
	logger := slog.New(slog.NewTextHandler(logs, nil))

	for range 5 {
		_, err := worker.fetchAndDistributeJobs(context.Background(), logger)
		r.ErrorIs(err, backend.ErrConnLost)
	}

	r.Zero(countLevel(logs.String(), "ERROR"))
	r.Equal(1, countLevel(logs.String(), "WARN"))
	r.True(worker.outage.active())

	worker.outage.noteRecovered(context.Background(), logger)
	r.False(worker.outage.active())
	r.Contains(logs.String(), "failures_during_outage=5")
	r.Zero(countLevel(logs.String(), "ERROR"))
}

// TestPlainClaimFailureStaysError is the control: other failures keep ERROR.
func TestPlainClaimFailureStaysError(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	worker := newCheckWorker(&config.Config{}, newClaimFailBackend(errClaimTimeout))
	worker.setWorker(models.NewWorker("w", "W"))
	worker.availableRunners.Store(1)

	logs := &bytes.Buffer{}
	_, err := worker.fetchAndDistributeJobs(context.Background(), slog.New(slog.NewTextHandler(logs, nil)))
	r.Error(err)
	r.Equal(1, countLevel(logs.String(), "ERROR"))
}

func TestIsConnLoss(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	r.True(isConnLoss(fmt.Errorf("failed to submit result: %w", backend.ErrConnLost)))
	r.True(isConnLoss(errClosedConn))
	r.False(isConnLoss(errClaimTimeout))
	r.False(isConnLoss(nil))
}

// TestAbandonDuringOutageIsWarnWithDistinctReason: a checker cut off during a
// connection outage is WARN + reason=connection_lost; outside an outage it
// stays ERROR + reason=ignored_context.
func TestAbandonDuringOutageIsWarnWithDistinctReason(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	worker := newCheckWorker(&config.Config{}, newClaimFailBackend(nil))
	job := testCheckJob("test-conn-lost-abandon")

	lostBefore := abandonedCount(job.Type, prommetrics.AbandonReasonConnectionLost)
	ignoredBefore := abandonedCount(job.Type, prommetrics.AbandonReasonIgnoredContext)

	logs := &bytes.Buffer{}
	logger := slog.New(slog.NewTextHandler(logs, nil))
	onTime := abandonTiming{duration: time.Second, elapsed: time.Second, execTimeout: time.Second, budget: time.Second}

	worker.outage.noteLoss(context.Background(), logger, "claim", backend.ErrConnLost)
	logs.Reset()

	_, err := worker.abandonCheckerExecution(context.Background(), logger, job, onTime)
	r.NoError(err)
	r.Zero(countLevel(logs.String(), "ERROR"))
	r.Equal(1, countLevel(logs.String(), "WARN"))
	r.Contains(logs.String(), "reason=connection_lost")

	worker.outage.noteRecovered(context.Background(), logger)
	logs.Reset()

	_, err = worker.abandonCheckerExecution(context.Background(), logger, job, onTime)
	r.NoError(err)
	r.Equal(1, countLevel(logs.String(), "ERROR"))
	r.Contains(logs.String(), "reason=ignored_context")

	r.InDelta(lostBefore+1, abandonedCount(job.Type, prommetrics.AbandonReasonConnectionLost), 0.01)
	r.InDelta(ignoredBefore+1, abandonedCount(job.Type, prommetrics.AbandonReasonIgnoredContext), 0.01)
}

// timeoutNetError is a driver read deadline, as pgdriver reports it on a slow
// database link (`read tcp …: i/o timeout`).
type timeoutNetError struct{}

func (timeoutNetError) Error() string   { return "read tcp 10.0.0.1:5432: i/o timeout" }
func (timeoutNetError) Timeout() bool   { return true }
func (timeoutNetError) Temporary() bool { return true }

// TestClaimTimeoutIsWarnAndCounted: a claim that times out on a slow database
// link (spec 2026-11-11-06) is a WARN with the elapsed time, counted under
// outcome=timeout, not an ERROR — and the fetcher still retries it
// (TestFetcherKeepsRetryingTransientErrors covers the retry loop).
func TestClaimTimeoutIsWarnAndCounted(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	claimErr := fmt.Errorf("failed to claim jobs: %w", timeoutNetError{})
	worker := newCheckWorker(&config.Config{}, newClaimFailBackend(claimErr))
	worker.setWorker(models.NewWorker("w", "W"))
	worker.availableRunners.Store(1)

	before := testutil.ToFloat64(prommetrics.ClaimJobsResult.WithLabelValues("timeout"))

	logs := &bytes.Buffer{}
	_, err := worker.fetchAndDistributeJobs(context.Background(), slog.New(slog.NewTextHandler(logs, nil)))
	r.Error(err)
	r.Zero(countLevel(logs.String(), "ERROR"))
	r.Equal(1, countLevel(logs.String(), "WARN"))
	r.Contains(logs.String(), "Claim timed out")
	r.Contains(logs.String(), "elapsed=")
	r.GreaterOrEqual(testutil.ToFloat64(prommetrics.ClaimJobsResult.WithLabelValues("timeout"))-before, 1.0)
}

// TestClaimLockConflictIsWarn: a claim canceled by a deadlock or a lock timeout
// is retried, so it is a WARN. Any other database error stays an ERROR.
func TestClaimLockConflictIsWarn(t *testing.T) {
	t.Parallel()

	cases := []struct {
		state       pqerror.Code
		warn, fault int
	}{
		{state: "40P01", warn: 1},
		{state: "55P03", warn: 1},
		{state: "23505", fault: 1},
	}

	for _, tc := range cases {
		t.Run(string(tc.state), func(t *testing.T) {
			t.Parallel()
			r := require.New(t)

			claimErr := fmt.Errorf("failed to claim jobs: %w", &pq.Error{Code: tc.state, Message: "boom"})
			worker := newCheckWorker(&config.Config{}, newClaimFailBackend(claimErr))
			worker.setWorker(models.NewWorker("w", "W"))
			worker.availableRunners.Store(1)

			logs := &bytes.Buffer{}
			_, err := worker.fetchAndDistributeJobs(context.Background(), slog.New(slog.NewTextHandler(logs, nil)))
			r.ErrorIs(err, claimErr)
			r.Equal(tc.warn, countLevel(logs.String(), "WARN"))
			r.Equal(tc.fault, countLevel(logs.String(), "ERROR"))
		})
	}
}

func TestIsClaimTimeout(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	r.True(isClaimTimeout(fmt.Errorf("claim: %w", timeoutNetError{})))
	r.True(isClaimTimeout(fmt.Errorf("claim: %w", context.DeadlineExceeded)))
	r.True(isClaimTimeout(errWriteTimeout))
	r.False(isClaimTimeout(errClaimTimeout))
	r.False(isClaimTimeout(errClosedConn))
}

// TestClaimTxDoneOnShutdown: a shutdown in the middle of the claim transaction
// surfaces as sql.ErrTxDone. With a canceled worker context it is a clean stop,
// neither logged nor counted; with a live one it stays an ERROR.
//
//nolint:paralleltest // reads the process-wide claim counter
func TestClaimTxDoneOnShutdown(t *testing.T) {
	canceled, cancel := context.WithCancel(t.Context())
	cancel()

	for _, tc := range []struct {
		name   string
		ctx    context.Context //nolint:containedctx // table-driven case
		errors int
	}{
		{"shutdown", canceled, 0},
		{"live context", t.Context(), 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := require.New(t)

			worker := newCheckWorker(&config.Config{}, newClaimFailBackend(fmt.Errorf("claim: %w", sql.ErrTxDone)))
			worker.setWorker(models.NewWorker("w", "W"))
			worker.availableRunners.Store(1)

			logs := &bytes.Buffer{}
			counter := prommetrics.ClaimJobsResult.WithLabelValues("error")
			before := testutil.ToFloat64(counter)

			_, err := worker.fetchAndDistributeJobs(tc.ctx, slog.New(slog.NewTextHandler(logs, nil)))
			r.ErrorIs(err, sql.ErrTxDone)

			r.Equal(tc.errors, countLevel(logs.String(), "ERROR"))
			r.InDelta(float64(tc.errors), testutil.ToFloat64(counter)-before, 0.001)

			if tc.errors == 0 {
				r.Empty(logs.String())
			}
		})
	}
}
