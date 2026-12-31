package auth

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

// The identity provider of an organization (spec 2026-12-31-01), seen from the
// sign-in side. Its settings and its OpenID Connect exchange are
// internal/handlers/sso.

const (
	// AuthMethodOrgOIDC is a sign-in with the identity provider of an
	// organization. It is never "oidc", the provider of the server: the provider
	// of one organization would satisfy the requirement of another.
	AuthMethodOrgOIDC = models.SignInMethodOrgOIDC

	// connectionSessionMax bounds a session opened with the connection of an
	// organization that sets no session length: the browser then goes through the
	// provider again, which is what ends the access of somebody disabled there.
	connectionSessionMax = 7 * 24 * time.Hour

	joinSourceOrgSSO = "org_sso"
)

// IsFreeMailDomain reports whether anybody can get an address on the domain.
func IsFreeMailDomain(domain string) bool {
	return isFreeMailDomain(domain)
}

// ConnectionLoginPath starts a sign-in with a connection.
func ConnectionLoginPath(connectionUID string) string {
	return "/api/v1/auth/sso/" + url.PathEscape(connectionUID) + "/login"
}

// NormalizeEmail returns an address as accounts store it, or ErrInvalidEmail.
func NormalizeEmail(raw string) (string, error) {
	return normalizeEmail(raw)
}

// connectionMethod is the sign-in method of a session opened with the
// connection of an organization: it says which one.
func connectionMethod(connectionUID string) string {
	return AuthMethodOrgOIDC + ":" + connectionUID
}

// methodConnection returns the connection a sign-in method names, "" for any
// other method.
func methodConnection(method string) string {
	method, _, _ = strings.Cut(method, "+")
	name, connectionUID, _ := strings.Cut(method, ":")

	if name != AuthMethodOrgOIDC {
		return ""
	}

	return connectionUID
}

// shownMethod is a sign-in method as people read it: without the connection.
func shownMethod(method string) string {
	connectionUID := methodConnection(method)
	if connectionUID == "" {
		return method
	}

	return strings.Replace(method, ":"+connectionUID, "", 1)
}

// orgConnection is what the connection of an organization says of the people
// who join it.
type orgConnection struct {
	role models.MemberRole
	auto bool
}

// WithConnection attests that the person signed in with the connection of the
// organization being joined, on a mail domain that this organization proved it
// owns: they join it with the role and the mode of the connection.
func WithConnection(connection *models.SSOConnection) LoginOption {
	return func(o *loginOptions) {
		o.method = connectionMethod(connection.UID)
		o.connection = &orgConnection{
			role: connection.JoinRole, auto: connection.JoinMode == models.SSOJoinAuto,
		}
	}
}

// joinByConnection admits somebody the connection of the organization signed
// in. nil leaves them a membership request: an admin approves each of them, or
// there is no seat left.
func (s *Service) joinByConnection(
	ctx context.Context, orgUID string, user *models.User, connection *orgConnection,
) (*models.OrganizationMember, error) {
	if !connection.auto {
		return nil, nil //nolint:nilnil // no membership is not an error here
	}

	if err := s.CheckMembershipSlot(ctx, orgUID); err != nil {
		slog.WarnContext(ctx, "single sign-on join blocked by the membership cap",
			"orgUID", orgUID, "userUID", user.UID, "error", err)

		return nil, nil //nolint:nilnil // no membership is not an error here
	}

	return s.createLoginMembership(ctx, orgUID, user, connection.role, "", joinSourceOrgSSO)
}

// capConnectionSession shortens a session opened with the connection of an
// organization to the session length of that organization, wherever the session
// is used.
func (s *Service) capConnectionSession(ctx context.Context, signIn sessionSignIn, expiresAt time.Time) time.Time {
	connectionUID := methodConnection(signIn.method)
	if connectionUID == "" || signIn.at == 0 {
		return expiresAt
	}

	longest := connectionSessionMax

	connection, err := s.db.GetSSOConnectionByUID(ctx, connectionUID)
	if err == nil && connection.OrgUID() != "" {
		if own := s.resolveSessionMaxDuration(ctx, connection.OrgUID()); own > 0 {
			longest = own
		}
	}

	if end := time.Unix(signIn.at, 0).Add(longest); end.Before(expiresAt) {
		return end
	}

	return expiresAt
}

