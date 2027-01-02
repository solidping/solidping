package incidents_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/incidents"
	"github.com/fclairamb/solidping/server/internal/jobs/jobdef"
	"github.com/fclairamb/solidping/server/internal/jobs/jobsvc"
	"github.com/fclairamb/solidping/server/internal/jobs/jobtypes"
)

// heldPage queues a page that waits until opensAt, next to the job of the same
// step and repeat that queued it, which ran.
func heldPage(t *testing.T, s *resolveSetup, policy *models.EscalationPolicy, opensAt time.Time) *models.Job {
	t.Helper()

	r := require.New(t)
	ctx := t.Context()

	steps, err := s.dbSvc.ListEscalationPolicySteps(ctx, policy.UID)
	r.NoError(err)

	create := func(config jobtypes.EscalationStepJobConfig, at time.Time) *models.Job {
		config.IncidentUID, config.StepUID, config.PolicyUID = s.incident.UID, steps[0].UID, policy.UID

		raw, marshalErr := json.Marshal(config)
		r.NoError(marshalErr)

		job, createErr := s.jobs.CreateJob(ctx, s.org.UID, string(jobdef.JobTypeEscalationStep), raw,
			&jobsvc.JobOptions{ScheduledAt: &at})
		r.NoError(createErr)

		return job
	}

	ran := create(jobtypes.EscalationStepJobConfig{}, time.Now().Add(-time.Hour))
	r.NoError(s.jobs.UpdateJobStatus(ctx, ran, models.JobStatusSuccess, nil))

	return create(jobtypes.EscalationStepJobConfig{Hold: &jobtypes.EscalationHold{
		TargetUID: "target-1", ScheduleUID: "schedule-1",
		HeldAt: time.Now().Add(-time.Hour), OpensAt: opensAt,
	}}, opensAt)
}

// Acknowledge, resolve and snooze cancel a page that waits, like any other.
func TestHeldPageIsCanceledWithTheIncident(t *testing.T) {
	t.Parallel()

	week := 7 * 24 * time.Hour

	tests := map[string]func(s *resolveSetup, t *testing.T) error{
		"acknowledge": func(s *resolveSetup, t *testing.T) error {
			t.Helper()

			_, err := s.svc.AcknowledgeIncident(t.Context(), s.org.Slug,
				&incidents.AcknowledgeIncidentRequest{IncidentUID: s.incident.UID, Via: "web"})

			return err
		},
		"resolve": func(s *resolveSetup, t *testing.T) error {
			t.Helper()

			_, err := s.svc.ResolveIncident(t.Context(), s.org.Slug,
				&incidents.ResolveIncidentRequest{IncidentUID: s.incident.UID, Via: "web"})

			return err
		},
		"snooze": func(s *resolveSetup, t *testing.T) error {
			t.Helper()

			_, err := s.svc.SnoozeIncident(t.Context(), s.org.Slug,
				&incidents.SnoozeIncidentRequest{IncidentUID: s.incident.UID, Duration: &week, Via: "web"})

			return err
		},
	}

	for name, act := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			s := newResolveSetup(t)
			heldPage(t, s, threeStepPolicy(t, s), time.Now().Add(48*time.Hour))
			r.Len(liveEscalationSteps(t.Context(), t, s, s.org.UID), 1, "positive control")

			r.NoError(act(s, t))
			r.Empty(liveEscalationSteps(t.Context(), t, s, s.org.UID))
		})
	}
}

// An unacknowledgment brings the waiting page back at its own time: the other
// rungs are shifted, it is not, and it does not count to compute their shift.
func TestUnackBringsAHeldPageBackAtItsOwnTime(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx := t.Context()
	s := newResolveSetup(t)
	policy := threeStepPolicy(t, s)

	steps, err := s.dbSvc.ListEscalationPolicySteps(ctx, policy.UID)
	r.NoError(err)

	// Steps 2 and 3 of the next cycle were due half an hour ago and later.
	r.NoError(jobtypes.ScheduleEscalationCycle(ctx, s.jobs, s.incident, policy, steps[1:],
		time.Now().Add(-30*time.Minute), 1, discardLogger()))

	opening := time.Now().Add(48 * time.Hour).Truncate(time.Second).UTC()
	heldPage(t, s, policy, opening)

	for range 2 {
		before := time.Now()

		_, err = s.svc.AcknowledgeIncident(ctx, s.org.Slug,
			&incidents.AcknowledgeIncidentRequest{IncidentUID: s.incident.UID, Via: "web"})
		r.NoError(err)
		r.Empty(liveEscalationSteps(ctx, t, s, s.org.UID))

		_, err = s.svc.UnacknowledgeIncident(ctx, s.org.Slug, s.incident.UID, "", "web")
		r.NoError(err)

		live := liveEscalationSteps(ctx, t, s, s.org.UID)
		r.Len(live, 3)
		r.Nil(live[0].config.Hold)
		r.WithinDuration(before, live[0].job.ScheduledAt, 5*time.Second)
		r.WithinDuration(before.Add(10*time.Minute), live[1].job.ScheduledAt, 5*time.Second)

		r.NotNil(live[2].config.Hold)
		r.Equal("target-1", live[2].config.Hold.TargetUID)
		r.True(live[2].job.ScheduledAt.Equal(opening), "got %s", live[2].job.ScheduledAt)
	}
}

// The opening passed during the acknowledgment: the page goes now. It does not
// shift a rung that is still to come. And a page that went out never comes back.
func TestUnackAfterTheOpening(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx := t.Context()
	s := newResolveSetup(t)
	policy := threeStepPolicy(t, s)

	steps, err := s.dbSvc.ListEscalationPolicySteps(ctx, policy.UID)
	r.NoError(err)

	start := time.Now().Add(time.Hour).Truncate(time.Second)
	r.NoError(jobtypes.ScheduleEscalationCycle(ctx, s.jobs, s.incident, policy, steps[1:2], start, 1, discardLogger()))

	heldPage(t, s, policy, time.Now().Add(-10*time.Minute))

	ackUnack := func() []escalationStepJob {
		_, ackErr := s.svc.AcknowledgeIncident(ctx, s.org.Slug,
			&incidents.AcknowledgeIncidentRequest{IncidentUID: s.incident.UID, Via: "web"})
		r.NoError(ackErr)

		_, unackErr := s.svc.UnacknowledgeIncident(ctx, s.org.Slug, s.incident.UID, "", "web")
		r.NoError(unackErr)

		return liveEscalationSteps(ctx, t, s, s.org.UID)
	}

	live := ackUnack()
	r.Len(live, 2)
	r.NotNil(live[0].config.Hold)
	r.WithinDuration(time.Now(), live[0].job.ScheduledAt, 5*time.Second)
	r.True(live[1].job.ScheduledAt.Equal(start.Add(300*time.Second)), "not shifted")

	r.NoError(s.jobs.UpdateJobStatus(ctx, live[0].job, models.JobStatusSuccess, nil))

	live = ackUnack()
	r.Len(live, 1, "the page that went out does not come back")
	r.Nil(live[0].config.Hold)
}
