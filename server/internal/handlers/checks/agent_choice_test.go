package checks_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/agents"
	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/base"
	"github.com/fclairamb/solidping/server/internal/handlers/checks"
	"github.com/fclairamb/solidping/server/internal/httpx"
	"github.com/fclairamb/solidping/server/internal/regions"
	"github.com/fclairamb/solidping/server/internal/testsupport"
)

// The one agent a check runs on (spec 2026-12-28-01).

const portAgentChoicePG = 15872

// agentWorld is an organization with the locations @office (agents umbrel and
// nas) and @paris (agent bistro).
type agentWorld struct {
	t      *testing.T
	svc    *checks.Service
	db     db.Service
	org    *models.Organization
	umbrel *models.Agent
	nas    *models.Agent
	bistro *models.Agent
}

func newAgentWorld(t *testing.T) *agentWorld {
	t.Helper()

	svc, dbSvc, org := newRegionHealthService(t)

	return seedAgentWorld(t, svc, dbSvc, org)
}

func seedAgentWorld(
	t *testing.T, svc *checks.Service, dbSvc db.Service, org *models.Organization,
) *agentWorld {
	t.Helper()

	require.NoError(t, regions.NewService(dbSvc).SetOrgCustomRegions(t.Context(), org.UID, []regions.RegionDefinition{
		{Slug: "office", Name: "Office"}, {Slug: "paris", Name: "Paris"},
	}))

	world := &agentWorld{t: t, svc: svc, db: dbSvc, org: org}
	world.umbrel = world.agent("umbrel", "@office")
	world.nas = world.agent("nas", "@office")
	world.bistro = world.agent("bistro", "@paris")

	return world
}

func (w *agentWorld) agent(name, region string) *models.Agent {
	w.t.Helper()

	now := time.Now()
	agent := insertAgent(w.t, w.db.DB(), w.org.UID, region, models.AgentStatusActive, &now)
	agent.Name = name
	w.setAgent(agent, "name = ?", name)

	return agent
}

func (w *agentWorld) setAgent(agent *models.Agent, set string, value any) {
	w.t.Helper()

	_, err := w.db.DB().NewUpdate().Model((*models.Agent)(nil)).
		Set(set, value).Where("uid = ?", agent.UID).Exec(w.t.Context())
	require.NoError(w.t, err)
}

func (w *agentWorld) revoke(agent *models.Agent) {
	w.t.Helper()
	w.setAgent(agent, "status = ?", models.AgentStatusRevoked)
}

func (w *agentWorld) remove(agent *models.Agent) {
	w.t.Helper()
	w.revoke(agent)
	w.setAgent(agent, "deleted_at = ?", time.Now())
}

func dockerCheckRequest(slug string, agent *models.Agent, checkRegions ...string) checks.CreateCheckRequest {
	req := checks.CreateCheckRequest{
		Name: slug, Slug: slug, Type: "docker", Config: map[string]any{"containerName": slug}, Regions: checkRegions,
	}
	if agent != nil {
		req.AgentUID = &agent.UID
	}

	return req
}

// check creates a docker check of @office.
func (w *agentWorld) check(slug string, agent *models.Agent) checks.CheckResponse {
	w.t.Helper()

	created, err := w.svc.CreateCheck(w.t.Context(), w.org.Slug, dockerCheckRequest(slug, agent, "@office"))
	require.NoError(w.t, err)

	return created
}

func (w *agentWorld) get(uid string) checks.CheckResponse {
	w.t.Helper()

	check, err := w.svc.GetCheck(w.t.Context(), w.org.Slug, uid, checks.GetCheckOptions{})
	require.NoError(w.t, err)

	return check
}

func (w *agentWorld) job(checkUID string) *models.CheckJob {
	w.t.Helper()

	jobs, err := w.db.ListCheckJobsByCheckUID(w.t.Context(), checkUID)
	require.NoError(w.t, err)
	require.Len(w.t, jobs, 1)

	return jobs[0]
}

func (w *agentWorld) patch(uid string, req *checks.UpdateCheckRequest) (checks.CheckResponse, error) {
	return w.svc.UpdateCheck(w.t.Context(), w.org.Slug, uid, req)
}

func on(agent *models.Agent) checks.OptionalString {
	return checks.OptionalString{Set: true, Value: &agent.UID}
}

func warningCodes(fields []base.ValidationErrorField) []string {
	codes := make([]string, 0, len(fields))

	for i := range fields {
		if fields[i].Name == "agentUid" {
			codes = append(codes, fields[i].Code)
		}
	}

	return codes
}

func requireRule(t *testing.T, err error, rule string) {
	t.Helper()

	var choice *checks.AgentChoiceError
	require.ErrorAs(t, err, &choice)
	require.Equal(t, rule, choice.Rule, choice.Message)
}

