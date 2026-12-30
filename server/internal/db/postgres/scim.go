package postgres

import (
	"context"
	"time"

	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

// SCIM (spec 2026-12-30-03): thin wrappers over the shared bodies in package db.

// SetSCIMConnection creates the connection of an organization, or replaces its token.
func (s *Service) SetSCIMConnection(ctx context.Context, conn *models.SCIMConnection) error {
	return db.SetSCIMConnectionOn(ctx, s.db, conn)
}

// GetSCIMConnection returns the connection of an organization, sql.ErrNoRows when it has none.
func (s *Service) GetSCIMConnection(ctx context.Context, orgUID string) (*models.SCIMConnection, error) {
	return db.GetSCIMConnectionOn(ctx, s.db, orgUID)
}

// TouchSCIMConnection records the last request of the identity provider.
func (s *Service) TouchSCIMConnection(ctx context.Context, orgUID string, usedAt time.Time) error {
	return db.TouchSCIMConnectionOn(ctx, s.db, orgUID, usedAt)
}

// DeleteSCIMConnection ends a connection: the members stay, their roles and the teams become managed by hand.
func (s *Service) DeleteSCIMConnection(ctx context.Context, orgUID string) error {
	return db.DeleteSCIMConnectionOn(ctx, s.db, orgUID)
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

// RemoveUserFromTeams takes an account out of the teams of an organization.
func (s *Service) RemoveUserFromTeams(ctx context.Context, orgUID, userUID string, includeSCIM bool) error {
	return db.RemoveUserFromTeamsOn(ctx, s.db, orgUID, userUID, includeSCIM)
}
