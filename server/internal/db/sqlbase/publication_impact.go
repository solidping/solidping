package sqlbase

import (
	"context"
	"fmt"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// ListPublicationImpacts returns every impact row of a publication, oldest
// first: the current levels (ended_at NULL) and their history.
func (s *Store) ListPublicationImpacts(
	ctx context.Context, orgUID, pubUID string,
) ([]*models.IncidentPublicationImpact, error) {
	var rows []*models.IncidentPublicationImpact

	err := s.db.NewSelect().
		Model(&rows).
		Where("organization_uid = ?", orgUID).
		Where("incident_publication_uid = ?", pubUID).
		Order("started_at ASC", "uid ASC").
		Scan(ctx)
	if err != nil {
		return nil, err
	}

	return rows, nil
}

// ListOpenImpactsForPage returns the current impact rows of the page's live,
// non-resolved publications: what the component list renders instead of the
// live check status.
func (s *Store) ListOpenImpactsForPage(
	ctx context.Context, orgUID, pageUID string,
) ([]*models.IncidentPublicationImpact, error) {
	var rows []*models.IncidentPublicationImpact

	err := s.db.NewSelect().
		Model(&rows).
		Where("ipi.organization_uid = ?", orgUID).
		Where("ipi.ended_at IS NULL").
		Where("ipi.incident_publication_uid IN (?)", s.db.NewSelect().
			Table("incident_publications").
			Column("uid").
			Where("organization_uid = ?", orgUID).
			Where("status_page_uid = ?", pageUID).
			Where("deleted_at IS NULL").
			Where("resolved_at IS NULL").
			Where("public_state <> ?", string(models.PublicationStateResolved))).
		Scan(ctx)
	if err != nil {
		return nil, err
	}

	return rows, nil
}

// ApplyImpactChanges is SetPublicationImpacts inside its transaction.
func ApplyImpactChanges(
	ctx context.Context, tx bun.Tx, orgUID, pubUID string,
	changes []models.ImpactChange, opts models.ImpactWriteOptions,
) ([]models.ImpactTransition, error) {
	if opts.Publication != nil {
		if _, err := incidentPublicationUpdateQuery(tx, pubUID, opts.Publication).Exec(ctx); err != nil {
			return nil, fmt.Errorf("update publication: %w", err)
		}
	}

	var open []*models.IncidentPublicationImpact

	if err := tx.NewSelect().Model(&open).
		Where("organization_uid = ?", orgUID).
		Where("incident_publication_uid = ?", pubUID).
		Where("ended_at IS NULL").
		Scan(ctx); err != nil {
		return nil, fmt.Errorf("read open impacts: %w", err)
	}

	planned, err := models.PlanImpactWrites(open, changes, opts)
	if err != nil {
		return nil, err
	}

	if opts.StatusUpdate != nil && opts.StatusUpdateOnlyIfChanged && len(planned) == 0 {
		// Nothing changed: no update to thread the changes on.
		opts.StatusUpdate = nil
	}

	if opts.StatusUpdate != nil {
		if _, err := tx.NewInsert().Model(opts.StatusUpdate).Exec(ctx); err != nil {
			return nil, fmt.Errorf("insert status update: %w", err)
		}
	}

	transitions := make([]models.ImpactTransition, 0, len(planned))

	for i := range planned {
		write := &planned[i]

		if write.Open != nil {
			if _, err := tx.NewUpdate().Model((*models.IncidentPublicationImpact)(nil)).
				Set("ended_at = ?", opts.At).
				Where("uid = ?", write.Open.UID).
				Exec(ctx); err != nil {
				return nil, fmt.Errorf("close impact: %w", err)
			}
		}

		if _, err := tx.NewInsert().Model(write.NextRow(orgUID, pubUID, &opts)).Exec(ctx); err != nil {
			return nil, fmt.Errorf("open impact: %w", err)
		}

		transitions = append(transitions, models.ImpactTransition{
			ResourceUID: write.ResourceUID, From: write.From, To: write.To,
		})
	}

	return transitions, nil
}

// deleteComponents hard-deletes components of a section and returns how many
// there were. It is the only way to delete one: the impact rows of a component
// are deleted with it, so the publications it was affected by are first marked
// to write to everyone, or its followers would miss the rest of the incident.
//
// Resolved publications are marked too: a relapse or a late update sends again.
func deleteComponents(ctx context.Context, tx bun.Tx, sectionUID string, uids []string) (int64, error) {
	if err := widenAudiences(ctx, tx, sectionUID, uids); err != nil {
		return 0, err
	}

	if tx.Dialect().Name() == dialect.PG {
		// An impact written since the statement above is not marked yet. The lock
		// waits for it and refuses the next ones, then the second pass sees it.
		// The publications come first, in the order SetPublicationImpacts locks.
		if _, err := tx.NewSelect().Model((*models.StatusPageResource)(nil)).Column("uid").
			Where("section_uid = ?", sectionUID).
			Where("uid IN (?)", bun.List(uids)).
			Order("uid ASC").
			For("UPDATE").Exec(ctx); err != nil {
			return 0, fmt.Errorf("lock components: %w", err)
		}

		if err := widenAudiences(ctx, tx, sectionUID, uids); err != nil {
			return 0, err
		}
	}

	res, err := tx.NewDelete().
		Model((*models.StatusPageResource)(nil)).
		Where("section_uid = ?", sectionUID).
		Where("uid IN (?)", bun.List(uids)).
		Exec(ctx)
	if err != nil {
		return 0, fmt.Errorf("delete components: %w", err)
	}

	return res.RowsAffected()
}

// widenAudiences marks the publications that affected one of the components.
func widenAudiences(ctx context.Context, tx bun.Tx, sectionUID string, uids []string) error {
	_, err := tx.NewUpdate().
		Model((*models.IncidentPublication)(nil)).
		Set("audience_everyone = ?", true).
		Where("audience_everyone = ?", false).
		Where("uid IN (?)", tx.NewSelect().
			TableExpr("incident_publication_impacts AS i").
			Join("JOIN status_page_resources AS r ON r.uid = i.status_page_resource_uid").
			ColumnExpr("i.incident_publication_uid").
			Where("r.section_uid = ?", sectionUID).
			Where("r.uid IN (?)", bun.List(uids)).
			Where("i.impact <> ?", string(models.ComponentImpactOperational))).
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("widen publication audiences: %w", err)
	}

	return nil
}
