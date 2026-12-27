package postgres

import (
	"context"

	"github.com/uptrace/bun"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// oldestResultPerCheckSQL builds the statement ListOldestResultPerCheck runs,
// so that the plan test can EXPLAIN the exact production statement.
//
// It probes results_raw_idx or results_aggregated_idx once per check: both
// start with (organization_uid, check_uid) and end with period_start, so the
// oldest row of a check is one index descent, whatever the history holds.
// Starting from `checks` also leaves out the rows of a hard-deleted check.
func oldestResultPerCheckSQL(filter *models.OldestResultsFilter) (string, []any) {
	args := []any{filter.OrganizationUID, filter.PeriodType, filter.Before}
	statuses := ""

	if len(filter.ExcludeStatuses) > 0 {
		statuses = "AND (res.status IS NULL OR res.status NOT IN (?))"

		args = append(args, bun.List(filter.ExcludeStatuses))
	}

	query := `
		SELECT c.uid AS check_uid, oldest.region, oldest.period_start
		FROM checks AS c
		CROSS JOIN LATERAL (
			SELECT res.region, res.period_start
			FROM results AS res
			WHERE res.organization_uid = ?
				AND res.check_uid = c.uid
				AND res.period_type = ?
				AND res.period_type ` + filter.TierPredicate() + `
				AND res.period_start < ?
				` + statuses + `
			ORDER BY res.period_start
			LIMIT 1
		) AS oldest
		WHERE c.organization_uid = ?
		ORDER BY oldest.period_start, c.uid
		LIMIT ?`

	return query, append(args, filter.OrganizationUID, filter.Limit)
}

// ListOldestResultPerCheck implements db.Service.
func (s *Service) ListOldestResultPerCheck(
	ctx context.Context, filter *models.OldestResultsFilter,
) ([]models.OldestResult, error) {
	var rows []models.OldestResult

	query, args := oldestResultPerCheckSQL(filter)
	if err := s.db.NewRaw(query, args...).Scan(ctx, &rows); err != nil {
		return nil, err
	}

	return rows, nil
}
