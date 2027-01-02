package sqlite

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

// ListPublicStatusUpdates returns recent status updates for a status page within the given
// history window. Returns an empty slice when the status_updates table does not yet exist.
func (s *Service) ListPublicStatusUpdates(
	ctx context.Context, statusPageUID string, historyDays int,
) ([]*db.PublicStatusUpdate, error) {
	if historyDays <= 0 {
		return []*db.PublicStatusUpdate{}, nil
	}

	type rowResult struct {
		UID            string                `bun:"uid"`
		SectionUID     *string               `bun:"section_uid"`
		CheckUID       *string               `bun:"check_uid"`
		IncidentUID    *string               `bun:"incident_uid"`
		PublicationUID *string               `bun:"incident_publication_uid"`
		Title          string                `bun:"title"`
		BodyMarkdown   string                `bun:"body_markdown"`
		TitleI18n      *models.LocalizedText `bun:"title_i18n,type:jsonb"`
		BodyI18n       *models.LocalizedText `bun:"body_i18n,type:jsonb"`
		Translations   models.Translations   `bun:"translations,type:jsonb"`
		LinkURL        *string               `bun:"link_url"`
		Kind           string                `bun:"kind"`
		PublishedAt    time.Time             `bun:"published_at"`
	}

	var rowResults []rowResult

	rawQuery := fmt.Sprintf(
		`SELECT uid, section_uid, check_uid, incident_uid, incident_publication_uid,
		        title, body_markdown, title_i18n, body_i18n, translations, link_url, kind, published_at
		 FROM status_updates
		 WHERE status_page_uid = ?
		   AND deleted_at IS NULL
		   AND published_at >= datetime('now', '-%d days')
		 ORDER BY published_at DESC
		 LIMIT 100`,
		historyDays,
	)

	err := s.db.NewRaw(rawQuery, statusPageUID).Scan(ctx, &rowResults)
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return []*db.PublicStatusUpdate{}, nil
		}

		return nil, err
	}

	result := make([]*db.PublicStatusUpdate, len(rowResults))
	for idx := range rowResults {
		entry := &rowResults[idx]
		result[idx] = &db.PublicStatusUpdate{
			UID:            entry.UID,
			SectionUID:     entry.SectionUID,
			CheckUID:       entry.CheckUID,
			IncidentUID:    entry.IncidentUID,
			PublicationUID: entry.PublicationUID,
			Title:          entry.Title,
			BodyMarkdown:   entry.BodyMarkdown,
			TitleI18n:      entry.TitleI18n,
			BodyI18n:       entry.BodyI18n,
			Translations:   entry.Translations,
			LinkURL:        entry.LinkURL,
			Kind:           entry.Kind,
			PublishedAt:    entry.PublishedAt,
		}
	}

	return result, nil
}
