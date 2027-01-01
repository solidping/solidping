package sqlbase

import (
	"context"
	"fmt"
	"time"

	"github.com/uptrace/bun"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// ListUserContactsWithRoutes returns the ordered notification routes for a user
// in an org, with the contact relation eagerly loaded.
func (s *Store) ListUserContactsWithRoutes(
	ctx context.Context, userUID, orgUID string,
) ([]*models.UserNotificationRoute, error) {
	var routes []*models.UserNotificationRoute

	err := s.db.NewSelect().
		Model(&routes).
		Relation("Contact").
		Where("user_notification_route.user_uid = ?", userUID).
		Where("user_notification_route.org_uid = ?", orgUID).
		// Exclude routes whose contact is soft-deleted or missing.
		//
		// This must NOT be `contact.deleted_at IS NULL` — that reads like the
		// obvious soft-delete guard and is in fact a tautology. `Contact` is a
		// belongs-to relation on a soft-delete model, so bun puts the
		// soft-delete predicate in the LEFT JOIN's ON clause
		// (bun@v1.2.18/relation_join.go, appendHasOneJoin: `... ON (contact.uid
		// = ...) AND contact.deleted_at IS NULL`). A soft-deleted contact
		// therefore fails the join and every contact.* column comes back NULL,
		// so `contact.deleted_at IS NULL` evaluates TRUE and lets the orphaned
		// route through with a nil Contact — the ghost row this guard was meant
		// to hide. Requiring the joined row instead turns the LEFT JOIN into an
		// effective inner join, which also covers routes whose contact row is
		// gone outright.
		Where("contact.uid IS NOT NULL").
		OrderExpr("user_notification_route.position ASC, user_notification_route.created_at ASC").
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("list user contacts with routes: %w", err)
	}

	return routes, nil
}

// EnsureDefaultEmailRoute idempotently seeds one email contact + route.
func (s *Store) EnsureDefaultEmailRoute(
	ctx context.Context, userUID, orgUID, email string,
) error {
	now := time.Now()

	contact := models.NewUserContact(userUID, orgUID, models.UserContactTypeEmail, email, "")
	contact.VerifiedAt = &now

	// Insert the contact; ignore conflict (same user+org+type+value).
	_, err := s.db.NewInsert().
		Model(contact).
		On("CONFLICT (user_uid, organization_uid, type, value) DO NOTHING").
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("ensure default email contact: %w", err)
	}

	// Fetch the canonical UID (either just-inserted or the pre-existing one).
	//
	// WhereAllWithDeleted is load-bearing: the ON CONFLICT above matches on a
	// NON-partial unique index, so a SOFT-DELETED row still conflicts and
	// nothing is inserted. Without this the follow-up SELECT would be
	// auto-filtered to `deleted_at IS NULL` by the soft_delete tag, return
	// sql.ErrNoRows, and turn the whole notifications page into a permanent
	// "Failed to load notification settings" for that user+org.
	var existing models.UserContact

	err = s.db.NewSelect().
		Model(&existing).
		WhereAllWithDeleted().
		Where("user_uid = ?", userUID).
		Where("organization_uid = ?", orgUID).
		Where("type = ?", models.UserContactTypeEmail).
		Where("value = ?", email).
		Limit(1).
		Scan(ctx)
	if err != nil {
		return fmt.Errorf("load default email contact: %w", err)
	}

	// The user deleted the seeded email on purpose. Re-seeding it here — on
	// every page load — would make the email method undeletable, so respect the
	// deletion and leave both the contact and the route alone.
	if existing.DeletedAt != nil {
		return nil
	}

	// Insert the route; ignore conflict (unique on contact_uid).
	route := models.NewUserNotificationRoute(userUID, orgUID, existing.UID, 0)
	_, err = s.db.NewInsert().
		Model(route).
		On("CONFLICT (contact_uid) DO NOTHING").
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("ensure default email route: %w", err)
	}

	return nil
}

// UpsertUserContact creates or restores a contact, and writes the CANONICAL
// uid back into c.
//
// The write-back matters on the restore path: a revive conflicts on
// (user_uid, organization_uid, type, value) and DO UPDATE clears deleted_at on
// the row that is already there, keeping ITS uid. The freshly-generated uid the
// caller handed us was never inserted, so anything that then used c.UID to
// reference the contact (creating its notification route, say) would point at a
// row that does not exist and fail the foreign key. RETURNING makes c.UID the
// uid that is actually in the table, insert or restore.
func (s *Store) UpsertUserContact(ctx context.Context, c *models.UserContact) error {
	_, err := s.db.NewInsert().
		Model(c).
		On("CONFLICT (user_uid, organization_uid, type, value) DO UPDATE").
		Set("label = EXCLUDED.label").
		// A known workspace is never un-learned by a later upsert that does not
		// carry one: the revive path (re-adding a deleted contact) and the
		// generic POST both hand us a team-less contact, and clearing the column
		// would silently demote a verified workspace back to "unknown".
		Set("team_id = coalesce(EXCLUDED.team_id, \"user_contact\".team_id)").
		// Same for the cached DM channel: a re-connect hands us a channel-less
		// contact, and clearing the cache would cost one extra round trip on the
		// next page for no reason at all.
		Set("dm_channel_id = coalesce(EXCLUDED.dm_channel_id, \"user_contact\".dm_channel_id)").
		// A re-subscribe with a rotated web push auth key (same endpoint, new
		// secret) lands on the same public value and therefore on this conflict:
		// without these sets the stored envelope would keep the dead key and the
		// subscription would page a browser that no longer accepts it.
		Set("value = EXCLUDED.value").
		Set("value_private = EXCLUDED.value_private").
		// Re-linking or editing a contact is the user's fix for an unreachable
		// recipient: forget the recorded delivery failure.
		Set("delivery_failed_at = NULL").
		Set("delivery_failure_code = NULL").
		Set("deleted_at = NULL").
		Set("updated_at = ?", time.Now()).
		Returning("uid").
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("upsert user contact: %w", err)
	}

	return nil
}

