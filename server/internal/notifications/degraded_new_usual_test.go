package notifications

import (
	"context"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/app/services"
	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/i18n"
	"github.com/fclairamb/solidping/server/internal/jobs/jobdef"
	"github.com/fclairamb/solidping/server/internal/signingkeys"
)

const newUsualTitle = "acme api has a new usual response time: 1.4 s (was 320 ms)"

// newUsualPayload is a degraded incident that closed because the slow response
// time became the usual one (spec 2026-12-26-04).
func newUsualPayload() *Payload {
	payload := degradedResolvedPayload(false)
	payload.Incident.Details = models.JSONMap{
		"degraded_slow_auto":    true,
		"degraded_usual_ms":     float64(320),
		"degraded_old_usual_ms": float64(320),
		"degraded_new_usual_ms": float64(1440),
	}

	return payload
}

// TestNoSenderCallsANewUsualSteadyAgain goes through every sender, with the
// ordinary resolution as its positive control.
func TestNoSenderCallsANewUsualSteadyAgain(t *testing.T) {
	t.Parallel()

	for name, render := range degradedTestSenders() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := require.New(t)

			payload := degradedTestPayload(eventTypeIncidentResolved, true)
			r.NotContains(render(t, payload), "new usual")

			payload = degradedTestPayload(eventTypeIncidentResolved, true)
			for key, value := range newUsualPayload().Incident.Details {
				payload.Incident.Details[key] = value
			}

			text := render(t, payload)
			r.NotContains(text, "steady again")
			r.NotContains(text, "STEADY AGAIN")

			// PagerDuty's resolve carries no text, and the A2A message is a
			// status for a machine: neither claims anything about recovery.
			if name == "pagerduty" || name == "a2a" {
				return
			}

			r.Contains(text, "1.4 s", "the message gives the new usual response time")
			r.Contains(text, "320 ms", "and the one it replaces")
		})
	}
}

func TestNewUsualWording(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	incident := newUsualPayload().Incident
	r.Equal(newUsualTitle, degradedResolvedTitle(incident, "acme api"))
	r.Equal(degradedNewUsualTag, resolvedTag(incident))
	r.Equal(newUsualTitle, slackResolvedHeadline(incident, "acme api"))
	r.Contains(messageText(flatten(t, &SlackSender{}, newUsualPayload())),
		"has a new usual response time: 1.4 s (was 320 ms)")
	r.Equal("⚪ "+newUsualTitle+".", (&MSTeamsBotSender{}).followUpText(newUsualPayload()))
	r.Contains((&GoogleChatSender{}).resolvedSubtitle(newUsualPayload()), "now 1.4 s (was 320 ms)")

	// Turning detection off says so, whatever else the incident carries.
	incident.Details["degraded_turned_off"] = true
	r.False(DegradedInfoFor(incident).HasNewUsual())
	r.False((*DegradedInfo)(nil).HasNewUsual())
}

func TestEmailNewUsual(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	sender := &fakeEmailSender{}
	jctx := &jobdef.JobContext{
		Services: &services.Registry{EmailSender: sender, EmailFormatter: newTestFormatter(t)},
		AppConfig: &config.Config{
			Auth:   config.AuthConfig{LinkKeys: signingkeys.Static([]byte("test-secret"))},
			Server: config.ServerConfig{BaseURL: "https://solidping.example"},
		},
		Logger: slog.Default(),
	}

	r.NoError((&EmailSender{}).Send(context.Background(), jctx, newUsualPayload()))
	r.Len(sender.sent, 1)

	msg := sender.sent[0]
	r.Contains(msg.Subject, "⚪ "+newUsualTitle)

	for _, body := range []string{msg.HTML, msg.Text} {
		r.Contains(body, newUsualTitle)
		r.Contains(body, "The usual response time is now 1.4 s (was 320 ms)")
		r.NotContains(body, "steady again")
		r.NotContains(body, "{{")
		r.NotContains(body, "&lt;")
	}
}

func TestSlowAutoReason(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	info := &DegradedInfo{
		SlowFired: true, SlowAuto: true, SlowCount: 3, SlowSlots: 6, SlowThreshold: 3, SlowWindow: 6, UsualMs: 320,
	}
	reason := "3 of the last 6 probes were much slower than usual (usually 320 ms)"

	r.Equal("acme is degraded: "+reason, info.Headline("acme"))
	r.Equal(reason+" (rule: 3 of 6 probes)", info.slowLineIn(i18n.English))
	r.Equal("Slow: "+reason+" (rule: 3 of 6 probes)", info.SummaryLines()[0])

	french := i18n.New("fr", "")
	info.UsualMs = 1440
	r.Contains(info.reasonIn(french), "1,4 s")
	r.Equal("320 мс", responseTimeIn(i18n.New("ru", ""), 320))
	r.Equal("1.0 s", responseTimeIn(i18n.English, 1000))
}
