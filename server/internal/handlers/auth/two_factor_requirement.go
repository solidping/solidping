package auth

import (
	"context"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/base"
	"github.com/fclairamb/solidping/server/internal/utils/ctxerr"
)

// TwoFactorRequiredMessage is the human half of every TWO_FACTOR_REQUIRED
// response (spec 2026-12-13-10). Like PasswordRotationMessage it names the way
// out, so a CLI user reading only the JSON body knows what to do.
const TwoFactorRequiredMessage = "This organization requires two-factor authentication. " +
	"Set up an authenticator app or a passkey on the dashboard's account security page " +
	"(or POST /api/v1/auth/2fa/setup), then retry."

// TwoFactorStepUpMessage is the human half of every TWO_FACTOR_STEP_UP_REQUIRED
// response (specs 2026-12-20-02 and 2026-12-29-05): the account has a second
// factor, but this session did not prove one.
const TwoFactorStepUpMessage = "This organization requires two-factor authentication " +
	"and this session was opened without one. Confirm with an authenticator code " +
	"(POST /api/v1/auth/2fa/step-up) or your passkey " +
	"(POST /api/v1/auth/passkeys/step-up/begin, then /finish), or sign in again, then retry."

// PasskeyLister is the slice of db.Service HasSecondFactor needs.
type PasskeyLister interface {
	ListUserPasskeysByUser(ctx context.Context, userUID string) ([]*models.UserPasskey, error)
}

// HasSecondFactor reports whether the user has a second factor: TOTP enabled
// or at least one passkey that was not deleted. It is the one definition of
// "has 2FA" every surface uses (the REST gate, MCP, the realtime handshake,
// the org settings and the login responses).
//
// TOTP is read from the row already loaded, so the common case costs no query.
// A failed passkey read counts as "no second factor": the gate fails closed,
// also when the read failed because the client went away (only the log differs).
func HasSecondFactor(ctx context.Context, store PasskeyLister, user *models.User) bool {
	if user == nil {
		return false
	}

	if user.TOTPEnabled {
		return true
	}

	passkeys, err := store.ListUserPasskeysByUser(ctx, user.UID)
	if err != nil {
		if !ctxerr.CallerCanceled(ctx, err) {
			slog.WarnContext(ctx, "Failed to list passkeys for the two-factor check",
				"userUID", user.UID, "error", err)
		}

		return false
	}

	for _, passkey := range passkeys {
		if passkey != nil && passkey.DeletedAt == nil {
			return true
		}
	}

	return false
}

// HasSecondFactor is HasSecondFactor on the service's database.
func (s *Service) HasSecondFactor(ctx context.Context, user *models.User) bool {
	return HasSecondFactor(ctx, s.db, user)
}

// twoFactorMemoKey carries the per-request cache of OrgRequiresTwoFactor.
type twoFactorMemoKey struct{}

// twoFactorMemo caches, for one request, whether each org requires 2FA: the
// middleware and the handler behind it (/auth/me) ask the same question.
type twoFactorMemo struct {
	mu    sync.Mutex
	byOrg map[string]bool
}

// WithTwoFactorMemo returns a context on which OrgRequiresTwoFactor caches its
// answers. RequireAuth installs one per request.
func WithTwoFactorMemo(ctx context.Context) context.Context {
	if _, ok := ctx.Value(twoFactorMemoKey{}).(*twoFactorMemo); ok {
		return ctx
	}

	return context.WithValue(ctx, twoFactorMemoKey{}, &twoFactorMemo{byOrg: map[string]bool{}})
}

// ServerRequiresTwoFactor reports whether the server-wide switch
// (auth.require_two_factor, SP_AUTH_REQUIRE_TWO_FACTOR) forces 2FA everywhere.
func (s *Service) ServerRequiresTwoFactor() bool {
	return s.fullCfg != nil && s.fullCfg.Auth.RequireTwoFactor
}

