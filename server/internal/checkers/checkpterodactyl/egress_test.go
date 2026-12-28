package checkpterodactyl

import (
	"net/netip"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/egress"
)

func agentGuard(networks ...string) *egress.Guard {
	prefixes := make([]netip.Prefix, 0, len(networks))
	for _, network := range networks {
		prefixes = append(prefixes, netip.MustParsePrefix(network))
	}

	return egress.New(false, egress.WithAgentPolicy(prefixes, true))
}

// A restricted agent that may not reach the panel fails the listing: an empty
// one would mean that every server was removed, and pause their checks.
func TestDiscoverPanelRefusedOnRestrictedAgent(t *testing.T) {
	t.Parallel()

	for _, allServers := range []bool{false, true} {
		r := require.New(t)
		panel := newFakePanel(t, running())
		cfg := &PterodactylConfig{URL: panel.URL, APIKey: testKey, AllServers: allServers}
		ctx, rec := egress.WithRecorder(egress.WithGuard(t.Context(), agentGuard("192.168.1.0/24")))

		findings, err := (&PterodactylChecker{}).Discover(ctx, cfg, "")
		r.Nil(findings)

		var denied *egress.DeniedError

		r.ErrorAs(err, &denied)
		r.Contains(err.Error(), "SP_AGENT_ALLOWED_NETWORKS")
		r.NotNil(rec.Denied())
	}
}

// An agent that may reach the panel says which game addresses it may not.
func TestDiscoverTellsRefusedGameAddresses(t *testing.T) {
	t.Parallel()

	refused, allowed, public := running(), running(), running()
	refused.uuid, refused.ip = "u-refused", "10.0.5.10"
	allowed.uuid, allowed.ip = "u-allowed", "192.168.1.20"
	public.uuid, public.ip = "u-public", "203.0.113.10"
	panel := newFakePanel(t, refused, allowed, public)

	list := func(guard *egress.Guard) []checkerdef.Finding {
		ctx, rec := egress.WithRecorder(egress.WithGuard(t.Context(), guard))

		findings, err := (&PterodactylChecker{}).Discover(ctx, &PterodactylConfig{URL: panel.URL, APIKey: testKey}, "")
		require.NoError(t, err)
		require.Len(t, findings.Items, 3)
		require.Nil(t, rec.Denied(), "the listing itself was not refused")

		return findings.Items
	}

	restricted := list(agentGuard("127.0.0.0/8", "192.168.1.0/24"))
	require.Equal(t, []any{"10.0.5.10"}, restricted[0].Facts[FactRefusedIPs])
	require.NotContains(t, restricted[1].Facts, FactRefusedIPs)
	require.NotContains(t, restricted[2].Facts, FactRefusedIPs)

	for _, item := range list(egress.New(true)) {
		require.NotContains(t, item.Facts, FactRefusedIPs)
	}
}
