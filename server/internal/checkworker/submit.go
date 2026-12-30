package checkworker

import (
	"context"
	"time"

	"github.com/fclairamb/solidping/server/internal/checkworker/backend"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

// submitStopGrace is how long a submission may go on after its worker was told
// to stop.
const submitStopGrace = 5 * time.Second

// submitContext returns the context a finished run is submitted on. It outlives
// ctx by submitStopGrace: a shutdown that arrives while the result is being
// saved must not lose it, nor leave the job claimed. A worker that is not
// stopping gets no deadline here. The caller must call the CancelFunc.
func submitContext(ctx context.Context) (context.Context, context.CancelFunc) {
	submitCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))

	stop := context.AfterFunc(ctx, func() {
		timer := time.NewTimer(submitStopGrace)
		defer timer.Stop()

		select {
		case <-timer.C:
			cancel()
		case <-submitCtx.Done():
		}
	})

	return submitCtx, func() {
		stop()
		cancel()
	}
}

// submitResult hands a finished run to the backend, on a submitContext.
func (r *CheckWorker) submitResult(
	ctx context.Context, checkJob *models.CheckJob, req *backend.SubmitResultRequest,
) error {
	submitCtx, cancel := submitContext(ctx)
	defer cancel()

	return r.backend.SubmitResult(submitCtx, checkJob, r.getWorker().UID, req)
}
