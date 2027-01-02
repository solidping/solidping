package jobtypes

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/oncallschedules"
	"github.com/fclairamb/solidping/server/internal/jobs/jobdef"
	"github.com/fclairamb/solidping/server/internal/jobs/jobsvc"
	"github.com/fclairamb/solidping/server/internal/utils/clock"
)

// holdWorld runs the real on-call resolver and real job rows on a fake clock:
// Saturday 2027-01-09 02:14, and a schedule open on weekdays from 09:00 to
// 18:00 UTC.
type holdWorld struct {
	*escEnv

	policy   *models.EscalationPolicy
	schedule *models.OnCallSchedule
	dave     *models.User
	now      time.Time
}

func holdSaturday() time.Time { return time.Date(2027, 1, 9, 2, 14, 0, 0, time.UTC) }
func holdMonday() time.Time   { return time.Date(2027, 1, 11, 9, 0, 0, 0, time.UTC) }

func newHoldWorld(t *testing.T) *holdWorld {
	t.Helper()

	ctx := t.Context()
	env := newEscEnv(t)
	svc := oncallschedules.NewService(env.db)
	env.jctx.Services.OnCall = func(ctx context.Context, uid string, at time.Time) (*models.User, error) {
		return svc.Resolve(ctx, uid, at)
	}

	world := &holdWorld{escEnv: env, dave: env.user(t, "dave@acme.test")}

	world.schedule = models.NewOnCallSchedule(env.org.UID, "Bureau", "UTC", models.RotationTypeDaily)
	world.schedule.HandoffTime = "09:00"
	world.schedule.StartAt = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	world.schedule.ActiveHours = []models.ActiveHoursRange{{Days: []int{0, 1, 2, 3, 4}, From: "09:00", To: "18:00"}}
	require.NoError(t, env.db.CreateOnCallSchedule(ctx, world.schedule))
	require.NoError(t, env.db.ReplaceOnCallScheduleUsers(ctx, world.schedule.UID, []string{world.dave.UID}))

	after := 600
	world.policy = models.NewEscalationPolicy(env.org.UID, "policy")
	world.policy.RepeatMax = 2
	world.policy.RepeatAfterSeconds = &after
	require.NoError(t, env.db.CreateEscalationPolicy(ctx, world.policy))

	world.at(holdSaturday())

	return world
}

func (w *holdWorld) at(now time.Time) {
	w.now = now
	w.jctx.Services.Clock = clock.NewFake(now)
}

// setSteps replaces the steps of the policy, as any save of it does.
func (w *holdWorld) setSteps(t *testing.T, severityUID *string, delays []int, targets ...*models.EscalationPolicyTarget) {
	t.Helper()

	steps := make([]*models.EscalationPolicyStep, 0, len(delays))
	byStep := map[int][]*models.EscalationPolicyTarget{}

	for i, delay := range delays {
		step := models.NewEscalationPolicyStep(w.policy.UID, i, delay)
		step.SeverityUID = severityUID
		steps = append(steps, step)

		for j, target := range targets {
			byStep[i] = append(byStep[i], &models.EscalationPolicyTarget{
				UID: uuid.NewString(), StepUID: step.UID, TargetType: target.TargetType,
				TargetUID: target.TargetUID, Position: j,
			})
		}
	}

	require.NoError(t, w.db.ReplaceEscalationPolicySteps(t.Context(), w.policy.UID, steps, byStep))
}

// once stops the repeats.
func (w *holdWorld) once(t *testing.T) {
	t.Helper()

	none := 0
	require.NoError(t, w.db.UpdateEscalationPolicy(t.Context(), w.policy.UID,
		&models.EscalationPolicyUpdate{RepeatMax: &none}))
}

func (w *holdWorld) open(t *testing.T) {
	t.Helper()

	steps, err := w.db.ListEscalationPolicySteps(t.Context(), w.policy.UID)
	require.NoError(t, err)
	require.NoError(t, ScheduleEscalationCycle(
		t.Context(), w.jobs, w.incident, w.policy, steps, w.now, 0, w.jctx.Logger))
}

func (w *holdWorld) pending(t *testing.T) []*models.Job {
	t.Helper()

	rows, err := w.jobs.ListForIncident(t.Context(), w.incident.UID, string(jobdef.JobTypeEscalationStep))
	require.NoError(t, err)

	out := make([]*models.Job, 0, len(rows))

	for _, row := range rows {
		if row.Status == models.JobStatusPending && row.DeletedAt == nil {
			out = append(out, row)
		}
	}

	return out
}

