package statusupdates_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/statusupdates"
)

var errComponentsRead = errors.New("injected failure")

// componentsDB fails the reads that tell which components an update is about.
// The section is validated through ListStatusPageResources too, hence one
// switch per read.
type componentsDB struct {
	db.Service

	resourcesErr, checkErr, targetsErr error
}

func (c *componentsDB) ListStatusPageResources(
	ctx context.Context, sectionUID string,
) ([]*models.StatusPageResource, error) {
	if c.resourcesErr != nil {
		return nil, c.resourcesErr
	}

	return c.Service.ListStatusPageResources(ctx, sectionUID)
}

func (c *componentsDB) GetCheck(ctx context.Context, orgUID, uid string) (*models.Check, error) {
	if c.checkErr != nil {
		return nil, c.checkErr
	}

	return c.Service.GetCheck(ctx, orgUID, uid)
}

func (c *componentsDB) ListStatusPageTargetsForCheck(
	ctx context.Context, checkUID string, groupUID *string,
) ([]*db.StatusPageTarget, error) {
	if c.targetsErr != nil {
		return nil, c.targetsErr
	}

	return c.Service.ListStatusPageTargetsForCheck(ctx, checkUID, groupUID)
}

// TestUpdateComponents: the components of a hand-written update, by section, by
// check, through a group and through an aggregate; nil (everyone) otherwise.
func TestUpdateComponents(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	s := newTestSetup(t)
	ctx := t.Context()

	section := func(page *models.StatusPage, slug string) *models.StatusPageSection {
		out := models.NewStatusPageSection(page.UID, slug, slug, 1)
		r.NoError(s.dbSvc.CreateStatusPageSection(ctx, out))

		return out
	}
	show := func(resource *models.StatusPageResource) string {
		r.NoError(s.dbSvc.CreateStatusPageResource(ctx, resource))

		return resource.UID
	}
	newCheck := func(slug string, groupUID *string) *models.Check {
		out := models.NewCheck(s.org.UID, slug, "http")
		out.CheckGroupUID = groupUID
		r.NoError(s.dbSvc.CreateCheck(ctx, out))

		return out
	}
	incidentOf := func(check *models.Check) *string {
		out := models.NewIncident(s.org.UID, check.UID, time.Now(), "outage")
		r.NoError(s.dbSvc.CreateIncident(ctx, out))

		return &out.UID
	}

	group := models.NewCheckGroup(s.org.UID, "Payments", "payments")
	r.NoError(s.dbSvc.CreateCheckGroup(ctx, group))

	api, pay, hidden := newCheck("api", nil), newCheck("pay", &group.UID), newCheck("hidden", nil)
	core, extra, empty := section(s.page, "core"), section(s.page, "extra"), section(s.page, "empty")

	apiUID := show(models.NewStatusPageResource(core.UID, api.UID, 1))
	groupUID := show(models.NewStatusPageGroupResource(extra.UID, group.UID, 1))
	aggregateUID := show(models.NewStatusPageAggregateResource(
		extra.UID, &models.ResourceSelector{CheckUIDs: []string{api.UID}}, 2))
	r.NoError(s.dbSvc.UpdateStatusPageResourceMembers(ctx, aggregateUID, []string{api.UID}, nil))

	// Another page shows the same check: its component is never named.
	other := models.NewStatusPage(s.org.UID, "Other", "other")
	r.NoError(s.dbSvc.CreateStatusPage(ctx, other))
	show(models.NewStatusPageResource(section(other, "core").UID, api.UID, 1))

	type request = statusupdates.CreateStatusUpdateRequest

	tests := map[string]struct {
		request *request
		want    []string
	}{
		"neither":                     {&request{}, nil},
		"section":                     {&request{SectionUID: &core.UID}, []string{apiUID}},
		"section without component":   {&request{SectionUID: &empty.UID}, nil},
		"check, aggregate":            {&request{CheckUID: &api.UID}, []string{apiUID, aggregateUID}},
		"incident of a group's check": {&request{IncidentUID: incidentOf(pay)}, []string{groupUID}},
		"incident of a hidden check":  {&request{IncidentUID: incidentOf(hidden)}, nil},
		"section and hidden check":    {&request{SectionUID: &core.UID, IncidentUID: incidentOf(hidden)}, nil},
		"section and check of another": {
			&request{SectionUID: &core.UID, IncidentUID: incidentOf(pay)}, []string{apiUID, groupUID},
		},
	}

	faulty := &componentsDB{Service: s.dbSvc}
	svc := statusupdates.NewService(faulty)
	notifier := newCaptureNotifier()
	svc.SetSubscriberNotifier(notifier)

	send := func(req *statusupdates.CreateStatusUpdateRequest) []string {
		req.StatusPageUID, req.Kind, req.Title, req.BodyMarkdown = s.pageID, "info", "Heads up", "Body"
		_, err := svc.CreateStatusUpdate(ctx, s.org.Slug, s.user.UID, req)
		r.NoError(err)

		return notifier.wait(t).ComponentUIDs
	}

	for name, tc := range tests {
		r.ElementsMatch(tc.want, send(tc.request), name)
	}

	// A read that fails: everyone.
	faulty.resourcesErr = errComponentsRead
	r.Empty(send(tests["section"].request))

	faulty.resourcesErr, faulty.checkErr = nil, errComponentsRead
	r.Empty(send(tests["section and check of another"].request))

	faulty.checkErr, faulty.targetsErr = nil, errComponentsRead
	r.Empty(send(tests["section and check of another"].request))
}
