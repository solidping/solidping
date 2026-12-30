package results

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"

	"github.com/fclairamb/solidping/server/internal/archive"
	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/httpx"
)

// agentQueries counts the queries that read the agents table.
type agentQueries struct{ count int }

func (*agentQueries) BeforeQuery(ctx context.Context, _ *bun.QueryEvent) context.Context { return ctx }

func (c *agentQueries) AfterQuery(_ context.Context, event *bun.QueryEvent) {
	if strings.Contains(event.Query, `FROM "agents"`) {
		c.count++
	}
}

func newAgent(t *testing.T, dbSvc db.Service, orgUID, name string) *models.Agent {
	t.Helper()

	agent := models.NewAgent(orgUID, "@home", name,
		"ed-"+uuid.NewString(), "age1-"+uuid.NewString(), uuid.NewString())
	_, err := dbSvc.DB().NewInsert().Model(agent).Exec(t.Context())
	require.NoError(t, err)

	return agent
}

// addRunBy adds a raw result of the check run by workerUID (the uid of its
// agent) in region.
func (e *archiveEnv) addRunBy(t *testing.T, at time.Time, region, workerUID, periodType string) string {
	t.Helper()

	worker := models.NewWorker("w-"+workerUID[24:], "worker")
	worker.UID = workerUID
	_, err := e.db.RegisterOrUpdateWorker(t.Context(), worker)
	require.NoError(t, err)

	status := int(models.ResultStatusDown)
	result := &models.Result{
		UID: uuid.Must(uuid.NewV7()).String(), OrganizationUID: e.org.UID, CheckUID: e.check.UID,
		PeriodType: periodType, PeriodStart: at, Status: &status, Region: &region,
		WorkerUID: &workerUID, CreatedAt: at,
	}
	require.NoError(t, e.db.CreateResult(t.Context(), result))

	return result.UID
}

func (e *archiveEnv) list(t *testing.T, opts *ListResultsOptions) map[string]*AgentRef {
	t.Helper()

	if opts.Size == 0 {
		opts.Size = 50
	}

	resp, err := e.service(false).ListResults(t.Context(), e.org.Slug, opts)
	require.NoError(t, err)

	agents := make(map[string]*AgentRef, len(resp.Data))
	for _, row := range resp.Data {
		agents[row.UID] = row.Agent
	}

	return agents
}

func TestListResults_NamesTheAgentOfAPrivateRegion(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	env := newArchiveEnv(t)
	ctx := t.Context()

	otherOrg := models.NewOrganization("agent-other", "")
	r.NoError(env.db.CreateOrganization(ctx, otherOrg))

	active := newAgent(t, env.db, env.org.UID, "active")
	revoked := newAgent(t, env.db, env.org.UID, "revoked")
	deleted := newAgent(t, env.db, env.org.UID, "deleted")
	foreign := newAgent(t, env.db, otherOrg.UID, "foreign")
	system := models.NewSystemAgent("eu", "system", "ed-sys", "age1-sys", "fp-sys")
	_, err := env.db.DB().NewInsert().Model(system).Exec(ctx)
	r.NoError(err)

	_, err = env.db.DB().NewUpdate().Model((*models.Agent)(nil)).
		Set("status = ?", models.AgentStatusRevoked).Where("uid = ?", revoked.UID).Exec(ctx)
	r.NoError(err)
	_, err = env.db.DB().NewUpdate().Model((*models.Agent)(nil)).
		Set("deleted_at = ?", time.Now()).Where("uid = ?", deleted.UID).Exec(ctx)
	r.NoError(err)

	base := hoursAgo(1)
	raw := models.PeriodTypeRaw
	byActive := env.addRunBy(t, base, "@home", active.UID, raw)
	byRevoked := env.addRunBy(t, base.Add(time.Second), "@home", revoked.UID, raw)
	byDeleted := env.addRunBy(t, base.Add(2*time.Second), "@home", deleted.UID, raw)
	byCloud := env.addRunBy(t, base.Add(3*time.Second), "@home", uuid.NewString(), raw)
	bySystem := env.addRunBy(t, base.Add(4*time.Second), "@home", system.UID, raw)
	byForeign := env.addRunBy(t, base.Add(5*time.Second), "@home", foreign.UID, raw)
	cloudRegion := env.addRunBy(t, base.Add(6*time.Second), "eu", active.UID, raw)
	rollup := env.addRunBy(t, base.Add(7*time.Second), "@home", active.UID, models.PeriodTypeHour)

	counter := &agentQueries{}
	env.db.DB().AddQueryHook(counter)

	agents := env.list(t, &ListResultsOptions{With: []string{"agent"}})
	r.Equal(1, counter.count, "one agent query for the whole page")
	r.Equal(&AgentRef{UID: active.UID, Name: "active"}, agents[byActive])
	r.Equal(&AgentRef{UID: revoked.UID, Name: "revoked"}, agents[byRevoked])
	r.Equal(&AgentRef{UID: deleted.UID, Name: "deleted"}, agents[byDeleted])

	for _, uid := range []string{byCloud, bySystem, byForeign, cloudRegion, rollup} {
		r.Contains(agents, uid)
		r.Nil(agents[uid])
	}

	// Without with=agent: no field, no query.
	counter.count = 0
	r.Nil(env.list(t, &ListResultsOptions{With: []string{"region"}})[byActive])
	r.Zero(counter.count)

	// No private region on the page: no query.
	agents = env.list(t, &ListResultsOptions{With: []string{"agent"}, Regions: []string{"eu"}})
	r.Len(agents, 1)
	r.Zero(counter.count)

	// A renamed agent shows its new name, on the list and on the detail.
	_, err = env.db.DB().NewUpdate().Model((*models.Agent)(nil)).
		Set("name = ?", "renamed").Where("uid = ?", active.UID).Exec(ctx)
	r.NoError(err)
	r.Equal("renamed", env.list(t, &ListResultsOptions{With: []string{"agent"}})[byActive].Name)

	detail, err := env.service(false).GetResult(ctx, env.org.Slug, env.check.UID, byActive, nil)
	r.NoError(err)
	r.Equal("renamed", detail.Agent.Name)
}

