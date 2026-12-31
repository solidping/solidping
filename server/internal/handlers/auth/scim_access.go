package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/email"
	"github.com/fclairamb/solidping/server/internal/i18n/recipient"
)

// SCIM provisioning (spec 2026-12-30-03): what the identity provider of an
// organization decides about its members, seen from the sign-in side. The SCIM
// API itself is internal/handlers/scim.

// signupMethodSCIM is the signup method of the accounts an identity provider
// creates over SCIM.
const signupMethodSCIM = "scim"

// deprovisioned reports whether the organization's identity provider took the
// access of this person away: a sign-in then ends without a membership.
func (s *Service) deprovisioned(ctx context.Context, orgUID string, user *models.User) (bool, error) {
	err := db.CheckNotDeprovisioned(ctx, s.db, orgUID, user)
	if errors.Is(err, db.ErrDeprovisioned) {
		slog.InfoContext(ctx, "login refused by the org: deprovisioned by its identity provider",
			"orgUID", orgUID, "userUID", user.UID)

		return true, nil
	}

	return false, err
}

// ErrOutsideDomains refuses to give access to somebody the organization proved
// nothing about, on a server it shares with others.
var ErrOutsideDomains = errors.New("the address is outside the verified domains of the organization")

// ProvisionAccount returns the account of an address the identity provider of
// an organization sent, creating it when there is none.
//
// The provider decides for the domains the organization proved, on any server.
// For the others, a self-hosted server trusts it, and the hosted service only
// lets it manage the people who agreed to join (see joinedBefore).
func (s *Service) ProvisionAccount(ctx context.Context, orgUID, address, name string) (*models.User, error) {
	address, err := normalizeEmail(address)
	if err != nil {
		return nil, err
	}

	user, err := s.db.GetUserByEmail(ctx, address)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("failed to get user by email: %w", err)
	}

	if err != nil {
		user = nil
	}

	own, err := s.provedDomain(ctx, orgUID, address)
	if err != nil {
		return nil, err
	}

	// First, and the same answer whether the account exists or not.
	if !own && s.fullCfg.Deployment.Mode == config.DeploymentModeSaaS {
		joined, joinedErr := s.joinedBefore(ctx, orgUID, user)
		if joinedErr != nil {
			return nil, joinedErr
		}

		if !joined {
			return nil, ErrOutsideDomains
		}
	}

	if user != nil {
		return user, s.linkProvisioned(ctx, user, own)
	}

	if !own {
		if err = RefuseManagedAddress(ctx, s.db, address); err != nil {
			return nil, err
		}
	}

	user = models.NewUser(address)
	user.Name = name
	// The identity provider vouches for the address, as it does at sign-in.
	verifiedAt := user.CreatedAt
	user.EmailVerifiedAt = &verifiedAt

	if err = createUserAndCapture(ctx, s.db, user, signupMethodSCIM); err != nil {
		return nil, fmt.Errorf("failed to create user: %w", err)
	}

	return user, nil
}

// provedDomain reports whether the organization proved the domain of the address.
func (s *Service) provedDomain(ctx context.Context, orgUID, address string) (bool, error) {
	name := MailDomain(address)
	if name == "" {
		return false, nil
	}

	domain, err := s.db.GetVerifiedOrgDomain(ctx, name)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}

	if err != nil {
		return false, fmt.Errorf("failed to read who proved the domain: %w", err)
	}

	return domain.OrganizationUID == orgUID, nil
}

// joinedBefore reports whether the person is a member of the organization, or
// was one until its identity provider removed them: only the provider can let
// those back in, an invitation cannot (see db.CheckNotDeprovisioned).
func (s *Service) joinedBefore(ctx context.Context, orgUID string, user *models.User) (bool, error) {
	if user == nil {
		return false, nil
	}

	_, err := s.db.GetMemberByUserAndOrg(ctx, user.UID, orgUID)
	if err == nil {
		return true, nil
	}

	if !errors.Is(err, sql.ErrNoRows) {
		return false, fmt.Errorf("failed to get the member: %w", err)
	}

	_, err = s.db.GetSCIMUserByAccount(ctx, orgUID, user.UID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}

	return err == nil, err
}

