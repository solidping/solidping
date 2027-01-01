package statussubscribers_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/statussubscribers"
	"github.com/fclairamb/solidping/server/internal/incidentlinks"
)

const (
	manageLinkPath = "/api/v1/public/status-subscribers/manage?token="
	keyComponents  = "componentUids"
	keyEmail       = "email"
)

var errInjected = errors.New("injected failure")

// componentsSetup is a page with two components, API and Database, and its
// subscription routes.
type componentsSetup struct {
	*freshLinkSetup

	section  *models.StatusPageSection
	api      *models.StatusPageResource
	database *models.StatusPageResource
}

func newComponentsSetup(t *testing.T, extra ...statussubscribers.Option) *componentsSetup {
	t.Helper()

	c := &componentsSetup{freshLinkSetup: newFreshLinkSetup(t, true, extra...)}
	c.section = models.NewStatusPageSection(c.page.UID, "Services", "services", 1)
	require.NoError(t, c.dbSvc.CreateStatusPageSection(t.Context(), c.section))

	c.api = c.component(t, c.section, "api", "API")
	c.database = c.component(t, c.section, "database", "Database")

	return c
}

func (c *componentsSetup) component(
	t *testing.T, section *models.StatusPageSection, slug, name string,
) *models.StatusPageResource {
	t.Helper()

	check := models.NewCheck(c.org.UID, slug, "http")
	check.Name = &name
	require.NoError(t, c.dbSvc.CreateCheck(t.Context(), check))

	resource := models.NewStatusPageResource(section.UID, check.UID, 1)
	require.NoError(t, c.dbSvc.CreateStatusPageResource(t.Context(), resource))

	return resource
}

func (c *componentsSetup) subscribersPath() string {
	return "/api/v1/orgs/" + c.org.Slug + "/status-pages/" + c.page.UID + "/subscribers"
}

// call sends a JSON request and returns the status and the `data` object.
func (c *componentsSetup) call(
	t *testing.T, method, path string, body map[string]any,
) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()

	raw, err := json.Marshal(body)
	require.NoError(t, err)

	rec := httptest.NewRecorder()
	c.router.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), method, path, bytes.NewReader(raw)))

	var payload struct {
		Data any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &payload), rec.Body.String())

	data, _ := payload.Data.(map[string]any)

	return rec, data
}

func (c *componentsSetup) row(t *testing.T, address string) *models.StatusPageSubscriber {
	t.Helper()

	sub, err := c.dbSvc.FindAnySubscriber(t.Context(), c.page.UID, address, models.SubscriberScopePage, nil)
	require.NoError(t, err)

	return sub
}

// follower subscribes and confirms an address that follows components (nil: the
// whole page).
func (c *componentsSetup) follower(t *testing.T, address string, components []string) *models.StatusPageSubscriber {
	t.Helper()

	rec, _ := c.call(t, http.MethodPost, c.subscribersPath(),
		map[string]any{keyEmail: address, keyComponents: components})
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())

	sub := c.row(t, address)
	require.NoError(t, c.dbSvc.ConfirmSubscriber(t.Context(), sub.UID, time.Now()))

	return sub
}

func (c *componentsSetup) token(t *testing.T, sub *models.StatusPageSubscriber, validFor time.Duration) string {
	t.Helper()

	token, err := incidentlinks.SignStatusSubscriberLink(
		t.Context(), testTokenSecret, sub.StatusPageUID, sub.UID, time.Now().Add(validFor))
	require.NoError(t, err)

	return url.QueryEscape(token)
}

// notified sends a message about components and returns who received it.
func (c *componentsSetup) notified(t *testing.T, components ...string) []string {
	t.Helper()

	before := len(c.sender.sent())
	event := statussubscribers.UpdateEventFor(
		c.page.UID, nil, string(models.StatusUpdateKindInfo), "Heads up", "Body", nil, "Acme Status", 0)
	event.ComponentUIDs = components

	statussubscribers.NewNotifier(c.dbSvc, c.sender, testFormatter(t), "https://status.example.com",
		nil, nil, nil, testTokenSecret, nil).NotifyStatusUpdate(t.Context(), event)

	to := []string{}
	for _, msg := range c.sender.sent()[before:] {
		to = append(to, msg.Recipients.To...)
	}

	return to
}

