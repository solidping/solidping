package postgres

import (
	"context"
	"fmt"

	"github.com/uptrace/bun"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/db/sqlbase"
)

// ReplaceSubscriberComponents swaps component UIDs (old UID to new UID) in the
// lists of the page's live subscribers, for components recreated by one
// operation. Read and write happen in one transaction.
func (s *Service) ReplaceSubscriberComponents(
	ctx context.Context, statusPageUID string, replacements map[string]string,
) error {
	if len(replacements) == 0 {
		return nil
	}

	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		// The rows are locked until the commit, so a choice saved at the same
		// time waits and is not overwritten by this stale read.
		var subs []*models.StatusPageSubscriber

		if err := sqlbase.SubscribersWithComponentsQuery(tx, &subs, statusPageUID).For("UPDATE").Scan(ctx); err != nil {
			return fmt.Errorf("list subscribers with components: %w", err)
		}

		return sqlbase.ApplyComponentReplacements(ctx, tx, subs, replacements)
	})
}
