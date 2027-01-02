// Package base provides common handler functionality for HTTP request handling.
package base

import (
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/errorreport"
)

// ErrorCode represents a machine-readable error code.
type ErrorCode string

// Standard error codes.
const (
	ErrorCodeInternalError    ErrorCode = "INTERNAL_ERROR"
	ErrorCodeValidationError  ErrorCode = "VALIDATION_ERROR"
	ErrorCodeNotFound         ErrorCode = "NOT_FOUND"
	ErrorCodeMethodNotAllowed ErrorCode = "METHOD_NOT_ALLOWED"
	ErrorCodeUnauthorized     ErrorCode = "UNAUTHORIZED"
	ErrorCodeForbidden        ErrorCode = "FORBIDDEN"
	ErrorCodeConflict         ErrorCode = "CONFLICT"
	// ErrorCodeTemplateCannotRun refuses enabling or running a check template
	// (spec 2026-12-17-30).
	ErrorCodeTemplateCannotRun ErrorCode = "TEMPLATE_CANNOT_RUN"
	// ErrorCodeTemplateHasLinkedChecks refuses changing the type of a
	// template that has linked checks (spec 2026-12-17-31).
	ErrorCodeTemplateHasLinkedChecks ErrorCode = "TEMPLATE_HAS_LINKED_CHECKS"
	// ErrorCodeTemplateSharingDisabled refuses sharing a check template on an
	// instance whose operator turned sharing off (spec 2026-12-17-32).
	ErrorCodeTemplateSharingDisabled ErrorCode = "TEMPLATE_SHARING_DISABLED"
	ErrorCodeOrganizationNotFound    ErrorCode = "ORGANIZATION_NOT_FOUND"
	ErrorCodeUserNotFound            ErrorCode = "USER_NOT_FOUND"
	ErrorCodeCheckNotFound           ErrorCode = "CHECK_NOT_FOUND"
	ErrorCodeIntegrationNotFound     ErrorCode = "INTEGRATION_NOT_FOUND"
	ErrorCodeInvalidCredentials      ErrorCode = "INVALID_CREDENTIALS"
	ErrorCodeInvalidToken            ErrorCode = "INVALID_TOKEN"
	ErrorCodeNoToken                 ErrorCode = "NO_TOKEN"
	ErrorCodeTokenNotFound           ErrorCode = "TOKEN_NOT_FOUND"
	ErrorCodeStatusPageNotFound      ErrorCode = "STATUS_PAGE_NOT_FOUND"
	// ErrorCodeStatusPageLocked accompanies the 401 a password-protected
	// status page answers with until the visitor unlocks it (spec
	// 2026-08-21-07). It is deliberately NOT ErrorCodeUnauthorized: status0
	// keys the unlock form off this exact code, and conflating it with a
	// session problem would send the visitor to a login page they have no
	// account for.
	ErrorCodeStatusPageLocked ErrorCode = "STATUS_PAGE_LOCKED"
	// ErrorCodeSubscriptionLinkExpired accompanies the 410 of a manage link of
	// a status page subscription past its expiry.
	ErrorCodeSubscriptionLinkExpired    ErrorCode = "SUBSCRIPTION_LINK_EXPIRED"
	ErrorCodeStatusPageSectionNotFound  ErrorCode = "STATUS_PAGE_SECTION_NOT_FOUND"
	ErrorCodeStatusPageResourceNotFound ErrorCode = "STATUS_PAGE_RESOURCE_NOT_FOUND"
	ErrorCodeCheckGroupNotFound         ErrorCode = "CHECK_GROUP_NOT_FOUND"
	ErrorCodeSeverityNotFound           ErrorCode = "SEVERITY_NOT_FOUND"
	ErrorCodeSeverityInUse              ErrorCode = "SEVERITY_IN_USE"
	ErrorCodeRegistrationDisabled       ErrorCode = "REGISTRATION_DISABLED"
	ErrorCodeEmailNotAllowed            ErrorCode = "EMAIL_NOT_ALLOWED"
	ErrorCodeRegistrationExpired        ErrorCode = "REGISTRATION_EXPIRED"
	ErrorCodeInvitationExpired          ErrorCode = "INVITATION_EXPIRED"
	ErrorCodeInvitationNotFound         ErrorCode = "INVITATION_NOT_FOUND"
	ErrorCodeTooManyInvitations         ErrorCode = "TOO_MANY_INVITATIONS"
	// ErrorCodeTooManyResults: a raw list read from the archive would hold more
	// results than the limit (spec 2026-11-28-02).
	ErrorCodeTooManyResults ErrorCode = "TOO_MANY_RESULTS"
	// ErrorCodeInviteLoginRequired: the invitation targets an existing account,
	// so it must be accepted by that account, signed in (spec 2026-10-16-06).
	ErrorCodeInviteLoginRequired ErrorCode = "INVITE_LOGIN_REQUIRED"
	// ErrorCodeInviteEmailMismatch: the signed-in caller is not the invitee.
	ErrorCodeInviteEmailMismatch       ErrorCode = "INVITE_EMAIL_MISMATCH"
	ErrorCodePasswordResetExpired      ErrorCode = "PASSWORD_RESET_EXPIRED"
	ErrorCodeMaintenanceWindowNotFound ErrorCode = "MAINTENANCE_WINDOW_NOT_FOUND"
	ErrorCodeSLONotFound               ErrorCode = "SLO_NOT_FOUND"
	ErrorCodeReportScheduleNotFound    ErrorCode = "REPORT_SCHEDULE_NOT_FOUND"
	ErrorCodeInvalid2FACode            ErrorCode = "INVALID_2FA_CODE"
	ErrorCodeInvalidRecoveryCode       ErrorCode = "INVALID_RECOVERY_CODE"
	ErrorCodeEmailInboxNotConfigured   ErrorCode = "EMAIL_INBOX_NOT_CONFIGURED"
	ErrorCodeEmailInboxDisabled        ErrorCode = "EMAIL_INBOX_DISABLED"
	ErrorCodeEmailInboxTestFailed      ErrorCode = "EMAIL_INBOX_TEST_FAILED"
	ErrorCodeEmailInboxNotAvailable    ErrorCode = "EMAIL_INBOX_NOT_AVAILABLE"
	ErrorCodeResultNotFound            ErrorCode = "RESULT_NOT_FOUND"
	ErrorCodeRateLimited               ErrorCode = "RATE_LIMITED"
	ErrorCodeConcurrencyLimited        ErrorCode = "CONCURRENCY_LIMITED"
	ErrorCodeRequestTimeout            ErrorCode = "REQUEST_TIMEOUT"
	ErrorCodeInvalidAutoJoinRegex      ErrorCode = "INVALID_AUTO_JOIN_REGEX"
	ErrorCodeAlreadyAMember            ErrorCode = "ALREADY_A_MEMBER"
	ErrorCodeRequestPending            ErrorCode = "REQUEST_PENDING"
	ErrorCodeRequestNotFound           ErrorCode = "REQUEST_NOT_FOUND"
	ErrorCodeRequestCooldownActive     ErrorCode = "REQUEST_COOLDOWN_ACTIVE"
	ErrorCodeOrgNotAcceptingRequests   ErrorCode = "ORG_NOT_ACCEPTING_REQUESTS"
	ErrorCodeDependencyCycle           ErrorCode = "DEPENDENCY_CYCLE"
	ErrorCodeDependencySelf            ErrorCode = "DEPENDENCY_SELF"
	ErrorCodeDependencyCrossOrg        ErrorCode = "DEPENDENCY_CROSS_ORG"
	ErrorCodeDependencyNotFound        ErrorCode = "DEPENDENCY_NOT_FOUND"
	ErrorCodeDependencyDuplicate       ErrorCode = "DEPENDENCY_DUPLICATE"
	ErrorCodeDependencyInvalidKind     ErrorCode = "DEPENDENCY_INVALID_KIND"
	ErrorCodeEntitlementExceeded       ErrorCode = "ENTITLEMENT_EXCEEDED"
	ErrorCodeQuotaExceeded             ErrorCode = "QUOTA_EXCEEDED"
	ErrorCodePasskeyNotFound           ErrorCode = "PASSKEY_NOT_FOUND"
	ErrorCodePasskeyVerificationFailed ErrorCode = "PASSKEY_VERIFICATION_FAILED"
	ErrorCodePasskeySessionExpired     ErrorCode = "PASSKEY_SESSION_EXPIRED"
	ErrorCodePasskeyLastAuthMethod     ErrorCode = "PASSKEY_LAST_AUTH_METHOD"
	ErrorCodeWebAuthnNotConfigured     ErrorCode = "WEBAUTHN_NOT_CONFIGURED"
	ErrorCodeChannelNotConnected       ErrorCode = "CHANNEL_NOT_CONNECTED"
	// Public check tools (POST /api/v1/tools/run, spec 2026-10-14-02).
	ErrorCodeTargetNotAllowed ErrorCode = "TARGET_NOT_ALLOWED"
	ErrorCodeInvalidTarget    ErrorCode = "INVALID_TARGET"
	ErrorCodeResolveFailed    ErrorCode = "RESOLVE_FAILED"
	ErrorCodeTimeout          ErrorCode = "TIMEOUT"
	ErrorCodeServiceBusy      ErrorCode = "SERVICE_BUSY"
	// ErrorCodeInvalidCurrentPassword is returned by POST /api/v1/auth/change-password
	// when the supplied currentPassword does not match the stored hash. It is
	// deliberately distinct from INVALID_CREDENTIALS so the dashboard can point
	// the error at the current-password field instead of the whole form.
	ErrorCodeInvalidCurrentPassword ErrorCode = "INVALID_CURRENT_PASSWORD"
	// ErrorCodePasswordChangeRequired accompanies the 403 every authenticated
	// surface returns while the caller's account carries
	// users.must_change_password (spec 2026-08-23-04). It is deliberately NOT
	// ErrorCodeForbidden: a client that cannot tell the two apart shows a dead
	// "Permission denied" screen, when the correct behavior is to route the
	// user to the password-rotation form — which is still reachable and is the
	// one action that clears the condition.
	ErrorCodePasswordChangeRequired ErrorCode = "PASSWORD_CHANGE_REQUIRED"
	// ErrorCodeTwoFactorRequired accompanies the 403 a member without a second
	// factor gets on an organization that requires two-factor authentication
	// (spec 2026-12-13-10). Like PASSWORD_CHANGE_REQUIRED it is not FORBIDDEN:
	// the client routes the user to the enrolment page, which stays reachable.
	ErrorCodeTwoFactorRequired ErrorCode = "TWO_FACTOR_REQUIRED"
	// ErrorCodeTwoFactorStepUpRequired accompanies the 403 a member who has a
	// second factor gets on an organization that requires two-factor
	// authentication, when the session did not prove one (a password, LDAP or
	// federated sign-in, or a session opened before the factor was enrolled).
	// The client asks for the passkey (POST /auth/passkeys/step-up/begin and
	// /finish) or the authenticator code (POST /auth/2fa/step-up), which mints
	// a session that proved it (specs 2026-12-20-02 and 2026-12-29-05).
	ErrorCodeTwoFactorStepUpRequired ErrorCode = "TWO_FACTOR_STEP_UP_REQUIRED"
	// ErrorCodeTwoFactorRequiredForActor is the 409 an admin gets when turning
	// on the org's two-factor requirement without a second factor of their own:
	// they would lock themselves out.
	ErrorCodeTwoFactorRequiredForActor ErrorCode = "TWO_FACTOR_REQUIRED_FOR_ACTOR"
	// ErrorCodeTwoFactorEnforcedByServer is the 409 an admin gets when turning
	// the org's two-factor requirement off while the server-wide switch
	// (auth.require_two_factor) enforces it.
	ErrorCodeTwoFactorEnforcedByServer ErrorCode = "TWO_FACTOR_ENFORCED_BY_SERVER"
	// ErrorCodeSSORequired accompanies the 403 a session gets on an organization
	// that requires single sign-on, when it was not opened with one of the
	// organization's providers (spec 2026-12-30-02). The client asks to sign in
	// again with one of the providers listed in ssoRequired of GET /auth/me.
	ErrorCodeSSORequired ErrorCode = "SSO_REQUIRED"
	// ErrorCodeSSORequiredForActor is the 409 an admin gets when requiring a
	// provider they are not signed in with: they would lock themselves out.
	ErrorCodeSSORequiredForActor ErrorCode = "SSO_REQUIRED_FOR_ACTOR"
	// ErrorCodeSSORequiredForToken is the 403 answered when an API token (or an
	// OAuth grant) is created for an organization that requires single sign-on,
	// from anything but a session the organization accepts. It is not
	// SSO_REQUIRED: the token may be for another organization than the session's.
	ErrorCodeSSORequiredForToken ErrorCode = "SSO_REQUIRED_FOR_TOKEN"
	// ErrorCodeSSOSignInRequired is the 403 a refused sign-in, sign-up or
	// invitation gets when an organization manages the domain of the address
	// (spec 2026-12-31-01): the account signs in with the identity provider of
	// that organization, named in the provider field of the body. It is not
	// SSO_REQUIRED, which is about a session that exists.
	ErrorCodeSSOSignInRequired ErrorCode = "SSO_SIGN_IN_REQUIRED"
	// ErrorCodeSSOSessionLimited is the 403 a session opened with the identity
	// provider of an organization gets outside this organization, and on the
	// settings of the account, when the address of the account is not on a domain
	// of the organization (spec 2026-12-31-01). limitedTo of GET /auth/me names
	// the organization.
	ErrorCodeSSOSessionLimited ErrorCode = "SSO_SESSION_LIMITED"
	// ErrorCodeAccountManaged is the 403 answered to somebody who changes what
	// the organization that manages their account decides: its address, or having
	// an organization of its own.
	ErrorCodeAccountManaged ErrorCode = "ACCOUNT_MANAGED"
	// ErrorCodeMemberDeprovisioned is the 409 answered when somebody the
	// organization's identity provider removed over SCIM would become a member
	// again (spec 2026-12-30-03): it has to give them access back itself.
	ErrorCodeMemberDeprovisioned ErrorCode = "MEMBER_DEPROVISIONED"
	// ErrorCodeTeamManagedBySCIM is the 409 answered when the name or the
	// members of a team are changed here while the identity provider manages them.
	ErrorCodeTeamManagedBySCIM ErrorCode = "TEAM_MANAGED_BY_SCIM"
	// ErrorCodeSCIMUnavailable is the 403 answered on the hosted service to an
	// organization without a verified domain: its identity provider would decide
	// for people the organization proved nothing about.
	ErrorCodeSCIMUnavailable ErrorCode = "SCIM_UNAVAILABLE"
	// ErrorCodeDomainHeld is the 409 answered when another organization still
	// proves the mail domain that this one tries to verify.
	ErrorCodeDomainHeld ErrorCode = "DOMAIN_HELD"
	// ErrorCodeDomainManaged is the 409 answered to somebody who removes a mail
	// domain, or the connection its accounts sign in with, while the
	// organization manages them.
	ErrorCodeDomainManaged ErrorCode = "DOMAIN_MANAGED"
	// ErrorCodeConnectionRequired is the 409 answered when an organization
	// deletes the identity provider that its members must sign in with.
	ErrorCodeConnectionRequired ErrorCode = "CONNECTION_REQUIRED"
	// ErrorCodeDemoReadOnly accompanies the 403 a shared public-demo session
	// gets for anything outside its four-route write allowlist (spec
	// 2026-09-06-02). Deliberately NOT ErrorCodeForbidden: a client that
	// cannot tell the two apart renders the dead "Permission denied" page,
	// when the correct behavior is a toast saying the demo is read-only and
	// offering sign-up — the session is perfectly valid, it is the demo that
	// is bounded.
	ErrorCodeDemoReadOnly ErrorCode = "DEMO_READ_ONLY"
	// ErrorCodeEvidenceTokenForbidden accompanies the 403 an evidence token
	// (a PAT with the evidence:read scope, spec 2026-12-16-33) gets on any
	// route outside the evidence API. 403 and not 401: the token is valid, the
	// route is not for it.
	ErrorCodeEvidenceTokenForbidden ErrorCode = "EVIDENCE_TOKEN_FORBIDDEN"
	// ErrorCodeImpersonationForbidden accompanies the 403 a super admin gets
	// for anything an impersonation token must never do (spec 2026-09-29-03):
	// change the target's credentials, mint a token or a session for them, or
	// impersonate again. Distinct from ErrorCodeForbidden so the dashboard can
	// explain it rather than render a dead "Permission denied".
	ErrorCodeImpersonationForbidden ErrorCode = "IMPERSONATION_FORBIDDEN"
	// ErrorCodeLocalLoginDisabled accompanies the 403 of a password login,
	// sign-up, password reset or password change while local login is
	// switched off (auth.local_login.enabled=false, spec 2026-11-21-02).
	ErrorCodeLocalLoginDisabled ErrorCode = "LOCAL_LOGIN_DISABLED"
	// ErrorCodeEmailNotConfirmed accompanies the 403 of a password login whose
	// address and password are those of a sign-up still waiting for its email
	// confirmation (spec 2026-12-25-02).
	ErrorCodeEmailNotConfirmed ErrorCode = "EMAIL_NOT_CONFIRMED"
	// ErrorCodeRegistrationPasswordRequired accompanies the 403 of a sign-up
	// confirmation that comes from another browser than the sign-up, without the
	// password chosen there or with a wrong one (spec 2026-12-31-05).
	ErrorCodeRegistrationPasswordRequired ErrorCode = "REGISTRATION_PASSWORD_REQUIRED"
	// ErrorCodePATForbidden accompanies the 403 a personal access token gets
	// for anything outside its org binding (spec 2026-10-28-01): opening a
	// session, approving a device grant, or changing a sign-in factor. The
	// CLI reads it to tell the user to create a token in the target org or
	// to log in interactively.
	ErrorCodePATForbidden ErrorCode = "PAT_FORBIDDEN"
	// ErrorCodeReauthenticationRequired accompanies the 403 an account
	// without a password gets when it tries to add a sign-in factor (2FA,
	// passkey, first password) from a session whose sign-in is more than 10
	// minutes old (spec 2026-10-31-02). The dashboard sends the user through
	// a fresh sign-in.
	ErrorCodeReauthenticationRequired ErrorCode = "REAUTHENTICATION_REQUIRED"
	// ErrorCodeInvalidSetupToken is returned by POST /auth/2fa/confirm when
	// the setupToken from POST /auth/2fa/setup is missing, expired, or does
	// not match the pending secret. The client restarts the setup.
	ErrorCodeInvalidSetupToken ErrorCode = "INVALID_SETUP_TOKEN"
)

