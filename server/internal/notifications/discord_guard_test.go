package notifications

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/integrations/discord"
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
		"integration, incident already posted there": func(p *Payload) *mockDBService {
			p.EventType = eventTypeIncidentResolved
			p.Integration.Settings["channel_id"] = discordForeignChannel

			db, _ := discordStore(map[string]models.JSONMap{
				discord.LegacyIncidentThreadStateKey(p.Incident.UID): {
					discordKeyChannelID: discordForeignChannel,
					discordKeyMessageID: discordTestMessage,
					discordKeyThreadID:  discordTestThread,
				},
			})

			return db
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

// discordStore is a store that remembers, starting with entries.
func discordStore(entries map[string]models.JSONMap) (*mockDBService, map[string]models.JSONMap) {
	if entries == nil {
		entries = map[string]models.JSONMap{}
	}

	return &mockDBService{
		getStateEntryFunc: func(_ context.Context, _ *string, key string) (*models.StateEntry, error) {
			value, ok := entries[key]
			if !ok {
				return nil, nil
			}

			return &models.StateEntry{Key: key, Value: &value}, nil
		},
		setStateEntryFunc: func(
			_ context.Context, _ *string, key string, value *models.JSONMap, _ *time.Duration,
		) error {
			entries[key] = *value

			return nil
		},
	}, entries
}

// discordEvent is a payload of the test incident for one integration.
func discordEvent(t *testing.T, eventType, connUID string, settings *models.DiscordSettings) *Payload {
	t.Helper()

	payload := discordBotPayload(t, eventType)

	settingsMap, err := settings.ToJSONMap()
	require.NoError(t, err)

	payload.Integration.UID = connUID
	payload.Integration.Settings = settingsMap

	return payload
}

// sendDiscord sends one event and returns the "METHOD path" of what was written.
func sendDiscord(t *testing.T, fake *discordFake, db *mockDBService, payload *Payload) []string {
	t.Helper()

	before := len(messageWrites(fake))
	require.NoError(t, fake.sender().Send(t.Context(), discordJCtx(db, discordTestBotToken), payload))

	calls := messageWrites(fake)[before:]
	writes := make([]string, 0, len(calls))

	for _, call := range calls {
		writes = append(writes, call.Method+" "+call.Path)
	}

	return writes
}

// lastDiscordBody is the JSON body of the last "METHOD path" call.
func lastDiscordBody(t *testing.T, fake *discordFake, write string) string {
	t.Helper()

	calls := messageWrites(fake)
	for i := len(calls) - 1; i >= 0; i-- {
		if calls[i].Method+" "+calls[i].Path == write {
			body, err := json.Marshal(calls[i].Body)
			require.NoError(t, err)

			return string(body)
		}
	}

	require.Fail(t, "no such call", write)

	return ""
}

// followUpEvents land under the alert; the bool tells if they also rewrite it.
var followUpEvents = map[string]bool{ //nolint:gochecknoglobals // test table
	eventTypeIncidentReminder:       false,
	eventTypeIncidentComment:        false,
	eventTypeIncidentAcknowledged:   false,
	eventTypeIncidentUnacknowledged: true,
	eventTypeIncidentReopened:       true,
	eventTypeIncidentResolved:       true,
}

// threadFollowUp is what a follow-up writes for an alert that has a thread.
func threadFollowUp(channel, message string, edits bool) []string {
	thread := "T-" + message
	reply := []string{"PATCH /channels/" + thread, "POST /channels/" + thread + "/messages"}

	if edits {
		return append([]string{"PATCH /channels/" + channel + "/messages/" + message}, reply...)
	}

	return reply
}

// TestDiscordSender_TwoServers: one incident, two integrations in different
// guilds. Each server gets its own alert and its own follow-ups.
func TestDiscordSender_TwoServers(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	fake := newDiscordFake(t)
	fake.numbered = true
	fake.guilds = map[string]string{"C-A": "G-A", "C-B": "G-B"}
	db, entries := discordStore(nil)

	first := &models.DiscordSettings{GuildID: "G-A", ChannelID: "C-A"}
	second := &models.DiscordSettings{GuildID: "G-B", ChannelID: "C-B"}

	r.Equal([]string{"POST /channels/C-A/messages", "POST /channels/C-A/messages/M-1/threads"},
		sendDiscord(t, fake, db, discordEvent(t, eventTypeIncidentCreated, "conn-a", first)))
	r.Equal([]string{"POST /channels/C-B/messages", "POST /channels/C-B/messages/M-2/threads"},
		sendDiscord(t, fake, db, discordEvent(t, eventTypeIncidentCreated, "conn-b", second)))

	for _, write := range []string{"POST /channels/C-A/messages", "POST /channels/C-B/messages"} {
		alert := lastDiscordBody(t, fake, write)
		r.Contains(alert, "API health", write)
		r.Contains(alert, "Acknowledge", write)
	}

	for event, edits := range followUpEvents {
		r.Equal(threadFollowUp("C-A", "M-1", edits),
			sendDiscord(t, fake, db, discordEvent(t, event, "conn-a", first)), event)
		r.Equal(threadFollowUp("C-B", "M-2", edits),
			sendDiscord(t, fake, db, discordEvent(t, event, "conn-b", second)), event)
	}

	// The resolution rewrites each server's own alert.
	sendDiscord(t, fake, db, discordEvent(t, eventTypeIncidentResolved, "conn-a", first))
	sendDiscord(t, fake, db, discordEvent(t, eventTypeIncidentResolved, "conn-b", second))

	for _, write := range []string{
		"PATCH /channels/C-A/messages/M-1", "PATCH /channels/C-B/messages/M-2",
	} {
		resolved := lastDiscordBody(t, fake, write)
		r.Contains(resolved, "resolved API health incident", write)
		r.NotContains(resolved, "Acknowledge", write)
	}

	// A reply in either thread finds the incident and the integration.
	r.Equal("conn-a", entries[discord.ReverseThreadStateKey("G-A", "T-M-1")][discord.ThreadConnectionUIDKey])
	r.Equal("conn-b", entries[discord.ReverseThreadStateKey("G-B", "T-M-2")][discord.ThreadConnectionUIDKey])
}

// TestDiscordSender_DMAndChannelOfTheSameServer: the DM gets the alert too, and
// its follow-ups stay in the DM.
func TestDiscordSender_DMAndChannelOfTheSameServer(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	fake := newDiscordFake(t)
	fake.numbered = true
	db, _ := discordStore(map[string]models.JSONMap{"discord/dm/conn-dm/" + discordTestDMChannel: {}})

	channel := &models.DiscordSettings{GuildID: discordTestGuild, ChannelID: discordTestChannel}
	direct := &models.DiscordSettings{
		GuildID: discordTestGuild, ChannelID: discordTestDMChannel, DMUserID: "1234567890123",
	}
	dmPost := "POST /channels/" + discordTestDMChannel + "/messages"

	r.Len(sendDiscord(t, fake, db, discordEvent(t, eventTypeIncidentCreated, "conn-ch", channel)), 2)
	r.Equal([]string{dmPost},
		sendDiscord(t, fake, db, discordEvent(t, eventTypeIncidentCreated, "conn-dm", direct)))

	r.Equal(threadFollowUp(discordTestChannel, "M-1", true),
		sendDiscord(t, fake, db, discordEvent(t, eventTypeIncidentResolved, "conn-ch", channel)))
	r.Equal([]string{"PATCH /channels/" + discordTestDMChannel + "/messages/M-2", dmPost},
		sendDiscord(t, fake, db, discordEvent(t, eventTypeIncidentResolved, "conn-dm", direct)))

	// The DM's follow-up links to its own alert, the channel's to no DM.
	r.Contains(lastDiscordBody(t, fake, dmPost), "/channels/@me/"+discordTestDMChannel+"/M-2")
	r.NotContains(lastDiscordBody(t, fake, "POST /channels/T-M-1/messages"), "/channels/@me/")
}

// TestDiscordSender_IncidentOpenDuringUpgrade: the single entry of an incident
// opened before the upgrade stays with the integration that wrote it. Another
// integration never posts there: it starts its own message on the next alert,
// and has nothing to resolve before that.
func TestDiscordSender_IncidentOpenDuringUpgrade(t *testing.T) {
	t.Parallel()

	others := map[string]*models.DiscordSettings{
		"other server": {GuildID: "G-B", ChannelID: "C-B"},
		// The old message is in a channel this one may post to, but not its own.
		"other channel of the same server": {GuildID: "G-A", ChannelID: "C-A2"},
	}

	for name, other := range others {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			fake := newDiscordFake(t)
			fake.numbered = true
			fake.guilds = map[string]string{"C-A": "G-A", "C-A2": "G-A", "C-B": "G-B"}
			db, _ := discordStore(map[string]models.JSONMap{
				discord.LegacyIncidentThreadStateKey("inc-discord-1"): {
					discordKeyChannelID: "C-A", discordKeyMessageID: "M-OLD", discordKeyThreadID: "T-M-OLD",
				},
			})

			owner := &models.DiscordSettings{GuildID: "G-A", ChannelID: "C-A"}

			r.Equal(threadFollowUp("C-A", "M-OLD", true),
				sendDiscord(t, fake, db, discordEvent(t, eventTypeIncidentReopened, "conn-a", owner)))
			r.Empty(sendDiscord(t, fake, db, discordEvent(t, eventTypeIncidentResolved, "conn-b", other)))

			r.Equal([]string{
				"POST /channels/" + other.ChannelID + "/messages",
				"POST /channels/" + other.ChannelID + "/messages/M-2/threads",
			}, sendDiscord(t, fake, db, discordEvent(t, eventTypeIncidentCreated, "conn-b", other)))

			r.Equal(threadFollowUp("C-A", "M-OLD", true),
				sendDiscord(t, fake, db, discordEvent(t, eventTypeIncidentResolved, "conn-a", owner)))
			r.Equal(threadFollowUp(other.ChannelID, "M-2", true),
				sendDiscord(t, fake, db, discordEvent(t, eventTypeIncidentResolved, "conn-b", other)))
		})
	}
}

