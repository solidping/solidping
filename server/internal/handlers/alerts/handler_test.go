package alerts_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/app/services"
	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/db/postgres"
	"github.com/fclairamb/solidping/server/internal/db/sqlite"
	"github.com/fclairamb/solidping/server/internal/handlers/alerts"
	"github.com/fclairamb/solidping/server/internal/handlers/incidents"
	"github.com/fclairamb/solidping/server/internal/handlers/integrations"
	"github.com/fclairamb/solidping/server/internal/httpx"
	"github.com/fclairamb/solidping/server/internal/jobs/jobdef"
	"github.com/fclairamb/solidping/server/internal/jobs/jobsvc"
	"github.com/fclairamb/solidping/server/internal/jobs/jobtypes"
	"github.com/fclairamb/solidping/server/internal/notifier"
	"github.com/fclairamb/solidping/server/internal/testsupport"
	"github.com/fclairamb/solidping/server/internal/utils/clock"
)

// portAlertsPG is distinct from every other embedded-Postgres port of the repo.
const portAlertsPG = 15734

// engine is one database with the services on top of it. Each scenario works in
// its own organization, so that all of them can share a PostgreSQL.
type engine struct {
	db           db.Service
	jobsSvc      jobsvc.Service
	incidents    *incidents.Service
	integrations *integrations.Service
	router       *httpx.Router
	cfg          *config.Config
}

func newEngine(dbSvc db.Service) *engine {
	jobs := jobsvc.NewService(dbSvc.DB(), dbSvc, notifier.NewLocalEventNotifier(), nil)
	cfg := &config.Config{}

	e := &engine{
		db: dbSvc, jobsSvc: jobs, cfg: cfg,
		incidents:    incidents.NewService(dbSvc, jobs, clock.Real{}, nil),
		integrations: integrations.NewService(dbSvc, nil, nil, cfg),
		router:       httpx.New(),
	}
	e.integrations.SetAlertSourceCloser(e.incidents)
	e.router.POST("/api/v1/alerts/:org/:source",
		alerts.NewHandler(dbSvc, e.integrations, e.incidents, cfg).Receive)

	return e
}

func newSQLiteEngine(t *testing.T) *engine {
	t.Helper()

	dbSvc, err := sqlite.New(t.Context(), sqlite.Config{InMemory: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = dbSvc.Close() })
	require.NoError(t, dbSvc.Initialize(t.Context()))

	return newEngine(dbSvc)
}

// world is an organization with an alert source and a default channel.
type world struct {
	*engine

	org     *models.Organization
	source  *integrations.IntegrationResponse
	token   string
	channel *models.Integration
}

func (e *engine) newWorld(t *testing.T, slug string) *world {
	t.Helper()

	r := require.New(t)
	ctx := t.Context()

	org := models.NewOrganization(slug, "Acme")
	r.NoError(e.db.CreateOrganization(ctx, org))
	r.NoError(e.db.SetOrgParameter(ctx, org.UID, models.ParamKeyIncidentReminderInterval, 3600, false))

	channel := models.NewIntegration(org.UID, models.ConnectionTypeWebhook, "ops")
	channel.Enabled, channel.IsDefault = true, true
	r.NoError(e.db.CreateChannel(ctx, channel))

	out := &world{engine: e, org: org, channel: channel}
	out.source, out.token = out.addSource(t, "Prometheus prod", nil)

	return out
}

func (w *world) addSource(
	t *testing.T, name string, settings map[string]any,
) (*integrations.IntegrationResponse, string) {
	t.Helper()

	if settings == nil {
		settings = map[string]any{}
	}

	source, err := w.integrations.CreateIntegration(t.Context(), w.org.Slug, integrations.CreateIntegrationRequest{
		Type: string(models.ConnectionTypeAlerts), Name: name, Settings: settings,
	})
	require.NoError(t, err)

	token, _ := source.Settings["token"].(string)
	require.Regexp(t, `^spa_[0-9a-f]{64}$`, token)

	return source, token
}

func (w *world) path() string { return "/api/v1/alerts/" + w.org.Slug + "/" + *w.source.Slug }

type answer struct {
	Status      int    `json:"-"`
	Result      string `json:"result"`
	IncidentUID string `json:"incidentUid"`
	Code        string `json:"code"`
	raw         string
}

