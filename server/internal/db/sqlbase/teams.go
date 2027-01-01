package sqlbase

import (
	"context"

	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

// Teams (spec 2026-12-08-03): thin wrappers over the shared bodies in package db.

// CreateTeam inserts a team.
func (s *Store) CreateTeam(ctx context.Context, team *models.Team) error {
	return db.CreateTeamOn(ctx, s.db, team)
}

// GetTeam returns a live team by UID or slug.
func (s *Store) GetTeam(ctx context.Context, orgUID, identifier string) (*models.Team, error) {
	return db.GetTeamOn(ctx, s.db, orgUID, identifier)
}

// ListTeams returns the live teams of the organization.
func (s *Store) ListTeams(ctx context.Context, orgUID string) ([]*models.Team, error) {
	return db.ListTeamsOn(ctx, s.db, orgUID)
}

// UpdateTeam applies the set fields of update.
func (s *Store) UpdateTeam(ctx context.Context, uid string, update *models.TeamUpdate) error {
	return db.UpdateTeamOn(ctx, s.db, uid, update)
}

// DeleteTeam soft-deletes the team and removes its members and links.
func (s *Store) DeleteTeam(ctx context.Context, uid string) error {
	return db.DeleteTeamOn(ctx, s.db, uid)
}

// ListTeamMembers lists the current organization members of one team, or all.
func (s *Store) ListTeamMembers(ctx context.Context, orgUID, teamUID string) ([]*models.TeamMember, error) {
	return db.ListTeamMembersOn(ctx, s.db, orgUID, teamUID)
}

// AddTeamMember adds a user to a team; it reports whether a row was inserted.
func (s *Store) AddTeamMember(ctx context.Context, member *models.TeamMember) (bool, error) {
	return db.AddTeamMemberOn(ctx, s.db, member)
}

// RemoveTeamMember removes a user from a team.
func (s *Store) RemoveTeamMember(ctx context.Context, teamUID, userUID string) (bool, error) {
	return db.RemoveTeamMemberOn(ctx, s.db, teamUID, userUID)
}

// ListTeamLinks returns the links matching the filter.
func (s *Store) ListTeamLinks(
	ctx context.Context, orgUID string, filter db.TeamLinkFilter,
) ([]*models.TeamLink, error) {
	return db.ListTeamLinksOn(ctx, s.db, orgUID, filter)
}

// SetTeamLink creates a link or changes the access of the existing one.
func (s *Store) SetTeamLink(ctx context.Context, link *models.TeamLink) error {
	return db.SetTeamLinkOn(ctx, s.db, link)
}

// RemoveTeamLink removes the link between a team and an entity.
func (s *Store) RemoveTeamLink(
	ctx context.Context, teamUID string, entityType models.TeamEntityType, entityUID string,
) (bool, error) {
	return db.RemoveTeamLinkOn(ctx, s.db, teamUID, entityType, entityUID)
}

// ListUserTeamLinks returns the links of the teams a user belongs to.
func (s *Store) ListUserTeamLinks(
	ctx context.Context, orgUID, userUID string, entityType models.TeamEntityType,
) ([]*models.TeamLink, error) {
	return db.ListUserTeamLinksOn(ctx, s.db, orgUID, userUID, entityType)
}