func (w *holdWorld) run(t *testing.T, job *models.Job) error {
	t.Helper()

	raw, err := json.Marshal(job.Config)
	require.NoError(t, err)

	run, err := (&EscalationStepJobDefinition{}).CreateJobRun(raw)
	require.NoError(t, err)
	require.NoError(t, w.jobs.UpdateJobStatus(t.Context(), job, models.JobStatusRunning, nil))

	w.jctx.Job = job
	w.jctx.OrganizationUID = job.OrganizationUID
	runErr := run.Run(t.Context(), w.jctx)

	require.NoError(t, w.jobs.UpdateJobStatus(t.Context(), job, models.JobStatusSuccess, nil))

	return runErr
}

// runUntil plays the worker: every job due by the given time runs when it is due.
func (w *holdWorld) runUntil(t *testing.T, until time.Time) {
	t.Helper()

	for {
		pending := w.pending(t)
		if len(pending) == 0 || pending[0].ScheduledAt.After(until) {
			w.at(until)

			return
		}

		if pending[0].ScheduledAt.After(w.now) {
			w.at(pending[0].ScheduledAt)
		}

		require.NoError(t, w.run(t, pending[0]))
	}
}

func (w *holdWorld) recipients() []string {
	out := []string{}
	for _, msg := range w.sender.msgs {
		out = append(out, msg.Recipients.To...)
	}

	return out
}

func (w *holdWorld) events(t *testing.T, kind models.EventType) []*models.Event {
	t.Helper()

	events, err := w.db.ListEvents(t.Context(), &models.ListEventsFilter{
		OrganizationUID: w.org.UID, IncidentUID: &w.incident.UID, Limit: 100,
	})
	require.NoError(t, err)

	out := []*models.Event{}

	for _, event := range events {
		if event.EventType == kind {
			out = append(out, event)
		}
	}

	return out
}

func (w *holdWorld) onBureau() *models.EscalationPolicyTarget { return scheduleTarget(w.schedule.UID) }

// The incident of Saturday 02:14 pages the office on Monday at 09:00, once,
// whatever the repeats. The other target of the step is paged at once.
func TestHold_PagesAtTheOpeningOnce(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	world := newHoldWorld(t)
	eve := world.user(t, "eve@acme.test")
	world.setSteps(t, nil, []int{0}, world.onBureau(), userTargetOf(eve))
	world.open(t)

	world.runUntil(t, holdSaturday().Add(time.Hour))
	r.Equal([]string{eve.Email, eve.Email, eve.Email}, world.recipients(), "the other target, at each repeat")

	pending := world.pending(t)
	r.Len(pending, 1, "one page waits, whatever the repeats")
	r.Equal(holdMonday(), pending[0].ScheduledAt.UTC())
	r.Nil(pending[0].Config["isLastStep"])

	waiting := world.events(t, models.EventTypeIncidentEscalationWaiting)
	r.Len(waiting, 1)
	r.Equal("Bureau", waiting[0].Payload["schedule_name"])
	r.Equal("UTC", waiting[0].Payload["timezone"])
	r.Equal("2027-01-11T09:00:00Z", waiting[0].Payload["waits_until"])
	r.Equal("API health", waiting[0].Payload["check_name"])

	r.Empty(world.events(t, models.EventTypeIncidentEscalationFailed))
	r.Empty(skipReasons(t, world.phoneTestEnv))

	for _, event := range world.events(t, models.EventTypeIncidentEscalated) {
		r.InDelta(1, payloadNumber(event.Payload["target_count"]), 0)
		r.Len(event.Payload["targets"], 1, "the schedule that waits is not listed")
	}

	world.runUntil(t, holdMonday().Add(-time.Second))
	r.Len(world.recipients(), 3, "nothing before the opening")

	world.runUntil(t, holdMonday().AddDate(0, 0, 14))
	r.Equal(world.dave.Email, world.recipients()[3])
	r.Len(world.recipients(), 4, "once")
	r.Empty(world.pending(t))
	r.Len(world.events(t, models.EventTypeIncidentEscalated), 4)
}

// A step whose targets all wait has nothing to tell but the wait.
func TestHold_StepThatOnlyWaitsWritesNoEscalated(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	world := newHoldWorld(t)
	world.setSteps(t, nil, []int{0}, world.onBureau())
	world.open(t)

	world.runUntil(t, holdSaturday().Add(time.Hour))
	r.Empty(world.events(t, models.EventTypeIncidentEscalated))
	r.Len(world.events(t, models.EventTypeIncidentEscalationWaiting), 1)

	world.runUntil(t, holdMonday())
	r.Len(world.events(t, models.EventTypeIncidentEscalated), 1, "positive control: the page that went out")
}

// Two steps 15 minutes apart, both held, page 15 minutes apart.
func TestHold_StepsKeepTheirDistance(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	world := newHoldWorld(t)
	world.once(t)
	world.setSteps(t, nil, []int{0, 900}, world.onBureau())
	world.open(t)
	world.runUntil(t, holdSaturday().Add(time.Hour))

	pending := world.pending(t)
	r.Len(pending, 2)
	r.Equal(holdMonday(), pending[0].ScheduledAt.UTC())
	r.Equal(holdMonday().Add(15*time.Minute), pending[1].ScheduledAt.UTC())
	r.Len(world.events(t, models.EventTypeIncidentEscalationWaiting), 2)
}