// ContextKey is the type used for context keys in middleware and handlers.
type ContextKey string

// Context keys for middleware-stored values.
const (
	// ContextKeyUser is the context key for the authenticated user.
	ContextKeyUser ContextKey = "user"
	// ContextKeyOrganization is the context key for the current organization.
	ContextKeyOrganization ContextKey = "organization"
	// ContextKeyClaims is the context key for the JWT claims.
	ContextKeyClaims ContextKey = "claims"
)

// MemberDeprovisionedMessage is the human half of MEMBER_DEPROVISIONED.
const MemberDeprovisionedMessage = "The identity provider of this organization removed this person. " +
	"Give them access again from there."

// HandlerBase provides common functionality for HTTP handlers.
type HandlerBase struct {
	cfg    *config.Config
	logger *slog.Logger // nil: slog.Default()
}

// NewHandlerBase creates a new HandlerBase with the given configuration.
func NewHandlerBase(cfg *config.Config) HandlerBase {
	return HandlerBase{cfg: cfg}
}

// TrustedProxies returns the number of trusted reverse-proxy hops, read live
// from the configuration. 0, trust no forwarding header, without one.
func (h *HandlerBase) TrustedProxies() int {
	if h.cfg == nil {
		return 0
	}

	return h.cfg.Server.RateLimiting.TrustedProxies
}

