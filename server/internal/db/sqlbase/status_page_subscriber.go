package sqlbase

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/uptrace/bun"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// hashStoredConfirmToken returns the at-rest form of a confirm token. The
// consumed sentinel and already-hashed (64 lowercase hex) values pass through
// untouched, everything else is hashed (models.HashSubscriberToken) so the
// plaintext never lands in the table.
func hashStoredConfirmToken(token string) string {
	if token == "" || strings.HasPrefix(token, "consumed:") || len(token) == 64 {
		return token
	}

	return models.HashSubscriberToken(token)
}

// hashStoredUnsubscribeToken returns the at-rest form of an unsubscribe token:
// already-hashed values pass through, everything else (the signed token or a
// legacy plaintext one) is hashed.
func hashStoredUnsubscribeToken(token string) string {
	if token == "" || len(token) == 64 {
		return token
	}

	return models.HashSubscriberToken(token)
}

// CreateSubscriber inserts a new status page subscriber row. The caller's
// struct keeps the PLAINTEXT tokens (the service needs them to build the
// confirm/unsubscribe links); only the stored copy is hashed.
func (s *Store) CreateSubscriber(ctx context.Context, sub *models.StatusPageSubscriber) error {
	stored := *sub
	stored.ConfirmToken = hashStoredConfirmToken(sub.ConfirmToken)
	stored.UnsubscribeToken = hashStoredUnsubscribeToken(sub.UnsubscribeToken)

	_, err := s.db.NewInsert().Model(&stored).Exec(ctx)

	return err
}

// GetSubscriber retrieves a non-deleted subscriber by UID, scoped to the page.
func (s *Store) GetSubscriber(
	ctx context.Context, statusPageUID, uid string,
) (*models.StatusPageSubscriber, error) {
	sub := new(models.StatusPageSubscriber)

	err := s.db.NewSelect().
		Model(sub).
		Where("uid = ?", uid).
		Where("status_page_uid = ?", statusPageUID).
		Where("deleted_at IS NULL").
		Scan(ctx)
	if err != nil {
		return nil, err
	}

	return sub, nil
}

// GetSubscriberByConfirmToken retrieves a non-deleted subscriber by confirm
// token. The presented value is hashed and matched, with a plaintext fallback
// so rows stored before the hash migration keep confirming.
func (s *Store) GetSubscriberByConfirmToken(
	ctx context.Context, token string,
) (*models.StatusPageSubscriber, error) {
	sub := new(models.StatusPageSubscriber)

	err := s.db.NewSelect().
		Model(sub).
		Where("confirm_token = ? OR confirm_token = ?", models.HashSubscriberToken(token), token).
		Where("deleted_at IS NULL").
		Scan(ctx)
	if err != nil {
		return nil, err
	}

	return sub, nil
}

// GetSubscriberByUnsubToken retrieves a non-deleted subscriber by unsubscribe
// token. The presented value is hashed and matched, with a plaintext fallback
// for legacy random tokens stored before the hash migration.
func (s *Store) GetSubscriberByUnsubToken(
	ctx context.Context, token string,
) (*models.StatusPageSubscriber, error) {
	sub := new(models.StatusPageSubscriber)

	err := s.db.NewSelect().
		Model(sub).
		Where("unsubscribe_token = ? OR unsubscribe_token = ?", models.HashSubscriberToken(token), token).
		Where("deleted_at IS NULL").
		Scan(ctx)
	if err != nil {
		return nil, err
	}

	return sub, nil
}

// FindAnySubscriber returns the most recent subscriber matching the unique
// tuple, including soft-deleted rows, or sql.ErrNoRows when none exists. Used
// to soft-undelete on re-subscribe instead of inserting a duplicate.
func (s *Store) FindAnySubscriber(
	ctx context.Context, statusPageUID, email string, scope models.SubscriberScope, incidentUID *string,
) (*models.StatusPageSubscriber, error) {
	sub := new(models.StatusPageSubscriber)

	query := s.db.NewSelect().
		Model(sub).
		Where("status_page_uid = ?", statusPageUID).
		Where("email = ?", email).
		Where("scope = ?", string(scope)).
		Order("created_at DESC").
		Limit(1)

	if incidentUID != nil {
		query = query.Where("incident_uid = ?", *incidentUID)
	} else {
		query = query.Where("incident_uid IS NULL")
	}

	if err := query.Scan(ctx); err != nil {
		return nil, err
	}

	return sub, nil
}

