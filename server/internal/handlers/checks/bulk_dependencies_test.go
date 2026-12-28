package checks_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	entcore "github.com/fclairamb/solidping/server/internal/entitlements"
	"github.com/fclairamb/solidping/server/internal/handlers/checks"
	"github.com/fclairamb/solidping/server/internal/notifier"
)

var errStorage = errors.New("storage failure")

// depsStore counts the loads of the graph, and can fail or add an edge behind
// the caller's back.
type depsStore struct {
	db.Service

	graphLoads  atomic.Int32
	parentErr   error
	graphErr    error
	createErr   error
	concurrent  bool
	createCalls atomic.Int32
}

//nolint:revive // the name comes from db.Service
func (s *depsStore) GetCheckByUidOrSlug(ctx context.Context, orgUID, ident string) (*models.Check, error) {
	if s.parentErr != nil {
		return nil, s.parentErr
	}

	return s.Service.GetCheckByUidOrSlug(ctx, orgUID, ident)
}

func (s *depsStore) ListCheckDependenciesByOrg(ctx context.Context, orgUID string) ([]*models.CheckDependency, error) {
	s.graphLoads.Add(1)

	if s.graphErr != nil {
		return nil, s.graphErr
	}

	return s.Service.ListCheckDependenciesByOrg(ctx, orgUID)
}

func (s *depsStore) CreateCheckDependency(ctx context.Context, dep *models.CheckDependency) error {
	s.createCalls.Add(1)

	if s.createErr != nil {
		return s.createErr
	}

	if s.concurrent {
		other := *dep
		other.UID = uuid.NewString()

		if err := s.Service.CreateCheckDependency(ctx, &other); err != nil {
			return err
		}
	}

	return s.Service.CreateCheckDependency(ctx, dep)
}

// withStore is the same world over a depsStore.
func (w *placementWorld) withStore(t *testing.T, store *depsStore) *checks.Service {
	t.Helper()

	store.Service = w.db
	entSvc := entcore.NewService(store, entcore.DefaultsFor(config.DeploymentModeSelfHosted), 0)

	return checks.NewService(store, notifier.NewLocalEventNotifier(), disabledCreds(t), entSvc)
}

// template creates a check carrying the template label, which only the template
// endpoints write.
func (w *placementWorld) template(t *testing.T) string {
	t.Helper()

	check := w.create(t, checks.CreateCheckRequest{})
	label, err := w.db.GetOrCreateLabel(
		t.Context(), w.org.UID, models.TemplateLabelKey, models.TemplateVisibilityPrivate)
	require.NoError(t, err)
	require.NoError(t, w.db.SetCheckLabels(t.Context(), check.UID, []string{label.UID}))

	return check.UID
}

func (w *placementWorld) depend(
	t *testing.T, parentUID, childUID string, kind models.CheckDependencyKind,
) {
	t.Helper()

	require.NoError(t, w.db.CreateCheckDependency(t.Context(),
		models.NewCheckDependency(w.org.UID, parentUID, childUID, kind, nil)))
}

// parentsOf maps the parents of a check to the kind of each edge.
func (w *placementWorld) parentsOf(
	ctx context.Context, t *testing.T, childUID string,
) map[string]models.CheckDependencyKind {
	t.Helper()

	edges, err := w.db.ListCheckDependencyParents(ctx, childUID)
	require.NoError(t, err)

	parents := make(map[string]models.CheckDependencyKind, len(edges))
	for _, edge := range edges {
		parents[edge.ParentCheckUID] = edge.Kind
	}

	return parents
}

func dependsOnChange(parent, kind string) string {
	return `{"dependsOn": {"parentCheckUid": "` + parent + `", "kind": "` + kind + `"}}`
}

func skipOf(t *testing.T, resp *checks.BulkUpdateChecksResponse, uid string) checks.BulkUpdateSkip {
	t.Helper()

	for _, skip := range resp.Skipped {
		if skip.UID == uid {
			return skip
		}
	}

	require.Failf(t, "not skipped", "check %s", uid)

	return checks.BulkUpdateSkip{}
}

