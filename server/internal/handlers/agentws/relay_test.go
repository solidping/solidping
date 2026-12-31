package agentws_test

import (
	"bufio"
	"context"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/stretchr/testify/require"

	agentcrypto "github.com/fclairamb/solidping/server/internal/agents"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/agentws"
	"github.com/fclairamb/solidping/server/internal/integrations/relaytunnel"
	"github.com/fclairamb/solidping/server/internal/relay"
	"github.com/fclairamb/solidping/server/internal/relay/relaytest"
	"github.com/fclairamb/solidping/server/internal/signingkeys"
)

// relayEnv is a server that agents relaying connections are connected to.
type relayEnv struct {
	*env

	hub     *relay.Hub
	tickets relay.Tickets
	conn    *websocket.Conn
	agent   string
}

func newRelayEnv(t *testing.T) *relayEnv {
	t.Helper()

	renv := &relayEnv{hub: relay.NewHub(), tickets: relay.Tickets{Keys: func() signingkeys.Source {
		return signingkeys.Static([]byte("secret"))
	}}}
	renv.env = newEnvConfigured(t, nil, func(handler *agentws.Handler) {
		handler.SetRelays(renv.hub, renv.tickets)
	})

	conn, _, enrolled := renv.enroll(renv.mintToken(), "board")
	renv.conn, renv.agent = conn, enrolled.AgentUID

	return renv
}

// describe tells the server what the board relays to, none meaning nothing.
func (e *relayEnv) describe(allowed ...string) {
	e.t.Helper()

	frame := agentcrypto.ClientFrame{
		Type: agentcrypto.MsgTypeDescribe, Software: "esp32-agent", Version: "0.6.0",
		CheckTypes: []string{"tcp"}, Capabilities: []string{models.CapabilityIPv4},
	}
	if len(allowed) > 0 {
		frame.Capabilities = append(frame.Capabilities, models.CapabilityRelay)
		frame.Relay = &models.AgentRelay{Allow: allowed, MaxStreams: 2}
	}

	require.NoError(e.t, wsjson.Write(e.t.Context(), e.conn, frame))
	// The next answer proves that the description was handled.
	claimJobs(e.t, e.conn, agentcrypto.ClientFrame{})
}

// serveBoard plays the board from here on: nothing else reads its connection.
func (e *relayEnv) serveBoard(allowed ...string) {
	ctx := e.t.Context()
	board := relay.NewRelay(relay.Sender(ctx, e.conn), relaytest.Dial(allowed...))

	go func() {
		defer board.Close(relay.ErrOffline)

		for {
			kind, msg, err := e.conn.Read(ctx)
			if err != nil {
				return
			}

			if kind == websocket.MessageBinary {
				_ = board.Receive(msg) //nolint:contextcheck // a stream outlives the message that opens it
			}
		}
	}()
}

func (e *relayEnv) dialRemote() (*relay.Remote, error) {
	signed, err := e.tickets.Sign(e.t.Context(), e.org.UID, e.agent, "check-1")
	require.NoError(e.t, err)

	remote, err := relay.DialRemote(e.t.Context(), e.server.URL, signed)
	if err == nil {
		e.t.Cleanup(remote.Close)
	}

	return remote, err
}

// relayChanges are the recorded changes of what the agents relay to.
func (e *relayEnv) relayChanges() []*models.Event {
	e.t.Helper()

	var changes []*models.Event

	require.NoError(e.t, e.dbSvc.DB().NewSelect().Model(&changes).
		Where("event_type = ?", models.EventTypeAgentRelayChanged).Order("created_at").Scan(e.t.Context()))

	return changes
}

