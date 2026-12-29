package integrations_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/crypto/credentials"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/db/sqlite"
	"github.com/fclairamb/solidping/server/internal/handlers/integrations"
	"github.com/fclairamb/solidping/server/internal/integrations/discord"
)

// discordGuardFor stands in for Discord: channels C-* are in guild G-OWN, the
// DOWN channel answers 503, and any other one is in G-OTHER.
func discordGuardFor(t *testing.T, dbSvc *sqlite.Service) *discord.DestinationGuard {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		id := strings.TrimPrefix(req.URL.Path, "/channels/")
		if id == "DOWN" {
			w.WriteHeader(http.StatusServiceUnavailable)

			return
		}

		guildID := "G-OTHER"
		if strings.HasPrefix(id, "C-") {
			guildID = "G-OWN"
		}

		assert.NoError(t, json.NewEncoder(w).Encode(discord.ChannelInfo{ID: id, GuildID: guildID}))
	}))
	t.Cleanup(server.Close)

	return discord.NewDestinationGuard(dbSvc, func() *discord.BotClient {
		return discord.NewBotClient("test-bot-token").WithBaseURL(server.URL)
	})
}

// newDiscordSvc is a service with an empty organization and the fake Discord.
func newDiscordSvc(t *testing.T) (
	*integrations.Service, *sqlite.Service, *models.Organization, context.Context,
) {
	t.Helper()

	ctx := t.Context()
	r := require.New(t)

	dbSvc, err := sqlite.New(ctx, sqlite.Config{InMemory: true})
	r.NoError(err)
	r.NoError(dbSvc.Initialize(ctx))
	t.Cleanup(func() { _ = dbSvc.Close() })

	creds, err := credentials.NewService(nil, newMemDEKStore())
	r.NoError(err)

	org := models.NewOrganization("acme", "ACME")
	r.NoError(dbSvc.CreateOrganization(ctx, org))

	svc := integrations.NewService(dbSvc, creds, nil, nil)
	svc.SetDiscordDestinationGuard(discordGuardFor(t, dbSvc))

	return svc, dbSvc, org, ctx
}

// closedStore is a database that answers nothing.
func closedStore(t *testing.T) *sqlite.Service {
	t.Helper()

	dbSvc, err := sqlite.New(t.Context(), sqlite.Config{InMemory: true})
	require.NoError(t, err)
	require.NoError(t, dbSvc.Close())

	return dbSvc
}

// TestCreateDiscordRefusesIdentity: a hand-made Discord integration cannot name
// a server or a destination, only a webhook URL.
func TestCreateDiscordRefusesIdentity(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	svc, _, org, ctx := newDiscordSvc(t)

	for _, key := range []string{
		"guild_id", "guild_name", "bot_user_id", "installed_by_user_id", "channel_id", "dm_user_id",
	} {
		for _, value := range []any{"123", 123} {
			_, err := svc.CreateIntegration(ctx, org.Slug, integrations.CreateIntegrationRequest{
				Type: "discord", Name: "forged", Settings: map[string]any{
					"webhook_url": "https://discord.com/api/webhooks/1/acme", key: value,
				},
			})
			r.ErrorIs(err, integrations.ErrInvalidSettings, key)
			r.ErrorContains(err, key)
		}
	}

	// Positive control: a webhook with the blank fields a form may send.
	_, err := svc.CreateIntegration(ctx, org.Slug, integrations.CreateIntegrationRequest{
		Type: "discord", Name: "webhook", Settings: map[string]any{
			"webhook_url": "https://discord.com/api/webhooks/1/acme", "channel_id": "", "guild_id": nil,
		},
	})
	r.NoError(err)
}

