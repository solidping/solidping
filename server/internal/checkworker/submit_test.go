package checkworker

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/checkworker/backend"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

// stopDuringSubmitBackend stops the worker once SubmitResult has begun, then
// lets the real backend do its work.
type stopDuringSubmitBackend struct {
	backend.WorkerBackend
	stop context.CancelFunc
}

func (b *stopDuringSubmitBackend) SubmitResult(
	ctx context.Context, job *models.CheckJob, workerUID string, req *backend.SubmitResultRequest,
) error {
	b.stop()

	return b.WorkerBackend.SubmitResult(ctx, job, workerUID, req)
}

// TestStopDuringSubmitKeepsResultAndReleasesLease: a worker stopped while a
// result is being saved still stores it and releases the job, on each path that
// submits one.
//
//nolint:paralleltest // Test uses shared database state
func TestStopDuringSubmitKeepsResultAndReleasesLease(t *testing.T) {
	const checkType = checkerdef.CheckType("test-stop-submit")

	tests := []struct {
		name       string
		run        func(ctx context.Context, runner *CheckWorker, job *models.CheckJob) error
		wantStatus models.ResultStatus
	}{
		{
			name: "result of a run",
			run: func(ctx context.Context, runner *CheckWorker, job *models.CheckJob) error {
				return runner.executeJob(ctx, runner.logger, job)
			},
			wantStatus: models.ResultStatusUp,
		},
		{
			name: "error before the run",
			run: func(ctx context.Context, runner *CheckWorker, job *models.CheckJob) error {
				return runner.saveErrorResult(ctx, job, context.DeadlineExceeded)
			},
			wantStatus: models.ResultStatusError,
		},
		{
			name: "tunnel failure",
			run: func(ctx context.Context, runner *CheckWorker, job *models.CheckJob) error {
				return runner.saveTunnelFailureResult(ctx, job, context.DeadlineExceeded, nil, nil)
			},
			wantStatus: models.ResultStatusError,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := require.New(t)

			runner, dbSvc, ctx := setupTestRunner(t)
			defer func() { _ = dbSvc.Close() }()

			checker := &dialerObservingChecker{checkType: checkType, status: checkerdef.StatusUp}
			runner.getChecker, runner.parseConfig = stubResolvers(checkType, checker)

			job := setupTunnelJob(t, runner, dbSvc, ctx, checkType, nil)

			workerCtx, stop := context.WithCancel(ctx)
			defer stop()

			runner.backend = &stopDuringSubmitBackend{WorkerBackend: runner.backend, stop: stop}

			r.NoError(tt.run(workerCtx, runner, job))
			r.Error(workerCtx.Err(), "the worker must have been stopped during the submission")

			result := new(models.Result)
			r.NoError(dbSvc.DB().NewSelect().Model(result).
				Where("check_uid = ?", job.CheckUID).
				Where("status != ?", int(models.ResultStatusCreated)).
				Scan(ctx))
			r.NotNil(result.Status)
			r.Equal(int(tt.wantStatus), *result.Status)

			stored := new(models.CheckJob)
			r.NoError(dbSvc.DB().NewSelect().Model(stored).Where("uid = ?", job.UID).Scan(ctx))
			r.Nil(stored.LeaseWorkerUID)
			r.Nil(stored.LeaseExpiresAt)
			r.NotNil(stored.ScheduledAt)
			r.True(stored.ScheduledAt.After(time.Now()), "the job must wait for its next period")
		})
	}
}

// TestSubmitContext: no deadline while the worker runs, submitStopGrace once it
// stops, including when it had stopped before.
func TestSubmitContext(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		r := require.New(t)

		parent, stop := context.WithCancel(t.Context())

		running, cancelRunning := submitContext(parent)
		defer cancelRunning()

		time.Sleep(10 * submitStopGrace)
		synctest.Wait()
		r.NoError(running.Err())

		stop()

		late, cancelLate := submitContext(parent)
		defer cancelLate()

		time.Sleep(submitStopGrace - time.Millisecond)
		synctest.Wait()
		r.NoError(running.Err())
		r.NoError(late.Err())

		time.Sleep(2 * time.Millisecond)
		synctest.Wait()
		r.Error(running.Err())
		r.Error(late.Err())
	})
}

// TestStopDuringSubmitKeepsPassiveEvaluation is the same for a jobs node.
func TestStopDuringSubmitKeepsPassiveEvaluation(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	env, ctx := newPassiveEvalEnv(t)
	evaluator := env.evaluator(t, "jobs-node-a")

	check, _ := env.passiveCheck(t, checkerdef.CheckTypeHeartbeat)
	env.age(t, check, time.Hour)
	env.signal(t, check, models.ResultStatusUp, time.Now().Add(-10*time.Second))

	evalCtx, stop := context.WithCancel(ctx)
	defer stop()

	evaluator.backend = &stopDuringSubmitBackend{WorkerBackend: evaluator.backend, stop: stop}

	_, _, err := evaluator.RunOnce(evalCtx)
	r.NoError(err)
	r.Error(evalCtx.Err(), "the node must have been stopped during the submission")

	r.Len(env.evaluations(t, check.UID), 1)
	r.Nil(env.job(t, check.UID).LeaseWorkerUID)
}
