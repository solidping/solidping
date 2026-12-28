package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"strings"
)

// EnvAgentAllowedNetworks lists everything the checks of a deported agent may
// reach (spec 2026-12-27-04): "all", or a list of networks and of the keywords
// "public" and "private". Mirrors egress.EnvAgentAllowedNetworks.
const EnvAgentAllowedNetworks = "SP_AGENT_ALLOWED_NETWORKS"

// LANAccessGraceEnd is when agents enrolled before the LAN allowlist stop
// reaching the LAN without a setting. For the warning texts only: the switch is
// a release, never a clock.
const LANAccessGraceEnd = "July 1, 2027"

// ErrInvalidAllowedNetworks is returned for a bad SP_AGENT_ALLOWED_NETWORKS.
var ErrInvalidAllowedNetworks = errors.New("invalid " + EnvAgentAllowedNetworks)

const (
	// AllowedPublic is the entry for every public address.
	AllowedPublic = "public"
	// AllowedPrivate is the entry for the private networks
	// (egress.PrivateNetworks). Loopback and link-local are not among them.
	AllowedPrivate = "private"
)

// LANAccessMode says which addresses the checks of an agent may reach.
type LANAccessMode string

const (
	// LANAccessAll reaches every address.
	LANAccessAll LANAccessMode = "all"
	// LANAccessList reaches what is listed and nothing else.
	LANAccessList LANAccessMode = "list"
	// LANAccessDefaultAll is LANAccessAll that nobody chose: an agent enrolled
	// before the allowlist existed, until LANAccessGraceEnd.
	LANAccessDefaultAll LANAccessMode = "default-all"
)

// LANAccess is the network policy of an agent's checks. It is decided by the
// agent alone: nothing the server sends feeds it.
type LANAccess struct {
	Mode LANAccessMode
	// Public and Private are the keywords of the list, Networks its networks.
	// LANAccessList only.
	Public   bool
	Private  bool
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

// NetworkStrings returns the entries of the list as text, keywords first.
// Empty but not nil.
func (a *LANAccess) NetworkStrings() []string {
	out := make([]string, 0, len(a.Networks)+2)

	if a.Public {
		out = append(out, AllowedPublic)
	}

	if a.Private {
		out = append(out, AllowedPrivate)
	}

	for i := range a.Networks {
		out = append(out, a.Networks[i].String())
	}

	return out
}

// AllowsAll reports whether the policy filters nothing.
func (a *LANAccess) AllowsAll() bool {
	return a.Mode == LANAccessAll || a.Mode == LANAccessDefaultAll
}

// publicOnly reports whether the policy is the public addresses and nothing
// else, which is what SP_EGRESS_ALLOW_PRIVATE=false means.
func (a *LANAccess) publicOnly() bool {
	return a.Mode == LANAccessList && a.Public && !a.Private && len(a.Networks) == 0
}

// ParseAllowedNetworks parses SP_AGENT_ALLOWED_NETWORKS into a mode and what it
// lists. The mode is empty when the setting is not set.
func (a *AgentConfig) ParseAllowedNetworks() (LANAccess, error) {
	if len(a.AllowedNetworks) == 0 {
		return LANAccess{}, nil
	}

	if len(a.AllowedNetworks) == 1 && a.AllowedNetworks[0] == string(LANAccessAll) {
		return LANAccess{Mode: LANAccessAll}, nil
	}

	access := LANAccess{Mode: LANAccessList}

	for _, entry := range a.AllowedNetworks {
		switch entry {
		case string(LANAccessAll):
			return LANAccess{}, fmt.Errorf("%w: %q cannot be combined with other entries", ErrInvalidAllowedNetworks, entry)
		case AllowedPublic:
			access.Public = true
		case AllowedPrivate:
			access.Private = true
		default:
			prefix, err := parseAllowedNetwork(entry)
			if err != nil {
				return LANAccess{}, err
			}

			access.Networks = append(access.Networks, prefix)
		}
	}

	return access, nil
}

func parseAllowedNetwork(entry string) (netip.Prefix, error) {
	prefix, err := netip.ParsePrefix(entry)
	if err != nil {
		return prefix, fmt.Errorf("%w: %q is not %q, %q, or a network such as 192.168.1.0/24: %w",
			ErrInvalidAllowedNetworks, entry, AllowedPublic, AllowedPrivate, err)
	}

	if prefix.Addr().Is4In6() {
		return prefix, fmt.Errorf("%w: %q: write the IPv4 network itself", ErrInvalidAllowedNetworks, entry)
	}

	if prefix != prefix.Masked() {
		return prefix, fmt.Errorf("%w: %q has host bits set (use %s)",
			ErrInvalidAllowedNetworks, entry, prefix.Masked())
	}

	return prefix, nil
}

// AgentLANAccess resolves the network policy of a deported agent, first match
// wins: SP_AGENT_ALLOWED_NETWORKS, SP_EGRESS_ALLOW_PRIVATE, the marker of the
// agent's keys, then the unrestricted access of agents enrolled before it. An
// invalid setting (Validate refuses it at startup) reaches nothing.
// The agent's own host is a separate question that only SP_EGRESS_ALLOW_PRIVATE
// answers: choosing networks never reopens what "false" closed.
func (c *Config) AgentLANAccess() LANAccess {
	legacy := c.Egress.AllowPrivateTargets

	access, err := c.Agent.ParseAllowedNetworks()
	if err != nil {
		return LANAccess{Mode: LANAccessList, Source: err.Error()}
	}

	access.HostResources = legacy == nil || *legacy

	switch {
	case access.Mode != "":
		access.Source = EnvAgentAllowedNetworks
		access.Contradicted = legacy != nil &&
			(*legacy && access.Mode != LANAccessAll || !*legacy && !access.publicOnly())
	case legacy != nil && *legacy:
		access.Mode, access.Source = LANAccessAll, EnvEgressAllowPrivate
	case legacy != nil:
		access.Mode, access.Public, access.Source = LANAccessList, true, EnvEgressAllowPrivate
	case c.Agent.LANRestricted:
		access.Mode, access.Public, access.Source = LANAccessList, true, "default for a new agent"
	default:
		access.Mode = LANAccessDefaultAll
		access.Source = "default for an agent enrolled before " + EnvAgentAllowedNetworks
	}

	return access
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

	_, err := a.ParseAllowedNetworks()

	return err
}
