package relaytunnel_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/integrations/relaytunnel"
	"github.com/fclairamb/solidping/server/internal/relay"
	"github.com/fclairamb/solidping/server/internal/relay/relaytest"
	"github.com/fclairamb/solidping/server/internal/signingkeys"
)

const (
	testOrg    = "org-1"
	testRegion = "@home"
	testCheck  = "check-1"
)

// location is a private location with its agents.
type location struct {
	t      *testing.T
	agents []*models.Agent
	hub    *relay.Hub
	router *relaytunnel.Router
}

func newLocation(t *testing.T) *location {
	t.Helper()

	loc := &location{t: t, hub: relay.NewHub()}
	loc.router = &relaytunnel.Router{
		Agents: loc, Hub: loc.hub, Tickets: relay.Tickets{Keys: func() signingkeys.Source {
			return signingkeys.Static([]byte("secret"))
		}},
	}

	return loc
}

func (l *location) ListActiveAgentsByRegion(_ context.Context, orgUID, region string) ([]*models.Agent, error) {
	if orgUID != testOrg || region != testRegion {
		return nil, nil
	}

	return slices.Clone(l.agents), nil
}

// add registers an agent that relays connections to the allowed addresses,
// none meaning that it does not relay.
func (l *location) add(name string, allowed ...string) *models.Agent {
	now := time.Now()
	agent := models.NewAgent(testOrg, testRegion, name, "", "", "")
	agent.LastSeenAt = &now
	agent.Description = &models.AgentDescription{Software: "esp32-agent"}

	if len(allowed) > 0 {
		agent.Description.Capabilities = []string{models.CapabilityRelay}
		agent.Description.Relay = &models.AgentRelay{Allow: allowed}
	}

	l.agents = append(l.agents, agent)

	return agent
}

// connect connects an agent to a hub, and returns what disconnects it.
func (l *location) connect(agent *models.Agent, hub *relay.Hub) func() {
	return relaytest.Connect(l.t, hub, testOrg, agent.UID, agent.Description.Relay.Allow...)
}

// listen starts a target that greets, and returns its address.
func listen(t *testing.T) string {
	t.Helper()

	listener, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })

	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}

			_, _ = conn.Write([]byte("hello"))
			t.Cleanup(func() { _ = conn.Close() })
		}
	}()

	return listener.Addr().String()
}

func checkContext(t *testing.T) context.Context {
	t.Helper()

	ctx, cancel := context.WithTimeout(checkerdef.WithCheckUID(t.Context(), testCheck), 5*time.Second)
	t.Cleanup(cancel)

	return ctx
}

func (l *location) dial(ctx context.Context) (*relaytunnel.Dialer, error) {
	dialer, err := relaytunnel.Dial(ctx, l.router, relaytunnel.Location{OrgUID: testOrg, Region: testRegion})
	if err == nil {
		l.t.Cleanup(func() { _ = dialer.Close() })
	}

	return dialer, err
}

func requireHello(t *testing.T, conn net.Conn) {
	t.Helper()

	buf := make([]byte, len("hello"))
	_, err := io.ReadFull(conn, buf)
	require.NoError(t, err)
	require.Equal(t, "hello", string(buf))
}

func TestDialThroughTheLocation(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	target := listen(t)
	loc := newLocation(t)
	loc.add("native-only")

	board := loc.add("board", target)
	disconnect := loc.connect(board, loc.hub)
	ctx := checkContext(t)

	dialer, err := loc.dial(ctx)
	r.NoError(err)
	r.Nil(dialer.Timings())

	conn, err := dialer.DialContext(ctx, "tcp", target)
	r.NoError(err)
	requireHello(t, conn)

	timings := dialer.Timings()
	r.Equal("board", timings.Agent)
	r.Equal(relaytest.ConnectTime, timings.Connect)

	_, err = dialer.DialContext(ctx, "udp", target)
	r.ErrorIs(err, relaytunnel.ErrUnsupportedNetwork)
	r.NoError(dialer.TunnelFailure())

	disconnect()

	_, err = conn.Read(make([]byte, 1))
	r.Error(err)
	r.ErrorIs(dialer.TunnelFailure(), relay.ErrOffline)

	_, err = loc.dial(ctx)
	r.ErrorIs(err, relay.ErrOffline)
}

