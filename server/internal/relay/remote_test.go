package relay_test

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/relay"
	"github.com/fclairamb/solidping/server/internal/signingkeys"
)

func tickets(secret string) relay.Tickets {
	return relay.Tickets{Keys: func() signingkeys.Source { return signingkeys.Static([]byte(secret)) }}
}

func TestTicket(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx := t.Context()

	signed, err := tickets("one").Sign(ctx, "org", "agent", "check")
	r.NoError(err)

	ticket, err := tickets("one").Verify(ctx, signed)
	r.NoError(err)
	r.Equal("org", ticket.OrgUID)
	r.Equal("agent", ticket.AgentUID)
	r.Equal("check", ticket.CheckUID)
	r.WithinDuration(time.Now().Add(time.Minute), ticket.ExpiresAt.Time, 5*time.Second)

	_, err = tickets("two").Verify(ctx, signed)
	r.ErrorIs(err, relay.ErrBadTicket)

	_, err = tickets("one").Verify(ctx, "")
	r.ErrorIs(err, relay.ErrBadTicket)
}

func TestHub(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	hub := relay.NewHub()
	first, _ := connect(t, dialDirect, 0)
	second, _ := connect(t, dialDirect, 0)

	hub.Add("org", "agent", first)
	r.Same(first, hub.Get("org", "agent"))
	r.Nil(hub.Get("other-org", "agent"))
	r.Nil((*relay.Hub)(nil).Get("org", "agent"))

	hub.Add("org", "agent", second)
	r.Same(second, hub.Get("org", "agent"))
	r.ErrorIs(first.Err(), relay.ErrOffline)

	hub.Remove("agent", first)
	r.Same(second, hub.Get("org", "agent"), "the end of the previous connection does not remove the new one")

	hub.Remove("agent", second)
	r.Nil(hub.Get("org", "agent"))
}

// serveRelay is a server that holds the connection of one relay.
func serveRelay(t *testing.T, held *relay.Mux) *httptest.Server {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
		if req.URL.Path != relay.RemotePath || held == nil {
			writer.WriteHeader(http.StatusNotFound)

			return
		}

		if req.Header.Get("Authorization") != "Bearer the-ticket" {
			writer.WriteHeader(http.StatusUnauthorized)

			return
		}

		conn, err := websocket.Accept(writer, req, nil)
		if err != nil {
			return
		}

		defer func() { _ = conn.CloseNow() }()

		relay.ServeRemote(context.WithoutCancel(req.Context()), conn, held)
	}))
	t.Cleanup(server.Close)

	return server
}

func TestRemoteRelay(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	target := serve(t, func(conn *net.TCPConn) { echo(conn) })
	held, breakLink := connect(t, dialDirect, 0)
	server := serveRelay(t, held)

	remote, err := relay.DialRemote(t.Context(), server.URL+"/", "the-ticket")
	r.NoError(err)
	t.Cleanup(remote.Close)

	stream, result, err := open(t, remote.Mux, target)
	r.NoError(err)
	r.Equal(7*time.Millisecond, result.Connect, "the relay's own timings come through the server")

	_, err = stream.Write([]byte("hello"))
	r.NoError(err)

	buf := make([]byte, 16)
	n, err := stream.Read(buf)
	r.NoError(err)
	r.Equal("hello", string(buf[:n]))

	// A failure of the target comes through too.
	refused := serve(t, func(*net.TCPConn) {})
	_, _, err = open(t, remote.Mux, closedPort(t, refused))

	var failure *relay.Error

	r.ErrorAs(err, &failure)
	r.Equal(relay.ReasonRefused, failure.Reason)

	// The relay goes away: the worker learns it.
	breakLink()

	_, err = stream.Read(buf)
	r.Error(err)
	r.Eventually(stream.Lost, 5*time.Second, 5*time.Millisecond)

	_, _, err = open(t, remote.Mux, target)
	r.True(relay.IsOffline(err), "%v", err)
}

func TestDialRemoteFailures(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	held, _ := connect(t, dialDirect, 0)

	_, err := relay.DialRemote(t.Context(), serveRelay(t, nil).URL, "the-ticket")
	r.ErrorIs(err, relay.ErrNotHere)

	_, err = relay.DialRemote(t.Context(), serveRelay(t, held).URL, "another-ticket")
	r.Error(err)
	r.NotErrorIs(err, relay.ErrNotHere)
}

// closedPort returns an address of the same machine nothing listens on.
func closedPort(t *testing.T, like netip.AddrPort) netip.AddrPort {
	t.Helper()

	listener, err := net.ListenTCP("tcp", &net.TCPAddr{IP: like.Addr().AsSlice()})
	require.NoError(t, err)
	require.NoError(t, listener.Close())

	return netip.MustParseAddrPort(listener.Addr().String())
}
