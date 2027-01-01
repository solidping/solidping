package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/base"
)

// Limited sessions (spec 2026-12-31-01). The connection of an organization
// speaks for the accounts of its own domains. It also lets in the people it
// invited from elsewhere, a contractor for example, but whoever runs its
// provider must not get the rest of their account: such a session opens this
// organization, and nothing else.
//
// The limit is worked out each time a session is used: an organization that
// loses a domain loses the accounts of this domain too.

var (
	// ErrSSOSessionLimited refuses a limited session what it does not open.
	ErrSSOSessionLimited = errors.New("this session only opens the organization whose identity provider signed it in")

	// errSSOSessionOver means that nothing vouches for the session any more: the
	// connection that opened it is gone, or the account became a super admin.
	errSSOSessionOver = errors.New("the identity provider that signed this session in is no longer used")
)

// SSOSessionLimitedMessage is the human half of SSO_SESSION_LIMITED.
const SSOSessionLimitedMessage = "This session only opens the organization whose identity provider signed you in. " +
	"Sign in another way for your other organizations and the settings of your account."

// sessionLimit is the only organization that a session opens.
type sessionLimit struct {
	org        *models.Organization
	connection *models.SSOConnection
}

// sessionLimitOf returns the limit of a session of the user, nil when it opens
// the whole account. It returns errSSOSessionOver for a session that opens
// nothing any more.
func (s *Service) sessionLimitOf(
	ctx context.Context, user *models.User, session sessionSignIn,
) (*sessionLimit, error) {
	connectionUID := methodConnection(session.method)
	if user == nil || connectionUID == "" || session.delegated {
		return nil, nil //nolint:nilnil // no limit is the normal answer
	}

	// No connection signs a super admin in, and this session is older than the
	// promotion.
	if user.SuperAdmin {
		return nil, errSSOSessionOver
	}

	connection, err := s.db.GetSSOConnectionByUID(ctx, connectionUID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errSSOSessionOver
	}

	if err != nil {
		return nil, fmt.Errorf("read the identity provider of the session: %w", err)
	}

	domain, err := s.db.GetVerifiedOrgDomain(ctx, MailDomain(user.Email))
	if err == nil && domain.OrganizationUID == connection.OrgUID() {
		return nil, nil //nolint:nilnil // no limit is the normal answer
	}

	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("read the domain of the account: %w", err)
	}

	org, err := s.db.GetOrganization(ctx, connection.OrgUID())
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errSSOSessionOver
	}

	if err != nil {
		return nil, fmt.Errorf("read the organization of the session: %w", err)
	}

	return &sessionLimit{org: org, connection: connection}, nil
}

// refuseOutsideLimit refuses to open a session on an organization that the
// sign-in does not open.
func (s *Service) refuseOutsideLimit(
	ctx context.Context, userUID string, org *models.Organization, signIn sessionSignIn,
) error {
	if methodConnection(signIn.method) == "" {
		return nil
	}

	user, err := s.db.GetUser(ctx, userUID)
	if err != nil {
		return fmt.Errorf("load the user: %w", err)
	}

	limit, err := s.sessionLimitOf(ctx, user, signIn)
	if err != nil {
		return err
	}

	if limit != nil && (org == nil || org.UID != limit.org.UID) {
		return ErrSSOSessionLimited
	}

	return nil
}

// SessionLimitGate refuses a request made with a limited session outside its
// organization. orgSlug is the organization the request is about, "" for a
// route of the account, and routeAllowed what IsLimitedSessionRoute says of the
// route.
func (s *Service) SessionLimitGate(
	ctx context.Context, user *models.User, claims *Claims, orgSlug string, routeAllowed bool,
) *ManagedGateRefusal {
	limit, err := s.sessionLimitOf(ctx, user, claims.sessionSignIn())

	switch {
	case errors.Is(err, errSSOSessionOver):
		return &ManagedGateRefusal{
			Status: http.StatusUnauthorized, Code: base.ErrorCodeInvalidToken, Message: "Invalid or expired token", Err: err,
		}
	case err != nil:
		return &ManagedGateRefusal{
			Status: http.StatusInternalServerError, Code: base.ErrorCodeInternalError,
			Message: "Internal server error", Err: err,
		}
	case limit == nil, routeAllowed && (orgSlug == "" || orgSlug == limit.org.Slug):
		return nil
	}

	return &ManagedGateRefusal{
		Status: http.StatusForbidden, Code: base.ErrorCodeSSOSessionLimited, Message: SSOSessionLimitedMessage,
		Err: ErrSSOSessionLimited,
	}
}

