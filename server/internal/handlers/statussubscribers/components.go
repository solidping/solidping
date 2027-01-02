package statussubscribers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

// Components a subscriber follows (spec 2027-01-01-07). The stored list has
// three meanings: nil is the whole page, a list is these components only, and a
// list without any live component follows nothing.

// Component choice errors.
var (
	// ErrInvalidComponents is returned for an empty list, or one naming
	// something that is not a live component of the page. It does not say
	// whether the component exists elsewhere.
	ErrInvalidComponents = errors.New("invalid components")
	// ErrComponentsPageScopeOnly is returned when an incident subscription
	// comes with a list of components.
	ErrComponentsPageScopeOnly = errors.New("components need the page scope")
	// ErrComponentsRequired is returned when an update does not say which
	// components to follow.
	ErrComponentsRequired = errors.New("componentUids is required")
	// ErrEmailChoiceIsTheirs is returned when an operator tries to change what
	// an email subscriber chose.
	ErrEmailChoiceIsTheirs = errors.New("only the subscriber can change an email subscription")
)

// UpdateComponentsRequest is the body of both updates of a subscription: the
// subscriber's own (manage link) and the operator's (webhook or Slack).
type UpdateComponentsRequest struct {
	ComponentUIDs ComponentChoice `json:"componentUids"`
}

// ComponentChoice is a `componentUids` field that must be present: null is the
// whole page, and an absent field is refused rather than read as null.
type ComponentChoice struct {
	Present bool
	UIDs    []string
}

// UnmarshalJSON records that the field is there, null included.
func (c *ComponentChoice) UnmarshalJSON(raw []byte) error {
	c.Present = true

	return json.Unmarshal(raw, &c.UIDs)
}

// receives reports whether a subscriber gets a message about components.
func receives(sub *models.StatusPageSubscriber, components []string) bool {
	if len(components) == 0 || sub.ComponentUIDs == nil || sub.Scope == models.SubscriberScopeIncident {
		return true
	}

	return slices.ContainsFunc(sub.ComponentUIDs, func(uid string) bool {
		return slices.Contains(components, uid)
	})
}

// recipientsOf keeps the subscribers that get a message about components.
func recipientsOf(subs []*models.StatusPageSubscriber, components []string) []*models.StatusPageSubscriber {
	out := make([]*models.StatusPageSubscriber, 0, len(subs))

	for _, sub := range subs {
		if receives(sub, components) {
			out = append(out, sub)
		}
	}

	return out
}

// liveComponents returns the components of a choice that are still on the page.
// The whole page stays nil, and a choice without any live component is an empty
// list: it never turns back into the whole page.
func liveComponents(chosen []string, components []*db.StatusPageComponent) []string {
	if chosen == nil {
		return nil
	}

	live := make([]string, 0, len(chosen))

	for _, component := range components {
		if slices.Contains(chosen, component.UID) {
			live = append(live, component.UID)
		}
	}

	return live
}

// followedCounter returns the count of live components a subscriber follows.
// The page is read once, for the first subscriber that chose components. When
// it cannot be read, the count falls back on the stored list.
func (n *Notifier) followedCounter(ctx context.Context, pageUID string) func(*models.StatusPageSubscriber) int {
	var (
		components []*db.StatusPageComponent
		loaded     bool
		loadErr    error
	)

	return func(sub *models.StatusPageSubscriber) int {
		if !loaded {
			loaded = true

			components, loadErr = n.db.ListStatusPageComponents(ctx, pageUID)
			if loadErr != nil {
				n.logger.WarnContext(ctx, "status subscriber fan-out: components lookup failed",
					"statusPageUid", pageUID, "error", loadErr)
			}
		}

		if loadErr != nil {
			return len(sub.ComponentUIDs)
		}

		return len(liveComponents(sub.ComponentUIDs, components))
	}
}

// setSubscriptionLinks adds the manage link and the number of components
// followed to the footer of an update mail. An incident subscription follows no
// component, so it has neither.
func setSubscriptionLinks(
	viewModel map[string]any, sub *models.StatusPageSubscriber, event *UpdateEvent, token string,
) {
	if sub.Scope != models.SubscriberScopePage {
		return
	}

	viewModel["ManageURL"] = manageURL(event.PageURL, token)

	if sub.ComponentUIDs != nil && event.followed != nil {
		viewModel["ChoosesComponents"] = true
		viewModel["FollowedCount"] = event.followed(sub)
	}
}

// resolveComponents validates a choice against the page and returns it without
// duplicates, with the names of its components in the order of the page.
func (s *Service) resolveComponents(
	ctx context.Context, pageUID string, scope models.SubscriberScope, chosen []string,
) ([]string, []string, error) {
	if chosen == nil {
		return nil, nil, nil
	}

	if scope != models.SubscriberScopePage {
		return nil, nil, ErrComponentsPageScopeOnly
	}

	components, err := s.db.ListStatusPageComponents(ctx, pageUID)
	if err != nil {
		return nil, nil, err
	}

	live := db.StatusPageComponentUIDs(components)
	for _, uid := range chosen {
		if !slices.Contains(live, uid) {
			return nil, nil, ErrInvalidComponents
		}
	}

	followed := liveComponents(chosen, components)
	if len(followed) == 0 {
		return nil, nil, ErrInvalidComponents
	}

	names := make([]string, 0, len(followed))

	for _, component := range components {
		if component.Name != "" && slices.Contains(followed, component.UID) {
			names = append(names, component.Name)
		}
	}

	return followed, names, nil
}

