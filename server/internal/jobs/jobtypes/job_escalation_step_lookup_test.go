package jobtypes

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/jobs/jobdef"
	"github.com/fclairamb/solidping/server/internal/jobs/jobsvc"
	"github.com/fclairamb/solidping/server/internal/notifier"
)

var errRotaUnreadable = errors.New("rota unreadable")

// lookupWorld is a one-step policy that repeats, run through real job rows the
// way the worker does it: a retryable error clones the job with its config.
type lookupWorld struct {
	*escEnv

	// job is the attempt to run next, nil once the step is settled.
	job *models.Job
}

func newLookupWorld(
	t *testing.T, env *escEnv, severityChannels []string, targets ...*models.EscalationPolicyTarget,
) *lookupWorld {
	t.Helper()

	ctx := t.Context()
	after := 60
	policy := models.NewEscalationPolicy(env.org.UID, "policy")
	policy.RepeatMax = 1
	policy.RepeatAfterSeconds = &after
	require.NoError(t, env.db.CreateEscalationPolicy(ctx, policy))

	step := models.NewEscalationPolicyStep(policy.UID, 0, 0)

	if severityChannels != nil {
		severity := models.NewSeverity(env.org.UID, "sev", "Sev", severityChannels, false)
		require.NoError(t, env.db.CreateSeverity(ctx, severity))

		step.SeverityUID = &severity.UID
	}

	for i, target := range targets {
		target.StepUID = step.UID
		target.Position = i
	}

	require.NoError(t, env.db.ReplaceEscalationPolicySteps(ctx, policy.UID,
		[]*models.EscalationPolicyStep{step}, map[int][]*models.EscalationPolicyTarget{0: targets}))

	steps, err := env.db.ListEscalationPolicySteps(ctx, policy.UID)
	require.NoError(t, err)

	config, err := json.Marshal(EscalationStepJobConfig{
		IncidentUID: env.incident.UID, StepUID: steps[0].UID, PolicyUID: policy.UID, IsLastStep: true,
	})
	require.NoError(t, err)

	job, err := env.jobs.CreateJob(ctx, env.org.UID, string(jobdef.JobTypeEscalationStep), config, nil)
	require.NoError(t, err)

	return &lookupWorld{escEnv: env, job: job}
}

// attempt runs the pending attempt and prepares the next one, if any.
func (w *lookupWorld) attempt(t *testing.T) {
	t.Helper()
	require.NotNil(t, w.job, "the step is already settled")

	raw, err := json.Marshal(w.job.Config)
	require.NoError(t, err)

	run, err := (&EscalationStepJobDefinition{}).CreateJobRun(raw)
	require.NoError(t, err)

	w.jctx.Job = w.job

	runErr := run.Run(t.Context(), w.jctx)
	if runErr == nil {
		w.job = nil

		return
	}

	require.True(t, jobdef.IsRetryable(runErr), "%v", runErr)

	if patch := jobdef.RetryConfigPatch(runErr); patch != nil {
		var config models.JSONMap
		require.NoError(t, json.Unmarshal(patch, &config))
		w.job.Config = config
	}

	w.job, err = w.jobs.RetryJob(t.Context(), w.job, 0)
	require.NoError(t, err, "the last attempt must settle the step")
}

// nextCycles counts the queued steps of the policy's next cycle.
func (w *lookupWorld) nextCycles(t *testing.T) int {
	t.Helper()

	jobs, err := w.jobs.ListJobs(t.Context(), w.org.UID,
		jobsvc.ListJobsOptions{Type: string(jobdef.JobTypeEscalationStep)})
	require.NoError(t, err)

	count := 0

	for _, job := range jobs {
		if job.Config["repeatIndex"] == float64(1) {
			count++
		}
	}

	return count
}

func (w *lookupWorld) recipients() []string {
	out := make([]string, 0, len(w.sender.msgs))
	for _, msg := range w.sender.msgs {
		out = append(out, msg.Recipients.To...)
	}

	return out
}

func ownChannel(t *testing.T, e *escEnv) *models.Integration {
	t.Helper()

	channel := models.NewIntegration(e.org.UID, models.ConnectionTypeWebhook, "Own Hook")
	channel.Enabled = true
	require.NoError(t, e.db.CreateChannel(t.Context(), channel))

	return channel
}

