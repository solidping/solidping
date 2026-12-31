package db

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/uptrace/bun"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// Single sign-on with OpenID Connect (spec 2026-12-31-01). The bodies are
// shared by both engines: every statement here is plain SQL both accept.

// SSORefusalsKept is how many refused sign-ins a connection keeps.
const SSORefusalsKept = 20

// ListOrgDomainsOn lists the domains of an organization by name.
func ListOrgDomainsOn(ctx context.Context, idb bun.IDB, orgUID string) ([]*models.OrgDomain, error) {
	var domains []*models.OrgDomain

	err := idb.NewSelect().Model(&domains).Where("organization_uid = ?", orgUID).Order("domain ASC").Scan(ctx)

	return domains, err
}

// ListVerifiedOrgDomainsOn lists the verified domains of every live organization.
func ListVerifiedOrgDomainsOn(ctx context.Context, idb bun.IDB) ([]*models.OrgDomain, error) {
	var domains []*models.OrgDomain

	err := idb.NewSelect().
		Model(&domains).
		Where("verified_at IS NOT NULL").
		Where("EXISTS (SELECT 1 FROM organizations AS o WHERE o.uid = organization_uid AND o.deleted_at IS NULL)").
		Order("domain ASC").
		Scan(ctx)

	return domains, err
}

// GetOrgDomainOn returns a domain of an organization.
func GetOrgDomainOn(ctx context.Context, idb bun.IDB, orgUID, uid string) (*models.OrgDomain, error) {
	domain := new(models.OrgDomain)

	if err := idb.NewSelect().
		Model(domain).
		Where("organization_uid = ?", orgUID).
		Where("CAST(uid AS text) = ?", uid).
		Scan(ctx); err != nil {
		return nil, err
	}

	return domain, nil
}

// GetVerifiedOrgDomainOn returns the row of the live organization that proved it
// owns the domain, sql.ErrNoRows when there is none.
func GetVerifiedOrgDomainOn(ctx context.Context, idb bun.IDB, name string) (*models.OrgDomain, error) {
	domain := new(models.OrgDomain)

	if err := idb.NewSelect().
		Model(domain).
		Where("domain = ?", name).
		Where("verified_at IS NOT NULL").
		Where("EXISTS (SELECT 1 FROM organizations AS o WHERE o.uid = organization_uid AND o.deleted_at IS NULL)").
		Scan(ctx); err != nil {
		return nil, err
	}

	return domain, nil
}

// SaveOrgDomainOn inserts a domain, or updates every field that can change.
func SaveOrgDomainOn(ctx context.Context, idb bun.IDB, domain *models.OrgDomain) error {
	domain.UpdatedAt = time.Now()

	_, err := idb.NewInsert().
		Model(domain).
		On("CONFLICT (uid) DO UPDATE").
		Set("verified_at = EXCLUDED.verified_at").
		Set("managed_at = EXCLUDED.managed_at").
		Set("last_checked_at = EXCLUDED.last_checked_at").
		Set("last_check_result = EXCLUDED.last_check_result").
		Set("failing_since = EXCLUDED.failing_since").
		Set("warned_at = EXCLUDED.warned_at").
		Set("updated_at = EXCLUDED.updated_at").
		Exec(ctx)

	return err
}

// ReleaseOrgDomainOn takes a verified domain back from every organization but
// the given one: it proved that it owns the domain now, or the other one is
// deleted.
func ReleaseOrgDomainOn(ctx context.Context, idb bun.IDB, name, exceptOrgUID string) error {
	_, err := idb.NewUpdate().
		Model((*models.OrgDomain)(nil)).
		Where("domain = ?", name).
		Where("verified_at IS NOT NULL").
		Where("organization_uid <> ?", exceptOrgUID).
		Set("managed_at = NULL").
		Set("verified_at = NULL").
		Set("failing_since = NULL").
		Set("warned_at = NULL").
		Set("updated_at = ?", time.Now()).
		Exec(ctx)

	return err
}

// DeleteOrgDomainOn deletes a domain.
func DeleteOrgDomainOn(ctx context.Context, idb bun.IDB, uid string) error {
	_, err := idb.NewDelete().Model((*models.OrgDomain)(nil)).Where("uid = ?", uid).Exec(ctx)

	return err
}

