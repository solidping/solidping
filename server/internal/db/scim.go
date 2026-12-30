package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/uptrace/bun"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// SCIM provisioning (spec 2026-12-30-03). The bodies are shared by both
// engines: every statement here is plain SQL both accept.

// ErrDeprovisioned refuses a membership to somebody the organization's identity
// provider deactivated or deleted.
var ErrDeprovisioned = errors.New(
	"the identity provider of this organization removed this person: give them access again from there")

// CheckNotDeprovisioned returns ErrDeprovisioned when the identity provider of
// the organization deactivated or deleted this account. Every path that creates
// a membership calls it. A read error refuses too: letting a person back in by
// accident is the worse outcome.
func CheckNotDeprovisioned(ctx context.Context, svc Service, orgUID, userUID string) error {
	record, err := svc.GetSCIMUserByAccount(ctx, orgUID, userUID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("read the SCIM user: %w", err)
	}

	if record.Deprovisioned() {
		return ErrDeprovisioned
	}

	return nil
}

// SCIMUserFilter narrows ListSCIMUsersOn; an empty field matches everything.
type SCIMUserFilter struct {
	// UserName matches whatever the case.
	UserName   string
	ExternalID string
}

// SetSCIMConnectionOn creates the connection of an organization, or replaces
// its token.
func SetSCIMConnectionOn(ctx context.Context, idb bun.IDB, conn *models.SCIMConnection) error {
	_, err := idb.NewInsert().
		Model(conn).
		On("CONFLICT (organization_uid) DO UPDATE").
		Set("token_hash = EXCLUDED.token_hash").
		Set("created_by_uid = EXCLUDED.created_by_uid").
		Set("updated_at = EXCLUDED.updated_at").
		Exec(ctx)

	return err
}

// GetSCIMConnectionOn returns the connection of an organization.
func GetSCIMConnectionOn(ctx context.Context, idb bun.IDB, orgUID string) (*models.SCIMConnection, error) {
	conn := new(models.SCIMConnection)

	if err := idb.NewSelect().Model(conn).Where("organization_uid = ?", orgUID).Scan(ctx); err != nil {
		return nil, err
	}

	return conn, nil
}

// TouchSCIMConnectionOn records the last request of the identity provider.
func TouchSCIMConnectionOn(ctx context.Context, idb bun.IDB, orgUID string, usedAt time.Time) error {
	_, err := idb.NewUpdate().
		Model((*models.SCIMConnection)(nil)).
		Where("organization_uid = ?", orgUID).
		Set("last_used_at = ?", usedAt).
		Exec(ctx)

	return err
}

// DeleteSCIMConnectionOn ends a connection. The members and the teams stay, and
// nothing remembers the identity provider: roles and teams are managed by hand
// again, and the people it deactivated can be invited back.
func DeleteSCIMConnectionOn(ctx context.Context, idb bun.IDB, orgUID string) error {
	return idb.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.NewUpdate().
			Model((*models.Team)(nil)).
			Where("organization_uid = ?", orgUID).
			Where("scim_managed = ?", true).
			Set("scim_managed = ?", false).
			Set("scim_external_id = NULL").
			Set("scim_role = NULL").
			Exec(ctx); err != nil {
			return fmt.Errorf("release the teams: %w", err)
		}

		if _, err := tx.NewUpdate().
			Model((*models.OrganizationMember)(nil)).
			Where("organization_uid = ?", orgUID).
			Where("role_source = ?", models.MemberRoleSourceSCIM).
			Set("role_source = NULL").
			Exec(ctx); err != nil {
			return fmt.Errorf("release the roles: %w", err)
		}

		if _, err := tx.NewDelete().
			Model((*models.SCIMUser)(nil)).
			Where("organization_uid = ?", orgUID).
			Exec(ctx); err != nil {
			return fmt.Errorf("delete the SCIM users: %w", err)
		}

		if _, err := tx.NewDelete().
			Model((*models.SCIMConnection)(nil)).
			Where("organization_uid = ?", orgUID).
			Exec(ctx); err != nil {
			return fmt.Errorf("delete the connection: %w", err)
		}

		return nil
	})
}

