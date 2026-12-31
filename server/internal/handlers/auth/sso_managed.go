package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/domainverify"
	"github.com/fclairamb/solidping/server/internal/email"
	"github.com/fclairamb/solidping/server/internal/handlers/base"
	"github.com/fclairamb/solidping/server/internal/i18n/recipient"
)

// Managed accounts (spec 2026-12-31-01): an organization that proved it owns a
// mail domain can manage its accounts. They then sign in with the connection of
// that organization only, on every organization they belong to.
//
// The rule is applied where a session is used (ManagedGate) and where one is
// opened, not in each way of signing in.

// ErrAccountManaged refuses what the holder of a managed account cannot decide.
var ErrAccountManaged = errors.New("the organization that manages this email domain decides this")

// ManagedError refuses a sign-in to an account of a managed domain that did not
// go through the connection of the organization that manages it.
type ManagedError struct {
	// Domain is the managed domain.
	Domain string
	// OrgName is the organization that manages it.
	OrgName string
	// Provider is the way in.
	Provider ProviderInfo
}

func (e *ManagedError) Error() string {
	return "the accounts of " + e.Domain + " sign in with the identity provider of their organization"
}

// Message is what the person reads. It does not name the organization: anybody
// can ask with an address of the domain.
func (e *ManagedError) Message() string {
	return "The accounts of " + e.Domain + " sign in with " + e.Provider.Name + ". " +
		"An owner of the organization can also sign in with a password and two-factor authentication, or a passkey."
}

// managedErrorResponse is the 403 of a ManagedError: an error, and the way in.
type managedErrorResponse struct {
	base.ErrorResponse

	Provider ProviderInfo `json:"provider"`
}

// ManagedExempt reports whether no organization manages the account, whatever
// its address: the provider of a customer would decide who runs the server.
func ManagedExempt(user *models.User) bool {
	return user == nil || user.SuperAdmin || user.Demo || user.IsServiceAccount()
}

// MailDomain returns the domain of an address as OrgDomain stores it, "" when
// there is none.
func MailDomain(address string) string {
	at := strings.LastIndex(address, "@")
	if at < 0 {
		return ""
	}

	name, err := domainverify.Normalize(address[at+1:])
	if err != nil {
		return ""
	}

	return name
}

// managedDomain returns the domain of the address when an organization manages
// it, nil otherwise.
func managedDomain(ctx context.Context, store db.Service, address string) (*models.OrgDomain, error) {
	name := MailDomain(address)
	if name == "" || isFreeMailDomain(name) {
		return nil, nil //nolint:nilnil // no domain to manage is a normal answer
	}

	domain, err := store.GetVerifiedOrgDomain(ctx, name)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil //nolint:nilnil // a domain nobody manages is a normal answer
	}

	if err != nil {
		return nil, fmt.Errorf("read who manages the domain: %w", err)
	}

	if domain.ManagedAt == nil {
		return nil, nil //nolint:nilnil // a domain nobody manages is a normal answer
	}

	return domain, nil
}

// managedError describes the way in to the accounts of a managed domain.
func managedError(ctx context.Context, store db.Service, domain *models.OrgDomain) error {
	org, err := store.GetOrganization(ctx, domain.OrganizationUID)
	if err != nil {
		return fmt.Errorf("read the organization that manages the domain: %w", err)
	}

	refused := &ManagedError{
		Domain: domain.Domain, OrgName: org.DisplayName(),
		Provider: ProviderInfo{Name: ssoFallbackLabel, Type: ssoProviderOrg},
	}

	connection, err := store.GetSSOConnection(ctx, domain.OrganizationUID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("read the identity provider of the domain: %w", err)
	}

	if err == nil && connection.Active() {
		refused.Provider.Name, refused.Provider.LoginURL = connection.Name, ConnectionLoginPath(connection.UID)
	}

	return refused
}

// RefuseManagedAddress refuses to create an account, or to give one an address,
// on a domain that an organization manages: its provider creates them.
func RefuseManagedAddress(ctx context.Context, store db.Service, address string) error {
	domain, err := managedDomain(ctx, store, address)
	if err != nil || domain == nil {
		return err
	}

	return managedError(ctx, store, domain)
}