// Every refusal of a chosen agent, at creation.
func TestCreateCheckRefusesAnAgentItCannotRunOn(t *testing.T) {
	t.Parallel()

	w := newAgentWorld(t)
	revoked, deleted := w.agent("old", "@office"), w.agent("gone", "@office")
	w.revoke(revoked)
	w.remove(deleted)

	other := models.NewOrganization("acme-two", "")
	require.NoError(t, w.db.CreateOrganization(t.Context(), other))

	now := time.Now()
	foreign := insertAgent(t, w.db.DB(), other.UID, "@office", models.AgentStatusActive, &now)

	unknown := &models.Agent{UID: uuid.NewString()}
	notUID := &models.Agent{UID: "umbrel"}

	cases := map[string]struct {
		agent   *models.Agent
		regions []string
		kind    string
		rule    string
	}{
		"unknown":        {agent: unknown, regions: []string{"@office"}, rule: checks.AgentRuleUnknown},
		"not a uid":      {agent: notUID, regions: []string{"@office"}, rule: checks.AgentRuleUnknown},
		"other org":      {agent: foreign, regions: []string{"@office"}, rule: checks.AgentRuleUnknown},
		"deleted":        {agent: deleted, regions: []string{"@office"}, rule: checks.AgentRuleUnknown},
		"revoked":        {agent: revoked, regions: []string{"@office"}, rule: checks.AgentRuleRevoked},
		"other location": {agent: w.bistro, regions: []string{"@office"}, rule: checks.AgentRuleRegion},
		"two regions":    {agent: w.umbrel, regions: []string{"@office", "@paris"}, rule: checks.AgentRuleRegions},
		"cloud region":   {agent: w.umbrel, regions: []string{"eu-west-1"}, kind: "tcp", rule: checks.AgentRuleRegions},
		"passive type":   {agent: w.umbrel, kind: "heartbeat", rule: checks.AgentRuleType},
	}

	for name, tt := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			req := dockerCheckRequest("web", tt.agent, tt.regions...)
			if tt.kind != "" {
				req.Type = tt.kind
				req.Config = map[string]any{}
			}

			if tt.kind == "tcp" {
				req.Config = map[string]any{"host": "acme.test", "port": 443}
			}

			_, err := w.svc.CreateCheck(t.Context(), w.org.Slug, req)
			requireRule(t, err, tt.rule)
		})
	}
}

// The agent is stored, carried by the job and shown on every read, and null or
// "" is any agent.
func TestCheckRunsOnTheChosenAgent(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	w := newAgentWorld(t)
	created := w.check("web", w.umbrel)
	r.Equal(w.umbrel.UID, *created.AgentUID)
	r.Equal(&checks.CheckAgent{UID: w.umbrel.UID, Name: "umbrel", Status: "online"}, created.Agent)
	r.Equal(w.umbrel.UID, *w.job(created.UID).AgentUID)

	anyAgent := w.check("data", nil)
	r.Nil(anyAgent.AgentUID)
	r.Nil(anyAgent.Agent)
	r.Nil(w.job(anyAgent.UID).AgentUID)

	list, err := w.svc.ListChecks(t.Context(), w.org.Slug, checks.ListChecksOptions{AgentUID: &w.umbrel.UID})
	r.NoError(err)
	r.Len(list.Data, 1)
	r.Equal("umbrel", list.Data[0].Agent.Name)

	// Another agent: the schedule does not move.
	before := w.job(created.UID)
	updated, err := w.patch(created.UID, &checks.UpdateCheckRequest{AgentUID: on(w.nas)})
	r.NoError(err)
	r.Equal("nas", updated.Agent.Name)

	after := w.job(created.UID)
	r.Equal(w.nas.UID, *after.AgentUID)
	r.True(before.ScheduledAt.Equal(*after.ScheduledAt))

	// Any agent again.
	updated, err = w.patch(created.UID, &checks.UpdateCheckRequest{AgentUID: checks.OptionalString{Set: true}})
	r.NoError(err)
	r.Nil(updated.AgentUID)
	r.Nil(w.job(created.UID).AgentUID)

	// Offline, revoked and deleted agents stay readable.
	_, err = w.patch(created.UID, &checks.UpdateCheckRequest{AgentUID: on(w.umbrel)})
	r.NoError(err)
	w.setAgent(w.umbrel, "last_seen_at = ?", time.Now().Add(-time.Hour))
	r.Equal("offline", w.get(created.UID).Agent.Status)
	w.revoke(w.umbrel)
	r.Equal("revoked", w.get(created.UID).Agent.Status)
	w.remove(w.umbrel)
	r.Equal(&checks.CheckAgent{UID: w.umbrel.UID, Name: "umbrel", Status: "deleted"}, w.get(created.UID).Agent)
}

