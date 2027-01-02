package alerts_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/app/services"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/oncallschedules"
	"github.com/fclairamb/solidping/server/internal/jobs/jobdef"
	"github.com/fclairamb/solidping/server/internal/jobs/jobtypes"
	"github.com/fclairamb/solidping/server/internal/utils/clock"
)

// runStepAt plays the worker for the only pending escalation step of an alert,
// at the given time.
func (w *world) runStepAt(t *testing.T, incidentUID string, now time.Time) {
	t.Helper()

	r := require.New(t)
	pending := w.pendingSteps(t, incidentUID)
	r.Len(pending, 1)
	r.NoError(w.jobsSvc.CancelJob(t.Context(), pending[0].UID))

	raw, err := json.Marshal(pending[0].Config)
	r.NoError(err)

	run, err := (&jobtypes.EscalationStepJobDefinition{}).CreateJobRun(raw)
	r.NoError(err)

	schedules := oncallschedules.NewService(w.db)
	r.NoError(run.Run(t.Context(), &jobdef.JobContext{
		OrganizationUID: pending[0].OrganizationUID,
		DBService:       w.db, DB: w.db.DB(), Job: pending[0], Logger: slog.Default(), AppConfig: w.cfg,
		Services: &services.Registry{
			Jobs: w.jobsSvc, Clock: clock.NewFake(now),
			OnCall: func(ctx context.Context, uid string, at time.Time) (*models.User, error) {
				return schedules.Resolve(ctx, uid, at)
			},
		},
	}))
}

func (w *world) pendingSteps(t *testing.T, incidentUID string) []*models.Job {
	t.Helper()

	var out []*models.Job

	for _, job := range w.jobs(t, jobdef.JobTypeEscalationStep, "") {
		if job.Config["incidentUid"] == incidentUID && job.Status == models.JobStatusPending && job.DeletedAt == nil {
			out = append(out, job)
		}
	}

	return out
}

// scenarioOnCallHours: the policy of a source pages a schedule that is closed
// when the alert arrives. The page of an incident without a check waits for the
// opening, goes out then, and is dropped when the alert ends first.
func scenarioOnCallHours(t *testing.T, e *engine) {
	t.Helper()

	r := require.New(t)
	ctx := t.Context()
	w := e.newWorld(t, "hours-org")

	user := models.NewUser("hours-org-dave@acme.com")
	user.Name = "Dave"
	r.NoError(w.db.CreateUser(ctx, user))
	r.NoError(w.db.CreateOrganizationMember(ctx,
		models.NewOrganizationMember(w.org.UID, user.UID, models.MemberRoleUser)))

	// Open one day a week only, three days from now: closed today.
	now := time.Now().UTC()
	opening := time.Date(now.Year(), now.Month(), now.Day(), 9, 0, 0, 0, time.UTC).AddDate(0, 0, 3)

	schedule := models.NewOnCallSchedule(w.org.UID, "Office", "UTC", models.RotationTypeDaily)
	schedule.HandoffTime = "09:00"
	schedule.StartAt = now.AddDate(-1, 0, 0)
	schedule.ActiveHours = []models.ActiveHoursRange{
		{Days: []int{(int(opening.Weekday()) + 6) % 7}, From: "09:00", To: "18:00"},
	}
	r.NoError(w.db.CreateOnCallSchedule(ctx, schedule))
	r.NoError(w.db.ReplaceOnCallScheduleUsers(ctx, schedule.UID, []string{user.UID}))

	policy := models.NewEscalationPolicy(w.org.UID, "office")
	r.NoError(w.db.CreateEscalationPolicy(ctx, policy))

	step := models.NewEscalationPolicyStep(policy.UID, 0, 0)
	target := models.NewEscalationPolicyTarget(step.UID, models.EscalationTargetSchedule, &schedule.UID, 0)
	r.NoError(w.db.ReplaceEscalationPolicySteps(ctx, policy.UID,
		[]*models.EscalationPolicyStep{step}, map[int][]*models.EscalationPolicyTarget{0: {target}}))

	w.source, w.token = w.addSource(t, "Office alerts",
		map[string]any{models.SettingsKeyEscalationPolicyUID: policy.UID})

	uid := w.send(t, "opened", disk)
	w.runStepAt(t, uid, now)

	waiting := w.events(t, uid, models.EventTypeIncidentEscalationWaiting)
	r.Len(waiting, 1)
	r.Nil(waiting[0].CheckUID, "an alert has no check")
	r.NotContains(waiting[0].Payload, "check_name")
	r.Equal("Office", waiting[0].Payload["schedule_name"])
	r.Equal(opening.Format(time.RFC3339), waiting[0].Payload["waits_until"])
	r.Empty(w.events(t, uid, models.EventTypeIncidentEscalated))

	held := w.pendingSteps(t, uid)
	r.Len(held, 1)
	r.WithinDuration(opening, held[0].ScheduledAt, time.Second)

	w.runStepAt(t, uid, opening)

	escalated := w.events(t, uid, models.EventTypeIncidentEscalated)
	r.Len(escalated, 1)
	r.Nil(escalated[0].CheckUID)
	r.Equal(policy.UID, escalated[0].Payload["policy_uid"])

	targets, ok := escalated[0].Payload["targets"].([]any)
	r.True(ok)
	r.Len(targets, 1)
	r.Empty(w.events(t, uid, models.EventTypeIncidentEscalationFailed))

	// A second alert of the same key: the end arrives while its page waits.
	w.send(t, "resolved", diskEnd)
	again := w.send(t, "opened", disk)
	w.runStepAt(t, again, now)
	r.Len(w.pendingSteps(t, again), 1)

	w.send(t, "resolved", diskEnd)
	r.Empty(w.pendingSteps(t, again), "the end of the alert drops the page that waits")
}