// GetSSOConnectionOn returns the connection of an organization, or of the server
// when orgUID is empty, sql.ErrNoRows when there is none.
func GetSSOConnectionOn(ctx context.Context, idb bun.IDB, orgUID string) (*models.SSOConnection, error) {
	connection := new(models.SSOConnection)

	query := idb.NewSelect().Model(connection)
	if orgUID == "" {
		query = query.Where("organization_uid IS NULL")
	} else {
		query = query.Where("organization_uid = ?", orgUID)
	}

	if err := query.Scan(ctx); err != nil {
		return nil, err
	}

	return connection, nil
}

// GetSSOConnectionByUIDOn returns a connection from the address of its callback.
func GetSSOConnectionByUIDOn(ctx context.Context, idb bun.IDB, uid string) (*models.SSOConnection, error) {
	connection := new(models.SSOConnection)

	if err := idb.NewSelect().Model(connection).Where("CAST(uid AS text) = ?", uid).Scan(ctx); err != nil {
		return nil, err
	}

	return connection, nil
}

// ListSuperAdminsOn lists the live super admins by email.
func ListSuperAdminsOn(ctx context.Context, idb bun.IDB) ([]*models.User, error) {
	var users []*models.User

	err := idb.NewSelect().
		Model(&users).
		Where("deleted_at IS NULL").
		Where("super_admin = ?", true).
		Order("email ASC").
		Scan(ctx)

	return users, err
}

// ListUsersByMailDomainOn lists the live accounts whose address is on one of
// these domains, by email.
func ListUsersByMailDomainOn(ctx context.Context, idb bun.IDB, names []string) ([]*models.User, error) {
	var users []*models.User

	if len(names) == 0 {
		return users, nil
	}

	err := idb.NewSelect().
		Model(&users).
		Where("deleted_at IS NULL").
		WhereGroup(" AND ", func(query *bun.SelectQuery) *bun.SelectQuery {
			for _, name := range names {
				// A LIKE pattern would read the _ of a name as any character.
				suffix := "@" + strings.ToLower(name)
				query = query.WhereOr("substr(lower(email), length(email) - ?) = ?", utf8.RuneCountInString(suffix)-1, suffix)
			}

			return query
		}).
		Order("email ASC").
		Scan(ctx)

	return users, err
}

// ListActiveSSOConnectionsOn lists the connections people can sign in with.
func ListActiveSSOConnectionsOn(ctx context.Context, idb bun.IDB) ([]*models.SSOConnection, error) {
	var connections []*models.SSOConnection

	err := idb.NewSelect().
		Model(&connections).
		Where("client_secret IS NOT NULL").
		Where("(organization_uid IS NULL OR EXISTS "+
			"(SELECT 1 FROM organizations AS o WHERE o.uid = organization_uid AND o.deleted_at IS NULL))").
		Order("created_at ASC", "uid ASC").
		Scan(ctx)

	return connections, err
}

// SaveSSOConnectionOn inserts a connection, or updates every field that can change.
func SaveSSOConnectionOn(ctx context.Context, idb bun.IDB, connection *models.SSOConnection) error {
	connection.UpdatedAt = time.Now()

	_, err := idb.NewInsert().
		Model(connection).
		On("CONFLICT (uid) DO UPDATE").
		Set("name = EXCLUDED.name").
		Set("settings = EXCLUDED.settings").
		Set("client_secret = EXCLUDED.client_secret").
		Set("draft_settings = EXCLUDED.draft_settings").
		Set("draft_client_secret = EXCLUDED.draft_client_secret").
		Set("draft_tested_at = EXCLUDED.draft_tested_at").
		Set("secret_reminded_at = EXCLUDED.secret_reminded_at").
		Set("join_role = EXCLUDED.join_role").
		Set("join_mode = EXCLUDED.join_mode").
		Set("provider_two_factor = EXCLUDED.provider_two_factor").
		Set("updated_at = EXCLUDED.updated_at").
		Exec(ctx)

	return err
}

