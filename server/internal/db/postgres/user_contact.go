package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/uptrace/bun"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// DeleteUserContact soft-deletes a contact by UID and hard-deletes the
// notification route that pointed at it.
//
// The route MUST go explicitly. `user_notification_routes.contact_uid` carries
// an `on delete cascade` FK, but a cascade only fires on a HARD delete, so a
// soft-deleted contact used to leave its route behind forever: an undeletable
// ghost row in the dashboard, and per-dispatch warning noise in the escalation
// job. `user_notification_routes` has no `deleted_at` — hard delete is the
// design for that table.
//
// Both writes run in one transaction, route first: if it fails midway the
// contact is still live and simply keeps its route, which is a consistent
// state. Revive is unaffected — UpsertUserContact clears deleted_at and every
// caller re-creates the route (CreateContact, EnsureUserNotificationRoute).
func (s *Service) DeleteUserContact(ctx context.Context, uid string) error {
	now := time.Now()

	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.NewDelete().
			Model((*models.UserNotificationRoute)(nil)).
			Where("contact_uid::text = ?", uid).
			Exec(ctx); err != nil {
			return fmt.Errorf("delete notification route: %w", err)
		}

		if _, err := tx.NewUpdate().
			Model((*models.UserContact)(nil)).
			Where("uid::text = ?", uid).
			Set("deleted_at = ?", now).
			Set("updated_at = ?", now).
			Exec(ctx); err != nil {
			return fmt.Errorf("soft-delete contact: %w", err)
		}

		return nil
	})
	if err != nil {
		return fmt.Errorf("delete user contact: %w", err)
	}

	return nil
}

// GetUserContact returns a single non-deleted contact by UID.
func (s *Service) GetUserContact(ctx context.Context, uid string) (*models.UserContact, error) {
	var contact models.UserContact

	err := s.db.NewSelect().
		Model(&contact).
		Where("uid::text = ?", uid).
		Where("deleted_at IS NULL").
		Limit(1).
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("get user contact: %w", err)
	}

	return &contact, nil
}

// SetUserContactVerifyState writes the in-flight verification columns
// (code hash, expiry, attempt count) on a contact. Passing nil codeHash /
// expiresAt clears the pending code while preserving the attempt count.
func (s *Service) SetUserContactVerifyState(
	ctx context.Context, uid string, codeHash *string, expiresAt *time.Time, attempts int,
) error {
	_, err := s.db.NewUpdate().
		Model((*models.UserContact)(nil)).
		Where("uid::text = ?", uid).
		Set("verify_code_hash = ?", codeHash).
		Set("verify_expires_at = ?", expiresAt).
		Set("verify_attempts = ?", attempts).
		Set("updated_at = ?", time.Now()).
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("set user contact verify state: %w", err)
	}

	return nil
}

// MarkUserContactVerified stamps verified_at and clears the pending
// verification columns.
func (s *Service) MarkUserContactVerified(ctx context.Context, uid string, verifiedAt time.Time) error {
	_, err := s.db.NewUpdate().
		Model((*models.UserContact)(nil)).
		Where("uid::text = ?", uid).
		Set("verified_at = ?", verifiedAt).
		Set("verify_code_hash = NULL").
		Set("verify_expires_at = NULL").
		Set("verify_attempts = 0").
		Set("updated_at = ?", verifiedAt).
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("mark user contact verified: %w", err)
	}

	return nil
}

// SetRouteEnabled toggles the enabled flag on a route.
func (s *Service) SetRouteEnabled(ctx context.Context, routeUID string, enabled bool) error {
	_, err := s.db.NewUpdate().
		Model((*models.UserNotificationRoute)(nil)).
		Where("uid::text = ?", routeUID).
		Set("enabled = ?", enabled).
		Set("updated_at = ?", time.Now()).
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("set route enabled: %w", err)
	}

	return nil
}

// ReorderRoutes sets the position of each route to its index in routeUIDs.
func (s *Service) ReorderRoutes(ctx context.Context, userUID, orgUID string, routeUIDs []string) error {
	now := time.Now()

	for i, uid := range routeUIDs {
		_, err := s.db.NewUpdate().
			Model((*models.UserNotificationRoute)(nil)).
			Where("uid::text = ?", uid).
			Where("user_uid = ?", userUID).
			Where("org_uid = ?", orgUID).
			Set("position = ?", i).
			Set("updated_at = ?", now).
			Exec(ctx)
		if err != nil {
			return fmt.Errorf("reorder route %s: %w", uid, err)
		}
	}

	return nil
}

// GetSlackChannelForOrg returns the org's Slack channel: the one flagged
// default, else the oldest. An org may hold several Slack integrations (one
// per workspace), and every per-user Slack DM — the test button, escalation
// pages, operator notices — pages through whichever this returns, so an
// unordered LIMIT 1 meant the DM could land in a different workspace between
// two calls (spec 2026-09-18-02).
func (s *Service) GetSlackChannelForOrg(ctx context.Context, orgUID string) (*models.Integration, error) {
	var channel models.Integration

	err := s.db.NewSelect().
		Model(&channel).
		Where("organization_uid = ?", orgUID).
		Where("type = ?", models.ConnectionTypeSlack).
		Where("enabled = true").
		Where("deleted_at IS NULL").
		Order("is_default DESC", "created_at ASC").
		Limit(1).
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("get slack channel for org: %w", err)
	}

	return &channel, nil
}