func TestListResults_AgentFilter(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	env := newArchiveEnv(t)

	otherOrg := models.NewOrganization("agent-filter-other", "")
	r.NoError(env.db.CreateOrganization(t.Context(), otherOrg))

	first := newAgent(t, env.db, env.org.UID, "first")
	second := newAgent(t, env.db, env.org.UID, "second")
	foreign := newAgent(t, env.db, otherOrg.UID, "foreign")
	cloud := uuid.NewString()

	base := hoursAgo(1)
	raw := models.PeriodTypeRaw
	oldFirst := env.addRunBy(t, base, "@home", first.UID, raw)
	fromSecond := env.addRunBy(t, base.Add(time.Second), "@home", second.UID, raw)
	newFirst := env.addRunBy(t, base.Add(2*time.Second), "@home", first.UID, raw)
	env.addRunBy(t, base.Add(3*time.Second), "eu", cloud, raw)
	env.addRunBy(t, base.Add(4*time.Second), "@home", first.UID, models.PeriodTypeHour)
	// A foreign agent's uid on a row of this org must not be selectable.
	env.addRunBy(t, base.Add(5*time.Second), "@home", foreign.UID, raw)

	filtered := func(agentUIDs ...string) []string {
		found := env.list(t, &ListResultsOptions{Checks: []string{env.check.UID}, AgentUIDs: agentUIDs})

		uids := make([]string, 0, len(found))
		for uid := range found {
			uids = append(uids, uid)
		}

		return uids
	}

	r.ElementsMatch([]string{oldFirst, newFirst}, filtered(first.UID))
	r.ElementsMatch([]string{oldFirst, fromSecond, newFirst}, filtered(first.UID, second.UID))
	r.Empty(filtered(uuid.NewString()))
	r.Empty(filtered("not-a-uuid"))
	r.Empty(filtered(foreign.UID))
	r.Empty(filtered(cloud))
	r.Len(filtered(" "), 6, "a blank value filters nothing")
	r.Empty(env.list(t, &ListResultsOptions{Checks: []string{"no-such-check"}, AgentUIDs: []string{first.UID}}))
	r.Empty(env.list(t, &ListResultsOptions{
		Checks: []string{env.check.UID}, AgentUIDs: []string{first.UID}, PeriodTypes: []string{"hour"},
	}))

	svc := env.service(false)
	opts := &ListResultsOptions{Checks: []string{env.check.UID}, AgentUIDs: []string{first.UID}, Size: 1}
	page, err := svc.ListResults(t.Context(), env.org.Slug, opts)
	r.NoError(err)
	r.Equal(newFirst, page.Data[0].UID)
	opts.Cursor = page.Pagination.Cursor
	page, err = svc.ListResults(t.Context(), env.org.Slug, opts)
	r.NoError(err)
	r.Len(page.Data, 1)
	r.Equal(oldFirst, page.Data[0].UID)

	_, err = svc.ListResults(t.Context(), env.org.Slug,
		&ListResultsOptions{AgentUIDs: []string{first.UID}, Size: 10})
	r.ErrorIs(err, ErrAgentFilterNeedsCheck)
}

func TestListResultsHandler_AgentFilterNeedsCheck(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	env := newArchiveEnv(t)

	router := httpx.New()
	router.GET("/api/v1/orgs/:org/results", NewHandler(env.service(false), &config.Config{}).ListResults)

	get := func(query string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet,
			"/api/v1/orgs/"+env.org.Slug+"/results?"+query, http.NoBody)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		return rec
	}

	rec := get("agentUid=" + uuid.NewString())
	r.Equal(http.StatusBadRequest, rec.Code)
	r.Contains(rec.Body.String(), "VALIDATION_ERROR")

	rec = get("checkUid=" + env.check.UID + "&agentUid=" + uuid.NewString())
	r.Equal(http.StatusOK, rec.Code)

	rec = get("checkUid=" + env.check.UID + "&agentUid=" + strings.Repeat("a,", 1000))
	r.Equal(http.StatusBadRequest, rec.Code)
}