// TestBulkDependsOn: one parent added to a selection holding every case, first
// as a dry run, then for real, with the same answer (spec 2026-12-28-04).
func TestBulkDependsOn(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx := t.Context()
	w := newPlacementWorld(t, 0, "gravelines", "paris")
	store := &depsStore{}
	svc := w.withStore(t, store)

	create := func(slug string) string { return w.create(t, checks.CreateCheckRequest{Slug: slug}).UID }

	parent := create("database")
	fresh := create("fresh")
	withParent := create("with-parent")
	already := create("already")
	grandparent := create("grandparent")
	top := create("top")
	template := w.template(t)

	w.depend(t, grandparent, withParent, models.CheckDependencyKindSoft)
	w.depend(t, parent, already, models.CheckDependencyKindSoft)
	w.depend(t, grandparent, parent, models.CheckDependencyKindHard)
	w.depend(t, top, grandparent, models.CheckDependencyKindHard)

	uids := []string{parent, fresh, withParent, already, grandparent, top, template, missingCheckUID}

	for _, dryRun := range []bool{true, false} {
		store.graphLoads.Store(0)

		// By slug, as the single route accepts.
		resp, err := svc.BulkUpdateChecks(ctx, w.org.Slug, bulkRequest(uids,
			`{"dependsOn": {"parentCheckUid": "database", "kind": "hard", "description": "needs the db"}}`, dryRun))
		r.NoError(err)
		r.Equal(int32(1), store.graphLoads.Load(), "the graph is loaded once for the batch")
		r.Equal(dryRun, resp.DryRun)

		updated := make([]string, 0, len(resp.Data))
		for _, item := range resp.Data {
			updated = append(updated, item.UID)
		}

		r.ElementsMatch([]string{fresh, withParent}, updated)
		r.Len(resp.Skipped, 6)

		self := skipOf(t, resp, parent)
		r.Equal(checks.BulkUpdateSkipRejected, self.Reason)
		r.Equal("DEPENDENCY_SELF", self.Code)
		r.NotEmpty(self.Message)

		for _, uid := range []string{grandparent, top} {
			loop := skipOf(t, resp, uid)
			r.Equal(checks.BulkUpdateSkipRejected, loop.Reason)
			r.Equal("DEPENDENCY_CYCLE", loop.Code)
			r.NotEmpty(loop.Message)
		}

		tpl := skipOf(t, resp, template)
		r.Equal(checks.BulkUpdateSkipRejected, tpl.Reason)
		r.Empty(tpl.Code)
		r.Contains(tpl.Message, "template")

		r.Equal(checks.BulkUpdateSkipUnchanged, skipOf(t, resp, already).Reason)
		r.Equal(checks.BulkUpdateSkipNotFound, skipOf(t, resp, missingCheckUID).Reason)

		if dryRun {
			r.Zero(store.createCalls.Load())
			r.Empty(w.parentsOf(ctx, t, fresh), "a dry run writes nothing")
		}
	}

	hard, soft := models.CheckDependencyKindHard, models.CheckDependencyKindSoft
	r.Equal(map[string]models.CheckDependencyKind{parent: hard}, w.parentsOf(ctx, t, fresh))
	r.Equal(map[string]models.CheckDependencyKind{parent: hard, grandparent: soft}, w.parentsOf(ctx, t, withParent),
		"the other parent stays")
	r.Equal(map[string]models.CheckDependencyKind{parent: soft}, w.parentsOf(ctx, t, already), "the kind is kept")
	r.Empty(w.parentsOf(ctx, t, top))
	r.Empty(w.parentsOf(ctx, t, template))

	edge, err := w.db.FindCheckDependencyEdge(ctx, parent, fresh)
	r.NoError(err)
	r.Equal("needs the db", *edge.Description)

	// By UID, a second time: nothing left to do, whatever the kind.
	resp, err := svc.BulkUpdateChecks(ctx, w.org.Slug,
		bulkRequest([]string{fresh}, dependsOnChange(parent, "soft"), false))
	r.NoError(err)
	r.Empty(resp.Data)
	r.Equal(checks.BulkUpdateSkipUnchanged, skipOf(t, resp, fresh).Reason)
	r.Equal(map[string]models.CheckDependencyKind{parent: hard}, w.parentsOf(ctx, t, fresh))
}

// TestBulkDependsOnEmptyDescription: "" is no description.
func TestBulkDependsOnEmptyDescription(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	w := newPlacementWorld(t, 0, "gravelines", "paris")
	parent := w.create(t, checks.CreateCheckRequest{}).UID
	child := w.create(t, checks.CreateCheckRequest{}).UID

	_, err := w.svc.BulkUpdateChecks(t.Context(), w.org.Slug, bulkRequest([]string{child},
		`{"dependsOn": {"parentCheckUid": "`+parent+`", "kind": "soft", "description": ""}}`, false))
	r.NoError(err)

	edge, err := w.db.FindCheckDependencyEdge(t.Context(), parent, child)
	r.NoError(err)
	r.Equal(models.CheckDependencyKindSoft, edge.Kind)
	r.Nil(edge.Description)
}

