package agentws

import (
	"net/netip"
	"slices"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/egress"
)

// networkReach is an agent's reported network access, ready to be compared.
type networkReach struct {
	all, public, private bool
	networks             []netip.Prefix
}

// reachOf reads a report. A missing one is an older agent, which reaches
// everything, as on the dashboard.
func reachOf(access *models.AgentLANAccess) networkReach {
	if access == nil || access.Mode != string(config.LANAccessList) {
		return networkReach{all: true}
	}

	var reach networkReach

	for _, entry := range access.Networks {
		switch entry {
		case config.AllowedPublic:
			reach.public = true
		case config.AllowedPrivate:
			reach.private = true
		default:
			// Stored by lanAccessOf, which only keeps valid networks.
			if prefix, err := netip.ParsePrefix(entry); err == nil {
				reach.networks = append(reach.networks, prefix)
			}
		}
	}

	return reach
}

// allowsMoreThan reports whether r allows an address that other does not. Two
// networks that only cover a third one together are not recognized: at worst a
// run is handed over once for nothing.
func (r *networkReach) allowsMoreThan(other *networkReach) bool {
	if r.all || other.all {
		return !other.all
	}

	if r.public && !other.public {
		return true
	}

	networks := r.networks
	if r.private {
		networks = slices.Concat(networks, egress.PrivateNetworks())
	}

	return slices.ContainsFunc(networks, func(network netip.Prefix) bool { return !other.covers(network) })
}

// covers reports whether every address of the network is allowed.
func (r *networkReach) covers(network netip.Prefix) bool {
	if anyContains(r.networks, network) || (r.private && anyContains(egress.PrivateNetworks(), network)) {
		return true
	}

	return r.public && !slices.ContainsFunc(egress.NonPublicRanges(), func(cidr string) bool {
		return netip.MustParsePrefix(cidr).Overlaps(network)
	})
}

func anyContains(networks []netip.Prefix, inner netip.Prefix) bool {
	return slices.ContainsFunc(networks, func(network netip.Prefix) bool {
		return network.Bits() <= inner.Bits() && network.Contains(inner.Addr())
	})
}

// width ranks how much an access allows: everything, then the internet, then
// the share of its address family each network is.
func (r *networkReach) width() float64 {
	if r.all {
		return 1000
	}

	var width float64

	if r.public {
		width += 100
	}

	networks := r.networks
	if r.private {
		networks = slices.Concat(networks, egress.PrivateNetworks())
	}

	for i := range networks {
		share := 1.0
		for range networks[i].Bits() {
			share /= 2
		}

		width += share
	}

	return width
}
