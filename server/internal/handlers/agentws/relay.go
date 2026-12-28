package agentws

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	agentcrypto "github.com/fclairamb/solidping/server/internal/agents"
	"github.com/fclairamb/solidping/server/internal/audit"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/base"
	"github.com/fclairamb/solidping/server/internal/relay"
)

// An agent that reports the relay capability opens connections for checks that
// run on a server (package relay): binary messages, next to the JSON frames, on
// the same WebSocket.

var errUnexpectedBinary = errors.New("binary message from an agent that relays nothing")

// relayLink is the relay side of one agent connection. The event loop opens it
// when the agent describes itself, the reader feeds it.
type relayLink struct {
	mux atomic.Pointer[relay.Mux]
}

// receive handles one binary message.
func (l *relayLink) receive(msg []byte) error {
	mux := l.mux.Load()
	if mux == nil {
		return errUnexpectedBinary
	}

	return mux.Receive(msg)
}

// SetRelays installs the hub the relaying agents of this server are found in,
// and the tickets the workers of other machines present to reach them.
func (h *Handler) SetRelays(hub *relay.Hub, tickets relay.Tickets) {
	h.relays, h.relayTickets = hub, tickets
}

// serverURL is where the workers of other machines reach this server.
func (h *Handler) serverURL() string {
	if h.cfg == nil {
		return ""
	}

	return h.cfg.Server.ResolvedInternalURL()
}

// updateRelay opens or closes the relay of a connection, after its agent
// described itself.
func (h *Handler) updateRelay(ctx context.Context, conn *websocket.Conn, state *connState) {
	description := state.agent.Description
	mux := state.relay.mux.Load()

	if h.relays == nil || state.agent.IsSystem() || !description.Relays() {
		h.closeRelay(state, relay.ErrOffline)

		return
	}

	if mux != nil {
		return
	}

	mux = relay.NewClient(relay.Sender(ctx, conn), description.Relay.Streams())
	state.relay.mux.Store(mux)
	h.relays.Add(state.agent.OrgUID(), state.agent.UID, mux)
}

func (h *Handler) closeRelay(state *connState, reason error) {
	mux := state.relay.mux.Swap(nil)
	if mux == nil {
		return
	}

	h.relays.Remove(state.agent.UID, mux)
	mux.Close(reason)
}

// recordRelayChange leaves a trace of a change of the addresses an agent
// relays to: the list is edited on the agent itself, by whoever has access to
// it.
func (h *Handler) recordRelayChange(ctx context.Context, agent *models.Agent, before, after *models.AgentRelay) {
	if agent.IsSystem() || before.Equal(after) {
		return
	}

	payload := models.JSONMap{
		models.AgentEventPayloadRegion: agent.Region,
		models.AgentEventPayloadBefore: before.Addresses(),
		models.AgentEventPayloadAfter:  after.Addresses(),
	}

	audit.Record(ctx, h.dbService, agent.OrgUID(), models.EventTypeAgentRelayChanged,
		audit.Target{Type: auditTargetAgent, UID: agent.UID, Name: agent.Name}, payload)
}

// readFrame reads the next JSON frame, handing the binary messages before it to
// the relay.
func readFrame(
	ctx context.Context, conn *websocket.Conn, live *liveness, link *relayLink, frame *agentcrypto.ClientFrame,
) error {
	for {
		kind, msg, err := conn.Read(ctx)
		if err != nil {
			return fmt.Errorf("read a message: %w", err)
		}

		if kind == websocket.MessageText {
			if err = json.Unmarshal(msg, frame); err != nil {
				_ = conn.Close(websocket.StatusInvalidFramePayloadData, "failed to unmarshal JSON")

				return fmt.Errorf("decode a frame: %w", err)
			}

			return nil
		}

		live.observe(observedFrame)

		if err = link.receive(msg); err != nil { //nolint:contextcheck // a stream outlives the message that opens it
			_ = conn.Close(CloseProtocolError, "malformed relay message")

			return err
		}
	}
}

// ServeRelay is GET /api/v1/agent/relay: a worker of another machine runs a
// check through an agent connected to this server.
func (h *Handler) ServeRelay(writer http.ResponseWriter, req *http.Request) error {
	ctx := req.Context()

	signed, ok := strings.CutPrefix(req.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return h.WriteError(writer, http.StatusUnauthorized, base.ErrorCodeNoToken, "Provide a relay ticket")
	}

	ticket, err := h.relayTickets.Verify(ctx, signed)
	if err != nil {
		return h.WriteError(writer, http.StatusUnauthorized, base.ErrorCodeInvalidToken,
			"The relay ticket is invalid or expired")
	}

	target := h.relays.Get(ticket.OrgUID, ticket.AgentUID)
	if target == nil {
		return h.WriteError(writer, http.StatusNotFound, base.ErrorCodeNotFound,
			"The agent is not connected to this server")
	}

	if !h.beginConnection() {
		return h.WriteError(writer, http.StatusServiceUnavailable, base.ErrorCodeInternalError,
			"The server is shutting down")
	}
	defer h.connsWG.Done()

	conn, err := websocket.Accept(writer, req, nil)
	if err != nil {
		return nil //nolint:nilerr // Accept answered the request
	}

	defer func() { _ = conn.CloseNow() }()

	// The deadline of an ordinary request does not apply to a connection.
	connCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	defer h.cancelOnClose(cancel)()

	started := time.Now()
	relay.ServeRemote(connCtx, conn, target)
	h.logger.DebugContext(ctx, "relayed a check",
		"agent", ticket.AgentUID, "check", ticket.CheckUID, "duration_ms", time.Since(started).Milliseconds())

	return nil
}
