package integrations_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/integrations"
)

func alertSourceBody(settings map[string]any) map[string]any {
	return map[string]any{"type": "alerts", "name": "Prometheus prod", "settings": settings}
}

func decodeIntegration(t *testing.T, rec *httptest.ResponseRecorder) *integrations.IntegrationResponse {
	t.Helper()

	var out integrations.IntegrationResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out), rec.Body.String())

	return &out
}

func (e *handlerTestEnv) createAlertSource(t *testing.T, settings map[string]any) *integrations.IntegrationResponse {
	t.Helper()

	rec := e.do(t, "admin", http.MethodPost, e.basePath(), alertSourceBody(settings))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	return decodeIntegration(t, rec)
}

// TestAlertSourceToken: the server makes it, stores it sealed, and only it can.
func TestAlertSourceToken(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx := t.Context()
	env := newHandlerTestEnv(t)

	_, err := env.svc.CreateIntegration(ctx, env.org.Slug, integrations.CreateIntegrationRequest{
		Type: "alerts", Name: "No settings",
	})
	r.NoError(err)

	created, err := env.svc.CreateIntegration(ctx, env.org.Slug, integrations.CreateIntegrationRequest{
		Type: "alerts", Name: "Prometheus prod", Settings: map[string]any{"token": "spa_chosen"},
	})
	r.NoError(err)

	token, _ := created.Settings["token"].(string)
	r.Regexp(`^spa_[0-9a-f]{64}$`, token)
	r.Equal("prometheus-prod", *created.Slug)

	stored, err := env.db.GetChannel(ctx, created.UID)
	r.NoError(err)

	r.NotContains(fmt.Sprintf("%v", stored.Settings), token)
	r.NotNil(stored.SettingsPrivate)
	r.NotContains(*stored.SettingsPrivate, token, "sealed at rest")

	// Neither replaced nor cleared; a rename keeps the address.
	for _, settings := range []string{`{"token":"spa_chosen"}`, `{"token":null}`, `{"token":""}`, `{}`} {
		rec := env.do(t, "admin", http.MethodPatch, env.basePath()+"/"+created.UID,
			json.RawMessage(`{"name":"Renamed","settings":`+settings+`}`))
		r.Equal(http.StatusOK, rec.Code, rec.Body.String())

		got, err := env.svc.GetIntegration(ctx, env.org.Slug, created.UID)
		r.NoError(err)
		r.Equal(token, got.Settings["token"], settings)
		r.Equal("prometheus-prod", *got.Slug)
		r.Equal("Renamed", got.Name)
	}
}

// TestAlertSourceTokenMaskedBelowAdmin: the other members see that it exists.
func TestAlertSourceTokenMaskedBelowAdmin(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	env := newHandlerTestEnv(t)

	created, err := env.svc.CreateIntegration(t.Context(), env.org.Slug, integrations.CreateIntegrationRequest{
		Type: "alerts", Name: "Prometheus prod",
	})
	r.NoError(err)

	token, _ := created.Settings["token"].(string)

	for role, readable := range map[models.MemberRole]bool{
		models.MemberRoleViewer: false, models.MemberRoleUser: false, models.MemberRoleAdmin: true,
	} {
		user, _ := env.addMember(t, string(role)+"@acme.com", role)
		out := env.getAs(t, user, string(role), created.UID)
		settings, _ := out["settings"].(map[string]any)

		if readable {
			r.Equal(token, settings["token"])

			continue
		}

		r.Equal("…", settings["token"], role)
		r.Equal(true, out["masked"])

		raw, err := json.Marshal(out)
		r.NoError(err)
		r.NotContains(string(raw), token[4:12])
	}
}

func TestAlertSourceSlug(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	env := newHandlerTestEnv(t)

	r.Equal("prometheus-prod", *env.createAlertSource(t, nil).Slug)
	r.Equal("prometheus-prod-2", *env.createAlertSource(t, nil).Slug)

	post := func(name, slug string) *httptest.ResponseRecorder {
		body := map[string]any{"type": "alerts", "name": name, "settings": map[string]any{}}
		if slug != "" {
			body["slug"] = slug
		}

		return env.do(t, "admin", http.MethodPost, env.basePath(), body)
	}

	r.Equal("alerts", *decodeIntegration(t, post("42", "")).Slug, "a name without a letter still gets an address")

	chosen := post("Grafana", "grafana-eu")
	r.Equal(http.StatusCreated, chosen.Code, chosen.Body.String())

	for slug, status := range map[string]int{
		"grafana-eu": http.StatusConflict, "G E": http.StatusBadRequest, "a": http.StatusBadRequest,
		uuid.NewString(): http.StatusBadRequest,
	} {
		rec := post("Grafana", slug)
		r.Equal(status, rec.Code, "%s: %s", slug, rec.Body.String())

		rec = env.do(t, "admin", http.MethodPatch,
			env.basePath()+"/"+env.createAlertSource(t, nil).UID, map[string]any{"slug": slug})
		r.Equal(status, rec.Code, "%s: %s", slug, rec.Body.String())
	}
}

