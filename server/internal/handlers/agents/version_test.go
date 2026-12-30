package agents_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	agentcrypto "github.com/fclairamb/solidping/server/internal/agents"
	"github.com/fclairamb/solidping/server/internal/db/models"
	handleragents "github.com/fclairamb/solidping/server/internal/handlers/agents"
	"github.com/fclairamb/solidping/server/internal/version"
)

// TestListAgentsSurfacesWorkerVersion is the end-to-end proof for spec
// 2026-08-19-07: a version reported on the agent's worker row (workers.version
// — the single source of truth, resolved via agentcrypto.WorkerSlug rather
// than a denormalized agents.version column) reaches AgentResponse.
func TestListAgentsSurfacesWorkerVersion(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	env := newSetup(t)
	ctx := t.Context()

	agent := models.NewAgent(env.org.UID, "@dc1", "reporting-agent", "ed1", "age1x", "fp1")
	_, err := env.dbSvc.DB().NewInsert().Model(agent).Exec(ctx)
	r.NoError(err)

	reported := "0.17.0"
	_, err = env.dbSvc.RegisterOrUpdateWorker(ctx, &models.Worker{
		UID: agent.UID, Slug: agentcrypto.WorkerSlug(agent.UID),
		Name: "agent:" + agent.Name, Version: &reported,
	})
	r.NoError(err)

	list, err := env.svc.ListAgents(ctx, env.org.Slug)
	r.NoError(err)
	r.Len(list.Data, 1)
	r.NotNil(list.Data[0].Version)
	r.Equal(reported, *list.Data[0].Version)
}

// TestListAgentsUnreportedVersionIsNilNotEmpty: an agent whose worker row
// exists but has never reported a version (nil column — never sent a claim
// frame yet) must surface as a nil Version, i.e. "unknown" — the direct
// regression guard for the tri-state discipline the spec calls out: NULL must
// never render as drifted.
func TestListAgentsUnreportedVersionIsNilNotEmpty(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	env := newSetup(t)
	ctx := t.Context()

	agent := models.NewAgent(env.org.UID, "@dc1", "silent-agent", "ed1", "age1x", "fp1")
	_, err := env.dbSvc.DB().NewInsert().Model(agent).Exec(ctx)
	r.NoError(err)

	_, err = env.dbSvc.RegisterOrUpdateWorker(ctx, &models.Worker{
		UID: agent.UID, Slug: agentcrypto.WorkerSlug(agent.UID), Name: "agent:" + agent.Name,
	})
	r.NoError(err)

	list, err := env.svc.ListAgents(ctx, env.org.Slug)
	r.NoError(err)
	r.Len(list.Data, 1)
	r.Nil(list.Data[0].Version)
}

// TestListAgentsMissingWorkerRowIsNilVersion: an agent record that (for
// whatever reason) has no matching worker row yet must not error the whole
// listing — version is advisory-only, so a resolution miss degrades to
// unknown, exactly like "never reported".
func TestListAgentsMissingWorkerRowIsNilVersion(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	env := newSetup(t)
	ctx := t.Context()

	agent := models.NewAgent(env.org.UID, "@dc1", "orphan-agent", "ed1", "age1x", "fp1")
	_, err := env.dbSvc.DB().NewInsert().Model(agent).Exec(ctx)
	r.NoError(err)

	list, err := env.svc.ListAgents(ctx, env.org.Slug)
	r.NoError(err)
	r.Len(list.Data, 1)
	r.Nil(list.Data[0].Version)
}

// TestListAgentsSurfacesVersionPin: an agent pinned with
// SP_AGENT_IGNORE_VERSION_DRIFT (workers.version_pinned) is reported as such,
// on the org view and the fleet view (spec 2026-11-22-04).
func TestListAgentsSurfacesVersionPin(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	env := newSetup(t)
	ctx := t.Context()

	agent := models.NewAgent(env.org.UID, "@dc1", "pinned-agent", "ed1", "age1x", "fp1")
	_, err := env.dbSvc.DB().NewInsert().Model(agent).Exec(ctx)
	r.NoError(err)

	reported := "0.17.0"
	worker, err := env.dbSvc.RegisterOrUpdateWorker(ctx, &models.Worker{
		UID: agent.UID, Slug: agentcrypto.WorkerSlug(agent.UID),
		Name: "agent:" + agent.Name, Version: &reported,
	})
	r.NoError(err)

	list, err := env.svc.ListAgents(ctx, env.org.Slug)
	r.NoError(err)
	r.Len(list.Data, 1)
	r.False(list.Data[0].VersionPinned, "not pinned by default")

	_, err = env.dbSvc.DB().NewUpdate().Model((*models.Worker)(nil)).
		Set("version_pinned = ?", true).Where("uid = ?", worker.UID).Exec(ctx)
	r.NoError(err)

	list, err = env.svc.ListAgents(ctx, env.org.Slug)
	r.NoError(err)
	r.True(list.Data[0].VersionPinned)

	fleet, err := env.svc.ListAllAgents(ctx)
	r.NoError(err)
	r.Len(fleet.Data, 1)
	r.True(fleet.Data[0].VersionPinned)
}

