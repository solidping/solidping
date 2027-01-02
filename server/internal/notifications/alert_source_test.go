package notifications

import (
	"context"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/app/services"
	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/jobs/jobdef"
	"github.com/fclairamb/solidping/server/internal/signingkeys"
)

// An incident closed because its alert source was deleted or disabled (spec
// 2027-01-02-02) says so, and never that the problem ended.

func sourceRemovedPayload() *Payload {
	payload := checkDeletedPayload(false)
	removed := models.ResolutionTypeSourceRemoved
	payload.Incident.ResolutionType = &removed

	return payload
}

func TestSourceRemovedWordingPerSender(t *testing.T) {
	t.Parallel()

	renderers := resolvedRenderers()
	renderers["msteams bot"] = func(_ *testing.T, p *Payload) string {
		title, _ := (&MSTeamsBotSender{}).titleAndColor(p, "acme api")

		return title
	}
	renderers["sms"] = func(_ *testing.T, p *Payload) string { return (&TwilioSender{}).buildBody(nil, p, nil) }

	for name, render := range renderers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			removed := render(t, sourceRemovedPayload())
			require.Regexp(t, `(?i)alert source|source removed`, removed)
			require.NotContains(t, removed, "RECOVERED")
			require.NotContains(t, removed, "back up")
			require.NotRegexp(t, `(?i)check was|check is`, removed)

			require.NotRegexp(t, `(?i)alert source|source removed`, render(t, checkDeletedPayload(false)))
		})
	}
}

func TestSourceRemovedHelpers(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	r.False(ResolvedBySourceRemoval(nil))
	r.False(ResolvedBySourceRemoval(&models.Incident{}))

	incident := sourceRemovedPayload().Incident
	r.True(ResolvedBySourceRemoval(incident))
	r.False(ResolvedByCheckDeletion(incident))
	r.Equal(sourceRemovedTag, resolvedTag(incident))
	r.Equal(sourceRemovedSentence, closedSentence(incident))
}

func TestEmailSourceRemovedWording(t *testing.T) {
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

	r.NoError((&EmailSender{}).Send(context.Background(), jctx, sourceRemovedPayload()))
	r.Len(sender.sent, 1)

	msg := sender.sent[0]
	r.Contains(msg.Subject, "acme api")
	r.NotContains(msg.Subject, "back up")
	r.Contains(msg.HTML, "alert source")
	r.Contains(msg.Text, "alert source")
	r.NotContains(msg.Text, "recovered")
	r.NotContains(msg.HTML, "incident.")
	r.NotContains(msg.HTML, "{{")
}

func TestWebhookCarriesAlertSource(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	payload := sourceRemovedPayload()
	payload.AlertSource = &AlertSource{UID: "src-1", Slug: "prometheus-prod", Name: "Prometheus prod"}

	body := mustJSON(t, (&WebhookSender{}).buildPayload(payload))
	r.Contains(body, `"resolutionType":"source_removed"`)
	r.Contains(body, `"alertSource":{"uid":"src-1","slug":"prometheus-prod","name":"Prometheus prod"}`)
}