// ClearUserContactVerified removes the verified_at stamp from a contact.
func (s *Store) ClearUserContactVerified(ctx context.Context, uid string) error {
	now := time.Now()

	_, err := s.db.NewUpdate().
		Model((*models.UserContact)(nil)).
		Where("uid = ?", uid).
		Set("verified_at = NULL").
		Set("updated_at = ?", now).
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("clear user contact verified: %w", err)
	}

	return nil
}

// SetUserContactDMChannel caches the provider-side DM conversation id on a
// contact. Passing an empty channelID clears the cache, which is what a sender
// does when Discord answers 404 for a channel it once handed us.
func (s *Store) SetUserContactDMChannel(ctx context.Context, uid, channelID string) error {
	now := time.Now()

	query := s.db.NewUpdate().
		Model((*models.UserContact)(nil)).
		Where("uid = ?", uid).
		Set("updated_at = ?", now)

	if channelID == "" {
		query = query.Set("dm_channel_id = NULL")
	} else {
		query = query.Set("dm_channel_id = ?", channelID)
	}

	if _, err := query.Exec(ctx); err != nil {
		return fmt.Errorf("set user contact dm channel: %w", err)
	}

	return nil
}

// SetUserContactDeliveryFailure records that a provider rejected the contact
// as an unreachable recipient. A nil failedAt (and empty code) clears it.
func (s *Store) SetUserContactDeliveryFailure(
	ctx context.Context, uid string, failedAt *time.Time, code string,
) error {
	query := s.db.NewUpdate().
		Model((*models.UserContact)(nil)).
		Where("uid = ?", uid).
		Set("updated_at = ?", time.Now())

	if failedAt == nil {
		query = query.Set("delivery_failed_at = NULL").Set("delivery_failure_code = NULL")
	} else {
		query = query.Set("delivery_failed_at = ?", *failedAt).Set("delivery_failure_code = ?", code)
	}

	if _, err := query.Exec(ctx); err != nil {
		return fmt.Errorf("set user contact delivery failure: %w", err)
	}

	return nil
}

// ListUserContactsByTypeValue returns every live contact with the given type
// and value, across all users and organizations.
//
// The ORDER BY is load-bearing, not cosmetic: one Telegram chat can be linked in
// several organizations, and callers that still have to pick a single row must
// pick the SAME one on every call. Oldest link first, UID as the tiebreaker.
func (s *Store) ListUserContactsByTypeValue(
	ctx context.Context, contactType, value string,
) ([]*models.UserContact, error) {
	var contacts []*models.UserContact

	err := s.db.NewSelect().
		Model(&contacts).
		Where("type = ?", contactType).
		Where("value = ?", value).
		Where("deleted_at IS NULL").
		Order("created_at ASC", "uid ASC").
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("list user contacts by type/value: %w", err)
	}

	return contacts, nil
}

// ListUserContactsByTypes returns every live contact of the given types in ONE
// organization, oldest first with UID as the tiebreaker (same order as
// ListUserContactsByTypeValue). It is the startup credential-backfill sweep's
// read: sealing writes back contact.Value/ValuePrivate scoped to the contact's
// own org, so the scan must be org-scoped too.
func (s *Store) ListUserContactsByTypes(
	ctx context.Context, orgUID string, types []string,
) ([]*models.UserContact, error) {
	var contacts []*models.UserContact

	err := s.db.NewSelect().
		Model(&contacts).
		Where("organization_uid = ?", orgUID).
		Where("type IN (?)", bun.List(types)).
		Where("deleted_at IS NULL").
		Order("created_at ASC", "uid ASC").
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("list user contacts by types: %w", err)
	}

	return contacts, nil
}

// EnsureUserNotificationRoute idempotently creates an enabled route for an
// existing contact, appended after the user's current routes.
func (s *Store) EnsureUserNotificationRoute(ctx context.Context, userUID, orgUID, contactUID string) error {
	count, err := s.db.NewSelect().
		Model((*models.UserNotificationRoute)(nil)).
		Where("user_uid = ?", userUID).
		Where("org_uid = ?", orgUID).
		Count(ctx)
	if err != nil {
		return fmt.Errorf("count user notification routes: %w", err)
	}

	route := models.NewUserNotificationRoute(userUID, orgUID, contactUID, count)

	if _, err := s.db.NewInsert().
		Model(route).
		On("CONFLICT (contact_uid) DO NOTHING").
		Exec(ctx); err != nil {
		return fmt.Errorf("ensure user notification route: %w", err)
	}

	return nil
}