// ConfirmSubscriber sets confirmed_at and consumes the confirm token by
// replacing it with a non-reusable sentinel (the row UID prefixed with
// "consumed:") so the opaque token can no longer be looked up while preserving
// the NOT NULL + unique-index constraints. Returns sql.ErrNoRows when the row
// is already gone.
func (s *Store) ConfirmSubscriber(ctx context.Context, uid string, confirmedAt time.Time) error {
	_, err := s.db.NewUpdate().
		Model((*models.StatusPageSubscriber)(nil)).
		Set("confirmed_at = ?", confirmedAt).
		Set("confirm_token = ?", "consumed:"+uid).
		Where("uid = ?", uid).
		Where("deleted_at IS NULL").
		Exec(ctx)

	return err
}

// ResubscribeSubscriber soft-undeletes an existing row and refreshes its tokens
// and confirmation state so a returning visitor must confirm again. The new
// confirm token's issue time (confirm_sent_at) restarts its expiry. Both
// tokens arrive as plaintext and are hashed before the update; the
// unsubscribe token is deterministic (a signed link token), so it does not
// rotate across re-subscribes. The row takes the new choice of components, nil
// (the whole page) included.
func (s *Store) ResubscribeSubscriber(
	ctx context.Context, uid, confirmToken, unsubscribeToken string, componentUIDs []string,
) error {
	sentAt := time.Now().UTC()

	_, err := s.db.NewUpdate().
		Model(&models.StatusPageSubscriber{
			UID:              uid,
			ConfirmToken:     hashStoredConfirmToken(confirmToken),
			UnsubscribeToken: hashStoredUnsubscribeToken(unsubscribeToken),
			ConfirmSentAt:    &sentAt,
			ComponentUIDs:    componentUIDs,
		}).
		// deleted_at and confirmed_at are nil in the model: both are cleared.
		Column("deleted_at", "confirmed_at", "confirm_token", "unsubscribe_token",
			"confirm_sent_at", columnComponentUIDs).
		WherePK().
		Exec(ctx)

	return err
}

// columnComponentUIDs is written through the model only, so that nil reaches
// the database as NULL and not as the JSON value null.
const columnComponentUIDs = "component_uids"

// UpdateSubscriberComponents replaces the components a live subscriber
// follows; nil is the whole page. Returns sql.ErrNoRows when the row is gone.
func (s *Store) UpdateSubscriberComponents(ctx context.Context, uid string, componentUIDs []string) error {
	result, err := s.db.NewUpdate().
		Model(&models.StatusPageSubscriber{UID: uid, ComponentUIDs: componentUIDs}).
		Column(columnComponentUIDs).
		WherePK().
		Where("deleted_at IS NULL").
		Exec(ctx)
	if err != nil {
		return err
	}

	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}

	if rows == 0 {
		return sql.ErrNoRows
	}

	return nil
}

// ApplyComponentReplacements is ReplaceSubscriberComponents inside its
// transaction. subs are the page's subscribers that follow chosen components.
func ApplyComponentReplacements(
	ctx context.Context, tx bun.Tx, subs []*models.StatusPageSubscriber, replacements map[string]string,
) error {
	for _, sub := range subs {
		next, changed := replaceComponentUIDs(sub.ComponentUIDs, replacements)
		if !changed {
			continue
		}

		sub.ComponentUIDs = next

		if _, err := tx.NewUpdate().Model(sub).Column(columnComponentUIDs).WherePK().Exec(ctx); err != nil {
			return fmt.Errorf("replace subscriber components: %w", err)
		}
	}

	return nil
}

// replaceComponentUIDs swaps the replaced UIDs of a list, each UID kept once,
// and reports whether anything changed.
func replaceComponentUIDs(current []string, replacements map[string]string) ([]string, bool) {
	out := make([]string, 0, len(current))
	changed := false

	for _, uid := range current {
		if next, ok := replacements[uid]; ok {
			uid, changed = next, true
		}

		if !slices.Contains(out, uid) {
			out = append(out, uid)
		}
	}

	return out, changed
}