// TestSubscribeToComponents is the visitor's path: choose two components, see
// them in the confirm mail, and receive only what concerns them.
func TestSubscribeToComponents(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	c := newComponentsSetup(t)
	other := c.component(t, c.section, "other", "Batch jobs")

	// A duplicate is dropped.
	c.follower(t, "some@acme.com", []string{c.database.UID, c.api.UID, c.api.UID})
	r.ElementsMatch([]string{c.api.UID, c.database.UID}, c.row(t, "some@acme.com").ComponentUIDs)

	confirm := c.sender.sent()[0]
	for _, body := range []string{confirm.HTML, confirm.Text} {
		r.Contains(body, "You will only hear about these components:")
		r.Contains(body, "API")
		r.Contains(body, "Database")
		r.NotContains(body, "Batch jobs")
	}

	c.follower(t, "whole@acme.com", nil)
	r.Nil(c.row(t, "whole@acme.com").ComponentUIDs)
	r.NotContains(c.sender.sent()[1].HTML, "these components")
	r.NotContains(c.sender.sent()[1].Text, "these components")

	r.ElementsMatch([]string{"some@acme.com", "whole@acme.com"}, c.notified(t, c.api.UID))
	r.Equal([]string{"whole@acme.com"}, c.notified(t, other.UID))
	r.ElementsMatch([]string{"some@acme.com", "whole@acme.com"}, c.notified(t))
}

// TestRevivedSubscriptionTakesTheNewChoice: an unconfirmed or unsubscribed row
// takes the choice of the new form, the whole page included.
func TestRevivedSubscriptionTakesTheNewChoice(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	c := newComponentsSetup(t)
	post := func(components []string) {
		rec, _ := c.call(t, http.MethodPost, c.subscribersPath(),
			map[string]any{keyEmail: "alice@acme.com", keyComponents: components})
		r.Equal(http.StatusAccepted, rec.Code)
	}

	post([]string{c.api.UID})
	post([]string{c.database.UID})
	r.Equal([]string{c.database.UID}, c.row(t, "alice@acme.com").ComponentUIDs)

	r.NoError(c.dbSvc.SoftDeleteSubscriber(t.Context(), c.row(t, "alice@acme.com").UID))
	post(nil)
	r.Nil(c.row(t, "alice@acme.com").ComponentUIDs)
	r.Nil(c.row(t, "alice@acme.com").DeletedAt)
}

// TestRefusedChoices: the same 422 on every route that takes componentUids.
func TestRefusedChoices(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	c := newComponentsSetup(t)

	otherPage := models.NewStatusPage(c.org.UID, "Other", "other-page")
	r.NoError(c.dbSvc.CreateStatusPage(t.Context(), otherPage))
	otherSection := models.NewStatusPageSection(otherPage.UID, "Services", "services", 1)
	r.NoError(c.dbSvc.CreateStatusPageSection(t.Context(), otherSection))
	foreign := c.component(t, otherSection, "foreign", "Foreign")

	check := models.NewCheck(c.org.UID, "incident", "http")
	r.NoError(c.dbSvc.CreateCheck(t.Context(), check))
	incident := models.NewIncident(c.org.UID, check.UID, time.Now(), "outage")
	r.NoError(c.dbSvc.CreateIncident(t.Context(), incident))

	refused := map[string]map[string]any{
		"empty list":     {keyComponents: []string{}},
		"not a list":     {keyComponents: "all"},
		"foreign":        {keyComponents: []string{c.api.UID, foreign.UID}},
		"unknown":        {keyComponents: []string{uuid.NewString()}},
		"incident scope": {keyComponents: []string{c.api.UID}, "scope": "incident", "incidentUid": incident.UID},
	}

	hook := endpointSubscriber(t, c.subSetup, "https://hooks.acme.com/a", "s3cret")
	sub := c.follower(t, "alice@acme.com", nil)
	manage := manageLinkPath + c.token(t, sub, time.Hour)

	for name, body := range refused {
		withEmail := map[string]any{keyEmail: "bob@acme.com"}
		withURL := map[string]any{"channel": "webhook", "url": "https://hooks.acme.com/b"}

		for key, value := range body {
			withEmail[key], withURL[key] = value, value
		}

		rec, _ := c.call(t, http.MethodPost, c.subscribersPath(), withEmail)
		r.Equal(http.StatusUnprocessableEntity, rec.Code, "subscribe, %s", name)
		rec, _ = c.call(t, http.MethodPost, c.subscribersPath()+"/endpoints", withURL)
		r.Equal(http.StatusUnprocessableEntity, rec.Code, "endpoint, %s", name)

		if name == "incident scope" {
			continue // the updates take no scope
		}

		rec, _ = c.call(t, http.MethodPatch, c.subscribersPath()+"/"+hook.UID, body)
		r.Equal(http.StatusUnprocessableEntity, rec.Code, "update, %s", name)
		rec, _ = c.call(t, http.MethodPatch, manage, body)
		r.Equal(http.StatusUnprocessableEntity, rec.Code, "manage, %s", name)
	}

	// An absent field is not the whole page on an update.
	for _, path := range []string{c.subscribersPath() + "/" + hook.UID, manage} {
		rec, _ := c.call(t, http.MethodPatch, path, map[string]any{})
		r.Equal(http.StatusUnprocessableEntity, rec.Code)
		r.Contains(rec.Body.String(), "required")
	}
}