// refuseManaged returns a ManagedError when the account belongs to a managed
// domain and the session was not opened with the connection of its
// organization, nor by one of its owners through ownerFallback.
//
// A delegated credential (API token, MCP grant, impersonation) keeps working,
// as with the requirement of an organization.
func (s *Service) refuseManaged(ctx context.Context, user *models.User, session sessionSignIn) error {
	if ManagedExempt(user) || session.delegated {
		return nil
	}

	domain, err := managedDomain(ctx, s.db, user.Email)
	if err != nil || domain == nil {
		return err
	}

	if connectionUID := methodConnection(session.method); connectionUID != "" {
		connection, connectionErr := s.db.GetSSOConnection(ctx, domain.OrganizationUID)
		if connectionErr != nil && !errors.Is(connectionErr, sql.ErrNoRows) {
			return fmt.Errorf("read the identity provider of the domain: %w", connectionErr)
		}

		if connectionErr == nil && connection.UID == connectionUID {
			return nil
		}
	}

	if s.ownerFallback(ctx, user, domain.OrganizationUID, session) {
		return nil
	}

	return managedError(ctx, s.db, domain)
}

// refuseManagedActor is refuseManaged for a session about to be opened, when
// the account is only known by its address.
func (s *Service) refuseManagedActor(ctx context.Context, actor sessionActor, session sessionSignIn) error {
	domain, err := managedDomain(ctx, s.db, actor.Email)
	if err != nil || domain == nil {
		return err
	}

	user, err := s.db.GetUser(ctx, actor.UID)
	if err != nil {
		return fmt.Errorf("load the user: %w", err)
	}

	return s.refuseManaged(ctx, user, session)
}

// offerManagedSignIn replaces the refusal of wrong credentials by the way in,
// for an address of a managed domain. Every address of the domain is answered
// the same, so it does not tell which ones have an account; a username would.
func (s *Service) offerManagedSignIn(ctx context.Context, identifier string, refusal error) error {
	if !errors.Is(refusal, ErrInvalidCredentials) || !strings.Contains(identifier, "@") {
		return refusal
	}

	if managed, ok := errors.AsType[*ManagedError](RefuseManagedAddress(ctx, s.db, identifier)); ok {
		return managed
	}

	return refusal
}

// managedBy returns the managed domain of the account, nil when nobody manages
// it. An owner of the organization is managed too.
func (s *Service) managedBy(ctx context.Context, user *models.User) (*models.OrgDomain, error) {
	if ManagedExempt(user) {
		return nil, nil //nolint:nilnil // nobody manages the account is a normal answer
	}

	return managedDomain(ctx, s.db, user.Email)
}

// managedSignIn returns the only way in of a managed account, nil when a
// password can open it: nobody manages it, or it belongs to an owner of the
// organization that does.
func (s *Service) managedSignIn(ctx context.Context, user *models.User) (*ManagedError, error) {
	domain, err := s.managedBy(ctx, user)
	if err != nil || domain == nil || s.ownsManagedDomain(ctx, user, domain) {
		return nil, err
	}

	err = managedError(ctx, s.db, domain)
	if managed, ok := errors.AsType[*ManagedError](err); ok {
		return managed, nil
	}

	return nil, err
}

// answerManagedReset answers a password reset request for a managed account: a
// new password would not open it, so the email says what does. It reports false
// for any other account.
func (s *Service) answerManagedReset(ctx context.Context, user *models.User) (bool, error) {
	managed, err := s.managedSignIn(ctx, user)
	if err != nil || managed == nil {
		return false, err
	}

	if overCap, capErr := s.bumpResetUserCounter(ctx, user.UID); capErr == nil && !overCap {
		s.sendAccountManaged(ctx, user, managed, &AccountManagedNotice{Reset: true})
	}

	return true, nil
}

// refuseManagedInvite refuses to accept an invitation in the place of the
// provider of a managed domain. invitee is nil when they have no account yet.
func (s *Service) refuseManagedInvite(
	ctx context.Context, invitee *models.User, address string, signIn sessionSignIn,
) error {
	if invitee == nil {
		return RefuseManagedAddress(ctx, s.db, address)
	}

	return s.refuseManaged(ctx, invitee, signIn)
}

// refuseManagedOrg refuses a managed account an organization of its own.
func (s *Service) refuseManagedOrg(ctx context.Context, userUID string) error {
	user, err := s.db.GetUser(ctx, userUID)
	if err != nil {
		return fmt.Errorf("load the user: %w", err)
	}

	domain, err := s.managedBy(ctx, user)
	if err != nil {
		return err
	}

	if domain != nil {
		return ErrAccountManaged
	}

	return nil
}

