package sso

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"golang.org/x/net/idna"

	"github.com/fclairamb/solidping/server/internal/audit"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/auth"
)

var (
	// ErrDomainNotVerified means that the organization has not proved the domain.
	ErrDomainNotVerified = errors.New("verify this domain first")
	// ErrManagingNeedsConnection refuses to manage accounts that would have no way in.
	ErrManagingNeedsConnection = errors.New("put your identity provider in use first")
	// ErrDomainManaged refuses to remove a domain whose accounts could then no
	// longer sign in the way they were told to.
	ErrDomainManaged = errors.New("the accounts of this domain are managed: stop managing them first")
	// ErrConnectionManages refuses to delete the only way in of managed accounts.
	ErrConnectionManages = errors.New("the accounts of a managed domain sign in with this identity provider: " +
		"stop managing them first")
)

// UpdateDomainRequest changes a domain.
type UpdateDomainRequest struct {
	// Managed is whether the accounts of the domain only sign in with the
	// connection of the organization.
	Managed *bool `json:"managed"`
}

// DomainAccount is a member of the organization with an address of the domain.
type DomainAccount struct {
	UserUID string            `json:"userUid"`
	Email   string            `json:"email"`
	Name    string            `json:"name,omitempty"`
	Role    models.MemberRole `json:"role"`
	// SignedInAt is their last sign-in with the connection, absent when they
	// never did.
	SignedInAt *time.Time `json:"signedInAt,omitempty"`
}

// DomainAccountsResponse lists who is concerned when the organization manages
// the accounts of a domain.
type DomainAccountsResponse struct {
	// Data lists the members, first the ones who never signed in with the
	// connection.
	Data []DomainAccount `json:"data"`
	// Others counts the accounts of the domain that are not members. The
	// organization is not told who they are.
	Others int `json:"others"`
	// OwnersWithSSOFallback counts the owners who can sign in without the
	// connection: a password with an authenticator app, or a passkey.
	OwnersWithSSOFallback int `json:"ownersWithSsoFallback"`
}

// ListDomainAccounts lists the accounts of a domain.
func (s *Service) ListDomainAccounts(ctx context.Context, orgSlug, uid string) (*DomainAccountsResponse, error) {
	org, err := s.org(ctx, orgSlug)
	if err != nil {
		return nil, err
	}

	domain, err := s.domain(ctx, org.UID, uid)
	if err != nil {
		return nil, err
	}

	if domain.VerifiedAt == nil {
		return nil, ErrDomainNotVerified
	}

	users, err := s.domainAccounts(ctx, domain.Domain)
	if err != nil {
		return nil, err
	}

	members, err := s.DB.ListMembersByOrg(ctx, org.UID)
	if err != nil {
		return nil, err
	}

	signedIn, err := s.connectionSignIns(ctx, org.UID)
	if err != nil {
		return nil, err
	}

	roles := make(map[string]models.MemberRole, len(members))
	for _, member := range members {
		roles[member.UserUID] = member.Role
	}

	resp := &DomainAccountsResponse{
		Data: []DomainAccount{}, OwnersWithSSOFallback: s.Auth.OwnersWithSSOFallback(ctx, members),
	}

	for _, user := range users {
		role, member := roles[user.UID]
		if !member {
			resp.Others++

			continue
		}

		resp.Data = append(resp.Data, DomainAccount{
			UserUID: user.UID, Email: user.Email, Name: user.Name, Role: role, SignedInAt: signedIn[user.UID],
		})
	}

	slices.SortStableFunc(resp.Data, func(one, other DomainAccount) int {
		return cmp.Or(
			boolRank(one.SignedInAt != nil)-boolRank(other.SignedInAt != nil), strings.Compare(one.Email, other.Email))
	})

	return resp, nil
}

func boolRank(value bool) int {
	if value {
		return 1
	}

	return 0
}