// limitedAccountRoutes is everything a limited session may do outside the
// routes of its organization. The account is not in it: whoever runs the
// provider would add a sign-in method of their own, or read where else the
// person works.
//
// It is an allowlist, so that a new route starts out refused.
//
//nolint:gochecknoglobals // Effectively a constant table; Go has no const slices.
var limitedAccountRoutes = []demoAllowedRoute{
	{http.MethodGet, ImpersonationPathMe},
	// The name and the preferences. The email and the username, which sign in,
	// are refused in the service.
	{http.MethodPatch, ImpersonationPathMe},
	{http.MethodPost, DemoPathLogout},
	// Its own sessions and tokens on this organization (GetAllUserTokensAs,
	// RevokeTokenAs).
	{http.MethodGet, limitedPathTokens},
	{http.MethodDelete, ImpersonationPathTokenCurrent},
	{http.MethodDelete, ImpersonationPatternToken},
	// Back to its organization only: startSession refuses the others.
	{http.MethodPost, ImpersonationPathSwitchOrg},
	// The organization can require a second factor.
	{http.MethodPost, ImpersonationPath2FAStepUp},
	{http.MethodPost, ImpersonationPathPasskeyStepUpBegin},
	{http.MethodPost, ImpersonationPathPasskeyStepUpFinish},
	// The command line gets an API token of this organization only
	// (RequireSSOSessionForToken).
	{http.MethodGet, ImpersonationPathDeviceConsent},
	{http.MethodPost, ImpersonationPathDeviceConsent},
	// How the dashboard is laid out.
	{http.MethodGet, limitedPatternUIState},
	{http.MethodPut, limitedPatternUIState},
	{http.MethodDelete, limitedPatternUIState},
	{http.MethodGet, limitedPathEmailInbox},
}

const (
	limitedPathTokens     = "/api/v1/auth/tokens"
	limitedPatternUIState = "/api/v1/me/ui-state/{key}"
	limitedPathEmailInbox = "/api/v1/system/parameters/email_inbox/public"
)

// limitedOrgForbiddenRoutes are the routes of an organization that change the
// account: a linked Discord or Telegram account signs in to all of it. Telegram
// is refused with Sign in with Telegram off too: a chat linked today signs in
// the day it is turned on.
//
//nolint:gochecknoglobals // Effectively a constant table; Go has no const slices.
var limitedOrgForbiddenRoutes = []demoAllowedRoute{
	{http.MethodPost, ImpersonationPatternDiscordLink},
	{http.MethodPost, ImpersonationPatternTelegramLink},
}

// IsLimitedSessionRoute reports whether a limited session may use a route.
// inOrg is true for a route of an organization, which has to be its own.
func IsLimitedSessionRoute(method, routePattern string, inOrg bool) bool {
	if inOrg {
		return !hasRoute(limitedOrgForbiddenRoutes, method, routePattern)
	}

	return hasRoute(limitedAccountRoutes, method, routePattern)
}

func hasRoute(routes []demoAllowedRoute, method, routePattern string) bool {
	for i := range routes {
		if routes[i].method == method && routes[i].pattern == routePattern {
			return true
		}
	}

	return false
}

// LimitedSessionRoutes returns both tables as (method, pattern) pairs, for the
// route-table test in internal/app.
func LimitedSessionRoutes() [][2]string {
	out := make([][2]string, 0, len(limitedAccountRoutes)+len(limitedOrgForbiddenRoutes))
	for _, routes := range [][]demoAllowedRoute{limitedAccountRoutes, limitedOrgForbiddenRoutes} {
		for i := range routes {
			out = append(out, [2]string{routes[i].method, routes[i].pattern})
		}
	}

	return out
}

// LimitedToInfo is the only organization that the session opens.
type LimitedToInfo struct {
	Slug         string `json:"slug"`
	Organization string `json:"organization"`
	// Provider is the name of the identity provider that signed the session in.
	Provider string `json:"provider"`
}

// describeLimit adds to the user info of a session what it is limited to.
func (s *Service) describeLimit(
	ctx context.Context, user *models.User, session sessionSignIn, info *UserInfo,
) {
	limit, err := s.sessionLimitOf(ctx, user, session)
	if err != nil {
		// The gate answers for it.
		slog.DebugContext(ctx, "Failed to work out what the session opens", "userUID", user.UID, "error", err)

		return
	}

	if limit != nil {
		info.LimitedTo = &LimitedToInfo{
			Slug: limit.org.Slug, Organization: limit.org.DisplayName(), Provider: limit.connection.Name,
		}
	}
}

