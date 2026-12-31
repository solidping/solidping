package agentws_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	agentcrypto "github.com/fclairamb/solidping/server/internal/agents"
	"github.com/fclairamb/solidping/server/internal/crypto/credentials"
	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/db/postgres"
	"github.com/fclairamb/solidping/server/internal/egress"
	"github.com/fclairamb/solidping/server/internal/testsupport"
)

// site is an agent of a shared location that reported its network access.
type site struct {
	e    *env
	conn *websocket.Conn
	keys *agentcrypto.AgentKeys
	uid  string
}

// site enrolls an agent that reports access (nil: an older agent).
func (e *env) site(name string, access *agentcrypto.LANAccess) *site {
	e.t.Helper()

	conn, keys, enrolled := e.enroll(e.mintToken(), name)
	agent := &site{e: e, conn: conn, keys: keys, uid: enrolled.AgentUID}
	agent.report(access)

	return agent
}

func (s *site) report(access *agentcrypto.LANAccess) {
	s.e.t.Helper()
	s.describe(access, "http", "tcp", "js", "dockerhost")
}

func (s *site) describe(access *agentcrypto.LANAccess, types ...string) {
	s.e.t.Helper()

	require.NoError(s.e.t, wsjson.Write(s.e.t.Context(), s.conn, agentcrypto.ClientFrame{
		Type: agentcrypto.MsgTypeDescribe, Software: models.SoftwareSolidPing, Version: "0.81.0",
		CheckTypes: types, Capabilities: []string{models.CapabilityIPv4, models.CapabilityStoredCredentials},
		LANAccess: access,
	}))

	// The next round trip only comes back once the description is handled.
	roundTrip(s.e.t, s.conn, agentcrypto.ClientFrame{
		Type: agentcrypto.MsgTypeResult, ID: "sync", JobUID: uuid.NewString(), Status: int(models.ResultStatusUp),
	})
}

func (s *site) claim() []agentcrypto.AgentJob {
	s.e.t.Helper()

	return claimedJobs(s.e.t, s.conn, uuid.NewString())
}

// claimOne claims the only job there is.
func (s *site) claimOne() agentcrypto.AgentJob {
	s.e.t.Helper()

	jobs := s.claim()
	require.Len(s.e.t, jobs, 1)

	return jobs[0]
}

func (s *site) submit(
	job *agentcrypto.AgentJob, status models.ResultStatus, output map[string]any,
) agentcrypto.ServerFrame {
	s.e.t.Helper()

	token := ""
	if job.LeaseToken != nil {
		token = *job.LeaseToken
	}

	return roundTrip(s.e.t, s.conn, agentcrypto.ClientFrame{
		Type: agentcrypto.MsgTypeResult, ID: uuid.NewString(), JobUID: job.UID, LeaseToken: token,
		Status: int(status), Output: output,
	})
}

func (s *site) refuse(job *agentcrypto.AgentJob) agentcrypto.ServerFrame {
	s.e.t.Helper()

	return s.submit(job, models.ResultStatusError, map[string]any{
		"error": "denied by egress policy", egress.OutputKeyDenied: true,
	})
}

func (s *site) workerUID() string {
	s.e.t.Helper()

	return workerRow(s.e.t, s.e, s.uid).UID
}

// saved returns the results agents reported for a check, oldest first.
func (e *env) saved(checkUID string) []*models.Result {
	e.t.Helper()

	var results []*models.Result

	require.NoError(e.t, e.dbSvc.DB().NewSelect().Model(&results).
		Where("check_uid = ?", checkUID).Where("worker_uid IS NOT NULL").
		Order("created_at ASC").Scan(e.t.Context()))

	return results
}

func (e *env) incidents(checkUID string) int {
	e.t.Helper()

	count, err := e.dbSvc.DB().NewSelect().Model((*models.Incident)(nil)).
		Where("check_uid = ?", checkUID).Count(e.t.Context())
	require.NoError(e.t, err)

	return count
}