// A check whose agent is gone is still editable; a region change is held to
// the agent unless the request clears it.
func TestUpdateCheckHoldsTheRegionsToItsAgent(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	w := newAgentWorld(t)
	created := w.check("web", w.umbrel)
	name := "renamed"
	paris := []string{"@paris"}

	_, err := w.patch(created.UID, &checks.UpdateCheckRequest{Regions: &paris})
	requireRule(t, err, checks.AgentRuleRegion)

	_, err = w.patch(created.UID, &checks.UpdateCheckRequest{AgentUID: on(w.bistro)})
	requireRule(t, err, checks.AgentRuleRegion)

	// A request that does not name the agent keeps it, revoked then deleted.
	for state, leave := range map[string]func(*models.Agent){"revoked": w.revoke, "deleted": w.remove} {
		gone := w.agent(state, "@office")
		check := w.check("on-"+state, gone)
		leave(gone)

		kept, patchErr := w.patch(check.UID, &checks.UpdateCheckRequest{Name: &name})
		r.NoError(patchErr, state)
		r.Equal(name, *kept.Name)
		r.Equal(&checks.CheckAgent{UID: gone.UID, Name: state, Status: state}, kept.Agent)
		r.Equal(gone.UID, *w.get(check.UID).AgentUID)
		r.Equal(gone.UID, *w.job(check.UID).AgentUID)
	}

	w.remove(w.umbrel)

	updated, err := w.patch(created.UID, &checks.UpdateCheckRequest{Name: &name, AgentUID: on(w.umbrel)})
	r.NoError(err, "the stored agent is not checked again")
	r.Equal(name, *updated.Name)

	both := []string{"@office", "@paris"}
	_, err = w.patch(created.UID, &checks.UpdateCheckRequest{Regions: &both})
	requireRule(t, err, checks.AgentRuleRegions)

	anyAgent := checks.OptionalString{Set: true}
	updated, err = w.patch(created.UID, &checks.UpdateCheckRequest{Regions: &both, AgentUID: anyAgent})
	r.NoError(err)
	r.Nil(updated.AgentUID)

	updated, err = w.patch(created.UID, &checks.UpdateCheckRequest{Regions: &paris, AgentUID: on(w.bistro)})
	r.NoError(err)
	r.Equal("bistro", updated.Agent.Name)
}

// The advisory codes, on create and on the dry run.
func TestAgentWarnings(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	w := newAgentWorld(t)

	r.Equal([]string{checks.CodeAgentChoiceSuggested}, warningCodes(w.check("any", nil).Warnings))
	r.Equal([]string{checks.CodeAgentNotMonitored}, warningCodes(w.check("web", w.umbrel).Warnings),
		"the location has no monitor")

	monitor := models.NewCheck(w.org.UID, "office-agents", "private-location")
	monitor.Config = models.JSONMap{"region": "@office"}
	r.NoError(w.db.CreateCheck(t.Context(), monitor))
	r.Empty(warningCodes(w.check("data", w.umbrel).Warnings))

	validate := func(
		kind string, config map[string]any, agent *models.Agent, regionSlug, stored string,
	) *checks.ValidateCheckResponse {
		req := &checks.ValidateCheckRequest{
			Type: kind, Config: config, Regions: []string{regionSlug}, ExcludeCheckUID: stored,
		}
		if agent != nil {
			req.AgentUID = &agent.UID
		}

		resp, err := w.svc.ValidateCheck(t.Context(), w.org.Slug, req)
		r.NoError(err)

		return &resp
	}

	docker := map[string]any{"containerName": "web"}
	r.Contains(warningCodes(validate("docker", docker, nil, "@office", "").Warnings), checks.CodeAgentChoiceSuggested)
	r.Empty(warningCodes(validate("docker", docker, nil, "@paris", "").Warnings), "one agent: nothing to choose")
	r.Empty(warningCodes(validate("tcp", map[string]any{"host": "acme.test", "port": 443}, nil, "@office", "").Warnings))

	worker := models.NewWorker(agents.WorkerSlug(w.umbrel.UID), "umbrel")
	worker.Capabilities = []string{"check-type-icmp"}
	_, err := w.db.DB().NewInsert().Model(worker).Exec(t.Context())
	r.NoError(err)

	r.Contains(warningCodes(validate("icmp", map[string]any{"host": "acme.test"}, w.umbrel, "@office", "").Warnings),
		checks.CodeAgentNoICMP)
	r.Contains(warningCodes(validate("docker", docker, w.umbrel, "@office", "").Warnings),
		checks.CodeAgentCannotRunType)

	// Refusals of the dry run, and the stored agent that is not held again.
	refused := validate("docker", docker, w.bistro, "@office", "")
	r.False(refused.Valid)
	r.Equal([]string{checks.CodeInvalidAgent}, warningCodes(refused.Fields))
	r.Equal(checks.AgentRuleRegion, refused.Fields[0].Rule)

	stored := w.check("cache", w.nas)
	w.remove(w.nas)
	r.False(validate("docker", docker, w.nas, "@office", "").Valid)
	r.True(validate("docker", docker, w.nas, "@office", stored.UID).Valid)
	r.Empty(warningCodes(w.get(stored.UID).RegionWarnings), "a deleted agent is said on the agent object")
}

