package checkagent_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/checkagent"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/db/sqlite"
	"github.com/fclairamb/solidping/server/internal/testsupport"
)

type world struct {
	t   *testing.T
	db  *sqlite.Service
	org *models.Organization
}

func newWorld(t *testing.T) *world {
	t.Helper()
	r := require.New(t)

	dbSvc, err := sqlite.New(t.Context(), sqlite.Config{InMemory: true})
	r.NoError(err)
	r.NoError(dbSvc.Initialize(t.Context()))
	t.Cleanup(func() { _ = dbSvc.Close() })

	org := models.NewOrganization("acme", "Acme")
	r.NoError(dbSvc.CreateOrganization(t.Context(), org))

	return &world{t: t, db: dbSvc, org: org}
}

func (w *world) agent(name, region string, change func(*models.Agent)) *models.Agent {
	w.t.Helper()

	now := time.Now()
	agent := models.NewAgent(w.org.UID, region, name, "ed-"+uuid.NewString(), "age1", "fp")
	agent.LastSeenAt = &now

	if change != nil {
		change(agent)
	}

	_, err := w.db.DB().NewInsert().Model(agent).Exec(w.t.Context())
	require.NoError(w.t, err)

	return agent
}

func (w *world) check(slug, checkType string, agent *models.Agent, regions ...string) *models.Check {
	w.t.Helper()

	check := models.NewCheck(w.org.UID, slug, checkType)
	check.Regions = regions

	if agent != nil {
		check.AgentUID = &agent.UID
	}

	require.NoError(w.t, w.db.CreateCheck(w.t.Context(), check))

	return check
}

func offline(agent *models.Agent) {
	seen := time.Now().Add(-time.Hour)
	agent.LastSeenAt = &seen
}

func revoked(agent *models.Agent) { agent.Status = models.AgentStatusRevoked }

func deleted(agent *models.Agent) {
	now := time.Now()
	agent.Status = models.AgentStatusRevoked
	agent.DeletedAt = &now
}

// Only an online agent can take a run asked for now.
func TestAssertOnline(t *testing.T) {
	t.Parallel()

	w := newWorld(t)

	cases := map[string]struct {
		change func(*models.Agent)
		want   string
	}{
		"up":   {},
		"off":  {change: offline, want: `this check only runs on the agent "off", which is offline`},
		"rev":  {change: revoked, want: `this check only runs on the agent "rev", which is revoked`},
		"gone": {change: deleted, want: `this check only runs on the agent "gone", which is deleted`},
	}

	for name, tt := range cases {
		check := &models.Check{OrganizationUID: w.org.UID, AgentUID: &w.agent(name, "@office", tt.change).UID}
		err := checkagent.AssertOnline(t.Context(), w.db.DB(), check)

		if tt.want == "" {
			require.NoError(t, err)

			continue
		}

		var away *checkagent.NotOnlineError
		require.ErrorAs(t, err, &away)
		require.EqualError(t, err, tt.want)
	}

	missing := uuid.NewString()

	require.NoError(t, checkagent.AssertOnline(t.Context(), w.db.DB(), &models.Check{OrganizationUID: w.org.UID}))
	require.ErrorContains(t, checkagent.AssertOnline(t.Context(), w.db.DB(),
		&models.Check{OrganizationUID: w.org.UID, AgentUID: &missing}), "deleted")
}

// The dependents of a location: its own agents only, enabled checks only.
func TestDependents(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	ctx := t.Context()

	w := newWorld(t)
	umbrel := w.agent("umbrel", "@office", offline)
	old := w.agent("old", "@office", deleted)
	bistro := w.agent("bistro", "@paris", nil)
	w.agent("nas", "@office", nil)

	w.check("web", "docker", umbrel, "@office")
	w.check("cache", "docker", umbrel, "@office")
	w.check("legacy", "docker", old, "@office")
	w.check("menu", "docker", bistro, "@paris")

	paused := w.check("paused", "docker", umbrel, "@office")
	_, err := w.db.DB().NewUpdate().Model(paused).Set("enabled = ?", false).WherePK().Exec(ctx)
	r.NoError(err)

	dependents, err := checkagent.Dependents(ctx, w.db.DB(), w.org.UID, "@office")
	r.NoError(err)
	r.Len(dependents, 2)
	r.Equal("old", dependents[0].Agent.Name)
	r.Equal(1, dependents[0].Checks)
	r.Equal("umbrel", dependents[1].Agent.Name)
	r.Equal(2, dependents[1].Checks)

	all, err := checkagent.Counts(ctx, w.db.DB(), w.org.UID, false)
	r.NoError(err)
	r.Equal(3, all[umbrel.UID], "a paused check still needs moving")

	hook := testsupport.InstallFaults(w.db.DB())
	hook.Sweep(t, func(arm func()) {
		arm()

		_, _ = checkagent.Dependents(ctx, w.db.DB(), w.org.UID, "@office")
		_, _ = checkagent.LocalChecks(ctx, w.db.DB(), w.org.UID)
		_ = checkagent.AssertOnline(ctx, w.db.DB(), paused)
	})
}

// LocalChecks: the checks of a private location that look at their agent's
// machine while any agent may run them.
func TestLocalChecks(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	w := newWorld(t)
	umbrel := w.agent("umbrel", "@office", nil)

	web := w.check("web", "docker", nil, "@office")
	w.check("pinned", "docker", umbrel, "@office")
	w.check("site", "http", nil, "@office")
	w.check("cloud", "docker", nil, "eu-west-1")
	w.check("both", "docker", nil, "@office", "@paris")

	local, err := checkagent.LocalChecks(t.Context(), w.db.DB(), w.org.UID)
	r.NoError(err)
	r.Len(local, 1)
	r.Len(local["@office"], 1)
	r.Equal(web.UID, local["@office"][0].UID)
}