func TestListResults_AgentOnArchivedRows(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	env := newArchiveEnv(t)
	agent := newAgent(t, env.db, env.org.UID, "archived-agent")
	at := midHourAgo()

	region, status, workerUID := "@home", int(models.ResultStatusDown), agent.UID
	rows := []*models.Result{
		{
			UID: v7At(at), OrganizationUID: env.org.UID, CheckUID: env.check.UID,
			PeriodType: models.PeriodTypeRaw, PeriodStart: at, Status: &status,
			Region: &region, WorkerUID: &workerUID, CreatedAt: at,
		},
		{
			UID: v7At(at.Add(time.Minute)), OrganizationUID: env.org.UID, CheckUID: env.check.UID,
			PeriodType: models.PeriodTypeRaw, PeriodStart: at.Add(time.Minute), Status: &status,
			Region: &region, CreatedAt: at,
		},
	}
	r.NoError(archive.New(env.storage).Archive(
		t.Context(), env.org.UID, env.check.UID, models.PeriodTypeHour, at.Truncate(time.Hour), rows))
	env.rollUp(t, env.org.UID, env.check.UID, at)

	from, until := at.Add(-time.Hour), at.Add(time.Hour)
	opts := ListResultsOptions{
		Checks: []string{env.check.UID}, PeriodTypes: []string{"raw"}, With: []string{"agent"},
		PeriodStartAfter: &from, PeriodEndBefore: &until, Size: 10,
	}
	svc := env.service(true)

	all := opts
	resp, err := svc.ListResults(t.Context(), env.org.Slug, &all)
	r.NoError(err)
	r.Equal(sourceArchive, resp.Window.Source)
	r.Len(resp.Data, 2)
	r.Nil(resp.Data[0].Agent)
	r.Equal("archived-agent", resp.Data[1].Agent.Name)

	filtered := opts
	filtered.AgentUIDs = []string{agent.UID}
	filtered.PeriodTypes = nil
	resp, err = svc.ListResults(t.Context(), env.org.Slug, &filtered)
	r.NoError(err)
	r.Equal(sourceArchive, resp.Window.Source)
	r.Len(resp.Data, 1)
	r.Equal(rows[0].UID, resp.Data[0].UID)

	detail, err := svc.GetResult(t.Context(), env.org.Slug, env.check.UID, rows[0].UID, nil)
	r.NoError(err)
	r.Equal("archived-agent", detail.Agent.Name)

	// A failed lookup fails the request, like any database error.
	_, err = env.db.DB().ExecContext(t.Context(), "ALTER TABLE agents RENAME TO agents_gone")
	r.NoError(err)

	broken := opts
	_, err = svc.ListResults(t.Context(), env.org.Slug, &broken)
	r.Error(err)

	_, err = svc.GetResult(t.Context(), env.org.Slug, env.check.UID, rows[0].UID, nil)
	r.Error(err)

	filtered.Cursor = ""
	_, err = svc.ListResults(t.Context(), env.org.Slug, &filtered)
	r.Error(err)
}

func TestListResults_AgentLookupFailureOnDatabaseRows(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	env := newArchiveEnv(t)
	agent := newAgent(t, env.db, env.org.UID, "gone")
	uid := env.addRunBy(t, hoursAgo(1), "@home", agent.UID, models.PeriodTypeRaw)

	_, err := env.db.DB().ExecContext(t.Context(), "ALTER TABLE agents RENAME TO agents_gone")
	r.NoError(err)

	svc := env.service(false)
	_, err = svc.ListResults(t.Context(), env.org.Slug, &ListResultsOptions{With: []string{"agent"}, Size: 10})
	r.Error(err)

	_, err = svc.GetResult(t.Context(), env.org.Slug, env.check.UID, uid, nil)
	r.Error(err)
}

var errNeighbors = errors.New("neighbors down")

type noNeighborsDB struct{ db.Service }

func (noNeighborsDB) GetResultNeighbors(
	context.Context, string, string, string, []string, time.Time, string,
) (string, string, error) {
	return "", "", errNeighbors
}

func TestGetResult_NeighborFailureFailsTheRequest(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	env := newArchiveEnv(t)
	uid := env.addRunBy(t, hoursAgo(1), "@home", uuid.NewString(), models.PeriodTypeRaw)

	_, err := NewService(noNeighborsDB{env.db}, nil).GetResult(t.Context(), env.org.Slug, env.check.UID, uid, nil)
	r.ErrorIs(err, errNeighbors)
}