func TestRelayThroughAnAgent(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	e := newRelayEnv(t)
	target := strings.TrimPrefix(e.server.URL, "http://")

	_, err := e.dialRemote()
	r.ErrorIs(err, relay.ErrNotHere, "the board did not describe itself yet")

	e.describe()

	_, err = e.dialRemote()
	r.ErrorIs(err, relay.ErrNotHere, "the board relays nothing")

	e.describe(target)
	e.serveBoard(target)

	agent, err := e.dbSvc.GetAgent(t.Context(), e.agent)
	r.NoError(err)
	r.Equal([]string{target}, agent.Description.Relay.Allow)
	r.True(agent.Description.Relays())

	remote, err := e.dialRemote()
	r.NoError(err)

	// A request through both WebSockets, the board connecting to the target.
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	addr := netip.MustParseAddrPort(target)
	stream, result, err := remote.Open(ctx, &relay.OpenRequest{
		Network: relay.NetworkTCP, Host: addr.Addr().String(), Port: addr.Port(),
	})
	r.NoError(err)
	r.Equal(relaytest.ConnectTime, result.Connect)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+target+"/unknown", nil)
	r.NoError(err)
	r.NoError(req.Write(stream))

	resp, err := http.ReadResponse(bufio.NewReader(stream), req)
	r.NoError(err)
	r.NoError(resp.Body.Close())
	r.Equal(http.StatusNotFound, resp.StatusCode)

	// The board leaves: the worker of the other machine learns it.
	r.NoError(e.conn.CloseNow())
	r.Eventually(func() bool { return e.hub.Get(e.org.UID, e.agent) == nil }, 5*time.Second, 5*time.Millisecond)
	r.Eventually(func() bool { return remote.Err() != nil }, 5*time.Second, 5*time.Millisecond)
}

func TestRelayRefusesOtherTickets(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	e := newRelayEnv(t)
	e.describe("10.0.0.1:22")

	for _, authorization := range []string{"", "Bearer ", "Bearer forged"} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, e.server.URL+relay.RemotePath, nil)
		r.NoError(err)
		req.Header.Set("Authorization", authorization)

		resp, err := http.DefaultClient.Do(req)
		r.NoError(err)
		r.NoError(resp.Body.Close())
		r.Equal(http.StatusUnauthorized, resp.StatusCode)
	}

	// The agent of another organization.
	signed, err := e.tickets.Sign(t.Context(), "another-org", e.agent, "check-1")
	r.NoError(err)

	_, err = relay.DialRemote(t.Context(), e.server.URL, signed)
	r.ErrorIs(err, relay.ErrNotHere)
}

// The list is edited on the board: a change leaves a trace, and an empty list
// ends the relay.
func TestRelayListChanges(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	e := newRelayEnv(t)

	e.describe()
	e.describe("10.0.0.1:22")
	e.describe("10.0.0.1:22")

	mux := e.hub.Get(e.org.UID, e.agent)
	r.NotNil(mux)

	e.describe("10.0.0.0/24:22", "nas.lan")
	r.Same(mux, e.hub.Get(e.org.UID, e.agent), "the streams go on")

	e.describe()
	r.Nil(e.hub.Get(e.org.UID, e.agent))
	r.ErrorIs(mux.Err(), relay.ErrOffline)

	changes := e.relayChanges()
	r.Len(changes, 3)
	r.Equal([]any{"10.0.0.1:22"}, changes[1].Payload[models.AgentEventPayloadBefore])
	r.Equal([]any{"10.0.0.0/24:22", "nas.lan"}, changes[1].Payload[models.AgentEventPayloadAfter])
}