// CreateSSOUser creates the account of somebody a connection signed in for the
// first time. The address is verified: that is what the provider vouches for.
func (s *Service) CreateSSOUser(
	ctx context.Context, connection *models.SSOConnection, address, name, avatarURL string,
) (*models.User, error) {
	address, err := normalizeEmail(address)
	if err != nil {
		return nil, err
	}

	user := models.NewUser(address)
	user.Name = name
	user.AvatarURL = avatarURL
	verifiedAt := user.CreatedAt
	user.EmailVerifiedAt = &verifiedAt

	method := signupMethodOIDC
	if connection.OrgUID() != "" {
		method = signupMethodOrgOIDC
	}

	if err := createUserAndCapture(ctx, s.db, user, method); err != nil {
		return nil, fmt.Errorf("failed to create user: %w", err)
	}

	return user, nil
}

// TakeOverUnverified gives an account whose address was never proved to the
// person who proved it now. Somebody else may have created it: everything that
// could let them back in is dropped first.
func (s *Service) TakeOverUnverified(ctx context.Context, user *models.User) error {
	tokens, err := s.db.ListUserTokens(ctx, user.UID)
	if err != nil {
		return fmt.Errorf("failed to list tokens: %w", err)
	}

	now := time.Now()
	if err = s.db.ResetUserAccess(ctx, user.UID, now); err != nil {
		return fmt.Errorf("failed to reset the account: %w", err)
	}

	for _, token := range tokens {
		if token.Type == models.TokenTypePAT {
			s.evictPAT(token.TokenHash)
			s.broadcastPATRevoked(ctx, token.TokenHash)
		}
	}

	s.purgePasswordResets(ctx, user.UID)

	fresh, err := s.db.GetUser(ctx, user.UID)
	if err != nil {
		return fmt.Errorf("failed to reload the account: %w", err)
	}

	*user = *fresh

	return nil
}

// ErrAddressTaken means that another account already has the address.
var ErrAddressTaken = ErrEmailAlreadyTaken

// MoveAddress gives an account the new address its provider sends.
func (s *Service) MoveAddress(ctx context.Context, user *models.User, address string) error {
	address, err := normalizeEmail(address)
	if err != nil {
		return err
	}

	if err = s.ensureEmailAvailable(ctx, user.UID, address); err != nil {
		return err
	}

	now := time.Now()

	err = s.db.UpdateUser(ctx, user.UID, &models.UserUpdate{Email: &address, EmailVerifiedAt: &now})
	if err != nil {
		if db.IsUniqueViolation(err) {
			return ErrAddressTaken
		}

		return fmt.Errorf("failed to update email: %w", err)
	}

	s.purgePasswordResets(ctx, user.UID)

	user.Email, user.EmailVerifiedAt = address, &now

	return nil
}

func (s *Service) dropToken(ctx context.Context, token *models.UserToken) error {
	if _, err := s.db.DeleteUserToken(ctx, token.UID); err != nil {
		return fmt.Errorf("failed to delete token: %w", err)
	}

	if token.Type == models.TokenTypePAT {
		s.evictPAT(token.TokenHash)
		s.broadcastPATRevoked(ctx, token.TokenHash)
	}

	return nil
}

// PostLoginRedirect returns where a sign-in may land: a path of this server, or
// the home page of the organization.
func PostLoginRedirect(ctx context.Context, raw, orgSlug string) string {
	return sanitizePostLoginRedirect(ctx, raw, orgSlug)
}

// RedirectSignInError sends the browser back to the sign-in page it came from,
// with the error to show.
func RedirectSignInError(
	writer http.ResponseWriter, req *http.Request, returnTo, orgSlug, code, description string,
) error {
	return redirectToSignIn(writer, req, returnTo, orgSlug, code, description)
}

// FinishSSO sends the browser of a completed sign-in to the dashboard.
func (s *Service) FinishSSO(
	writer http.ResponseWriter, req *http.Request, returnTo string, outcome *ProviderOutcome,
) error {
	return finishProviderCallback(writer, req, s.db, AuthMethodOrgOIDC, returnTo, outcome)
}
