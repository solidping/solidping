package statussubscribers

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/fclairamb/solidping/server/internal/crypto/credentials"
	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/egress"
	"github.com/fclairamb/solidping/server/internal/email"
	"github.com/fclairamb/solidping/server/internal/entitlements"
	"github.com/fclairamb/solidping/server/internal/handlers/statuspageassets"
	"github.com/fclairamb/solidping/server/internal/handlers/statusupdates"
	"github.com/fclairamb/solidping/server/internal/httpclientpool"
	"github.com/fclairamb/solidping/server/internal/i18n"
	"github.com/fclairamb/solidping/server/internal/i18n/recipient"
	"github.com/fclairamb/solidping/server/internal/incidentlinks"
	"github.com/fclairamb/solidping/server/internal/signingkeys"
	"github.com/fclairamb/solidping/server/internal/statuspagelock"
)

// Compile-time assertion that *Notifier satisfies the statusupdates fan-out hook.
var _ statusupdates.SubscriberNotifier = (*Notifier)(nil)

// UpdateEventFor builds a *statusupdates.SubscriberUpdateEvent. Exposed
// primarily for tests that drive NotifyStatusUpdate directly.
func UpdateEventFor(
	statusPageUID string,
	incidentUID *string,
	kind, title, body string,
	linkURL *string,
	pageName string,
	incidentUpdateCount int,
) *statusupdates.SubscriberUpdateEvent {
	return &statusupdates.SubscriberUpdateEvent{
		StatusPageUID:       statusPageUID,
		IncidentUID:         incidentUID,
		Kind:                kind,
		Title:               title,
		BodyMarkdown:        body,
		LinkURL:             linkURL,
		PageName:            pageName,
		IncidentUpdateCount: incidentUpdateCount,
	}
}

// NotifyStatusUpdate adapts the statusupdates.SubscriberUpdateEvent to this
// package's UpdateEvent and performs the fan-out. This method lets *Notifier
// satisfy statusupdates.SubscriberNotifier directly.
func (n *Notifier) NotifyStatusUpdate(ctx context.Context, event *statusupdates.SubscriberUpdateEvent) {
	n.notify(ctx, &UpdateEvent{
		StatusPageUID:       event.StatusPageUID,
		IncidentUID:         event.IncidentUID,
		Kind:                event.Kind,
		Title:               event.Title,
		BodyMarkdown:        event.BodyMarkdown,
		LinkURL:             event.LinkURL,
		PageName:            event.PageName,
		IncidentUpdateCount: event.IncidentUpdateCount,
		PageLogoURL:         event.PageLogoURL,
		PageHideBranding:    event.PageHideBranding,
		ComponentChanges:    event.ComponentChanges,
		Components:          event.Components,
		ComponentUIDs:       event.ComponentUIDs,
	})
}

// UpdateEvent describes a freshly-published status update for subscriber fan-out.
// It is intentionally decoupled from the statusupdates response type so the
// statusupdates package depends on this small interface, not the reverse.
type UpdateEvent struct {
	StatusPageUID string
	IncidentUID   *string
	Kind          string
	Title         string
	BodyMarkdown  string
	LinkURL       *string
	// PageURL is the public address of the status page. The fan-out fills it
	// (statusPageLink) so no producer can forget it. Empty when the page has no
	// address a visitor can open.
	PageURL  string
	PageName string
	// IncidentUpdateCount is the number of updates already published for the
	// incident (excluding this one). Zero means this is the first update for
	// the incident, which maps to the incident-opened template.
	IncidentUpdateCount int
	// PageLogoURL / PageHideBranding are the status page's own branding. They
	// are the page's, never the organization's: a subscriber opted into a
	// status page, so org branding must not leak into their mail.
	//
	// PageHideBranding is the page's stored opt-in. notify resolves it against
	// the organization's `whiteLabel` entitlement before any mail is rendered.
	PageLogoURL      *string
	PageHideBranding bool
	// ComponentChanges are the component impact changes the update made, and
	// Components the incident's current ones (first mail only), spec
	// 2026-12-03-03.
	ComponentChanges []statusupdates.ComponentChange
	Components       []statusupdates.ComponentChange
	// ComponentUIDs are the components the message is about, see
	// statusupdates.SubscriberUpdateEvent. Empty: everyone receives it.
	ComponentUIDs []string
	// followed counts the components of the page a subscriber follows. The
	// fan-out fills it; nil leaves the count out of the mail.
	followed func(sub *models.StatusPageSubscriber) int
}

