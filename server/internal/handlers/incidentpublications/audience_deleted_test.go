package incidentpublications_test

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/db/postgres"
	"github.com/fclairamb/solidping/server/internal/db/sqlite"
	"github.com/fclairamb/solidping/server/internal/handlers/statuspages"
	"github.com/fclairamb/solidping/server/internal/testsupport"
)

// portAudienceDeletedPG is unique among the embedded-Postgres ports of the repo.
const portAudienceDeletedPG = 15881

// deletedSetup is a page whose first section shows the checks labeled env=prod,
// "api" and "web", with a subscriber who follows the API only.
type deletedSetup struct {
	*audienceSetup

	pages    *statuspages.Service
	api, web *models.Check
	follower *models.StatusPageSubscriber
}

func newDeletedSetup(t *testing.T, dbSvc db.Service) *deletedSetup {
	t.Helper()

	r := require.New(t)
	ctx := t.Context()
	s := &deletedSetup{audienceSetup: newAudienceSetupOn(t, dbSvc), pages: statuspages.NewService(dbSvc, nil, nil)}

	r.NoError(dbSvc.UpdateStatusPageSection(ctx, s.section.UID, &models.StatusPageSectionUpdate{
		SetSelector: true, Selector: &models.SectionSelector{Labels: map[string]string{"env": "prod"}},
	}))

	s.api = s.labeledCheck("api")
	s.web = s.labeledCheck("web")
	r.NoError(s.pages.ReconcilePage(ctx, s.org.UID, s.page.UID))

	s.follower = models.NewStatusPageSubscriber(s.org.UID, s.page.UID, "alice@acme.com", models.SubscriberScopePage)
	s.follower.ConfirmToken, s.follower.UnsubscribeToken = "c-"+s.org.UID, "u-"+s.org.UID
	s.follower.ComponentUIDs = []string{s.component(s.api.UID).UID}
	r.NoError(dbSvc.CreateSubscriber(ctx, s.follower))

	return s
}

func (s *deletedSetup) labeledCheck(slug string) *models.Check {
	s.t.Helper()

	check := models.NewCheck(s.org.UID, slug, "http")
	require.NoError(s.t, s.db.CreateCheck(s.t.Context(), check))
	s.label(check, "prod")

	return check
}

func (s *deletedSetup) label(check *models.Check, env string) {
	s.t.Helper()

	label, err := s.db.GetOrCreateLabel(s.t.Context(), s.org.UID, "env", env)
	require.NoError(s.t, err)
	require.NoError(s.t, s.db.SetCheckLabels(s.t.Context(), check.UID, []string{label.UID}))
}

// component returns the component of the first section that shows a check, nil
// when there is none.
func (s *deletedSetup) component(checkUID string) *models.StatusPageResource {
	s.t.Helper()

	resources, err := s.db.ListStatusPageResources(s.t.Context(), s.section.UID)
	require.NoError(s.t, err)

	for _, resource := range resources {
		if resource.CheckUID != nil && *resource.CheckUID == checkUID {
			return resource
		}
	}

	return nil
}

// pin makes an automatic component one placed by hand, without recreating it.
func (s *deletedSetup) pin(resource *models.StatusPageResource) {
	s.t.Helper()

	_, err := s.db.DB().NewUpdate().Model(resource).Set("managed_by_selector = ?", false).
		WherePK().Exec(s.t.Context())
	require.NoError(s.t, err)
}

func (s *deletedSetup) addSection(slug string) string {
	s.t.Helper()

	section := models.NewStatusPageSection(s.page.UID, slug, slug, 2)
	require.NoError(s.t, s.db.CreateStatusPageSection(s.t.Context(), section))

	return section.UID
}

// requireReached checks that a message about these components is for the
// follower, given what they follow now.
func (s *deletedSetup) requireReached(components []string, message string) {
	s.t.Helper()

	sub, err := s.db.GetSubscriber(s.t.Context(), s.page.UID, s.follower.UID)
	require.NoError(s.t, err)
	require.True(s.t, len(components) == 0 || slices.ContainsFunc(components, func(uid string) bool {
		return slices.Contains(sub.ComponentUIDs, uid)
	}), "%s: sent to the followers of %v, they follow %v", message, components, sub.ComponentUIDs)
}