// The choice survives a clone, a restore and an apply, shows in the version
// diff, and is not part of a template.
func TestAgentChoiceSurvivesCopies(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	ctx := t.Context()

	w := newAgentWorld(t)
	created := w.check("web", w.umbrel)

	clone, err := w.svc.CloneCheck(ctx, w.org.Slug, created.UID, &checks.CloneCheckRequest{})
	r.NoError(err)
	r.Equal("umbrel", clone.Agent.Name)

	template, err := w.svc.SaveAsTemplate(ctx, w.org.Slug, created.UID, &checks.SaveAsTemplateRequest{})
	r.NoError(err)
	r.Nil(template.AgentUID)

	_, err = w.patch(template.UID, &checks.UpdateCheckRequest{AgentUID: on(w.umbrel)})
	requireRule(t, err, checks.AgentRuleType)

	_, err = w.patch(created.UID, &checks.UpdateCheckRequest{AgentUID: on(w.nas)})
	r.NoError(err)

	versions, err := w.svc.ListCheckVersions(ctx, w.org.Slug, created.UID, 0)
	r.NoError(err)
	r.Len(versions.Data, 2)

	first := 1
	diff, err := w.svc.DiffCheckVersion(ctx, w.org.Slug, created.UID, 2, &first)
	r.NoError(err)
	r.Len(diff.Changes, 1)
	r.Equal("agentUid", diff.Changes[0].Field)

	restored, err := w.svc.RestoreCheckVersion(ctx, w.org.Slug, created.UID, 1)
	r.NoError(err)
	r.Equal("umbrel", restored.Agent.Name)

	doc, err := w.svc.ExportChecks(ctx, w.org.Slug, checks.ListChecksOptions{})
	r.NoError(err)

	applied, err := w.svc.ApplyChecks(ctx, w.org.Slug, doc, checks.ApplyOptions{})
	r.NoError(err)
	r.Empty(applied.Errors)
	r.Equal("umbrel", w.get(created.UID).Agent.Name)

	// A clone of a check whose agent is gone is refused, never unpinned.
	w.remove(w.umbrel)

	_, err = w.svc.CloneCheck(ctx, w.org.Slug, created.UID, &checks.CloneCheckRequest{})
	requireRule(t, err, checks.AgentRuleUnknown)
}

// An import takes the uid, else the only agent of that name, else fails the
// entry naming the agent.
func TestImportResolvesTheAgent(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	ctx := t.Context()

	w := newAgentWorld(t)
	w.check("web", w.umbrel)
	w.check("data", nil)

	doc, err := w.svc.ExportChecks(ctx, w.org.Slug, checks.ListChecksOptions{})
	r.NoError(err)
	r.Len(doc.Checks, 2)

	raw, err := json.Marshal(doc)
	r.NoError(err)

	var entry checks.ExportCheck

	for i := range doc.Checks {
		if doc.Checks[i].Slug == "web" {
			entry = doc.Checks[i]
		} else {
			r.Empty(doc.Checks[i].AgentUID)
		}
	}

	r.Equal(w.umbrel.UID, entry.AgentUID)
	r.Equal("umbrel", entry.AgentName)
	r.Contains(string(raw), `"agentUid":"`+w.umbrel.UID+`"`)
	r.Contains(string(raw), `"agentName":"umbrel"`)

	importWeb := func(change func(*checks.ExportCheck), dryRun bool) *checks.ImportResult {
		changed := entry
		change(&changed)

		result, importErr := w.svc.ImportChecks(ctx, w.org.Slug,
			&checks.ExportDocument{Version: doc.Version, Checks: []checks.ExportCheck{changed}}, dryRun)
		r.NoError(importErr)

		return result
	}

	webAgent := func() string {
		check := w.get("web")
		if check.Agent == nil {
			return ""
		}

		return check.Agent.Name
	}

	r.Equal(1, importWeb(func(*checks.ExportCheck) {}, false).Unchanged)

	plan := importWeb(func(e *checks.ExportCheck) { e.AgentUID, e.AgentName = w.nas.UID, "" }, true)
	r.Equal(1, plan.Updated, "the diff sees the agent")
	r.Equal("umbrel", webAgent())

	// The uid wins over the name.
	r.Empty(importWeb(func(e *checks.ExportCheck) { e.AgentUID, e.AgentName = w.nas.UID, "umbrel" }, false).Errors)
	r.Equal("nas", webAgent())

	// The uid in another form is still that agent.
	r.Empty(importWeb(func(e *checks.ExportCheck) { e.AgentUID, e.AgentName = "urn:uuid:"+w.nas.UID, "" }, false).Errors)
	r.Equal("nas", webAgent())

	// A uid of another instance, and the name of an agent here. The regions of
	// the stored check are used when the document names none.
	r.Empty(importWeb(func(e *checks.ExportCheck) { e.AgentUID, e.Regions = uuid.NewString(), nil }, false).Errors)
	r.Equal("umbrel", webAgent())

	refused := map[string]func(*checks.ExportCheck){
		"no active agent":    func(e *checks.ExportCheck) { e.AgentUID, e.AgentName = "", "nobody" },
		"another location":   func(e *checks.ExportCheck) { e.Regions = []string{"@paris"} },
		"exactly one region": func(e *checks.ExportCheck) { e.Regions = []string{"@office", "@paris"} },
	}
	for name, change := range refused {
		result := importWeb(change, false)
		r.Len(result.Errors, 1, name)
		r.Equal("umbrel", webAgent(), name)
	}

	w.agent("umbrel", "@office")

	ambiguous := importWeb(func(e *checks.ExportCheck) { e.AgentUID = "" }, false)
	r.Len(ambiguous.Errors, 1)
	r.Contains(ambiguous.Errors[0].Error, `2 active agents of the location @office are named "umbrel"`)

	uidOnly := importWeb(func(e *checks.ExportCheck) { e.AgentUID, e.AgentName = uuid.NewString(), "" }, false)
	r.Len(uidOnly.Errors, 1)

	r.Empty(importWeb(func(e *checks.ExportCheck) { e.AgentUID, e.AgentName = "", "" }, false).Errors)
	r.Empty(webAgent(), "absent is any agent")
}