// The hours changed while the page waited: it waits again, for the new opening
// itself, and says so.
func TestHold_WaitsAgainWhenTheHoursChanged(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	world := newHoldWorld(t)
	severity := models.NewSeverity(world.org.UID, "mail", "Mail", []string{"email"}, false)
	r.NoError(world.db.CreateSeverity(t.Context(), severity))
	world.setSteps(t, &severity.UID, []int{0}, world.onBureau())
	world.open(t)
	world.runUntil(t, holdSaturday().Add(time.Hour))

	hours := []models.ActiveHoursRange{{Days: []int{1}, From: "10:00", To: "12:00"}}
	r.NoError(world.db.UpdateOnCallSchedule(t.Context(), world.schedule.UID,
		&models.OnCallScheduleUpdate{ActiveHours: hours}))

	world.runUntil(t, holdMonday().Add(time.Minute))
	r.Empty(world.recipients())

	tuesday := holdMonday().Add(25 * time.Hour)
	pending := world.pending(t)
	r.Len(pending, 1)
	r.Equal(tuesday, pending[0].ScheduledAt.UTC())
	r.Len(world.events(t, models.EventTypeIncidentEscalationWaiting), 2)

	hold, ok := pending[0].Config["hold"].(map[string]any)
	r.True(ok)
	r.Equal(severity.UID, hold["severityUid"])

	world.runUntil(t, tuesday)
	r.Equal([]string{world.dave.Email}, world.recipients())
}

// Any save of a policy replaces its steps. The page pages from what it
// carries, severity included, with or without the policy.
func TestHold_SurvivesThePolicy(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		deletePolicy bool
		channels     []string
		want         int
	}{
		{"steps replaced", false, []string{"email"}, 1},
		{"policy deleted", true, []string{"email"}, 1},
		{"severity of the step still applies", false, []string{"voice"}, 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			world := newHoldWorld(t)
			severity := models.NewSeverity(world.org.UID, "sev", "Sev", tt.channels, false)
			r.NoError(world.db.CreateSeverity(t.Context(), severity))
			world.setSteps(t, &severity.UID, []int{0}, world.onBureau())
			world.open(t)
			world.runUntil(t, holdSaturday().Add(time.Hour))
			r.Len(world.pending(t), 1)

			world.setSteps(t, nil, []int{0}, world.onBureau())

			if tt.deletePolicy {
				r.NoError(world.db.DeleteEscalationPolicy(t.Context(), world.policy.UID))
			}

			world.runUntil(t, holdMonday())
			r.Len(world.recipients(), tt.want)

			escalated := world.events(t, models.EventTypeIncidentEscalated)
			r.Len(escalated, 1)
			r.Equal(world.policy.UID, escalated[0].Payload["policy_uid"])
			r.NotContains(escalated[0].Payload, "step_position")

			if tt.deletePolicy {
				r.NotContains(escalated[0].Payload, "policy_name")
			} else {
				r.Equal("policy", escalated[0].Payload["policy_name"])
			}
		})
	}
}

// A severity without a person channel never makes a page wait.
func TestHold_NotWhenTheSeveritySkipsPeople(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	world := newHoldWorld(t)
	severity := models.NewSeverity(world.org.UID, "chat", "Chat", []string{"slack"}, false)
	r.NoError(world.db.CreateSeverity(t.Context(), severity))
	world.setSteps(t, &severity.UID, []int{0}, world.onBureau())
	world.open(t)
	world.runUntil(t, holdSaturday().Add(time.Hour))
	r.Empty(world.pending(t))

	world.setSteps(t, nil, []int{0}, world.onBureau())
	world.open(t)
	world.runUntil(t, holdSaturday().Add(2*time.Hour))
	r.Len(world.pending(t), 1, "positive control")
}

func TestHold_DeletedScheduleIsAFailure(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	world := newHoldWorld(t)
	world.setSteps(t, nil, []int{0}, world.onBureau())
	world.open(t)
	world.runUntil(t, holdSaturday().Add(time.Hour))
	world.setSteps(t, nil, []int{0}, userTargetOf(world.dave))
	r.NoError(world.db.DeleteOnCallSchedule(t.Context(), world.schedule.UID))

	world.runUntil(t, holdMonday())
	r.Empty(world.recipients())

	failed := world.events(t, models.EventTypeIncidentEscalationFailed)
	r.Len(failed, 1)
	r.Equal("schedule_resolve_failed", failed[0].Payload["reason"])
	r.Equal([]string{"schedule_resolve_failed"}, skipReasons(t, world.phoneTestEnv))
}

