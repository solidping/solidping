package regions_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/regions"
	"github.com/fclairamb/solidping/server/internal/testsupport"
)

// A private location lists its active agents, which is what the "Run on"
// setting of the check form reads (spec 2026-12-28-01).
func TestPrivateLocationsListTheirAgents(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	ctx := t.Context()

	svc, dbSvc, org := newRegionAPI(t)
	r.NoError(regions.NewService(dbSvc).SetOrgCustomRegions(ctx, org.UID, []regions.RegionDefinition{
		{Slug: "office", Name: "Office"},
	}))

	insert := func(name, status string, seen time.Time) {
		agent := models.NewAgent(org.UID, "@office", name, "ed-"+name, "age1", "fp")
		agent.Status = status
		agent.LastSeenAt = &seen
		_, err := dbSvc.DB().NewInsert().Model(agent).Exec(ctx)
		r.NoError(err)
	}

	insert("umbrel", models.AgentStatusActive, time.Now())
	insert("nas", models.AgentStatusActive, time.Now().Add(-time.Hour))
	insert("old", models.AgentStatusRevoked, time.Now())

	list, err := svc.ListOrgRegions(ctx, org.Slug)
	r.NoError(err)

	online := map[string]bool{}

	for i := range list.Data {
		if list.Data[i].Slug != "@office" {
			r.Empty(list.Data[i].Agents)

			continue
		}

		for _, agent := range list.Data[i].Agents {
			online[agent.Name] = agent.Online
		}
	}

	r.Equal(map[string]bool{"umbrel": true, "nas": false}, online)

	hook := testsupport.InstallFaults(dbSvc.DB())
	hook.Sweep(t, func(arm func()) {
		arm()

		_, _ = svc.ListOrgRegions(ctx, org.Slug)
	})
}