// ManagedSubscription is what the holder of a manage link sees. It carries no
// component name, so it says nothing about a password-protected page.
type ManagedSubscription struct {
	// Email is masked: the mail the link came from may have been forwarded.
	Email         string `json:"email"`
	StatusPageUID string `json:"statusPageUid"`
	// ComponentUIDs is null for the whole page, empty when nothing is followed.
	ComponentUIDs []string `json:"componentUids"`
}

// ManagedSubscription reads the subscription a manage link points at. It writes
// nothing.
func (s *Service) ManagedSubscription(ctx context.Context, token string) (*ManagedSubscription, error) {
	sub, err := s.resolveManageToken(ctx, token)
	if err != nil {
		return nil, err
	}

	components, err := s.db.ListStatusPageComponents(ctx, sub.StatusPageUID)
	if err != nil {
		return nil, err
	}

	return managedSubscription(sub, liveComponents(sub.ComponentUIDs, components)), nil
}

// UpdateManagedSubscription saves the choice of the holder of a manage link.
func (s *Service) UpdateManagedSubscription(
	ctx context.Context, token string, req *UpdateComponentsRequest,
) (*ManagedSubscription, error) {
	sub, err := s.resolveManageToken(ctx, token)
	if err != nil {
		return nil, err
	}

	followed, err := s.saveComponents(ctx, sub, req)
	if err != nil {
		if errors.Is(err, ErrSubscriberNotFound) {
			return nil, ErrInvalidToken
		}

		return nil, err
	}

	return managedSubscription(sub, followed), nil
}

func managedSubscription(sub *models.StatusPageSubscriber, followed []string) *ManagedSubscription {
	return &ManagedSubscription{
		Email:         maskEmail(sub.EmailAddress()),
		StatusPageUID: sub.StatusPageUID,
		ComponentUIDs: followed,
	}
}

// resolveManageToken resolves a manage link, which carries the token of the
// unsubscribe link, to an email subscription of the page scope. Any other
// subscription has no manage page: ErrInvalidToken.
func (s *Service) resolveManageToken(ctx context.Context, token string) (*models.StatusPageSubscriber, error) {
	sub, err := s.ResolveUnsubscribeToken(ctx, token)
	if sub != nil && (sub.Channel != models.SubscriberChannelEmail || sub.Scope != models.SubscriberScopePage) {
		return nil, ErrInvalidToken
	}

	if err != nil {
		return nil, err
	}

	return sub, nil
}

// saveComponents validates and stores the components a subscription follows.
func (s *Service) saveComponents(
	ctx context.Context, sub *models.StatusPageSubscriber, req *UpdateComponentsRequest,
) ([]string, error) {
	if !req.ComponentUIDs.Present {
		return nil, ErrComponentsRequired
	}

	followed, _, err := s.resolveComponents(ctx, sub.StatusPageUID, sub.Scope, req.ComponentUIDs.UIDs)
	if err != nil {
		return nil, err
	}

	if err := s.db.UpdateSubscriberComponents(ctx, sub.UID, followed); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrSubscriberNotFound
		}

		return nil, err
	}

	return followed, nil
}

// UpdateEndpointSubscriber changes the components a webhook or Slack delivery
// follows, and nothing else: its URL and signing secret stay as they are.
func (s *Service) UpdateEndpointSubscriber(
	ctx context.Context, orgSlug, statusPageUID, uid string, req *UpdateComponentsRequest,
) (*SubscriberResponse, error) {
	_, page, err := s.resolveOrgAndPage(ctx, orgSlug, statusPageUID, nil)
	if err != nil {
		return nil, err
	}

	sub, err := s.db.GetSubscriber(ctx, page.UID, uid)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrSubscriberNotFound
		}

		return nil, err
	}

	if !sub.Channel.IsEndpoint() {
		return nil, ErrEmailChoiceIsTheirs
	}

	followed, err := s.saveComponents(ctx, sub, req)
	if err != nil {
		return nil, err
	}

	response := subscriberResponse(sub, followed)

	return &response, nil
}

// SendManageLink mails a confirmed subscriber the link to change their
// subscription, after somebody submitted their address again. Like a fresh
// unsubscribe link, it goes to the subscriber's own address within the
// fresh-link budgets. Nothing is sent for an incident subscription, which has
// no manage page.
func (s *Service) SendManageLink(ctx context.Context, sub *models.StatusPageSubscriber, clientIP string) error {
	if s.linkMailer == nil || sub.Scope != models.SubscriberScopePage {
		return nil
	}

	allowed, err := s.spendFreshLinkBudget(ctx, sub, clientIP)
	if err != nil || !allowed {
		return err
	}

	return s.linkMailer.SendManageLink(ctx, sub)
}

// maskEmail hides the local part of an address but its first character.
func maskEmail(address string) string {
	local, domain, found := strings.Cut(address, "@")
	if !found || local == "" {
		return "***"
	}

	first, _ := utf8.DecodeRuneInString(local)

	return string(first) + "***@" + domain
}
