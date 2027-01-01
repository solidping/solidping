package app

import (
	"context"
	"time"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/oncallschedules"
	"github.com/fclairamb/solidping/server/internal/jobs/jobdef"
	"github.com/fclairamb/solidping/server/internal/jobs/jobtypes"
)

// newOnCallResolver adapts the on-call service to the escalation step job: a
// failed lookup is marked retryable, an answer ("nobody is on call") is not.
//
// It reads the job's own database: the resolver is one for the whole process,
// and a test process runs several servers, each with its database.
func newOnCallResolver() jobtypes.OnCallResolverFn {
	return func(
		ctx context.Context, jctx *jobdef.JobContext, scheduleUID string, at time.Time,
	) (*models.User, error) {
		user, err := oncallschedules.NewService(jctx.DBService).Resolve(ctx, scheduleUID, at)
		if oncallschedules.IsLookupFailure(err) {
			return nil, jobdef.NewRetryableError(err)
		}

		return user, err
	}
}
