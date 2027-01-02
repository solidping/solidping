package postgres

import (
	"context"
	"fmt"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// ListChecksForDegradedEval returns the degraded evaluator's work queue (spec
// 2026-09-22-03).
//
// Enabled, non-internal, live checks only: a paused check has no probe stream to
// reason about, and the internal self-stats checks are plumbing nobody wants an
// intermittence notification for.
//
// Only checks with `degraded_enabled` set are returned: a disabled check is not
// evaluated at all. Turning the flag off resolves any open degraded incident in
// the same request (checks.Service.UpdateCheck), because the sweep will never
// look at that check again.
//
// Ordered oldest-evaluated first (NULLs, i.e. never evaluated, first) so a
// bounded per-sweep limit still gives every check a turn on a large install
// instead of starving the tail forever — the same rotation
// ListEnabledSLOAlertPolicies uses.
func (s *Service) ListChecksForDegradedEval(ctx context.Context, limit int) ([]*models.Check, error) {
	var checks []*models.Check

	query := s.db.NewSelect().
		Model(&checks).
		Where("enabled = ?", true).
		Where("degraded_enabled = ?", true).
		Where("internal = ?", false).
		Where("deleted_at IS NULL").
		Order("degraded_evaluated_at ASC NULLS FIRST")

	if limit > 0 {
		query = query.Limit(limit)
	}

	if err := query.Scan(ctx); err != nil {
		return nil, fmt.Errorf("list checks for degraded eval: %w", err)
	}

	return checks, nil
}
