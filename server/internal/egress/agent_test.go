package egress_test

import (
	"context"
	"net"
	"net/netip"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/egress"
)

func agentGuard(cidrs []string, opts ...egress.Option) *egress.Guard {
	prefixes := make([]netip.Prefix, 0, len(cidrs))
	for _, cidr := range cidrs {
		prefixes = append(prefixes, netip.MustParsePrefix(cidr))
	}

	return egress.New(false, append(opts, egress.WithAgentPolicy(prefixes, true))...)
}

func TestAgentGuardAllowsTheListedNetworks(t *testing.T) {
	t.Parallel()

	guard := agentGuard([]string{"192.168.1.0/24", "fd00:1::/64"})

	for ipStr, allowed := range map[string]bool{
		"192.168.1.7":          true,
		"::ffff:192.168.1.7":   true, // IPv4-mapped
		"64:ff9b::c0a8:107":    true, // NAT64 of 192.168.1.7
		"2002:c0a8:107::1":     true, // 6to4 of 192.168.1.7
		"fd00:1::5":            true,
		"93.184.216.34":        true, // public, not refused without WithoutPublic
		"2606:4700::1111":      true,
		"192.168.2.7":          false,
		"64:ff9b::c0a8:207":    false,
		"2002:c0a8:207::1":     false,
		"fd00:2::5":            false,
		"127.0.0.1":            false,
		"::1":                  false,
		"169.254.169.254":      false,
		"fe80::1":              false,
		"::ffff:169.254.169.1": false,
	} {
		err := guard.CheckIP(net.ParseIP(ipStr))
		if allowed {
			require.NoError(t, err, ipStr)
		} else {
			require.ErrorIs(t, err, egress.ErrDenied, ipStr)
		}
	}

	require.ErrorIs(t, guard.CheckIP(nil), egress.ErrDenied, "an unreadable address stays refused")
	require.NoError(t, agentGuard([]string{"169.254.169.254/32"}).CheckIP(net.ParseIP("169.254.169.254")),
		"no special case: a listed address is allowed")
}

// WithoutPublic: only what is listed, public or not.
func TestAgentGuardWithoutPublic(t *testing.T) {
	t.Parallel()

	r := require.New(t)

	private := make([]string, 0, 5)
	for _, prefix := range egress.PrivateNetworks() {
		private = append(private, prefix.String())
	}

	guard := agentGuard(append(private, "203.0.113.0/24"), egress.WithoutPublic())
	r.True(guard.RefusesPublic())

	for ipStr, allowed := range map[string]bool{
		"10.1.2.3":           true,
		"172.16.0.1":         true,
		"192.168.2.7":        true,
		"100.64.0.1":         true,
		"fd00:2::5":          true,
		"203.0.113.9":        true, // a listed public network
		"64:ff9b::cb00:7109": true, // NAT64 of 203.0.113.9
		"93.184.216.34":      false,
		"2606:4700::1111":    false,
		"64:ff9b::5db8:d822": false, // NAT64 of 93.184.216.34
		"127.0.0.1":          false,
		"::1":                false,
		"169.254.169.254":    false,
		"fe80::1":            false,
	} {
		err := guard.CheckIP(net.ParseIP(ipStr))
		if allowed {
			r.NoError(err, ipStr)
		} else {
			r.ErrorIs(err, egress.ErrDenied, ipStr)
			r.ErrorContains(err, egress.EnvAgentAllowedNetworks)
			r.NotContains(err.Error(), "public address")
		}
	}

	r.ErrorIs(guard.CheckIP(nil), egress.ErrDenied)
	r.ErrorIs(guard.Control("tcp", "93.184.216.34:443", nil), egress.ErrDenied)
	r.False(guard.ReachesPrefix(netip.MustParsePrefix("93.184.216.0/24")))
	r.True(guard.ReachesPrefix(netip.MustParsePrefix("203.0.113.128/25")))
	r.NoError(guard.RefuseHostResource(t.Context(), "unix:/run/a.sock"))

	r.False(agentGuard(nil).RefusesPublic())
	r.False(egress.New(true, egress.WithoutPublic()).RefusesPublic(), "a permissive guard refuses nothing")
	r.False((*egress.Guard)(nil).RefusesPublic())
}