func TestDocumentAgentIssues(t *testing.T) {
	t.Parallel()

	w := newAgentWorld(t)

	cases := map[string]struct {
		check   checks.ExportCheck
		refused bool
	}{
		"one location": {check: checks.ExportCheck{Type: "docker", Regions: []string{"@office"}}},
		"no regions":   {check: checks.ExportCheck{Type: "docker"}},
		"two regions":  {check: checks.ExportCheck{Type: "docker", Regions: []string{"@office", "@paris"}}, refused: true},
		"cloud":        {check: checks.ExportCheck{Type: "docker", Regions: []string{"eu-west-1"}}, refused: true},
		"passive":      {check: checks.ExportCheck{Type: "heartbeat"}, refused: true},
	}

	for name, tt := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := require.New(t)

			tt.check.Slug, tt.check.Name, tt.check.AgentName = "web", "web", "umbrel"

			resp, err := w.svc.ValidateDocumentForOrg(t.Context(), w.org.Slug,
				&checks.ExportDocument{Version: 2, Checks: []checks.ExportCheck{tt.check}}, false)
			r.NoError(err)

			raw, err := json.Marshal(resp)
			r.NoError(err)

			if tt.refused {
				r.Contains(string(raw), checks.CodeInvalidAgent)
			} else {
				r.NotContains(string(raw), checks.CodeInvalidAgent)
			}
		})
	}
}

func TestMoveAgentChecks(t *testing.T) {
	t.Parallel()
	exerciseMoveAgentChecks(t, newAgentWorld(t))
}

// The same on Postgres, where agent_uid is a uuid.
func TestMoveAgentChecks_Postgres(t *testing.T) {
	t.Parallel()

	svc, dbSvc, org := newRegionMigrationPostgresService(t, portAgentChoicePG)
	exerciseMoveAgentChecks(t, seedAgentWorld(t, svc, dbSvc, org))
}

