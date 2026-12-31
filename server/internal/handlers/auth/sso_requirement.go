package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/fclairamb/solidping/server/internal/audit"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/base"
	"github.com/fclairamb/solidping/server/internal/utils/ctxerr"
)

// Enforced single sign-on (spec 2026-12-30-02): an organization names the
// identity providers its members must sign in with, and refuses the sessions
// opened any other way. The check runs when a session is used on the org, like
// the two-factor requirement, so it covers sign-in, org switches, refreshed
// sessions and the ones already open when the setting is turned on.

var (
	// ErrInvalidSSOProvider refuses a required provider that is unknown or not
	// configured on this server: nobody could sign in with it.
	ErrInvalidSSOProvider = errors.New("must be a sign-in provider configured on this server (oidc, saml or ldap), " +
		"or org for the identity provider of the organization once it is in use")
	// ErrSSORequiredForActor refuses a required-provider list the caller's own
	// session does not satisfy. Having signed in with the provider proves that
	// it works, and that the caller does not lock themselves out.
	ErrSSORequiredForActor = errors.New("sign in with one of these providers first, then require it")
	// ErrSSOSessionRequired refuses creating an API token for an org that
	// requires single sign-on, from something other than an accepted session.
	ErrSSOSessionRequired = errors.New("a single sign-on session is required to create an API token")
)

// SSOSessionRequiredMessage is the human half of SSO_REQUIRED_FOR_TOKEN.
const SSOSessionRequiredMessage = "This organization requires single sign-on: " +
	"sign in to the dashboard with its identity provider to give access to an application or create an API token."

// ssoRequirableProviders are the providers an org can require. Google and
// Microsoft are left out: signing in with them proves an account, not that it
// belongs to the organization's own workspace or tenant.
//
//nolint:gochecknoglobals // Effectively a constant table; Go has no const slices.
var ssoRequirableProviders = []string{signupMethodOIDC, signupMethodSAML, AuthMethodLDAP, ssoProviderOrg}

// ssoProviderOrg requires the connection of the organization itself
// (spec 2026-12-31-01).
const ssoProviderOrg = "org"

// SSORequirementSettings is the single sign-on part of GET /orgs/:org/settings.
type SSORequirementSettings struct {
	// RequiredSSOProviders lists the providers a member must sign in with to
	// use the org: "oidc", "saml", "ldap" (spec 2026-12-30-02), or "org" for its own
	// identity provider (spec 2026-12-31-01). ALWAYS PRESENT;
	// empty means any sign-in method.
	RequiredSSOProviders []string `json:"requiredSsoProviders"`
	// AvailableSSOProviders lists the providers this server lets the org
	// require. ALWAYS PRESENT; empty when none is configured.
	AvailableSSOProviders []ProviderInfo `json:"availableSsoProviders"`
	// OwnersWithSSOFallback counts the owners who could still sign in with the
	// provider down: a password with an authenticator app, or a passkey.
	OwnersWithSSOFallback int `json:"ownersWithSsoFallback"`
}

// orgRequiredSSOProviders reads the providers the org requires, in the order of
// ssoRequirableProviders. Empty means that any sign-in method is accepted.
//
// A stored value that is not a list of known names is an error, not an empty
// list: a requirement that cannot be read must not be dropped.
func (s *Service) orgRequiredSSOProviders(ctx context.Context, orgUID string) ([]string, error) {
	param, err := s.db.GetOrgParameter(ctx, orgUID, models.ParamKeyAuthRequiredSSOProviders)
	if err != nil {
		return nil, err
	}

	if param == nil {
		return nil, nil
	}

	raw, ok := param.Value[models.ParameterValueKey].(string)
	if !ok {
		return nil, fmt.Errorf("%w: unexpected value of %s", ErrInvalidSSOProvider, models.ParamKeyAuthRequiredSSOProviders)
	}

	return normalizeSSOProviders(strings.Split(raw, ","))
}