// Notifier fans a published status update out to confirmed subscribers, on
// whichever channel each one registered: email, an HMAC-signed webhook, or a
// Slack incoming webhook.
type Notifier struct {
	db        db.Service
	sender    email.Sender
	formatter email.Formatter
	baseURL   string
	logger    *slog.Logger
	// creds opens the encrypted delivery endpoints. nil is legal (self-hosted
	// with no master key); plaintext envelopes still open.
	creds credentials.Service
	// guard is the process's egress policy for outbound notification
	// deliveries. Every endpoint URL is checked against it right before a
	// delivery, and the default client dials through it, so a redirect or a
	// DNS change cannot steer a delivery into the server's own network. nil
	// means "no policy" (allow everything).
	guard *egress.Guard
	// httpClient delivers webhook/slack payloads. Injectable so tests can
	// point it at an httptest server.
	httpClient *http.Client
	// keys signs the unsubscribe link token of every mail (purpose "spsub")
	// with the signing key ring, the same keys the subscribers service verifies
	// with. Every mail carries a fresh token, valid for
	// incidentlinks.StatusSubscriberTokenTTL.
	keys signingkeys.Source
	// ent decides whether a page that opted out of SolidPing's branding may
	// (the `whiteLabel` entitlement). nil keeps the branding.
	ent *entitlements.Service
}

// NewNotifier builds a subscriber fan-out notifier.
//
// guard is a required parameter, not a setter, so no construction site can
// forget the egress policy: a subscriber endpoint is a customer-supplied URL,
// and an unguarded client following a redirect into 169.254.169.254 or a 10.x
// service is a plain SSRF.
//
// ent is required for the same reason: a notifier built without it would put
// SolidPing's branding back in the mails of a paying organization. nil is legal
// and does exactly that.
func NewNotifier(
	dbService db.Service, sender email.Sender, formatter email.Formatter, baseURL string,
	logger *slog.Logger, creds credentials.Service, guard *egress.Guard, keys signingkeys.Source,
	ent *entitlements.Service,
) *Notifier {
	if logger == nil {
		logger = slog.Default()
	}

	return &Notifier{
		db: dbService, sender: sender, formatter: formatter, baseURL: baseURL,
		logger: logger, creds: creds, guard: guard, keys: keys, ent: ent,
		httpClient: httpclientpool.NewGuardedClient(deliveryTimeout, guard),
	}
}

// SetHTTPClient overrides the delivery client. Test seam only.
func (n *Notifier) SetHTTPClient(client *http.Client) {
	if client != nil {
		n.httpClient = client
	}
}

