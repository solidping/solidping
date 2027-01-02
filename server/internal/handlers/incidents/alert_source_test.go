package incidents

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/httpx"
)

// The rules of an alert are tested over HTTP on both engines in
// internal/handlers/alerts. Here: what the API answers about an alert
// incident, and the failure paths.

func (f *faultyDB) FindActiveAlertIncident(ctx context.Context, sourceUID, key string) (*models.Incident, error) {
	if err := f.err("FindActiveAlertIncident"); err != nil {
		return nil, err
	}

	return f.Service.FindActiveAlertIncident(ctx, sourceUID, key)
}

func (f *faultyDB) UpdateActiveIncident(
	ctx context.Context, uid string, update *models.IncidentUpdate,
) (bool, error) {
	if err := f.err("UpdateActiveIncident"); err != nil {
		return false, err
	}

	if err := f.err("UpdateActiveIncident " + uid); err != nil {
		return false, err
	}

	if f.fail["closedMeanwhile"] {
		return false, nil
	}

	return f.Service.UpdateActiveIncident(ctx, uid, update)
}

func (f *faultyDB) ListIncidents(
	ctx context.Context, filter *models.ListIncidentsFilter,
) ([]*models.Incident, int64, error) {
	if err := f.err("ListIncidents"); err != nil {
		return nil, 0, err
	}

	return f.Service.ListIncidents(ctx, filter)
}

func (f *faultyDB) CreateIncident(ctx context.Context, incident *models.Incident) error {
	if err := f.err("CreateIncident"); err != nil {
		return err
	}

	return f.Service.CreateIncident(ctx, incident)
}

func (f *faultyDB) GetChannel(ctx context.Context, uid string) (*models.Integration, error) {
	if err := f.err("GetChannel"); err != nil {
		return nil, err
	}

	return f.Service.GetChannel(ctx, uid)
}

func (f *faultyDB) ListChannelsByUIDsIncludingDeleted(
	ctx context.Context, orgUID string, uids []string,
) ([]*models.Integration, error) {
	if err := f.err("ListChannelsByUIDsIncludingDeleted"); err != nil {
		return nil, err
	}

	return f.Service.ListChannelsByUIDsIncludingDeleted(ctx, orgUID, uids)
}

func (e *faultEnv) addAlertSource(t *testing.T) *models.Integration {
	t.Helper()

	slug := "prometheus-prod"
	source := models.NewIntegration(e.org.UID, models.ConnectionTypeAlerts, "Prometheus prod")
	source.Slug = &slug
	require.NoError(t, e.db.CreateChannel(t.Context(), source))

	return source
}

func TestReceiveAlertFailures(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx := t.Context()
	env := newFaultEnv(t)
	source := env.addAlertSource(t)
	start := &SourceAlert{Key: "disk", Title: "Disk full"}
	end := &SourceAlert{Key: "disk", Title: "Disk full", Ended: true}

	for _, method := range []string{"FindActiveAlertIncident", "ListIncidents", "CreateIncident"} {
		env.failing(method)

		_, _, err := env.svc.ReceiveAlert(ctx, source, start)
		r.ErrorIs(err, errFaulty, method)
	}

	// The event cannot be written, nor the source read again: still opened.
	env.failing("CreateEvent", "GetChannel")

	result, opened, err := env.svc.ReceiveAlert(ctx, source, start)
	r.NoError(err)
	r.Equal(AlertOpened, result)

	for _, alert := range []*SourceAlert{start, end} {
		env.failing("UpdateActiveIncident")

		_, _, err = env.svc.ReceiveAlert(ctx, source, alert)
		r.ErrorIs(err, errFaulty)
	}

	// Closed between the read and the write: an end has nothing left to
	// announce, and a start that always loses gives up.
	env.failing("closedMeanwhile")

	result, incident, err := env.svc.ReceiveAlert(ctx, source, end)
	r.NoError(err)
	r.Equal(AlertIgnored, result)
	r.Nil(incident)

	_, _, err = env.svc.ReceiveAlert(ctx, source, start)
	r.ErrorIs(err, errAlertContended)

	env.failing("ListIncidents")
	r.ErrorIs(env.svc.ResolveOnAlertSourceRemoved(ctx, source), errFaulty)
	env.failing("UpdateActiveIncident")
	r.ErrorIs(env.svc.ResolveOnAlertSourceRemoved(ctx, source), errFaulty)

	// The source went away while its alert was handled, and the incident
	// cannot be closed: it stays open, and the message is accepted.
	r.NoError(env.db.DeleteChannel(ctx, source.UID))
	result, late, err := env.svc.ReceiveAlert(ctx, source, &SourceAlert{Key: "cpu", Title: "CPU"})
	r.NoError(err)
	r.Equal(AlertOpened, result)
	r.Equal(models.IncidentStateActive, late.State)

	// The children cannot be listed: closed all the same.
	env.failing("ListSuppressedChildIncidents")
	result, closed, err := env.svc.ReceiveAlert(ctx, source, end)
	r.NoError(err)
	r.Equal(AlertResolved, result)
	r.Equal(opened.UID, closed.UID)
}