func (e *env) setJob(checkUID, set string, value any) {
	e.t.Helper()

	_, err := e.dbSvc.DB().NewUpdate().Model((*models.CheckJob)(nil)).
		Set(set, value).Where("check_uid = ?", checkUID).Exec(e.t.Context())
	require.NoError(e.t, err)
}

// overdue makes the job due since ago, last written then too.
func (e *env) overdue(checkUID string, ago time.Duration) {
	e.t.Helper()

	past := time.Now().Add(-ago)
	e.setJob(checkUID, "scheduled_at = ?", past)
	e.setJob(checkUID, "effective_scheduled_at = ?", past)
	e.setJob(checkUID, "updated_at = ?", past)
}

func (e *env) setAgent(uid, set string, value any) {
	e.t.Helper()

	_, err := e.dbSvc.DB().NewUpdate().Model((*models.Agent)(nil)).
		Set(set, value).Where("uid = ?", uid).Exec(e.t.Context())
	require.NoError(e.t, err)
}

func reports(networks ...string) *agentcrypto.LANAccess {
	if len(networks) == 0 {
		return &agentcrypto.LANAccess{Mode: "all"}
	}

	return &agentcrypto.LANAccess{Mode: "list", Networks: networks}
}

// runHandOverScenario is the life of a handed over run (spec 2026-12-31-01),
// on both engines: the refusal is not the target's failure, the run goes to the
// agent that reaches more, and the job stays with it.
func runHandOverScenario(t *testing.T, e *env) {
	t.Helper()

	r := require.New(t)
	inside := e.site("inside", reports())
	outside := e.site("outside", reports("public"))
	check := e.createCheck("lan", []string{testRegion})

	// Late already: the agent that refuses must not get it straight back.
	e.overdue(check.UID, 10*time.Minute)

	job := outside.claimOne()
	requested := time.Now().Add(-time.Second).Truncate(time.Microsecond)
	e.setJob(check.UID, "capture_claimed_at = ?", requested)
	e.setJob(check.UID, "run_requested_at = ?", requested)

	before := e.jobFor(check.UID)

	r.Equal(agentcrypto.MsgTypeAck, outside.refuse(&job).Type)
	r.Empty(e.saved(check.UID), "a refusal says nothing about the target")
	r.Zero(e.incidents(check.UID))

	after := e.jobFor(check.UID)
	r.Nil(after.LeaseWorkerUID)
	r.Equal(inside.workerUID(), *after.StickyWorkerUID)
	r.True(before.ScheduledAt.Equal(*after.ScheduledAt), "due at once")
	r.True(before.EffectiveScheduledAt.Equal(*after.EffectiveScheduledAt))
	r.InDelta(before.CostEWMAMs, after.CostEWMAMs, 0)
	r.InDelta(before.DelayEWMAMs, after.DelayEWMAMs, 0)
	r.Equal(before.Lane, after.Lane)
	r.True(requested.Equal(*after.CaptureRequestedAt), `"Capture now" is pending again`)
	r.Nil(after.CaptureClaimedAt)
	r.True(requested.Equal(*after.RunRequestedAt))

	r.Empty(outside.claim(), "not back to the agent that refused it")

	// The other agent runs it, and answers whoever waits for "Run now".
	job = inside.claimOne()
	r.Equal(check.UID, job.CheckUID)
	r.Nil(e.jobFor(check.UID).RunRequestedAt)
	r.True(requested.Equal(*e.jobFor(check.UID).CaptureClaimedAt))
	r.Equal(agentcrypto.MsgTypeAck, inside.submit(&job, models.ResultStatusUp, nil).Type)

	results := e.saved(check.UID)
	r.Len(results, 1)
	r.Equal(int(models.ResultStatusUp), *results[0].Status)
	r.Equal(inside.workerUID(), *results[0].WorkerUID)
	r.True(results[0].PeriodStart.After(requested))

	// The next tick is its too.
	e.overdue(check.UID, time.Second)
	r.Empty(outside.claim())

	// It goes away: after the margin, anyone takes the job, and a refusal that
	// cannot be handed over is an Error again and frees the job.
	e.setAgent(inside.uid, "last_seen_at = ?", time.Now().Add(-time.Hour))
	e.overdue(check.UID, time.Minute)

	job = outside.claimOne()
	r.Equal(agentcrypto.MsgTypeAck, outside.refuse(&job).Type)
	r.Len(e.saved(check.UID), 2)
	r.Equal(1, e.incidents(check.UID))
	r.Nil(e.jobFor(check.UID).StickyWorkerUID)

	// Another access reported: the work of the location, and of no other one,
	// is shared again.
	ctx := t.Context()
	other := e.createCheck("other-location", []string{"@dc2"})
	cloud := e.createCheck("cloud", []string{"eu-west-1"})

	for _, uid := range []string{check.UID, other.UID, cloud.UID} {
		e.setJob(uid, "sticky_worker_uid = ?", inside.workerUID())
	}

	outside.report(reports("public"))
	r.NotNil(e.jobFor(check.UID).StickyWorkerUID, "the same access changes nothing")

	outside.report(reports())
	r.Nil(e.jobFor(check.UID).StickyWorkerUID)
	r.NotNil(e.jobFor(other.UID).StickyWorkerUID)
	r.NotNil(e.jobFor(cloud.UID).StickyWorkerUID)

	// Revoked: its jobs are free at once.
	r.NoError(e.dbSvc.RevokeAgent(ctx, e.org.UID, inside.uid))
	r.Nil(e.jobFor(other.UID).StickyWorkerUID)

	// Deleted: the same.
	e.setJob(other.UID, "sticky_worker_uid = ?", inside.workerUID())
	r.NoError(e.dbSvc.PurgeAgent(ctx, inside.uid))
	r.Nil(e.jobFor(other.UID).StickyWorkerUID)
}