// TestDiscordSender_InstalledInAnotherServerSinceTheAlert: the old message is
// out of reach, the new channel still gets the next alert.
func TestDiscordSender_InstalledInAnotherServerSinceTheAlert(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	fake := newDiscordFake(t)
	fake.numbered = true
	db, _ := discordStore(map[string]models.JSONMap{
		discord.IncidentThreadStateKey("inc-discord-1", "conn-1"): {
			discordKeyChannelID: discordForeignChannel, discordKeyMessageID: "M-OLD", discordKeyThreadID: "T-M-OLD",
		},
	})

	r.Empty(sendDiscord(t, fake, db, discordBotPayload(t, eventTypeIncidentResolved)))
	r.Equal([]string{
		"POST /channels/" + discordTestChannel + "/messages",
		"POST /channels/" + discordTestChannel + "/messages/M-1/threads",
	}, sendDiscord(t, fake, db, discordBotPayload(t, eventTypeIncidentCreated)))
	r.Equal(threadFollowUp(discordTestChannel, "M-1", true),
		sendDiscord(t, fake, db, discordBotPayload(t, eventTypeIncidentResolved)))
}

// TestDiscordSender_ThreadStoreFailure: when the store cannot tell whether the
// alert was already posted, nothing is posted twice.
func TestDiscordSender_ThreadStoreFailure(t *testing.T) {
	t.Parallel()

	for _, failing := range []string{
		discord.IncidentThreadStateKey("inc-discord-1", "conn-1"),
		discord.LegacyIncidentThreadStateKey("inc-discord-1"),
	} {
		r := require.New(t)
		errStore := errors.New("store down") //nolint:err113 // test-only error
		fake := newDiscordFake(t)
		db := &mockDBService{
			getStateEntryFunc: func(_ context.Context, _ *string, key string) (*models.StateEntry, error) {
				if key == failing {
					return nil, errStore
				}

				return nil, nil //nolint:nilnil // "no entry" is the mock's normal answer
			},
		}

		r.ErrorIs(fake.sender().Send(t.Context(), discordJCtx(db, discordTestBotToken),
			discordBotPayload(t, eventTypeIncidentCreated)), errStore)
		r.Empty(fake.recorded())
	}
}
