package agentws_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	agentcrypto "github.com/fclairamb/solidping/server/internal/agents"
	"github.com/fclairamb/solidping/server/internal/crypto/credentials"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/paramkeys"
)

// Issue #1885: the parameters a check references reach an organization's own
// agent in an envelope of their own. The server cannot open the secrets sealed
// for the agent, so it goes by the names recorded next to them.

const orgCommunity = "acme-community-42"

func (e *env) setParam(key, value string) {
	e.t.Helper()

	require.NoError(e.t, e.dbSvc.SetOrgParameter(e.t.Context(), e.org.UID, paramkeys.StorageKey(key), value, true))
}

// createSealedSNMPCheck stores an snmp check whose community references a
// parameter, sealed to the agent.
func (e *env) createSealedSNMPCheck(recipient string, refs ...string) *models.Check {
	e.t.Helper()
	r := require.New(e.t)

	sealed, err := credentials.SealForRecipients(
		[]string{recipient}, map[string]any{"community": "${param:snmp_community}"})
	r.NoError(err)

	sealed, err = credentials.MarkSealedParamRefs(sealed, refs)
	r.NoError(err)

	check := models.NewCheck(e.org.UID, "nas", "snmp")
	check.Config = models.JSONMap{"host": "nas.acme.com", "oid": "1.3.6.1.2.1.1.3.0"}
	check.ConfigSealed = &sealed
	check.Regions = []string{testRegion}
	check.ConfirmationPeriodSeconds = 0
	r.NoError(e.dbSvc.CreateCheck(e.t.Context(), check))

	return check
}

func paramsClaim(caps ...string) agentcrypto.ClientFrame {
	return agentcrypto.ClientFrame{
		Type: agentcrypto.MsgTypeClaim, ID: "c1", MaxJobs: 5,
		Capabilities: append([]string{"ipv4"}, caps...),
	}
}

func TestParamsSentSealedToAnOrgAgent(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	e := newEnv(t)

	e.setParam("snmp_community", orgCommunity)
	e.setParam("host", "db.acme.com")
	e.setParam("unused", "acme-unused-value")

	ws, keys, _ := e.enroll(e.mintToken(), "dc1-agent")

	secret := e.createSealedSNMPCheck(keys.X25519Recipient, "snmp_community")
	public := e.createConfigCheck("public-ref", models.JSONMap{"url": "https://${param:host}/health"})
	plain := e.createConfigCheck("plain", models.JSONMap{"url": "https://acme.com"})

	resp := roundTrip(t, ws, paramsClaim(agentcrypto.ParamsCapability))
	r.Len(resp.Jobs, 3)
	r.NotContains(jsonOf(t, resp), orgCommunity, "no value crosses in clear")
	r.NotContains(jsonOf(t, resp), "db.acme.com")

	want := map[string]map[string]any{
		secret.UID: {"snmp_community": orgCommunity},
		public.UID: {"host": "db.acme.com"},
	}

	for i := range resp.Jobs {
		job := &resp.Jobs[i]
		if job.CheckUID == plain.UID {
			r.Nil(job.ParamsSealed)

			continue
		}

		r.NotNil(job.ParamsSealed)

		got, err := credentials.UnsealWithIdentity(keys.X25519Identity, *job.ParamsSealed)
		r.NoError(err)
		r.Equal(want[job.CheckUID], got, "only the referenced parameters are sent")
	}

	// A result echoing a value referenced only inside the sealed secrets is
	// stored masked.
	frame := agentcrypto.ClientFrame{
		Type: agentcrypto.MsgTypeResult, ID: "r1", JobUID: jobUID(resp.Jobs, secret.UID),
		Status: int(models.ResultStatusDown),
		Output: map[string]any{"error": "no answer to community " + orgCommunity},
	}
	r.Equal(agentcrypto.MsgTypeAck, roundTrip(t, ws, frame).Type)
	r.Equal("no answer to community ***", e.storedResult(secret.UID).Output["error"])
}

func TestParamsJobDroppedWithAReason(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		caps []string
		seed bool
		want string
	}{
		{name: "agent too old", seed: true, want: "this agent does not support parameters"},
		{
			name: "missing parameter", caps: []string{agentcrypto.ParamsCapability},
			want: "unresolved secret reference: param:snmp_community",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := require.New(t)
			e := newEnv(t)

			if tc.seed {
				e.setParam("snmp_community", orgCommunity)
			}

			ws, keys, _ := e.enroll(e.mintToken(), "dc1-agent")
			check := e.createSealedSNMPCheck(keys.X25519Recipient, "snmp_community")

			r.Empty(roundTrip(t, ws, paramsClaim(tc.caps...)).Jobs)

			got := e.storedResult(check.UID)
			r.Equal(int(models.ResultStatusError), *got.Status)
			r.Contains(got.Output["error"], tc.want)
		})
	}
}
