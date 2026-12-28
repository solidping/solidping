package notifications

import (
	"strings"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/integrations/discord"
	"github.com/fclairamb/solidping/server/internal/integrations/slack"
)

// Wording of a quiet incident (spec 2026-12-27-01): the check alerts without a
// listed incident, so its messages speak of a failure and a recovery. They
// carry no incident number, no "incident" and nothing to acknowledge: there is
// no escalation to stop.

func isQuietIncident(incident *models.Incident) bool {
	return incident != nil && incident.Quiet
}

// hasIncidentRef reports whether a message names the incident by its number.
func hasIncidentRef(incident *models.Incident) bool {
	return incident != nil && incident.Number > 0 && !incident.Quiet
}

// offersAck reports whether the message for this event lets its reader
// acknowledge the incident.
func offersAck(payload *Payload) bool {
	return canAckEvent(payload.EventType) && !isQuietIncident(payload.Incident)
}

// incidentLinkLabel is the text of a link to the incident page. "View incident"
// becomes "View details" for a quiet incident.
func incidentLinkLabel(incident *models.Incident, label string) string {
	if !isQuietIncident(incident) {
		return label
	}

	return strings.NewReplacer("incident", "details", "Incident", "Details").Replace(label)
}

// closedConsequence ends a "was deleted" or "was disabled" sentence.
func closedConsequence(incident *models.Incident) string {
	if isQuietIncident(incident) {
		return ""
	}

	return ", incident closed"
}

// discordAckRow is the action row of an alert, empty (which also clears the
// buttons of an edited message) for a quiet incident.
func discordAckRow(incident *models.Incident) []discord.Component {
	if isQuietIncident(incident) {
		return []discord.Component{}
	}

	return []discord.Component{discord.IncidentActionRow(incident.UID)}
}

// quietSlackBlocks removes the acknowledge prompt and the buttons of a quiet
// incident's card.
func quietSlackBlocks(incident *models.Incident, blocks []slack.Block) []slack.Block {
	if !isQuietIncident(incident) {
		return blocks
	}

	return stripWebhookBlocks(blocks)
}

// slackStartedText is the last line of an alert card.
func slackStartedText(incident *models.Incident) string {
	if isQuietIncident(incident) {
		return "Started " + formatTimestamp(incident.StartedAt)
	}

	return "Incident started " + formatTimestamp(incident.StartedAt)
}