// domainAccounts lists the accounts that managing a domain concerns.
func (s *Service) domainAccounts(ctx context.Context, name string) ([]*models.User, error) {
	names := []string{name}
	// An address is stored as it was typed: the domain can be in either form.
	if unicodeName, err := idna.ToUnicode(name); err == nil && unicodeName != name {
		names = append(names, unicodeName)
	}

	users, err := s.DB.ListUsersByMailDomain(ctx, names)

	return slices.DeleteFunc(users, auth.ManagedExempt), err
}

// connectionSignIns returns the last sign-in with the connection of each
// account linked to it.
func (s *Service) connectionSignIns(ctx context.Context, orgUID string) (map[string]*time.Time, error) {
	connection, err := s.connection(ctx, orgUID)
	if err != nil || connection == nil {
		return nil, err
	}

	identities, err := s.DB.ListSSOIdentities(ctx, connection.UID)
	if err != nil {
		return nil, err
	}

	signedIn := make(map[string]*time.Time, len(identities))
	for _, identity := range identities {
		signedIn[identity.UserUID] = &identity.LastSignInAt
	}

	return signedIn, nil
}

// UpdateDomain starts or stops managing the accounts of a domain. It applies at
// once: the sessions of these accounts that the connection did not open are
// refused from the next request on.
func (s *Service) UpdateDomain(
	ctx context.Context, orgSlug, uid string, req *UpdateDomainRequest,
) (*DomainResponse, error) {
	org, err := s.org(ctx, orgSlug)
	if err != nil {
		return nil, err
	}

	defer s.lock(org.UID)()

	domain, err := s.domain(ctx, org.UID, uid)
	if err != nil {
		return nil, err
	}

	if req.Managed == nil || *req.Managed == (domain.ManagedAt != nil) {
		return domainResponse(domain), nil
	}

	if err = s.checkManagement(ctx, org.UID, domain, *req.Managed); err != nil {
		return nil, err
	}

	if !*req.Managed {
		domain.ManagedAt = nil
		if err = s.DB.SaveOrgDomain(ctx, domain); err != nil {
			return nil, err
		}

		recordDomain(ctx, s.DB, models.EventTypeOrgDomainUnmanaged, domain, nil)

		return domainResponse(domain), nil
	}

	users, err := s.domainAccounts(ctx, domain.Domain)
	if err != nil {
		return nil, err
	}

	now := time.Now()
	domain.ManagedAt = &now

	if err = s.DB.SaveOrgDomain(ctx, domain); err != nil {
		return nil, err
	}

	recordDomain(ctx, s.DB, models.EventTypeOrgDomainManaged, domain, models.JSONMap{"accounts": len(users)})
	s.announceManaged(context.WithoutCancel(ctx), domain, users)

	return domainResponse(domain), nil
}

// checkManagement refuses to start without a verified domain and a connection
// in use, and to change anything from a session that proves nothing about it.
func (s *Service) checkManagement(ctx context.Context, orgUID string, domain *models.OrgDomain, start bool) error {
	connection, err := s.connection(ctx, orgUID)
	if err != nil {
		return err
	}

	if start && domain.VerifiedAt == nil {
		return ErrDomainNotVerified
	}

	if start && (connection == nil || !connection.Active()) {
		return ErrManagingNeedsConnection
	}

	allowed, err := s.Auth.MayManageAccounts(ctx, connection, !start)
	if err != nil {
		return err
	}

	if !allowed {
		return auth.ErrSSORequiredForActor
	}

	return nil
}

// announceManaged writes to the holders of the accounts, except whoever turned
// it on. Best effort: the sign-in page says the same.
func (s *Service) announceManaged(ctx context.Context, domain *models.OrgDomain, users []*models.User) {
	actorUID, contact := audit.ActorFromContext(ctx).UserUID, ""

	if actor, err := s.DB.GetUser(ctx, actorUID); err == nil {
		contact = actor.Email
	}

	users = slices.DeleteFunc(users, func(user *models.User) bool { return user.UID == actorUID })

	if err := s.Auth.AnnounceManaged(ctx, domain, users, contact); err != nil {
		slog.WarnContext(ctx, "Failed to tell the holders of managed accounts", "domain", domain.Domain, "error", err)
	}
}