func (w *world) do(t *testing.T, path, token string, body io.Reader) answer {
	t.Helper()

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, body)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	rec := httptest.NewRecorder()
	w.router.ServeHTTP(rec, req)

	out := answer{Status: rec.Code, raw: rec.Body.String()}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)

	return out
}

func (w *world) post(t *testing.T, body string) answer {
	t.Helper()

	return w.do(t, w.path(), w.token, strings.NewReader(body))
}

// send posts a message that must be accepted with this result.
func (w *world) send(t *testing.T, want, body string) string {
	t.Helper()

	got := w.post(t, body)
	require.Equal(t, http.StatusOK, got.Status, got.raw)
	require.Equal(t, want, got.Result)

	return got.IncidentUID
}

func (w *world) incident(t *testing.T, uid string) *models.Incident {
	t.Helper()

	incident, err := w.db.GetIncident(t.Context(), w.org.UID, uid)
	require.NoError(t, err)

	return incident
}

func (w *world) listed(t *testing.T) []*models.Incident {
	t.Helper()

	list, _, err := w.db.ListIncidents(t.Context(), &models.ListIncidentsFilter{
		OrganizationUID: w.org.UID, IntegrationUID: w.source.UID,
	})
	require.NoError(t, err)

	return list
}

// jobs returns the jobs of a type, of one incident event when eventType is set.
func (w *world) jobs(t *testing.T, jobType jobdef.JobType, eventType models.EventType) []*models.Job {
	t.Helper()

	all, err := w.db.ListJobs(t.Context(), &w.org.UID, 1000)
	require.NoError(t, err)

	var out []*models.Job

	for _, job := range all {
		if job.Type == string(jobType) && (eventType == "" || job.Config["eventType"] == string(eventType)) {
			out = append(out, job)
		}
	}

	return out
}

func (w *world) events(t *testing.T, incidentUID string, eventType models.EventType) []*models.Event {
	t.Helper()

	events, err := w.db.ListEvents(t.Context(), &models.ListEventsFilter{
		OrganizationUID: w.org.UID, IncidentUID: &incidentUID, Limit: 100,
	})
	require.NoError(t, err)

	var out []*models.Event

	for _, event := range events {
		if event.EventType == eventType {
			out = append(out, event)
		}
	}

	return out
}

// addPolicy stores an escalation policy of one step, repeated once, that pages
// a member of its own.
func (w *world) addPolicy(t *testing.T, name string) *models.EscalationPolicy {
	t.Helper()

	user := models.NewUser(w.org.Slug + "-" + strings.ReplaceAll(name, " ", "-") + "@acme.com")
	user.Name = name
	require.NoError(t, w.db.CreateUser(t.Context(), user))
	require.NoError(t, w.db.CreateOrganizationMember(t.Context(),
		models.NewOrganizationMember(w.org.UID, user.UID, models.MemberRoleUser)))

	repeatAfter := 60
	policy := models.NewEscalationPolicy(w.org.UID, name)
	policy.RepeatMax, policy.RepeatAfterSeconds = 1, &repeatAfter
	require.NoError(t, w.db.CreateEscalationPolicy(t.Context(), policy))

	step := models.NewEscalationPolicyStep(policy.UID, 0, 0)
	target := models.NewEscalationPolicyTarget(step.UID, models.EscalationTargetUser, &user.UID, 0)
	require.NoError(t, w.db.ReplaceEscalationPolicySteps(t.Context(), policy.UID,
		[]*models.EscalationPolicyStep{step}, map[int][]*models.EscalationPolicyTarget{0: {target}}))

	return policy
}

func (w *world) setOrgPolicy(t *testing.T, policy *models.EscalationPolicy) {
	t.Helper()

	require.NoError(t, w.db.UpdateOrganization(t.Context(), w.org.UID, models.OrganizationUpdate{
		DefaultEscalationPolicyUID: &policy.UID,
	}))
}

// pagedPolicies are the policies of the escalation steps queued so far.
func (w *world) pagedPolicies(t *testing.T) []string {
	t.Helper()

	jobs := w.jobs(t, jobdef.JobTypeEscalationStep, "")
	out := make([]string, 0, len(jobs))

	for _, job := range jobs {
		policyUID, _ := job.Config["policyUid"].(string)
		out = append(out, policyUID)
	}

	return out
}

