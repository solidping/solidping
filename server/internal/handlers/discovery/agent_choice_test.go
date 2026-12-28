package discovery_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/agents"
	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/checks"
	"github.com/fclairamb/solidping/server/internal/handlers/discovery"
	"github.com/fclairamb/solidping/server/internal/listingtask"
	"github.com/fclairamb/solidping/server/internal/regions"
	"github.com/fclairamb/solidping/server/internal/testsupport"
	"github.com/fclairamb/solidping/server/internal/workertasks"
)

// officeAgent enrolls a live agent of @office that can list.
func (f *autoFixture) officeAgent(name string) *models.Agent {
	f.t.Helper()

	r := require.New(f.t)
	ctx := f.t.Context()
	now := time.Now()

	agent := models.NewAgent(f.org.UID, "@office", name, "ed-"+uuid.NewString(), "age1"+name, "fp-"+name)
	agent.LastSeenAt = &now
	_, err := f.db.DB().NewInsert().Model(agent).Exec(ctx)
	r.NoError(err)

	worker := models.NewWorker(agents.WorkerSlug(agent.UID), name)
	worker.UID = agent.UID
	worker.LastActiveAt = &now
	worker.Capabilities = []string{models.CapabilityCheckDiscovery}
	_, err = f.db.DB().NewInsert().Model(worker).Exec(ctx)
	r.NoError(err)

	return agent
}

// officeSource creates a docker check of @office that creates checks from its
// containers, and runs on agent (nil: any).
func (f *autoFixture) officeSource(slug string, agent *models.Agent) *models.Check {
	f.t.Helper()

	req := checks.CreateCheckRequest{
		Name: slug, Slug: slug, Type: "docker", Regions: []string{"@office"},
		Config: map[string]any{
			"containerName": "acme-main", "discovery": map[string]any{"autoCreate": "all", "goneAfter": 2},
		},
	}
	if agent != nil {
		req.AgentUID = &agent.UID
	}

	created, err := f.checks.CreateCheck(checks.WithDiscoveryEditor(f.t.Context(), true), f.org.Slug, req)
	require.NoError(f.t, err)

	return f.check(created.UID)
}

// listFrom runs one periodic listing that the agents try to take in order, and
// answers which one got it. containers is what each machine holds.
func (f *autoFixture) listFrom(
	source *models.Check, containers map[string][]checkerdef.Finding, order ...*models.Agent,
) string {
	f.t.Helper()

	r := require.New(f.t)
	ctx := f.t.Context()

	_, err := f.listings.RunNow(ctx, f.check(source.UID), "")
	r.NoError(err)

	task := new(models.WorkerTask)
	r.NoError(f.db.DB().NewSelect().Model(task).Where("check_uid = ?", source.UID).Scan(ctx))
	task.Payload["manual"] = false
	_, err = f.db.DB().NewUpdate().Model(task).Column("payload").WherePK().Exec(ctx)
	r.NoError(err)

	for _, agent := range order {
		claim, claimErr := f.tasks.Claim(ctx, &workertasks.WorkerIdentity{
			UID: agent.UID, OrgUID: f.org.UID, Region: "@office", IsAgent: true, Kinds: []string{listingtask.Kind},
		})
		r.NoError(claimErr)

		if claim == nil {
			continue
		}

		body, marshalErr := json.Marshal(listingtask.Page{Items: containers[agent.UID], IncludesStopped: true})
		r.NoError(marshalErr)
		r.NoError(f.tasks.Finish(ctx, claim.UID, agent.UID, body))

		return agent.Name
	}

	r.Fail("no agent took the listing")

	return ""
}

func newOfficeFixture(t *testing.T) *autoFixture {
	t.Helper()

	f := newAutoFixture(t, nil)
	regionsSvc := regions.NewService(f.db)
	require.NoError(t, regionsSvc.SetOrgCustomRegions(t.Context(), f.org.UID,
		[]regions.RegionDefinition{{Slug: "office", Name: "Office"}}))

	f.listings = listingtask.Register(listingtask.Deps{
		DB: f.db, Tasks: f.tasks, Updater: f.checks, Promoter: f.discovery, Agents: regionsSvc,
	})
	f.discovery.SetListings(f.listings)
	f.checks.SetTaskCanceler(f.tasks)

	return f
}