// TestListAgentsFlagsUnsupportedVersion: a version below
// agentcrypto.MinSupportedAgentVersion surfaces versionSupported=false; a newer
// one and an unreported one stay supported (unknown is never unsupported).
func TestListAgentsFlagsUnsupportedVersion(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	env := newSetup(t)
	ctx := t.Context()

	for name, reported := range map[string]*string{
		"old-agent": ptr("0.1.0"), "new-agent": ptr("99.0.0"), "silent-agent": nil,
	} {
		agent := models.NewAgent(env.org.UID, "@dc1", name, "ed-"+name, "age-"+name, "fp-"+name)
		_, err := env.dbSvc.DB().NewInsert().Model(agent).Exec(ctx)
		r.NoError(err)

		_, err = env.dbSvc.RegisterOrUpdateWorker(ctx, &models.Worker{
			UID: agent.UID, Slug: agentcrypto.WorkerSlug(agent.UID), Name: "agent:" + agent.Name, Version: reported,
		})
		r.NoError(err)
	}

	list, err := env.svc.ListAgents(ctx, env.org.Slug)
	r.NoError(err)
	r.Len(list.Data, 3)

	for _, item := range list.Data {
		r.Equal(item.Name != "old-agent", item.VersionSupported, item.Name)
	}
}

// TestListAgentsFlagsOutdatedVersion: below agentcrypto.MinAgentVersion, or
// never reported, is outdated (issue #1177 part A); a dev server flags nothing.
//
//nolint:paralleltest // mutates version.Version
func TestListAgentsFlagsOutdatedVersion(t *testing.T) {
	saved := version.Version

	t.Cleanup(func() { version.Version = saved })

	r := require.New(t)
	env := newSetup(t)
	ctx := t.Context()

	for name, reported := range map[string]*string{
		"old-agent": ptr("0.1.0"), "new-agent": ptr("99.0.0"), "silent-agent": nil,
	} {
		agent := models.NewAgent(env.org.UID, "@dc1", name, "ed-"+name, "age-"+name, "fp-"+name)
		_, err := env.dbSvc.DB().NewInsert().Model(agent).Exec(ctx)
		r.NoError(err)

		_, err = env.dbSvc.RegisterOrUpdateWorker(ctx, &models.Worker{
			UID: agent.UID, Slug: agentcrypto.WorkerSlug(agent.UID), Name: "agent:" + agent.Name, Version: reported,
		})
		r.NoError(err)
	}

	version.Version = "100.0.0"

	list, err := env.svc.ListAgents(ctx, env.org.Slug)
	r.NoError(err)
	r.Len(list.Data, 3)

	for _, item := range list.Data {
		r.Equal(item.Name != "new-agent", item.Outdated, item.Name)
		r.Equal(agentcrypto.MinAgentVersion, item.MinVersion)
	}

	fleet, err := env.svc.ListAllAgents(ctx)
	r.NoError(err)

	for _, item := range fleet.Data {
		r.Equal(item.Name != "new-agent", item.Outdated, item.Name)
	}

	version.Version = "dev"

	list, err = env.svc.ListAgents(ctx, env.org.Slug)
	r.NoError(err)

	for _, item := range list.Data {
		r.False(item.Outdated, item.Name)
	}
}

func ptr(s string) *string { return &s }

