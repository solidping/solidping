package checks_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/checks"
	"github.com/fclairamb/solidping/server/internal/regions"
)

// addLocation creates the private location @home, and returns the uid of its
// monitor: what a check names as its tunnel to go through it.
func (w *placementWorld) addLocation(t *testing.T) string {
	t.Helper()

	ctx := t.Context()
	require.NoError(t, regions.NewService(w.db).SetOrgCustomRegions(ctx, w.org.UID, []regions.RegionDefinition{
		{Slug: "home", Name: "Home"},
	}))

	monitor, err := w.svc.EnsurePrivateLocationMonitor(ctx, w.org.UID, "home")
	require.NoError(t, err)

	return monitor.UID
}

// addPlatformAgent makes the checks of a cloud region run on an agent.
func (w *placementWorld) addPlatformAgent(t *testing.T, region string) {
	t.Helper()

	agent := models.NewSystemAgent(region, region, "ed-"+region, "x-"+region, "fp-"+region)
	_, err := w.db.DB().NewInsert().Model(agent).Exec(t.Context())
	require.NoError(t, err)
}

func throughHome(monitorUID string, pinned ...string) checks.CreateCheckRequest {
	return checks.CreateCheckRequest{
		Type: "tcp", Regions: pinned,
		Config: map[string]any{
			"host": "nas.lan", "port": 445, checkerdef.TunnelCheckUIDConfigKey: monitorUID,
		},
	}
}

// A check that goes through a private location runs on a server: a region whose
// checks run on an agent is refused, and never chosen.
func TestCheckThroughAPrivateLocation(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx := t.Context()
	world := newPlacementWorld(t, 0, "gravelines", "lauterbourg", "paris")
	world.addPlatformAgent(t, "gravelines")

	home := world.addLocation(t)

	placed := world.create(t, throughHome(home))
	r.Equal(models.PlacementAuto, placed.Placement)
	r.ElementsMatch([]string{"lauterbourg", "paris"}, placed.Regions, "gravelines comes first for any other check")
	r.Contains(world.create(t, checks.CreateCheckRequest{Name: "direct"}).Regions, "gravelines")

	pinned := throughHome(home, "paris")
	pinned.Name = "pinned"
	r.Equal([]string{"paris"}, world.create(t, pinned).Regions)

	for _, region := range []string{"@home", "gravelines"} {
		_, err := world.svc.CreateCheck(ctx, world.org.Slug, throughHome(home, region))
		configErr := checkerdef.IsConfigError(err)
		r.NotNil(configErr, "%v", err)
		r.Equal(checkerdef.TunnelCheckUIDConfigKey, configErr.Parameter)
		r.Contains(err.Error(), region)
	}

	// The monitor cannot go before the checks that use it.
	r.ErrorIs(world.svc.DeleteCheck(ctx, world.org.Slug, home), checks.ErrTunnelInUse)

	dependents, err := world.svc.PrivateLocationDependents(ctx, world.org.UID, "home")
	r.NoError(err)
	r.Len(dependents, 2)
}

// A bastion inside the location: the check goes through both.
func TestBastionBehindAPrivateLocation(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	world := newPlacementWorld(t, 0, "gravelines", "paris")
	world.addPlatformAgent(t, "gravelines")

	bastion := world.create(t, checks.CreateCheckRequest{
		Name: "bastion", Type: "ssh",
		Config: map[string]any{
			"host": "bastion.lan", "expected_fingerprint": testFingerprint,
			checkerdef.TunnelCheckUIDConfigKey: world.addLocation(t),
		},
	})
	r.NotContains(bastion.Regions, "gravelines")

	database := throughHome(bastion.UID)
	r.NotContains(world.create(t, database).Regions, "gravelines")
}

// The outage of a region does not move the check to a region it cannot run in.
func TestReplacementOfACheckThroughAPrivateLocation(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx := t.Context()
	world := newPlacementWorld(t, 0, "gravelines", "lauterbourg", "paris")
	world.addPlatformAgent(t, "gravelines")

	one := 1
	req := throughHome(world.addLocation(t))
	req.RegionCount = &one
	req.RegionPool = []string{"gravelines", "paris"}

	created := world.create(t, req)
	r.Equal([]string{"paris"}, created.Regions)

	changes, err := world.svc.ReplaceAutoChecks(ctx, checks.ReplacementRequest{
		Region: "paris", CheckUIDs: []string{created.UID}, Healthy: map[string]bool{"gravelines": true}, Reason: "dark",
	})
	r.NoError(err)
	r.Empty(changes)
}
