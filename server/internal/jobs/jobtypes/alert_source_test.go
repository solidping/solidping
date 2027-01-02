package jobtypes

import (
	"context"
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/db/postgres"
	"github.com/fclairamb/solidping/server/internal/jobs/jobdef"
	"github.com/fclairamb/solidping/server/internal/notifications"
	"github.com/fclairamb/solidping/server/internal/testsupport"
)

// portAlertSourcePG is distinct from every other embedded-Postgres port of the repo.
const portAlertSourcePG = 15735

// alertSourceEnv is an organization with a default policy that pages bob, and
// an alert source whose own policy pages alice.
type alertSourceEnv struct {
	*reminderEnv

	source        *models.Integration
	alert         *models.Incident
	own, fallback *models.EscalationPolicy
	// seq is the number of reminders sent so far.
	seq int
}

func newAlertSourceEnv(t *testing.T, env *reminderEnv) *alertSourceEnv {
	t.Helper()

	r := require.New(t)
	ctx := t.Context()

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

	// An alert reaches the default channels, at the organization's interval.
	isDefault := true
	r.NoError(env.db.UpdateChannel(ctx, env.webhook.UID, &models.IntegrationUpdate{IsDefault: &isDefault}))
	r.NoError(env.db.SetOrgParameter(ctx, env.org.UID,
		models.ParamKeyIncidentReminderInterval, reminderTestInterval, false))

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

// reminded runs the reminder job of the alert, then returns the people of the
// policy that its notification carries.
//
// A reminder goes to the channels and names nobody (mentionableEventTypes): the
// policy's own repeats page its people, see scenarioPolicies in
// internal/handlers/alerts. What the reminder must get right is the check, and
// with it the policy, it hands to the senders.
func (e *alertSourceEnv) reminded(t *testing.T, dbSvc db.Service) []string {
	t.Helper()

	r := require.New(t)
	ctx := t.Context()
	jctx := *e.jctx
	jctx.DBService = dbSvc

	cfg, err := json.Marshal(IncidentReminderJobConfig{
		OrganizationUID: e.org.UID, IncidentUID: e.alert.UID, Seq: e.seq,
	})
	r.NoError(err)

	reminder, err := (&IncidentReminderJobDefinition{}).CreateJobRun(cfg)
	r.NoError(err)
	r.NoError(reminder.Run(ctx, &jctx))

	e.seq++

	queued := e.pendingJobs(t, jobdef.JobTypeNotification)
	r.Len(queued, 1, "one reminder, to the webhook")
	r.NoError(e.jobs.CancelJob(ctx, queued[0].UID))

	raw, err := json.Marshal(queued[0].Config)
	r.NoError(err)

	run := &NotificationJobRun{}
	r.NoError(json.Unmarshal(raw, &run.config))
	r.Equal(string(models.EventTypeIncidentReminder), run.config.EventType)
	r.Equal(e.seq, run.config.ReminderSeq)

	incident, err := dbSvc.GetIncident(ctx, e.org.UID, run.config.IncidentUID)
	r.NoError(err)
	r.Equal(e.seq, incident.ReminderCount)

	check, err := loadNotificationCheck(ctx, &jctx, e.org.UID, incident)
	r.NoError(err)

	payload := run.buildPayload(ctx, &jctx, slog.Default(), e.webhook, incident, check, false)
	users := resolveStepUsers(ctx, &jctx, slog.Default(), payload.Check, "")
	out := make([]string, 0, len(users))

	for _, user := range users {
		out = append(out, user.Email)
	}

	return out
}

func TestAlertSourcePolicy(t *testing.T) {
	t.Parallel()

	testAlertSourcePolicy(t, newAlertSourceEnv(t, newReminderEnv(t)))
}

func TestAlertSourcePolicyPostgres(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("skipping embedded-postgres test in -short mode")
	}

	ctx := t.Context()

	dbSvc, err := postgres.New(ctx, &postgres.Config{Embedded: true, Port: portAlertSourcePG, RunMode: "test"})
	if err != nil {
		testsupport.PostgresUnavailable(t, err)
	}

	t.Cleanup(func() { _ = dbSvc.Close() })

	if initErr := dbSvc.Initialize(ctx); initErr != nil {
		testsupport.PostgresInitFailed(t, initErr)
	}

	testAlertSourcePolicy(t, newAlertSourceEnv(t, newReminderEnvOn(t, dbSvc)))
}

// testAlertSourcePolicy: each reminder of an alert reads the source's policy
// again, and the organization's when it is empty or deleted.
func testAlertSourcePolicy(t *testing.T, env *alertSourceEnv) {
	t.Helper()

	r := require.New(t)
	ctx := t.Context()

	r.Equal([]string{"alice@acme.com"}, env.reminded(t, env.db))

	// A person adds a check with its own policy: the source's still wins.
	r.NoError(env.db.UpdateCheck(ctx, env.check.UID, &models.CheckUpdate{EscalationPolicyUID: &env.fallback.UID}))

	_, err := env.db.AddIncidentTargets(ctx, env.alert.UID, []*models.IncidentTarget{
		models.NewIncidentCheckTarget(env.org.UID, env.alert.UID, env.check.UID, nil),
	})
	r.NoError(err)

	check, err := LoadIncidentCheck(ctx, env.db, env.alert, false)
	r.NoError(err)
	r.Equal(env.check.UID, check.UID)
	r.Equal([]string{"alice@acme.com"}, env.reminded(t, env.db))

	// The source cannot be read: the others rather than nobody.
	r.Equal([]string{"bob@acme.com"}, env.reminded(t, &sourceFaultDB{Service: env.db}))

	// Policy deleted, then none, then the source itself deleted.
	r.NoError(env.db.DeleteEscalationPolicy(ctx, env.own.UID))
	r.Equal([]string{"bob@acme.com"}, env.reminded(t, env.db))

	r.NoError(env.db.UpdateChannel(ctx, env.source.UID, &models.IntegrationUpdate{Settings: &models.JSONMap{}}))
	r.Equal([]string{"bob@acme.com"}, env.reminded(t, env.db))

	r.NoError(env.db.DeleteChannel(ctx, env.source.UID))
	r.Equal([]string{"bob@acme.com"}, env.reminded(t, env.db))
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
	env := newAlertSourceEnv(t, newReminderEnv(t))
	log := slog.Default()

	r.Nil(resolveAlertSource(ctx, env.jctx, log, env.incident), "a check opened it")

	r.NoError(env.db.DeleteChannel(ctx, env.source.UID))
	r.Equal(&notifications.AlertSource{UID: env.source.UID, Slug: "prometheus-prod", Name: "Prometheus prod"},
		resolveAlertSource(ctx, env.jctx, log, env.alert))

	jctx := *env.jctx
	jctx.DBService = &sourceFaultDB{Service: env.db}
	r.Equal(&notifications.AlertSource{UID: env.source.UID}, resolveAlertSource(ctx, &jctx, log, env.alert))
}