// shownOrganizations keeps the organizations the session of info opens: the
// provider of one organization has no business knowing the others.
func shownOrganizations(info *UserInfo, orgs []OrganizationSummary) []OrganizationSummary {
	if info == nil || info.LimitedTo == nil {
		return orgs
	}

	kept := make([]OrganizationSummary, 0, 1)

	for i := range orgs {
		if orgs[i].Slug == info.LimitedTo.Slug {
			kept = append(kept, orgs[i])
		}
	}

	return kept
}

// hideOthers removes what a limited session does not open from an answer of
// GET /auth/me.
func (r *MeResponse) hideOthers() *MeResponse {
	r.Organizations = shownOrganizations(r.User, r.Organizations)
	if r.User != nil && r.User.LimitedTo != nil {
		r.PendingMembershipRequests = nil
	}

	return r
}

// refuseLimitedChange refuses a limited session a change of how the account
// signs in: on a route that also changes harmless things, and wherever a sign-in
// factor is added (reauthenticateForFactor).
func (s *Service) refuseLimitedChange(ctx context.Context, user *models.User, claims *Claims) error {
	limit, err := s.sessionLimitOf(ctx, user, claims.sessionSignIn())
	if err != nil {
		return err
	}

	if limit != nil {
		return ErrSSOSessionLimited
	}

	return nil
}

// tokensOrg returns the organization whose tokens the caller may list and
// revoke, nil for all of them: a personal access token is bound to one, and so
// is a limited session.
func (s *Service) tokensOrg(ctx context.Context, caller *Claims) (*models.Organization, error) {
	if isPATCaller(ctx, caller) {
		return s.db.GetOrganizationBySlug(ctx, caller.OrgSlug)
	}

	if methodConnection(caller.SignInMethod) == "" {
		return nil, nil //nolint:nilnil // every token is the normal answer
	}

	user, err := s.db.GetUser(ctx, caller.UserUID)
	if err != nil {
		return nil, fmt.Errorf("load the user: %w", err)
	}

	limit, err := s.sessionLimitOf(ctx, user, caller.sessionSignIn())
	if err != nil || limit == nil {
		return nil, err
	}

	return limit.org, nil
}

// OpenLinkedSession signs the caller in with the connection of an organization
// they are a member of, once they confirmed the link of their account to it.
// The session replaces theirs, which the organization may refuse.
func (s *Service) OpenLinkedSession(
	ctx context.Context, caller *Claims, org *models.Organization, connection *models.SSOConnection, authContext Context,
) (*LoginResponse, error) {
	user, err := s.db.GetUser(ctx, caller.UserUID)
	if err != nil {
		return nil, fmt.Errorf("load the user: %w", err)
	}

	member, err := s.db.GetMemberByUserAndOrg(ctx, user.UID, org.UID)
	if err != nil {
		return nil, fmt.Errorf("get the member: %w", err)
	}

	orgs, err := s.getOrganizationsForUser(ctx, user.UID)
	if err != nil {
		return nil, fmt.Errorf("list the organizations: %w", err)
	}

	// Two proofs of the same person, a moment apart: the provider's, and the
	// second factor of the session it replaces.
	signIn := freshSignIn(connectionMethod(connection.UID), caller.sessionProvedSecondFactor())

	resp, err := s.completeLoginAs(
		ctx, user, org, string(member.Role), LoginActionDefault, orgs, signIn.method, signIn, authContext)
	if err != nil {
		return nil, err
	}

	if caller.RefreshUID != "" {
		if logoutErr := s.LogoutSession(ctx, caller.UserUID, caller.RefreshUID); logoutErr != nil {
			slog.WarnContext(ctx, "Failed to sign out the session replaced by single sign-on",
				"userUID", caller.UserUID, "error", logoutErr)
		}
	}

	return resp, nil
}

// IsSession reports whether the claims are a session somebody opened, and not a
// credential issued for something else (an API token, an MCP grant, an
// impersonation).
func (c *Claims) IsSession() bool {
	return c != nil && !c.isDelegated()
}

// SetSessionCookie gives the browser the session of a login response.
func SetSessionCookie(writer http.ResponseWriter, req *http.Request, resp *LoginResponse) {
	setAccessTokenCookie(writer, req, resp.AccessToken, resp.ExpiresIn)
}

// IsAppSignIn reports whether a sign-in that lands on returnTo ends in a mobile
// app.
func IsAppSignIn(returnTo string) bool {
	_, ok := parseAppSignIn(returnTo)

	return ok
}
