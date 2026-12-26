package checkworker

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/checkworker/scheduling"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

// slowTargetChecker answers after `answersIn`, or reports a timeout when its
// context ends first. With a status, it answers that at once instead.
type slowTargetChecker struct {
	answersIn time.Duration
	status    checkerdef.Status
	runs      atomic.Int32
}

func (c *slowTargetChecker) Type() checkerdef.CheckType { return "test-slow-target" }

func (c *slowTargetChecker) Validate(*checkerdef.CheckSpec) error { return nil }

func (c *slowTargetChecker) Execute(ctx context.Context, _ checkerdef.Config) (*checkerdef.Result, error) {
	c.runs.Add(1)

	start := time.Now()

	if c.status != 0 {
		return &checkerdef.Result{Status: c.status, Duration: time.Since(start)}, nil
	}

	select {
	case <-time.After(c.answersIn):
		return &checkerdef.Result{Status: checkerdef.StatusUp, Duration: time.Since(start)}, nil
	case <-ctx.Done():
		return &checkerdef.Result{
			Status:   checkerdef.StatusTimeout,
			Duration: time.Since(start),
			Output:   map[string]any{checkerdef.OutputKeyError: "timeout"},
		}, nil
	}
}

// TestExecuteJob_RetriesARunCutByTheCostAwareTimeout: the job usually takes
// 10ms, so its first run gets the 100ms floor (1.1s with the context margin)
// out of a full timeout of 2s (3s with the margin).
//
//nolint:paralleltest // Test uses shared database state
func TestExecuteJob_RetriesARunCutByTheCostAwareTimeout(t *testing.T) {
	const slowerThanUsual = 1500 * time.Millisecond

	tests := []struct {
		name       string
		checker    *slowTargetChecker
		config     models.JSONMap
		costMs     float64
		wantRuns   int32
		wantStatus models.ResultStatus
	}{
		{
			name:       "slower than usual: the second run answers and nothing fails",
			checker:    &slowTargetChecker{answersIn: slowerThanUsual},
			costMs:     10,
			wantRuns:   2,
			wantStatus: models.ResultStatusUp,
		},
		{
			name:       "no answer at all: one timeout is recorded",
			checker:    &slowTargetChecker{answersIn: time.Minute},
			costMs:     10,
			wantRuns:   2,
			wantStatus: models.ResultStatusTimeout,
		},
		{
			name:       "a failure that is not a timeout counts at once",
			checker:    &slowTargetChecker{status: checkerdef.StatusDown},
			costMs:     10,
			wantRuns:   1,
			wantStatus: models.ResultStatusDown,
		},
		{
			name:       "the full timeout was already given",
			checker:    &slowTargetChecker{answersIn: time.Minute},
			costMs:     0,
			wantRuns:   1,
			wantStatus: models.ResultStatusTimeout,
		},
		{
			name:       "a timeout set by the user is respected",
			checker:    &slowTargetChecker{answersIn: slowerThanUsual},
			config:     models.JSONMap{checkTimeoutConfigKey: "100ms"},
			costMs:     10,
			wantRuns:   1,
			wantStatus: models.ResultStatusTimeout,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := require.New(t)

			runner, dbSvc, ctx := setupTestRunner(t)
			defer func() { _ = dbSvc.Close() }()

			org := models.NewOrganization("test-org", "")
			r.NoError(dbSvc.CreateOrganization(ctx, org))

			worker := models.NewWorker("test-worker", "Test Worker")
			_, err := dbSvc.DB().NewInsert().Model(worker).Exec(ctx)
			r.NoError(err)
			runner.setWorker(worker)

			runner.getChecker, runner.parseConfig = stubResolvers(tt.checker.Type(), tt.checker)
			runner.schedParams = scheduling.Params{
				CheckTimeout:      2 * time.Second,
				CostTimeoutFactor: 3,
				CostTimeoutFloor:  100 * time.Millisecond,
			}

			check := models.NewCheck(org.UID, "slow-"+uuid.New().String()[:8], string(tt.checker.Type()))
			check.Config = tt.config
			r.NoError(dbSvc.CreateCheck(ctx, check))

			checkJob := new(models.CheckJob)
			r.NoError(dbSvc.DB().NewSelect().Model(checkJob).Where("check_uid = ?", check.UID).Scan(ctx))
			claimJobForTest(t, dbSvc, ctx, checkJob, worker.UID)
			checkJob.CostEWMAMs = tt.costMs

			r.NoError(runner.executeJob(ctx, runner.logger, checkJob))
			r.Equal(tt.wantRuns, tt.checker.runs.Load())

			var results []*models.Result
			r.NoError(dbSvc.DB().NewSelect().Model(&results).
				Where("check_uid = ?", check.UID).Where("status != ?", models.ResultStatusCreated).Scan(ctx))
			r.Len(results, 1, "one result per scheduled run, however many attempts it took")
			r.NotNil(results[0].Status)
			r.Equal(int(tt.wantStatus), *results[0].Status)
		})
	}
}

type burstConfig struct{ plainConfig }

func (burstConfig) BurstBudget() time.Duration { return time.Second }

func TestShouldRetryWithFullTimeout(t *testing.T) {
	t.Parallel()

	timeout := &attemptOutcome{result: &checkerdef.Result{Status: checkerdef.StatusTimeout}}
	attempt := func(checkType checkerdef.CheckType) *checkAttempt {
		return &checkAttempt{job: &models.CheckJob{Type: string(checkType)}, config: plainConfig{}, clamped: true}
	}

	burst := attempt(checkerdef.CheckTypeICMP)
	burst.config = burstConfig{}

	broker := attempt(checkerdef.CheckTypeSNMP)
	broker.share = &checkerdef.BrokerShare{}

	canceled, cancel := context.WithCancel(t.Context())
	cancel()

	abandoned := &attemptOutcome{result: &checkerdef.Result{
		Status: checkerdef.StatusTimeout,
		Output: map[string]any{checkerdef.OutputKeyError: ErrCheckerAbandoned.Error()},
	}}

	tests := []struct {
		name    string
		ctx     context.Context //nolint:containedctx // test table
		attempt *checkAttempt
		outcome *attemptOutcome
		want    bool
	}{
		{"snmp timeout", t.Context(), attempt(checkerdef.CheckTypeSNMP), timeout, true},
		{
			"tunnel timeout", t.Context(), attempt(checkerdef.CheckTypeSNMP),
			&attemptOutcome{tunnelErr: context.DeadlineExceeded}, true,
		},
		{
			"tunnel refused", t.Context(), attempt(checkerdef.CheckTypeSNMP),
			&attemptOutcome{tunnelErr: ErrCheckerNotFound}, false,
		},
		{"script", t.Context(), attempt(checkerdef.CheckTypeJS), timeout, false},
		{"smtp", t.Context(), attempt(checkerdef.CheckTypeSMTP), timeout, false},
		{"burst", t.Context(), burst, timeout, false},
		{"kept connection", t.Context(), broker, timeout, false},
		{"checker still running", t.Context(), attempt(checkerdef.CheckTypeSNMP), abandoned, false},
		{"shutting down", canceled, attempt(checkerdef.CheckTypeSNMP), timeout, false},
	}

	worker := &CheckWorker{}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			require.Equal(t, tt.want, worker.shouldRetryWithFullTimeout(tt.ctx, tt.attempt, tt.outcome))
		})
	}
}