// linkProvisioned checks that an identity provider can manage this account in
// its organization. Anybody can type an address they do not own, and the link
// gives access: an address that was never verified is refused, unless the
// organization proved the domain. Its account is then emptied of every way in
// first, as a sign-in with the provider does (see TakeOverUnverified).
func (s *Service) linkProvisioned(ctx context.Context, user *models.User, own bool) error {
	if err := refuseServiceAccount(user); err != nil {
		return err
	}

	if user.Demo {
		return ErrServiceAccount
	}

	if emailAdmits(user) {
		return nil
	}

	// An organization never takes over the account that runs the server.
	if !own || user.SuperAdmin {
		return ErrEmailNotVerified
	}

	slog.InfoContext(ctx, "SCIM: an account of the domain never verified its address, its ways in are dropped",
		"userUID", user.UID)

	return s.TakeOverUnverified(ctx, user)
}

// RevokeOrgTokens deletes every token of the account on one organization: API
// tokens, sessions and OAuth grants. On the other organizations, it ends the
// sessions that the identity provider of this one opened, and all of them when
// this one manages the account: whoever leaves the company may not keep one
// open. The API tokens of the other organizations stay. The API tokens leave
// the cache at once, so access ends with the call.
func (s *Service) RevokeOrgTokens(ctx context.Context, orgUID, userUID string) error {
	tokens, err := s.db.ListUserTokens(ctx, userUID)
	if err != nil {
		return fmt.Errorf("failed to list tokens: %w", err)
	}

	endsHere, err := s.sessionsEndedBy(ctx, orgUID, userUID)
	if err != nil {
		return err
	}

	for _, token := range tokens {
		onOrg := token.OrganizationUID != nil && *token.OrganizationUID == orgUID

		if !onOrg && (token.Type != models.TokenTypeRefresh || !endsHere(token)) {
			continue
		}

		if err := s.dropToken(ctx, token); err != nil {
			return err
		}
	}

	return nil
}

// sessionsEndedBy tells which sessions of the account end, on every
// organization, when the identity provider of orgUID removes the person: all of
// them when this organization manages the account, otherwise those that its
// connection opened.
func (s *Service) sessionsEndedBy(
	ctx context.Context, orgUID, userUID string,
) (func(session *models.UserToken) bool, error) {
	user, err := s.db.GetUser(ctx, userUID)
	if err != nil {
		return nil, fmt.Errorf("failed to load the user: %w", err)
	}

	managed, err := s.managedBy(ctx, user)
	if err != nil {
		return nil, err
	}

	if managed != nil && managed.OrganizationUID == orgUID {
		return func(*models.UserToken) bool { return true }, nil
	}

	connection, err := s.db.GetSSOConnection(ctx, orgUID)
	if errors.Is(err, sql.ErrNoRows) {
		return func(*models.UserToken) bool { return false }, nil
	}

	if err != nil {
		return nil, fmt.Errorf("failed to read the identity provider: %w", err)
	}

	return func(session *models.UserToken) bool {
		return methodConnection(signInOf(session).method) == connection.UID
	}, nil
}

// SCIMNotice is an email to the people in charge of an organization about
// something its identity provider did, or asked for and was refused.
type SCIMNotice struct {
	// Refused is true when the removal was refused because the person is the
	// last owner or admin; the owners are then the recipients. Otherwise the
	// person was removed while still on call, and the admins are.
	Refused bool
	// Email and Name describe the person.
	Email, Name string
	// Schedules and Policies name what still pages the person.
	Schedules, Policies []string
}

// NotifySCIM sends the notice to the admins of the organization, or to its
// owners when a removal was refused. Best effort.
func (s *Service) NotifySCIM(ctx context.Context, org *models.Organization, notice *SCIMNotice) {
	members, err := s.db.ListMembersByOrg(ctx, org.UID)
	if err != nil {
		slog.WarnContext(ctx, "SCIM notice: cannot list the admins", "orgUID", org.UID, "error", err)

		return
	}

	page := "/organization/members"
	minRole := models.MemberRoleOwner

	if !notice.Refused {
		page = "/on-call"
		minRole = models.MemberRoleAdmin
	}

	person := notice.Name
	if person == "" {
		person = notice.Email
	}

	for _, member := range members {
		if !member.Role.AtLeast(minRole) || member.User == nil {
			continue
		}

		viewModel := map[string]any{
			"Refused":     notice.Refused,
			"PersonName":  person,
			"PersonEmail": notice.Email,
			"Schedules":   notice.Schedules,
			"Policies":    notice.Policies,
			"ActionURL":   s.fullCfg.Server.BaseURL + config.DashboardBasePath + "/orgs/" + org.Slug + page,
		}
		email.ApplyOrgBranding(viewModel, org.Name, org.Slug, org.LogoURL)

		s.enqueueEmail(ctx, org.UID, member.User.Email, email.TemplateSCIMMemberRemoved,
			recipient.ForUser(member.User), viewModel)
	}
}