func TestRefusedRunGoesToAnotherAgent(t *testing.T) {
	t.Parallel()

	runHandOverScenario(t, newEnv(t))
}

func TestRefusedRunGoesToAnotherAgent_Postgres(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("skipping embedded-postgres test in -short mode")
	}

	ctx := t.Context()

	svc, err := postgres.New(ctx, &postgres.Config{Embedded: true, Port: 15932, RunMode: "test"})
	if err != nil {
		testsupport.PostgresUnavailable(t, err)
	}

	t.Cleanup(func() { _ = svc.Close() })

	if initErr := svc.Initialize(ctx); initErr != nil {
		testsupport.PostgresInitFailed(t, initErr)
	}

	org := models.NewOrganization("acme", "Acme")
	require.NoError(t, svc.CreateOrganization(ctx, org))

	runHandOverScenario(t, newEnvOn(t, svc, org, nil, nil, nil))
}

// The agent that gets the run is told at once, with the signal of "Run now".
func TestHandOverSignalsTheOtherAgent(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	e := newEnv(t)
	inside, outside := e.site("inside", reports()), e.site("outside", reports("public"))
	check := e.createCheck("lan", []string{testRegion})

	job := outside.claimOne()
	outside.refuse(&job)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	var hint agentcrypto.ServerFrame
	r.NoError(wsjson.Read(ctx, inside.conn, &hint))
	r.Equal(agentcrypto.MsgTypeJobsAvailable, hint.Type)
	r.Equal(check.UID, inside.claimOne().CheckUID)
}

