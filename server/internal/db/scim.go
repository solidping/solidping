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
// the organization deactivated or deleted this person. Every path that creates
// a membership calls it. A read error refuses too: letting a person back in by
// accident is the worse outcome.
//
// The record of the account decides when it has one. It is never overruled by a
// record that only shares the address: anybody can type somebody else's address
// on their account. An account without a record is compared by address, so a new
// account of a removed person is refused; an active record with that address
// wins over a removed one.
//
// A user without a UID is somebody who has no account yet: only the address
// counts.
func CheckNotDeprovisioned(ctx context.Context, svc Service, orgUID string, user *models.User) error {
	if user.UID != "" {
		record, err := svc.GetSCIMUserByAccount(ctx, orgUID, user.UID)

		switch {
		case err == nil && record.Deprovisioned():
			return ErrDeprovisioned
		case err == nil:
			return nil
		case !errors.Is(err, sql.ErrNoRows):
			return fmt.Errorf("read the SCIM user: %w", err)
		}
	}

	address := models.NormalizeSCIMAddress(user.Email)
	if address == "" {
		return nil
	}

	records, err := svc.ListSCIMUsersByAddress(ctx, orgUID, address)
	if err != nil {
		return fmt.Errorf("read the SCIM users of the address: %w", err)
	}

	for _, record := range records {
		if !record.Deprovisioned() {
			return nil
		}
	}

	if len(records) > 0 {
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

// SaveSCIMUserOn inserts a SCIM user, or updates every field of the existing
// one, and refreshes the addresses that name the person.
func SaveSCIMUserOn(ctx context.Context, idb bun.IDB, user *models.SCIMUser) error {
	user.UpdatedAt = time.Now()

	return idb.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.NewInsert().
			Model(user).
			On("CONFLICT (uid) DO UPDATE").
			Set("user_uid = EXCLUDED.user_uid").
			Set("user_name = EXCLUDED.user_name").
			Set("external_id = EXCLUDED.external_id").
			Set("active = EXCLUDED.active").
			Set("attributes = EXCLUDED.attributes").
			Set("updated_at = EXCLUDED.updated_at").
			Set("deleted_at = EXCLUDED.deleted_at").
			Exec(ctx); err != nil {
			return err
		}

		return refreshSCIMAddresses(ctx, tx, user)
	})
}

// refreshSCIMAddresses stores the addresses that name a SCIM user now. The
// earlier ones are only dropped while the person is active and their account
// exists: past that point they may be all that recognizes a new account.
func refreshSCIMAddresses(ctx context.Context, idb bun.IDB, record *models.SCIMUser) error {
	accountEmail, err := liveAccountEmail(ctx, idb, record.UserUID)
	if err != nil {
		return err
	}

	if accountEmail != "" && !record.Deprovisioned() {
		if _, err := idb.NewDelete().
			Model((*models.SCIMUserAddress)(nil)).
			Where("scim_user_uid = ?", record.UID).
			Exec(ctx); err != nil {
			return fmt.Errorf("clear the addresses of the SCIM user: %w", err)
		}
	}

	return addSCIMAddresses(ctx, idb, record, record.UserName, record.Attributes.Email, accountEmail)
}

// liveAccountEmail returns the address of an account, "" once it is deleted: it
// is a placeholder by then.
func liveAccountEmail(ctx context.Context, idb bun.IDB, userUID string) (string, error) {
	var email string

	err := idb.NewSelect().
		Model((*models.User)(nil)).
		Column("email").
		Where("uid = ?", userUID).
		Where("deleted_at IS NULL").
		Scan(ctx, &email)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("read the address of the account: %w", err)
	}

	return email, nil
}

// addSCIMAddresses stores addresses of a SCIM user, ignoring what is not one
// and what it already has.
func addSCIMAddresses(ctx context.Context, idb bun.IDB, record *models.SCIMUser, addresses ...string) error {
	for _, raw := range addresses {
		address := models.NormalizeSCIMAddress(raw)
		if address == "" {
			continue
		}

		if _, err := idb.NewInsert().
			Model(&models.SCIMUserAddress{
				SCIMUserUID: record.UID, OrganizationUID: record.OrganizationUID, Address: address,
			}).
			On("CONFLICT (scim_user_uid, address) DO NOTHING").
			Exec(ctx); err != nil {
			return fmt.Errorf("store the address of the SCIM user: %w", err)
		}
	}

	return nil
}

// keepSCIMAddressOfAccount copies the address of an account to its SCIM users,
// right before the account is anonymized.
func keepSCIMAddressOfAccount(ctx context.Context, idb bun.IDB, userUID string) error {
	accountEmail, err := liveAccountEmail(ctx, idb, userUID)
	if err != nil {
		return err
	}

	var records []*models.SCIMUser

	if err := idb.NewSelect().Model(&records).Where("user_uid = ?", userUID).Scan(ctx); err != nil {
		return fmt.Errorf("list the SCIM users of the account: %w", err)
	}

	for _, record := range records {
		if err := addSCIMAddresses(ctx, idb, record, accountEmail); err != nil {
			return err
		}
	}

	return nil
}

// BackfillSCIMAddresses stores the addresses of the SCIM users that have none:
// the ones saved before the addresses were kept (spec 2026-12-31-04). It is the
// data half of the scim-addresses section of migration 071, in Go so that one
// helper normalizes every address. Both engines run it after the migrations; it
// is idempotent, and does nothing on a database that has not reached 071.
func BackfillSCIMAddresses(ctx context.Context, bunDB *bun.DB) error {
	migrated, err := tableExists(ctx, bunDB, "scim_user_addresses")
	if err != nil || !migrated {
		return err
	}

	return bunDB.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var records []*models.SCIMUser

		if err := tx.NewSelect().
			Model(&records).
			Where("NOT EXISTS (SELECT 1 FROM scim_user_addresses AS a WHERE a.scim_user_uid = scim_user.uid)").
			Scan(ctx); err != nil {
			return fmt.Errorf("list the SCIM users without an address: %w", err)
		}

		for _, record := range records {
			if err := refreshSCIMAddresses(ctx, tx, record); err != nil {
				return err
			}
		}

		return nil
	})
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

// ListSCIMUsersByAddressOn lists the SCIM users an address names, deactivated and
// deleted ones included. The address is normalized (models.NormalizeSCIMAddress).
func ListSCIMUsersByAddressOn(
	ctx context.Context, idb bun.IDB, orgUID, address string,
) ([]*models.SCIMUser, error) {
	var users []*models.SCIMUser

	err := idb.NewSelect().
		Model(&users).
		Join("JOIN scim_user_addresses AS a ON a.scim_user_uid = scim_user.uid").
		Where("a.organization_uid = ?", orgUID).
		Where("a.address = ?", address).
		Scan(ctx)

	return users, err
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