// TestBulkUpdateRefusesBadDependsOn: every 400, and one answer for a parent
// that is not a check of the org, whatever the reason.
func TestBulkUpdateRefusesBadDependsOn(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	w := newPlacementWorld(t, 0, "gravelines", "paris")
	parent := w.create(t, checks.CreateCheckRequest{}).UID
	child := w.create(t, checks.CreateCheckRequest{}).UID
	template := w.template(t)

	otherOrg := models.NewOrganization("other-org", "Other Org")
	require.NoError(t, w.db.CreateOrganization(ctx, otherOrg))

	foreign := models.NewCheck(otherOrg.UID, "theirs", "http")
	require.NoError(t, w.db.CreateCheck(ctx, foreign))

	unknown := uuid.NewString()

	cases := map[string]struct{ changes, message string }{
		"null":            {`{"dependsOn": null}`, "parentCheckUid is required"},
		"no parent":       {`{"dependsOn": {"kind": "hard"}}`, "parentCheckUid is required"},
		"no kind":         {`{"dependsOn": {"parentCheckUid": "` + parent + `"}}`, "kind must be"},
		"invalid kind":    {dependsOnChange(parent, "medium"), "kind must be"},
		"not an object":   {`{"dependsOn": ["` + parent + `"]}`, "invalid"},
		"unknown key":     {`{"dependsOn": {"parentCheckUid": "` + parent + `", "kind": "hard", "x": 1}}`, "unknown field"},
		"unknown":         {dependsOnChange(unknown, "hard"), "unknown parent check: \"" + unknown + `"`},
		"unknown slug":    {dependsOnChange("nope", "hard"), `unknown parent check: "nope"`},
		"another org":     {dependsOnChange(foreign.UID, "hard"), "unknown parent check: \"" + foreign.UID + `"`},
		"another's slug":  {dependsOnChange("theirs", "hard"), `unknown parent check: "theirs"`},
		"a template":      {dependsOnChange(template, "hard"), "unknown parent check: \"" + template + `"`},
		"with a field":    {`{"enabled": false, ` + dependsOnChange(parent, "hard")[1:], "cannot be combined"},
		"with the others": {`{"integrations": {"add": ["x"]}, ` + dependsOnChange(parent, "hard")[1:], "cannot be combined"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			_, err := w.svc.BulkUpdateChecks(ctx, w.org.Slug, bulkRequest([]string{child}, tc.changes, false))
			r.Error(err)
			r.True(checks.IsBulkUpdateRequestError(err), "a 400, got %v", err)
			r.Contains(err.Error(), tc.message)
			r.Empty(w.parentsOf(ctx, t, child))
		})
	}
}

// TestBulkDependsOnSkipsWhatTheCallerMayNotWrite: read_only comes first, and a
// check of another organization is not_found.
func TestBulkDependsOnSkipsWhatTheCallerMayNotWrite(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx := t.Context()
	w := newPlacementWorld(t, 0, "gravelines", "paris")
	parent := w.create(t, checks.CreateCheckRequest{}).UID
	child := w.create(t, checks.CreateCheckRequest{}).UID

	otherOrg := models.NewOrganization("other-org", "Other Org")
	r.NoError(w.db.CreateOrganization(ctx, otherOrg))

	foreign := models.NewCheck(otherOrg.UID, "theirs", "http")
	r.NoError(w.db.CreateCheck(ctx, foreign))

	resp, err := w.svc.BulkUpdateChecks(demoCtx("visitor-1"), w.org.Slug, bulkRequest(
		[]string{parent, child, foreign.UID}, dependsOnChange(parent, "hard"), false))
	r.NoError(err)
	r.Empty(resp.Data)

	reasons := skipReasons(resp)
	r.Equal(checks.BulkUpdateSkipReadOnly, reasons[parent])
	r.Equal(checks.BulkUpdateSkipReadOnly, reasons[child])
	r.Equal(checks.BulkUpdateSkipNotFound, reasons[foreign.UID])
	r.Empty(w.parentsOf(ctx, t, child))
	r.Empty(w.parentsOf(ctx, t, foreign.UID))
}

// TestBulkDependsOnConcurrentAdd: an edge another request adds after the graph
// was loaded is unchanged, not an error.
func TestBulkDependsOnConcurrentAdd(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx := t.Context()
	w := newPlacementWorld(t, 0, "gravelines", "paris")
	parent := w.create(t, checks.CreateCheckRequest{}).UID
	child := w.create(t, checks.CreateCheckRequest{}).UID

	resp, err := w.withStore(t, &depsStore{concurrent: true}).BulkUpdateChecks(ctx, w.org.Slug,
		bulkRequest([]string{child}, dependsOnChange(parent, "hard"), false))
	r.NoError(err)
	r.Empty(resp.Data)
	r.Equal(checks.BulkUpdateSkipUnchanged, skipOf(t, resp, child).Reason)
	r.Len(w.parentsOf(ctx, t, child), 1)
}