// SubscribersWithComponentsQuery selects the live subscribers of a page that
// follow chosen components, in a stable order so that two locking readers
// cannot deadlock.
func SubscribersWithComponentsQuery(
	idb bun.IDB, subs *[]*models.StatusPageSubscriber, statusPageUID string,
) *bun.SelectQuery {
	return idb.NewSelect().
		Model(subs).
		Where("status_page_uid = ?", statusPageUID).
		Where("component_uids IS NOT NULL").
		Where("deleted_at IS NULL").
		Order("uid ASC")
}

// DeleteExpiredUnconfirmedSubscribers hard-deletes subscriptions that were
// never confirmed and whose confirm token was issued before `before` (rows
// older than confirm_sent_at fall back to created_at). Confirmed rows are
// never touched, whatever their age.
func (s *Store) DeleteExpiredUnconfirmedSubscribers(ctx context.Context, before time.Time) (int64, error) {
	result, err := s.db.NewDelete().
		Model((*models.StatusPageSubscriber)(nil)).
		Where("confirmed_at IS NULL").
		WhereGroup(" AND ", func(q *bun.DeleteQuery) *bun.DeleteQuery {
			return q.
				Where("confirm_sent_at IS NOT NULL AND confirm_sent_at < ?", before).
				WhereOr("confirm_sent_at IS NULL AND created_at < ?", before)
		}).
		Exec(ctx)
	if err != nil {
		return 0, fmt.Errorf("delete expired unconfirmed subscribers: %w", err)
	}

	rows, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("delete expired unconfirmed subscribers rows: %w", err)
	}

	return rows, nil
}

// UpdateSubscriberDelivery records the outcome of a webhook/Slack delivery:
// the consecutive-failure counter and, when the circuit breaker trips, the
// disable timestamp. disabledAt nil CLEARS the column, so a re-enable goes
// through the same call.
func (s *Store) UpdateSubscriberDelivery(
	ctx context.Context, uid string, failureCount int, disabledAt *time.Time,
) error {
	_, err := s.db.NewUpdate().
		Model((*models.StatusPageSubscriber)(nil)).
		Set("failure_count = ?", failureCount).
		Set("disabled_at = ?", disabledAt).
		Where("uid = ?", uid).
		Where("deleted_at IS NULL").
		Exec(ctx)

	return err
}

// SoftDeleteSubscriber sets deleted_at on a subscriber (unsubscribe).
func (s *Store) SoftDeleteSubscriber(ctx context.Context, uid string) error {
	_, err := s.db.NewUpdate().
		Model((*models.StatusPageSubscriber)(nil)).
		Set("deleted_at = ?", time.Now()).
		Where("uid = ?", uid).
		Where("deleted_at IS NULL").
		Exec(ctx)

	return err
}

// ListConfirmedSubscribers returns confirmed, non-deleted subscribers for the
// page: all page-scoped subscribers plus incident-scoped subscribers matching
// incidentUID (when provided).
func (s *Store) ListConfirmedSubscribers(
	ctx context.Context, statusPageUID string, incidentUID *string,
) ([]*models.StatusPageSubscriber, error) {
	var subs []*models.StatusPageSubscriber

	query := s.db.NewSelect().
		Model(&subs).
		Where("status_page_uid = ?", statusPageUID).
		Where("confirmed_at IS NOT NULL").
		Where("deleted_at IS NULL")

	if incidentUID != nil {
		query = query.WhereGroup(" AND ", func(q *bun.SelectQuery) *bun.SelectQuery {
			return q.
				Where("scope = ?", string(models.SubscriberScopePage)).
				WhereOr("scope = ? AND incident_uid = ?", string(models.SubscriberScopeIncident), *incidentUID)
		})
	} else {
		query = query.Where("scope = ?", string(models.SubscriberScopePage))
	}

	if err := query.Scan(ctx); err != nil {
		return nil, err
	}

	return subs, nil
}

// ListSubscribers returns all non-deleted subscribers for a page (admin view).
func (s *Store) ListSubscribers(
	ctx context.Context, statusPageUID string,
) ([]*models.StatusPageSubscriber, error) {
	var subs []*models.StatusPageSubscriber

	err := s.db.NewSelect().
		Model(&subs).
		Where("status_page_uid = ?", statusPageUID).
		Where("deleted_at IS NULL").
		Order("created_at DESC").
		Scan(ctx)
	if err != nil {
		return nil, err
	}

	return subs, nil
}
