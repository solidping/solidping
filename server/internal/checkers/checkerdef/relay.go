package checkerdef

import "context"

type relayCtxKey struct{}

// relayInfo describes the check whose connections are dialed elsewhere.
type relayInfo struct {
	tunneled bool
}

// WithRelayDialer returns the context a check runs with inside an isolated
// child process (spec 2026-12-29-02). The child dials nothing itself: dialer
// asks the parent process, where the tunnel, the egress guard and the Unix
// socket allowlist of the real execution context apply. It takes the tunnel
// dialer's place, so a tunnel-capable checker needs no other hook; tunneled
// says whether there is a real tunnel behind it (see Tunneled).
func WithRelayDialer(ctx context.Context, dialer ContextDialer, tunneled bool) context.Context {
	return context.WithValue(WithTunnelDialer(ctx, dialer), relayCtxKey{}, relayInfo{tunneled: tunneled})
}

// relayed reports whether ctx is the one of an isolated child process.
func relayed(ctx context.Context) bool {
	_, ok := ctx.Value(relayCtxKey{}).(relayInfo)

	return ok
}

// Tunneled reports whether the check goes through a tunnel. A checker that can
// run isolated reports it from here, not from TunnelDialerFrom: in the child
// every dial goes through a dialer, tunnel or not.
func Tunneled(ctx context.Context) bool {
	if info, ok := ctx.Value(relayCtxKey{}).(relayInfo); ok {
		return info.tunneled
	}

	return TunnelDialerFrom(ctx) != nil
}
