package checks_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	agentcrypto "github.com/fclairamb/solidping/server/internal/agents"
	"github.com/fclairamb/solidping/server/internal/crypto/credentials"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/checks"
)

// Secrets are sealed to every active agent of the location, so a move keeps
// them; an agent enrolled since cannot open them yet and is reported, and
// typing them again fixes it.
func TestMovedChecksKeepTheirSealedSecrets(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	ctx := t.Context()

	svc, dbSvc, org := setupEncryptedChecksService(t)
	defineSealRegions(t, dbSvc, org.UID)

	umbrel, umbrelKeys := enrollAgentIn(t, dbSvc, org.UID, sealTestRegion)
	nas, nasKeys := enrollAgentIn(t, dbSvc, org.UID, sealTestRegion)

	req := checks.CreateCheckRequest{
		Name: "data", Slug: "data", Type: "postgresql", Regions: []string{sealTestRegion}, AgentUID: &umbrel.UID,
		Config: map[string]any{"host": "acme.test", "username": "sp", "password": "hunter2"},
	}
	created, err := svc.CreateCheck(ctx, org.Slug, req)
	r.NoError(err)
	r.NotContains(warningCodes(created.Warnings), checks.CodeAgentCannotReadSecrets)

	opens := func(keys *agentcrypto.AgentKeys) bool {
		stored, getErr := dbSvc.GetCheck(ctx, org.UID, created.UID)
		r.NoError(getErr)
		r.NotNil(stored.ConfigSealed)

		_, openErr := credentials.UnsealWithIdentity(keys.X25519Identity, *stored.ConfigSealed)

		return openErr == nil
	}

	move := func(from, to *models.Agent) *checks.MoveAgentChecksResponse {
		resp, moveErr := svc.MoveAgentChecks(ctx, org.Slug, from.UID,
			&checks.MoveAgentChecksRequest{ToAgentUID: checks.OptionalString{Set: true, Value: &to.UID}})
		r.NoError(moveErr)
		r.Equal(1, resp.Count)

		return resp
	}

	r.True(opens(umbrelKeys))
	r.True(opens(nasKeys), "sealed to the agents that do not run it too")
	r.Empty(move(umbrel, nas).CannotReadSecrets)
	r.True(opens(nasKeys))

	fresh, freshKeys := enrollAgentIn(t, dbSvc, org.UID, sealTestRegion)
	r.False(opens(freshKeys))

	moved := move(nas, fresh)
	r.Len(moved.CannotReadSecrets, 1)
	r.Equal(created.UID, moved.CannotReadSecrets[0].UID)

	got, err := svc.GetCheck(ctx, org.Slug, created.UID, checks.GetCheckOptions{})
	r.NoError(err)
	r.Contains(warningCodes(got.RegionWarnings), checks.CodeAgentCannotReadSecrets)

	validated, err := svc.ValidateCheck(ctx, org.Slug, &checks.ValidateCheckRequest{
		Type: "postgresql", Regions: []string{sealTestRegion}, AgentUID: &fresh.UID, ExcludeCheckUID: created.UID,
		Config: map[string]any{"host": "acme.test", "username": "sp"},
	})
	r.NoError(err)
	r.Contains(warningCodes(validated.Warnings), checks.CodeAgentCannotReadSecrets)

	validated, err = svc.ValidateCheck(ctx, org.Slug, &checks.ValidateCheckRequest{
		Type: "postgresql", Regions: []string{sealTestRegion}, AgentUID: &fresh.UID, ExcludeCheckUID: created.UID,
		Config: req.Config,
	})
	r.NoError(err)
	r.NotContains(warningCodes(validated.Warnings), checks.CodeAgentCannotReadSecrets)

	updated, err := svc.UpdateCheck(ctx, org.Slug, created.UID, &checks.UpdateCheckRequest{Config: &req.Config})
	r.NoError(err)
	r.NotContains(warningCodes(updated.Warnings), checks.CodeAgentCannotReadSecrets)
	r.True(opens(freshKeys))
}
