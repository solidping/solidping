package incidents

// Quiet incidents (issue #1826, spec 2026-12-27-01): a check that does not
// create incidents automatically still alerts on failure and on recovery, but
// escalates and reminds nobody.

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/jobs/jobdef"
)

// newQuietSetup is the reminder fixture (one webhook channel, 1 h reminders)
// plus an escalation policy on the check.
func newQuietSetup(t *testing.T, quiet bool) *reminderSetup {
	t.Helper()

	setup := newReminderSetup(t, nil)
	setup.check.EscalationPolicyUID = &createPolicyWithStep(
		t.Context(), t, setup.db, setup.org.UID, "pager").UID
	setup.setQuiet(t, quiet)

	require.NoError(t, setup.db.UpdateCheck(t.Context(), setup.check.UID, &models.CheckUpdate{
		EscalationPolicyUID: setup.check.EscalationPolicyUID,
	}))

	return setup
}

func (s *reminderSetup) setQuiet(t *testing.T, quiet bool) {
	t.Helper()

	s.check.QuietIncidents = quiet
	require.NoError(t, s.db.UpdateCheck(t.Context(), s.check.UID, &models.CheckUpdate{QuietIncidents: &quiet}))
}

func TestQuietIncident_AlertsWithoutEscalationNorReminder(t *testing.T) {
	t.Parallel()

	for _, tcase := range []struct {
		name  string
		quiet bool
		// followUps is the number of escalation and of reminder jobs.
		followUps int
	}{
		{"quiet", true, 0},
		// Positive control: the same fixture pages and reminds without the flag.
		{"ordinary", false, 1},
	} {
		t.Run(tcase.name, func(t *testing.T) {
			t.Parallel()
			r := require.New(t)

			setup := newQuietSetup(t, tcase.quiet)
			setup.submit(t, models.ResultStatusDown)

			incident := setup.incident(t)
			r.NotNil(incident)
			r.Equal(tcase.quiet, incident.Quiet)
			r.Len(setup.pending(t, jobdef.JobTypeNotification), 1, "the failure alerts")
			r.Equal(tcase.followUps, countEscalationJobs(t.Context(), t, setup.db, setup.org.UID))
			r.Len(setup.reminders(t), tcase.followUps)

			setup.submit(t, models.ResultStatusUp)
			r.Equal(models.IncidentStateResolved, setup.stored(t, incident).State)
			r.Len(setup.pending(t, jobdef.JobTypeNotification), 2, "the recovery alerts too")
		})
	}
}

func (s *reminderSetup) stored(t *testing.T, incident *models.Incident) *models.Incident {
	t.Helper()

	stored, err := s.db.GetIncident(t.Context(), s.org.UID, incident.UID)
	require.NoError(t, err)

	return stored
}

// A relapse reopens the incident as long as the setting did not change. After a
// change it opens a new one, so that neither kind turns into the other.
func TestQuietIncident_RelapseAfterTheSettingChanged(t *testing.T) {
	t.Parallel()

	for _, tcase := range []struct {
		name          string
		before, after bool
		wantReopened  bool
	}{
		{"still quiet", true, true, true},
		{"still ordinary", false, false, true},
		{"quiet, then ordinary", true, false, false},
		{"ordinary, then quiet", false, true, false},
	} {
		t.Run(tcase.name, func(t *testing.T) {
			t.Parallel()
			r := require.New(t)

			setup := newQuietSetup(t, tcase.before)
			setup.submit(t, models.ResultStatusDown)
			first := setup.incident(t)

			setup.submit(t, models.ResultStatusUp)
			setup.setQuiet(t, tcase.after)
			setup.submit(t, models.ResultStatusDown)

			second := setup.incident(t)
			r.NotNil(second)
			r.Equal(tcase.wantReopened, first.UID == second.UID)
			r.Equal(tcase.after, second.Quiet)
		})
	}
}

// The setting applies to the next incident, not to the open one.
func TestQuietIncident_OpenIncidentKeepsItsKind(t *testing.T) {
	t.Parallel()

	setup := newQuietSetup(t, true)
	setup.submit(t, models.ResultStatusDown)
	setup.setQuiet(t, false)
	setup.submit(t, models.ResultStatusDown)

	require.True(t, setup.incident(t).Quiet)
	require.Empty(t, setup.reminders(t))
}

func TestQuietIncident_DegradedFollowsTheCheck(t *testing.T) {
	t.Parallel()

	for _, quiet := range []bool{true, false} {
		setup := newQuietSetup(t, quiet)

		incident, err := setup.svc.OpenDegradedIncident(t.Context(), &OpenDegradedIncidentRequest{
			Check: setup.check, StartedAt: time.Now().Add(-time.Minute), Title: "api is degraded",
			Snapshot: &DegradedSnapshot{Failures: 5, FailuresWindow: 60, FailuresFired: true, CurrentlyUp: true},
		})
		require.NoError(t, err)
		require.Equal(t, quiet, incident.Quiet)
	}
}
