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
)

// A member cannot read the organization settings, so the policies list is how
// the check form learns which policy is the default.
func TestEscalationPolicyListNamesTheDefaultForMembers(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	ctx := context.Background()

	env := newMembersRouteEnv(t)

	def := models.NewEscalationPolicy(env.orgUID, "default")
	r.NoError(env.server.dbService.CreateEscalationPolicy(ctx, def))
	other := models.NewEscalationPolicy(env.orgUID, "other")
	r.NoError(env.server.dbService.CreateEscalationPolicy(ctx, other))
	r.NoError(env.server.dbService.UpdateOrganization(ctx, env.orgUID,
		models.OrganizationUpdate{DefaultEscalationPolicyUID: &def.UID}))

	base := "/api/v1/orgs/" + env.orgSlug

	for _, role := range []models.MemberRole{models.MemberRoleUser, models.MemberRoleViewer} {
		resp := env.do(http.MethodGet, base+"/escalation-policies", env.jwts[role], "", nil)
		r.Equal(http.StatusOK, resp.StatusCode, "list for role %s", role)

		var payload struct {
			Data []struct {
				UID       string `json:"uid"`
				IsDefault *bool  `json:"isDefault"`
			} `json:"data"`
		}

		r.NoError(json.NewDecoder(resp.Body).Decode(&payload))
		r.NoError(resp.Body.Close())

		got := map[string]bool{}
		for _, item := range payload.Data {
			r.NotNil(item.IsDefault, "isDefault must be present, for role %s", role)
			got[item.UID] = *item.IsDefault
		}

		r.Equal(map[string]bool{def.UID: true, other.UID: false}, got, "role %s", role)

		settings := env.do(http.MethodGet, base+"/settings", env.jwts[role], "", nil)
		r.Equal(http.StatusForbidden, settings.StatusCode, "settings for role %s", role)
		r.NoError(settings.Body.Close())
	}
}

// The API answers a target of another organization like an unknown one: the
// same 400, naming the step and the target.
func TestEscalationPolicyCreateRefusesForeignTargets(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	ctx := context.Background()

	env := newMembersRouteEnv(t)

	other := models.NewOrganization("other-org", "Other Org")
	r.NoError(env.server.dbService.CreateOrganization(ctx, other))
	channel := models.NewIntegration(other.UID, models.ConnectionTypeWebhook, "Foreign Hook")
	r.NoError(env.server.dbService.CreateChannel(ctx, channel))

	for _, uid := range []string{channel.UID, uuid.NewString(), "not-a-uid"} {
		resp := env.do(http.MethodPost, "/api/v1/orgs/"+env.orgSlug+"/escalation-policies",
			env.jwts[models.MemberRoleAdmin], "",
			strings.NewReader(`{"name":"p","steps":[{"targets":[{"type":"connection","targetUid":"`+uid+`"}]}]}`))

		var payload struct {
			Code  string `json:"code"`
			Title string `json:"title"`
		}

		r.NoError(json.NewDecoder(resp.Body).Decode(&payload))
		r.NoError(resp.Body.Close())
		r.Equal(http.StatusBadRequest, resp.StatusCode)
		r.Equal("VALIDATION_ERROR", payload.Code)
		r.Equal("step 1, target 1: target not found in this organization", payload.Title)
	}
}