// normalizeSSOProviders validates provider names, drops the duplicates and the
// blanks, and orders them as ssoRequirableProviders.
func normalizeSSOProviders(names []string) ([]string, error) {
	wanted := make(map[string]bool, len(names))

	for _, name := range names {
		name = strings.ToLower(strings.TrimSpace(name))
		if name == "" {
			continue
		}

		if !slices.Contains(ssoRequirableProviders, name) {
			return nil, fmt.Errorf("%w: %q", ErrInvalidSSOProvider, name)
		}

		wanted[name] = true
	}

	providers := make([]string, 0, len(wanted))

	for _, name := range ssoRequirableProviders {
		if wanted[name] {
			providers = append(providers, name)
		}
	}

	return providers, nil
}

// availableSSOProviders lists the requirable providers configured on this
// server, and the one of the organization.
func (s *Service) availableSSOProviders(ctx context.Context, orgUID string) []ProviderInfo {
	available := make([]ProviderInfo, 0, len(ssoRequirableProviders))
	if s.fullCfg == nil {
		return available
	}

	connection := s.orgConnectionInUse(ctx, orgUID)
	configured := map[string]bool{
		AuthMethodLDAP: NewLDAPService(s.fullCfg).Enabled(),
		ssoProviderOrg: connection != nil,
	}

	providers := s.fullCfg.SSOProviders()
	for i := range providers {
		configured[providers[i].Type] = true
	}

	for _, name := range ssoRequirableProviders {
		if configured[name] {
			available = append(available, s.ssoProviderInfo(name, connection))
		}
	}

	return available
}

// orgConnectionInUse returns the connection of the organization, nil when it
// has none that people can sign in with.
func (s *Service) orgConnectionInUse(ctx context.Context, orgUID string) *models.SSOConnection {
	connection, err := s.db.GetSSOConnection(ctx, orgUID)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) && !ctxerr.CallerCanceled(ctx, err) {
			slog.WarnContext(ctx, "Failed to read the identity provider of the org", "orgUID", orgUID, "error", err)
		}

		return nil
	}

	if !connection.Active() {
		return nil
	}

	return connection
}

// RequiresOrgConnection reports whether the members of the organization must
// sign in with its own identity provider.
func (s *Service) RequiresOrgConnection(ctx context.Context, orgUID string) (bool, error) {
	required, err := s.orgRequiredSSOProviders(ctx, orgUID)
	if err != nil {
		return false, fmt.Errorf("read single sign-on requirement: %w", err)
	}

	return slices.Contains(required, ssoProviderOrg), nil
}

// ssoProviderInfo describes a requirable provider. connection is the one of the
// organization, nil when it has none in use.
func (s *Service) ssoProviderInfo(name string, connection *models.SSOConnection) ProviderInfo {
	if name == ssoProviderOrg {
		info := ProviderInfo{Name: ssoFallbackLabel, Type: name}
		if connection != nil {
			info.Name, info.LoginURL = connection.Name, ConnectionLoginPath(connection.UID)
		}

		return info
	}

	return ProviderInfo{Name: s.providerLabel(models.ProviderType(name)), Type: name}
}

// acceptsSignIn reports whether a session comes from one of the providers. The
// connection of another organization never counts: the method names its
// connection.
func (s *Service) acceptsSignIn(
	required []string, session sessionSignIn, connection *models.SSOConnection,
) bool {
	if slices.Contains(required, session.method) {
		return true
	}

	return connection != nil && slices.Contains(required, ssoProviderOrg) &&
		methodConnection(session.method) == connection.UID
}

// ssoGateOutcome is what the org's single sign-on requirement makes of a
// session: accepted, or refused with the providers that would be.
type ssoGateOutcome struct {
	refused   bool
	providers []ProviderInfo
}

