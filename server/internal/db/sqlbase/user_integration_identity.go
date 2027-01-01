package sqlbase

import (
	"context"
	"fmt"
	"time"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// UpsertUserIntegrationIdentity writes an identity, keyed on
// (integration_uid, user_uid). A member who moves to a different Slack account
// keeps one row rather than accumulating stale ones.
func (s *Store) UpsertUserIntegrationIdentity(
	ctx context.Context, identity *models.UserIntegrationIdentity,
) error {
	identity.UpdatedAt = time.Now()

	_, err := s.db.NewInsert().
		Model(identity).
		On("CONFLICT (integration_uid, user_uid) DO UPDATE").
		Set("external_id = EXCLUDED.external_id").
		Set("display_name = EXCLUDED.display_name").
		Set("source = EXCLUDED.source").
		Set("updated_at = EXCLUDED.updated_at").
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("upsert user integration identity: %w", err)
	}

	return nil
}