// notify sends one mail wave for the update to all confirmed page-scoped
// subscribers plus incident-scoped subscribers matching the incident. Errors
// are logged, never returned — fan-out must never fail the originating status
// update. Safe to call from a goroutine.
func (n *Notifier) notify(ctx context.Context, event *UpdateEvent) {
	if n == nil {
		return
	}

	subs, err := n.db.ListConfirmedSubscribers(ctx, event.StatusPageUID, event.IncidentUID)
	if err != nil {
		n.logger.ErrorContext(ctx, "status subscriber fan-out: failed to list subscribers",
			"statusPageUid", event.StatusPageUID, "error", err)

		return
	}

	subs = recipientsOf(subs, event.ComponentUIDs)
	if len(subs) == 0 {
		return
	}

	// Every subscriber of a wave is on the same page, so in the same
	// organization. The producers send the raw opt-in; this is the one place
	// that checks the plan includes it.
	event.PageHideBranding = event.PageHideBranding && n.ent.WhiteLabelAllowed(ctx, subs[0].OrganizationUID)

	kind := mailKindForUpdate(event)
	localeOf := subscriberLocales(ctx, n.db)

	// One lookup per wave: every subscriber passed is on the same page.
	event.PageURL = n.statusPageLink(ctx, subs[0].OrganizationUID, event.StatusPageUID)
	event.followed = n.followedCounter(ctx, event.StatusPageUID)

	for _, sub := range subs {
		// A subscriber the circuit breaker disabled is skipped but NOT deleted:
		// the row is the operator's only record that the endpoint broke.
		if sub.DisabledAt != nil {
			continue
		}

		switch sub.Channel {
		case models.SubscriberChannelWebhook, models.SubscriberChannelSlack:
			n.deliverEndpoint(ctx, sub, event)
		case models.SubscriberChannelEmail:
			// An instance with no mailer configured still delivers webhooks;
			// only the email leg is skipped.
			if n.sender == nil || n.formatter == nil {
				continue
			}

			n.sendOne(ctx, sub, event, kind, localeOf(sub))
		default:
			// An unknown channel is a row written by a NEWER version of the
			// server than this process. Skipping is right; silence is not.
			n.logger.WarnContext(ctx, "status subscriber fan-out: unknown channel, skipping",
				"subscriberUid", sub.UID, "channel", string(sub.Channel))
		}
	}
}

// statusPageLink returns the public address of a status page: its own domain
// once verified, else its /s/{org}/{page} path on this instance.
//
// It returns "" for a page visitors cannot open (private or disabled) and when
// the page cannot be read: the message then goes out without the link, which
// beats a link that answers 404, and beats no message.
func (n *Notifier) statusPageLink(ctx context.Context, orgUID, statusPageUID string) string {
	page, err := n.db.GetStatusPage(ctx, orgUID, statusPageUID)
	if err != nil {
		n.logger.WarnContext(ctx, "status subscriber fan-out: page lookup failed, sending without its link",
			"statusPageUid", statusPageUID, "error", err)

		return ""
	}

	if !statuspagelock.Visible(page) {
		return ""
	}

	if page.CustomDomain != nil && *page.CustomDomain != "" && page.CustomDomainVerifiedAt != nil {
		return "https://" + *page.CustomDomain + "/"
	}

	org, err := n.db.GetOrganization(ctx, orgUID)
	if err != nil {
		n.logger.WarnContext(ctx, "status subscriber fan-out: organization lookup failed, sending without the page link",
			"statusPageUid", statusPageUID, "error", err)

		return ""
	}

	return statusPageURL(n.baseURL, org.Slug, page.Slug)
}

// subscriberLocales returns the language each subscriber of one status page
// reads their mail in (spec 2026-10-21-01, decision 6): their own account's
// preferences when the address has one, else the page's language, else
// English. UTC unless the account sets a zone: a status page has none. The
// page is read once, on the first call, so every subscriber passed must be on
// the same page (a fan-out wave is); the resolver caches each address.
func subscriberLocales(ctx context.Context, dbService db.Service) func(*models.StatusPageSubscriber) i18n.Locale {
	var (
		resolver *recipient.Resolver
		hint     recipient.Hint
	)

	return func(sub *models.StatusPageSubscriber) i18n.Locale {
		if resolver == nil {
			resolver = recipient.NewResolver(dbService)
			hint = recipient.Hint{Locale: pageLanguage(ctx, dbService, sub.OrganizationUID, sub.StatusPageUID)}
		}

		return resolver.ForAddress(ctx, "", sub.EmailAddress(), hint)
	}
}