// Among the agents that reach more, the widest gets the run.
func TestHandOverPrefersTheWidestAccess(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	e := newEnv(t)
	outside := e.site("outside", reports("public"))
	e.site("narrow", reports("public", "192.168.1.0/24"))
	wide := e.site("wide", reports("public", "private"))
	check := e.createCheck("lan", []string{testRegion})

	job := outside.claimOne()
	outside.refuse(&job)
	r.Equal(wide.workerUID(), *e.jobFor(check.UID).StickyWorkerUID)

	// An older agent, which reports nothing, reaches everything.
	older := e.site("older", nil)
	e.setJob(check.UID, "sticky_worker_uid = ?", nil)

	job = outside.claimOne()
	outside.refuse(&job)
	r.Equal(older.workerUID(), *e.jobFor(check.UID).StickyWorkerUID)
}

// Both agents refuse: one Error, and the job is free for the next tick.
func TestBothAgentsRefuse(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	e := newEnv(t)
	one, two := e.site("one", reports("10.0.0.0/8")), e.site("two", reports("192.168.1.0/24"))
	check := e.createCheck("elsewhere", []string{testRegion})

	job := one.claimOne()
	one.refuse(&job)
	r.Empty(e.saved(check.UID))

	job = two.claimOne()
	two.refuse(&job)

	r.Len(e.saved(check.UID), 1)
	r.Equal(int(models.ResultStatusError), *e.saved(check.UID)[0].Status)

	after := e.jobFor(check.UID)
	r.Nil(after.StickyWorkerUID)
	r.Nil(after.LeaseWorkerUID)
	r.True(after.ScheduledAt.After(time.Now()), "it waits for its next tick")
}

// The agent that got the run is online but does not claim it (no free slot): the
// run is not handed over forever. The second refusal is one Error, and the job
// is free for the next tick, whose refusal can be handed over again.
func TestRunNotClaimedByTheOtherAgentIsSaved(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	e := newEnv(t)
	inside, outside := e.site("inside", reports()), e.site("outside", reports("public"))
	check := e.createCheck("lan", []string{testRegion})

	job := outside.claimOne()
	outside.refuse(&job)
	r.Empty(e.saved(check.UID))
	r.Equal(inside.workerUID(), *e.jobFor(check.UID).StickyWorkerUID)

	// Past the margin, and still not claimed.
	e.overdue(check.UID, time.Minute)

	job = outside.claimOne()
	r.Equal(agentcrypto.MsgTypeAck, outside.refuse(&job).Type)

	results := e.saved(check.UID)
	r.Len(results, 1, "the check must not stop being monitored in silence")
	r.Equal(int(models.ResultStatusError), *results[0].Status)
	r.Equal(1, e.incidents(check.UID))

	after := e.jobFor(check.UID)
	r.Nil(after.StickyWorkerUID)
	r.Nil(after.LeaseWorkerUID)
	r.True(after.ScheduledAt.After(time.Now()), "it waits for its next tick")

	// The next tick starts afresh: handed over, run, and kept from then on.
	e.overdue(check.UID, time.Second)

	job = outside.claimOne()
	outside.refuse(&job)
	r.Len(e.saved(check.UID), 1)

	for want := 2; want <= 3; want++ {
		r.Empty(outside.claim())

		job = inside.claimOne()
		r.Equal(agentcrypto.MsgTypeAck, inside.submit(&job, models.ResultStatusUp, nil).Type)
		r.Len(e.saved(check.UID), want)
		r.Equal(inside.workerUID(), *e.jobFor(check.UID).StickyWorkerUID)
		e.overdue(check.UID, time.Second)
	}
}

// The agent a job was kept for let it go, and another one ran it: the job no
// longer waits for the first.
func TestJobTakenOverIsFreed(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	e := newEnv(t)
	away, here := e.site("away", reports()), e.site("here", reports())
	check := e.createCheck("lan", []string{testRegion})

	e.overdue(check.UID, time.Minute)
	e.setJob(check.UID, "sticky_worker_uid = ?", away.workerUID())

	job := here.claimOne()
	r.Equal(agentcrypto.MsgTypeAck, here.submit(&job, models.ResultStatusUp, nil).Type)
	r.Nil(e.jobFor(check.UID).StickyWorkerUID)
}