// ErrorResponse represents a standard error response.
type ErrorResponse struct {
	Title         string `json:"title"`
	Code          string `json:"code,omitempty"`
	Detail        string `json:"detail,omitempty"`
	InternalError string `json:"internalError,omitempty"`
	Source        string `json:"source,omitempty"`
}

// ValidationError represents a validation error response.
type ValidationError struct {
	Title  string                 `json:"title"`
	Code   string                 `json:"code,omitempty"`
	Fields []ValidationErrorField `json:"fields"`
}

// ValidationSeverity ranks a single validation finding.
//
// The zero value is the empty string, which every consumer must read as
// SeverityError: the field was added to a wire shape that predates it, and an
// old producer that omits it is always reporting a blocking error.
type ValidationSeverity string

const (
	// SeverityError is a blocking finding: the payload is refused.
	SeverityError ValidationSeverity = "error"
	// SeverityWarning is advisory — the payload is accepted, but the caller is
	// told something about it they probably want to know.
	SeverityWarning ValidationSeverity = "warning"
	// SeverityInfo is purely informational and never implies a problem.
	SeverityInfo ValidationSeverity = "info"
)

// ValidationErrorField represents a single field validation finding.
//
// Severity and Code are optional on the wire and were added by spec
// 2026-08-26-05. An entry without a Severity is an error (see
// ValidationSeverity), which keeps every pre-existing producer correct
// without touching it.
type ValidationErrorField struct {
	Name    string `json:"name"`
	Message string `json:"message"`
	// Severity ranks the finding. Empty means "error".
	Severity ValidationSeverity `json:"severity,omitempty"`
	// Code is a stable, machine-readable identifier for the rule that
	// produced this finding (e.g. "SLUG_TAKEN"). Empty when the producer
	// has no code to offer; clients must fall back to Name + Message.
	Code string `json:"code,omitempty"`
	// Rule names the specific rule behind an INVALID_CONFIG finding
	// ("required"), for clients that translate the message. Empty when the
	// rule has no identifier yet; clients fall back to Message.
	Rule string `json:"rule,omitempty"`
}