// firstPolicy is the policy of the only escalation step queued for an incident.
func (w *world) firstPolicy(t *testing.T, incidentUID string) any {
	t.Helper()

	var out []any

	for _, job := range w.jobs(t, jobdef.JobTypeEscalationStep, "") {
		if job.Config["incidentUid"] == incidentUID {
			out = append(out, job.Config["policyUid"])
		}
	}

	require.Len(t, out, 1)

	return out[0]
}

// runJob runs the only pending job of a type for an incident.
func (w *world) runJob(t *testing.T, incidentUID string, def jobdef.JobDefinition) {
	t.Helper()

	r := require.New(t)

	var pending []*models.Job

	for _, job := range w.jobs(t, def.Type(), "") {
		if job.Config["incidentUid"] == incidentUID && job.Status == models.JobStatusPending && job.DeletedAt == nil {
			pending = append(pending, job)
		}
	}

	r.Len(pending, 1)

	// The worker claims a job before it runs it.
	r.NoError(w.jobsSvc.CancelJob(t.Context(), pending[0].UID))

	raw, err := json.Marshal(pending[0].Config)
	r.NoError(err)

	run, err := def.CreateJobRun(raw)
	r.NoError(err)
	r.NoError(run.Run(t.Context(), &jobdef.JobContext{
		DBService: w.db, DB: w.db.DB(), Job: pending[0], Logger: slog.Default(), AppConfig: w.cfg,
		Services: &services.Registry{Jobs: w.jobsSvc, Clock: clock.Real{}},
	}))
}

// requirePages runs the jobs an open alert queued: the first step of the policy
// and its repeat page the person of that policy, and the incident reminder goes
// to the default channel, once, whatever the policy.
func (w *world) requirePages(t *testing.T, incidentUID string, policy *models.EscalationPolicy) {
	t.Helper()

	r := require.New(t)
	reminded := len(w.jobs(t, jobdef.JobTypeNotification, models.EventTypeIncidentReminder))

	w.runJob(t, incidentUID, &jobtypes.EscalationStepJobDefinition{})
	w.runJob(t, incidentUID, &jobtypes.EscalationStepJobDefinition{})

	steps := w.events(t, incidentUID, models.EventTypeIncidentEscalated)
	r.Len(steps, 2)

	repeats := make([]string, 0, len(steps))

	for _, step := range steps {
		repeats = append(repeats, fmt.Sprint(step.Payload["repeat_index"]))
		r.Equal(policy.UID, step.Payload["policy_uid"])

		targets, ok := step.Payload["targets"].([]any)
		r.True(ok)
		r.Len(targets, 1)

		target, ok := targets[0].(map[string]any)
		r.True(ok)
		r.Equal(policy.Name, target["name"], "the person of the policy")
	}

	r.ElementsMatch([]string{"0", "1"}, repeats)

	w.runJob(t, incidentUID, &jobtypes.IncidentReminderJobDefinition{})

	reminders := w.jobs(t, jobdef.JobTypeNotification, models.EventTypeIncidentReminder)
	r.Len(reminders, reminded+1)

	for _, job := range reminders {
		r.Equal(w.channel.UID, job.Config["connectionUid"])
	}
}

const (
	disk      = `{"status":"firing","groupKey":"disk","title":"Disk full","message":"91% used"}`
	diskEnd   = `{"status":"resolved","groupKey":"disk","title":"Disk full"}`
	twoOfDisk = `{"status":"firing","groupKey":"disk","title":"Other","message":"Other",
		"alerts":[{"status":"firing"},{"status":"firing"}]}`
	oneRecovered = `{"status":"firing","groupKey":"disk","alerts":[{"status":"resolved"},{"status":"firing"}]}`
)

// scenarios run on both engines.
func scenarios() map[string]func(*testing.T, *engine) {
	return map[string]func(*testing.T, *engine){
		"life":             scenarioLife,
		"by-hand":          scenarioClosedByHand,
		"parallel":         scenarioParallel,
		"long-key":         scenarioLongKey,
		"limit":            scenarioLimit,
		"source-removed":   scenarioSourceRemoved,
		"delete-retried":   scenarioDeleteRetried,
		"policies":         scenarioPolicies,
		"maintenance":      scenarioMaintenance,
		"hostile-values":   scenarioHostileValues,
		"sources-separate": scenarioSourcesAreSeparate,
		"on-call-hours":    scenarioOnCallHours,
	}
}