// TestBulkDependsOnStorageFailures: a failed load fails the request with a
// server error, a failed write is reported on its check.
func TestBulkDependsOnStorageFailures(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		store *depsStore
		stmt  string
	}{
		"templates": {store: &depsStore{}, stmt: "DROP TABLE check_labels"},
		"parent":    {store: &depsStore{parentErr: errStorage}},
		"graph":     {store: &depsStore{graphErr: errStorage}},
		"write":     {store: &depsStore{createErr: errStorage}},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			ctx := t.Context()
			w := newPlacementWorld(t, 0, "gravelines", "paris")
			parent := w.create(t, checks.CreateCheckRequest{}).UID
			child := w.create(t, checks.CreateCheckRequest{}).UID
			svc := w.withStore(t, tc.store)

			if tc.stmt != "" {
				_, err := w.db.DB().ExecContext(ctx, tc.stmt)
				r.NoError(err)
			}

			resp, err := svc.BulkUpdateChecks(ctx, w.org.Slug,
				bulkRequest([]string{child}, dependsOnChange(parent, "hard"), false))

			if name != "write" {
				r.Error(err)
				r.False(checks.IsBulkUpdateRequestError(err), "a 500, not a 400")

				return
			}

			r.NoError(err)
			r.Empty(resp.Data)

			skip := skipOf(t, resp, child)
			r.Equal(checks.BulkUpdateSkipError, skip.Reason)
			r.Equal("internal error", skip.Message)
		})
	}
}

// TestBulkDependsOnOverHTTP: the request errors are a 400 on the route, and the
// code of a skip is in the JSON.
func TestBulkDependsOnOverHTTP(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	router := newFullChecksRouter(t)

	rec := checksCall(t, router, http.MethodPatch, "/orgs/acme/checks",
		`{"checkUids":["`+uuid.NewString()+`"],"changes":`+dependsOnChange(uuid.NewString(), "hard")+`}`)
	r.Equal(http.StatusBadRequest, rec.Code, rec.Body.String())
	r.Contains(rec.Body.String(), "unknown parent check")

	rec = checksCall(t, router, http.MethodPost, "/orgs/acme/checks",
		`{"name":"Database","slug":"database","type":"http","config":{"url":"https://acme.com"}}`)
	r.Equal(http.StatusCreated, rec.Code, rec.Body.String())

	_, rest, found := strings.Cut(rec.Body.String(), `"uid":"`)
	r.True(found)

	uid, _, _ := strings.Cut(rest, `"`)

	rec = checksCall(t, router, http.MethodPatch, "/orgs/acme/checks",
		`{"checkUids":["`+uid+`"],"changes":`+dependsOnChange("database", "hard")+`}`)
	r.Equal(http.StatusOK, rec.Code, rec.Body.String())
	r.Contains(rec.Body.String(), `"code":"DEPENDENCY_SELF"`)
}

// TestBulkDependsOnReAddsARemovedEdge: a removed dependency can be added again,
// as the dry run announces, with the new kind and description.
func TestBulkDependsOnReAddsARemovedEdge(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx := t.Context()
	w := newPlacementWorld(t, 0, "gravelines", "paris")
	svc := w.withStore(t, &depsStore{})

	parent := w.create(t, checks.CreateCheckRequest{Slug: "database"}).UID
	child := w.create(t, checks.CreateCheckRequest{Slug: "api"}).UID

	w.depend(t, parent, child, models.CheckDependencyKindHard)

	removed, err := w.db.FindCheckDependencyEdge(ctx, parent, child)
	r.NoError(err)
	r.NoError(w.db.DeleteCheckDependency(ctx, removed.UID))
	r.Empty(w.parentsOf(ctx, t, child))

	for _, dryRun := range []bool{true, false} {
		resp, err := svc.BulkUpdateChecks(ctx, w.org.Slug,
			bulkRequest([]string{child}, dependsOnChange(parent, "soft"), dryRun))
		r.NoError(err)
		r.Empty(resp.Skipped)
		r.Len(resp.Data, 1)
	}

	r.Equal(map[string]models.CheckDependencyKind{parent: models.CheckDependencyKindSoft}, w.parentsOf(ctx, t, child))
}