// The lookup of one target fails. The others are paged at once and only once,
// the next cycle is queued once, and the target is paged by the first retry
// that can read it, or recorded as skipped when none can.
func TestEscalationStep_TargetLookupFailure(t *testing.T) {
	t.Parallel()

	membershipOf := func(user *models.User) []string {
		return []string{`FROM "organization_members"`, `user_uid = '` + user.UID + `'`}
	}

	onCallRota := func(t *testing.T, e *escEnv, ana *models.User) *models.OnCallSchedule {
		t.Helper()

		schedule := seedSchedule(t, e.db, e.org.UID, "Own Rota")
		registerOnCall(t, schedule.UID, ana)

		return schedule
	}

	tests := []struct {
		name   string
		source string
		// arrange returns the target and breaks its lookup; heal repairs it.
		arrange func(t *testing.T, e *escEnv, ana *models.User) (target *models.EscalationPolicyTarget, heal func())
	}{
		{
			name:   "membership of a user",
			source: models.IncidentNotificationSourceEscalationUser,
			arrange: func(_ *testing.T, e *escEnv, ana *models.User) (*models.EscalationPolicyTarget, func()) {
				return userTargetOf(ana), failQueries(e.db.DB(), membershipOf(ana)...).disarm
			},
		},
		{
			name:   "account of a user",
			source: models.IncidentNotificationSourceEscalationUser,
			arrange: func(_ *testing.T, e *escEnv, ana *models.User) (*models.EscalationPolicyTarget, func()) {
				return userTargetOf(ana), failQueries(e.db.DB(), `FROM "users"`, ana.UID).disarm
			},
		},
		{
			name:   "schedule",
			source: models.IncidentNotificationSourceEscalationSchedule,
			arrange: func(t *testing.T, e *escEnv, ana *models.User) (*models.EscalationPolicyTarget, func()) {
				t.Helper()

				return targetTo(models.EscalationTargetSchedule, onCallRota(t, e, ana).UID),
					failQueries(e.db.DB(), `FROM "on_call_schedules"`).disarm
			},
		},
		{
			name:   "who is on call",
			source: models.IncidentNotificationSourceEscalationSchedule,
			arrange: func(t *testing.T, e *escEnv, ana *models.User) (*models.EscalationPolicyTarget, func()) {
				t.Helper()

				schedule := onCallRota(t, e, ana)
				testOnCallRegistry.Store(schedule.UID, error(jobdef.NewRetryableError(errRotaUnreadable)))

				return targetTo(models.EscalationTargetSchedule, schedule.UID),
					func() { registerOnCall(t, schedule.UID, ana) }
			},
		},
		{
			name:   "membership of the person on call",
			source: models.IncidentNotificationSourceEscalationSchedule,
			arrange: func(t *testing.T, e *escEnv, ana *models.User) (*models.EscalationPolicyTarget, func()) {
				t.Helper()

				return targetTo(models.EscalationTargetSchedule, onCallRota(t, e, ana).UID),
					failQueries(e.db.DB(), membershipOf(ana)...).disarm
			},
		},
		{
			name:   "members of the organization",
			source: models.IncidentNotificationSourceEscalationAllAdmins,
			arrange: func(t *testing.T, e *escEnv, ana *models.User) (*models.EscalationPolicyTarget, func()) {
				t.Helper()
				setRole(t, e.phoneTestEnv, ana, models.MemberRoleAdmin)

				return adminsTarget(), failQueries(e.db.DB(), `FROM "organization_members"`, "agent_integration_uid").disarm
			},
		},
	}

	for _, tt := range tests {
		for _, recovers := range []bool{true, false} {
			name := tt.name + ", retries exhausted"
			if recovers {
				name = tt.name + ", recovers"
			}

			t.Run(name, func(t *testing.T) {
				t.Parallel()

				r := require.New(t)
				e := newEscEnv(t)
				ana := e.user(t, "ana@acme.com")
				bob := e.user(t, "bob@acme.com")
				channel := ownChannel(t, e)

				target, heal := tt.arrange(t, e, ana)
				world := newLookupWorld(t, e, nil,
					target, userTargetOf(bob), targetTo(models.EscalationTargetConnection, channel.UID))

				world.attempt(t)

				r.NotNil(world.job, "a retry is queued")
				r.Equal([]string{"bob@acme.com"}, world.recipients(), "the others do not wait")
				r.Equal(1, notificationJobs(t, e))
				r.Equal(1, world.nextCycles(t))
				r.Empty(skippedBySource(t, e), "not settled yet")

				escalated, all := eventPayloads(t, e, models.EventTypeIncidentEscalated)
				r.Len(escalated, 1)
				r.EqualValues(2, escalated[0]["target_count"])
				r.NotContains(all, ana.UID)

				// Still broken: an attempt that settles nothing adds no event.
				world.attempt(t)
				r.NotNil(world.job)

				escalated, _ = eventPayloads(t, e, models.EventTypeIncidentEscalated)
				r.Len(escalated, 1)

				if recovers {
					heal()
				}

				world.attempt(t)
				r.Nil(world.job, "settled")

				if recovers {
					r.Equal([]string{"bob@acme.com", "ana@acme.com"}, world.recipients())
					r.Empty(skippedBySource(t, e))
				} else {
					r.Equal([]string{"bob@acme.com"}, world.recipients())
					r.Equal(map[string]string{tt.source: skipReasonTargetLookupFailed}, skippedBySource(t, e))
				}

				r.Equal(1, notificationJobs(t, e), "the channel is not paged twice")
				r.Equal(1, world.nextCycles(t), "one next cycle, whatever the retries")

				escalated, _ = eventPayloads(t, e, models.EventTypeIncidentEscalated)
				r.Len(escalated, 2)
			})
		}
	}
}