// pageLanguage is the language column of a status page, "" when it is unset or
// the page cannot be read (the reader then gets English).
func pageLanguage(ctx context.Context, dbService db.Service, orgUID, statusPageUID string) string {
	if dbService == nil {
		return ""
	}

	page, err := dbService.GetStatusPage(ctx, orgUID, statusPageUID)
	if err != nil || page == nil || page.Language == nil {
		if err != nil {
			slog.DebugContext(ctx, "status subscriber locale: page lookup failed",
				"statusPageUid", statusPageUID, "error", err)
		}

		return ""
	}

	return *page.Language
}

// LabelIn is the banner of an update message (its eyebrow, and the start of
// its preheader), in the reader's language. In English it is label(), word
// for word, for every kind but the confirm mail, which shows no banner.
func (k MailKind) LabelIn(loc i18n.Locale) string {
	switch k {
	case MailKindIncidentOpened:
		return loc.T("subscriber.update.kind.incidentOpened")
	case MailKindResolved:
		return loc.T("subscriber.update.kind.resolved")
	case MailKindMaintenance:
		return loc.T("subscriber.update.kind.maintenance")
	case MailKindConfirm, MailKindUpdate:
		return loc.T("subscriber.update.kind.update")
	default:
		return loc.T("subscriber.update.kind.update")
	}
}

// sendOne renders and sends a single subscriber EMAIL message, in loc. Emails are PII, so the
// recipient address is never logged in clear — only the subscriber UID.
func (n *Notifier) sendOne(
	ctx context.Context, sub *models.StatusPageSubscriber, event *UpdateEvent, kind MailKind, loc i18n.Locale,
) {
	// The unsubscribe token is minted here, from the page + subscriber UIDs,
	// NEVER read off the row: that column stores a hash. Every mail carries a
	// fresh token, so an active subscriber always holds a valid link.
	token, err := incidentlinks.SignStatusSubscriberLink(ctx, n.keys, sub.StatusPageUID, sub.UID,
		time.Now().Add(incidentlinks.StatusSubscriberTokenTTL))
	if err != nil {
		n.logger.ErrorContext(ctx, "status subscriber fan-out: cannot sign the unsubscribe link",
			"subscriberUid", sub.UID, "statusPageUid", event.StatusPageUID, "error", err)

		return
	}

	data := &MailData{
		PageName:       event.PageName,
		Title:          event.Title,
		BodyMarkdown:   event.BodyMarkdown,
		UnsubscribeURL: unsubscribeURL(n.baseURL, token),
		PageURL:        event.PageURL,
	}

	if event.LinkURL != nil {
		data.LinkURL = *event.LinkURL
	}

	viewModel := map[string]any{
		"Label":                    kind.LabelIn(loc),
		"Title":                    data.Title,
		"BodyMarkdown":             data.BodyMarkdown,
		"LinkURL":                  data.LinkURL,
		"PageURL":                  data.PageURL,
		"PageName":                 data.PageName,
		"SubscriberUnsubscribeURL": data.UnsubscribeURL,
		"ComponentLines":           componentLines(loc, event),
	}
	setSubscriptionLinks(viewModel, sub, event, token)

	// STATUS PAGE branding, and it honors hide_branding: no OrgName is set
	// here on purpose, so neither the org's logo nor the "<org> — sent by
	// SolidPing" footer line can reach a subscriber.
	email.ApplyStatusPageBranding(viewModel, event.PageName, event.PageLogoURL, event.PageHideBranding)

	subject, htmlBody, textBody, err := n.formatter.Format(
		"status-subscriber-update.html", loc, viewModel)
	if err != nil {
		n.logger.ErrorContext(ctx, "status subscriber fan-out: failed to format mail",
			"subscriberUid", sub.UID, "statusPageUid", event.StatusPageUID, "error", err)

		return
	}

	msg := &email.Message{
		Recipients:       email.Recipients{To: []string{sub.EmailAddress()}},
		Subject:          subject,
		HTML:             htmlBody,
		Text:             textBody,
		SupportReplyable: email.SupportReplyable("status-subscriber-update.html"),
		Locale:           loc.Lang(),
		Timezone:         loc.Timezone(),
	}

	if _, err := n.sender.Send(ctx, msg); err != nil {
		n.logger.ErrorContext(ctx, "status subscriber fan-out: failed to send mail",
			"subscriberUid", sub.UID, "statusPageUid", event.StatusPageUID, "error", err)
	}
}

