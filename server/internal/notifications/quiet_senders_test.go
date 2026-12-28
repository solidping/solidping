package notifications

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// quietMachineText is what a sender carries for machines: addresses, ids,
// PagerDuty and agent fields, and the mail's HTML comments and stylesheet.
var quietMachineText = regexp.MustCompile(
	`https?://[^\s"<>|)\\]+|018e4a2b-incident|solidping://\S+|"[a-zA-Z_]*[iI]ncident[a-zA-Z_.]*"|incident\.[a-z]+|` +
		`incident_[a-z_]+|incident-018e4a2b-incident|<style[\s\S]*?</style>|<!--[\s\S]*?-->`)

// The messages of a quiet incident (spec 2026-12-27-01) do not call it an
// incident, give no number and offer nothing to acknowledge.
func TestSendersRenderAQuietIncidentWithoutTheIncident(t *testing.T) {
	t.Parallel()

	for name, render := range degradedTestSenders() {
		for _, event := range []string{
			eventTypeIncidentCreated, eventTypeIncidentResolved, eventTypeIncidentReopened,
		} {
			for _, reason := range []string{"", models.ResolutionTypeCheckDeleted} {
				if reason != "" && event != eventTypeIncidentResolved {
					continue
				}

				t.Run(name+"/"+event+"/"+reason, func(t *testing.T) {
					t.Parallel()

					if name == "a2a" || (name == "msteamsbot_followup" || name == "discord_resolved_update") &&
						event != eventTypeIncidentResolved {
						t.Skip("no text for this event, or a structured message")
					}

					payload := degradedTestPayload(event, false)
					payload.Incident.Quiet = true

					if reason != "" {
						payload.Incident.ResolutionType = &reason
					}

					text := quietMachineText.ReplaceAllString(render(t, payload), "")
					require.NotEmpty(t, text)
					require.NotContains(t, strings.ToLower(text), "incident", text)
					require.NotContains(t, strings.ToLower(text), "acknowledge", text)
					require.NotContains(t, text, "#7", text)
				})
			}
		}
	}
}