func TestAlertsSQLite(t *testing.T) {
	t.Parallel()

	for name, scenario := range scenarios() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			scenario(t, newSQLiteEngine(t))
		})
	}
}

func TestAlertsPostgres(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("skipping embedded-postgres test in -short mode")
	}

	ctx := t.Context()

	dbSvc, err := postgres.New(ctx, &postgres.Config{Embedded: true, Port: portAlertsPG, RunMode: "test"})
	if err != nil {
		testsupport.PostgresUnavailable(t, err)
	}

	t.Cleanup(func() { _ = dbSvc.Close() })

	if initErr := dbSvc.Initialize(ctx); initErr != nil {
		testsupport.PostgresInitFailed(t, initErr)
	}

	shared := newEngine(dbSvc)

	for name, scenario := range scenarios() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			scenario(t, shared)
		})
	}
}

// scenarioLife walks an alert from its start to its return.
func scenarioLife(t *testing.T, e *engine) {
	t.Helper()

	r := require.New(t)
	w := e.newWorld(t, "life-org")

	r.Empty(w.send(t, "ignored", diskEnd), "an end of nothing opens nothing")

	// New alert: an incident, the default channels.
	uid := w.send(t, "opened", disk)
	incident := w.incident(t, uid)
	r.Equal("Disk full", *incident.Title)
	r.Equal("91% used", *incident.Description)
	r.Equal(models.IncidentSourceDeclared, incident.Source)
	r.Equal(w.source.UID, *incident.IntegrationUID)
	r.Empty(incident.CheckUID)
	r.Len(w.jobs(t, jobdef.JobTypeNotification, models.EventTypeIncidentCreated), 1)
	r.Len(w.jobs(t, jobdef.JobTypeIncidentReminder, ""), 1)

	targets, err := w.db.ListIncidentTargets(t.Context(), uid)
	r.NoError(err)
	r.Empty(targets)

	created := w.events(t, uid, models.EventTypeIncidentCreated)
	r.Len(created, 1)
	r.Equal("Prometheus prod", created[0].Payload["alert_source_name"])

	// A person edits it and takes it.
	title, ackedAt := "Disk of db-1", time.Now().Truncate(time.Second)
	snoozed := ackedAt.Add(time.Hour)
	r.NoError(w.db.UpdateIncident(t.Context(), uid, &models.IncidentUpdate{
		Title: &title, AcknowledgedAt: &ackedAt, SnoozedUntil: &snoozed,
	}))

	// Already open: the list is refreshed, and nothing else changes.
	r.Equal(uid, w.send(t, "updated", twoOfDisk))
	r.Equal(uid, w.send(t, "updated", oneRecovered), "one machine recovered: still open")

	incident = w.incident(t, uid)
	r.Equal(models.IncidentStateActive, incident.State)
	r.Equal(title, *incident.Title)
	r.Equal("91% used", *incident.Description)
	r.NotNil(incident.AcknowledgedAt)
	r.NotNil(incident.SnoozedUntil)
	r.EqualValues(2, incident.Details["alertCount"])
	r.Len(incident.Details["alerts"], 2)
	r.Len(w.jobs(t, jobdef.JobTypeNotification, models.EventTypeIncidentCreated), 1, "nobody is paged again")

	// End: resolved and announced, by the source.
	r.Equal(uid, w.send(t, "resolved", diskEnd))

	incident = w.incident(t, uid)
	r.Equal(models.IncidentStateResolved, incident.State)
	r.Equal(models.ResolutionTypeAuto, *incident.ResolutionType)
	r.Nil(incident.ResolvedBy)
	r.NotNil(incident.ResolvedAt)
	r.Len(w.jobs(t, jobdef.JobTypeNotification, models.EventTypeIncidentResolved), 1)

	resolved := w.events(t, uid, models.EventTypeIncidentResolved)
	r.Len(resolved, 1)
	r.Equal("Prometheus prod", resolved[0].Payload["alert_source_name"])
	r.Equal("alert_source", resolved[0].Payload["via"])

	r.Empty(w.send(t, "ignored", diskEnd))

	// The alert comes back: a new incident.
	r.NotEqual(uid, w.send(t, "opened", disk))
}