// IsError reports whether the finding blocks. Absent severity means error.
func (f *ValidationErrorField) IsError() bool {
	return f.Severity == "" || f.Severity == SeverityError
}

// WriteJSON writes a JSON response with the given status code.
func (h *HandlerBase) WriteJSON(w http.ResponseWriter, status int, data interface{}) error {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)

	return json.NewEncoder(w).Encode(data)
}

// writeJSONError writes an error response. The text of internalErr goes in the
// detail field, except on a 500: the text of an unexpected error can name
// tables, paths and internal addresses, in every run mode. ReportInternalError
// writes it to the log instead.
func (h *HandlerBase) writeJSONError(
	writer http.ResponseWriter, status int, code ErrorCode, message string, internalErr error,
) error {
	errResp := ErrorResponse{
		Code:  string(code),
		Title: message,
	}

	if internalErr != nil && status != http.StatusInternalServerError {
		errResp.Detail = internalErr.Error()
	}

	return h.WriteJSON(writer, status, errResp)
}

// WriteValidationError writes a validation error response.
func (h *HandlerBase) WriteValidationError(
	writer http.ResponseWriter, message string, details []ValidationErrorField,
) error {
	resp := ValidationError{
		Title:  message,
		Code:   string(ErrorCodeValidationError),
		Fields: details,
	}

	return h.WriteJSON(writer, http.StatusUnprocessableEntity, resp)
}

