package sqlite

import (
	"context"

	"github.com/uptrace/bun"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// oldestResultPerCheckSQL builds the statement ListOldestResultPerCheck runs,
// so that the plan test can EXPLAIN the exact production statement.
//
// It is the Postgres statement without LATERAL, which SQLite does not have: a
// correlated sub-select finds the oldest row of each check, one descent of
// results_raw_idx or results_aggregated_idx per check, whatever the history
// holds. Starting from `checks` also leaves out the rows of a hard-deleted
// check, which can exist here (PRAGMA foreign_keys is per connection).
//
// CROSS JOIN is SQLite's way to fix the join order: `checks` drives.
func oldestResultPerCheckSQL(filter *models.OldestResultsFilter) (string, []any) {
	args := []any{filter.OrganizationUID, filter.PeriodType, filter.Before}
	statuses := ""

	if len(filter.ExcludeStatuses) > 0 {
		statuses = "AND (res.status IS NULL OR res.status NOT IN (?))"

		args = append(args, bun.List(filter.ExcludeStatuses))
	}

	query := `
		SELECT c.uid AS check_uid, oldest.region AS region, oldest.period_start AS period_start
		FROM checks AS c
		CROSS JOIN results AS oldest ON oldest.uid = (
			SELECT res.uid
			FROM results AS res
			WHERE res.organization_uid = ?
				AND res.check_uid = c.uid
				AND res.period_type = ?
				AND res.period_type ` + filter.TierPredicate() + `
				AND res.period_start < ?
				` + statuses + `
			ORDER BY res.period_start
			LIMIT 1
		)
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
