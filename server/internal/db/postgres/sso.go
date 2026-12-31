package postgres

import (
	"context"
	"time"

	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

// Single sign-on with OpenID Connect (spec 2026-12-31-01): thin wrappers over
// the shared bodies in package db.

// ListOrgDomains lists the domains of an organization by name.
func (s *Service) ListOrgDomains(ctx context.Context, orgUID string) ([]*models.OrgDomain, error) {
	return db.ListOrgDomainsOn(ctx, s.db, orgUID)
}

// ListVerifiedOrgDomains lists the verified domains of every live organization.
func (s *Service) ListVerifiedOrgDomains(ctx context.Context) ([]*models.OrgDomain, error) {
	return db.ListVerifiedOrgDomainsOn(ctx, s.db)
}

// GetOrgDomain returns a domain of an organization.
func (s *Service) GetOrgDomain(ctx context.Context, orgUID, uid string) (*models.OrgDomain, error) {
	return db.GetOrgDomainOn(ctx, s.db, orgUID, uid)
}

// GetVerifiedOrgDomain returns the row of the live organization that proved it
// owns the domain, sql.ErrNoRows when there is none.
func (s *Service) GetVerifiedOrgDomain(ctx context.Context, name string) (*models.OrgDomain, error) {
	return db.GetVerifiedOrgDomainOn(ctx, s.db, name)
}

// SaveOrgDomain inserts a domain, or updates every field that can change.
func (s *Service) SaveOrgDomain(ctx context.Context, domain *models.OrgDomain) error {
	return db.SaveOrgDomainOn(ctx, s.db, domain)
}

// ReleaseOrgDomain takes a verified domain back from every organization but
// the given one: it proved that it owns the domain now, or the other one is
// deleted.
func (s *Service) ReleaseOrgDomain(ctx context.Context, name, exceptOrgUID string) error {
	return db.ReleaseOrgDomainOn(ctx, s.db, name, exceptOrgUID)
}

// DeleteOrgDomain deletes a domain.
func (s *Service) DeleteOrgDomain(ctx context.Context, uid string) error {
	return db.DeleteOrgDomainOn(ctx, s.db, uid)
}

// GetSSOConnection returns the connection of an organization, or of the server
// when orgUID is empty, sql.ErrNoRows when there is none.
func (s *Service) GetSSOConnection(ctx context.Context, orgUID string) (*models.SSOConnection, error) {
	return db.GetSSOConnectionOn(ctx, s.db, orgUID)
}

// GetSSOConnectionByUID returns a connection from the address of its callback.
func (s *Service) GetSSOConnectionByUID(ctx context.Context, uid string) (*models.SSOConnection, error) {
	return db.GetSSOConnectionByUIDOn(ctx, s.db, uid)
}

// ListSuperAdmins lists the live super admins by email.
func (s *Service) ListSuperAdmins(ctx context.Context) ([]*models.User, error) {
	return db.ListSuperAdminsOn(ctx, s.db)
}

// ListUsersByMailDomain lists the live accounts whose address is on one of
// these domains, by email.
func (s *Service) ListUsersByMailDomain(ctx context.Context, names []string) ([]*models.User, error) {
	return db.ListUsersByMailDomainOn(ctx, s.db, names)
}

// ListActiveSSOConnections lists the connections people can sign in with.
func (s *Service) ListActiveSSOConnections(ctx context.Context) ([]*models.SSOConnection, error) {
	return db.ListActiveSSOConnectionsOn(ctx, s.db)
}

// SaveSSOConnection inserts a connection, or updates every field that can change.
func (s *Service) SaveSSOConnection(ctx context.Context, connection *models.SSOConnection) error {
	return db.SaveSSOConnectionOn(ctx, s.db, connection)
}

// EnsureServerSSOConnection returns the connection of the server, which is
// candidate when there was none. See db.EnsureServerSSOConnectionOn.
func (s *Service) EnsureServerSSOConnection(
	ctx context.Context, candidate *models.SSOConnection,
) (*models.SSOConnection, error) {
	return db.EnsureServerSSOConnectionOn(ctx, s.db, candidate)
}

// DeleteSSOConnection deletes a connection, its links and its refusals.
func (s *Service) DeleteSSOConnection(ctx context.Context, uid string) error {
	return db.DeleteSSOConnectionOn(ctx, s.db, uid)
}

// GetSSOIdentity returns the link of a person of the provider.
func (s *Service) GetSSOIdentity(
	ctx context.Context, connectionUID, subject string,
) (*models.SSOIdentity, error) {
	return db.GetSSOIdentityOn(ctx, s.db, connectionUID, subject)
}

// ListSSOIdentities lists the links of a connection.
func (s *Service) ListSSOIdentities(ctx context.Context, connectionUID string) ([]*models.SSOIdentity, error) {
	return db.ListSSOIdentitiesOn(ctx, s.db, connectionUID)
}

// ListSSOIdentitiesByUsers lists the links of these accounts, each with the
// name and the organization of its connection.
func (s *Service) ListSSOIdentitiesByUsers(ctx context.Context, userUIDs []string) ([]*models.SSOIdentity, error) {
	return db.ListSSOIdentitiesByUsersOn(ctx, s.db, userUIDs)
}

// SaveSSOIdentity inserts a link, or records a new sign-in with it.
func (s *Service) SaveSSOIdentity(ctx context.Context, identity *models.SSOIdentity) error {
	return db.SaveSSOIdentityOn(ctx, s.db, identity)
}

// DeleteSSOIdentities deletes the link of one account, or every link of the
// connection when userUID is empty.
func (s *Service) DeleteSSOIdentities(ctx context.Context, connectionUID, userUID string) error {
	return db.DeleteSSOIdentitiesOn(ctx, s.db, connectionUID, userUID)
}

// AddSSORefusal records a refused sign-in and drops the oldest ones.
func (s *Service) AddSSORefusal(ctx context.Context, refusal *models.SSORefusal) error {
	return db.AddSSORefusalOn(ctx, s.db, refusal)
}

// ListSSORefusals lists the refused sign-ins of a connection, newest first.
func (s *Service) ListSSORefusals(ctx context.Context, connectionUID string) ([]*models.SSORefusal, error) {
	return db.ListSSORefusalsOn(ctx, s.db, connectionUID)
}

// DeleteSSORefusal deletes a refusal that was dealt with.
func (s *Service) DeleteSSORefusal(ctx context.Context, uid string) error {
	return db.DeleteSSORefusalOn(ctx, s.db, uid)
}

// ResetUserAccess drops every way into an account whose address was never
// proved. See db.ResetUserAccessOn.
func (s *Service) ResetUserAccess(ctx context.Context, userUID string, now time.Time) error {
	return db.ResetUserAccessOn(ctx, s.db, userUID, now)
}

// ReleaseUserAddress takes its address from an account. See db.ReleaseUserAddressOn.
func (s *Service) ReleaseUserAddress(ctx context.Context, userUID string, now time.Time) error {
	return db.ReleaseUserAddressOn(ctx, s.db, userUID, now)
}
