package discord

import (
	"context"
	"log/slog"

	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

// LookupThreadIncident resolves a Discord thread back to the incident whose
// notification opened it, using the reverse mapping the sender writes.
//
// `found` is false — with no error — for a thread we do not track, which is the
// common case: most threads in a guild have nothing to do with SolidPing.
func LookupThreadIncident(
	ctx context.Context, dbService db.Service, guildID, threadID string,
) (TrackedThread, bool) {
	if guildID == "" || threadID == "" {
		return TrackedThread{}, false
	}

	entry, err := dbService.GetStateEntry(ctx, nil, ReverseThreadStateKey(guildID, threadID))
	if err != nil {
		slog.WarnContext(ctx, "Failed to look up Discord thread mapping",
			"guild_id", guildID, "thread_id", threadID, "error", err)

		return TrackedThread{}, false
	}

	if entry == nil || entry.Value == nil {
		return TrackedThread{}, false
	}

	var thread TrackedThread

	thread.IncidentUID, _ = (*entry.Value)[ThreadIncidentUIDKey].(string)
	thread.OrganizationUID, _ = (*entry.Value)[ThreadOrgUIDKey].(string)
	thread.ConnectionUID, _ = (*entry.Value)[ThreadConnectionUIDKey].(string)

	if thread.IncidentUID == "" || thread.OrganizationUID == "" {
		return TrackedThread{}, false
	}

	return thread, true
}

// TrackedThread is what a Discord thread opened by the sender belongs to.
type TrackedThread struct {
	IncidentUID     string
	OrganizationUID string
	// ConnectionUID is the integration that opened the thread, "" for a thread
	// opened before messages were stored per integration.
	ConnectionUID string
}

// Keys inside the forward incident→message/thread state entry the notification
// sender writes when it posts an incident alert.
const (
	IncidentStateKeyConnectionUID = "connection_uid"
	IncidentStateKeyChannelID     = "channel_id"
	IncidentStateKeyMessageID     = "message_id"
	IncidentStateKeyThreadID      = "thread_id"
)

// IncidentMessage is the alert an integration posted for an incident, and the
// thread it opened.
type IncidentMessage struct {
	// ConnectionUID is "" on an entry written before messages were stored per
	// integration.
	ConnectionUID string
	ChannelID     string
	MessageID     string
	ThreadID      string
}

// DecodeIncidentMessage reads a forward state entry. It reports false when the
// entry names no message.
func DecodeIncidentMessage(entry *models.StateEntry) (IncidentMessage, bool) {
	var msg IncidentMessage

	if entry == nil || entry.Value == nil {
		return msg, false
	}

	msg.ConnectionUID, _ = (*entry.Value)[IncidentStateKeyConnectionUID].(string)
	msg.ChannelID, _ = (*entry.Value)[IncidentStateKeyChannelID].(string)
	msg.MessageID, _ = (*entry.Value)[IncidentStateKeyMessageID].(string)
	msg.ThreadID, _ = (*entry.Value)[IncidentStateKeyThreadID].(string)

	return msg, msg.ChannelID != "" && msg.MessageID != ""
}

// incidentStatePrefix starts every forward entry of an incident.
func incidentStatePrefix(incidentUID string) string {
	return "incidents/" + incidentUID + "/discord/"
}

// IncidentThreadStateKey is the forward incident→message/thread state entry
// key of one integration. An incident can alert several Discord servers, or a
// channel and a DM, and each has its own message and thread.
//
// It is written by the notification sender when it posts the alert, and read
// by every consumer that needs to reach the conversation later: follow-up
// replies, and the acknowledgment notice a button press posts.
func IncidentThreadStateKey(incidentUID, connectionUID string) string {
	return incidentStatePrefix(incidentUID) + connectionUID + "/thread"
}

// LegacyIncidentThreadStateKey is the key used when an incident had a single
// entry shared by all its Discord integrations. It is only read, for the
// incidents that were open during the upgrade.
func LegacyIncidentThreadStateKey(incidentUID string) string {
	return incidentStatePrefix(incidentUID) + "thread"
}

// findPressedMessage returns the alert whose conversation holds the message a
// button was pressed on: the alert itself, or a reminder, which is posted in
// the alert's thread, or in its channel when it has no thread.
func findPressedMessage(
	ctx context.Context, dbService db.Service, orgUID, incidentUID, channelID, messageID string,
) IncidentMessage {
	entries, err := dbService.ListStateEntries(ctx, &orgUID, incidentStatePrefix(incidentUID))
	if err != nil {
		slog.WarnContext(ctx, "Failed to look up the Discord messages of an incident",
			"incident_uid", incidentUID, "error", err)

		return IncidentMessage{}
	}

	var sameChannel IncidentMessage

	for _, entry := range entries {
		msg, ok := DecodeIncidentMessage(entry)
		if !ok {
			continue
		}

		if (msg.ChannelID == channelID && msg.MessageID == messageID) ||
			(msg.ThreadID != "" && msg.ThreadID == channelID) {
			return msg
		}

		if msg.ThreadID == "" && msg.ChannelID == channelID {
			sameChannel = msg
		}
	}

	return sameChannel
}