// TestManageSubscription reads then changes a choice from the link of a mail.
func TestManageSubscription(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	c := newComponentsSetup(t)
	sub := c.follower(t, "alice@acme.com", []string{c.api.UID, c.database.UID})
	path := manageLinkPath + c.token(t, sub, time.Hour)
	before := c.row(t, "alice@acme.com")

	rec, data := c.call(t, http.MethodGet, path, nil)
	r.Equal(http.StatusOK, rec.Code)
	r.Equal("no-store", rec.Header().Get("Cache-Control"))
	r.Equal(map[string]any{
		keyEmail: "a***@acme.com", "statusPageUid": c.page.UID,
		keyComponents: []any{c.api.UID, c.database.UID},
	}, data, "UIDs only, never a name")
	r.Equal(before, c.row(t, "alice@acme.com"), "reading writes nothing")

	rec, data = c.call(t, http.MethodPatch, path, map[string]any{keyComponents: []string{c.database.UID}})
	r.Equal(http.StatusOK, rec.Code)
	r.Equal([]any{c.database.UID}, data[keyComponents])
	r.Empty(c.notified(t, c.api.UID), "the next message follows the new choice")
	r.Equal([]string{"alice@acme.com"}, c.notified(t, c.database.UID))

	// The last component leaves the page: nothing is followed, general messages
	// still arrive, and it is not the whole page again.
	r.NoError(c.dbSvc.DeleteStatusPageResource(t.Context(), c.section.UID, c.database.UID))
	_, data = c.call(t, http.MethodGet, path, nil)
	r.Equal([]any{}, data[keyComponents])
	r.Empty(c.notified(t, c.api.UID))
	r.Equal([]string{"alice@acme.com"}, c.notified(t))

	_, data = c.call(t, http.MethodPatch, path, map[string]any{keyComponents: nil})
	value, present := data[keyComponents]
	r.True(present, "the field is always there")
	r.Nil(value)
	r.Nil(c.row(t, "alice@acme.com").ComponentUIDs)
}

