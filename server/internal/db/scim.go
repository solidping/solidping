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

// GetSCIMAccountOn returns the service account of the identity provider of an
// organization, sql.ErrNoRows when none is connected.
func GetSCIMAccountOn(ctx context.Context, idb bun.IDB, orgUID string) (*models.User, error) {
	user := new(models.User)

	if err := idb.NewSelect().
		Model(user).
		Where("service_account_organization_uid = ?", orgUID).
		Where("service_account_type = ?", models.ServiceAccountSCIM).
		Where("deleted_at IS NULL").
		Scan(ctx); err != nil {
		return nil, err
	}

	return user, nil
}

// GetServiceAccountOn returns a service account, deleted ones included: the
// audit log keeps naming the author of a change. A person is sql.ErrNoRows.
func GetServiceAccountOn(ctx context.Context, idb bun.IDB, uid string) (*models.User, error) {
	user := new(models.User)

	if err := idb.NewSelect().
		Model(user).
		Where("uid = ?", uid).
		Where("(service_account_type IS NOT NULL OR agent_integration_uid IS NOT NULL)").
		Scan(ctx); err != nil {
		return nil, err
	}

	return user, nil
}

// DisconnectSCIMOn deletes the service account of the identity provider and its
// tokens. The members and the teams stay: roles and teams are managed by hand
// again, and the people it deactivated can be invited back.
func DisconnectSCIMOn(ctx context.Context, idb bun.IDB, orgUID string) error {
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

		now := time.Now()

		if _, err := tx.NewUpdate().
			Model((*models.UserToken)(nil)).
			Where("organization_uid = ?", orgUID).
			Where("type = ?", models.TokenTypeSCIM).
			Where("deleted_at IS NULL").
			Set("deleted_at = ?", now).
			Exec(ctx); err != nil {
			return fmt.Errorf("revoke the tokens: %w", err)
		}

		if _, err := tx.NewUpdate().
			Model((*models.User)(nil)).
			Where("service_account_organization_uid = ?", orgUID).
			Where("service_account_type = ?", models.ServiceAccountSCIM).
			Where("deleted_at IS NULL").
			Set("deleted_at = ?", now).
			Exec(ctx); err != nil {
			return fmt.Errorf("delete the service account: %w", err)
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
// the ones managed over SCIM included, and returns the teams it left.
func RemoveUserFromTeamsOn(ctx context.Context, idb bun.IDB, orgUID, userUID string) ([]*models.Team, error) {
	var teams []*models.Team

	err := idb.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := tx.NewSelect().
			Model(&teams).
			Where("organization_uid = ?", orgUID).
			Where("deleted_at IS NULL").
			Where("EXISTS (SELECT 1 FROM team_members AS tm WHERE tm.team_uid = team.uid AND tm.user_uid = ?)", userUID).
			Order("name ASC", "uid ASC").
			Scan(ctx); err != nil {
			return fmt.Errorf("list the teams: %w", err)
		}

		_, err := tx.NewDelete().
			Model((*models.TeamMember)(nil)).
			Where("organization_uid = ?", orgUID).
			Where("user_uid = ?", userUID).
			Exec(ctx)

		return err
	})

	return teams, err
}