// OrgRequiresTwoFactor reports whether members of the org must have a second
// factor: the server switch, or the org's auth.require_two_factor parameter.
//
// A failed parameter read answers true: refusing a request on a database
// hiccup is better than letting a member without 2FA in. The same goes for a
// request the client canceled, which is only not logged.
func (s *Service) OrgRequiresTwoFactor(ctx context.Context, orgUID string) bool {
	if s.ServerRequiresTwoFactor() {
		return true
	}

	if orgUID == "" {
		return false
	}

	memo, _ := ctx.Value(twoFactorMemoKey{}).(*twoFactorMemo)
	if memo != nil {
		memo.mu.Lock()
		cached, ok := memo.byOrg[orgUID]
		memo.mu.Unlock()

		if ok {
			return cached
		}
	}

	required, err := s.orgParameterRequiresTwoFactor(ctx, orgUID)
	if err != nil {
		if !ctxerr.CallerCanceled(ctx, err) {
			slog.WarnContext(ctx, "Failed to read the org two-factor requirement",
				"orgUID", orgUID, "error", err)
		}

		return true
	}

	if memo != nil {
		memo.mu.Lock()
		memo.byOrg[orgUID] = required
		memo.mu.Unlock()
	}

	return required
}

// orgParameterRequiresTwoFactor reads the org's own parameter, ignoring the
// server switch.
func (s *Service) orgParameterRequiresTwoFactor(ctx context.Context, orgUID string) (bool, error) {
	param, err := s.db.GetOrgParameter(ctx, orgUID, models.ParamKeyAuthRequireTwoFactor)
	if err != nil {
		return false, err
	}

	if param == nil {
		return false, nil
	}

	value, _ := param.Value[models.ParameterValueKey].(bool)

	return value, nil
}

// twoFactorGateOutcome is what the org's two-factor requirement makes of a
// session.
type twoFactorGateOutcome int

const (
	// twoFactorGateOpen lets the session in.
	twoFactorGateOpen twoFactorGateOutcome = iota
	// twoFactorGateEnroll: the user has no second factor at all.
	twoFactorGateEnroll
	// twoFactorGateStepUp: the user has a second factor and the session did
	// not prove one.
	twoFactorGateStepUp
)

// twoFactorGate applies the org's two-factor requirement to a session of the
// user. session.mfa is whether the session proved a second factor (Claims.MFA),
// or is a credential the step-up does not apply to (see
// Claims.sessionProvedSecondFactor).
//
// Having enrolled a factor is not enough, whichever it is: a session opened
// before TOTP was turned on proved nothing, and it may be somebody else's
// (spec 2026-12-29-05). The session that enrolled proved the code by doing so,
// and every later sign-in of a TOTP user is challenged for it.
func (s *Service) twoFactorGate(
	ctx context.Context, user *models.User, orgUID string, session sessionSignIn,
) twoFactorGateOutcome {
	if user == nil || !s.OrgRequiresTwoFactor(ctx, orgUID) || s.providerProvedSecondFactor(ctx, user, orgUID, session) {
		return twoFactorGateOpen
	}

	if !s.HasSecondFactor(ctx, user) {
		return twoFactorGateEnroll
	}

	if !session.mfa {
		return twoFactorGateStepUp
	}

	return twoFactorGateOpen
}

// providerProvedSecondFactor reports whether the identity provider of the
// organization stands for the second factor of the account (spec 2026-12-31-01):
// an owner declared that it asks for one, and the session comes from it. An API
// token or an MCP grant counts when the account is linked to the provider: its
// holder may have no other second factor.
//
// It never meets the requirement of the server, which its operator decides.
func (s *Service) providerProvedSecondFactor(
	ctx context.Context, user *models.User, orgUID string, session sessionSignIn,
) bool {
	connectionUID := methodConnection(session.method)
	if s.ServerRequiresTwoFactor() || (connectionUID == "" && !session.delegated) {
		return false
	}

	connection := s.orgConnectionInUse(ctx, orgUID)
	if connection == nil || !connection.ProviderTwoFactor {
		return false
	}

	if !session.delegated {
		return connection.UID == connectionUID
	}

	identities, err := s.db.ListSSOIdentitiesByUsers(ctx, []string{user.UID})

	return err == nil && slices.ContainsFunc(identities, func(identity *models.SSOIdentity) bool {
		return identity.ConnectionUID == connection.UID
	})
}