// Moving the checks of an agent, whatever became of it, then the boot repair
// of a job left on another agent.
func exerciseMoveAgentChecks(t *testing.T, w *agentWorld) {
	t.Helper()

	r := require.New(t)
	ctx := t.Context()

	web, data := w.check("web", w.umbrel), w.check("data", w.umbrel)
	other := w.check("other", w.nas)

	move := func(from, to *models.Agent) (*checks.MoveAgentChecksResponse, error) {
		target := checks.OptionalString{Set: true}
		if to != nil {
			target.Value = &to.UID
		}

		return w.svc.MoveAgentChecks(ctx, w.org.Slug, from.UID, &checks.MoveAgentChecksRequest{ToAgentUID: target})
	}

	before := w.job(web.UID)

	w.setAgent(w.umbrel, "last_seen_at = ?", time.Now().Add(-time.Hour))
	moved, err := move(w.umbrel, w.nas)
	r.NoError(err, "offline")
	r.Equal(2, moved.Count)
	r.Empty(moved.CannotReadSecrets)
	r.Equal(w.nas.UID, *w.get(web.UID).AgentUID)
	r.Equal(w.nas.UID, *w.get(data.UID).AgentUID)

	job := w.job(web.UID)
	r.Equal(w.nas.UID, *job.AgentUID)
	r.True(before.ScheduledAt.Equal(*job.ScheduledAt))

	versions, err := w.svc.ListCheckVersions(ctx, w.org.Slug, web.UID, 0)
	r.NoError(err)
	r.Len(versions.Data, 2, "a version per check")

	w.revoke(w.nas)
	w.setAgent(w.umbrel, "last_seen_at = ?", time.Now())
	moved, err = move(w.nas, w.umbrel)
	r.NoError(err, "revoked")
	r.Equal(3, moved.Count)
	r.Equal(w.umbrel.UID, *w.get(other.UID).AgentUID)

	w.remove(w.umbrel)
	spare := w.agent("spare", "@office")
	moved, err = move(w.umbrel, spare)
	r.NoError(err, "deleted, to a named agent")
	r.Equal(3, moved.Count)

	for _, uid := range []string{web.UID, data.UID, other.UID} {
		r.Equal(spare.UID, *w.get(uid).AgentUID)
		r.Equal(spare.UID, *w.job(uid).AgentUID)
	}

	w.remove(spare)
	moved, err = move(spare, nil)
	r.NoError(err, "deleted, to any agent")
	r.Equal(3, moved.Count)
	r.Nil(w.get(web.UID).AgentUID)
	r.Nil(w.job(web.UID).AgentUID)

	moved, err = move(w.umbrel, nil)
	r.NoError(err)
	r.Zero(moved.Count)

	unpinned, err := w.svc.ListChecks(ctx, w.org.Slug, checks.ListChecksOptions{AgentUID: &w.umbrel.UID})
	r.NoError(err)
	r.Empty(unpinned.Data)

	// A job whose agent is not its check's is found and repaired at boot.
	stale, err := w.db.ListChecksWithStaleJobRegions(ctx)
	r.NoError(err)
	r.Empty(stale)

	fresh := w.agent("fresh", "@office")
	_, err = w.db.DB().NewUpdate().Model((*models.CheckJob)(nil)).
		Set("agent_uid = ?", fresh.UID).Where("check_uid = ?", web.UID).Exec(ctx)
	r.NoError(err)

	stale, err = w.db.ListChecksWithStaleJobRegions(ctx)
	r.NoError(err)
	r.Len(stale, 1)
	r.Equal(web.UID, stale[0].UID)

	// data runs on fresh, and its job still names another agent.
	_, err = w.patch(data.UID, &checks.UpdateCheckRequest{AgentUID: on(fresh)})
	r.NoError(err)

	_, err = w.db.DB().NewUpdate().Model((*models.CheckJob)(nil)).
		Set("agent_uid = ?", spare.UID).Where("check_uid = ?", data.UID).Exec(ctx)
	r.NoError(err)

	webJob, dataJob := w.job(web.UID), w.job(data.UID)

	repaired, err := w.svc.ReconcileStaleJobSchedules(ctx)
	r.NoError(err)
	r.Equal(2, repaired)

	requireRepaired := func(before *models.CheckJob, agentUID *string) {
		after := w.job(before.CheckUID)
		r.Equal(before.UID, after.UID)
		r.Equal(agentUID, after.AgentUID)
		r.Equal(before.Period, after.Period)
		r.True(before.ScheduledAt.Equal(*after.ScheduledAt))
		r.True(before.EffectiveScheduledAt.Equal(*after.EffectiveScheduledAt))
	}
	requireRepaired(webJob, nil)
	requireRepaired(dataJob, &fresh.UID)

	repaired, err = w.svc.ReconcileStaleJobSchedules(ctx)
	r.NoError(err)
	r.Zero(repaired)

	exerciseOtherUIDForms(t, w)
}