// componentLines renders the update's component impacts in the reader's
// language: its changes ("API: Major outage → Degraded performance"), else
// the incident's current components on the first mail. Nil when there are
// none, which leaves the mail exactly as before.
func componentLines(loc i18n.Locale, event *UpdateEvent) []string {
	impact := func(level string) string {
		return loc.T("subscriber.update.impact." + level)
	}

	if len(event.ComponentChanges) > 0 {
		lines := make([]string, 0, len(event.ComponentChanges))
		for idx := range event.ComponentChanges {
			change := &event.ComponentChanges[idx]
			lines = append(lines, loc.T("subscriber.update.componentChange",
				"name", change.Name, "from", impact(change.From), "to", impact(change.To)))
		}

		return lines
	}

	if len(event.Components) == 0 {
		return nil
	}

	lines := make([]string, 0, len(event.Components))
	for idx := range event.Components {
		component := &event.Components[idx]
		lines = append(lines, loc.T("subscriber.update.componentImpact",
			"name", component.Name, "impact", impact(component.To)))
	}

	return lines
}

// mailKindForUpdate maps a status update to a subscriber message kind.
func mailKindForUpdate(event *UpdateEvent) MailKind {
	if event.Kind == statusupdates.SubscriberKindMaintenanceWindow {
		return MailKindMaintenance
	}

	if event.Kind == string(models.StatusUpdateKindResolved) {
		return MailKindResolved
	}

	if event.IncidentUID != nil && event.IncidentUpdateCount == 0 {
		return MailKindIncidentOpened
	}

	return MailKindUpdate
}

// SendFreshLink mails an email subscriber a fresh unsubscribe link, after the
// one they held expired (the landing page of an expired link offers it). The
// mail is a status-update message whose only content is the new link in its
// footer.
func (n *Notifier) SendFreshLink(ctx context.Context, sub *models.StatusPageSubscriber) error {
	return n.sendLinks(ctx, sub, "freshLink")
}

// SendManageLink mails a confirmed email subscriber the links of their
// subscription, after somebody submitted their address on the page again.
func (n *Notifier) SendManageLink(ctx context.Context, sub *models.StatusPageSubscriber) error {
	return n.sendLinks(ctx, sub, "manageLink")
}

// sendLinks sends a status-update message whose content is the links of its
// footer. text is the catalog entry (subscriber.<text>) of its title and body.
func (n *Notifier) sendLinks(ctx context.Context, sub *models.StatusPageSubscriber, text string) error {
	if n.sender == nil || n.formatter == nil {
		return ErrInvalidToken
	}

	page, err := n.db.GetStatusPage(ctx, sub.OrganizationUID, sub.StatusPageUID)
	if err != nil || page == nil {
		return ErrStatusPageNotFound
	}

	loc := subscriberLocales(ctx, n.db)(sub)

	n.sendOne(ctx, sub, &UpdateEvent{
		StatusPageUID:    page.UID,
		PageName:         page.Name,
		PageURL:          n.statusPageLink(ctx, page.OrganizationUID, page.UID),
		Title:            loc.T("subscriber." + text + ".title"),
		BodyMarkdown:     loc.T("subscriber." + text + ".body"),
		PageLogoURL:      statuspageassets.PublicURL(page.Settings.LogoFileUID()),
		PageHideBranding: n.ent.HidesBranding(ctx, page),
		followed:         n.followedCounter(ctx, page.UID),
	}, MailKindUpdate, loc)

	return nil
}