// MayManageAccounts reports whether the caller may decide who signs in to the
// accounts of a domain: their session comes from the connection, or from the
// fallback of an owner. The connection was tested before it was put in use. A
// super admin can always stop: they are the last way out when no owner can sign
// in.
func (s *Service) MayManageAccounts(ctx context.Context, connection *models.SSOConnection, stop bool) (bool, error) {
	claims, _ := ctx.Value(base.ContextKeyClaims).(*Claims)

	session := claims.sessionSignIn()
	if session.delegated || claims == nil {
		return false, nil
	}

	if connection != nil && methodConnection(session.method) == connection.UID {
		return true, nil
	}

	user, err := s.db.GetUser(ctx, claims.UserUID)
	if err != nil {
		return false, fmt.Errorf("load the user: %w", err)
	}

	if user.SuperAdmin && stop {
		return true, nil
	}

	return connection != nil && s.ownerFallback(ctx, user, connection.OrgUID(), session), nil
}

// AnnounceManaged tells the holders of these accounts that an organization
// manages them from now on. contact is who to ask.
func (s *Service) AnnounceManaged(
	ctx context.Context, domain *models.OrgDomain, users []*models.User, contact string,
) error {
	err := managedError(ctx, s.db, domain)

	managed, ok := errors.AsType[*ManagedError](err)
	if !ok {
		return err
	}

	for _, user := range users {
		s.sendAccountManaged(ctx, user, managed, &AccountManagedNotice{
			Owner: s.ownsManagedDomain(ctx, user, domain), Contact: contact,
		})
	}

	return nil
}

// AccountManagedNotice says why account-managed.html is sent.
type AccountManagedNotice struct {
	// Reset is an answer to a password reset request. The management starts
	// otherwise.
	Reset bool
	// Owner is true for an owner of the organization: a password with a second
	// factor still opens their account.
	Owner bool
	// Contact is who to ask, when the management starts.
	Contact string
}

// sendAccountManaged says how the holder of a managed account signs in: when
// the management starts, or instead of a password reset link.
func (s *Service) sendAccountManaged(
	ctx context.Context, user *models.User, managed *ManagedError, notice *AccountManagedNotice,
) {
	s.enqueueEmail(ctx, "", user.Email, email.TemplateAccountManaged, recipient.ForUser(user),
		AccountManagedEmailData(s.fullCfg.Server.BaseURL, managed, notice))
}

// AccountManagedEmailData is the view model of account-managed.html. The email
// preview builds its fixture through it.
func AccountManagedEmailData(baseURL string, managed *ManagedError, notice *AccountManagedNotice) map[string]any {
	loginURL := managed.Provider.LoginURL
	if loginURL == "" {
		loginURL = config.DashboardBasePath + "/login"
	}

	return map[string]any{
		"Reset": notice.Reset, "Owner": notice.Owner, "Contact": notice.Contact,
		"Domain": managed.Domain, "ManagerName": managed.OrgName,
		"Provider": managed.Provider.Name, "SignInURL": baseURL + loginURL,
	}
}

// refuseManagedAddressChange refuses a change of address by the holder of a
// managed account, one towards a managed domain, and one from a session that
// only opens an organization.
func (s *Service) refuseManagedAddressChange(
	ctx context.Context, user *models.User, claims *Claims, address string,
) error {
	if err := s.refuseLimitedChange(ctx, user, claims); err != nil {
		return err
	}

	current, err := s.managedBy(ctx, user)
	if err != nil {
		return err
	}

	// A super admin keeps the choice of their own address.
	if current == nil && !ManagedExempt(user) {
		current, err = managedDomain(ctx, s.db, address)
	}

	if err != nil {
		return err
	}

	if current != nil {
		return ErrAccountManaged
	}

	return nil
}

// ownsManagedDomain reports whether the user is an owner of the organization
// that manages the domain: they can still sign in with a password.
func (s *Service) ownsManagedDomain(ctx context.Context, user *models.User, domain *models.OrgDomain) bool {
	member, err := s.db.GetMemberByUserAndOrg(ctx, user.UID, domain.OrganizationUID)

	return err == nil && member != nil && member.Role == models.MemberRoleOwner
}

// ManagedGateRefusal is what a request is answered when its session cannot be
// used: 403, or 500 when nothing could be read.
type ManagedGateRefusal struct {
	Status  int
	Code    base.ErrorCode
	Message string
	Err     error
}

