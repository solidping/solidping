package discord

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"

	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

// installTraceStateKey is the org-scoped entry the bot install writes for a
// guild. It lives outside the integration settings because those were free
// text before the guild became server-owned.
func installTraceStateKey(guildID string) string {
	return "discord/install/" + guildID
}

// recordInstallTrace remembers that orgUID completed a bot install in guildID.
func recordInstallTrace(ctx context.Context, dbService db.Service, orgUID, guildID, connUID string) error {
	if err := dbService.SetStateEntry(
		ctx, &orgUID, installTraceStateKey(guildID), &models.JSONMap{"connection_uid": connUID}, nil,
	); err != nil {
		return fmt.Errorf("recording the discord install: %w", err)
	}

	return nil
}

// WarnUntracedInstalls logs a warning for every Discord integration naming a
// guild its organization has no trace of an install for, and returns how many
// there are. Such a guild_id may have been typed in when it was still free
// text. Nothing is changed: a second organization that installed the bot in
// the same guild before installs were recorded looks the same, and reconnecting
// the integration clears the warning.
func WarnUntracedInstalls(ctx context.Context, dbService db.Service, log *slog.Logger) (int, error) {
	discordType := models.ConnectionTypeDiscord

	conns, err := dbService.ListChannels(ctx, &models.ListIntegrationsFilter{Type: &discordType})
	if err != nil {
		return 0, fmt.Errorf("list discord channels: %w", err)
	}

	untraced := 0

	for _, conn := range conns {
		guildID, _ := conn.Settings["guild_id"].(string)
		if guildID == "" {
			continue
		}

		traced, err := hasInstallTrace(ctx, dbService, conn.OrganizationUID, guildID)
		if err != nil {
			return untraced, err
		}

		if traced {
			continue
		}

		untraced++

		log.WarnContext(ctx, "Discord integration has no trace of a bot install in its server: "+
			"reconnect it with \"Install Discord bot\", or delete it if nobody recognizes it",
			"connection_uid", conn.UID, "org_uid", conn.OrganizationUID, "guild_id", guildID)
	}

	return untraced, nil
}

// hasInstallTrace reports whether orgUID recorded an install in guildID, or is
// the guild's home organization (installs made before traces existed).
func hasInstallTrace(ctx context.Context, dbService db.Service, orgUID, guildID string) (bool, error) {
	entry, err := dbService.GetStateEntry(ctx, &orgUID, installTraceStateKey(guildID))
	if err != nil {
		return false, fmt.Errorf("reading the discord install trace: %w", err)
	}

	if entry != nil {
		return true, nil
	}

	provider, err := dbService.GetOrganizationProviderByProviderID(ctx, models.ProviderTypeDiscord, guildID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, fmt.Errorf("reading the discord guild mapping: %w", err)
	}

	return err == nil && provider != nil && provider.OrganizationUID == orgUID, nil
}
