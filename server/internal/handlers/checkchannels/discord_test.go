package checkchannels_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/db/sqlite"
	"github.com/fclairamb/solidping/server/internal/handlers/checkchannels"
	"github.com/fclairamb/solidping/server/internal/httpx"
)

// TestDiscordOverride: a check can go to another channel of the integration's
// server or to a DM opened for the integration, and to nothing else. Discord's
// answers are seeded in the store, so the test never calls it.
func TestDiscordOverride(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx := t.Context()

	dbSvc, err := sqlite.New(ctx, sqlite.Config{InMemory: true})
	r.NoError(err)
	r.NoError(dbSvc.Initialize(ctx))
	t.Cleanup(func() { _ = dbSvc.Close() })

	org := models.NewOrganization("acme", "ACME")
	r.NoError(dbSvc.CreateOrganization(ctx, org))

	check := models.NewCheck(org.UID, "api", "http")
	r.NoError(dbSvc.CreateCheck(ctx, check))

	conn := models.NewIntegration(org.UID, models.ConnectionTypeDiscord, "acme")
	conn.Settings = models.JSONMap{"guild_id": "G-OWN"}
	r.NoError(dbSvc.CreateChannel(ctx, conn))
	r.NoError(dbSvc.CreateCheckConnection(ctx, models.NewCheckConnection(check.UID, conn.UID, org.UID)))

	for channel, guild := range map[string]string{"C-OWN": "G-OWN", "C-FOREIGN": "G-OTHER"} {
		r.NoError(dbSvc.SetStateEntry(ctx, nil, "discord/channel/"+channel, &models.JSONMap{"guild_id": guild}, nil))
	}

	r.NoError(dbSvc.SetStateEntry(ctx, &org.UID, "discord/dm/"+conn.UID+"/DM-ALICE", &models.JSONMap{}, nil))

	cfg := &config.Config{}
	handler := checkchannels.NewHandler(checkchannels.NewService(dbSvc, cfg), cfg)
	router := httpx.New()
	router.PATCH("/:org/:check/:connection", handler.UpdateConnectionSettings)

	for _, tc := range []struct {
		settings string
		status   int
	}{
		{`{"channel_id":"C-FOREIGN"}`, http.StatusBadRequest},
		{`{"channel_id":"C-UNSEEN"}`, http.StatusBadRequest},
		{`{"channel_id":12}`, http.StatusBadRequest},
		{`{"channel_id":"C-OWN"}`, http.StatusNoContent},
		{`{"channel_id":"DM-ALICE"}`, http.StatusNoContent},
		{`{}`, http.StatusNoContent},
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodPatch,
			"/"+org.Slug+"/"+check.UID+"/"+conn.UID, strings.NewReader(`{"settings":`+tc.settings+`}`)))
		r.Equal(tc.status, rec.Code, "%s: %s", tc.settings, rec.Body.String())
	}
}
