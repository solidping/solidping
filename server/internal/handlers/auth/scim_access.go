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
// access of this account away: a sign-in then ends without a membership.
func (s *Service) deprovisioned(ctx context.Context, orgUID, userUID string) (bool, error) {
	err := db.CheckNotDeprovisioned(ctx, s.db, orgUID, userUID)
	if errors.Is(err, db.ErrDeprovisioned) {
		slog.InfoContext(ctx, "login refused by the org: deprovisioned by its identity provider",
			"orgUID", orgUID, "userUID", userUID)

		return true, nil
	}

	return false, err
}

// ProvisionAccount returns the account of an address the identity provider of
// an organization sent, creating it when there is none. An existing account is
// only linked when its address is verified: anybody can type an address they do
// not own, and the link gives access to the organization.
func (s *Service) ProvisionAccount(ctx context.Context, address, name string) (*models.User, error) {
	address, err := normalizeEmail(address)
	if err != nil {
		return nil, err
	}

	user, err := s.db.GetUserByEmail(ctx, address)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("failed to get user by email: %w", err)
	}

	if user != nil && err == nil {
		if agentErr := refuseServiceAccount(user); agentErr != nil {
			return nil, agentErr
		}

		if user.Demo {
			return nil, ErrServiceAccount
		}

		if !emailAdmits(user) {
			return nil, ErrEmailNotVerified
		}

		return user, nil
	}

	user = models.NewUser(address)
	user.Name = name
	// The identity provider vouches for the address, as it does at sign-in.
	verifiedAt := user.CreatedAt
	user.EmailVerifiedAt = &verifiedAt

	if err := createUserAndCapture(ctx, s.db, user, signupMethodSCIM); err != nil {
		return nil, fmt.Errorf("failed to create user: %w", err)
	}

	return user, nil
}

// RevokeOrgTokens deletes every token of the account on one organization: API
// tokens, sessions and OAuth grants. When that organization manages the account,
// the sessions on the other organizations end too: whoever leaves the company
// may not keep one open. The API tokens of the other organizations stay. The API
// tokens leave the cache at once, so access ends with the call.
func (s *Service) RevokeOrgTokens(ctx context.Context, orgUID, userUID string) error {
	tokens, err := s.db.ListUserTokens(ctx, userUID)
	if err != nil {
		return fmt.Errorf("failed to list tokens: %w", err)
	}

	user, err := s.db.GetUser(ctx, userUID)
	if err != nil {
		return fmt.Errorf("failed to load the user: %w", err)
	}

	managed, err := s.managedBy(ctx, user)
	if err != nil {
		return err
	}

	allSessions := managed != nil && managed.OrganizationUID == orgUID

	for _, token := range tokens {
		onOrg := token.OrganizationUID != nil && *token.OrganizationUID == orgUID
		if !onOrg && (!allSessions || token.Type != models.TokenTypeRefresh) {
			continue
		}

		if err := s.dropToken(ctx, token); err != nil {
			return err
		}
	}

	return nil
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