// A target that refuses the connection looks like it does to a direct check;
// an address that is not on the list is a failure of the tunnel.
func TestDialFailures(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	loc := newLocation(t)
	ctx := checkContext(t)

	_, err := loc.dial(ctx)
	r.ErrorIs(err, relaytunnel.ErrNoRelay)

	loc.add("native-only")

	_, err = loc.dial(ctx)
	r.ErrorIs(err, relaytunnel.ErrNoRelay)
	r.NotErrorIs(err, relay.ErrOffline)

	closed := closedPort(t)
	loc.connect(loc.add("board", closed), loc.hub)

	dialer, err := loc.dial(ctx)
	r.NoError(err)

	_, err = dialer.DialContext(ctx, "tcp", closed)

	var opErr *net.OpError

	r.ErrorAs(err, &opErr)
	r.Equal("dial tcp "+closed+": connect: connection refused", strings.ToLower(err.Error()))
	r.NoError(dialer.TunnelFailure())

	_, err = dialer.DialContext(ctx, "tcp", "10.1.2.3:5432")

	var tunnelErr *relaytunnel.Error

	r.ErrorAs(err, &tunnelErr)
	r.Contains(err.Error(), "10.1.2.3:5432")
	r.Equal(err, dialer.TunnelFailure())
}

func closedPort(t *testing.T) string {
	t.Helper()

	listener, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	require.NoError(t, listener.Close())

	return listener.Addr().String()
}

// Each agent has its own list: the one that allows the address is used.
func TestDialTriesTheOtherAgents(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	first, second := listen(t), listen(t)
	loc := newLocation(t)
	loc.connect(loc.add("one", first), loc.hub)
	loc.connect(loc.add("two", second), loc.hub)
	loc.add("disconnected", first, second).LastSeenAt = nil

	ctx := checkContext(t)
	dialer, err := loc.dial(ctx)
	r.NoError(err)

	for _, target := range []string{first, second} {
		conn, err := dialer.DialContext(ctx, "tcp", target)
		r.NoError(err)
		requireHello(t, conn)
	}
}

// The agent is connected to another server.
func TestDialThroughAnotherServer(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	target := listen(t)
	loc := newLocation(t)
	board := loc.add("board", target)
	otherHub := relay.NewHub()

	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
		signed := strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer ")

		ticket, err := loc.router.Tickets.Verify(req.Context(), signed)
		if err != nil || ticket.CheckUID != testCheck {
			writer.WriteHeader(http.StatusUnauthorized)

			return
		}

		held := otherHub.Get(ticket.OrgUID, ticket.AgentUID)
		if held == nil {
			writer.WriteHeader(http.StatusNotFound)

			return
		}

		conn, err := websocket.Accept(writer, req, nil)
		if err != nil {
			return
		}

		relay.ServeRemote(context.WithoutCancel(req.Context()), conn, held)
	}))
	t.Cleanup(server.Close)

	ctx := checkContext(t)

	_, err := loc.dial(ctx)
	r.ErrorIs(err, relay.ErrOffline, "no server holds it")

	board.ServerURL = &server.URL

	_, err = loc.dial(ctx)
	r.ErrorIs(err, relay.ErrOffline, "that server lost it")

	disconnect := loc.connect(board, otherHub)

	dialer, err := loc.dial(ctx)
	r.NoError(err)

	conn, err := dialer.DialContext(ctx, "tcp", target)
	r.NoError(err)
	requireHello(t, conn)

	disconnect()

	_, err = conn.Read(make([]byte, 1))
	r.Error(err)
	r.ErrorIs(dialer.TunnelFailure(), relay.ErrOffline)

	long := time.Now().Add(-time.Hour)
	board.LastSeenAt = &long
	loc.connect(board, otherHub)

	_, err = loc.dial(ctx)
	r.ErrorIs(err, relay.ErrOffline, "it was not seen for long: no attempt")

	unreachable := "http://" + closedPort(t)
	now := time.Now()
	board.LastSeenAt, board.ServerURL = &now, &unreachable

	_, err = loc.dial(ctx)
	r.ErrorIs(err, relay.ErrOffline)
	r.False(errors.Is(err, relay.ErrNotHere))
}
