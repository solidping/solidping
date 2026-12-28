package app

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/base"
)

// TestMoveAgentChecksRouteIsAdminOnly covers spec 2026-12-28-01 over the real
// router: only an admin moves the checks of an agent.
func TestMoveAgentChecksRouteIsAdminOnly(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	env := newMembersRouteEnv(t)
	orgPath := "/api/v1/orgs/" + env.orgSlug
	admin := env.jwts[models.MemberRoleAdmin]

	status, body := integrationRouteCall(t, env, http.MethodPost, orgPath+"/private-regions", admin,
		map[string]any{"slug": "office", "name": "Office"})
	r.Equal(http.StatusCreated, status, body)

	newAgent := func(name string) string {
		now := time.Now()
		agent := models.NewAgent(env.orgUID, "@office", name, "ed-"+name, "age1"+name, "fp-"+name)
		agent.LastSeenAt = &now

		_, err := env.server.dbService.DB().NewInsert().Model(agent).Exec(t.Context())
		r.NoError(err)

		return agent.UID
	}
	umbrel, nas := newAgent("umbrel"), newAgent("nas")

	status, body = integrationRouteCall(t, env, http.MethodPost, orgPath+"/checks", admin, map[string]any{
		"name": "Web", "slug": "web", "type": "docker", "config": map[string]any{"containerName": "web"},
		"regions": []string{"@office"}, "agentUid": umbrel,
	})
	r.Equal(http.StatusCreated, status, body)

	agentOf := func() string {
		getStatus, getBody := integrationRouteCall(t, env, http.MethodGet, orgPath+"/checks/web", admin, nil)
		r.Equal(http.StatusOK, getStatus, getBody)

		var check struct {
			AgentUID string `json:"agentUid"`
		}
		r.NoError(json.Unmarshal([]byte(getBody), &check))

		return check.AgentUID
	}

	move := orgPath + "/agents/" + umbrel + "/move-checks"
	toNas := map[string]any{"toAgentUid": nas}

	for _, role := range []models.MemberRole{models.MemberRoleUser, models.MemberRoleViewer} {
		status, body = integrationRouteCall(t, env, http.MethodPost, move, env.jwts[role], toNas)
		r.Equal(http.StatusForbidden, status, "%s: %s", role, body)
		r.Contains(body, string(base.ErrorCodeForbidden))
	}

	status, body = integrationRouteCall(t, env, http.MethodPost, move, "", toNas)
	r.Equal(http.StatusUnauthorized, status, body)
	r.Equal(umbrel, agentOf(), "the refused calls moved nothing")

	status, body = integrationRouteCall(t, env, http.MethodPost, move, admin, toNas)
	r.Equal(http.StatusOK, status, body)
	r.Contains(body, `"count":1`)
	r.Equal(nas, agentOf())
}
