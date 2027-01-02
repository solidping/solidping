package statuspages

import (
	"context"
	"log/slog"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// recreatedComponents collects, over one operation on one page, the
// selector-managed components it removed and the components that show the same
// checks now (spec 2027-01-01-07). A component that is recreated has a new UID,
// and the subscribers that follow the old one have to follow the new one.
type recreatedComponents struct {
	// dropped maps the UID of a removed component to its check.
	dropped map[string]string
	// shown maps a check to the component that shows it.
	shown map[string]string
}

// newRecreatedComponents starts from the components placed by hand, which an
// operation on selectors never removes.
func newRecreatedComponents(states []sectionState) *recreatedComponents {
	recreated := &recreatedComponents{dropped: map[string]string{}, shown: map[string]string{}}

	for i := range states {
		for _, resource := range states[i].resources {
			if !resource.ManagedBySelector {
				recreated.show(resource)
			}
		}
	}

	return recreated
}

func (r *recreatedComponents) drop(resource *models.StatusPageResource) {
	if resource.CheckUID != nil {
		r.dropped[resource.UID] = *resource.CheckUID
	}
}

// show records a component that shows a check. The first one wins: on a page
// that shows a check twice, the followers go to the first section.
func (r *recreatedComponents) show(resource *models.StatusPageResource) {
	if resource.CheckUID == nil {
		return
	}

	if _, taken := r.shown[*resource.CheckUID]; !taken {
		r.shown[*resource.CheckUID] = resource.UID
	}
}

// replacements maps each removed component to the one that shows its check. A
// check that left the page has none: its followers are not moved.
func (r *recreatedComponents) replacements() map[string]string {
	out := make(map[string]string, len(r.dropped))

	for uid, checkUID := range r.dropped {
		if next, ok := r.shown[checkUID]; ok {
			out[uid] = next
		}
	}

	return out
}

// moveFollowers makes the followers of removed components follow the ones that
// replace them. It writes nothing when nothing was recreated. The components
// are already written, so a failure is logged and never fails the caller, and a
// request canceled meanwhile does not leave the followers behind.
func (s *Service) moveFollowers(ctx context.Context, pageUID string, recreated *recreatedComponents) {
	replacements := recreated.replacements()
	if len(replacements) == 0 {
		return
	}

	if err := s.db.ReplaceSubscriberComponents(context.WithoutCancel(ctx), pageUID, replacements); err != nil {
		slog.ErrorContext(ctx, "Failed to move the followers of recreated status page components",
			"error", err, "statusPageUid", pageUID)
	}
}

// replaceManagedRow drops the managed row a component placed by hand replaces
// in its section, if any, and tells which one it was.
func (s *Service) replaceManagedRow(
	ctx context.Context, pageUID string, resource *models.StatusPageResource,
) (*recreatedComponents, error) {
	recreated := newRecreatedComponents(nil)
	recreated.show(resource)

	if resource.CheckUID == nil {
		return recreated, nil
	}

	dropped, err := s.dropManagedRowForCheck(ctx, pageUID, resource.SectionUID, *resource.CheckUID)
	if err != nil {
		return nil, err
	}

	for _, uid := range dropped {
		recreated.dropped[uid] = *resource.CheckUID
	}

	return recreated, nil
}