// TestManageLinksThatOpenNothing: expired is a 410 with its own code, and
// everything that is not a live email subscription to a page is a 404.
func TestManageLinksThatOpenNothing(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	c := newComponentsSetup(t)
	ctx := t.Context()

	alice := c.follower(t, "alice@acme.com", []string{c.api.UID})
	bob := c.follower(t, "bob@acme.com", []string{c.database.UID})
	gone := c.follower(t, "gone@acme.com", nil)
	r.NoError(c.dbSvc.SoftDeleteSubscriber(ctx, gone.UID))

	scoped := models.NewStatusPageSubscriber(c.org.UID, c.page.UID, "one@acme.com", models.SubscriberScopeIncident)
	scoped.ConfirmToken, scoped.UnsubscribeToken = "c-scoped", "u-scoped"
	r.NoError(c.dbSvc.CreateSubscriber(ctx, scoped))

	hook := endpointSubscriber(t, c.subSetup, "https://hooks.acme.com/a", "s3cret")
	hookSub, err := c.dbSvc.GetSubscriber(ctx, c.page.UID, hook.UID)
	r.NoError(err)

	tests := map[string]struct {
		token string
		want  int
	}{
		"expired":                   {c.token(t, alice, -time.Hour), http.StatusGone},
		"altered":                   {strings.Replace(c.token(t, alice, time.Hour), ".", ".x", 1), http.StatusNotFound},
		"unknown":                   {"nope", http.StatusNotFound},
		"missing":                   {"", http.StatusNotFound},
		"unsubscribed":              {c.token(t, gone, time.Hour), http.StatusNotFound},
		"incident":                  {c.token(t, scoped, time.Hour), http.StatusNotFound},
		"expired incident":          {c.token(t, scoped, -time.Hour), http.StatusNotFound},
		"webhook":                   {c.token(t, hookSub, time.Hour), http.StatusNotFound},
		"another live subscription": {c.token(t, bob, time.Hour), http.StatusOK},
	}

	for name, tc := range tests {
		rec, _ := c.call(t, http.MethodGet, manageLinkPath+tc.token, nil)
		r.Equal(tc.want, rec.Code, "GET %s", name)
		r.Equal(tc.want == http.StatusGone, strings.Contains(rec.Body.String(), "SUBSCRIPTION_LINK_EXPIRED"), name)

		rec, _ = c.call(t, http.MethodPatch, manageLinkPath+tc.token, map[string]any{keyComponents: nil})
		r.Equal(tc.want, rec.Code, "PATCH %s", name)
	}

	r.Equal([]string{c.api.UID}, c.row(t, "alice@acme.com").ComponentUIDs, "bob's link changes bob only")
	r.Nil(c.row(t, "bob@acme.com").ComponentUIDs)
}

// TestConfirmedAddressSubmitsAgain: nothing changes, its owner gets the manage
// link within the budget, and the answer is the one of a new address.
func TestConfirmedAddressSubmitsAgain(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	budget := config.DefaultStatusSubscribersConfig()
	budget.FreshLinkPerSubscriberPerHour = 1
	c := newComponentsSetup(t, statussubscribers.WithConfirmBudget(budget))

	c.follower(t, "alice@acme.com", []string{c.api.UID})
	before := c.row(t, "alice@acme.com")
	sent := len(c.sender.sent())

	again := map[string]any{keyEmail: "alice@acme.com", keyComponents: []string{c.database.UID}}
	known, _ := c.call(t, http.MethodPost, c.subscribersPath(), again)
	r.Equal(before, c.row(t, "alice@acme.com"))
	r.Len(c.sender.sent(), sent+1)

	msg := c.sender.sent()[sent]
	r.Equal([]string{"alice@acme.com"}, msg.Recipients.To)
	r.Contains(msg.Subject, "You are already subscribed")
	r.Contains(msg.Text, "Manage my subscription: https://status.example.com/s/acme/acme-status/subscription?token=")

	again[keyEmail] = "new@acme.com"
	fresh, _ := c.call(t, http.MethodPost, c.subscribersPath(), again)
	r.Equal(fresh.Code, known.Code)
	r.JSONEq(fresh.Body.String(), known.Body.String())

	again[keyEmail] = "alice@acme.com"
	sent = len(c.sender.sent())
	spent, _ := c.call(t, http.MethodPost, c.subscribersPath(), again)
	r.Equal(http.StatusAccepted, spent.Code)
	r.Len(c.sender.sent(), sent, "past the budget, no mail")
}

// TestConfirmedIncidentSubscriptionGetsNoManageMail: it has no manage page.
func TestConfirmedIncidentSubscriptionGetsNoManageMail(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	c := newComponentsSetup(t)
	sub := models.NewStatusPageSubscriber(c.org.UID, c.page.UID, "one@acme.com", models.SubscriberScopeIncident)

	r.NoError(c.svc.SendManageLink(t.Context(), sub, ""))
	r.Empty(c.sender.sent())
}

