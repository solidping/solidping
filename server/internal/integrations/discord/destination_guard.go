package discord

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

var (
	// ErrDestinationNotAllowed is returned for a channel the integration may
	// not post to: a channel of another guild, a DM with someone who is not a
	// linked member of the organization, or a channel the bot cannot see. The
	// message is the same for all of them, so it does not tell which channel
	// ids exist.
	ErrDestinationNotAllowed = errors.New(
		"this Discord channel does not belong to the server this integration is installed in")
	// ErrDestinationUnconfirmed is returned when Discord did not answer and
	// nothing is known yet about the channel. It is a refusal, not a pass.
	ErrDestinationUnconfirmed = errors.New("could not confirm this channel with Discord, try again later")
)

// Keys of the state entries behind DestinationGuard.
const (
	factGuildIDKey     = "guild_id"
	factRecipientIDKey = "recipient_id"
)

// channelFactStateKey is the global entry holding what Discord said about a
// channel. A Discord channel never moves to another guild, and a DM channel
// never changes recipient, so the entry never expires.
func channelFactStateKey(channelID string) string {
	return "discord/channel/" + channelID
}

// openedDMStateKey is the org-scoped entry proving that a DM channel was
// opened for an integration.
func openedDMStateKey(connectionUID, channelID string) string {
	return "discord/dm/" + connectionUID + "/" + channelID
}

// DestinationGuard decides whether an integration may post to a channel.
//
// Every organization shares one bot, and Discord channel ids are readable by
// any member of a server, so a channel id proves nothing by itself: it must be
// in the guild the bot install recorded on the integration, or be a DM with a
// linked member of the organization.
type DestinationGuard struct {
	db        db.Service
	newClient func() *BotClient
}

// NewDestinationGuard creates a guard. newClient builds the bot client used
// the first time a channel is seen.
func NewDestinationGuard(dbService db.Service, newClient func() *BotClient) *DestinationGuard {
	return &DestinationGuard{db: dbService, newClient: newClient}
}

// NewConfigDestinationGuard creates a guard using the instance bot token of
// cfg. Without a token no new channel can be confirmed.
func NewConfigDestinationGuard(dbService db.Service, cfg *config.Config) *DestinationGuard {
	return NewDestinationGuard(dbService, func() *BotClient {
		if cfg == nil {
			return NewBotClient("")
		}

		return NewBotClient(cfg.Discord.BotToken)
	})
}

// channelFact is what Discord said about a channel: the guild it belongs to,
// or the recipient of a DM.
type channelFact struct {
	guildID     string
	recipientID string
}

// Authorize returns nil when conn may post to channelID,
// ErrDestinationNotAllowed when it may not, and ErrDestinationUnconfirmed when
// Discord is needed to tell and did not answer.
func (g *DestinationGuard) Authorize(ctx context.Context, conn *models.Integration, channelID string) error {
	opened, err := g.db.GetStateEntry(ctx, &conn.OrganizationUID, openedDMStateKey(conn.UID, channelID))
	if err != nil {
		return fmt.Errorf("reading the opened discord dm: %w", err)
	}

	if opened != nil {
		return nil
	}

	fact, err := g.lookup(ctx, channelID)
	if err != nil {
		return err
	}

	if fact.guildID != "" {
		if guildID, _ := conn.Settings["guild_id"].(string); guildID != fact.guildID {
			return ErrDestinationNotAllowed
		}

		return nil
	}

	return g.authorizeDM(ctx, conn, channelID, fact.recipientID)
}

// authorizeDM accepts a DM with a member OpenDMDestination would open one for.
// It covers the DM destinations picked before opened DMs were recorded, and
// records them.
func (g *DestinationGuard) authorizeDM(
	ctx context.Context, conn *models.Integration, channelID, recipientID string,
) error {
	users, err := resolvedDiscordUsers(ctx, g.db, conn)
	if err != nil {
		return fmt.Errorf("listing discord dm recipients: %w", err)
	}

	for i := range users {
		if users[i].ID == recipientID {
			return recordOpenedDM(ctx, g.db, conn, channelID, recipientID)
		}
	}

	return ErrDestinationNotAllowed
}

// lookup returns the known fact about a channel, asking Discord only the first
// time the channel is seen.
func (g *DestinationGuard) lookup(ctx context.Context, channelID string) (channelFact, error) {
	key := channelFactStateKey(channelID)

	entry, err := g.db.GetStateEntry(ctx, nil, key)
	if err != nil {
		return channelFact{}, fmt.Errorf("reading the discord channel fact: %w", err)
	}

	if entry != nil && entry.Value != nil {
		guildID, _ := (*entry.Value)[factGuildIDKey].(string)
		recipientID, _ := (*entry.Value)[factRecipientIDKey].(string)

		return channelFact{guildID: guildID, recipientID: recipientID}, nil
	}

	info, err := g.newClient().GetChannel(ctx, channelID)
	if err != nil {
		if isChannelRefusal(err) {
			return channelFact{}, ErrDestinationNotAllowed
		}

		return channelFact{}, fmt.Errorf("%w: %w", ErrDestinationUnconfirmed, err)
	}

	fact := channelFact{guildID: info.GuildID}
	if info.Type == ChannelTypeDM && len(info.Recipients) == 1 {
		fact.recipientID = info.Recipients[0].ID
	}

	// The id is compared because it came from a client and went into a URL
	// path: "123?x" would otherwise be answered with channel 123.
	if info.ID != channelID || (fact.guildID == "" && fact.recipientID == "") {
		return channelFact{}, ErrDestinationNotAllowed
	}

	value := &models.JSONMap{factGuildIDKey: fact.guildID, factRecipientIDKey: fact.recipientID}
	if err := g.db.SetStateEntry(ctx, nil, key, value, nil); err != nil {
		// The answer is known; only the next send has to ask again.
		slog.WarnContext(ctx, "Could not remember a Discord channel", "channel_id", channelID, "error", err)
	}

	return fact, nil
}

// isChannelRefusal reports whether Discord answered that the channel is
// unknown, malformed or out of the bot's reach, as opposed to not answering.
func isChannelRefusal(err error) bool {
	if errors.Is(err, ErrNotFound) {
		return true
	}

	var apiErr *APIError

	return errors.As(err, &apiErr) &&
		(apiErr.Status == http.StatusForbidden || apiErr.Status == http.StatusBadRequest)
}

// recordOpenedDM remembers that channelID is a DM opened for conn.
func recordOpenedDM(
	ctx context.Context, dbService db.Service, conn *models.Integration, channelID, recipientID string,
) error {
	if err := dbService.SetStateEntry(
		ctx, &conn.OrganizationUID, openedDMStateKey(conn.UID, channelID),
		&models.JSONMap{factRecipientIDKey: recipientID}, nil,
	); err != nil {
		return fmt.Errorf("recording the opened discord dm: %w", err)
	}

	return nil
}
