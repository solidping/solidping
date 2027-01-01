package sqlbase

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// GetMonthlyUsage returns the current counter value, or 0 when no row exists.
func (s *Store) GetMonthlyUsage(
	ctx context.Context, orgUID, kind, periodStart string,
) (int, error) {
	var counter models.OrgUsageCounter

	err := s.db.NewSelect().
		Model(&counter).
		Where("organization_uid = ?", orgUID).
		Where("kind = ?", kind).
		Where("period_start = ?", periodStart).
		Limit(1).
		Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("get monthly usage: %w", err)
	}

	return counter.Count, nil
}
