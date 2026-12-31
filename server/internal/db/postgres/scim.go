package postgres

import (
	"context"

	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

// SCIM (spec 2026-12-30-03): thin wrappers over the shared bodies in package db.

// GetSCIMAccount returns the service account of the identity provider, sql.ErrNoRows when none is connected.
func (s *Service) GetSCIMAccount(ctx context.Context, orgUID string) (*models.User, error) {
	return db.GetSCIMAccountOn(ctx, s.db, orgUID)
}

// GetServiceAccount returns a service account, deleted ones included.
func (s *Service) GetServiceAccount(ctx context.Context, uid string) (*models.User, error) {
	return db.GetServiceAccountOn(ctx, s.db, uid)
}

// DisconnectSCIM deletes the service account of the identity provider and its tokens. Members and teams stay.
func (s *Service) DisconnectSCIM(ctx context.Context, orgUID string) error {
	return db.DisconnectSCIMOn(ctx, s.db, orgUID)
}

// SaveSCIMUser inserts a SCIM user, or updates every field of the existing one.
func (s *Service) SaveSCIMUser(ctx context.Context, user *models.SCIMUser) error {
	return db.SaveSCIMUserOn(ctx, s.db, user)
}

// GetSCIMUser returns a SCIM user that was not deleted.
func (s *Service) GetSCIMUser(ctx context.Context, orgUID, uid string) (*models.SCIMUser, error) {
	return db.GetSCIMUserOn(ctx, s.db, orgUID, uid)
}

// GetSCIMUserByAccount returns the SCIM user linked to an account, deleted ones included.
func (s *Service) GetSCIMUserByAccount(ctx context.Context, orgUID, userUID string) (*models.SCIMUser, error) {
	return db.GetSCIMUserByAccountOn(ctx, s.db, orgUID, userUID)
}

// ListSCIMUsersByAddress lists the SCIM users a normalized address names, removed ones included.
func (s *Service) ListSCIMUsersByAddress(ctx context.Context, orgUID, address string) ([]*models.SCIMUser, error) {
	return db.ListSCIMUsersByAddressOn(ctx, s.db, orgUID, address)
}

// ListSCIMUsers lists the SCIM users that were not deleted, oldest first.
func (s *Service) ListSCIMUsers(
	ctx context.Context, orgUID string, filter db.SCIMUserFilter,
) ([]*models.SCIMUser, error) {
	return db.ListSCIMUsersOn(ctx, s.db, orgUID, filter)
}

// SCIMRolesOfMember lists the roles given by the SCIM teams of an account.
func (s *Service) SCIMRolesOfMember(ctx context.Context, orgUID, userUID string) ([]models.MemberRole, error) {
	return db.SCIMRolesOfMemberOn(ctx, s.db, orgUID, userUID)
}

// RemoveUserFromTeams takes an account out of the teams of an organization, and returns the teams it left.
func (s *Service) RemoveUserFromTeams(ctx context.Context, orgUID, userUID string) ([]*models.Team, error) {
	return db.RemoveUserFromTeamsOn(ctx, s.db, orgUID, userUID)
}
