package postgres

import (
	"context"
	"fmt"

	"github.com/uptrace/bun"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/db/sqlbase"
)

// SetPublicationImpacts applies impact changes to a publication in one
// transaction: for each changed component it closes the open row and opens
// the next one. An operational change only closes the open row (recorded as
// an operational row closed at once, so the timeline keeps the change); a
// change to the current level is a no-op. Returns the transitions applied.
func (s *Service) SetPublicationImpacts(
	ctx context.Context, orgUID, pubUID string, changes []models.ImpactChange, opts models.ImpactWriteOptions,
) ([]models.ImpactTransition, error) {
	var transitions []models.ImpactTransition

	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		// Serialize every impact write on the publication: two writers closing
		// and opening the same component would otherwise both pass the read and
		// one would hit the partial unique index.
		if _, err := tx.NewSelect().Table("incident_publications").Column("uid").
			Where("uid = ?", pubUID).For("UPDATE").Exec(ctx); err != nil {
			return fmt.Errorf("lock publication: %w", err)
		}

		var err error

		transitions, err = sqlbase.ApplyImpactChanges(ctx, tx, orgUID, pubUID, changes, opts)

		return err
	})
	if err != nil {
		return nil, err
	}

	return transitions, nil
}