// A channel that cannot be read gets its job at once: that job reads it again,
// retries, and can only deliver inside the organization.
func TestEscalationStep_ChannelLookupFailure(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	e := newEscEnv(t)
	world := newLookupWorld(t, e, nil, targetTo(models.EscalationTargetConnection, ownChannel(t, e).UID))

	fault := failQueries(e.db.DB(), `FROM "integrations"`)
	world.attempt(t)
	fault.requireFired(t)

	r.Nil(world.job, "nothing left for the step to retry")
	r.Equal(1, notificationJobs(t, e))
	r.Empty(skippedBySource(t, e))

	escalated, all := eventPayloads(t, e, models.EventTypeIncidentEscalated)
	r.Len(escalated, 1)
	r.EqualValues(1, escalated[0]["notification_jobs"])
	r.NotContains(all, "Own Hook", "an unconfirmed channel is not named")
}

// Under a severity the channel's type decides whether it is paged, so the step
// waits until it can read it.
func TestEscalationStep_ChannelLookupFailureUnderSeverity(t *testing.T) {
	t.Parallel()

	for _, recovers := range []bool{true, false} {
		r := require.New(t)
		e := newEscEnv(t)
		world := newLookupWorld(t, e, []string{"webhook"},
			targetTo(models.EscalationTargetConnection, ownChannel(t, e).UID))

		fault := failQueries(e.db.DB(), `FROM "integrations"`)
		world.attempt(t)
		r.NotNil(world.job)
		r.Zero(notificationJobs(t, e))
		r.Equal(1, world.nextCycles(t))

		world.attempt(t)

		if recovers {
			fault.requireFired(t)
		}

		world.attempt(t)
		r.Nil(world.job)

		if recovers {
			r.Equal(1, notificationJobs(t, e))
			r.Empty(skippedBySource(t, e))
		} else {
			r.Zero(notificationJobs(t, e))
			r.Equal(map[string]string{
				models.IncidentNotificationSourceEscalationConnection: skipReasonTargetLookupFailed,
			}, skippedBySource(t, e))
		}
	}
}

