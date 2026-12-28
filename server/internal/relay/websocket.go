package relay

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"
)

const (
	// RemotePath is where a server gives the workers of other machines access to
	// the relays connected to it.
	RemotePath = "/api/v1/agent/relay"
	// sendTimeout bounds the sending of one message. It is long: past it the
	// WebSocket is closed, with every stream on it.
	sendTimeout = 20 * time.Second
	// keepAlive is how often a worker checks a connection it keeps.
	keepAlive = 30 * time.Second
)

// Sender sends the messages of a Mux on a WebSocket that lives as long as ctx.
// It never takes the context of one check: canceled in the middle of a message,
// it would close the WebSocket for everyone.
func Sender(ctx context.Context, conn *websocket.Conn) SendFunc {
	return func(msg []byte) error {
		sendCtx, cancel := context.WithTimeout(ctx, sendTimeout)
		defer cancel()

		return conn.Write(sendCtx, websocket.MessageBinary, msg)
	}
}

// Remote is a relay used through the server that holds its connection.
type Remote struct {
	*Mux

	conn *websocket.Conn
	stop context.CancelFunc
}

// DialRemote connects to the relay a ticket names, through the server at
// serverURL. ErrNotHere means that the relay is not connected to it. ctx bounds
// the opening only.
func DialRemote(ctx context.Context, serverURL, ticket string) (*Remote, error) {
	conn, resp, err := websocket.Dial(ctx, strings.TrimRight(serverURL, "/")+RemotePath, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + ticket}},
	})
	if resp != nil && resp.Body != nil {
		defer func() { _ = resp.Body.Close() }()
	}

	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusNotFound {
			return nil, ErrNotHere
		}

		return nil, fmt.Errorf("connect to the server that holds the relay: %w", err)
	}

	connCtx, stop := context.WithCancel(context.WithoutCancel(ctx))
	remote := &Remote{Mux: NewClient(Sender(connCtx, conn), 0), conn: conn, stop: stop}

	go remote.read(connCtx)
	go remote.ping(connCtx)

	return remote, nil
}

func (r *Remote) read(ctx context.Context) {
	defer r.Close()

	for {
		kind, msg, err := r.conn.Read(ctx)
		if err != nil || kind != websocket.MessageBinary {
			return
		}

		if err := r.Receive(msg); err != nil { //nolint:contextcheck // a stream outlives the message that opens it
			return
		}
	}
}

// ping notices a server that disappeared under a kept connection.
func (r *Remote) ping(ctx context.Context) {
	ticker := time.NewTicker(keepAlive)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		pingCtx, cancel := context.WithTimeout(ctx, sendTimeout)
		err := r.conn.Ping(pingCtx)

		cancel()

		if err != nil {
			r.Close()

			return
		}
	}
}

// Close closes the connection and every stream on it.
func (r *Remote) Close() {
	r.Mux.Close(ErrOffline)
	_ = r.conn.Close(websocket.StatusNormalClosure, "")
	r.stop()
}

// ServeRemote gives the worker at the other end of conn access to a relay
// connected to this server, until either connection ends.
func ServeRemote(ctx context.Context, conn *websocket.Conn, relay *Mux) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	mux := NewRelay(Sender(ctx, conn), relay.dialThrough)
	defer mux.Close(ErrOffline)

	go func() {
		select {
		case <-relay.Done():
			_ = conn.Close(websocket.StatusGoingAway, ErrOffline.Error())
		case <-ctx.Done():
		}
	}()

	for {
		kind, msg, err := conn.Read(ctx)
		if err != nil {
			return
		}

		if kind != websocket.MessageBinary {
			_ = conn.Close(websocket.StatusUnsupportedData, "binary messages only")

			return
		}

		if err := mux.Receive(msg); err != nil { //nolint:contextcheck // a stream outlives the message that opens it
			_ = conn.Close(websocket.StatusProtocolError, "malformed message")

			return
		}
	}
}

// dialThrough is the DialFunc of a server that passes streams on.
func (m *Mux) dialThrough(ctx context.Context, req *OpenRequest) (net.Conn, OpenResult, error) {
	stream, result, err := m.Open(ctx, req)
	if err != nil {
		return nil, resultOf(result), err
	}

	return stream, *result, nil
}

func resultOf(result *OpenResult) OpenResult {
	if result == nil {
		return OpenResult{}
	}

	return *result
}

// IsOffline reports whether err says that the relay is not connected, wherever
// that was noticed.
func IsOffline(err error) bool {
	return errors.Is(err, ErrOffline)
}
