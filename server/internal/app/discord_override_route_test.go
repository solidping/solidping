package app

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// TestDiscordOverrideRoute: a `user` may send one check to another channel of
// the integration's own server, never to a channel of another server, one
// Discord does not confirm, or something that is not a channel id.
func TestDiscordOverrideRoute(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	env := newMembersRouteEnv(t)
	ctx := t.Context()
	dbSvc := env.server.dbService

	org, err := dbSvc.GetOrganizationBySlug(ctx, env.orgSlug)
	r.NoError(err)

	conn := models.NewIntegration(org.UID, models.ConnectionTypeDiscord, "acme")
	conn.Settings = models.JSONMap{"guild_id": "G-OWN", "channel_id": "C-OWN"}
	r.NoError(dbSvc.CreateChannel(ctx, conn))

	check := models.NewCheck(org.UID, "api", "http")
	r.NoError(dbSvc.CreateCheck(ctx, check))
	r.NoError(dbSvc.CreateCheckConnection(ctx, models.NewCheckConnection(check.UID, conn.UID, org.UID)))

	// What Discord already said about two channels.
	for channel, guild := range map[string]string{"C-OWN-2": "G-OWN", "C-FOREIGN": "G-OTHER"} {
		r.NoError(dbSvc.SetStateEntry(ctx, nil, "discord/channel/"+channel, &models.JSONMap{"guild_id": guild}, nil))
	}

	path := "/api/v1/orgs/" + env.orgSlug + "/checks/" + check.UID + "/integrations/" + conn.UID
	user := env.jwts[models.MemberRoleUser]
	stored := func() any {
		row, getErr := dbSvc.GetCheckConnection(ctx, check.UID, conn.UID)
		r.NoError(getErr)

		if row.Settings == nil {
			return nil
		}

		return (*row.Settings)["channel_id"]
	}

	for channel, message := range map[any]string{
		"C-FOREIGN": "does not belong to the server",
		"C-UNSEEN":  "could not confirm this channel",
		12:          "does not belong to the server",
	} {
		status, body := integrationRouteCall(t, env, http.MethodPatch, path, user,
			map[string]any{"settings": map[string]any{"channel_id": channel}})
		r.Equal(http.StatusBadRequest, status, body)
		r.Contains(body, "VALIDATION_ERROR")
		r.Contains(body, message)
		r.Nil(stored())
	}

	for _, channel := range []string{"C-OWN-2", ""} {
		status, body := integrationRouteCall(t, env, http.MethodPatch, path, user,
			map[string]any{"settings": map[string]any{"channel_id": channel}})
		r.Equal(http.StatusNoContent, status, body)
		r.Equal(channel, stored())
	}
}