// Failed lookups never turn into a page or a name of another organization,
// whether they heal between two reads, at the retry, or never.
func TestEscalationStep_ForeignTargetLookupFailure(t *testing.T) {
	t.Parallel()

	t.Run("channel readable again when its job is queued", func(t *testing.T) {
		t.Parallel()

		r := require.New(t)
		e := newEscEnv(t)
		foreign := seedForeignTargets(t, e)
		world := newLookupWorld(t, e, nil, targetTo(models.EscalationTargetConnection, foreign.channel.UID))

		failQueries(e.db.DB(), `FROM "integrations"`).limit = 1

		world.attempt(t)

		r.Nil(world.job)
		r.Zero(notificationJobs(t, e))
		r.Equal(map[string]string{
			models.IncidentNotificationSourceEscalationConnection: skipReasonTargetLookupFailed,
		}, skippedBySource(t, e))

		_, all := eventPayloads(t, e, models.EventTypeIncidentEscalated)
		r.NotContains(all, "Foreign")
	})

	for _, recovers := range []bool{true, false} {
		name, reason := "user never readable", skipReasonTargetLookupFailed
		if recovers {
			name, reason = "user readable at the retry", skipReasonTargetNotInOrg
		}

		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			e := newEscEnv(t)
			foreign := seedForeignTargets(t, e)
			world := newLookupWorld(t, e, nil, targetTo(models.EscalationTargetUser, foreign.user.UID))
			fault := failQueries(e.db.DB(), `FROM "organization_members"`)

			world.attempt(t)
			world.attempt(t)

			if recovers {
				fault.requireFired(t)
			}

			world.attempt(t)

			r.Nil(world.job)
			r.Zero(e.sender.calls())
			r.Equal(map[string]string{models.IncidentNotificationSourceEscalationUser: reason}, skippedBySource(t, e))

			_, all := eventPayloads(t, e, models.EventTypeIncidentEscalated)
			r.NotContains(all, "Foreign")
			r.NotContains(all, foreign.user.UID)
		})
	}
}

// A person named twice in a step is texted once, even when one of the two
// targets has to wait for the retry.
func TestEscalationStep_RetryDoesNotTextTwice(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	env := setupPhoneEnv(t, true, "")
	env.jctx.Services.Jobs = jobsvc.NewService(env.db.DB(), env.db, notifier.NewLocalEventNotifier(), nil)
	e := &escEnv{phoneTestEnv: env, jobs: env.jctx.Services.Jobs}

	fake, srv := newFakeTwilio(t)
	env.useFakeTwilio(srv)

	admin := seedAdminWithPhoneRoute(t, env, "+15551230000")
	world := newLookupWorld(t, e, []string{"sms"}, userTargetOf(admin), adminsTarget())

	fault := failQueries(e.db.DB(), `FROM "organization_members"`, `user_uid = '`+admin.UID+`'`)
	world.attempt(t)
	fault.requireFired(t)
	r.Equal(1, fake.smsCount(), "texted as an admin")
	r.NotNil(world.job)

	world.attempt(t)
	r.Nil(world.job)
	r.Equal(1, fake.smsCount(), "not texted again as a user")
}

// addStep appends a step to the policy, so that a cycle takes several inserts,
// and returns its UID. The step under test keeps its row.
func (w *lookupWorld) addStep(t *testing.T, position, delaySeconds int) string {
	t.Helper()

	policyUID, ok := w.job.Config["policyUid"].(string)
	require.True(t, ok)

	step := models.NewEscalationPolicyStep(policyUID, position, delaySeconds)
	_, err := w.db.DB().NewInsert().Model(step).Exec(t.Context())
	require.NoError(t, err)

	return step.UID
}

// nextCycleTimes returns when each queued step of the next cycle fires, and
// fails if one is queued twice, including after its first copy has run.
func (w *lookupWorld) nextCycleTimes(t *testing.T) map[string]time.Time {
	t.Helper()

	jobs, err := w.jobs.ListForIncident(t.Context(), w.incident.UID, string(jobdef.JobTypeEscalationStep))
	require.NoError(t, err)

	times := make(map[string]time.Time)

	for _, job := range jobs {
		if job.Config["repeatIndex"] != float64(1) {
			continue
		}

		stepUID, ok := job.Config["stepUid"].(string)
		require.True(t, ok)
		require.NotContains(t, times, stepUID, "step queued twice")

		times[stepUID] = job.ScheduledAt
	}

	return times
}