// An incident handled while the page waited is not paged, even when the sweep
// missed the job.
func TestHold_ChecksTheIncidentAgain(t *testing.T) {
	t.Parallel()

	later := holdMonday().Add(24 * time.Hour)
	handled := holdSaturday().Add(2 * time.Hour)
	suppressed := true

	tests := []struct {
		name   string
		update *models.IncidentUpdate
		want   int
	}{
		{"positive control", nil, 1},
		{"acknowledged", &models.IncidentUpdate{AcknowledgedAt: &handled}, 0},
		{"resolved", &models.IncidentUpdate{ResolvedAt: &handled}, 0},
		{"snoozed", &models.IncidentUpdate{SnoozedUntil: &later}, 0},
		{"rolled up", &models.IncidentUpdate{PagingSuppressed: &suppressed}, 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			world := newHoldWorld(t)
			world.setSteps(t, nil, []int{0}, world.onBureau())
			world.open(t)
			world.runUntil(t, holdSaturday().Add(time.Hour))

			if tt.update != nil {
				r.NoError(world.db.UpdateIncident(t.Context(), world.incident.UID, tt.update))
			}

			world.runUntil(t, holdMonday())
			r.Len(world.recipients(), tt.want)
		})
	}
}

// A page that cannot be queued is retried like a target that cannot be read,
// and recorded as skipped once the retries are spent.
func TestHold_QueueFailure(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	world := newHoldWorld(t)
	world.setSteps(t, nil, []int{0}, world.onBureau())
	world.once(t)
	world.open(t)

	step := world.pending(t)[0]
	real := world.jobs
	broken := &holdJobs{Service: real, createErr: errTestBoom}
	world.jctx.Services.Jobs = broken

	err := world.run(t, step)
	r.True(jobdef.IsRetryable(err), "%v", err)
	r.Empty(world.events(t, models.EventTypeIncidentEscalationWaiting))

	broken.createErr, broken.listErr = nil, errTestBoom
	r.True(jobdef.IsRetryable(world.run(t, step)))

	broken.listErr = nil
	broken.rows = []*models.Job{{
		UID: "bad", Status: models.JobStatusPending, Config: models.JSONMap{"hold": "not an object"},
	}}
	r.True(jobdef.IsRetryable(world.run(t, step)))

	broken.rows = []*models.Job{{
		UID: "worse", Status: models.JobStatusPending, Config: models.JSONMap{"hold": make(chan int)},
	}}
	step.RetryCount = 100
	r.NoError(world.run(t, step), "the last attempt settles the step")
	r.Equal([]string{"target_lookup_failed"}, skipReasons(t, world.phoneTestEnv))

	broken.rows = nil
	r.NoError(world.run(t, step))
	r.Len(world.pending(t), 1, "positive control")
}

// holdJobs is a job service that can fail.
type holdJobs struct {
	jobsvc.Service

	createErr, listErr error
	rows               []*models.Job
}

func (j *holdJobs) CreateJob(
	ctx context.Context, orgUID, kind string, config json.RawMessage, opts *jobsvc.JobOptions,
) (*models.Job, error) {
	if j.createErr != nil {
		return nil, j.createErr
	}

	return j.Service.CreateJob(ctx, orgUID, kind, config, opts)
}

func (j *holdJobs) ListForIncident(ctx context.Context, incidentUID, kind string) ([]*models.Job, error) {
	if j.listErr != nil || j.rows != nil {
		return j.rows, j.listErr
	}

	return j.Service.ListForIncident(ctx, incidentUID, kind)
}

// What a held page cannot read is retried; what does not exist is not.
func TestHold_LoadFailures(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	world := newHoldWorld(t)
	world.setSteps(t, nil, []int{0}, world.onBureau())
	world.open(t)
	world.runUntil(t, holdSaturday().Add(time.Hour))

	hold := world.pending(t)[0]
	world.at(holdMonday())

	orgUID := hold.OrganizationUID
	hold.OrganizationUID = nil
	r.ErrorIs(world.run(t, hold), ErrIncidentNotFound)
	hold.OrganizationUID = orgUID

	for _, table := range []string{"escalation_policies", "escalation_policy_steps", "incidents"} {
		_, err := world.db.DB().ExecContext(t.Context(), "ALTER TABLE "+table+" RENAME TO hidden_"+table)
		r.NoError(err)
		r.True(jobdef.IsRetryable(world.run(t, hold)), table)
		_, err = world.db.DB().ExecContext(t.Context(), "ALTER TABLE hidden_"+table+" RENAME TO "+table)
		r.NoError(err)
	}

	r.Empty(world.recipients())
	r.NoError(world.run(t, hold))
	r.Equal([]string{world.dave.Email}, world.recipients(), "positive control")
}
