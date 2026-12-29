package statussubscribers_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/statussubscribers"
)

const (
	pageLink       = "https://status.example.com/s/acme/acme-status"
	viewPageLabel  = "View status page"
	moreInfoLabel  = "More information"
	operatorsLink  = "https://acme.com/postmortems/42"
	acmePageDomain = "status.acme.com"
)

// TestSubscriberMailLinksToTheStatusPage: an update nobody typed a link on,
// which is every automatic incident message, still takes the reader to the page.
func TestSubscriberMailLinksToTheStatusPage(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	s := newSubSetup(t)
	confirmedSubscriber(t, s, "reader@acme.com")

	incidentUID := "incident-1"
	mail := notifyWithLink(t, s, string(models.StatusUpdateKindInvestigating), &incidentUID, 0, nil)

	r.Contains(mail.html, `href="`+pageLink+`"`)
	r.Contains(mail.html, ">"+viewPageLabel+"</a>")
	r.Contains(mail.text, viewPageLabel+": "+pageLink)
	r.NotContains(mail.text, moreInfoLabel, "no operator link, no second line")
}

// TestSubscriberMailKeepsTheOperatorsLinkApart: the operator's link used to sit
// behind the "View status page" button, wherever it went.
func TestSubscriberMailKeepsTheOperatorsLinkApart(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	s := newSubSetup(t)
	confirmedSubscriber(t, s, "reader@acme.com")

	link := operatorsLink
	mail := notifyWithLink(t, s, string(models.StatusUpdateKindInfo), nil, 0, &link)
	r.Contains(mail.text, moreInfoLabel+": "+operatorsLink)
	r.Contains(mail.text, viewPageLabel+": "+pageLink)
	r.Contains(mail.html, `href="`+operatorsLink+`"`)
	r.Contains(mail.html, `href="`+pageLink+`"`)

	// An operator who typed the page's own address gets one link, not two.
	link = pageLink
	mail = notifyWithLink(t, s, string(models.StatusUpdateKindInfo), nil, 0, &link)
	r.Contains(mail.text, viewPageLabel+": "+pageLink)
	r.NotContains(mail.text, moreInfoLabel)
	r.NotContains(mail.html, moreInfoLabel)
}

// TestSubscriberMailLinksToTheCustomDomain: the link is the page's own domain
// once it is verified, and only then.
func TestSubscriberMailLinksToTheCustomDomain(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	s := newSubSetup(t)
	confirmedSubscriber(t, s, "reader@acme.com")

	domain, token := acmePageDomain, "token"
	setDomain := func(state string, verifiedAt *time.Time) {
		r.NoError(s.dbSvc.UpdateStatusPageCustomDomain(t.Context(), s.page.UID, &models.StatusPageCustomDomainUpdate{
			Domain: &domain, Token: &token, VerifiedAt: verifiedAt, State: state,
		}))
	}

	setDomain(models.CustomDomainStatePending, nil)
	mail := notifyWithLink(t, s, string(models.StatusUpdateKindInfo), nil, 0, nil)
	r.Contains(mail.text, viewPageLabel+": "+pageLink)
	r.NotContains(mail.text, acmePageDomain)

	now := time.Now().UTC()
	setDomain(models.CustomDomainStateActive, &now)
	mail = notifyWithLink(t, s, string(models.StatusUpdateKindInfo), nil, 0, nil)
	r.Contains(mail.text, viewPageLabel+": https://"+acmePageDomain+"/")
	r.NotContains(mail.text, pageLink)
}

// TestSubscriberMailOmitsAPageVisitorsCannotOpen: a private page answers 404, so
// its subscribers still get the update, without a dead link.
func TestSubscriberMailOmitsAPageVisitorsCannotOpen(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	s := newSubSetup(t)
	confirmedSubscriber(t, s, "reader@acme.com")

	mail := notifyWithLink(t, s, string(models.StatusUpdateKindInfo), nil, 0, nil)
	r.Contains(mail.text, pageLink, "positive control: the public page is linked")

	private := models.StatusPageVisibilityPrivate
	r.NoError(s.dbSvc.UpdateStatusPage(t.Context(), s.page.UID, &models.StatusPageUpdate{Visibility: &private}))

	mail = notifyWithLink(t, s, string(models.StatusUpdateKindInfo), nil, 0, nil)
	r.Contains(mail.text, "API outage")
	r.NotContains(mail.text, pageLink)
	r.NotContains(mail.html, viewPageLabel)
}

// TestEndpointDeliveriesLinkToTheStatusPage covers the two other channels. The
// Slack assertion is on the block shape: Slack refuses a whole message whose
// context block carries `text` instead of `elements`.
func TestEndpointDeliveriesLinkToTheStatusPage(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	s := newSubSetup(t)
	rec := newReceiver(t)
	created := endpointSubscriber(t, s, rec.server.URL+"/hook", "sec")

	deliverOnce(t, s, rec)

	got := rec.captured()
	r.Len(got, 1)

	var webhook statussubscribers.WebhookPayload
	r.NoError(json.Unmarshal(got[0].Body, &webhook))
	r.Equal(pageLink, webhook.StatusPageURL)

	sub, err := s.dbSvc.GetSubscriber(t.Context(), s.page.UID, created.UID)
	r.NoError(err)
	sub.Channel = models.SubscriberChannelSlack
	_, err = s.dbSvc.DB().NewUpdate().Model(sub).Column("channel").WherePK().Exec(t.Context())
	r.NoError(err)

	deliverOnce(t, s, rec)

	got = rec.captured()
	r.Len(got, 2)

	var slack struct {
		Blocks []map[string]any `json:"blocks"`
	}
	r.NoError(json.Unmarshal(got[1].Body, &slack))
	r.Equal(map[string]any{
		"type":     "context",
		"elements": []any{map[string]any{"type": "mrkdwn", "text": pageLink}},
	}, slack.Blocks[len(slack.Blocks)-1])
}