// TestUpdateMailLinks: the manage link and the number of components followed,
// in both versions of the mail.
func TestUpdateMailLinks(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	c := newComponentsSetup(t)
	c.follower(t, "some@acme.com", []string{c.api.UID, c.database.UID})
	c.follower(t, "whole@acme.com", nil)
	r.NoError(c.dbSvc.DeleteStatusPageResource(t.Context(), c.section.UID, c.database.UID))

	bodies := func() map[string][]string {
		before := len(c.sender.sent())
		c.notified(t)

		out := map[string][]string{}
		for _, msg := range c.sender.sent()[before:] {
			out[msg.Recipients.To[0]] = []string{msg.HTML, msg.Text}
		}

		return out
	}

	const manage = "https://status.example.com/s/acme/acme-status/subscription?token="

	mails := bodies()
	for i := range 2 {
		r.Contains(mails["some@acme.com"][i], manage)
		r.Contains(mails["some@acme.com"][i], "Components you follow: 1.", "the deleted one does not count")
		r.Contains(mails["whole@acme.com"][i], manage)
		r.NotContains(mails["whole@acme.com"][i], "Components you follow")
		r.Contains(mails["whole@acme.com"][i], "Unsubscribe")
	}

	// A page visitors cannot open has no manage page.
	private := "private"
	r.NoError(c.dbSvc.UpdateStatusPage(t.Context(), c.page.UID, &models.StatusPageUpdate{Visibility: &private}))

	mails = bodies()
	r.NotContains(mails["some@acme.com"][0], "Manage my subscription")
	r.NotContains(mails["some@acme.com"][1], "Manage my subscription")
	r.Contains(mails["some@acme.com"][1], "Unsubscribe")
}

// TestEndpointFollowsComponents: a webhook created on one component, listed,
// then changed; nothing else of it moves.
func TestEndpointFollowsComponents(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	c := newComponentsSetup(t)

	rec, created := c.call(t, http.MethodPost, c.subscribersPath()+"/endpoints", map[string]any{
		"channel": "webhook", "url": "https://hooks.acme.com/a", keyComponents: []string{c.api.UID},
	})
	r.Equal(http.StatusCreated, rec.Code)
	r.Equal([]any{c.api.UID}, created[keyComponents])

	uid, ok := created["uid"].(string)
	r.True(ok)

	before, err := c.dbSvc.GetSubscriber(t.Context(), c.page.UID, uid)
	r.NoError(err)

	rec, updated := c.call(t, http.MethodPatch, c.subscribersPath()+"/"+uid,
		map[string]any{keyComponents: []string{c.database.UID}, "url": "https://evil.acme.com"})
	r.Equal(http.StatusOK, rec.Code)
	r.Equal([]any{c.database.UID}, updated[keyComponents])
	r.NotContains(rec.Body.String(), "signingSecret")

	after, err := c.dbSvc.GetSubscriber(t.Context(), c.page.UID, uid)
	r.NoError(err)
	before.ComponentUIDs = []string{c.database.UID}
	r.Equal(before, after)

	// An email subscription belongs to its subscriber.
	alice := c.follower(t, "alice@acme.com", []string{c.api.UID})
	rec, _ = c.call(t, http.MethodPatch, c.subscribersPath()+"/"+alice.UID, map[string]any{keyComponents: nil})
	r.Equal(http.StatusUnprocessableEntity, rec.Code)
	r.Equal([]string{c.api.UID}, c.row(t, "alice@acme.com").ComponentUIDs)

	rec, _ = c.call(t, http.MethodPatch, c.subscribersPath()+"/"+uuid.NewString(), map[string]any{keyComponents: nil})
	r.Equal(http.StatusNotFound, rec.Code)
	rec, _ = c.call(t, http.MethodPatch, "/api/v1/orgs/acme/status-pages/"+uuid.NewString()+"/subscribers/"+uid,
		map[string]any{keyComponents: nil})
	r.Equal(http.StatusNotFound, rec.Code)

	// The list hides the components that left the page, and always says null or
	// a list.
	r.NoError(c.dbSvc.DeleteStatusPageResource(t.Context(), c.section.UID, c.api.UID))
	c.follower(t, "whole@acme.com", nil)
	rec, _ = c.call(t, http.MethodGet, c.subscribersPath(), nil)

	var list struct {
		Data []map[string]any `json:"data"`
	}
	r.NoError(json.Unmarshal(rec.Body.Bytes(), &list))
	r.Len(list.Data, 3)

	for _, sub := range list.Data {
		value, present := sub[keyComponents]
		r.True(present)

		switch sub[keyEmail] {
		case "alice@acme.com":
			r.Equal([]any{}, value)
		case "whole@acme.com":
			r.Nil(value)
		default:
			r.Equal([]any{c.database.UID}, value)
		}
	}
}

