package app

import (
	"context"
	"time"

	"github.com/fclairamb/solidping/server/internal/app/services"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/oncallschedules"
	"github.com/fclairamb/solidping/server/internal/jobs/jobdef"
)

// newOnCallResolver adapts the on-call service to the escalation step job: a
// failed lookup is marked retryable, an answer ("nobody is on call") is not.
func newOnCallResolver(svc *oncallschedules.Service) services.OnCallResolver {
	return func(ctx context.Context, scheduleUID string, at time.Time) (*models.User, error) {
		user, err := svc.Resolve(ctx, scheduleUID, at)
		if oncallschedules.IsLookupFailure(err) {
			return nil, jobdef.NewRetryableError(err)
		}

		return user, err
	}
}
