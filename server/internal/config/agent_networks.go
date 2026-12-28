package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"strings"
)

// EnvAgentAllowedNetworks lists the local networks the checks of a deported
// agent may reach (spec 2026-12-27-04). Mirrors egress.EnvAgentAllowedNetworks.
const EnvAgentAllowedNetworks = "SP_AGENT_ALLOWED_NETWORKS"

// LANAccessGraceEnd is when agents enrolled before the LAN allowlist stop
// reaching the LAN without a setting. For the warning texts only: the switch is
// a release, never a clock.
const LANAccessGraceEnd = "July 1, 2027"

// ErrInvalidAllowedNetworks is returned for a bad SP_AGENT_ALLOWED_NETWORKS.
var ErrInvalidAllowedNetworks = errors.New("invalid " + EnvAgentAllowedNetworks)

// LANAccessMode says which non-public addresses the checks of an agent may
// reach.
type LANAccessMode string

const (
	// LANAccessAll reaches every address.
	LANAccessAll LANAccessMode = "all"
	// LANAccessNone reaches no non-public address.
	LANAccessNone LANAccessMode = "none"
	// LANAccessList reaches the non-public addresses of the listed networks.
	LANAccessList LANAccessMode = "list"
	// LANAccessDefaultAll is LANAccessAll that nobody chose: an agent enrolled
	// before the allowlist existed, until LANAccessGraceEnd.
	LANAccessDefaultAll LANAccessMode = "default-all"
)

// LANAccess is the network policy of an agent's checks. It is decided by the
// agent alone: nothing the server sends feeds it.
type LANAccess struct {
	Mode LANAccessMode
	// Networks are the allowed networks, LANAccessList only.
	Networks []netip.Prefix
	// Source names the rule that decided, for the startup log.
	Source string
	// HostResources is whether checks may use what the agent's own host offers
	// without the network (Unix sockets, Docker socket, systemd, disk): refused
	// only under SP_EGRESS_ALLOW_PRIVATE=false, as it always was, whatever
	// SP_AGENT_ALLOWED_NETWORKS says. A shared worker running as an agent relies
	// on it.
	HostResources bool
	// Contradicted is set when SP_EGRESS_ALLOW_PRIVATE says the opposite of
	// SP_AGENT_ALLOWED_NETWORKS, which wins for the networks.
	Contradicted bool
}

// NetworkStrings returns the allowed networks as text, empty but not nil.
func (a *LANAccess) NetworkStrings() []string {
	out := make([]string, 0, len(a.Networks))
	for i := range a.Networks {
		out = append(out, a.Networks[i].String())
	}

	return out
}

// AllowsAll reports whether the policy filters nothing.
func (a *LANAccess) AllowsAll() bool {
	return a.Mode == LANAccessAll || a.Mode == LANAccessDefaultAll
}

// AllowedNetworkPrefixes parses SP_AGENT_ALLOWED_NETWORKS. The mode is empty
// when the setting is not set.
func (a *AgentConfig) AllowedNetworkPrefixes() (LANAccessMode, []netip.Prefix, error) {
	if len(a.AllowedNetworks) == 0 {
		return "", nil, nil
	}

	if len(a.AllowedNetworks) == 1 {
		switch LANAccessMode(a.AllowedNetworks[0]) { //nolint:exhaustive // the other modes are not values of the setting
		case LANAccessAll:
			return LANAccessAll, nil, nil
		case LANAccessNone:
			return LANAccessNone, nil, nil
		}
	}

	out := make([]netip.Prefix, 0, len(a.AllowedNetworks))

	for _, entry := range a.AllowedNetworks {
		if entry == string(LANAccessAll) || entry == string(LANAccessNone) {
			return "", nil, fmt.Errorf("%w: %q cannot be combined with other entries", ErrInvalidAllowedNetworks, entry)
		}

		prefix, err := netip.ParsePrefix(entry)
		if err != nil {
			return "", nil, fmt.Errorf("%w: %q is not a network such as 192.168.1.0/24: %w",
				ErrInvalidAllowedNetworks, entry, err)
		}

		if prefix.Addr().Is4In6() {
			return "", nil, fmt.Errorf("%w: %q: write the IPv4 network itself", ErrInvalidAllowedNetworks, entry)
		}

		if prefix != prefix.Masked() {
			return "", nil, fmt.Errorf("%w: %q has host bits set (use %s)",
				ErrInvalidAllowedNetworks, entry, prefix.Masked())
		}

		out = append(out, prefix)
	}

	return LANAccessList, out, nil
}

// AgentLANAccess resolves the network policy of a deported agent, first match
// wins: SP_AGENT_ALLOWED_NETWORKS, SP_EGRESS_ALLOW_PRIVATE, the marker of the
// agent's keys, then the unrestricted access of agents enrolled before it. An
// invalid setting (Validate refuses it at startup) reaches no private address.
// The agent's own host is a separate question that only SP_EGRESS_ALLOW_PRIVATE
// answers: choosing networks never reopens what "false" closed.
func (c *Config) AgentLANAccess() LANAccess {
	legacy := c.Egress.AllowPrivateTargets
	hostResources := legacy == nil || *legacy

	mode, networks, err := c.Agent.AllowedNetworkPrefixes()
	if err != nil {
		return LANAccess{Mode: LANAccessNone, Source: err.Error()}
	}

	switch {
	case mode != "":
		return LANAccess{
			Mode: mode, Networks: networks, Source: EnvAgentAllowedNetworks, HostResources: hostResources,
			Contradicted: legacy != nil && (*legacy && mode != LANAccessAll || !*legacy && mode != LANAccessNone),
		}
	case legacy != nil && *legacy:
		return LANAccess{Mode: LANAccessAll, Source: EnvEgressAllowPrivate, HostResources: true}
	case legacy != nil:
		return LANAccess{Mode: LANAccessNone, Source: EnvEgressAllowPrivate}
	case c.Agent.LANRestricted:
		return LANAccess{Mode: LANAccessNone, Source: "default for a new agent", HostResources: true}
	default:
		return LANAccess{
			Mode: LANAccessDefaultAll, Source: "default for an agent enrolled before " + EnvAgentAllowedNetworks,
			HostResources: true,
		}
	}
}

// applyAgentAllowedNetworksEnv reads SP_AGENT_ALLOWED_NETWORKS. A blank value
// is unset; a value holding only separators is kept as one empty entry, which
// Validate refuses rather than reading it as "not set".
func applyAgentAllowedNetworksEnv(cfg *AgentConfig) {
	raw := strings.TrimSpace(os.Getenv(EnvAgentAllowedNetworks))
	if raw == "" {
		return
	}

	cfg.AllowedNetworks = nil

	for _, part := range strings.Split(raw, ",") {
		if part = strings.TrimSpace(part); part != "" {
			cfg.AllowedNetworks = append(cfg.AllowedNetworks, part)
		}
	}

	if len(cfg.AllowedNetworks) == 0 {
		cfg.AllowedNetworks = []string{""}
	}
}

// agentPolicyLogLevel is EgressPolicyLogLevel for an agent: INFO for a policy
// that was chosen or that blocks something.
func (c *Config) agentPolicyLogLevel() slog.Level {
	if access := c.AgentLANAccess(); access.Mode == LANAccessDefaultAll {
		return slog.LevelDebug
	}

	return slog.LevelInfo
}

// validate checks the settings of a deported agent.
func (a *AgentConfig) validate() error {
	if err := a.checkServerTransport(); err != nil {
		return err
	}

	if _, err := a.MaxIdleWindow(); err != nil {
		return err
	}

	_, _, err := a.AllowedNetworkPrefixes()

	return err
}
