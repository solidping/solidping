package manifestapply_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/checks"
)

// TestApplyCannotForgeADiscordServer: a manifest follows the same rules as the
// API. It cannot create a Discord integration in a server, nor move one.
func TestApplyCannotForgeADiscordServer(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	e := setup(t)

	doc := manifest(orgSlug)
	doc.Channels = []checks.ExportChannel{{
		Slug: "pings", Name: "Pings", Type: "discord",
		Settings: map[string]any{"guild_id": "G-OTHER", "channel_id": "C-OTHER"},
	}}

	res, err := e.apply(t, doc, checks.ApplyOptions{})
	r.NoError(err)
	r.Len(res.Errors, 1)
	r.Empty(e.channels(t))

	slug := "pings"
	conn := models.NewIntegration(e.org.UID, models.ConnectionTypeDiscord, "Pings")
	conn.Slug = &slug
	conn.Settings = models.JSONMap{"guild_id": "G-OWN"}
	r.NoError(e.db.CreateChannel(t.Context(), conn))

	doc.Channels[0].Settings = map[string]any{"guild_id": "G-OTHER"}
	e.mustApply(t, doc, checks.ApplyOptions{})

	rows := e.channels(t)
	r.Len(rows, 1)
	r.Equal("G-OWN", rows[0].Settings["guild_id"])
}