// TestListAgentsSurfacesRuntimeAndSelfUpdate: the runtime report on the
// workers row reaches the listing, and an agent the rolling upgrade asked
// that is still on its old version is flagged upgradeIgnored (spec
// 2026-12-01-05).
func TestListAgentsSurfacesRuntimeAndSelfUpdate(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	env := newSetup(t)
	ctx := t.Context()

	agent := models.NewAgent(env.org.UID, "@dc1", "docker-agent", "ed1", "age1x", "fp1")
	_, err := env.dbSvc.DB().NewInsert().Model(agent).Exec(ctx)
	r.NoError(err)

	reported := "0.17.0"
	worker, err := env.dbSvc.RegisterOrUpdateWorker(ctx, &models.Worker{
		UID: agent.UID, Slug: agentcrypto.WorkerSlug(agent.UID),
		Name: "agent:" + agent.Name, Version: &reported,
	})
	r.NoError(err)

	list, err := env.svc.ListAgents(ctx, env.org.Slug)
	r.NoError(err)
	r.Nil(list.Data[0].Runtime, "never reported")
	r.False(list.Data[0].SelfUpdated)
	r.False(list.Data[0].UpgradeIgnored)

	_, err = env.dbSvc.DB().NewUpdate().Model((*models.Worker)(nil)).
		Set("agent_runtime = ?", "docker").Set("self_updated = ?", true).Set("image_version = ?", "0.16.0").
		Where("uid = ?", worker.UID).Exec(ctx)
	r.NoError(err)

	_, err = env.dbSvc.DB().NewRaw(
		"INSERT INTO agent_upgrade_candidates (agent_uid, region_key, target_version, attempts, seen_at, created_at) "+
			"VALUES (?, ?, ?, ?, ?, ?)",
		agent.UID, "dc1", "0.18.0", 1, time.Now().UTC(), time.Now().UTC()).Exec(ctx)
	r.NoError(err)

	list, err = env.svc.ListAgents(ctx, env.org.Slug)
	r.NoError(err)
	r.Equal("docker", *list.Data[0].Runtime)
	r.True(list.Data[0].SelfUpdated)
	r.Equal("0.16.0", *list.Data[0].ImageVersion)
	r.True(list.Data[0].UpgradeIgnored, "asked for 0.18.0, still on 0.17.0")

	fleet, err := env.svc.ListAllAgents(ctx)
	r.NoError(err)
	r.True(fleet.Data[0].UpgradeIgnored)
	r.Equal("docker", *fleet.Data[0].Runtime)
	r.Nil(fleet.Data[0].System, "no system info reported")

	_, err = env.dbSvc.DB().NewUpdate().Model((*models.Worker)(nil)).
		Set("agent_system = ?", &models.AgentSystem{OS: "linux", Arch: "arm64", Kernel: "6.1.0", CPUs: 8}).
		Where("uid = ?", worker.UID).Exec(ctx)
	r.NoError(err)

	list, err = env.svc.ListAgents(ctx, env.org.Slug)
	r.NoError(err)
	r.Equal(&handleragents.AgentSystem{OS: "linux", Arch: "arm64", Kernel: "6.1.0", CPUs: 8}, list.Data[0].System)

	fleet, err = env.svc.ListAllAgents(ctx)
	r.NoError(err)
	r.Equal("linux", fleet.Data[0].System.OS)
	r.Nil(fleet.Data[0].System.Wrapper, "no wrapper reported")

	r.Nil(list.Data[0].StartedAt, "no start reported")

	startedAt := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	_, err = env.dbSvc.DB().NewUpdate().Model((*models.Worker)(nil)).
		Set("started_at = ?", startedAt).Set("start_reason = ?", models.StartReasonCrash).
		Where("uid = ?", worker.UID).Exec(ctx)
	r.NoError(err)

	list, err = env.svc.ListAgents(ctx, env.org.Slug)
	r.NoError(err)

	fleet, err = env.svc.ListAllAgents(ctx)
	r.NoError(err)

	for _, item := range []handleragents.AgentResponse{list.Data[0], fleet.Data[0]} {
		r.WithinDuration(startedAt, *item.StartedAt, 0)
		r.Equal(models.StartReasonCrash, *item.StartReason)
	}

	// A wrapping app (spec 2026-12-09-02) shows up as its own block.
	_, err = env.dbSvc.DB().NewUpdate().Model((*models.Worker)(nil)).
		Set("agent_system = ?", &models.AgentSystem{
			OS: "android", Arch: "arm64", OSName: "Android 14",
			Wrapper: models.AgentWrapper{Name: "android", Version: "0.2.1"},
		}).
		Where("uid = ?", worker.UID).Exec(ctx)
	r.NoError(err)

	list, err = env.svc.ListAgents(ctx, env.org.Slug)
	r.NoError(err)
	r.Equal(&handleragents.AgentWrapper{Name: "android", Version: "0.2.1"}, list.Data[0].System.Wrapper)

	_, err = env.dbSvc.DB().NewUpdate().Model((*models.Worker)(nil)).
		Set("version = ?", "0.18.0").Where("uid = ?", worker.UID).Exec(ctx)
	r.NoError(err)

	list, err = env.svc.ListAgents(ctx, env.org.Slug)
	r.NoError(err)
	r.False(list.Data[0].UpgradeIgnored, "now on the target version")
}