// ssoGate applies the org's single sign-on requirement to a session of the
// user.
//
// A delegated credential (API token, MCP grant, impersonation) is not a sign-in
// and keeps working: it was issued on purpose and is revoked on its own.
//
// A failed read refuses the session, like the two-factor gate.
func (s *Service) ssoGate(
	ctx context.Context, user *models.User, orgUID string, session sessionSignIn,
) ssoGateOutcome {
	if user == nil || session.delegated {
		return ssoGateOutcome{}
	}

	required, err := s.orgRequiredSSOProviders(ctx, orgUID)
	if err != nil {
		if !ctxerr.CallerCanceled(ctx, err) {
			slog.WarnContext(ctx, "Failed to read the org single sign-on requirement",
				"orgUID", orgUID, "error", err)
		}

		return ssoGateOutcome{refused: true}
	}

	if len(required) == 0 || slices.Contains(required, session.method) {
		return ssoGateOutcome{}
	}

	var connection *models.SSOConnection
	if slices.Contains(required, ssoProviderOrg) {
		connection = s.orgConnectionInUse(ctx, orgUID)
	}

	if s.acceptsSignIn(required, session, connection) || s.ownerFallback(ctx, user, orgUID, session) {
		return ssoGateOutcome{}
	}

	providers := make([]ProviderInfo, 0, len(required))
	for _, name := range required {
		providers = append(providers, s.ssoProviderInfo(name, connection))
	}

	return ssoGateOutcome{refused: true, providers: providers}
}

// ownerFallback is the way in when the identity provider is down: an owner of
// the org, or a super admin, who signed in with SolidPing's own credentials and
// proved a second factor. A passkey proves both at once.
func (s *Service) ownerFallback(
	ctx context.Context, user *models.User, orgUID string, session sessionSignIn,
) bool {
	if !session.mfa || (session.method != AuthMethodPassword && session.method != AuthMethodPasskey) {
		return false
	}

	if user.SuperAdmin {
		return true
	}

	member, err := s.db.GetMemberByUserAndOrg(ctx, user.UID, orgUID)

	return err == nil && member != nil && member.Role == models.MemberRoleOwner
}

// SSOEnrollmentError refuses adding a second factor from a session that an org
// requiring single sign-on does not accept, to an account that ownerFallback
// would then let into that org (spec 2026-12-31-03). It answers SSO_REQUIRED.
type SSOEnrollmentError struct {
	// OrgSlug names the org that refuses the session, "" when the requirements
	// could not be read.
	OrgSlug   string
	providers []ProviderInfo
}

func (e *SSOEnrollmentError) Error() string {
	return "An organization this account can administer requires single sign-on: sign in with " +
		ssoProviderNames(e.providers) + " first, then set up the second factor."
}

// requireSSOForFactor refuses adding a second factor to user from the session
// of claims when the factor would open, through ownerFallback, an org that
// refuses this session. Otherwise the password alone would be enough: the
// refused session would enroll the factor it lacks.
//
// Every such org must accept the session, or the provider of one would open
// another. A session of somebody else, a delegated credential and missing
// claims prove nothing. A failed read refuses, like ssoGate.
func (s *Service) requireSSOForFactor(ctx context.Context, user *models.User, claims *Claims) error {
	session := claims.sessionSignIn()
	if session.delegated || (claims != nil && claims.UserUID != user.UID) {
		session = sessionSignIn{}
	}

	orgs, err := s.ownerFallbackOrgs(ctx, user)
	if err != nil {
		if !ctxerr.CallerCanceled(ctx, err) {
			slog.WarnContext(ctx, "Failed to list the orgs whose single sign-on requirement protects an account",
				"userUID", user.UID, "error", err)
		}

		return &SSOEnrollmentError{}
	}

	for _, org := range orgs {
		if outcome := s.ssoGate(ctx, user, org.UID, session); outcome.refused {
			return &SSOEnrollmentError{OrgSlug: org.Slug, providers: outcome.providers}
		}
	}

	return nil
}

// ownerFallbackOrgs lists the orgs ownerFallback could let the user into: the
// ones they own, or every org with a requirement for a super admin.
func (s *Service) ownerFallbackOrgs(ctx context.Context, user *models.User) ([]*models.Organization, error) {
	if user.SuperAdmin {
		return s.orgsWithSSORequirement(ctx)
	}

	members, err := s.db.ListMembersByUser(ctx, user.UID)
	if err != nil {
		return nil, fmt.Errorf("list memberships: %w", err)
	}

	orgs := make([]*models.Organization, 0, len(members))

	for _, member := range members {
		if member.Role == models.MemberRoleOwner && member.Organization != nil && member.Organization.DeletedAt == nil {
			orgs = append(orgs, member.Organization)
		}
	}

	return orgs, nil
}