// A check moved to a chosen agent does not wait for the one its job was kept
// for.
func TestChosenAgentIgnoresTheStickyOne(t *testing.T) {
	t.Parallel()

	e := newEnv(t)
	kept, chosen := e.site("kept", reports()), e.site("chosen", reports())
	check := e.createCheck("lan", []string{testRegion})

	e.setJob(check.UID, "sticky_worker_uid = ?", kept.workerUID())
	e.chooseAgent(check, chosen.uid)

	require.Empty(t, kept.claim())
	require.Equal(t, check.UID, chosen.claimOne().CheckUID)
}

// Every refusal that cannot be handed over is saved as an Error, as before.
func TestRefusalSavedAsBefore(t *testing.T) {
	t.Parallel()

	revoke := func(e *env, _ *models.Check, _, inside *site) {
		require.NoError(e.t, e.dbSvc.RevokeAgent(e.t.Context(), e.org.UID, inside.uid))
	}

	tests := []struct {
		name string
		// alone leaves the second agent out.
		alone bool
		// before runs before the claim, during while the refusing agent holds
		// the lease.
		before, during func(e *env, check *models.Check, outside, inside *site)
	}{
		{name: "no other agent", alone: true},
		{name: "offline", during: func(e *env, _ *models.Check, _, inside *site) {
			e.setAgent(inside.uid, "last_seen_at = ?", time.Now().Add(-time.Hour))
		}},
		{name: "revoked", during: revoke},
		{name: "another location", during: func(e *env, _ *models.Check, _, inside *site) {
			e.setAgent(inside.uid, "region = ?", "@dc2")
		}},
		{name: "another organization", during: func(e *env, _ *models.Check, _, inside *site) {
			other := models.NewOrganization("acme-two", "Acme Two")
			require.NoError(e.t, e.dbSvc.CreateOrganization(e.t.Context(), other))
			e.setAgent(inside.uid, "organization_uid = ?", other.UID)
		}},
		{name: "the same access", during: func(_ *env, _ *models.Check, _, inside *site) {
			inside.report(reports("public"))
		}},
		{name: "cannot run the type", during: func(_ *env, _ *models.Check, _, inside *site) {
			inside.describe(reports(), "tcp")
		}},
		{name: "never reported anything", during: func(e *env, _ *models.Check, _, inside *site) {
			_, err := e.dbSvc.DB().NewDelete().Model((*models.Worker)(nil)).
				Where("uid = ?", inside.workerUID()).Exec(e.t.Context())
			require.NoError(e.t, err)
		}},
		{name: "cannot read the secrets", before: func(e *env, check *models.Check, outside, _ *site) {
			sealed, err := credentials.SealForRecipients(
				[]string{outside.keys.X25519Recipient}, map[string]any{"password": "hunter2"})
			require.NoError(e.t, err)
			e.setJob(check.UID, "config_sealed = ?", sealed)
		}},
		{name: "a chosen agent", before: func(e *env, check *models.Check, outside, _ *site) {
			e.chooseAgent(check, outside.uid)
		}},
		{name: "a multi-step run", during: func(e *env, check *models.Check, _, _ *site) {
			e.setJob(check.UID, "step_run_uid = ?", uuid.NewString())
		}},
		{name: "a check of the agent's own machine", before: func(e *env, check *models.Check, _, _ *site) {
			e.setJob(check.UID, "config = ?", models.JSONMap{"url": "http://localhost:8080"})
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			e := newEnv(t)
			outside := e.site("outside", reports("public"))

			var inside *site
			if !tt.alone {
				inside = e.site("inside", reports())
			}

			check := e.createCheck("lan", []string{testRegion})
			if tt.before != nil {
				tt.before(e, check, outside, inside)
			}

			job := outside.claimOne()
			if tt.during != nil {
				tt.during(e, check, outside, inside)
			}

			r.Equal(agentcrypto.MsgTypeAck, outside.refuse(&job).Type)

			results := e.saved(check.UID)
			r.Len(results, 1)
			r.Equal(int(models.ResultStatusError), *results[0].Status)
			r.Equal(1, e.incidents(check.UID))
			r.Nil(e.jobFor(check.UID).StickyWorkerUID)
		})
	}
}