// A board enrolls again at each start, before it connects and describes itself.
// Until then it still relays what it last described: a check through it finds it
// offline, which defers the run, instead of failing.
func TestRelayListOutlivesARestart(t *testing.T) {
	t.Parallel()

	const address = "10.0.0.1:22"

	for _, test := range []struct {
		name string
		// enrollCapabilities and enrollRelay are what the restarted board says
		// about the relay when it enrolls.
		enrollCapabilities []string
		enrollRelay        *models.AgentRelay
		// describes is its list on the connection that follows.
		describes []string
		changes   int
	}{
		{name: "same list", describes: []string{address}, changes: 1},
		{name: "changed list", describes: []string{"10.0.0.0/24:22"}, changes: 2},
		{name: "removed list", changes: 2},
		{
			name:               "changed list, already in the enrollment",
			enrollCapabilities: []string{models.CapabilityRelay},
			enrollRelay:        &models.AgentRelay{Allow: []string{"10.0.0.0/24:22"}},
			describes:          []string{"10.0.0.0/24:22"}, changes: 2,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			e := newRelayEnv(t)
			board := e.newDevice()
			board.approve(time.Now().Add(time.Hour))

			dial := func() error {
				_, err := relaytunnel.Dial(t.Context(), &relaytunnel.Router{
					Agents: e.dbSvc, Hub: e.hub, Tickets: e.tickets,
				}, relaytunnel.Location{OrgUID: e.org.UID, Region: testRegion})

				return err
			}

			status, enrolled := board.enroll()
			r.Equal(http.StatusOK, status)
			r.ErrorIs(dial(), relaytunnel.ErrNoRelay, "it never described a relay")

			e.conn, e.agent = board.connect(enrolled.AgentUID), enrolled.AgentUID
			e.describe(address)
			r.NoError(dial())
			r.Len(e.relayChanges(), 1)

			r.NoError(e.conn.CloseNow())
			r.Eventually(func() bool { return e.hub.Get(e.org.UID, e.agent) == nil }, 5*time.Second, 5*time.Millisecond)

			board.description.Capabilities = append(board.description.Capabilities, test.enrollCapabilities...)
			board.description.Relay = test.enrollRelay
			board.description.CheckTypes = []string{"tcp", "http"}

			status, _ = board.enroll()
			r.Equal(http.StatusOK, status)

			agent, err := e.dbSvc.GetAgent(t.Context(), e.agent)
			r.NoError(err)
			r.Equal([]string{"tcp", "http"}, agent.Description.CheckTypes, "the rest of the description is the new one")
			r.Equal([]string{models.CapabilityIPv4, models.CapabilityRelay}, agent.Description.Capabilities)
			r.Equal([]string{address}, agent.Description.Relay.Addresses())
			r.ErrorIs(dial(), relay.ErrOffline)

			e.conn = board.connect(e.agent)
			e.describe(test.describes...)

			agent, err = e.dbSvc.GetAgent(t.Context(), e.agent)
			r.NoError(err)
			r.Equal(len(test.describes) > 0, agent.Description.Relays())

			changes := e.relayChanges()
			r.Len(changes, test.changes)

			if test.changes > 1 {
				r.Equal([]any{address}, changes[1].Payload[models.AgentEventPayloadBefore])
				r.Len(changes[1].Payload[models.AgentEventPayloadAfter], len(test.describes))
			}
		})
	}
}

// An agent that announced no relay may not send binary messages.
func TestUnexpectedBinaryMessageClosesTheConnection(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	e := newRelayEnv(t)
	r.NoError(e.conn.Write(t.Context(), websocket.MessageBinary, []byte{5, 0, 0, 1}))

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	for {
		if _, _, err := e.conn.Read(ctx); err != nil {
			r.Equal(agentws.CloseProtocolError, websocket.CloseStatus(err))

			return
		}
	}
}

// The workers of other machines need the address of the server that holds the
// connection.
func TestServerAddressIsStoredWithTheAgent(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	e := newEnv(t)
	_, _, enrolled := e.enroll(e.mintToken(), "board")

	// The server stores it just after the hello that enroll waits for.
	r.Eventually(func() bool {
		agent, err := e.dbSvc.GetAgent(t.Context(), enrolled.AgentUID)

		return err == nil && agent.ServerURL != nil && agent.LastSeenAt != nil
	}, 5*time.Second, 5*time.Millisecond)
}