// WriteError writes an error response without an internal error. It never
// reports to Sentry: it carries no error to report, and every caller uses it
// for an expected, client-visible outcome.
func (h *HandlerBase) WriteError(w http.ResponseWriter, status int, code ErrorCode, message string) error {
	return h.writeJSONError(w, status, code, message, nil)
}

// WriteErrorErr writes an error response with an internal error. The request is
// required because a 5xx written this way is a server fault and is reported to
// Sentry on the request-scoped hub; 4xx statuses are client faults and never
// produce an event. The text of the error is the detail of the response, except
// on a 500, where it is only logged.
func (h *HandlerBase) WriteErrorErr(
	writer http.ResponseWriter, request *http.Request,
	status int, code ErrorCode, message string, internalErr error,
) error {
	switch {
	case status == http.StatusInternalServerError:
		h.ReportInternalError(request, internalErr)
	case status > http.StatusInternalServerError:
		errorreport.CaptureOnRequest(request, internalErr)
	}

	return h.writeJSONError(writer, status, code, message, internalErr)
}

// ReportInternalError reports the error behind a 500 to Sentry and writes it to
// the log. The response does not hold its text, so without Sentry the log is the
// only place where an operator can read it. The path is logged without the
// query, like the access log does: a query can hold a token.
func (h *HandlerBase) ReportInternalError(req *http.Request, err error) {
	errorreport.CaptureOnRequest(req, err)

	h.log().ErrorContext(req.Context(), "Internal error, answering 500",
		"method", req.Method, "path", req.URL.Path, "error", err)
}