func TestAlertSourcePolicySetting(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx := t.Context()
	env := newHandlerTestEnv(t)

	other := models.NewOrganization("other-org", "Other")
	r.NoError(env.db.CreateOrganization(ctx, other))

	own, foreign := models.NewEscalationPolicy(env.org.UID, "own"), models.NewEscalationPolicy(other.UID, "foreign")
	r.NoError(env.db.CreateEscalationPolicy(ctx, own))
	r.NoError(env.db.CreateEscalationPolicy(ctx, foreign))

	for name, value := range map[string]any{
		"of another organization": foreign.UID, "unknown": uuid.NewString(), "not a UID": "own", "a number": 12,
	} {
		rec := env.do(t, "admin", http.MethodPost, env.basePath(),
			alertSourceBody(map[string]any{"escalationPolicyUid": value}))
		r.Equal(http.StatusBadRequest, rec.Code, "%s: %s", name, rec.Body.String())
	}

	for _, empty := range []any{"", nil} {
		r.NotContains(env.createAlertSource(t, map[string]any{"escalationPolicyUid": empty}).Settings,
			"escalationPolicyUid")
	}

	source := env.createAlertSource(t, map[string]any{"escalationPolicyUid": own.UID})
	r.Equal(own.UID, source.Settings["escalationPolicyUid"])

	patch := func(value any) *httptest.ResponseRecorder {
		return env.do(t, "admin", http.MethodPatch, env.basePath()+"/"+source.UID,
			map[string]any{"settings": map[string]any{"escalationPolicyUid": value}})
	}

	r.Equal(http.StatusBadRequest, patch(foreign.UID).Code)

	// Deleted since: saving the form again still works.
	r.NoError(env.db.DeleteEscalationPolicy(ctx, own.UID))
	r.Equal(http.StatusOK, patch(own.UID).Code)

	cleared := patch("")
	r.Equal(http.StatusOK, cleared.Code)
	r.NotContains(decodeIntegration(t, cleared).Settings, "escalationPolicyUid")
}

// TestAlertSourceIsNotAChannel: no test notification, no default flag, and not
// the first configured notification of the organization.
func TestAlertSourceIsNotAChannel(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx := t.Context()
	env := newHandlerTestEnv(t)
	source := env.createAlertSource(t, nil)

	r.Equal(models.Capabilities{CanReceiveAlerts: true}, models.CapabilitiesFor(models.ConnectionTypeAlerts))

	_, err := env.svc.TestIntegration(ctx, env.org.Slug, source.UID)
	r.ErrorIs(err, integrations.ErrIntegrationNotNotifiable)

	rec := env.do(t, "admin", http.MethodPatch, env.basePath()+"/"+source.UID, map[string]any{"isDefault": true})
	r.Equal(http.StatusBadRequest, rec.Code, rec.Body.String())

	events, err := env.db.ListEvents(ctx, &models.ListEventsFilter{OrganizationUID: env.org.UID, Limit: 100})
	r.NoError(err)

	types := make([]string, 0, len(events))

	for _, event := range events {
		types = append(types, string(event.EventType))
	}

	r.Contains(types, string(models.EventTypeIntegrationCreated))
	r.NotContains(types, string(models.EventTypeOrgActivationFirstNotificationConfigured))
}

var errCloser = errors.New("the incidents could not be closed")

type closer struct {
	err    error
	db     db.Service
	closed []string
	// enabled is what the stored source said each time.
	enabled []bool
}

func (c *closer) ResolveOnAlertSourceRemoved(ctx context.Context, source *models.Integration) error {
	c.closed = append(c.closed, source.Name)

	stored, err := c.db.GetChannel(ctx, source.UID)
	if err != nil {
		return err
	}

	c.enabled = append(c.enabled, stored.Enabled)

	return c.err
}

