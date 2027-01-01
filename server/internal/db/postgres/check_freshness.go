package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

// ListStaleCandidates returns the sweep's candidates. The first coalesce
// predicate is the floor; the second applies the exact models.Check.StaleThreshold
// in SQL, which Postgres can do natively on the interval column.
//
// It scans the table, once a minute, on purpose: an index on last_result_at
// would make every result rewrite the entries of every index of checks.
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
		Where("coalesce(last_result_at, created_at) < ?::timestamptz - greatest(period * 3, interval '5 minutes')"+
			" - make_interval(secs => coalesce(grace_seconds, 0) + coalesce(max_run_seconds, 0))", now).
		OrderExpr("coalesce(last_result_at, created_at) ASC").
		Limit(limit).
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("list stale candidates: %w", err)
	}

	return checks, nil
}