// brokenDB fails the reads and writes a subscription needs, one at a time.
type brokenDB struct {
	db.Service

	components, subscriber, update, counter error
}

func (b *brokenDB) ListStatusPageComponents(
	ctx context.Context, pageUID string,
) ([]*db.StatusPageComponent, error) {
	if b.components != nil {
		return nil, b.components
	}

	return b.Service.ListStatusPageComponents(ctx, pageUID)
}

func (b *brokenDB) GetSubscriber(ctx context.Context, pageUID, uid string) (*models.StatusPageSubscriber, error) {
	if b.subscriber != nil {
		return nil, b.subscriber
	}

	return b.Service.GetSubscriber(ctx, pageUID, uid)
}

func (b *brokenDB) UpdateSubscriberComponents(ctx context.Context, uid string, components []string) error {
	if b.update != nil {
		return b.update
	}

	return b.Service.UpdateSubscriberComponents(ctx, uid, components)
}

func (b *brokenDB) BumpGlobalCounter(
	ctx context.Context, key string, limit int, window time.Duration,
) (bool, error) {
	if b.counter != nil {
		return false, b.counter
	}

	return b.Service.BumpGlobalCounter(ctx, key, limit, window)
}

// TestComponentReadsThatFail: no failure changes a subscription or silences a
// subscriber.
func TestComponentReadsThatFail(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	c := newComponentsSetup(t)
	ctx := t.Context()
	sub := c.follower(t, "alice@acme.com", []string{c.api.UID})
	hook := endpointSubscriber(t, c.subSetup, "https://hooks.acme.com/a", "s3cret")
	token, err := url.QueryUnescape(c.token(t, sub, time.Hour))
	r.NoError(err)

	broken := &brokenDB{Service: c.dbSvc}
	notifier := statussubscribers.NewNotifier(broken, c.sender, testFormatter(t), "https://status.example.com",
		nil, nil, nil, testTokenSecret, nil)
	svc := statussubscribers.NewService(broken, nil, testTokenSecret, statussubscribers.WithLinkMailer(notifier))
	choice := &statussubscribers.UpdateComponentsRequest{
		ComponentUIDs: statussubscribers.ComponentChoice{Present: true, UIDs: []string{c.database.UID}},
	}

	broken.components = errInjected
	_, err = svc.ManagedSubscription(ctx, token)
	r.ErrorIs(err, errInjected)
	_, err = svc.UpdateManagedSubscription(ctx, token, choice)
	r.ErrorIs(err, errInjected)
	_, err = svc.ListSubscribers(ctx, c.org.Slug, c.page.UID)
	r.ErrorIs(err, errInjected)

	// The fan-out still goes, with the count of the stored list.
	sent := len(c.sender.sent())
	notifier.NotifyStatusUpdate(ctx, statussubscribers.UpdateEventFor(
		c.page.UID, nil, string(models.StatusUpdateKindInfo), "Heads up", "Body", nil, "Acme Status", 0))
	r.Len(c.sender.sent(), sent+1)
	r.Contains(c.sender.sent()[sent].Text, "Components you follow: 1.")

	broken.components, broken.update = nil, errInjected
	_, err = svc.UpdateManagedSubscription(ctx, token, choice)
	r.ErrorIs(err, errInjected)
	_, err = svc.UpdateEndpointSubscriber(ctx, c.org.Slug, c.page.UID, hook.UID, choice)
	r.ErrorIs(err, errInjected)

	broken.update, broken.subscriber = nil, errInjected
	_, err = svc.UpdateEndpointSubscriber(ctx, c.org.Slug, c.page.UID, hook.UID, choice)
	r.ErrorIs(err, errInjected)

	// The subscriber leaves between the read and the write.
	broken.subscriber, broken.update = nil, sql.ErrNoRows
	_, err = svc.UpdateManagedSubscription(ctx, token, choice)
	r.ErrorIs(err, statussubscribers.ErrInvalidToken)

	broken.update, broken.counter = nil, errInjected
	r.ErrorIs(svc.SendManageLink(ctx, sub, ""), errInjected)
	r.Equal([]string{c.api.UID}, c.row(t, "alice@acme.com").ComponentUIDs)
}
