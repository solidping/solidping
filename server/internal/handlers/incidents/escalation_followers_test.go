package incidents_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/incidents"
)

// notifiedByStep creates an integration that is not attached to the check and
// records that an escalation step notified it, as the step job does. It is
// recorded twice: a policy that repeats notifies the same integration again.
func notifiedByStep(
	t *testing.T, s *resolveSetup, connType models.ConnectionType, name string, enabled bool,
) *models.Integration {
	t.Helper()
	r := require.New(t)

	conn := models.NewIntegration(s.org.UID, connType, name)
	conn.Enabled = enabled
	r.NoError(s.dbSvc.CreateChannel(t.Context(), conn))
	auditStepNotification(t, s, conn)
	auditStepNotification(t, s, conn)

	return conn
}

func auditStepNotification(t *testing.T, s *resolveSetup, conn *models.Integration) {
	t.Helper()

	require.NoError(t, s.dbSvc.CreateIncidentNotification(t.Context(), models.NewIncidentNotificationForJob(
		s.org.UID, s.incident.UID, string(models.EventTypeIncidentEscalated),
		models.IncidentNotificationSourceEscalationConnection,
		conn.UID, uuid.NewString(), string(conn.Type), nil, nil,
	)))
}

// TestEscalationFollowers covers issue #2037: a PagerDuty integration used only
// in an escalation step must hear the acknowledgment and the resolution, or its
// incident stays open. The webhook attached to the check is the positive
// control of every exclusion.
func TestEscalationFollowers(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		event models.EventType
		act   func(t *testing.T, s *resolveSetup) error
	}{
		{"acknowledged", models.EventTypeIncidentAcknowledged, func(t *testing.T, s *resolveSetup) error {
			t.Helper()

			_, err := s.svc.AcknowledgeIncident(t.Context(), s.org.Slug, &incidents.AcknowledgeIncidentRequest{
				IncidentUID: s.incident.UID, Via: "web",
			})

			return err
		}},
		{"resolved", models.EventTypeIncidentResolved, func(t *testing.T, s *resolveSetup) error {
			t.Helper()

			_, err := s.svc.ResolveIncident(t.Context(), s.org.Slug, &incidents.ResolveIncidentRequest{
				IncidentUID: s.incident.UID,
			})

			return err
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := require.New(t)
			s := newResolveSetup(t)

			stepOnly := notifiedByStep(t, s, models.ConnectionTypePagerduty, "pd-step", true)

			// Attached to the check and notified by a step: told once.
			both := attachChannel(t, s, models.ConnectionTypePagerduty, "pd-both", nil)
			auditStepNotification(t, s, both)

			// Not told: another channel type, a disabled integration, a deleted
			// one, and one that no step notified.
			notifiedByStep(t, s, models.ConnectionTypeDiscord, "discord-step", true)
			notifiedByStep(t, s, models.ConnectionTypePagerduty, "pd-disabled", false)

			deleted := notifiedByStep(t, s, models.ConnectionTypePagerduty, "pd-deleted", true)
			r.NoError(s.dbSvc.DeleteChannel(t.Context(), deleted.UID))

			idle := models.NewIntegration(s.org.UID, models.ConnectionTypePagerduty, "pd-idle")
			idle.Enabled = true
			r.NoError(s.dbSvc.CreateChannel(t.Context(), idle))

			r.NoError(tt.act(t, s))

			r.ElementsMatch([]string{s.connUID, both.UID, stepOnly.UID}, pendingConnections(t, s, tt.event))
		})
	}
}

// TestEscalationFollowers_DeclaredIncident covers the other lifecycle fan-out:
// a declared incident does not go through the channels of one check.
func TestEscalationFollowers_DeclaredIncident(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	s := newResolveSetup(t)

	declared := models.NewIncident(s.org.UID, "", time.Now(), "checkout is slow")
	declared.Source = models.IncidentSourceDeclared
	r.NoError(s.dbSvc.CreateIncident(t.Context(), declared))

	s.incident = declared
	stepOnly := notifiedByStep(t, s, models.ConnectionTypePagerduty, "pd-step", true)

	_, err := s.svc.ResolveIncident(t.Context(), s.org.Slug, &incidents.ResolveIncidentRequest{
		IncidentUID: declared.UID,
	})
	r.NoError(err)

	r.Equal([]string{stepOnly.UID}, pendingConnections(t, s, models.EventTypeIncidentResolved))
}