// The next cycle cannot be queued, or only in part, with or without a target
// that cannot be read either. The retry queues what is missing, once and at the
// time first planned, and pages only who was not paged yet.
func TestEscalationStep_NextCycleFailure(t *testing.T) {
	t.Parallel()

	insertOf := func(stepUID string) []string {
		return []string{`INSERT INTO "jobs"`, `'escalation_step'`, stepUID, `"repeatIndex":1`}
	}

	tests := []struct {
		name string
		// broken names the query of the scheduling that fails.
		broken func(policyUID, first, second, third string) []string
		queued int
	}{
		{
			name: "steps not listed",
			broken: func(policyUID, _, _, _ string) []string {
				return []string{`FROM "escalation_policy_steps"`, "policy_uid = '" + policyUID + "'"}
			},
		},
		{
			name:   "nothing queued",
			broken: func(_, first, _, _ string) []string { return insertOf(first) },
		},
		{
			name:   "partly queued",
			broken: func(_, _, second, _ string) []string { return insertOf(second) },
			queued: 1,
		},
		{
			name:   "all but the last queued",
			broken: func(_, _, _, third string) []string { return insertOf(third) },
			queued: 2,
		},
	}

	for _, tt := range tests {
		for _, lookupFails := range []bool{true, false} {
			name := tt.name
			if lookupFails {
				name += ", with a failed lookup"
			}

			t.Run(name, func(t *testing.T) {
				t.Parallel()

				r := require.New(t)
				e := newEscEnv(t)
				ana := e.user(t, "ana@acme.com")
				bob := e.user(t, "bob@acme.com")
				world := newLookupWorld(t, e, nil, userTargetOf(ana), userTargetOf(bob))

				first, ok := world.job.Config["stepUid"].(string)
				r.True(ok)
				policyUID, ok := world.job.Config["policyUid"].(string)
				r.True(ok)

				second, third := world.addStep(t, 1, 120), world.addStep(t, 2, 300)

				scheduling := failQueries(e.db.DB(), tt.broken(policyUID, first, second, third)...)

				lookup := &queryFault{}
				paged, events := []string{"ana@acme.com", "bob@acme.com"}, 1

				if lookupFails {
					lookup = failQueries(e.db.DB(), `FROM "organization_members"`, `user_uid = '`+ana.UID+`'`)
					paged, events = []string{"bob@acme.com"}, 2
				}

				world.attempt(t)
				r.NotNil(world.job, "a retry is queued")
				r.Equal(paged, world.recipients())
				r.Len(world.nextCycleTimes(t), tt.queued)

				// A queued step that already ran no longer dedupes a new job.
				_, err := e.db.DB().NewUpdate().Model((*models.Job)(nil)).
					Set("status = ?", models.JobStatusSuccess).
					Where("json_extract(config, '$.repeatIndex') = 1").Exec(t.Context())
				r.NoError(err)

				// Still broken: nothing moves.
				world.attempt(t)
				r.NotNil(world.job)
				r.Equal(paged, world.recipients())
				r.Len(world.nextCycleTimes(t), tt.queued)

				scheduling.requireFired(t)

				if lookupFails {
					lookup.requireFired(t)

					paged = []string{"bob@acme.com", "ana@acme.com"}
				}

				world.attempt(t)
				r.Nil(world.job, "settled")
				r.Equal(paged, world.recipients(), "nobody is paged twice")
				r.Empty(skippedBySource(t, e))

				times := world.nextCycleTimes(t)
				r.Len(times, 3)
				r.WithinDuration(times[first].Add(2*time.Minute), times[second], time.Millisecond)
				r.WithinDuration(times[second].Add(5*time.Minute), times[third], time.Millisecond)

				escalated, _ := eventPayloads(t, e, models.EventTypeIncidentEscalated)
				r.Len(escalated, events, "queuing the cycle alone adds no event")
			})
		}
	}
}

// The lookup heals first: its retry pages the target, and the one after that
// only has the cycle left. The reverse order queues the cycle once as well.
func TestEscalationStep_LookupAndNextCycleHealApart(t *testing.T) {
	t.Parallel()

	for _, lookupFirst := range []bool{true, false} {
		r := require.New(t)
		e := newEscEnv(t)
		ana := e.user(t, "ana@acme.com")
		world := newLookupWorld(t, e, nil, userTargetOf(ana))

		lookup := failQueries(e.db.DB(), `FROM "organization_members"`, `user_uid = '`+ana.UID+`'`)
		scheduling := failQueries(e.db.DB(), `INSERT INTO "jobs"`, `"repeatIndex":1`)

		world.attempt(t)
		r.Empty(world.recipients())
		r.Zero(world.nextCycles(t))

		if lookupFirst {
			lookup.requireFired(t)
		} else {
			scheduling.requireFired(t)
		}

		world.attempt(t)
		r.NotNil(world.job)
		r.Equal(lookupFirst, len(world.recipients()) == 1)
		r.Equal(!lookupFirst, world.nextCycles(t) == 1)

		lookup.disarm()
		scheduling.disarm()

		world.attempt(t)
		r.Nil(world.job)
		r.Equal([]string{"ana@acme.com"}, world.recipients())
		r.Equal(1, world.nextCycles(t))
	}
}
