package jobtypes

import (
	"context"
	"encoding/json"
	"time"

	"github.com/fclairamb/solidping/server/internal/egress"
	"github.com/fclairamb/solidping/server/internal/idp"
	"github.com/fclairamb/solidping/server/internal/jobs/jobdef"
	"github.com/fclairamb/solidping/server/internal/jobs/jobsvc"
)

const idpUpkeepInterval = 24 * time.Hour

// IDPUpkeepJobDefinition is the factory of the daily upkeep of the identity
// providers of the organizations.
type IDPUpkeepJobDefinition struct{}

// Type returns the job type.
func (d *IDPUpkeepJobDefinition) Type() jobdef.JobType {
	return jobdef.JobTypeIDPUpkeep
}

// CreateJobRun builds an executable instance. The job has no config.
func (d *IDPUpkeepJobDefinition) CreateJobRun(config json.RawMessage) (jobdef.JobRunner, error) {
	var none struct{}

	if len(config) > 0 {
		if err := json.Unmarshal(config, &none); err != nil {
			return nil, err
		}
	}

	return &IDPUpkeepJobRun{}, nil
}

// IDPUpkeepJobRun is the runtime state of one execution.
type IDPUpkeepJobRun struct{}

// Run does the upkeep, then schedules the next one.
func (r *IDPUpkeepJobRun) Run(ctx context.Context, jctx *jobdef.JobContext) error {
	upkeep := &idp.Upkeep{DB: jctx.DBService, Logger: jctx.Logger, Now: jctx.ClockNow}

	var guard *egress.Guard

	if jctx.Services != nil {
		upkeep.Jobs = jctx.Services.Jobs
		guard = jctx.Services.EgressGuard
	}

	if jctx.AppConfig != nil {
		upkeep.BaseURL = jctx.AppConfig.Server.BaseURL
	}

	upkeep.Resolver = idp.NewResolver(guard)

	if err := upkeep.Run(ctx); err != nil {
		return jobdef.NewRetryableError(err)
	}

	if upkeep.Jobs == nil {
		return nil
	}

	next := time.Now().Add(idpUpkeepInterval)

	if _, err := upkeep.Jobs.CreateJob(
		ctx, "", string(jobdef.JobTypeIDPUpkeep), nil, &jobsvc.JobOptions{ScheduledAt: &next},
	); err != nil {
		jctx.Logger.WarnContext(ctx, "Failed to schedule the next identity provider upkeep", "error", err)
	}

	return nil
}