// uuid.Parse accepts forms a database refuses or never matches: a request may
// use them, and what is stored and compared is the canonical one.
func exerciseOtherUIDForms(t *testing.T, w *agentWorld) {
	t.Helper()

	r := require.New(t)
	ctx := t.Context()

	from, to := w.agent("from", "@office"), w.agent("to", "@office")
	urn, braces := "urn:uuid:"+from.UID, "{"+to.UID+"}"

	req := dockerCheckRequest("forms", nil, "@office")
	req.AgentUID = &urn
	created, err := w.svc.CreateCheck(ctx, w.org.Slug, req)
	r.NoError(err)
	r.Equal(from.UID, *created.AgentUID)

	moved, err := w.svc.MoveAgentChecks(ctx, w.org.Slug, urn, &checks.MoveAgentChecksRequest{
		ToAgentUID: checks.OptionalString{Set: true, Value: &braces},
	})
	r.NoError(err)
	r.Equal(1, moved.Count)
	r.Equal(to.UID, *w.get(created.UID).AgentUID)
	r.Equal(to.UID, *w.job(created.UID).AgentUID)

	patched, err := w.patch(created.UID, &checks.UpdateCheckRequest{
		AgentUID: checks.OptionalString{Set: true, Value: &urn},
	})
	r.NoError(err)
	r.Equal(from.UID, *patched.AgentUID)

	self := "urn:uuid:" + from.UID
	_, err = w.svc.MoveAgentChecks(ctx, w.org.Slug, from.UID, &checks.MoveAgentChecksRequest{
		ToAgentUID: checks.OptionalString{Set: true, Value: &self},
	})
	requireRule(t, err, checks.AgentRuleUnknown)
}

func moveRouter(w *agentWorld, h *checks.Handler) *httpx.Router {
	w.t.Helper()

	router := httpx.New()
	router.NewGroup("/orgs/:org").POST("/agents/:uid/move-checks", h.MoveAgentChecks)

	return router
}

func TestMoveAgentChecksEndpoint(t *testing.T) {
	t.Parallel()

	w := newAgentWorld(t)
	w.check("web", w.umbrel)
	revoked := w.agent("old", "@office")
	w.revoke(revoked)

	router := moveRouter(w, checks.NewHandler(w.svc, nil))
	path := "/orgs/acme/agents/" + w.umbrel.UID + "/move-checks"

	const toAny = `{"toAgentUid":null}`

	nobody := "/orgs/nobody/agents/" + w.umbrel.UID + "/move-checks"
	missing := "/orgs/acme/agents/" + uuid.NewString() + "/move-checks"

	cases := []struct {
		name, path, body string
		status           int
		contains         string
	}{
		{"not JSON", path, `{`, http.StatusUnprocessableEntity, "body"},
		{"no target", path, `{}`, http.StatusBadRequest, `"toAgentUid"`},
		{"itself", path, `{"toAgentUid":"` + w.umbrel.UID + `"}`, http.StatusBadRequest, "already run on this agent"},
		{"other location", path, `{"toAgentUid":"` + w.bistro.UID + `"}`, http.StatusBadRequest, checks.CodeInvalidAgent},
		{"revoked target", path, `{"toAgentUid":"` + revoked.UID + `"}`, http.StatusBadRequest, "is revoked"},
		{"unknown org", nobody, toAny, http.StatusNotFound, "Organization"},
		{"unknown agent", missing, toAny, http.StatusNotFound, "Agent"},
		{"not a uid", "/orgs/acme/agents/umbrel/move-checks", toAny, http.StatusNotFound, "Agent"},
		{"moved", path, `{"toAgentUid":"` + w.nas.UID + `"}`, http.StatusOK, `"count":1`},
	}

	for i := range cases {
		rec := checksCall(t, router, http.MethodPost, cases[i].path, cases[i].body)
		require.Equal(t, cases[i].status, rec.Code, "%s: %s", cases[i].name, rec.Body.String())
		require.Contains(t, rec.Body.String(), cases[i].contains, cases[i].name)
	}
}

// The setting over HTTP: PATCH present, null and absent, bulk update, list
// filter, and refusals naming the field.
func TestAgentUIDEndpoints(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	router, dbSvc := newFullChecksRouterWithDB(t)
	org, err := dbSvc.GetOrganizationBySlug(t.Context(), "acme")
	r.NoError(err)

	w := seedAgentWorld(t, nil, dbSvc, org)
	call := func(method, path, body string, status int) string {
		rec := checksCall(t, router, method, "/orgs/acme/checks"+path, body)
		r.Equal(status, rec.Code, rec.Body.String())

		return rec.Body.String()
	}

	create := `{"name":"Web","slug":"web","type":"docker","config":{"containerName":"web"},` +
		`"regions":["@office"],"agentUid":"`
	r.Contains(call(http.MethodPost, "", create+w.bistro.UID+`"}`, http.StatusBadRequest), checks.CodeInvalidAgent)

	var created struct {
		UID string `json:"uid"`
	}

	r.NoError(json.Unmarshal([]byte(call(http.MethodPost, "", create+w.umbrel.UID+`"}`, http.StatusCreated)), &created))
	r.Contains(call(http.MethodGet, "?agentUid="+w.umbrel.UID, "", http.StatusOK), created.UID)
	r.NotContains(call(http.MethodGet, "?agentUid="+w.nas.UID, "", http.StatusOK), created.UID)
	r.Contains(call(http.MethodGet, "?agentUid=urn:uuid:"+w.umbrel.UID, "", http.StatusOK), created.UID)

	var refused base.ValidationError

	r.NoError(json.Unmarshal([]byte(call(http.MethodGet, "?agentUid=umbrel", "", http.StatusBadRequest)), &refused))
	r.Equal(string(base.ErrorCodeValidationError), refused.Code)
	r.Len(refused.Fields, 1)
	r.Equal("agentUid", refused.Fields[0].Name)

	r.Contains(call(http.MethodPatch, "/"+created.UID, `{"name":"Site"}`, http.StatusOK), `"name":"umbrel"`)
	r.NotContains(call(http.MethodPatch, "/"+created.UID, `{"agentUid":null}`, http.StatusOK), `"agent"`)
	r.Contains(call(http.MethodPatch, "/"+created.UID, `{"agentUid":"`+w.bistro.UID+`"}`, http.StatusBadRequest),
		`"agentUid"`)
	call(http.MethodPatch, "/"+created.UID, `{"agentUid":12}`, http.StatusUnprocessableEntity)

	bulk := `{"checkUids":["` + created.UID + `"],"changes":{"agentUid":"` + w.nas.UID + `"}}`
	call(http.MethodPatch, "", bulk, http.StatusOK)
	r.Contains(call(http.MethodGet, "/"+created.UID, "", http.StatusOK), `"name":"nas"`)

	w.remove(w.nas)
	r.Contains(call(http.MethodPost, "/"+created.UID+"/clone", `{}`, http.StatusBadRequest), checks.CodeInvalidAgent)
}