func (s *Service) orgsWithSSORequirement(ctx context.Context) ([]*models.Organization, error) {
	params, err := s.db.ListOrgParametersByKey(ctx, models.ParamKeyAuthRequiredSSOProviders)
	if err != nil {
		return nil, err
	}

	orgs := make([]*models.Organization, 0, len(params))

	for _, param := range params {
		org, orgErr := s.db.GetOrganization(ctx, *param.OrganizationUID)
		if errors.Is(orgErr, sql.ErrNoRows) {
			continue // A deleted org keeps its parameters, and nobody can use it.
		}

		if orgErr != nil {
			return nil, fmt.Errorf("load an org requiring single sign-on: %w", orgErr)
		}

		orgs = append(orgs, org)
	}

	return orgs, nil
}

// ssoEnrollmentRefusal is the 403 body of an SSOEnrollmentError. The org is not
// always the one of the session, and the dashboard has to offer its provider.
type ssoEnrollmentRefusal struct {
	base.ErrorResponse
	OrgSlug string `json:"orgSlug,omitempty"`
}

// writeSSOEnrollmentError answers an SSOEnrollmentError. It reports false when
// err is not one, so the caller falls through to its own mapping.
func writeSSOEnrollmentError(handler *base.HandlerBase, writer http.ResponseWriter, err error) (bool, error) {
	var refusal *SSOEnrollmentError
	if !errors.As(err, &refusal) {
		return false, nil
	}

	return true, handler.WriteJSON(writer, http.StatusForbidden, ssoEnrollmentRefusal{
		ErrorResponse: base.ErrorResponse{Title: refusal.Error(), Code: string(base.ErrorCodeSSORequired)},
		OrgSlug:       refusal.OrgSlug,
	})
}

// OrgGateForSlug applies the sign-in requirements of the org named by its slug
// to a request made with claims by user: single sign-on, then two-factor
// authentication. nil lets it in, and so does an unknown slug: the org
// middleware behind the gate answers the 404 / 403 it deserves.
func (s *Service) OrgGateForSlug(
	ctx context.Context, user *models.User, claims *Claims, orgSlug string,
) *TwoFactorRefusal {
	if refusal := s.ssoRefusalForSlug(ctx, user, claims, orgSlug); refusal != nil {
		return refusal
	}

	return s.TwoFactorGateForSlug(ctx, user, claims, orgSlug)
}

func (s *Service) ssoRefusalForSlug(
	ctx context.Context, user *models.User, claims *Claims, orgSlug string,
) *TwoFactorRefusal {
	session := claims.sessionSignIn()
	if user == nil || orgSlug == "" || session.delegated {
		return nil
	}

	org, err := s.db.GetOrganizationBySlug(ctx, orgSlug)
	if err != nil || org == nil {
		return nil
	}

	outcome := s.ssoGate(ctx, user, org.UID, session)
	if !outcome.refused {
		return nil
	}

	return &TwoFactorRefusal{Code: base.ErrorCodeSSORequired, Message: ssoRequiredMessage(outcome.providers)}
}

// ssoRequiredMessage is the human half of SSO_REQUIRED. It names the way in,
// for a client that only shows the JSON body.
func ssoRequiredMessage(providers []ProviderInfo) string {
	return "This organization requires single sign-on: sign in again with " + ssoProviderNames(providers) + ". " +
		"An owner can also sign in with a password and two-factor authentication, or a passkey."
}

// ssoProviderNames names the providers in a message, whatever is known of them.
func ssoProviderNames(providers []ProviderInfo) string {
	if len(providers) == 0 {
		return "its identity provider"
	}

	names := make([]string, 0, len(providers))
	for i := range providers {
		names = append(names, providers[i].Name)
	}

	return strings.Join(names, " or ")
}