// The local network access an agent reported is on both agent lists, null
// until it reports it (spec 2026-12-27-04).
func TestListAgentsSurfacesLANAccess(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	env := newSetup(t)
	ctx := t.Context()

	agent := models.NewAgent(env.org.UID, "@dc1", "lan-agent", "ed1", "age1x", "fp1")
	_, err := env.dbSvc.DB().NewInsert().Model(agent).Exec(ctx)
	r.NoError(err)

	worker, err := env.dbSvc.RegisterOrUpdateWorker(ctx, &models.Worker{
		UID: agent.UID, Slug: agentcrypto.WorkerSlug(agent.UID), Name: "agent:" + agent.Name,
	})
	r.NoError(err)

	check := func(want *models.AgentLANAccess) {
		list, listErr := env.svc.ListAgents(ctx, env.org.Slug)
		r.NoError(listErr)
		r.Equal(want, list.Data[0].LANAccess)

		fleet, fleetErr := env.svc.ListAllAgents(ctx)
		r.NoError(fleetErr)
		r.Equal(want, fleet.Data[0].LANAccess)
	}

	check(nil)

	access := &models.AgentLANAccess{Mode: "list", Networks: []string{"192.168.1.0/24"}}
	_, err = env.dbSvc.DB().NewUpdate().Model((*models.Worker)(nil)).
		Set("agent_lan_access = ?", access).Where("uid = ?", worker.UID).Exec(ctx)
	r.NoError(err)

	check(access)
}

// TestListAgentsSurfacesSharedIdentity: set while two live processes use the
// agent's keys (spec 2026-12-30-01), null once one of them is gone.
func TestListAgentsSurfacesSharedIdentity(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	env := newSetup(t)
	ctx := t.Context()
	bunDB := env.dbSvc.DB()

	agent := models.NewAgent(env.org.UID, "@dc1", "copied-agent", "ed1", "age1x", "fp1")
	_, err := bunDB.NewInsert().Model(agent).Exec(ctx)
	r.NoError(err)

	secondSeen := time.Now().Add(-3 * time.Minute).UTC().Truncate(time.Millisecond)

	for bootID, firstSeen := range map[string]time.Time{"boot-1": secondSeen.Add(-time.Hour), "boot-2": secondSeen} {
		_, err = bunDB.NewInsert().Model(&models.AgentBoot{
			AgentUID: agent.UID, BootID: bootID, FirstSeenAt: firstSeen, LastSeenAt: time.Now().UTC(),
		}).Exec(ctx)
		r.NoError(err)
	}

	shared := func() []*time.Time {
		list, listErr := env.svc.ListAgents(ctx, env.org.Slug)
		r.NoError(listErr)
		r.Len(list.Data, 1)

		fleet, fleetErr := env.svc.ListAllAgents(ctx)
		r.NoError(fleetErr)
		r.Len(fleet.Data, 1)

		return []*time.Time{list.Data[0].IdentitySharedSince, fleet.Data[0].IdentitySharedSince}
	}

	for _, since := range shared() {
		r.NotNil(since)
		r.WithinDuration(secondSeen, *since, 0)
	}

	_, err = bunDB.NewUpdate().Model((*models.AgentBoot)(nil)).
		Set("last_seen_at = ?", time.Now().Add(-6*time.Minute).UTC()).
		Where("boot_id = ?", "boot-1").Exec(ctx)
	r.NoError(err)

	for _, since := range shared() {
		r.Nil(since, "one of the two processes is gone")
	}

	_, err = bunDB.NewDropTable().Model((*models.AgentBoot)(nil)).Exec(ctx)
	r.NoError(err)
	_, err = env.svc.ListAgents(ctx, env.org.Slug)
	r.Error(err)
	_, err = env.svc.ListAllAgents(ctx)
	r.Error(err)
}
