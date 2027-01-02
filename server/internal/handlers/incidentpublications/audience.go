package incidentpublications

import (
	"context"
	"slices"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// openingPageSize is how many updates one read of the thread returns, the most
// ListStatusUpdates accepts.
const openingPageSize = 200

// audience returns the components a publication's message is about, which
// decides the subscribers that receive it (spec 2027-01-01-07): every component
// affected since the beginning, recovered ones included, so whoever got the
// opening gets the end. nil means everyone:
//
//   - the publication has no component, or its impacts could not be read (a
//     message too many beats a missed outage);
//   - it opened without a component: everybody got the opening, so everybody
//     gets the rest, whatever is added later;
//   - a component it affected was deleted: who followed it is not known any more.
func (s *Service) audience(ctx context.Context, pub *models.IncidentPublication, impacts *impactView) []string {
	uids := impacts.affected()
	if len(uids) == 0 {
		return nil
	}

	// Read after the impacts: a deletion removes its rows and sets the mark in
	// one transaction, so rows that are missing above imply the mark here.
	current, err := s.db.GetIncidentPublication(ctx, pub.OrganizationUID, pub.UID)
	if err != nil {
		s.logLoadFailure(ctx, "subscribers: failed to read the audience of a publication", err,
			"publicationUid", pub.UID)

		return nil
	}

	if current.AudienceEveryone {
		return nil
	}

	opening, err := s.openingUpdates(ctx, pub)
	if err != nil {
		s.logLoadFailure(ctx, "subscribers: failed to read the opening of a publication", err,
			"publicationUid", pub.UID)

		return nil
	}

	if openedWithoutComponent(opening, impacts.rows) {
		return nil
	}

	return uids
}

// affected returns the components the publication ever affected, each once.
func (v *impactView) affected() []string {
	var uids []string

	for _, row := range v.rows {
		if row.Impact != models.ComponentImpactOperational && !slices.Contains(uids, row.StatusPageResourceUID) {
			uids = append(uids, row.StatusPageResourceUID)
		}
	}

	return uids
}

// openingUpdates returns the oldest update of a publication, with any other
// published at the very same time.
func (s *Service) openingUpdates(
	ctx context.Context, pub *models.IncidentPublication,
) ([]*models.StatusUpdate, error) {
	var oldest []*models.StatusUpdate

	// The list is newest first: the opening is at the end of its last page.
	for offset := 0; ; offset += openingPageSize {
		updates, err := s.db.ListStatusUpdates(ctx, pub.OrganizationUID, models.StatusUpdatesFilter{
			StatusPageUID:          pub.StatusPageUID,
			IncidentPublicationUID: &pub.UID,
			Limit:                  openingPageSize,
			Offset:                 offset,
		})
		if err != nil {
			return nil, err
		}

		oldest = append(oldest, updates...)

		if len(updates) < openingPageSize {
			break
		}
	}

	if len(oldest) == 0 {
		return nil, nil
	}

	first := oldest[len(oldest)-1].PublishedAt

	return slices.DeleteFunc(oldest, func(update *models.StatusUpdate) bool {
		return !update.PublishedAt.Equal(first)
	}), nil
}

// openedWithoutComponent reports whether a publication opened with a text about
// no component: no impact row points at its opening update, which was published
// before the first row started. The update and the impacts that open a
// publication are written together, so the link is reliable. A publication
// created without a text has impacts and no update yet: its first update comes
// after them, and it did open with components.
func openedWithoutComponent(opening []*models.StatusUpdate, rows []*models.IncidentPublicationImpact) bool {
	if len(opening) == 0 || len(rows) == 0 {
		return false
	}

	for _, row := range rows {
		if row.StatusUpdateUID == nil {
			continue
		}

		for _, update := range opening {
			if update.UID == *row.StatusUpdateUID {
				return false
			}
		}
	}

	return opening[0].PublishedAt.Before(rows[0].StartedAt)
}