// A refused name is reported with the agent's own setting, and never with the
// address it resolved to. A name is judged by its address.
func TestAgentGuardNamesItsSetting(t *testing.T) {
	t.Parallel()

	r := require.New(t)

	lookup := egress.WithLookup(func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("192.168.2.7")}}, nil
	})

	guard := agentGuard([]string{"192.168.1.0/24"}, lookup)
	ctx, rec := egress.WithRecorder(t.Context())

	_, resolveErr := guard.Resolve(ctx, "nas.acme.com")
	_, dialErr := guard.DialContext(ctx, "tcp", "nas.acme.com:80")

	for _, err := range []error{
		resolveErr, dialErr, guard.CheckHost(ctx, "nas.acme.com"), rec.Denied(),
		guard.CheckHostIP("nas.acme.com", net.ParseIP("192.168.2.7")),
	} {
		r.ErrorIs(err, egress.ErrDenied)
		r.ErrorContains(err, "nas.acme.com")
		r.ErrorContains(err, egress.EnvAgentAllowedNetworks)
		r.NotContains(err.Error(), egress.EnvAllowPrivate)
		r.NotContains(err.Error(), "192.168.2.7")
	}

	r.ErrorContains(guard.Control("tcp", "10.0.0.1:80", nil), egress.EnvAgentAllowedNetworks)

	ips, err := agentGuard([]string{"192.168.2.0/24"}, lookup).Resolve(ctx, "nas.acme.com")
	r.NoError(err)
	r.Len(ips, 1)
}

// The agent's host is its operator's: blocking the LAN keeps it usable. A
// shared worker, and an agent its operator closed with the older switch,
// refuse it.
func TestRefuseHostResource(t *testing.T) {
	t.Parallel()

	r := require.New(t)

	for _, guard := range []*egress.Guard{nil, egress.New(true), agentGuard(nil)} {
		r.NoError(guard.RefuseHostResource(t.Context(), "unix:/run/a.sock"))
	}

	ctx, rec := egress.WithRecorder(t.Context())
	err := egress.New(false).RefuseHostResource(ctx, "unix:/run/a.sock")
	r.ErrorIs(err, egress.ErrDenied)
	r.ErrorContains(err, "unix:/run/a.sock")
	r.NotNil(rec.Denied())

	// On an agent the refusal names the switch that closed the host, whatever
	// networks are open.
	closed := []*egress.Guard{
		egress.New(false, egress.WithAgentPolicy(nil, false)),
		egress.New(false, egress.WithAgentPolicy([]netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}, false)),
		egress.New(true, egress.WithAgentPolicy(nil, false)),
	}
	for _, guard := range closed {
		ctx, rec := egress.WithRecorder(t.Context())
		err := guard.RefuseHostResource(ctx, "unix:/run/a.sock")
		r.ErrorIs(err, egress.ErrDenied)
		r.ErrorContains(err, "unix:/run/a.sock")
		r.ErrorContains(err, egress.EnvAllowPrivate+"=false")
		r.NotContains(err.Error(), egress.EnvAgentAllowedNetworks)
		r.NotContains(err.Error(), "non-public address")
		r.Equal(err, error(rec.Denied()))
	}

	r.True(agentGuard(nil).OnAgent())
	r.False(egress.New(false).OnAgent())
	r.False((*egress.Guard)(nil).OnAgent())
}

func TestReachesPrefix(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	guard := agentGuard([]string{"192.168.1.0/24"})

	r.True(guard.ReachesPrefix(netip.MustParsePrefix("192.168.1.128/25")))
	r.True(guard.ReachesPrefix(netip.MustParsePrefix("192.168.0.0/16")), "in part")
	r.True(guard.ReachesPrefix(netip.MustParsePrefix("93.184.216.0/24")), "public")
	r.False(guard.ReachesPrefix(netip.MustParsePrefix("192.168.2.0/24")))
	r.True(egress.New(true).ReachesPrefix(netip.MustParsePrefix("192.168.2.0/24")))
}