// EnsureServerSSOConnectionOn returns the connection of the server, which is
// candidate when there was none. The accounts that signed in with the provider
// of the server before it had a connection (user_providers) are then linked to
// it: the last link of each account wins, since a person has one per connection.
func EnsureServerSSOConnectionOn(
	ctx context.Context, idb bun.IDB, candidate *models.SSOConnection,
) (*models.SSOConnection, error) {
	err := idb.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		inserted, err := tx.NewInsert().Model(candidate).On("CONFLICT DO NOTHING").Exec(ctx)
		if err != nil {
			return fmt.Errorf("insert the connection: %w", err)
		}

		if count, countErr := inserted.RowsAffected(); countErr != nil || count == 0 {
			return countErr
		}

		_, err = tx.NewRaw("INSERT INTO sso_identities "+
			"(uid, connection_uid, user_uid, subject, email, last_sign_in_at, created_at, updated_at) "+
			"SELECT p.uid, ?, p.user_uid, p.provider_id, u.email, p.updated_at, p.created_at, p.updated_at "+
			"FROM user_providers AS p JOIN users AS u ON u.uid = p.user_uid "+
			"WHERE p.provider_type = ? AND u.deleted_at IS NULL "+
			"ORDER BY p.created_at DESC, p.uid DESC "+
			"ON CONFLICT DO NOTHING", candidate.UID, models.ProviderTypeOIDC).Exec(ctx)
		if err != nil {
			return fmt.Errorf("copy the links: %w", err)
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	return GetSSOConnectionOn(ctx, idb, "")
}

// DeleteSSOConnectionOn deletes a connection, its links and its refusals.
func DeleteSSOConnectionOn(ctx context.Context, idb bun.IDB, uid string) error {
	_, err := idb.NewDelete().Model((*models.SSOConnection)(nil)).Where("uid = ?", uid).Exec(ctx)

	return err
}

// GetSSOIdentityOn returns the link of a person of the provider.
func GetSSOIdentityOn(
	ctx context.Context, idb bun.IDB, connectionUID, subject string,
) (*models.SSOIdentity, error) {
	identity := new(models.SSOIdentity)

	if err := idb.NewSelect().
		Model(identity).
		Where("connection_uid = ?", connectionUID).
		Where("subject = ?", subject).
		Scan(ctx); err != nil {
		return nil, err
	}

	return identity, nil
}

// ListSSOIdentitiesOn lists the links of a connection.
func ListSSOIdentitiesOn(ctx context.Context, idb bun.IDB, connectionUID string) ([]*models.SSOIdentity, error) {
	var identities []*models.SSOIdentity

	err := idb.NewSelect().
		Model(&identities).
		Where("connection_uid = ?", connectionUID).
		Order("created_at ASC", "uid ASC").
		Scan(ctx)

	return identities, err
}

// ListSSOIdentitiesByUsersOn lists the links of these accounts, each with the
// name and the organization of its connection.
func ListSSOIdentitiesByUsersOn(
	ctx context.Context, idb bun.IDB, userUIDs []string,
) ([]*models.SSOIdentity, error) {
	if len(userUIDs) == 0 {
		return nil, nil
	}

	var identities []*models.SSOIdentity

	err := idb.NewSelect().
		Model(&identities).
		Relation("Connection", func(query *bun.SelectQuery) *bun.SelectQuery {
			return query.Column("uid", "organization_uid", "name")
		}).
		Where("sso_identity.user_uid IN (?)", bun.List(userUIDs)).
		Order("sso_identity.created_at ASC", "sso_identity.uid ASC").
		Scan(ctx)

	return identities, err
}

// SaveSSOIdentityOn inserts a link, or records a new sign-in with it.
func SaveSSOIdentityOn(ctx context.Context, idb bun.IDB, identity *models.SSOIdentity) error {
	identity.UpdatedAt = time.Now()

	_, err := idb.NewInsert().
		Model(identity).
		On("CONFLICT (uid) DO UPDATE").
		Set("email = EXCLUDED.email").
		Set("last_sign_in_at = EXCLUDED.last_sign_in_at").
		Set("updated_at = EXCLUDED.updated_at").
		Exec(ctx)

	return err
}

// DeleteSSOIdentitiesOn deletes the link of one account, or every link of the
// connection when userUID is empty.
func DeleteSSOIdentitiesOn(ctx context.Context, idb bun.IDB, connectionUID, userUID string) error {
	query := idb.NewDelete().Model((*models.SSOIdentity)(nil)).Where("connection_uid = ?", connectionUID)
	if userUID != "" {
		query = query.Where("user_uid = ?", userUID)
	}

	_, err := query.Exec(ctx)

	return err
}

// AddSSORefusalOn records a refused sign-in and drops the oldest ones.
func AddSSORefusalOn(ctx context.Context, idb bun.IDB, refusal *models.SSORefusal) error {
	return idb.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.NewInsert().Model(refusal).Exec(ctx); err != nil {
			return fmt.Errorf("insert the refusal: %w", err)
		}

		kept := tx.NewSelect().
			TableExpr("sso_refusals").
			Column("uid").
			Where("connection_uid = ?", refusal.ConnectionUID).
			OrderExpr("created_at DESC, uid DESC").
			Limit(SSORefusalsKept)

		_, err := tx.NewDelete().
			Model((*models.SSORefusal)(nil)).
			Where("connection_uid = ?", refusal.ConnectionUID).
			Where("uid NOT IN (?)", kept).
			Exec(ctx)

		return err
	})
}

