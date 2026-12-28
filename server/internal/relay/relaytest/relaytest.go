// Package relaytest plays, in tests, an agent that relays connections.
package relaytest

import (
	"context"
	"io"
	"net"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/fclairamb/solidping/server/internal/relay"
)

// ConnectTime is how long the fake agent says it took to connect.
const ConnectTime = 3 * time.Millisecond

const queuedMessages = 64

// Connect plays an agent connected to hub, that opens connections to the
// allowed `host:port` addresses only. It returns what disconnects it.
func Connect(t *testing.T, hub *relay.Hub, orgUID, agentUID string, allowed ...string) func() {
	t.Helper()

	var toServer, toBoard relay.SendFunc

	board := relay.NewRelay(func(msg []byte) error { return toServer(msg) }, Dial(allowed...))
	server := relay.NewClient(func(msg []byte) error { return toBoard(msg) }, 0)
	toServer, toBoard = deliver(server), deliver(board)

	hub.Add(orgUID, agentUID, server)

	disconnect := func() {
		hub.Remove(agentUID, server)
		server.Close(relay.ErrOffline)
		board.Close(relay.ErrOffline)
	}
	t.Cleanup(disconnect)

	return disconnect
}

// Dial opens connections the way an agent does: to the allowed addresses only.
func Dial(allowed ...string) relay.DialFunc {
	return func(ctx context.Context, req *relay.OpenRequest) (net.Conn, relay.OpenResult, error) {
		addr := net.JoinHostPort(req.Host, strconv.Itoa(int(req.Port)))
		if !slices.Contains(allowed, addr) {
			return nil, relay.OpenResult{}, &relay.Error{Reason: relay.ReasonNotAllowed, Text: "not on the list"}
		}

		var dialer net.Dialer

		conn, err := dialer.DialContext(ctx, "tcp", addr)

		return conn, relay.OpenResult{Connect: ConnectTime, Text: addr}, err
	}
}

// deliver hands messages over in order, like a WebSocket.
func deliver(receiver *relay.Mux) relay.SendFunc {
	messages := make(chan []byte, queuedMessages)

	go func() {
		for {
			select {
			case msg := <-messages:
				_ = receiver.Receive(msg)
			case <-receiver.Done():
				return
			}
		}
	}()

	return func(msg []byte) error {
		select {
		case messages <- msg:
			return nil
		case <-receiver.Done():
			return io.ErrClosedPipe
		}
	}
}