// WriteInternalError writes a 500 internal server error response, without the
// text of the error, and reports the error to Sentry on the request-scoped hub
// and to the log.
//
// Reporting is deliberately not opt-in: this is the single funnel for "the
// server broke", so taking the request is what makes every 500 visible without
// each new handler having to remember. When no hub is on the context (a unit
// test, a non-HTTP caller) the capture is a silent no-op.
//
// Two kinds of error are not server faults and answer otherwise: the echo of
// the request's own context having ended (504 or 499, see EndedContextStatus;
// middleware.RequestTimeout logs the 504), and a slow or restarting database
// (503).
func (h *HandlerBase) WriteInternalError(writer http.ResponseWriter, req *http.Request, err error) error {
	switch EndedContextStatus(req.Context(), err) {
	case http.StatusGatewayTimeout:
		return h.WriteJSON(writer, http.StatusGatewayTimeout, RequestTimeoutResponse(req.Context()))
	case StatusClientClosedRequest:
		writer.WriteHeader(StatusClientClosedRequest)

		return nil
	}

	if kind := TransientDBErrorKind(err); kind != "" {
		h.log().WarnContext(req.Context(), "Database unavailable or too slow, answering 503",
			"kind", kind, "path", req.URL.Path)
		writer.Header().Set("Retry-After", strconv.Itoa(transientRetryAfterSeconds))

		// No detail: the text of a connection error holds the address of the
		// database, and this also answers unauthenticated endpoints.
		return h.WriteError(
			writer,
			http.StatusServiceUnavailable,
			ErrorCodeServiceBusy,
			"The service is busy, please try again in a few seconds",
		)
	}

	h.ReportInternalError(req, err)

	return h.WriteError(writer, http.StatusInternalServerError, ErrorCodeInternalError, "Internal server error")
}