// ManagedGate refuses a request made with a session that the organization that
// manages the account does not accept. Unlike OrgGateForSlug, it does not
// depend on the organization the request is about, and leaves almost nothing
// open: see IsManagedExempt.
func (s *Service) ManagedGate(ctx context.Context, user *models.User, claims *Claims) *ManagedGateRefusal {
	err := s.refuseManaged(ctx, user, claims.sessionSignIn())
	if err == nil {
		return nil
	}

	if managed, ok := errors.AsType[*ManagedError](err); ok {
		return &ManagedGateRefusal{
			Status: http.StatusForbidden, Code: base.ErrorCodeSSORequired, Message: managed.Message(), Err: err,
		}
	}

	return &ManagedGateRefusal{
		Status: http.StatusInternalServerError, Code: base.ErrorCodeInternalError,
		Message: "Internal server error", Err: err,
	}
}

// managedExemptRoutes is the complete allowlist of ManagedGate: seeing why the
// session is refused, and leaving it.
//
//nolint:gochecknoglobals // Effectively a constant table; Go has no const slices.
var managedExemptRoutes = []rotationExemptRoute{
	{http.MethodGet, PathMe},
	{http.MethodPost, PathLogout},
	{http.MethodDelete, PathRevokeCurrentToken},
}

// IsManagedExempt reports whether a request may proceed with a session that
// ManagedGate refuses. Same matching rules as IsPasswordRotationExempt.
func IsManagedExempt(method, path string) bool {
	if method == http.MethodOptions {
		return true
	}

	if len(path) > 1 {
		path = strings.TrimSuffix(path, "/")
	}

	return slices.Contains(managedExemptRoutes, rotationExemptRoute{method, path})
}

// ManagedByInfo says which organization manages the account of the session.
type ManagedByInfo struct {
	Domain       string `json:"domain"`
	Organization string `json:"organization"`
	// Provider is the name of its identity provider.
	Provider string `json:"provider"`
	// Refused is true when the session was not opened with that provider: it
	// opens nothing, in any organization.
	Refused bool `json:"refused,omitempty"`
}

// describeManaged adds to the user info of a session who manages the account,
// and the way in when the session is refused.
func (s *Service) describeManaged(
	ctx context.Context, user *models.User, session sessionSignIn, info *UserInfo,
) {
	domain, err := s.managedBy(ctx, user)
	if err != nil || domain == nil {
		return // the gate answers for a failed read
	}

	managed, ok := errors.AsType[*ManagedError](managedError(ctx, s.db, domain))
	if !ok {
		return
	}

	info.ManagedBy = &ManagedByInfo{
		Domain: managed.Domain, Organization: managed.OrgName, Provider: managed.Provider.Name,
	}

	if s.refuseManaged(ctx, user, session) != nil {
		info.ManagedBy.Refused = true
		info.SSORequired = []ProviderInfo{managed.Provider}
	}
}

// writeManaged answers a ManagedError, ErrAccountManaged or ErrSSOSessionLimited.
// handled is false for any other error.
func writeManaged(
	handler *base.HandlerBase, writer http.ResponseWriter, req *http.Request, err error,
) (bool, error) {
	if managed, ok := errors.AsType[*ManagedError](err); ok {
		return true, handler.WriteJSON(writer, http.StatusForbidden, &managedErrorResponse{
			ErrorResponse: base.ErrorResponse{Title: managed.Message(), Code: string(base.ErrorCodeSSOSignInRequired)},
			Provider:      managed.Provider,
		})
	}

	if errors.Is(err, ErrSSOSessionLimited) {
		return true, handler.WriteErrorErr(writer, req, http.StatusForbidden, base.ErrorCodeSSOSessionLimited,
			SSOSessionLimitedMessage, err)
	}

	if errors.Is(err, ErrAccountManaged) {
		return true, handler.WriteErrorErr(writer, req, http.StatusForbidden, base.ErrorCodeAccountManaged,
			"The organization that manages this email domain decides this", err)
	}

	return false, nil
}

// redirectManaged sends the browser of a provider callback back to the sign-in
// page with the connection to use instead. handled is false for any other error.
func redirectManaged(writer http.ResponseWriter, req *http.Request, returnTo string, err error) bool {
	managed, ok := errors.AsType[*ManagedError](err)
	if !ok {
		return false
	}

	redirectWithOAuthError(
		writer, req, signInPage(returnTo, ""), string(base.ErrorCodeSSOSignInRequired), managed.Message())

	return true
}
