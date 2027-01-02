package statussubscribers

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/fclairamb/solidping/server/internal/config"
)

// MailKind identifies which subscriber message to render.
type MailKind string

const (
	// MailKindConfirm is the double opt-in confirmation request.
	MailKindConfirm MailKind = "confirm"
	// MailKindIncidentOpened is the first update for a new incident.
	MailKindIncidentOpened MailKind = "incident-opened"
	// MailKindUpdate is a follow-up update on an ongoing incident/page.
	MailKindUpdate MailKind = "update"
	// MailKindResolved announces an incident has been resolved.
	MailKindResolved MailKind = "resolved"
	// MailKindMaintenance announces a published maintenance window.
	MailKindMaintenance MailKind = "maintenance"
)

// MailData carries the fields needed to render a subscriber message.
type MailData struct {
	PageName     string
	Title        string
	BodyMarkdown string
	// ConfirmURL is set only for the confirm message.
	ConfirmURL string
	// UnsubscribeURL is set on every non-confirm message.
	UnsubscribeURL string
	// LinkURL is an optional "more info" link from the status update.
	LinkURL string
	// PageURL is the public address of the status page, "" when it has none.
	PageURL string
}

// statusPageURL builds the address of a status page on this instance, "" when
// either slug is missing.
func statusPageURL(baseURL, orgSlug, pageSlug string) string {
	if orgSlug == "" || pageSlug == "" {
		return ""
	}

	return fmt.Sprintf("%s%s/%s/%s", strings.TrimRight(baseURL, "/"), config.StatusBasePath, orgSlug, pageSlug)
}

// confirmURL builds the public confirm link from the base URL and token.
func confirmURL(baseURL, token string) string {
	return fmt.Sprintf("%s/api/v1/public/status-subscribers/confirm?token=%s",
		strings.TrimRight(baseURL, "/"), url.QueryEscape(token))
}

// manageURL builds the address of the page where a subscriber changes the
// components they follow, "" when the status page has no public address.
func manageURL(pageURL, token string) string {
	if pageURL == "" {
		return ""
	}

	return strings.TrimRight(pageURL, "/") + "/subscription?token=" + url.QueryEscape(token)
}

// unsubscribeURL builds the one-click unsubscribe link.
func unsubscribeURL(baseURL, token string) string {
	return fmt.Sprintf("%s/api/v1/public/status-subscribers/unsubscribe?token=%s",
		strings.TrimRight(baseURL, "/"), url.QueryEscape(token))
}