// componentRemovals are the ways a component leaves a page or is recreated.
func componentRemovals() map[string]func(r *require.Assertions, s *deletedSetup) {
	return map[string]func(r *require.Assertions, s *deletedSetup){
		"removed by hand": func(r *require.Assertions, s *deletedSetup) {
			ctx, api := s.t.Context(), s.component(s.api.UID)
			s.pin(api)
			s.label(s.api, "staging") // or the selector takes the check back
			r.NoError(s.pages.DeleteResource(ctx, s.org.Slug, s.page.UID, s.section.UID, api.UID))
			r.Nil(s.component(s.api.UID))
		},
		"recreated by the single create": func(r *require.Assertions, s *deletedSetup) {
			_, err := s.pages.CreateResource(s.t.Context(), s.org.Slug, s.page.UID, s.section.UID,
				statuspages.CreateResourceRequest{CheckUID: s.api.UID})
			r.NoError(err)
		},
		"recreated by the bulk create": func(r *require.Assertions, s *deletedSetup) {
			_, err := s.pages.BulkCreateResources(s.t.Context(), s.org.Slug, s.page.UID, s.section.UID,
				statuspages.BulkCreateResourcesRequest{CheckUIDs: []string{s.api.UID}})
			r.NoError(err)
		},
		"placed by hand in another section": func(r *require.Assertions, s *deletedSetup) {
			_, err := s.pages.CreateResource(s.t.Context(), s.org.Slug, s.page.UID, s.addSection("pinned"),
				statuspages.CreateResourceRequest{CheckUID: s.api.UID})
			r.NoError(err)
			r.Nil(s.component(s.api.UID))
		},
		"left the selector": func(r *require.Assertions, s *deletedSetup) {
			s.label(s.api, "staging")
			r.NoError(s.pages.ReconcilePage(s.t.Context(), s.org.UID, s.page.UID))
			r.Nil(s.component(s.api.UID))
		},
		"selector cleared": func(r *require.Assertions, s *deletedSetup) {
			s.pin(s.component(s.web.UID)) // stays when the automatic ones go
			_, err := s.pages.UpdateSection(s.t.Context(), s.org.Slug, s.page.UID, s.section.UID,
				statuspages.UpdateSectionRequest{Selector: []byte("null")})
			r.NoError(err)
			r.Nil(s.component(s.api.UID))
		},
		"check deleted": func(r *require.Assertions, s *deletedSetup) {
			r.NoError(s.db.DeleteCheck(s.t.Context(), s.api.UID))
			r.NoError(s.pages.ReconcilePage(s.t.Context(), s.org.UID, s.page.UID))
			r.Nil(s.component(s.api.UID))
		},
		"section deleted": func(r *require.Assertions, s *deletedSetup) {
			r.NoError(s.pages.DeleteSection(s.t.Context(), s.org.Slug, s.page.UID, s.section.UID))
		},
	}
}

// runComponentRemovals opens an incident on two components, takes one away, and
// checks that its followers still get the next update and the end.
func runComponentRemovals(t *testing.T, newDB func(t *testing.T) db.Service) {
	t.Helper()

	for name, remove := range componentRemovals() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			s := newDeletedSetup(t, newDB(t))

			api := s.component(s.api.UID)
			resources, err := s.db.ListStatusPageResources(t.Context(), s.section.UID)
			r.NoError(err)
			r.Len(resources, 2)

			pub := s.create("Investigating.",
				set(resources[0], models.ComponentImpactMajor), set(resources[1], models.ComponentImpactMajor))
			opening := s.next()
			r.Contains(opening, api.UID)
			s.requireReached(opening, "opening")

			// A reconcile that changes nothing leaves the audience alone.
			r.NoError(s.pages.ReconcilePage(t.Context(), s.org.UID, s.page.UID))
			r.Len(s.update(pub, "identified"), 2)

			remove(r, s)

			s.requireReached(s.update(pub, "monitoring"), "next update")
			s.requireReached(s.update(pub, "resolved"), "end")
		})
	}
}

func TestAudienceKeepsTheFollowersOfARemovedComponent(t *testing.T) {
	t.Parallel()

	runComponentRemovals(t, func(t *testing.T) db.Service {
		t.Helper()

		dbSvc, err := sqlite.New(t.Context(), sqlite.Config{InMemory: true})
		require.NoError(t, err)
		require.NoError(t, dbSvc.Initialize(t.Context()))
		t.Cleanup(func() { _ = dbSvc.Close() })

		return dbSvc
	})
}

func TestAudienceKeepsTheFollowersOfARemovedComponent_Postgres(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("skipping embedded-postgres test in -short mode")
	}

	ctx := t.Context()

	dbSvc, err := postgres.New(ctx, &postgres.Config{Embedded: true, Port: portAudienceDeletedPG, RunMode: "test"})
	if err != nil {
		testsupport.PostgresUnavailable(t, err)
	}
	t.Cleanup(func() { _ = dbSvc.Close() })

	if initErr := dbSvc.Initialize(ctx); initErr != nil {
		testsupport.PostgresInitFailed(t, initErr)
	}

	runComponentRemovals(t, func(*testing.T) db.Service { return dbSvc })
}
