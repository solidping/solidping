package checkjobsvc_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/checkworker/checkjobsvc"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/db/postgres"
	"github.com/fclairamb/solidping/server/internal/testsupport"
)

// runAgentChoiceClaimScenario pins the claim predicate of spec 2026-12-28-01:
// a job that names an agent is only ever claimed by it, and the hint of the
// other agents ignores it.
func runAgentChoiceClaimScenario(ctx context.Context, t *testing.T, db checkTypeDB, orgUID string) {
	t.Helper()

	r := require.New(t)
	svc := checkjobsvc.NewService(db.DB())
	region := "@office"

	worker, err := db.RegisterOrUpdateWorker(ctx, models.NewWorker("agent-"+uuid.NewString()[:8], "Agent"))
	r.NoError(err)

	umbrel, nas := uuid.NewString(), uuid.NewString()

	claim := func(agentUID string) (map[string]bool, time.Duration) {
		scope := checkjobsvc.AgentScope{OrgUID: orgUID, Region: region, AgentUID: agentUID}

		jobs, next, claimErr := svc.ClaimJobsForAgent(ctx, worker.UID, scope, "", 50, 5*time.Minute)
		r.NoError(claimErr)

		got := jobUIDs(jobs)
		for _, job := range jobs {
			r.NoError(svc.ReleaseLease(ctx, leaseBy(job.UID, worker.UID), time.Now().Add(-time.Minute)))
		}

		return got, next
	}

	pinned := createTypedPrivateJob(ctx, t, db, orgUID, "tcp", region)
	shared := createTypedPrivateJob(ctx, t, db, orgUID, "tcp", region)

	_, err = db.DB().NewUpdate().Model((*models.CheckJob)(nil)).
		Set("agent_uid = ?", umbrel).Where("uid = ?", pinned.UID).Exec(ctx)
	r.NoError(err)

	// umbrel never claims (it is offline): nas still leaves its job alone.
	for range 3 {
		got, _ := claim(nas)
		r.False(got[pinned.UID], "the job of another agent")
		r.True(got[shared.UID], "positive control: a job without an agent")
	}

	got, _ := claim(umbrel)
	r.True(got[pinned.UID])
	r.True(got[shared.UID])

	// The hint: with only the other agent's job left, nas has nothing to wait
	// for, and umbrel waits for its job.
	future := time.Now().Add(40 * time.Second)
	_, err = db.DB().NewUpdate().Model((*models.CheckJob)(nil)).
		Set("scheduled_at = ?", future).Set("effective_scheduled_at = ?", future).
		Where("uid = ?", pinned.UID).Exec(ctx)
	r.NoError(err)
	_, err = db.DB().NewDelete().Model((*models.CheckJob)(nil)).Where("uid = ?", shared.UID).Exec(ctx)
	r.NoError(err)

	_, next := claim(nas)
	r.Zero(next, "an agent does not wake up for another agent's job")

	_, next = claim(umbrel)
	r.Positive(next)
}

//nolint:paralleltest // shares database state, like its siblings in this package
func TestAgentChoiceClaim(t *testing.T) {
	dbSvc, ctx := setupTestDB(t)
	defer func() { _ = dbSvc.Close() }()

	runAgentChoiceClaimScenario(ctx, t, dbSvc, createTestOrg(t, ctx, dbSvc).UID)
}

func TestAgentChoiceClaim_Postgres(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("skipping embedded-postgres test in -short mode")
	}

	ctx := t.Context()

	dbSvc, err := postgres.New(ctx, &postgres.Config{Embedded: true, Port: 15871, RunMode: "test"})
	if err != nil {
		testsupport.PostgresUnavailable(t, err)
	}

	t.Cleanup(func() { _ = dbSvc.Close() })

	if initErr := dbSvc.Initialize(ctx); initErr != nil {
		testsupport.PostgresInitFailed(t, initErr)
	}

	org := models.NewOrganization("choicepg", "Choice PG Org")
	require.NoError(t, dbSvc.CreateOrganization(ctx, org))

	runAgentChoiceClaimScenario(ctx, t, dbSvc, org.UID)
}

// AgentRuns answers for one type what the claim does.
func TestAgentRuns(t *testing.T) {
	t.Parallel()

	http := models.CheckTypeCapability("http")

	tests := []struct {
		name         string
		checkType    string
		capabilities []string
		described    bool
		want         bool
	}{
		{"reported", "http", []string{http}, false, true},
		{"not reported", "docker", []string{http}, false, false},
		{"legacy agent", "http", []string{"ipv4"}, false, true},
		{"legacy agent, newer type", futureType, []string{"ipv4"}, false, false},
		{"described with no type", "http", []string{}, true, false},
		{"plugin loaded", "x-disk", []string{"x-disk"}, true, true},
		{"plugin not loaded", "x-disk", []string{http}, true, false},
		{
			"underscore type", string(checkerdef.CheckTypeFreeboxLine),
			[]string{models.CheckTypeCapability(string(checkerdef.CheckTypeFreeboxLine))},
			false, true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, checkjobsvc.AgentRuns(tt.checkType, tt.capabilities, tt.described))
		})
	}
}