// log returns the logger of the handler.
func (h *HandlerBase) log() *slog.Logger {
	if h.logger != nil {
		return h.logger
	}

	return slog.Default()
}

// ExtractRemoteAddr extracts the caller's IP address from a request for
// display/forensics purposes (e.g. auth session history, heartbeat caller
// metadata). It follows X-Forwarded-For -> X-Real-IP -> RemoteAddr, trusting
// proxy headers unconditionally.
//
// This is NOT suitable for anything that counts or refuses requests (rate
// limits, attempt budgets): any client can spoof these headers unless a trusted
// proxy strips or overwrites them first, and the RemoteAddr fallback keeps its
// port, so every connection looks like a new address. Use
// ExtractTrustedClientIP there.
func ExtractRemoteAddr(req *http.Request) string {
	// Try X-Forwarded-For header first (common in reverse proxy setups)
	if xff := req.Header.Get("X-Forwarded-For"); xff != "" {
		if ips := strings.Split(xff, ","); len(ips) > 0 {
			return strings.TrimSpace(ips[0])
		}
	}

	// Try X-Real-IP header
	if xri := req.Header.Get("X-Real-IP"); xri != "" {
		return xri
	}

	// Fall back to RemoteAddr from the connection
	if req.RemoteAddr != "" {
		return req.RemoteAddr
	}

	return "unknown"
}

// ExtractIPFromXFF parses X-Forwarded-For and returns the real client IP.
// Each proxy hop appends the peer address it accepted the connection from,
// so with N trusted hops the client is the Nth entry from the right —
// parts[len(parts)-trustedProxies] (0-indexed). When the header carries
// fewer entries than trusted hops (e.g. a single-entry header behind one
// proxy that overwrote a client-supplied value), the left-most entry is the
// best available answer, so the index is clamped to 0.
func ExtractIPFromXFF(xff string, trustedProxies int) string {
	if trustedProxies <= 0 {
		return ""
	}
	parts := strings.Split(xff, ",")
	idx := len(parts) - trustedProxies
	if idx < 0 {
		idx = 0
	}
	return strings.TrimSpace(parts[idx])
}

// ExtractTrustedClientIP returns the client IP, respecting the configured
// TrustedProxies count (config.RateLimitConfig). Unlike ExtractRemoteAddr it
// never trusts a forwarding header sent by an untrusted peer, so it is the one
// to use for anything shown to a user as a security signal.
//
// Trust model: setting TrustedProxies > 0 asserts that the deployment sits
// behind that many proxy hops which *strip or overwrite* client-supplied
// X-Forwarded-For / X-Real-IP headers (traefik and most managed ingresses
// do; verify before enabling behind a bare ALB or default nginx). X-Real-IP
// is only consulted when X-Forwarded-For is absent entirely — a present but
// unparsable XFF falls through to RemoteAddr, never to the equally
// client-controllable X-Real-IP.
func ExtractTrustedClientIP(req *http.Request, trustedProxies int) string {
	if trustedProxies > 0 {
		if xff := req.Header.Get("X-Forwarded-For"); xff != "" {
			if ip := ExtractIPFromXFF(xff, trustedProxies); ip != "" {
				return ip
			}
		} else if xri := req.Header.Get("X-Real-IP"); xri != "" {
			return strings.TrimSpace(xri)
		}
	}

	host, _, err := net.SplitHostPort(req.RemoteAddr)
	if err != nil {
		return req.RemoteAddr
	}
	return host
}
