package db

import (
	"context"
	"fmt"

	"github.com/uptrace/bun"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// ChangeCheckConnections adds and removes integration bindings of one check in
// one transaction. The bindings it does not name are left as they are, with
// their settings; adding one already there is not an error. Shared by both
// engines.
func ChangeCheckConnections(
	ctx context.Context, idb *bun.DB, check *models.Check, addUIDs, removeUIDs []string,
) error {
	return idb.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if len(removeUIDs) > 0 {
			if _, err := tx.NewDelete().
				Model((*models.CheckConnection)(nil)).
				Where("check_uid = ?", check.UID).
				Where("integration_uid IN (?)", bun.List(removeUIDs)).
				Exec(ctx); err != nil {
				return fmt.Errorf("remove check integrations: %w", err)
			}
		}

		if len(addUIDs) == 0 {
			return nil
		}

		rows := make([]*models.CheckConnection, 0, len(addUIDs))
		for _, uid := range addUIDs {
			rows = append(rows, models.NewCheckConnection(check.UID, uid, check.OrganizationUID))
		}

		if _, err := tx.NewInsert().
			Model(&rows).
			On("CONFLICT (check_uid, integration_uid) DO NOTHING").
			Exec(ctx); err != nil {
			return fmt.Errorf("add check integrations: %w", err)
		}

		return nil
	})
}
