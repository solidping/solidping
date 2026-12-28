package statuspages

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// TestViewStatusPage_UnconfirmedFailure is issue #1826: a check with a long
// confirmation period kept reading "up" for as long as no incident opened. A
// blip stays private, a lasting failure reads degraded, on the component, on
// a group that holds it, and on the page.
func TestViewStatusPage_UnconfirmedFailure(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name       string
		failingFor time.Duration
		wantCheck  string
		wantPage   string
	}{
		{name: "a blip stays private", failingFor: time.Minute, wantCheck: statusUp, wantPage: "operational"},
		{name: "a lasting failure shows", failingFor: 10 * time.Minute, wantCheck: statusDegraded, wantPage: "degraded"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			ctx, svc, org := setupStatusPagesTest(t)

			group := models.NewCheckGroup(org.UID, "Group", "group")
			r.NoError(svc.db.CreateCheckGroup(ctx, group))

			lastResult := time.Now().UTC()
			failingSince := lastResult.Add(-tc.failingFor)

			check := models.NewCheck(org.UID, "failing", "http")
			check.CheckGroupUID = &group.UID
			check.ConfirmationPeriodSeconds = 30 * 86400
			check.Status = models.CheckStatusValidating
			check.StatusChangedAt = &failingSince
			check.FirstFailureAt = &failingSince
			check.LastResultAt = &lastResult
			r.NoError(svc.db.CreateCheck(ctx, check))

			page, section := seedPageWithSection(ctx, t, svc, org.Slug, "")

			_, err := svc.CreateResource(ctx, org.Slug, page.UID, section.UID, CreateResourceRequest{CheckUID: check.UID})
			r.NoError(err)
			_, err = svc.CreateResource(ctx, org.Slug, page.UID, section.UID,
				CreateResourceRequest{CheckGroupUID: group.UID})
			r.NoError(err)

			view, err := svc.ViewStatusPage(ctx, org.Slug, page.Slug, AllViewOptions())
			r.NoError(err)
			r.Equal(tc.wantPage, view.OverallStatus)

			resources := view.Sections[0].Resources
			r.Len(resources, 2)

			for i := range resources {
				r.Equal(tc.wantCheck, resources[i].Check.Status)
			}
		})
	}
}
