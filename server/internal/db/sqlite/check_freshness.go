package sqlite

import (
	"context"
	"fmt"
	"time"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

// ListStaleCandidates returns the sweep's candidates: the floor predicate only.
// SQLite stores `period` as HH:MM:SS text with no interval arithmetic, so the
// exact max(3 × period, 5 min) threshold is applied by the caller — which it
// does on both engines anyway. No index on last_result_at, on purpose: see the
// Postgres version.
func (s *Service) ListStaleCandidates(ctx context.Context, now time.Time, limit int) ([]*models.Check, error) {
	now = now.UTC()
	floor := now.Add(-models.StaleThreshold(0))

	var checks []*models.Check

	err := s.db.NewSelect().
		Model(&checks).
		Where("deleted_at IS NULL").
		Where("enabled = ?", true).
		Where("internal = ?", false).
		Where("status <> ?", models.CheckStatusStale).
		// A private-location monitor awaiting its first agent writes no result
		// on purpose (models.Check.AwaitingFirstAgent). Excluded here, not just
		// skipped by the caller: otherwise every empty location's monitor would
		// sit at the head of this oldest-first batch forever and starve it.
		Where("NOT (type = ? AND status = ?)", string(checkerdef.CheckTypePrivateLocation), models.CheckStatusCreated).
		Where("coalesce(last_result_at, created_at) < ?", floor).
		OrderExpr("coalesce(last_result_at, created_at) ASC").
		Limit(limit).
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("list stale candidates: %w", err)
	}

	return checks, nil
}
