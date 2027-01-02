package statuspages

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

// moveCountingDB counts the writes that move followers, and fails them when
// told to.
type moveCountingDB struct {
	db.Service

	moves int
	err   error
}

func (m *moveCountingDB) ReplaceSubscriberComponents(
	ctx context.Context, pageUID string, replacements map[string]string,
) error {
	m.moves++

	if m.err != nil {
		return m.err
	}

	return m.Service.ReplaceSubscriberComponents(ctx, pageUID, replacements)
}

// followersSetup is a page with a dynamic section ("env: prod") that shows one
// check, and a subscriber that follows that component.
type followersSetup struct {
	t     *testing.T
	ctx   context.Context //nolint:containedctx // one test
	svc   *Service
	db    *moveCountingDB
	org   *models.Organization
	page  StatusPageResponse
	prod  StatusPageSectionResponse
	check *models.Check
	sub   *models.StatusPageSubscriber
}

func newFollowersSetup(t *testing.T) *followersSetup {
	t.Helper()

	r := require.New(t)
	ctx, svc, org := setupStatusPagesTest(t)
	counting := &moveCountingDB{Service: svc.db}
	svc.db = counting

	f := &followersSetup{t: t, ctx: ctx, svc: svc, db: counting, org: org}
	f.page, f.prod = seedSelectorPage(ctx, t, svc, org,
		models.SectionSelector{Labels: map[string]string{"env": "prod"}})
	f.check = seedLabeledCheck(ctx, t, svc, org.UID, "API", map[string]string{"env": "prod"})
	r.NoError(svc.ReconcilePage(ctx, org.UID, f.page.UID))

	f.sub = models.NewStatusPageSubscriber(org.UID, f.page.UID, "alice@acme.com", models.SubscriberScopePage)
	f.sub.ConfirmToken, f.sub.UnsubscribeToken = "c", "u"
	f.sub.ComponentUIDs = []string{f.componentIn(f.prod.UID)}
	r.NoError(svc.db.CreateSubscriber(ctx, f.sub))
	r.Zero(counting.moves)

	return f
}

// componentIn returns the component that shows the check in a section.
func (f *followersSetup) componentIn(sectionUID string) string {
	f.t.Helper()

	resources, err := f.svc.db.ListStatusPageResources(f.ctx, sectionUID)
	require.NoError(f.t, err)

	for _, resource := range resources {
		if resource.CheckUID != nil && *resource.CheckUID == f.check.UID {
			return resource.UID
		}
	}

	f.t.Fatal("the section does not show the check")

	return ""
}

func (f *followersSetup) followed() []string {
	f.t.Helper()

	sub, err := f.svc.db.GetSubscriber(f.ctx, f.page.UID, f.sub.UID)
	require.NoError(f.t, err)

	return sub.ComponentUIDs
}

// section adds a section, dynamic when it has a selector.
func (f *followersSetup) section(slug string, selector any) string {
	f.t.Helper()

	req := CreateSectionRequest{Name: slug, Slug: slug}
	if selector != nil {
		req.Selector = selectorRaw(f.t, selector)
	}

	section, err := f.svc.CreateSection(f.ctx, f.org.Slug, f.page.UID, req)
	require.NoError(f.t, err)

	return section.UID
}

// requireMovedTo checks the follower follows the component of a section, and
// that a second reconcile writes nothing.
func (f *followersSetup) requireMovedTo(sectionUID string) {
	f.t.Helper()

	r := require.New(f.t)
	r.Equal([]string{f.componentIn(sectionUID)}, f.followed())

	moves := f.db.moves
	r.Equal(1, moves)
	r.NoError(f.svc.ReconcilePage(f.ctx, f.org.UID, f.page.UID))
	r.NoError(f.svc.ReconcilePage(f.ctx, f.org.UID, f.page.UID))
	r.Equal(moves, f.db.moves, "a reconcile that changes nothing writes nothing")
}

