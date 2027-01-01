package sqlbase

import (
	"context"
	"fmt"

	"github.com/uptrace/bun"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// ListCheckJobsByRegion returns every check_job carrying the given region
// slug, across all organizations. See db.Service for the full contract.
func (s *Store) ListCheckJobsByRegion(ctx context.Context, region string) ([]*models.CheckJob, error) {
	var jobs []*models.CheckJob

	if err := s.db.NewSelect().
		Model(&jobs).
		Where("region = ?", region).
		Scan(ctx); err != nil {
		return nil, fmt.Errorf("list check jobs by region: %w", err)
	}

	return jobs, nil
}

// LoadChecksByUIDs hydrates the check rows for a UID set, dropping soft-deleted
// rows. Returns nil for an empty set rather than issuing a pointless query.
func LoadChecksByUIDs(ctx context.Context, idb bun.IDB, uids []string) ([]*models.Check, error) {
	if len(uids) == 0 {
		return nil, nil
	}

	var checks []*models.Check
	if err := idb.NewSelect().
		Model(&checks).
		Where("uid IN (?)", bun.List(uids)).
		Where("deleted_at IS NULL").
		Scan(ctx); err != nil {
		return nil, fmt.Errorf("load checks by uid: %w", err)
	}

	return checks, nil
}

// MergeUIDs unions two UID slices, preserving first-seen order.
func MergeUIDs(first, second []string) []string {
	seen := make(map[string]bool, len(first)+len(second))
	out := make([]string, 0, len(first)+len(second))

	for _, list := range [][]string{first, second} {
		for _, uid := range list {
			if seen[uid] {
				continue
			}

			seen[uid] = true

			out = append(out, uid)
		}
	}

	return out
}