// TestUpdateDiscordSettings: the server identity never changes through the API,
// and the channel must be in the stored guild.
func TestUpdateDiscordSettings(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	svc, dbSvc, org, ctx := newDiscordSvc(t)

	conn := models.NewIntegration(org.UID, models.ConnectionTypeDiscord, "acme")
	conn.Settings = models.JSONMap{
		"guild_id": "G-OWN", "guild_name": "Acme", "bot_user_id": "B-OWN",
		"installed_by_user_id": "U-OWN", "channel_id": "LEGACY",
	}
	r.NoError(dbSvc.CreateChannel(ctx, conn))

	patch := func(settings map[string]any) error {
		_, err := svc.UpdateIntegration(ctx, org.Slug, conn.UID,
			integrations.UpdateIntegrationRequest{Settings: settings})

		return err
	}
	stored := func() models.JSONMap {
		row, err := dbSvc.GetChannel(ctx, conn.UID)
		r.NoError(err)

		return row.Settings
	}

	// Identity keys are restored; an unchanged channel does not block the rest.
	r.NoError(patch(map[string]any{
		"guild_id": "G-OTHER", "guild_name": "Other", "bot_user_id": "B-OTHER",
		"installed_by_user_id": "U-OTHER", "channel_id": "LEGACY", "mention_on_call": true,
	}))
	r.Equal(models.JSONMap{
		"guild_id": "G-OWN", "guild_name": "Acme", "bot_user_id": "B-OWN",
		"installed_by_user_id": "U-OWN", "channel_id": "LEGACY", "mention_on_call": true,
	}, stored())

	// A channel of another guild, even along with that guild's id.
	err := patch(map[string]any{"guild_id": "G-OTHER", "channel_id": "FOREIGN"})
	r.ErrorIs(err, integrations.ErrInvalidSettings)
	r.ErrorIs(err, discord.ErrDestinationNotAllowed)

	err = patch(map[string]any{"channel_id": "DOWN"})
	r.ErrorIs(err, integrations.ErrInvalidSettings)
	r.ErrorIs(err, discord.ErrDestinationUnconfirmed)

	r.ErrorIs(patch(map[string]any{"channel_id": 12}), integrations.ErrInvalidSettings)
	r.Equal("LEGACY", stored()["channel_id"])

	// Positive controls: another channel of the guild, then none.
	r.NoError(patch(map[string]any{"channel_id": "C-2"}))
	r.Equal("C-2", stored()["channel_id"])
	r.NoError(patch(map[string]any{"channel_id": ""}))

	// And a DM opened from the picker, which is not in any guild.
	r.NoError(dbSvc.SetStateEntry(ctx, &org.UID, "discord/dm/"+conn.UID+"/DM-ALICE", &models.JSONMap{}, nil))
	r.NoError(patch(map[string]any{"channel_id": "DM-ALICE", "dm_user_id": "SNOW-ALICE"}))
	r.Equal("DM-ALICE", stored()["channel_id"])

	// A store failure is not a validation error.
	svc.SetDiscordDestinationGuard(discord.NewDestinationGuard(closedStore(t), nil))
	err = patch(map[string]any{"channel_id": "C-3"})
	r.Error(err)
	r.NotErrorIs(err, integrations.ErrInvalidSettings)
}

// TestUpdateDiscordWebhookCannotGainAServer: a webhook integration cannot be
// turned into a bot one by hand.
func TestUpdateDiscordWebhookCannotGainAServer(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	svc, dbSvc, org, ctx := newDiscordSvc(t)

	created, err := svc.CreateIntegration(ctx, org.Slug, integrations.CreateIntegrationRequest{
		Type: "discord", Name: "webhook",
		Settings: map[string]any{"webhook_url": "https://discord.com/api/webhooks/1/acme"},
	})
	r.NoError(err)

	_, err = svc.UpdateIntegration(ctx, org.Slug, created.UID, integrations.UpdateIntegrationRequest{
		Settings: map[string]any{"guild_id": "G-OWN"},
	})
	r.NoError(err)

	row, err := dbSvc.GetChannel(ctx, created.UID)
	r.NoError(err)
	r.NotContains(row.Settings, "guild_id")

	_, err = svc.UpdateIntegration(ctx, org.Slug, created.UID, integrations.UpdateIntegrationRequest{
		Settings: map[string]any{"guild_id": "G-OWN", "channel_id": "C-1"},
	})
	r.ErrorIs(err, discord.ErrDestinationNotAllowed)
}