// TwoFactorRefusal is the 403 the org's sign-in requirements answer
// (two-factor authentication, or single sign-on: see OrgGateForSlug).
type TwoFactorRefusal struct {
	Code    base.ErrorCode
	Message string
}

// TwoFactorGateForSlug applies the two-factor requirement of the org named by
// its slug to a request made with claims by user. nil lets it in. An unknown
// slug lets it in: the org middleware behind the gate answers the 404 / 403 it
// deserves.
//
// Two refusals: TWO_FACTOR_REQUIRED when the user has no second factor, and
// TWO_FACTOR_STEP_UP_REQUIRED when the user has one that the interactive
// session did not prove (specs 2026-12-20-02 and 2026-12-29-05).
func (s *Service) TwoFactorGateForSlug(
	ctx context.Context, user *models.User, claims *Claims, orgSlug string,
) *TwoFactorRefusal {
	if user == nil || orgSlug == "" {
		return nil
	}

	// Satisfied whatever the org requires: skip the reads for a TOTP user,
	// whose second factor is on the row already loaded.
	if user.TOTPEnabled && claims.sessionProvedSecondFactor() {
		return nil
	}

	org, err := s.db.GetOrganizationBySlug(ctx, orgSlug)
	if err != nil || org == nil {
		return nil
	}

	switch s.twoFactorGate(ctx, user, org.UID, claims.sessionSignIn()) {
	case twoFactorGateEnroll:
		return &TwoFactorRefusal{Code: base.ErrorCodeTwoFactorRequired, Message: TwoFactorRequiredMessage}
	case twoFactorGateStepUp:
		return &TwoFactorRefusal{Code: base.ErrorCodeTwoFactorStepUpRequired, Message: TwoFactorStepUpMessage}
	case twoFactorGateOpen:
	}

	return nil
}

// sessionProvedSecondFactor reports whether these claims satisfy the session
// half of the org two-factor requirement: the interactive session proved a
// second factor (Claims.MFA).
//
// Personal access tokens, MCP (OAuth) and evidence tokens and impersonation
// tokens are not interactive sign-ins: they keep the rule of spec
// 2026-12-13-10 (allowed when the user has a second factor), so they answer
// true. Missing claims answer false: the gate fails closed.
func (c *Claims) sessionProvedSecondFactor() bool {
	if c == nil {
		return false
	}

	return c.isDelegated() || c.MFA
}

// isDelegated reports whether these claims are not an interactive sign-in: a
// personal access token, an MCP (OAuth) or evidence token, or an impersonation
// token.
func (c *Claims) isDelegated() bool {
	return c != nil && (c.IsPAT() || c.IsNarrowCredential() || c.IsImpersonation())
}

// sessionSignIn is the sign-in the org requirements judge these claims on.
// Missing claims prove nothing.
func (c *Claims) sessionSignIn() sessionSignIn {
	if c == nil {
		return sessionSignIn{}
	}

	return sessionSignIn{
		at: c.AuthTime, mfa: c.sessionProvedSecondFactor(), method: c.SignInMethod, delegated: c.isDelegated(),
	}
}