func TestFollowersMoveWithTheSingleCreate(t *testing.T) {
	t.Parallel()

	f := newFollowersSetup(t)
	_, err := f.svc.CreateResource(f.ctx, f.org.Slug, f.page.UID, f.prod.UID,
		CreateResourceRequest{CheckUID: f.check.UID})
	require.NoError(t, err)
	f.requireMovedTo(f.prod.UID)
}

func TestFollowersMoveWithTheBulkCreate(t *testing.T) {
	t.Parallel()

	f := newFollowersSetup(t)
	_, err := f.svc.BulkCreateResources(f.ctx, f.org.Slug, f.page.UID, f.prod.UID,
		BulkCreateResourcesRequest{CheckUIDs: []string{f.check.UID}})
	require.NoError(t, err)
	f.requireMovedTo(f.prod.UID)
}

func TestFollowersMoveWhenPlacedByHandElsewhere(t *testing.T) {
	t.Parallel()

	f := newFollowersSetup(t)
	pinned := f.section("pinned", nil)
	_, err := f.svc.CreateResource(f.ctx, f.org.Slug, f.page.UID, pinned, CreateResourceRequest{CheckUID: f.check.UID})
	require.NoError(t, err)
	f.requireMovedTo(pinned)
}

func TestFollowersMoveFromOneSelectorToAnother(t *testing.T) {
	t.Parallel()

	f := newFollowersSetup(t)
	canary := f.section("canary", models.SectionSelector{Labels: map[string]string{"env": "canary"}})
	setCheckLabels(f.ctx, t, f.svc, f.org.UID, f.check.UID, map[string]string{"env": "canary"})
	f.svc.ReconcileOrgSelectors(f.ctx, f.org.UID)
	f.requireMovedTo(canary)
}

// TestFollowersMoveWhenASelectorIsCleared: the section stops being dynamic, and
// a later one picks its check up.
func TestFollowersMoveWhenASelectorIsCleared(t *testing.T) {
	t.Parallel()

	f := newFollowersSetup(t)
	all := f.section("all", models.SectionSelector{All: true})
	_, err := f.svc.UpdateSection(f.ctx, f.org.Slug, f.page.UID, f.prod.UID,
		UpdateSectionRequest{Selector: []byte("null")})
	require.NoError(t, err)
	f.requireMovedTo(all)
}

// TestFollowersOfACheckThatLeft are not moved, nor restored when it comes back.
func TestFollowersOfACheckThatLeft(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	f := newFollowersSetup(t)
	before := f.followed()

	setCheckLabels(f.ctx, t, f.svc, f.org.UID, f.check.UID, nil)
	f.svc.ReconcileOrgSelectors(f.ctx, f.org.UID)
	setCheckLabels(f.ctx, t, f.svc, f.org.UID, f.check.UID, map[string]string{"env": "prod"})
	f.svc.ReconcileOrgSelectors(f.ctx, f.org.UID)

	r.Equal(before, f.followed())
	r.NotEqual([]string{f.componentIn(f.prod.UID)}, f.followed())
	r.Zero(f.db.moves)
}

// TestFollowersThatCannotMoveDoNotFailTheWrite: the component is already there.
func TestFollowersThatCannotMoveDoNotFailTheWrite(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	f := newFollowersSetup(t)
	f.db.err = context.DeadlineExceeded

	_, err := f.svc.CreateResource(f.ctx, f.org.Slug, f.page.UID, f.prod.UID,
		CreateResourceRequest{CheckUID: f.check.UID})
	r.NoError(err)
	r.Equal(1, f.db.moves)
}

func TestRecreatedComponentsIgnoreGroups(t *testing.T) {
	t.Parallel()

	group := models.NewStatusPageGroupResource(uuid.NewString(), uuid.NewString(), 1)
	recreated := newRecreatedComponents(nil)
	recreated.drop(group)
	recreated.show(group)
	require.Empty(t, recreated.replacements())
}