// RequireSSOSessionForToken refuses creating an API token for an org that
// requires single sign-on, or for a managed account, unless the caller's
// session is accepted there. The
// org is the one the token is for, which the device consent page lets the user
// choose, and an API token cannot create another one: tokens keep working once
// issued, so they must all come from an accepted session.
func (s *Service) RequireSSOSessionForToken(ctx context.Context, claims *Claims, orgSlug string) error {
	org, err := s.db.GetOrganizationBySlug(ctx, orgSlug)
	if err != nil || org == nil {
		return nil //nolint:nilerr // CreatePAT answers for an org that cannot be loaded.
	}

	if claims == nil {
		return ErrSSOSessionRequired
	}

	user, err := s.db.GetUser(ctx, claims.UserUID)
	if err != nil {
		return fmt.Errorf("load the user: %w", err)
	}

	session := claims.sessionSignIn()

	if err = s.refuseOutsideLimit(ctx, user.UID, org, session); err != nil {
		return err
	}

	// A managed account needs an accepted session whatever the org asks.
	managed, err := s.managedBy(ctx, user)
	if err != nil {
		return err
	}

	if managed != nil && (session.delegated || s.refuseManaged(ctx, user, session) != nil) {
		return ErrSSOSessionRequired
	}

	required, err := s.orgRequiredSSOProviders(ctx, org.UID)
	if err == nil && len(required) == 0 {
		return nil
	}

	if err != nil || session.delegated || s.ssoGate(ctx, user, org.UID, session).refused {
		return ErrSSOSessionRequired
	}

	return nil
}

// getOrgSignInRequirements reads what the org requires of a sign-in.
func (s *Service) getOrgSignInRequirements(
	ctx context.Context, orgUID string,
) (*orgTwoFactorSettings, *SSORequirementSettings, error) {
	twoFactor, err := s.getOrgTwoFactorSettings(ctx, orgUID)
	if err != nil {
		return nil, nil, err
	}

	sso, err := s.getOrgSSOSettings(ctx, orgUID)
	if err != nil {
		return nil, nil, err
	}

	return twoFactor, sso, nil
}

// updateOrgSignInRequirements stores the (validated) requirements the PATCH
// carries.
func (s *Service) updateOrgSignInRequirements(
	ctx context.Context, org *models.Organization, req *UpdateOrgSettingsRequest,
) error {
	if req.RequireTwoFactor != nil {
		if err := s.updateRequireTwoFactor(ctx, org, *req.RequireTwoFactor); err != nil {
			return err
		}
	}

	if req.RequiredSSOProviders != nil {
		return s.updateRequiredSSOProviders(ctx, org, *req.RequiredSSOProviders)
	}

	return nil
}

// getOrgSSOSettings reads the requirement, what can be required, and how many
// owners could still sign in without the provider.
func (s *Service) getOrgSSOSettings(ctx context.Context, orgUID string) (*SSORequirementSettings, error) {
	required, err := s.orgRequiredSSOProviders(ctx, orgUID)
	if err != nil {
		return nil, fmt.Errorf("read single sign-on requirement: %w", err)
	}

	if required == nil {
		required = []string{}
	}

	members, err := s.db.ListMembersByOrg(ctx, orgUID)
	if err != nil {
		return nil, fmt.Errorf("list members: %w", err)
	}

	return &SSORequirementSettings{
		RequiredSSOProviders: required, AvailableSSOProviders: s.availableSSOProviders(ctx, orgUID),
		OwnersWithSSOFallback: s.OwnersWithSSOFallback(ctx, members),
	}, nil
}

// OwnersWithSSOFallback counts the owners among the members who could still
// sign in with the provider down.
func (s *Service) OwnersWithSSOFallback(ctx context.Context, members []*models.OrganizationMember) int {
	count := 0

	for _, member := range members {
		if member.Role == models.MemberRoleOwner && s.canUseOwnerFallback(ctx, member.User) {
			count++
		}
	}

	return count
}

// canUseOwnerFallback reports whether the user could sign in through
// ownerFallback: a passkey, or a password with an authenticator app.
func (s *Service) canUseOwnerFallback(ctx context.Context, user *models.User) bool {
	if user == nil || user.DeletedAt != nil {
		return false
	}

	if user.TOTPEnabled && userHasPassword(user) && s.LocalLoginEnabled(ctx) {
		return true
	}

	// Only the passkeys count from here on.
	withoutTOTP := *user
	withoutTOTP.TOTPEnabled = false

	return s.HasSecondFactor(ctx, &withoutTOTP)
}