// Paths a member blocked by the two-factor requirement may still reach,
// besides the ones the password rotation already exempts.
const (
	// PathTOTPSetup starts the TOTP enrollment.
	PathTOTPSetup = "/api/v1/auth/2fa/setup"
	// PathTOTPConfirm finishes it.
	PathTOTPConfirm = "/api/v1/auth/2fa/confirm"
	// PathPasskeyRegisterBegin starts a passkey registration.
	PathPasskeyRegisterBegin = "/api/v1/auth/passkeys/register/begin"
	// PathPasskeyRegisterFinish finishes it.
	PathPasskeyRegisterFinish = "/api/v1/auth/passkeys/register/finish"
	// PathPasskeys lists the caller's passkeys (the security page reads it).
	PathPasskeys = "/api/v1/auth/passkeys"
	// PathSwitchOrg moves the session to another org, which may not require 2FA.
	PathSwitchOrg = "/api/v1/auth/switch-org"
	// PathRevokeCurrentToken signs the current session out.
	PathRevokeCurrentToken = "/api/v1/auth/tokens/current"
	// PathPasskeyStepUpBegin starts the passkey step-up (spec 2026-12-20-02).
	PathPasskeyStepUpBegin = "/api/v1/auth/passkeys/step-up/begin"
	// PathPasskeyStepUpFinish finishes it and mints a session that proved it.
	PathPasskeyStepUpFinish = "/api/v1/auth/passkeys/step-up/finish"
	// PathTOTPStepUp proves the authenticator code on the current session and
	// mints one that carries it (spec 2026-12-29-05).
	PathTOTPStepUp = "/api/v1/auth/2fa/step-up"
	// PathSSOLink confirms the link of the account to a person of the identity
	// provider of an organization (spec 2026-12-31-01).
	PathSSOLink = ImpersonationPathSSOLink
)

// twoFactorExemptRoutes is the complete allowlist of the two-factor gate,
// written out like rotationExemptRoutes so widening it shows in a diff:
//
//   - /auth/me, logout and signing the current session out: discovering the
//     state and leaving it.
//   - the TOTP enrollment and passkey registration endpoints, plus the passkey
//     list the security page shows: the way out of the block.
//   - change-password: a user flagged for both must be able to do both.
//   - switch-org: a member of several orgs keeps using the ones that do not
//     require 2FA (listing them is part of /auth/me).
//   - the passkey and TOTP step-ups: the way out for a member whose session
//     did not prove their second factor (specs 2026-12-20-02, 2026-12-29-05).
//   - the link to an identity provider: the way in to an org that requires it,
//     for somebody whose session the org refuses.
//
//nolint:gochecknoglobals // Effectively a constant table; Go has no const slices.
var twoFactorExemptRoutes = []rotationExemptRoute{
	{http.MethodGet, PathMe},
	{http.MethodPost, PathLogout},
	{http.MethodDelete, PathRevokeCurrentToken},
	{http.MethodPost, PathTOTPSetup},
	{http.MethodPost, PathTOTPConfirm},
	{http.MethodPost, PathPasskeyRegisterBegin},
	{http.MethodPost, PathPasskeyRegisterFinish},
	{http.MethodGet, PathPasskeys},
	{http.MethodPost, PathChangePassword},
	{http.MethodPost, PathSwitchOrg},
	{http.MethodPost, PathPasskeyStepUpBegin},
	{http.MethodPost, PathPasskeyStepUpFinish},
	{http.MethodPost, PathTOTPStepUp},
	{http.MethodPost, PathSSOLink},
}

// IsTwoFactorEnrollmentExempt reports whether the request may proceed although
// the caller is blocked by the org's two-factor requirement. Same matching
// rules as IsPasswordRotationExempt: exact method and path, a trailing slash
// tolerated, OPTIONS always exempt.
func IsTwoFactorEnrollmentExempt(method, path string) bool {
	if method == http.MethodOptions {
		return true
	}

	normalized := path
	if len(normalized) > 1 {
		normalized = strings.TrimSuffix(normalized, "/")
	}

	for i := range twoFactorExemptRoutes {
		if twoFactorExemptRoutes[i].method == method && twoFactorExemptRoutes[i].path == normalized {
			return true
		}
	}

	return false
}
