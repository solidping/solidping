package config

import (
	"log/slog"
	"net/netip"
	"testing"

	"github.com/stretchr/testify/require"
)

// SP_AGENT_ALLOWED_NETWORKS is checked at startup (spec 2026-12-27-04): "all",
// "none" or masked prefixes, and the error names the bad entry.
func TestValidateAgentAllowedNetworks(t *testing.T) {
	tests := []struct {
		name  string
		raw   string
		mode  LANAccessMode
		nets  []string
		wrong string
	}{
		{name: "unset", mode: LANAccessDefaultAll},
		{name: "blank is unset", raw: "  ", mode: LANAccessDefaultAll},
		{name: "all", raw: "all", mode: LANAccessAll},
		{name: "none", raw: " none ", mode: LANAccessNone},
		{
			name: "list", raw: "192.168.1.0/24, 10.0.5.10/32,fd00:1::/64,",
			mode: LANAccessList, nets: []string{"192.168.1.0/24", "10.0.5.10/32", "fd00:1::/64"},
		},
		{name: "loopback can be listed", raw: "127.0.0.0/8", mode: LANAccessList, nets: []string{"127.0.0.0/8"}},
		{name: "all with a network", raw: "10.0.0.0/8,all", wrong: `"all"`},
		{name: "none with a network", raw: "none,10.0.0.0/8", wrong: `"none"`},
		{
			name: "host bits", raw: "10.0.0.0/8,192.168.1.5/24",
			wrong: `"192.168.1.5/24" has host bits set (use 192.168.1.0/24)`,
		},
		{name: "no prefix length", raw: "192.168.1.5", wrong: `"192.168.1.5"`},
		{name: "4-in-6", raw: "::ffff:10.0.0.0/120", wrong: `"::ffff:10.0.0.0/120"`},
		{name: "garbage", raw: "lan", wrong: `"lan"`},
		{name: "separators only", raw: " , ", wrong: `""`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := require.New(t)

			t.Setenv(EnvAgentAllowedNetworks, tt.raw)

			cfg := &Config{Node: NodeConfig{Role: NodeRoleAgent, Name: "test-node"}}
			cfg.Agent.ServerURL = "https://example.com"
			applyAgentAllowedNetworksEnv(&cfg.Agent)

			access := cfg.AgentLANAccess()

			if tt.wrong != "" {
				err := cfg.validateNodeConfig()
				r.ErrorIs(err, ErrInvalidAllowedNetworks)
				r.ErrorContains(err, tt.wrong)
				r.Equal(LANAccessNone, access.Mode, "an invalid setting opens nothing")

				return
			}

			r.NoError(cfg.validateNodeConfig())
			r.Equal(tt.mode, access.Mode)
			r.ElementsMatch(tt.nets, access.NetworkStrings())
		})
	}
}

// First match wins: the setting, the older switch, the marker of the keys,
// then the open access of the agents enrolled before.
func TestAgentLANAccessPrecedence(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		networks     []string
		legacy       *bool
		restricted   bool
		mode         LANAccessMode
		host         bool
		contradicted bool
	}{
		{name: "old keys", mode: LANAccessDefaultAll, host: true},
		{name: "new keys", restricted: true, mode: LANAccessNone, host: true},
		{name: "new keys, switch on", restricted: true, legacy: BoolPtr(true), mode: LANAccessAll, host: true},
		{name: "old keys, switch off", legacy: BoolPtr(false), mode: LANAccessNone},
		{name: "new keys, setting", restricted: true, networks: []string{"all"}, mode: LANAccessAll, host: true},
		{name: "old keys, setting", networks: []string{"none"}, mode: LANAccessNone, host: true},
		{name: "agreeing on all", networks: []string{"all"}, legacy: BoolPtr(true), mode: LANAccessAll, host: true},
		// The switch off closes the agent's own host too, and the setting is
		// about networks only: it never reopens the host.
		{name: "agreeing on none", networks: []string{"none"}, legacy: BoolPtr(false), mode: LANAccessNone},
		{
			name: "setting wins over the switch on", networks: []string{"none"}, legacy: BoolPtr(true),
			mode: LANAccessNone, host: true, contradicted: true,
		},
		{
			name: "a list wins over the switch off", networks: []string{"10.0.0.0/8"}, legacy: BoolPtr(false),
			mode: LANAccessList, contradicted: true,
		},
		{
			name: "all wins over the switch off", networks: []string{"all"}, legacy: BoolPtr(false),
			mode: LANAccessAll, contradicted: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)

			cfg := &Config{Node: NodeConfig{Role: NodeRoleAgent}}
			cfg.Agent.AllowedNetworks = tt.networks
			cfg.Agent.LANRestricted = tt.restricted
			cfg.Egress.AllowPrivateTargets = tt.legacy

			access := cfg.AgentLANAccess()
			r.Equal(tt.mode, access.Mode)
			r.Equal(tt.host, access.HostResources)
			r.Equal(tt.contradicted, access.Contradicted)
			r.Equal(access.AllowsAll(), cfg.EgressAllowsPrivateTargets())
			r.Equal(access.Source, cfg.EgressPolicySource())

			level := slog.LevelInfo
			if tt.mode == LANAccessDefaultAll {
				level = slog.LevelDebug
			}

			r.Equal(level, cfg.EgressPolicyLogLevel())
		})
	}
}

// The setting is an agent's: it changes nothing on the other roles.
func TestAllowedNetworksIgnoredOffAgents(t *testing.T) {
	t.Setenv(EnvAgentAllowedNetworks, "none")

	r := require.New(t)

	cfg, err := Load()
	r.NoError(err)
	r.Equal([]string{"none"}, cfg.Agent.AllowedNetworks, "the variable binds")
	r.True(cfg.EgressAllowsPrivateTargets())
	r.Contains(RecognizedEnvVars(), EnvAgentAllowedNetworks)

	cfg.Deployment.Mode = DeploymentModeSaaS
	cfg.Agent.AllowedNetworks = []string{"all"}
	r.False(cfg.EgressAllowsPrivateTargets())

	_, prefixes, err := (&AgentConfig{AllowedNetworks: []string{"fd00::/8"}}).AllowedNetworkPrefixes()
	r.NoError(err)
	r.Equal([]netip.Prefix{netip.MustParsePrefix("fd00::/8")}, prefixes)
}