// A second agent without the containers pauses the checks of a source any
// agent may list (the bug), and none of one that runs on its agent.
//
//nolint:paralleltest // AfterResult reaches the last server registered
func TestListingRunsOnTheChosenAgent(t *testing.T) {
	const key = "name:web/docker"

	for _, chosen := range []bool{true, false} {
		r := require.New(t)
		f := newOfficeFixture(t)
		umbrel, nas := f.officeAgent("umbrel"), f.officeAgent("nas")
		containers := map[string][]checkerdef.Finding{umbrel.UID: {ctr("web", auto())}}

		var runsOn *models.Agent
		if chosen {
			runsOn = umbrel
		}

		source := f.officeSource("docker-host", runsOn)
		r.Equal("umbrel", f.listFrom(source, containers, umbrel))
		r.Equal("umbrel", f.listFrom(source, containers, umbrel))

		created := f.promoted(source, key)
		r.True(created.Enabled)

		if chosen {
			r.Equal(umbrel.UID, *created.AgentUID, "an automatic check runs on the agent of its source")
		} else {
			r.Nil(created.AgentUID)
		}

		// nas is always first to ask.
		for range 4 {
			took := f.listFrom(source, containers, nas, umbrel)
			r.Equal(chosen, took == "umbrel")
		}

		r.Equal(chosen, f.promoted(source, key).Enabled)
	}
}

// Moving the source to another machine pauses nothing: its containers are not
// the ones the checks come from. Once the first machine lists again, a missing
// container counts from zero.
//
//nolint:paralleltest // AfterResult reaches the last server registered
func TestChangingTheAgentOfASourcePausesNothing(t *testing.T) {
	const key = "name:web/docker"

	r := require.New(t)
	f := newOfficeFixture(t)
	umbrel, nas := f.officeAgent("umbrel"), f.officeAgent("nas")
	containers := map[string][]checkerdef.Finding{
		umbrel.UID: {ctr("web", auto())}, nas.UID: {ctr("plex", auto())},
	}

	source := f.officeSource("docker-host", umbrel)
	f.listFrom(source, containers, umbrel)
	f.listFrom(source, containers, umbrel)

	// One miss before the move: the counter restarts.
	f.listFrom(source, map[string][]checkerdef.Finding{}, umbrel)
	r.Equal(1, f.rows(source)[key].MissedListings)

	runOn := func(agent *models.Agent) {
		_, err := f.checks.UpdateCheck(t.Context(), f.org.Slug, source.UID,
			&checks.UpdateCheckRequest{AgentUID: checks.OptionalString{Set: true, Value: &agent.UID}})
		r.NoError(err)
	}

	runOn(nas)
	r.Zero(f.rows(source)[key].MissedListings)

	for range 4 {
		r.Equal("nas", f.listFrom(source, containers, umbrel, nas))
	}

	web := f.promoted(source, key)
	r.True(web.Enabled)
	r.Equal(umbrel.UID, *web.AgentUID, "it keeps running on umbrel")
	r.Equal(nas.UID, *f.promoted(source, "name:plex/docker").AgentUID)

	runOn(umbrel)
	f.listFrom(source, containers, umbrel)
	f.listFrom(source, map[string][]checkerdef.Finding{}, umbrel)
	r.True(f.promoted(source, key).Enabled, "one miss")
	f.listFrom(source, map[string][]checkerdef.Finding{}, umbrel)
	r.False(f.promoted(source, key).Enabled, "followed again")
}

// A check promoted by hand inherits the agent of its source, and a store
// failure on the way never promotes to any agent instead.
//
//nolint:paralleltest // AfterResult reaches the last server registered
func TestPromotedByHandInheritsTheAgent(t *testing.T) {
	r := require.New(t)
	f := newOfficeFixture(t)
	umbrel := f.officeAgent("umbrel")
	f.officeAgent("nas")

	source := f.officeSource("docker-host", umbrel)
	f.listFrom(source, map[string][]checkerdef.Finding{umbrel.UID: {ctr("web", nil), ctr("db", nil)}}, umbrel)

	rows := f.rows(source)

	promote := func(key string) ([]checks.CheckResponse, error) {
		return f.discovery.PromoteChecks(t.Context(), f.org.UID, f.org.Slug,
			discovery.PromoteRequest{UIDs: []string{rows[key].UID}})
	}

	promoted, err := promote("name:web/docker")
	r.NoError(err)
	r.Len(promoted, 1)
	r.Equal(umbrel.UID, *f.check(promoted[0].UID).AgentUID)

	hook := testsupport.InstallFaults(f.db.DB())
	hook.Sweep(t, func(arm func()) {
		arm()
		_, _ = promote("name:db/port:8080/tcp")
	})
}