// SaveSCIMUserOn inserts a SCIM user, or updates every field of the existing one.
func SaveSCIMUserOn(ctx context.Context, idb bun.IDB, user *models.SCIMUser) error {
	user.UpdatedAt = time.Now()

	_, err := idb.NewInsert().
		Model(user).
		On("CONFLICT (uid) DO UPDATE").
		Set("user_uid = EXCLUDED.user_uid").
		Set("user_name = EXCLUDED.user_name").
		Set("external_id = EXCLUDED.external_id").
		Set("active = EXCLUDED.active").
		Set("attributes = EXCLUDED.attributes").
		Set("updated_at = EXCLUDED.updated_at").
		Set("deleted_at = EXCLUDED.deleted_at").
		Exec(ctx)

	return err
}

// GetSCIMUserOn returns a SCIM user that was not deleted.
func GetSCIMUserOn(ctx context.Context, idb bun.IDB, orgUID, uid string) (*models.SCIMUser, error) {
	user := new(models.SCIMUser)

	if err := idb.NewSelect().
		Model(user).
		Where("organization_uid = ?", orgUID).
		Where("CAST(uid AS text) = ?", uid).
		Where("deleted_at IS NULL").
		Scan(ctx); err != nil {
		return nil, err
	}

	return user, nil
}

// GetSCIMUserByAccountOn returns the SCIM user linked to an account, deleted
// ones included.
func GetSCIMUserByAccountOn(ctx context.Context, idb bun.IDB, orgUID, userUID string) (*models.SCIMUser, error) {
	user := new(models.SCIMUser)

	if err := idb.NewSelect().
		Model(user).
		Where("organization_uid = ?", orgUID).
		Where("user_uid = ?", userUID).
		Scan(ctx); err != nil {
		return nil, err
	}

	return user, nil
}

// ListSCIMUsersOn lists the SCIM users that were not deleted, oldest first.
func ListSCIMUsersOn(
	ctx context.Context, idb bun.IDB, orgUID string, filter SCIMUserFilter,
) ([]*models.SCIMUser, error) {
	var users []*models.SCIMUser

	query := idb.NewSelect().
		Model(&users).
		Where("organization_uid = ?", orgUID).
		Where("deleted_at IS NULL").
		Order("created_at ASC", "uid ASC")

	if filter.UserName != "" {
		query = query.Where("lower(user_name) = lower(?)", filter.UserName)
	}

	if filter.ExternalID != "" {
		query = query.Where("external_id = ?", filter.ExternalID)
	}

	err := query.Scan(ctx)

	return users, err
}

// SCIMRolesOfMemberOn lists the roles given by the SCIM teams of an account.
func SCIMRolesOfMemberOn(ctx context.Context, idb bun.IDB, orgUID, userUID string) ([]models.MemberRole, error) {
	var roles []models.MemberRole

	err := idb.NewSelect().
		Model((*models.Team)(nil)).
		Column("scim_role").
		Where("organization_uid = ?", orgUID).
		Where("scim_managed = ?", true).
		Where("scim_role IS NOT NULL").
		Where("deleted_at IS NULL").
		Where("EXISTS (SELECT 1 FROM team_members AS tm WHERE tm.team_uid = team.uid AND tm.user_uid = ?)", userUID).
		Scan(ctx, &roles)

	return roles, err
}

// RemoveUserFromTeamsOn takes an account out of the teams of an organization,
// the ones managed over SCIM included or not.
func RemoveUserFromTeamsOn(ctx context.Context, idb bun.IDB, orgUID, userUID string, includeSCIM bool) error {
	query := idb.NewDelete().
		Model((*models.TeamMember)(nil)).
		Where("organization_uid = ?", orgUID).
		Where("user_uid = ?", userUID)

	if !includeSCIM {
		query = query.Where(
			"team_uid NOT IN (SELECT t.uid FROM teams AS t WHERE t.organization_uid = ? AND t.scim_managed = ?)",
			orgUID, true)
	}

	_, err := query.Exec(ctx)

	return err
}