// scenarioClosedByHand: resolved by a person while the tool still says firing.
func scenarioClosedByHand(t *testing.T, e *engine) {
	t.Helper()

	w := e.newWorld(t, "hand-org")
	uid := w.send(t, "opened", disk)

	_, err := w.incidents.ResolveIncident(t.Context(), w.org.Slug, &incidents.ResolveIncidentRequest{
		IncidentUID: uid, Via: "web",
	})
	require.NoError(t, err)

	require.NotEqual(t, uid, w.send(t, "opened", disk))
	require.Len(t, w.listed(t), 2)
}

// scenarioParallel sends 20 identical starts together, then 20 ends.
func scenarioParallel(t *testing.T, e *engine) {
	t.Helper()

	r := require.New(t)
	w := e.newWorld(t, "parallel-org")
	w.setOrgPolicy(t, w.addPolicy(t, "default"))

	together := func(body string) map[string]int {
		const senders = 20

		var (
			group sync.WaitGroup
			lock  sync.Mutex
			start = make(chan struct{})
			out   = map[string]int{}
		)

		for range senders {
			group.Go(func() {
				<-start

				got := w.post(t, body)

				lock.Lock()
				defer lock.Unlock()

				out[fmt.Sprintf("%d %s", got.Status, got.Result)]++
			})
		}

		close(start)
		group.Wait()

		return out
	}

	r.Equal(map[string]int{"200 opened": 1, "200 updated": 19}, together(disk))
	r.Len(w.listed(t), 1)
	r.Len(w.jobs(t, jobdef.JobTypeNotification, models.EventTypeIncidentCreated), 1)
	r.Len(w.jobs(t, jobdef.JobTypeEscalationStep, ""), 1)

	r.Equal(map[string]int{"200 resolved": 1, "200 ignored": 19}, together(diskEnd))
	r.Len(w.jobs(t, jobdef.JobTypeNotification, models.EventTypeIncidentResolved), 1)
	r.Len(w.events(t, w.listed(t)[0].UID, models.EventTypeIncidentResolved), 1)
}

func scenarioLongKey(t *testing.T, e *engine) {
	t.Helper()

	r := require.New(t)
	w := e.newWorld(t, "longkey-org")
	key := strings.Repeat("k", 10*1024)
	body := func(status, key string) string {
		return fmt.Sprintf(`{"status":%q,"groupKey":%q,"title":"Long"}`, status, key)
	}

	uid := w.send(t, "opened", body("firing", key))
	r.Regexp(`^sha256:[0-9a-f]{64}$`, *w.incident(t, uid).AlertKey)
	r.Equal(uid, w.send(t, "updated", body("firing", key)))
	r.Empty(w.send(t, "ignored", body("resolved", key+"k")), "a longer key is another alert")
	r.Equal(uid, w.send(t, "resolved", body("resolved", key)))

	edge := w.send(t, "opened", body("firing", key[:200]))
	r.Equal(key[:200], *w.incident(t, edge).AlertKey, "200 bytes are stored as they are")
}

// scenarioLimit: at 100 open incidents, only a new alert is refused.
func scenarioLimit(t *testing.T, e *engine) {
	t.Helper()

	r := require.New(t)
	w := e.newWorld(t, "limit-org")

	for i := range incidents.MaxOpenAlertIncidents {
		incident := models.NewIncident(w.org.UID, "", time.Now(), "Alert")
		incident.Source = models.IncidentSourceDeclared
		incident.IntegrationUID = &w.source.UID
		key := fmt.Sprintf("key-%d", i)
		incident.AlertKey = &key
		r.NoError(w.db.CreateIncident(t.Context(), incident))
	}

	refused := w.post(t, disk)
	r.Equal(http.StatusTooManyRequests, refused.Status, refused.raw)
	r.Len(w.listed(t), incidents.MaxOpenAlertIncidents)

	w.send(t, "updated", `{"groupKey":"key-7"}`)
	w.send(t, "resolved", `{"groupKey":"key-7","status":"ok"}`)
	w.send(t, "opened", disk)
}

