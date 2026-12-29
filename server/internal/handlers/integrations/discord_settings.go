package integrations

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/integrations/discord"
)

// discordChannelIDKey is the settings key of the default destination.
const discordChannelIDKey = "channel_id"

// installedByUserIDKey is the settings key naming who installed a chat bot.
const installedByUserIDKey = "installed_by_user_id"

// discordServerOwnedKeys are the discord settings keys only the bot install
// (discord.Service.createOrUpdateConnection) may write. All organizations
// share one bot, so the guild must come from the OAuth exchange, which proves
// that the installer manages that server.
//
//nolint:gochecknoglobals // constant key list
var discordServerOwnedKeys = []string{
	"guild_id",
	"guild_name",
	"bot_user_id",
	installedByUserIDKey,
}

// validateDiscordCreate refuses a hand-made Discord integration that names a
// server or a destination: only a webhook URL, which is its own proof, may be
// typed in. Blank values are ignored.
func validateDiscordCreate(settings models.JSONMap) error {
	keys := append([]string{discordChannelIDKey, "dm_user_id"}, discordServerOwnedKeys...)

	for _, key := range keys {
		if value := settings[key]; value != nil && value != "" {
			return fmt.Errorf("%w: %s cannot be set when creating a Discord integration: "+
				"use a webhook_url, or install the Discord bot and then pick a channel", ErrInvalidSettings, key)
		}
	}

	return nil
}

// validateDiscordChannel refuses a new default destination that is neither in
// the integration's guild nor a DM opened for it. An unchanged value is not
// checked, so that an integration can still be renamed or disabled when Discord
// is down; the sender checks it on every send.
func (s *Service) validateDiscordChannel(
	ctx context.Context, conn *models.Integration, existing, merged map[string]any,
) error {
	if conn.Type != models.ConnectionTypeDiscord {
		return nil
	}

	value := merged[discordChannelIDKey]
	if value == nil || value == "" {
		return nil
	}

	channelID, ok := value.(string)
	if !ok {
		return fmt.Errorf("%w: channel_id must be a string", ErrInvalidSettings)
	}

	if channelID == existing[discordChannelIDKey] {
		return nil
	}

	err := s.discordGuard.Authorize(ctx, conn, channelID)

	switch {
	case errors.Is(err, discord.ErrDestinationNotAllowed):
		return fmt.Errorf("%w: %w", ErrInvalidSettings, discord.ErrDestinationNotAllowed)
	case errors.Is(err, discord.ErrDestinationUnconfirmed):
		slog.WarnContext(ctx, "Discord did not confirm a channel", "connection_uid", conn.UID, "error", err)

		return fmt.Errorf("%w: %w", ErrInvalidSettings, discord.ErrDestinationUnconfirmed)
	default:
		return err
	}
}