// A refusal that comes once the lease went to another run is saved, and leaves
// that run alone.
func TestLateRefusalIsSaved(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	e := newEnv(t)
	outside, inside := e.site("outside", reports("public")), e.site("inside", reports())
	check := e.createCheck("lan", []string{testRegion})

	late := outside.claimOne()
	e.setJob(check.UID, "lease_expires_at = ?", time.Now().Add(-time.Second))
	inside.claimOne()

	r.Equal("CONFLICT", outside.refuse(&late).Code)
	r.Len(e.saved(check.UID), 1)
	r.Equal(inside.workerUID(), *e.jobFor(check.UID).LeaseWorkerUID)
	r.Nil(e.jobFor(check.UID).StickyWorkerUID)
}

// hookedAgentList is a database whose list of a location's agents runs a hook
// first, once there is one.
type hookedAgentList struct {
	db.Service
	hook func() error
}

func (h *hookedAgentList) ListActiveAgentsByRegion(
	ctx context.Context, orgUID, region string,
) ([]*models.Agent, error) {
	if h.hook != nil {
		if err := h.hook(); err != nil {
			return nil, err
		}
	}

	return h.Service.ListActiveAgentsByRegion(ctx, orgUID, region)
}

var errNoAgentList = errors.New("no agents today")

// Whatever goes wrong while the run is handed over, its result is saved.
func TestRefusalSavedWhenHandOverFails(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		hook func(e *env, check *models.Check) error
		want string
	}{
		{"the agents cannot be listed", func(*env, *models.Check) error { return errNoAgentList }, ""},
		{"the lease goes meanwhile", func(e *env, check *models.Check) error {
			e.setJob(check.UID, "lease_token = ?", uuid.NewString())

			return nil
		}, "CONFLICT"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			hooked := &hookedAgentList{}
			e := newEnvWrapped(t, nil, nil, func(svc db.Service) db.Service {
				hooked.Service = svc

				return hooked
			})
			outside := e.site("outside", reports("public"))
			e.site("inside", reports())
			check := e.createCheck("lan", []string{testRegion})

			job := outside.claimOne()
			hooked.hook = func() error { return tt.hook(e, check) }

			require.Equal(t, tt.want, outside.refuse(&job).Code)
			require.Len(t, e.saved(check.UID), 1)
		})
	}
}

// Freeing a job is best effort: when these writes fail, the result and the
// report of the agent are stored all the same.
func TestFreeingAJobIsBestEffort(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	e := newEnv(t)
	away, here := e.site("away", reports()), e.site("here", reports("public"))
	check := e.createCheck("lan", []string{testRegion})

	e.overdue(check.UID, time.Minute)
	e.setJob(check.UID, "sticky_worker_uid = ?", away.workerUID())

	job := here.claimOne()

	// Any write to the column fails from now on.
	_, err := e.dbSvc.DB().ExecContext(t.Context(), `CREATE TRIGGER no_sticky_write
		BEFORE UPDATE OF sticky_worker_uid ON check_jobs BEGIN SELECT RAISE(ABORT, 'no'); END`)
	r.NoError(err)

	r.Equal(agentcrypto.MsgTypeAck, here.refuse(&job).Type)
	r.Len(e.saved(check.UID), 1)

	here.report(reports())
	r.Equal("all", workerRow(t, e, here.uid).AgentLANAccess.Mode)

	r.NoError(e.dbSvc.RevokeAgent(t.Context(), e.org.UID, away.uid))
	r.Equal(away.workerUID(), *e.jobFor(check.UID).StickyWorkerUID, "nothing could be freed")
}