// scenarioSourceRemoved: the end can no longer arrive.
func scenarioSourceRemoved(t *testing.T, e *engine) {
	t.Helper()

	r := require.New(t)
	ctx := t.Context()
	w := e.newWorld(t, "removed-org")

	check := func(uid string) {
		incident := w.incident(t, uid)
		r.Equal(models.IncidentStateResolved, incident.State)
		r.Equal(models.ResolutionTypeSourceRemoved, *incident.ResolutionType)
		r.Len(w.events(t, uid, models.EventTypeIncidentResolved), 1)
	}

	first, second := w.send(t, "opened", disk), w.send(t, "opened", `{"groupKey":"cpu"}`)

	off, on := false, true
	_, err := w.integrations.UpdateIntegration(ctx, w.org.Slug, w.source.UID,
		integrations.UpdateIntegrationRequest{Enabled: &off})
	r.NoError(err)
	check(first)
	check(second)
	r.Len(w.jobs(t, jobdef.JobTypeNotification, models.EventTypeIncidentResolved), 2)
	r.Equal(http.StatusForbidden, w.post(t, disk).Status)

	_, err = w.integrations.UpdateIntegration(ctx, w.org.Slug, w.source.UID,
		integrations.UpdateIntegrationRequest{Enabled: &on})
	r.NoError(err)

	third := w.send(t, "opened", disk)
	r.NoError(w.integrations.DeleteIntegration(ctx, w.org.Slug, w.source.UID))
	check(third)
	r.Equal(http.StatusUnauthorized, w.post(t, disk).Status)

	// The incident still names the deleted source.
	response, err := w.incidents.GetIncident(ctx, w.org.Slug, third, &incidents.GetIncidentOptions{})
	r.NoError(err)
	r.Equal(&incidents.AlertSourceResponse{
		UID: w.source.UID, Slug: "prometheus-prod", Name: "Prometheus prod",
	}, response.AlertSource)

	// An alert read just before the source went away closes what it opened.
	source, err := w.db.ListChannelsByUIDsIncludingDeleted(ctx, w.org.UID, []string{w.source.UID})
	r.NoError(err)
	r.Len(source, 1)

	result, late, err := w.incidents.ReceiveAlert(ctx, source[0], &incidents.SourceAlert{Key: "late", Title: "Late"})
	r.NoError(err)
	r.Equal(incidents.AlertOpened, result)
	check(late.UID)
}

var errCloser = errors.New("the incidents could not be closed")

// racingCloser lets an alert that was already past the door in while the
// incidents of its source are being closed, then fails as often as asked.
type racingCloser struct {
	incidents *incidents.Service
	failures  int
	late      []string
}

func (c *racingCloser) ResolveOnAlertSourceRemoved(ctx context.Context, source *models.Integration) error {
	if err := c.incidents.ResolveOnAlertSourceRemoved(ctx, source); err != nil {
		return err
	}

	// It read the source before the deletion began.
	stale := *source
	stale.Enabled = true

	_, late, err := c.incidents.ReceiveAlert(ctx, &stale, &incidents.SourceAlert{Key: "late", Title: "Late"})
	if err != nil {
		return err
	}

	c.late = append(c.late, late.UID)

	if c.failures > 0 {
		c.failures--

		return errCloser
	}

	return nil
}

// scenarioDeleteRetried: a deletion that fails halfway can be tried again, and
// an alert that arrives during it leaves nothing open.
func scenarioDeleteRetried(t *testing.T, e *engine) {
	t.Helper()

	r := require.New(t)
	ctx := t.Context()
	w := e.newWorld(t, "retried-org")
	uid := w.send(t, "opened", disk)

	closer := &racingCloser{incidents: w.incidents, failures: 1}
	svc := integrations.NewService(w.db, nil, nil, w.cfg)
	svc.SetAlertSourceCloser(closer)

	r.ErrorIs(svc.DeleteIntegration(ctx, w.org.Slug, w.source.UID), errCloser)
	r.Equal(http.StatusForbidden, w.post(t, disk).Status, "disabled, not deleted")

	r.NoError(svc.DeleteIntegration(ctx, w.org.Slug, w.source.UID))
	r.Equal(http.StatusUnauthorized, w.post(t, disk).Status)

	r.Len(closer.late, 2)

	for _, incidentUID := range append(closer.late, uid) {
		incident := w.incident(t, incidentUID)
		r.Equal(models.IncidentStateResolved, incident.State)
		r.Equal(models.ResolutionTypeSourceRemoved, *incident.ResolutionType)
	}
}