// eventTypes counts the events of the organization.
func (e *handlerTestEnv) eventTypes(t *testing.T) map[models.EventType]int {
	t.Helper()

	events, err := e.db.ListEvents(t.Context(), &models.ListEventsFilter{OrganizationUID: e.org.UID, Limit: 100})
	require.NoError(t, err)

	out := map[models.EventType]int{}
	for _, event := range events {
		out[event.EventType]++
	}

	return out
}

type channelFaultDB struct {
	db.Service

	update, remove error
}

func (f *channelFaultDB) UpdateChannel(ctx context.Context, uid string, update *models.IntegrationUpdate) error {
	if f.update != nil {
		return f.update
	}

	return f.Service.UpdateChannel(ctx, uid, update)
}

func (f *channelFaultDB) DeleteChannel(ctx context.Context, uid string) error {
	if f.remove != nil {
		return f.remove
	}

	return f.Service.DeleteChannel(ctx, uid)
}

// TestDeleteAlertSourceCanBeRetried: whatever fails, the source is still there
// for a second try, and it is disabled before its incidents are closed so that
// an alert handled at the same time closes its own.
func TestDeleteAlertSourceCanBeRetried(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx := t.Context()
	env := newHandlerTestEnv(t)
	source := env.createAlertSource(t, nil)
	path := env.basePath() + "/" + source.UID
	failing := &closer{err: errCloser, db: env.db}
	working := &closer{db: env.db}

	// It cannot even be disabled: nothing changed.
	faulty := &channelFaultDB{Service: env.db, update: errCloser}
	svc := integrations.NewService(faulty, nil, nil, nil)
	svc.SetAlertSourceCloser(working)
	r.ErrorIs(svc.DeleteIntegration(ctx, env.org.Slug, source.UID), errCloser)
	r.Empty(working.closed)
	r.Zero(env.eventTypes(t)[models.EventTypeIntegrationUpdated])

	// The incidents cannot be closed: disabled, recorded as such, not deleted.
	env.svc.SetAlertSourceCloser(failing)
	r.Equal(http.StatusInternalServerError, env.do(t, "admin", http.MethodDelete, path, nil).Code)
	r.Equal([]bool{false}, failing.enabled)

	stored, err := env.db.GetChannel(ctx, source.UID)
	r.NoError(err)
	r.False(stored.Enabled)
	r.Equal(1, env.eventTypes(t)[models.EventTypeIntegrationUpdated])
	r.Zero(env.eventTypes(t)[models.EventTypeIntegrationDeleted])

	// The row cannot be deleted.
	faulty.update, faulty.remove = nil, errCloser
	r.ErrorIs(svc.DeleteIntegration(ctx, env.org.Slug, source.UID), errCloser)

	// The next try completes, and records the deletion once.
	env.svc.SetAlertSourceCloser(working)
	r.Equal(http.StatusNoContent, env.do(t, "admin", http.MethodDelete, path, nil).Code)
	r.Equal([]bool{false, false}, working.enabled)
	r.Equal(1, env.eventTypes(t)[models.EventTypeIntegrationUpdated])
	r.Equal(1, env.eventTypes(t)[models.EventTypeIntegrationDeleted])
	r.Equal(http.StatusNotFound, env.do(t, "admin", http.MethodDelete, path, nil).Code)
}

// TestAlertSourceCloser: disabling and deleting close, a failure is reported,
// and a second call closes what the first one left.
func TestAlertSourceCloser(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	env := newHandlerTestEnv(t)
	source := env.createAlertSource(t, nil)
	path := env.basePath() + "/" + source.UID

	failing := &closer{err: errCloser, db: env.db}
	env.svc.SetAlertSourceCloser(failing)

	r.Equal(http.StatusOK, env.do(t, "admin", http.MethodPatch, path, map[string]any{"name": "Renamed"}).Code)
	r.Empty(failing.closed, "an enabled source keeps its incidents")

	off := map[string]any{"enabled": false}
	r.Equal(http.StatusInternalServerError, env.do(t, "admin", http.MethodPatch, path, off).Code)
	r.Equal(http.StatusInternalServerError, env.do(t, "admin", http.MethodDelete, path, nil).Code)

	working := &closer{db: env.db}
	env.svc.SetAlertSourceCloser(working)

	second := env.createAlertSource(t, nil)
	path = env.basePath() + "/" + second.UID
	r.Equal(http.StatusOK, env.do(t, "admin", http.MethodPatch, path, off).Code)
	r.Equal(http.StatusOK, env.do(t, "admin", http.MethodPatch, path, off).Code)
	r.Equal(http.StatusNoContent, env.do(t, "admin", http.MethodDelete, path, nil).Code)
	r.Len(working.closed, 3)
}