// validateRequiredSSOProviders refuses a PATCH of requiredSsoProviders before
// anything is written, and normalizes it in place. Repeating the stored list or
// clearing it is always accepted.
func (s *Service) validateRequiredSSOProviders(ctx context.Context, orgUID string, value *[]string) error {
	if value == nil {
		return nil
	}

	providers, err := normalizeSSOProviders(*value)
	if err != nil {
		return err
	}

	*value = providers

	if len(providers) == 0 {
		return nil
	}

	if current, readErr := s.orgRequiredSSOProviders(ctx, orgUID); readErr == nil && slices.Equal(current, providers) {
		return nil
	}

	available := s.availableSSOProviders(ctx, orgUID)
	for _, name := range providers {
		if !slices.ContainsFunc(available, func(p ProviderInfo) bool { return p.Type == name }) {
			return fmt.Errorf("%w: %q", ErrInvalidSSOProvider, name)
		}
	}

	claims, _ := ctx.Value(base.ContextKeyClaims).(*Claims)
	session := claims.sessionSignIn()

	if session.delegated {
		return ErrSSORequiredForActor
	}

	connection := s.orgConnectionInUse(ctx, orgUID)
	if s.acceptsSignIn(providers, session, connection) {
		return nil
	}

	// The connection of the organization was tested before it was put in use. An
	// owner who keeps a way in can require it without signing in with it, which
	// a super admin never can.
	if connection != nil && slices.Contains(providers, ssoProviderOrg) {
		user, userErr := s.db.GetUser(ctx, claims.UserUID)
		if userErr == nil && s.ownerFallback(ctx, user, orgUID, session) {
			return nil
		}
	}

	return ErrSSORequiredForActor
}

// updateRequiredSSOProviders stores the (validated) list and records the change
// in the audit log.
func (s *Service) updateRequiredSSOProviders(
	ctx context.Context, org *models.Organization, providers []string,
) error {
	previous, readErr := s.orgRequiredSSOProviders(ctx, org.UID)
	if readErr == nil && slices.Equal(previous, providers) {
		return nil
	}

	var err error
	if len(providers) > 0 {
		err = s.db.SetOrgParameter(
			ctx, org.UID, models.ParamKeyAuthRequiredSSOProviders, strings.Join(providers, ","), false)
	} else {
		err = s.db.DeleteOrgParameter(ctx, org.UID, models.ParamKeyAuthRequiredSSOProviders)
	}

	if err != nil {
		return fmt.Errorf("set single sign-on requirement: %w", err)
	}

	eventType := models.EventTypeOrgSSORequirementDisabled
	if len(providers) > 0 {
		eventType = models.EventTypeOrgSSORequirementEnabled
	}

	audit.Record(ctx, s.db, org.UID, eventType,
		audit.Target{Type: auditTargetOrganization, UID: org.UID, Name: org.Slug},
		models.JSONMap{
			"actorUid":          audit.ActorFromContext(ctx).UserUID,
			"providers":         strings.Join(providers, ","),
			"previousProviders": strings.Join(previous, ","),
		})

	return nil
}

// orgsRequiringSSO names the orgs of the user that require single sign-on, for
// the password reset email: a new password does not open them. Best effort.
func (s *Service) orgsRequiringSSO(ctx context.Context, userUID string) []string {
	members, err := s.db.ListMembersByUser(ctx, userUID)
	if err != nil {
		slog.WarnContext(ctx, "Failed to list memberships for the password reset email",
			"userUID", userUID, "error", err)

		return nil
	}

	var names []string

	for _, member := range members {
		if member.Organization == nil || member.Organization.DeletedAt != nil {
			continue
		}

		if required, readErr := s.orgRequiredSSOProviders(ctx, member.OrganizationUID); readErr == nil && len(required) > 0 {
			names = append(names, member.Organization.DisplayName())
		}
	}

	slices.Sort(names)

	return names
}