// scenarioPolicies: the source's policy, else the organization's, for the first
// step and for what reminds of the alert after it.
func scenarioPolicies(t *testing.T, e *engine) {
	t.Helper()

	r := require.New(t)
	ctx := t.Context()
	w := e.newWorld(t, "policy-org")
	own, org := w.addPolicy(t, "database team"), w.addPolicy(t, "default")
	w.setOrgPolicy(t, org)

	uid := w.send(t, "opened", disk)
	r.Equal([]string{org.UID}, w.pagedPolicies(t), "a source without a policy uses the organization's")
	w.requirePages(t, uid, org)

	w.source, w.token = w.addSource(t, "Databases", map[string]any{"escalationPolicyUid": own.UID})
	uid = w.send(t, "opened", disk)
	r.Equal(own.UID, w.firstPolicy(t, uid))
	w.requirePages(t, uid, own)
	w.send(t, "resolved", diskEnd)

	r.NoError(w.db.DeleteEscalationPolicy(ctx, own.UID))
	uid = w.send(t, "opened", disk)
	r.Equal(org.UID, w.firstPolicy(t, uid), "a deleted policy falls back to the organization's")
	w.requirePages(t, uid, org)
}

// scenarioMaintenance: an alert passes through an active window of the
// organization's checks.
func scenarioMaintenance(t *testing.T, e *engine) {
	t.Helper()

	r := require.New(t)
	ctx := t.Context()
	w := e.newWorld(t, "maintenance-org")

	check := models.NewCheck(w.org.UID, "database", "http")
	r.NoError(w.db.CreateCheck(ctx, check))

	end := time.Now().Add(time.Hour)
	window := models.NewMaintenanceWindow(w.org.UID, "Upgrade", time.Now().Add(-time.Hour), &end)
	r.NoError(w.db.CreateMaintenanceWindow(ctx, window))
	r.NoError(w.db.SetMaintenanceWindowChecks(ctx, window.UID, []string{check.UID}, nil))

	w.send(t, "opened", disk)
	r.Len(w.jobs(t, jobdef.JobTypeNotification, models.EventTypeIncidentCreated), 1)
}

// scenarioHostileValues: what PostgreSQL refuses in a text or a JSON column
// must not lose the alert.
func scenarioHostileValues(t *testing.T, e *engine) {
	t.Helper()

	r := require.New(t)
	w := e.newWorld(t, "hostile-org")

	uid := w.send(t, "opened", `{"groupKey":"a\u0000b","title":"T\u0000itle","message":"\u0000m \ud800",
		"alerts":[{"labels":{"na\u0000me":"va\u0000lue"}}]}`)
	r.Equal("ab", *w.incident(t, uid).AlertKey)
	r.Equal("Title", *w.incident(t, uid).Title)

	// Invalid UTF-8 inside a string.
	w.send(t, "opened", "{\"groupKey\":\"\xff\xfe\",\"title\":\"\xff\"}")
}

// scenarioSourcesAreSeparate: the same key in two sources is two alerts.
func scenarioSourcesAreSeparate(t *testing.T, e *engine) {
	t.Helper()

	w := e.newWorld(t, "separate-org")
	first := w.send(t, "opened", disk)

	w.source, w.token = w.addSource(t, "Prometheus prod", nil)
	require.Equal(t, "prometheus-prod-2", *w.source.Slug, "a taken slug gets a number")
	require.NotEqual(t, first, w.send(t, "opened", disk))
	w.send(t, "resolved", diskEnd)
	require.Equal(t, models.IncidentStateActive, w.incident(t, first).State)
}

// unreadable fails the test when anything reads the body.
type unreadable struct{ t *testing.T }

func (u unreadable) Read([]byte) (int, error) {
	u.t.Error("the body was read before the token was checked")

	return 0, io.EOF
}