func TestOptionalStringJSON(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	raw, err := json.Marshal(checks.UpdateCheckRequest{})
	r.NoError(err)
	r.NotContains(string(raw), "agentUid")

	raw, err = json.Marshal(checks.UpdateCheckRequest{AgentUID: checks.OptionalString{Set: true}})
	r.NoError(err)
	r.Contains(string(raw), `"agentUid":null`)
}

// No store failure on the way crashes, and none ever puts a check on any agent
// silently.
func TestAgentChoiceStoreFailures(t *testing.T) {
	t.Parallel()

	scenarios := map[string]func(w *agentWorld, arm func()){
		"create": func(w *agentWorld, arm func()) {
			arm()

			_, _ = w.svc.CreateCheck(w.t.Context(), w.org.Slug, dockerCheckRequest("web", w.umbrel, "@office"))
		},
		"update": func(w *agentWorld, arm func()) {
			created := w.check("web", w.nas)

			arm()

			_, _ = w.patch(created.UID, &checks.UpdateCheckRequest{AgentUID: on(w.umbrel)})
		},
		"move": func(w *agentWorld, arm func()) {
			w.check("web", w.nas)

			arm()

			_, _ = w.svc.MoveAgentChecks(w.t.Context(), w.org.Slug, w.nas.UID,
				&checks.MoveAgentChecksRequest{ToAgentUID: on(w.umbrel)})
		},
		"read and copy": func(w *agentWorld, arm func()) {
			created := w.check("web", w.umbrel)

			arm()

			_, _ = w.svc.GetCheck(w.t.Context(), w.org.Slug, created.UID, checks.GetCheckOptions{})
			_, _ = w.svc.CloneCheck(w.t.Context(), w.org.Slug, created.UID, &checks.CloneCheckRequest{})
		},
		"validate": func(w *agentWorld, arm func()) {
			created := w.check("web", w.umbrel)

			arm()

			_, _ = w.svc.ValidateCheck(w.t.Context(), w.org.Slug, &checks.ValidateCheckRequest{
				Type: "docker", Config: map[string]any{"containerName": "web"}, Regions: []string{"@office"},
				AgentUID: &w.nas.UID, ExcludeCheckUID: created.UID,
			})
		},
		"import": func(w *agentWorld, arm func()) {
			w.check("web", w.umbrel)

			arm()

			_, _ = w.svc.ImportChecks(w.t.Context(), w.org.Slug, &checks.ExportDocument{
				Version: 2, Checks: []checks.ExportCheck{{
					Name: "renamed", Slug: "web", Type: "docker", Config: map[string]any{"containerName": "web"}, AgentName: "nas",
				}},
			}, false)
		},
	}

	for name, scenario := range scenarios {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			w := newAgentWorld(t)

			testsupport.InstallFaults(w.db.DB()).Sweep(t, func(arm func()) {
				// What the previous round left.
				onAny, err := w.db.DB().NewSelect().Model((*models.Check)(nil)).Where("agent_uid IS NULL").Count(t.Context())
				require.NoError(t, err)
				require.Zero(t, onAny)

				_, err = w.db.DB().NewDelete().Model((*models.Check)(nil)).Where("1 = 1").Exec(t.Context())
				require.NoError(t, err)

				scenario(w, arm)
			})
		})
	}
}