// TestResolveOnAlertSourceRemovedTriesAll: the incidents that fail are
// reported, the others are closed, and a second call closes what is left.
func TestResolveOnAlertSourceRemovedTriesAll(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx := t.Context()
	env := newFaultEnv(t)
	source := env.addAlertSource(t)
	uids := make([]string, 0, 4)

	for _, key := range []string{"a", "b", "c", "d"} {
		_, incident, err := env.svc.ReceiveAlert(ctx, source, &SourceAlert{Key: key, Title: key})
		r.NoError(err)

		uids = append(uids, incident.UID)
	}

	states := func() []models.IncidentState {
		out := make([]models.IncidentState, 0, len(uids))

		for _, uid := range uids {
			incident, err := env.db.GetIncident(ctx, env.org.UID, uid)
			r.NoError(err)

			out = append(out, incident.State)
		}

		return out
	}

	// The first and the last of the list, whatever its order.
	env.failing("UpdateActiveIncident "+uids[0], "UpdateActiveIncident "+uids[3])

	err := env.svc.ResolveOnAlertSourceRemoved(ctx, source)
	r.ErrorIs(err, errFaulty)
	r.ErrorContains(err, uids[0])
	r.ErrorContains(err, uids[3])

	open, closed := models.IncidentStateActive, models.IncidentStateResolved
	r.Equal([]models.IncidentState{open, closed, closed, open}, states())

	env.failing()
	r.NoError(env.svc.ResolveOnAlertSourceRemoved(ctx, source))
	r.Equal([]models.IncidentState{closed, closed, closed, closed}, states())
}

// TestAlertSourceInResponses: every answer names the source of an alert, and
// says null for any other incident.
func TestAlertSourceInResponses(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx := t.Context()
	env := newFaultEnv(t)
	source := env.addAlertSource(t)

	_, alert, err := env.svc.ReceiveAlert(ctx, source, &SourceAlert{Key: "disk", Title: "Disk full"})
	r.NoError(err)

	handler := NewHandler(env.svc, &config.Config{})
	router := httpx.New()
	router.GET("/orgs/:org/incidents", handler.ListIncidents)
	router.GET("/orgs/:org/incidents/:uid", handler.GetIncident)
	router.POST("/orgs/:org/incidents/:uid/ack", handler.AcknowledgeIncident)

	call := func(method, path string, want int) map[string]any {
		req := httptest.NewRequestWithContext(ctx, method, "/orgs/"+env.org.Slug+"/incidents"+path, strings.NewReader("{}"))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		r.Equal(want, rec.Code, rec.Body.String())

		var out map[string]any
		r.NoError(json.Unmarshal(rec.Body.Bytes(), &out))

		return out
	}

	named := map[string]any{"uid": source.UID, "slug": "prometheus-prod", "name": "Prometheus prod"}

	got := call(http.MethodGet, "/"+alert.UID, http.StatusOK)
	r.Equal(named, got["alertSource"])
	r.Equal("declared", got["source"])
	r.Equal(named, call(http.MethodPost, "/"+alert.UID+"/ack", http.StatusOK)["alertSource"])

	other := call(http.MethodGet, "/"+env.declared.UID, http.StatusOK)
	r.Contains(other, "alertSource")
	r.Nil(other["alertSource"])

	list, _ := call(http.MethodGet, "?integrationUid="+source.UID, http.StatusOK)["data"].([]any)
	r.Len(list, 1)

	row, _ := list[0].(map[string]any)
	r.Equal(alert.UID, row["uid"])
	r.Equal(named, row["alertSource"])

	call(http.MethodGet, "?integrationUid=prometheus", http.StatusBadRequest)

	// Still an alert when its source cannot be loaded.
	env.failing("ListChannelsByUIDsIncludingDeleted")
	r.Equal(map[string]any{"uid": source.UID, "slug": "", "name": ""},
		call(http.MethodGet, "/"+alert.UID, http.StatusOK)["alertSource"])
}

func TestPostmortemOfAnAlert(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	start := time.Date(2027, 1, 2, 10, 0, 0, 0, time.UTC)
	title := "Disk full"

	draft := func(resolutionType string) string {
		return RenderPostmortemDraft(&PostmortemDraftInput{
			Incident: &models.Incident{UID: "i", Title: &title, Source: models.IncidentSourceDeclared, StartedAt: start},
			Events: []*models.Event{
				{EventType: models.EventTypeIncidentCreated, CreatedAt: start, Payload: models.JSONMap{
					"source": "declared", "alert_source_name": "Prometheus prod",
				}},
				{EventType: models.EventTypeIncidentResolved, CreatedAt: start.Add(time.Hour), Payload: models.JSONMap{
					"resolution_type": resolutionType, "alert_source_name": "Prometheus prod",
				}},
			},
		})
	}

	ended := draft(models.ResolutionTypeAuto)
	r.Contains(ended, "Incident opened by an alert of Prometheus prod")
	r.Contains(ended, "Resolved: Prometheus prod announced the end of the alert")
	r.Contains(draft(models.ResolutionTypeSourceRemoved),
		"Closed: the alert source Prometheus prod was deleted or disabled")
}