func TestReceiveAuthentication(t *testing.T) {
	t.Parallel()

	w := newSQLiteEngine(t).newWorld(t, "auth-org")

	refused := map[string]struct{ path, token string }{
		"wrong token":          {w.path(), "spa_wrong"},
		"no token":             {w.path(), ""},
		"unknown source":       {"/api/v1/alerts/auth-org/nothing", w.token},
		"unknown organization": {"/api/v1/alerts/nobody/prometheus-prod", w.token},
		"a channel":            {"/api/v1/alerts/auth-org/" + w.channel.UID, w.token},
	}

	bodies := make([]string, 0, len(refused))

	for name, tc := range refused {
		got := w.do(t, tc.path, tc.token, unreadable{t})
		require.Equal(t, http.StatusUnauthorized, got.Status, name)
		bodies = append(bodies, got.raw)
	}

	for _, body := range bodies {
		require.Equal(t, bodies[0], body, "every refusal reads the same")
	}

	accepted := map[string]struct{ path, token string }{
		"by slug":         {w.path(), w.token},
		"by UID":          {"/api/v1/alerts/auth-org/" + w.source.UID, w.token},
		"token parameter": {w.path() + "?token=" + w.token, ""},
	}
	for name, tc := range accepted {
		got := w.do(t, tc.path, tc.token, strings.NewReader(disk))
		require.Equal(t, http.StatusOK, got.Status, name)
	}

	// The header wins, and an empty one leaves the parameter.
	require.Equal(t, http.StatusUnauthorized,
		w.do(t, w.path()+"?token="+w.token, "wrong", strings.NewReader(disk)).Status)
}

func TestReceiveBodies(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	w := newSQLiteEngine(t).newWorld(t, "body-org")

	for _, body := range []string{"", "nope", "[]", "null", `"text"`, `{"a":1} trailing`} {
		got := w.post(t, body)
		r.Equal(http.StatusBadRequest, got.Status, body)
		r.Equal("VALIDATION_ERROR", got.Code)
	}

	padded := func(size int) string {
		const head, tail = `{"groupKey":"big","pad":"`, `"}`

		return head + strings.Repeat("x", size-len(head)-len(tail)) + tail
	}

	r.Equal(http.StatusRequestEntityTooLarge, w.post(t, padded(1<<20+1)).Status)
	r.Equal(http.StatusOK, w.post(t, padded(1<<20)).Status)

	broken := w.do(t, w.path(), w.token, io.MultiReader(strings.NewReader("{"), failingReader{}))
	r.Equal(http.StatusBadRequest, broken.Status)
}

type failingReader struct{}

var errBroken = errors.New("connection lost")

func (failingReader) Read([]byte) (int, error) { return 0, errBroken }

func TestReceiveDisabledType(t *testing.T) {
	t.Parallel()

	w := newSQLiteEngine(t).newWorld(t, "type-org")
	w.cfg.Integrations.Disabled = []string{"alerts"}

	require.Equal(t, http.StatusForbidden, w.do(t, w.path(), w.token, unreadable{t}).Status)
}

// faulty answers an error where a real database would only once in a while.
type faulty struct {
	db.Service

	org, sources bool
}

var errDatabase = errors.New("the database is away")

func (f *faulty) GetOrganizationBySlug(ctx context.Context, slug string) (*models.Organization, error) {
	if f.org {
		return nil, errDatabase
	}

	return f.Service.GetOrganizationBySlug(ctx, slug)
}

func (f *faulty) ListChannels(
	ctx context.Context, filter *models.ListIntegrationsFilter,
) ([]*models.Integration, error) {
	if f.sources {
		return nil, errDatabase
	}

	return f.Service.ListChannels(ctx, filter)
}

type faultySettings struct{}

func (faultySettings) EffectiveSettings(context.Context, *models.Integration) (map[string]any, error) {
	return nil, errDatabase
}

type faultyReceiver struct{}

func (faultyReceiver) ReceiveAlert(
	context.Context, *models.Integration, *incidents.SourceAlert,
) (incidents.AlertResult, *models.Incident, error) {
	return "", nil, errDatabase
}

// TestReceiveFaults: a failure here is a 5xx, which the tool sends again.
func TestReceiveFaults(t *testing.T) {
	t.Parallel()

	w := newSQLiteEngine(t).newWorld(t, "fault-org")

	for name, handler := range map[string]*alerts.Handler{
		"organization": alerts.NewHandler(&faulty{Service: w.db, org: true}, w.integrations, w.incidents, w.cfg),
		"sources":      alerts.NewHandler(&faulty{Service: w.db, sources: true}, w.integrations, w.incidents, w.cfg),
		"settings":     alerts.NewHandler(w.db, faultySettings{}, w.incidents, w.cfg),
		"incident":     alerts.NewHandler(w.db, w.integrations, faultyReceiver{}, w.cfg),
	} {
		w.router = httpx.New()
		w.router.POST("/api/v1/alerts/:org/:source", handler.Receive)
		require.Equal(t, http.StatusInternalServerError, w.post(t, disk).Status, name)
	}
}
