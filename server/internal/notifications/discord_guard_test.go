package notifications

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/jobs/jobdef"
)

// discordForeignChannel is a channel of another organization's server.
const discordForeignChannel = "C-FOREIGN"

// messageWrites returns the calls that post or edit a message.
func messageWrites(fake *discordFake) []discordCall {
	var writes []discordCall

	for _, call := range fake.recorded() {
		if call.Method != http.MethodGet {
			writes = append(writes, call)
		}
	}

	return writes
}

// TestDiscordSender_RefusesForeignChannel: rows stored before the settings were
// checked can name a channel of another server. Nothing is posted there,
// whether it comes from the integration, from the check, or from the incident
// message recorded before the fix.
func TestDiscordSender_RefusesForeignChannel(t *testing.T) {
	t.Parallel()

	cases := map[string]func(*Payload) *mockDBService{
		"integration": func(p *Payload) *mockDBService {
			p.Integration.Settings["channel_id"] = discordForeignChannel

			return &mockDBService{}
		},
		"integration posing as a DM": func(p *Payload) *mockDBService {
			p.Integration.Settings["channel_id"] = discordForeignChannel
			p.Integration.Settings["dm_user_id"] = "SNOW-ALICE"

			return &mockDBService{}
		},
		"check override": func(p *Payload) *mockDBService {
			p.CheckConnectionSettings = &models.JSONMap{"channel_id": discordForeignChannel}

			return &mockDBService{}
		},
		"incident already posted there": func(p *Payload) *mockDBService {
			p.EventType = eventTypeIncidentResolved

			return &mockDBService{
				getStateEntryFunc: func(_ context.Context, _ *string, key string) (*models.StateEntry, error) {
					if !strings.HasPrefix(key, "incidents/") {
						return nil, nil
					}

					return &models.StateEntry{Value: &models.JSONMap{
						discordKeyChannelID: discordForeignChannel,
						discordKeyMessageID: discordTestMessage,
						discordKeyThreadID:  discordTestThread,
					}}, nil
				},
			}
		},
	}

	for name, prepare := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			fake := newDiscordFake(t)
			payload := discordBotPayload(t, eventTypeIncidentCreated)
			db := prepare(payload)

			err := fake.sender().Send(t.Context(), discordJCtx(db, discordTestBotToken), payload)
			r.ErrorIs(err, ErrDiscordForeignChannel)
			r.ErrorIs(err, ErrIntegrationMisconfigured)
			r.Empty(messageWrites(fake))
		})
	}
}

// TestDiscordSender_DiscordOutageIsNotAPass: an unknown channel is refused, and
// the send can be retried; a known one goes out without asking Discord.
func TestDiscordSender_DiscordOutageIsNotAPass(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	fake := newDiscordFake(t)
	fake.channelStatus = http.StatusServiceUnavailable

	err := fake.sender().Send(t.Context(), discordJCtx(&mockDBService{}, discordTestBotToken),
		discordBotPayload(t, eventTypeIncidentCreated))
	r.Error(err)
	r.True(jobdef.IsRetryable(err))
	r.Empty(messageWrites(fake))

	known := &mockDBService{
		getStateEntryFunc: func(_ context.Context, _ *string, key string) (*models.StateEntry, error) {
			if key != "discord/channel/"+discordTestChannel {
				return nil, nil //nolint:nilnil // "no entry" is the mock's normal answer
			}

			return &models.StateEntry{Value: &models.JSONMap{"guild_id": discordTestGuild}}, nil
		},
	}
	r.NoError(fake.sender().Send(t.Context(), discordJCtx(known, discordTestBotToken),
		discordBotPayload(t, eventTypeIncidentCreated)))
	r.NotEmpty(messageWrites(fake))
}

// TestDiscordSender_GuardStoreFailure: a store failure is reported as is.
func TestDiscordSender_GuardStoreFailure(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	errStore := errors.New("store down") //nolint:err113 // test-only error
	fake := newDiscordFake(t)
	db := &mockDBService{
		getStateEntryFunc: func(_ context.Context, _ *string, key string) (*models.StateEntry, error) {
			if strings.HasPrefix(key, "discord/") {
				return nil, errStore
			}

			return nil, nil //nolint:nilnil // "no entry" is the mock's normal answer
		},
	}

	r.ErrorIs(fake.sender().Send(t.Context(), discordJCtx(db, discordTestBotToken),
		discordBotPayload(t, eventTypeIncidentCreated)), errStore)
	r.Empty(messageWrites(fake))
}
