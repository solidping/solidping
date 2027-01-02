package sqlbase

import (
	"context"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// CreateSeverity inserts a new severity row.
func (s *Store) CreateSeverity(ctx context.Context, severity *models.Severity) error {
	if severity.Channels == "" {
		severity.Channels = "[]"
	}
	_, err := s.db.NewInsert().Model(severity).Exec(ctx)

	return err
}

// ListSeverities returns every live severity in the org.
func (s *Store) ListSeverities(
	ctx context.Context, filter *models.ListSeveritiesFilter,
) ([]*models.Severity, error) {
	var rows []*models.Severity
	query := s.db.NewSelect().Model(&rows).Where("deleted_at IS NULL")
	if filter != nil && filter.OrganizationUID != "" {
		query = query.Where("organization_uid = ?", filter.OrganizationUID)
	}
	query = query.Order("is_default DESC", "slug ASC")

	if err := query.Scan(ctx); err != nil {
		return nil, err
	}

	return rows, nil
}
