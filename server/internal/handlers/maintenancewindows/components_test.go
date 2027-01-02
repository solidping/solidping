package maintenancewindows

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

var errRead = errors.New("injected failure")

// coverageDB fails one of the reads that tell which components a window covers.
type coverageDB struct {
	db.Service

	failing string
}

func (c *coverageDB) ListStatusPageComponents(
	ctx context.Context, pageUID string,
) ([]*db.StatusPageComponent, error) {
	if c.failing == "components" {
		return nil, errRead
	}

	return c.Service.ListStatusPageComponents(ctx, pageUID)
}

func (c *coverageDB) ListStatusPageResourceMembers(
	ctx context.Context, resourceUIDs []string, enabledOnly bool,
) (map[string][]string, error) {
	if c.failing == "members" {
		return nil, errRead
	}

	return c.Service.ListStatusPageResourceMembers(ctx, resourceUIDs, enabledOnly)
}

func (c *coverageDB) ListMaintenanceWindowsForCheck(
	ctx context.Context, checkUID string,
) ([]*models.MaintenanceWindow, error) {
	if c.failing == "check" {
		return nil, errRead
	}

	return c.Service.ListMaintenanceWindowsForCheck(ctx, checkUID)
}

// TestPublish_AnnouncementComponents: the announcement names the components the
// window covers on the page: a check, its group, an aggregate. None, or a read
// that fails, is everyone.
func TestPublish_AnnouncementComponents(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	f := newPublishFixture(t)
	ctx := t.Context()
	dbSvc := f.svc.db
	faulty := &coverageDB{Service: dbSvc}
	f.svc.db = faulty

	section := models.NewStatusPageSection(f.page.UID, "Services", "services", 1)
	r.NoError(dbSvc.CreateStatusPageSection(ctx, section))

	newCheck := func(slug string, groupUID *string, enabled bool) *models.Check {
		check := models.NewCheck(f.org.UID, slug, "http")
		check.Name, check.CheckGroupUID, check.Enabled = &slug, groupUID, enabled
		r.NoError(dbSvc.CreateCheck(ctx, check))

		return check
	}
	show := func(resource *models.StatusPageResource) string {
		r.NoError(dbSvc.CreateStatusPageResource(ctx, resource))

		return resource.UID
	}

	group := models.NewCheckGroup(f.org.UID, "Payments", "payments")
	r.NoError(dbSvc.CreateCheckGroup(ctx, group))

	api, pay := newCheck("api", nil, true), newCheck("pay", &group.UID, true)
	paused, hidden := newCheck("paused", nil, false), newCheck("hidden", nil, true)

	apiUID := show(models.NewStatusPageResource(section.UID, api.UID, 1))
	groupUID := show(models.NewStatusPageGroupResource(section.UID, group.UID, 2))
	show(models.NewStatusPageResource(section.UID, paused.UID, 3))
	aggregateUID := show(models.NewStatusPageAggregateResource(
		section.UID, &models.ResourceSelector{CheckUIDs: []string{pay.UID}}, 4))
	r.NoError(dbSvc.UpdateStatusPageResourceMembers(ctx, aggregateUID, []string{pay.UID}, nil))

	yes := true
	announce := func(req SetChecksRequest) []string {
		start, end := time.Now().Add(time.Hour), time.Now().Add(2*time.Hour)
		window, err := f.svc.CreateMaintenanceWindow(ctx, f.org.Slug, &CreateRequest{
			Title: "DB", StartAt: start, EndAt: &end, StatusPageUIDs: []string{f.page.UID},
		})
		r.NoError(err)
		r.NoError(f.svc.SetChecks(ctx, f.org.Slug, window.UID, req))

		before := f.notifier.count()
		_, err = f.svc.UpdateMaintenanceWindow(ctx, f.org.Slug, window.UID, &UpdateRequest{NotifySubscribers: &yes})
		r.NoError(err)
		f.svc.notifyWG.Wait()
		r.Equal(before+1, f.notifier.count())

		return f.notifier.events[before].ComponentUIDs
	}

	r.Equal([]string{apiUID}, announce(SetChecksRequest{CheckUIDs: []string{api.UID, paused.UID}}),
		"a disabled check is not listed as affected")
	r.Equal([]string{groupUID, aggregateUID}, announce(SetChecksRequest{CheckGroupUIDs: []string{group.UID}}))
	r.Empty(announce(SetChecksRequest{}), "no check")
	r.Empty(announce(SetChecksRequest{CheckUIDs: []string{hidden.UID}}), "a check the page does not show")

	for _, failing := range []string{"components", "members", "check"} {
		faulty.failing = failing
		r.Empty(announce(SetChecksRequest{CheckUIDs: []string{api.UID}}), failing)
	}
}
