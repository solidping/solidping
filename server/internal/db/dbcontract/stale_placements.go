package dbcontract

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// runStaleCheckPlacements checks that a stale check is listed with what tells
// whether its chosen agent can run it: the agent, the type and the sealed blob,
// read from the check itself, so a check without a job row has them too.
func runStaleCheckPlacements(t *testing.T, fix *fixture) {
	t.Helper()

	must := require.New(t)
	ctx := t.Context()
	svc := fix.svc

	// Its own organization: the other scenarios count the agents of the shared one.
	org := models.NewOrganization("acme-stale", "")
	must.NoError(svc.CreateOrganization(ctx, org))

	agent := models.NewAgent(org.UID, "@stale", "board", "ed-stale-placements", "age1stale", "fp")
	_, err := svc.DB().NewInsert().Model(agent).Exec(ctx)
	must.NoError(err)

	sealed := "envelope"
	chosen := models.NewCheck(org.UID, "stale-chosen", "ssh")
	chosen.AgentUID = &agent.UID
	chosen.ConfigSealed = &sealed
	must.NoError(svc.CreateCheck(ctx, chosen))

	anyAgent := models.NewCheck(org.UID, "stale-any", "http")
	must.NoError(svc.CreateCheck(ctx, anyAgent))

	for _, check := range []*models.Check{chosen, anyAgent} {
		_, err = svc.DB().NewDelete().Model((*models.CheckJob)(nil)).Where("check_uid = ?", check.UID).Exec(ctx)
		must.NoError(err)

		stored, getErr := svc.GetCheck(ctx, org.UID, check.UID)
		must.NoError(getErr)

		changed, markErr := svc.MarkCheckStale(ctx, check.UID, stored.Status, time.Now().Add(time.Hour), time.Now())
		must.NoError(markErr)
		must.True(changed)
	}

	placements, err := svc.ListStaleCheckPlacements(ctx)
	must.NoError(err)

	byCheck := make(map[string]models.StaleCheckPlacement, len(placements))
	for i := range placements {
		byCheck[placements[i].CheckUID] = placements[i]
	}

	got := byCheck[chosen.UID]
	must.NotNil(got.AgentUID)
	must.Equal(agent.UID, *got.AgentUID)
	must.Equal("ssh", got.CheckType)
	must.NotNil(got.ConfigSealed)
	must.Equal(sealed, *got.ConfigSealed)

	other := byCheck[anyAgent.UID]
	must.Equal("http", other.CheckType)
	must.Nil(other.AgentUID)
	must.Nil(other.ConfigSealed)

	must.NoError(svc.DeleteCheck(ctx, chosen.UID))
	must.NoError(svc.DeleteCheck(ctx, anyAgent.UID))
}
