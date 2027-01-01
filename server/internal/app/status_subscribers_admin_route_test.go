package app

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/base"
)

// TestStatusPageSubscriberListIsAdminOnly pins spec 2026-11-02-04 through the
// real router: the subscriber list carries third parties' email addresses, so
// a viewer and a `user` member are refused with 403 FORBIDDEN, while an admin
// and an owner get the addresses. DELETE keeps its write floor (`user` and up).
func TestStatusPageSubscriberListIsAdminOnly(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	ctx := context.Background()

	env := newMembersRouteEnv(t)

	page := models.NewStatusPage(env.orgUID, "Subscribers Admin", "subscribers-admin")
	r.NoError(env.server.dbService.CreateStatusPage(ctx, page))

	newSub := func(email string) *models.StatusPageSubscriber {
		sub := models.NewStatusPageSubscriber(env.orgUID, page.UID, email, models.SubscriberScopePage)
		sub.ConfirmToken = uuid.NewString()
		sub.UnsubscribeToken = uuid.NewString()
		r.NoError(env.server.dbService.CreateSubscriber(ctx, sub))

		return sub
	}

	first := newSub("first-subscriber@acme.example")
	second := newSub("second-subscriber@acme.example")

	listPath := "/api/v1/orgs/" + env.orgSlug + "/status-pages/" + page.UID + "/subscribers"

	for _, role := range []models.MemberRole{models.MemberRoleViewer, models.MemberRoleUser} {
		resp := env.do(http.MethodGet, listPath, env.jwts[role], "", nil)
		r.Equal(http.StatusForbidden, resp.StatusCode, "list must be refused for role %s", role)
		r.Equal(base.ErrorCodeForbidden, decodeErrorCode(t, resp))
		_ = resp.Body.Close()
	}

	for _, role := range []models.MemberRole{models.MemberRoleAdmin, models.MemberRoleOwner} {
		resp := env.do(http.MethodGet, listPath, env.jwts[role], "", nil)
		r.Equal(http.StatusOK, resp.StatusCode, "list must be open to role %s", role)

		var payload struct {
			Data []struct {
				Email string `json:"email"`
			} `json:"data"`
		}
		r.NoError(json.NewDecoder(resp.Body).Decode(&payload))
		_ = resp.Body.Close()

		emails := make([]string, 0, len(payload.Data))
		for _, s := range payload.Data {
			emails = append(emails, s.Email)
		}
		r.ElementsMatch([]string{"first-subscriber@acme.example", "second-subscriber@acme.example"}, emails)
	}

	// DELETE keeps its current rule: a viewer is refused, a `user` may remove.
	viewerDel := env.do(http.MethodDelete, listPath+"/"+first.UID, env.jwts[models.MemberRoleViewer], "", nil)
	r.Equal(http.StatusForbidden, viewerDel.StatusCode)
	_ = viewerDel.Body.Close()

	userDel := env.do(http.MethodDelete, listPath+"/"+second.UID, env.jwts[models.MemberRoleUser], "", nil)
	r.Less(userDel.StatusCode, http.StatusMultipleChoices, "a user member keeps DELETE")
	_ = userDel.Body.Close()
}

// TestStatusPageSubscriberUpdateAccess: changing the components a webhook
// follows needs the same role as removing it, and the manage link needs none.
func TestStatusPageSubscriberUpdateAccess(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	ctx := t.Context()
	env := newMembersRouteEnv(t)
	dbSvc := env.server.dbService

	page := models.NewStatusPage(env.orgUID, "Subscribers Update", "subscribers-update")
	r.NoError(dbSvc.CreateStatusPage(ctx, page))

	section := models.NewStatusPageSection(page.UID, "Services", "services", 1)
	r.NoError(dbSvc.CreateStatusPageSection(ctx, section))

	check := models.NewCheck(env.orgUID, "api", "http")
	r.NoError(dbSvc.CreateCheck(ctx, check))

	component := models.NewStatusPageResource(section.UID, check.UID, 1)
	r.NoError(dbSvc.CreateStatusPageResource(ctx, component))

	hook := models.NewStatusPageSubscriber(env.orgUID, page.UID, "", models.SubscriberScopePage)
	hook.Channel = models.SubscriberChannelWebhook
	hook.ConfirmToken, hook.UnsubscribeToken = uuid.NewString(), uuid.NewString()
	r.NoError(dbSvc.CreateSubscriber(ctx, hook))

	path := "/api/v1/orgs/" + env.orgSlug + "/status-pages/" + page.UID + "/subscribers/" + hook.UID
	body := `{"componentUids":["` + component.UID + `"]}`

	for _, tc := range []struct {
		token string
		want  int
	}{
		{"", http.StatusUnauthorized},
		{env.jwts[models.MemberRoleViewer], http.StatusForbidden},
		{env.jwts[models.MemberRoleUser], http.StatusOK},
	} {
		resp := env.do(http.MethodPatch, path, tc.token, "", strings.NewReader(body))
		r.Equal(tc.want, resp.StatusCode)
		_ = resp.Body.Close()
	}

	stored, err := dbSvc.GetSubscriber(ctx, page.UID, hook.UID)
	r.NoError(err)
	r.Equal([]string{component.UID}, stored.ComponentUIDs)

	for _, method := range []string{http.MethodGet, http.MethodPatch} {
		resp := env.do(method, "/api/v1/public/status-subscribers/manage?token=nope", "", "", strings.NewReader(body))
		r.Equal(http.StatusNotFound, resp.StatusCode, "no session needed, only a valid token")
		r.Equal(base.ErrorCodeNotFound, decodeErrorCode(t, resp))
		_ = resp.Body.Close()
	}
}
