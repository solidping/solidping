package checkerdef_test

import (
	"context"
	"net"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
)

func TestRelayDialer(t *testing.T) {
	t.Parallel()

	r := require.New(t)

	var asked string

	dialer := checkerdef.DialerFunc(func(_ context.Context, network, addr string) (net.Conn, error) {
		asked = network + " " + addr

		return nil, net.ErrClosed
	})

	r.False(checkerdef.Tunneled(t.Context()))
	r.True(checkerdef.Tunneled(checkerdef.WithTunnelDialer(t.Context(), dialer)))
	r.True(checkerdef.Tunneled(checkerdef.WithRelayDialer(t.Context(), dialer, true)))

	ctx := checkerdef.WithRelayDialer(t.Context(), dialer, false)
	r.False(checkerdef.Tunneled(ctx))

	// The parent runs the gates: neither refused nor dialed from here.
	_, err := checkerdef.LocalSocketDialer(ctx, "/run/acme.sock", 0).DialContext(ctx, "tcp", "ignored:1")
	r.ErrorIs(err, net.ErrClosed)
	r.Equal("unix /run/acme.sock", asked)
}
