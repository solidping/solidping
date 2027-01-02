package jobtypes

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/notifications"
)

// alertSourceEnv is an organization with a default policy that pages bob, and
// an alert source whose own policy pages alice.
type alertSourceEnv struct {
	*reminderEnv

	source        *models.Integration
	alert         *models.Incident
	own, fallback *models.EscalationPolicy
}

func newAlertSourceEnv(t *testing.T) *alertSourceEnv {
	t.Helper()

	r := require.New(t)
	ctx := t.Context()
	env := newReminderEnv(t)

	policyOf := func(name string) *models.EscalationPolicy {
		user := models.NewUser(name + "@acme.com")
		r.NoError(env.db.CreateUser(ctx, user))
		r.NoError(env.db.CreateOrganizationMember(ctx,
			models.NewOrganizationMember(env.org.UID, user.UID, models.MemberRoleUser)))

		policy := models.NewEscalationPolicy(env.org.UID, name)
		r.NoError(env.db.CreateEscalationPolicy(ctx, policy))

		step := models.NewEscalationPolicyStep(policy.UID, 0, 0)
		target := models.NewEscalationPolicyTarget(step.UID, models.EscalationTargetUser, &user.UID, 0)
		r.NoError(env.db.ReplaceEscalationPolicySteps(ctx, policy.UID,
			[]*models.EscalationPolicyStep{step}, map[int][]*models.EscalationPolicyTarget{0: {target}}))

		return policy
	}

	own, orgPolicy := policyOf("alice"), policyOf("bob")
	r.NoError(env.db.UpdateOrganization(ctx, env.org.UID,
		models.OrganizationUpdate{DefaultEscalationPolicyUID: &orgPolicy.UID}))

	slug := "prometheus-prod"
	source := models.NewIntegration(env.org.UID, models.ConnectionTypeAlerts, "Prometheus prod")
	source.Slug = &slug
	source.Settings = models.JSONMap{models.SettingsKeyEscalationPolicyUID: own.UID}
	r.NoError(env.db.CreateChannel(ctx, source))

	key := "disk"
	incident := models.NewIncident(env.org.UID, "", time.Now(), "Disk full")
	incident.Source = models.IncidentSourceDeclared
	incident.IntegrationUID = &source.UID
	incident.AlertKey = &key
	r.NoError(env.db.CreateIncident(ctx, incident))

	return &alertSourceEnv{reminderEnv: env, source: source, alert: incident, own: own, fallback: orgPolicy}
}

// paged are the people named by a notification of the incident, a reminder
// included: both read the policy of the check LoadIncidentCheck returns.
func (e *alertSourceEnv) paged(t *testing.T, dbSvc db.Service) []string {
	t.Helper()

	check, err := LoadIncidentCheck(t.Context(), dbSvc, e.alert, false)
	require.NoError(t, err)

	users := resolveStepUsers(t.Context(), e.jctx, slog.Default(), check, "")
	out := make([]string, 0, len(users))

	for _, user := range users {
		out = append(out, user.Email)
	}

	return out
}

func TestAlertSourcePolicy(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx := t.Context()
	env := newAlertSourceEnv(t)

	r.Equal([]string{"alice@acme.com"}, env.paged(t, env.db))

	// A person adds a check with its own policy: the source's still wins.
	r.NoError(env.db.UpdateCheck(ctx, env.check.UID, &models.CheckUpdate{EscalationPolicyUID: &env.fallback.UID}))

	_, err := env.db.AddIncidentTargets(ctx, env.alert.UID, []*models.IncidentTarget{
		models.NewIncidentCheckTarget(env.org.UID, env.alert.UID, env.check.UID, nil),
	})
	r.NoError(err)

	check, err := LoadIncidentCheck(ctx, env.db, env.alert, false)
	r.NoError(err)
	r.Equal(env.check.UID, check.UID)
	r.Equal(env.own.UID, *check.EscalationPolicyUID)

	// The source cannot be read: paged through the others rather than not at all.
	r.Equal([]string{"bob@acme.com"}, env.paged(t, &sourceFaultDB{Service: env.db}))

	// Policy deleted, then none, then the source itself deleted.
	r.NoError(env.db.DeleteEscalationPolicy(ctx, env.own.UID))
	r.Equal([]string{"bob@acme.com"}, env.paged(t, env.db))

	r.NoError(env.db.UpdateChannel(ctx, env.source.UID, &models.IntegrationUpdate{Settings: &models.JSONMap{}}))
	r.Equal([]string{"bob@acme.com"}, env.paged(t, env.db))

	r.NoError(env.db.DeleteChannel(ctx, env.source.UID))
	r.Equal([]string{"bob@acme.com"}, env.paged(t, env.db))
}

type sourceFaultDB struct{ db.Service }

func (sourceFaultDB) GetChannel(context.Context, string) (*models.Integration, error) {
	return nil, errTargetsFault
}

func (sourceFaultDB) ListChannelsByUIDsIncludingDeleted(
	context.Context, string, []string,
) ([]*models.Integration, error) {
	return nil, errTargetsFault
}

// TestResolveAlertSource: the webhook channel names the source, deleted or not.
func TestResolveAlertSource(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx := t.Context()
	env := newAlertSourceEnv(t)
	log := slog.Default()

	r.Nil(resolveAlertSource(ctx, env.jctx, log, env.incident), "a check opened it")

	r.NoError(env.db.DeleteChannel(ctx, env.source.UID))
	r.Equal(&notifications.AlertSource{UID: env.source.UID, Slug: "prometheus-prod", Name: "Prometheus prod"},
		resolveAlertSource(ctx, env.jctx, log, env.alert))

	jctx := *env.jctx
	jctx.DBService = &sourceFaultDB{Service: env.db}
	r.Equal(&notifications.AlertSource{UID: env.source.UID}, resolveAlertSource(ctx, &jctx, log, env.alert))
}