// ListSSORefusalsOn lists the refused sign-ins of a connection, newest first.
func ListSSORefusalsOn(ctx context.Context, idb bun.IDB, connectionUID string) ([]*models.SSORefusal, error) {
	var refusals []*models.SSORefusal

	err := idb.NewSelect().
		Model(&refusals).
		Where("connection_uid = ?", connectionUID).
		Order("created_at DESC", "uid DESC").
		Scan(ctx)

	return refusals, err
}

// DeleteSSORefusalOn deletes a refusal that was dealt with.
func DeleteSSORefusalOn(ctx context.Context, idb bun.IDB, uid string) error {
	_, err := idb.NewDelete().Model((*models.SSORefusal)(nil)).Where("uid = ?", uid).Exec(ctx)

	return err
}

// ReleasedUserEmail is the address an account keeps once somebody else has its
// former one: unique, on a reserved TLD (RFC 2606), so it never receives mail.
func ReleasedUserEmail(userUID string) string {
	return "former-" + userUID + "@former.invalid"
}

// ResetUserAccessOn drops every way into an account whose address was never
// proved, then marks the address verified: whoever proved it now is the only
// one left with access. The memberships stay.
func ResetUserAccessOn(ctx context.Context, idb bun.IDB, userUID string, now time.Time) error {
	return idb.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		// The other contacts (phone, Telegram, another address) are not known to
		// be theirs either, and one of them can sign in.
		if _, err := tx.NewDelete().
			Model((*models.UserContact)(nil)).
			Where("user_uid = ?", userUID).
			Where("NOT (type = ? AND lower(value) = (SELECT lower(email) FROM users WHERE uid = ?))",
				models.UserContactTypeEmail, userUID).
			ForceDelete().
			Exec(ctx); err != nil {
			return fmt.Errorf("delete user contacts: %w", err)
		}

		for _, model := range []any{
			(*models.UserProvider)(nil), (*models.SSOIdentity)(nil),
			(*models.UserPasskey)(nil), (*models.UserToken)(nil),
		} {
			if _, err := tx.NewDelete().Model(model).Where("user_uid = ?", userUID).Exec(ctx); err != nil {
				return fmt.Errorf("delete %T: %w", model, err)
			}
		}

		_, err := tx.NewUpdate().
			Model((*models.User)(nil)).
			Where("uid = ?", userUID).
			Set("password_hash = NULL").
			Set("totp_secret = NULL").
			Set("totp_enabled = ?", false).
			Set("totp_recovery_codes = NULL").
			Set("must_change_password = ?", false).
			Set("email_verified_at = ?", now).
			Set("updated_at = ?", now).
			Exec(ctx)
		if err != nil {
			return fmt.Errorf("reset the account: %w", err)
		}

		return nil
	})
}

// ReleaseUserAddressOn takes its address from an account, for the person who has
// it now. The former owner is no longer paged there either.
func ReleaseUserAddressOn(ctx context.Context, idb bun.IDB, userUID string, now time.Time) error {
	return idb.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.NewDelete().
			Model((*models.UserContact)(nil)).
			Where("user_uid = ?", userUID).
			Where("type = ? AND lower(value) = (SELECT lower(email) FROM users WHERE uid = ?)",
				models.UserContactTypeEmail, userUID).
			ForceDelete().
			Exec(ctx); err != nil {
			return fmt.Errorf("delete user contacts: %w", err)
		}

		_, err := tx.NewUpdate().
			Model((*models.User)(nil)).
			Where("uid = ?", userUID).
			Set("email = ?", ReleasedUserEmail(userUID)).
			Set("email_verified_at = NULL").
			Set("updated_at = ?", now).
			Exec(ctx)
		if err != nil {
			return fmt.Errorf("release the address: %w", err)
		}

		return nil
	})
}
