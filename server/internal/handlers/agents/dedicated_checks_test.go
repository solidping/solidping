package agents_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/regions"
	"github.com/fclairamb/solidping/server/internal/testsupport"
)

// The agent list counts the checks that only run on each agent, keeps a
// deleted agent as long as it has some, and the locations list the local
// checks any agent may run (spec 2026-12-28-01).
func TestAgentsListTheirDedicatedChecks(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	ctx := t.Context()

	s := newSetup(t)
	r.NoError(regions.NewService(s.dbSvc).SetOrgCustomRegions(ctx, s.org.UID, []regions.RegionDefinition{
		{Slug: "office", Name: "Office"},
	}))

	umbrel := addRegionAgent(t, s, "umbrel", "age1umbrel")
	old := addRegionAgent(t, s, "old", "age1old")
	unused := addRegionAgent(t, s, "unused", "age1unused")

	office := "@office"
	_, err := s.dbSvc.DB().NewUpdate().Model((*models.Agent)(nil)).Set("region = ?", office).Where("1 = 1").Exec(ctx)
	r.NoError(err)

	check := func(slug string, agent *models.Agent) *models.Check {
		row := models.NewCheck(s.org.UID, slug, "docker")
		row.Regions = []string{office}

		if agent != nil {
			row.AgentUID = &agent.UID
		}

		r.NoError(s.dbSvc.CreateCheck(ctx, row))

		return row
	}

	check("web", umbrel)
	check("cache", umbrel)
	legacy := check("legacy", old)
	loose := check("loose", nil)

	for _, agent := range []*models.Agent{old, unused} {
		_, err = s.dbSvc.DB().NewUpdate().Model((*models.Agent)(nil)).
			Set("status = ?", models.AgentStatusRevoked).Set("deleted_at = ?", time.Now()).
			Where("uid = ?", agent.UID).Exec(ctx)
		r.NoError(err)
	}

	listed := func(dedicated int) map[string]string {
		list, listErr := s.svc.ListAgents(ctx, "acme")
		r.NoError(listErr)

		out := map[string]string{}

		for i := range list.Data {
			out[list.Data[i].Name] = list.Data[i].Status

			if list.Data[i].Name == "umbrel" {
				r.Equal(dedicated, list.Data[i].DedicatedChecks)
			}
		}

		return out
	}

	got := listed(2)
	r.Equal("deleted", got["old"])
	r.NotContains(got, "unused")

	locations, err := s.svc.ListPrivateRegions(ctx, "acme")
	r.NoError(err)
	r.Len(locations.Data, 1)
	r.Len(locations.Data[0].LocalChecks, 1)
	r.Equal(loose.UID, locations.Data[0].LocalChecks[0].UID)

	_, err = s.dbSvc.DB().NewUpdate().Model((*models.Check)(nil)).
		Set("agent_uid = ?", umbrel.UID).Where("uid = ?", legacy.UID).Exec(ctx)
	r.NoError(err)
	r.NotContains(listed(3), "old", "its last check was moved")

	hook := testsupport.InstallFaults(s.dbSvc.DB())
	hook.Sweep(t, func(arm func()) {
		arm()

		_, _ = s.svc.ListAgents(ctx, "acme")
		_, _ = s.svc.ListPrivateRegions(ctx, "acme")
	})
}
