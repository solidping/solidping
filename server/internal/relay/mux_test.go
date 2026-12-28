package relay_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/relay"
)

// link carries the messages of one direction, in order, like a WebSocket.
type link struct {
	messages chan []byte
	closed   chan struct{}
	once     sync.Once
}

func newLink() *link {
	return &link{messages: make(chan []byte, 4), closed: make(chan struct{})}
}

func (l *link) send(msg []byte) error {
	select {
	case l.messages <- msg:
		return nil
	case <-l.closed:
		return io.ErrClosedPipe
	}
}

func (l *link) close() { l.once.Do(func() { close(l.closed) }) }

func (l *link) deliver(to *relay.Mux, failed chan<- error) {
	for {
		select {
		case msg := <-l.messages:
			if err := to.Receive(msg); err != nil {
				failed <- err

				return
			}
		case <-l.closed:
			return
		}
	}
}

// connect links a client with a relay that opens connections with dial, and
// returns the client and a function that breaks the link.
func connect(t *testing.T, dial relay.DialFunc, maxStreams int) (*relay.Mux, func()) {
	t.Helper()

	toRelay, toClient := newLink(), newLink()
	client := relay.NewClient(toRelay.send, maxStreams)
	served := relay.NewRelay(toClient.send, dial)
	failed := make(chan error, 2)

	go toRelay.deliver(served, failed)
	go toClient.deliver(client, failed)

	breakLink := func() {
		toRelay.close()
		toClient.close()
		client.Close(relay.ErrOffline)
		served.Close(relay.ErrOffline)
	}

	t.Cleanup(func() {
		breakLink()

		select {
		case err := <-failed:
			t.Errorf("protocol error: %v", err)
		default:
		}
	})

	return client, breakLink
}

func dialDirect(ctx context.Context, req *relay.OpenRequest) (net.Conn, relay.OpenResult, error) {
	var dialer net.Dialer

	conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(req.Host, strconv.Itoa(int(req.Port))))
	if err != nil {
		return nil, relay.OpenResult{}, err
	}

	return conn, relay.OpenResult{Connect: 7 * time.Millisecond, Text: conn.RemoteAddr().String()}, nil
}

// serve runs handle for each connection of a local listener.
func serve(t *testing.T, handle func(conn *net.TCPConn)) netip.AddrPort {
	t.Helper()

	listener, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })

	go func() {
		for {
			conn, err := listener.AcceptTCP()
			if err != nil {
				return
			}

			go handle(conn)
		}
	}()

	return netip.MustParseAddrPort(listener.Addr().String())
}

func open(t *testing.T, client *relay.Mux, target netip.AddrPort) (*relay.Stream, *relay.OpenResult, error) {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	return client.Open(ctx, &relay.OpenRequest{
		Network: relay.NetworkTCP, Host: target.Addr().String(), Port: target.Port(),
	})
}

func echo(conn *net.TCPConn) {
	_, _ = io.Copy(conn, conn)
	_ = conn.Close()
}

func TestStreamCarriesBothWaysPastTheWindow(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	client, _ := connect(t, dialDirect, 0)
	target := serve(t, echo)

	stream, result, err := open(t, client, target)
	r.NoError(err)
	r.Equal(target.String(), result.Text)
	r.Equal(target.String(), stream.RemoteAddr().String())
	r.Equal(7*time.Millisecond, result.Connect)

	// Several windows, so both sides had to give credit.
	sent := make([]byte, 1<<20)
	_, _ = rand.Read(sent)

	go func() {
		_, _ = stream.Write(sent)
		_ = stream.CloseWrite()
	}()

	got, err := io.ReadAll(stream)
	r.NoError(err)
	r.True(bytes.Equal(sent, got))
	r.NoError(stream.Close())
}

func TestStreamsDoNotBlockEachOther(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	client, _ := connect(t, dialDirect, 0)
	flood := serve(t, func(conn *net.TCPConn) {
		for {
			if _, err := conn.Write(make([]byte, 4096)); err != nil {
				return
			}
		}
	})

	// Nobody reads this one: it stops at its window.
	unread, _, err := open(t, client, flood)
	r.NoError(err)

	stream, _, err := open(t, client, serve(t, echo))
	r.NoError(err)
	r.NoError(stream.SetDeadline(time.Now().Add(5 * time.Second)))

	_, err = stream.Write([]byte("hello"))
	r.NoError(err)

	got := make([]byte, 5)
	_, err = io.ReadFull(stream, got)
	r.NoError(err)
	r.Equal("hello", string(got))

	r.NoError(unread.Close())
	r.NoError(stream.Close())
}

func TestFailuresOfTheTargetLookLikeADirectConnection(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	client, _ := connect(t, dialDirect, 0)

	closed, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	r.NoError(err)

	target := netip.MustParseAddrPort(closed.Addr().String())
	r.NoError(closed.Close())

	_, _, err = open(t, client, target)

	var failure *relay.Error

	r.ErrorAs(err, &failure)
	r.Equal(relay.ReasonRefused, failure.Reason)
	r.True(failure.Reason.AboutTarget())
}

// A host name the messages cannot carry fails its own check. Sent, it would be a
// malformed message, which ends the connection of every other check.
func TestHostThatDoesNotFit(t *testing.T) {
	t.Parallel()

	r := require.New(t)

	client, _ := connect(t, dialDirect, 0)

	for _, host := range []string{"", strings.Repeat("a", 256)} {
		_, _, err := client.Open(t.Context(), &relay.OpenRequest{
			Network: relay.NetworkTCP, Host: host, Port: 80, ConnectTimeout: time.Second,
		})

		var failure *relay.Error

		r.ErrorAs(err, &failure)
		r.Equal(relay.ReasonNameNotFound, failure.Reason)
	}

	stream, _, err := open(t, client, serve(t, echo))
	r.NoError(err, "the connection is still there")
	r.NoError(stream.Close())
}

func TestTargetThatBreaksTheConnection(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	client, _ := connect(t, dialDirect, 0)
	target := serve(t, func(conn *net.TCPConn) {
		_, _ = io.ReadFull(conn, make([]byte, 2))
		_ = conn.SetLinger(0)
		_ = conn.Close()
	})

	stream, _, err := open(t, client, target)
	r.NoError(err)

	_, err = stream.Write([]byte("hi"))
	r.NoError(err)

	_, err = stream.Read(make([]byte, 1))
	r.ErrorIs(err, syscall.ECONNRESET)

	_, err = stream.Write([]byte("again"))
	r.ErrorIs(err, syscall.ECONNRESET)
}

func TestReadDeadline(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	client, _ := connect(t, dialDirect, 0)

	stream, _, err := open(t, client, serve(t, echo))
	r.NoError(err)
	r.NoError(stream.SetReadDeadline(time.Now().Add(20 * time.Millisecond)))

	_, err = stream.Read(make([]byte, 1))
	r.ErrorIs(err, os.ErrDeadlineExceeded)

	// Moved, the deadline lets the stream work again.
	r.NoError(stream.SetReadDeadline(time.Now().Add(5 * time.Second)))
	_, err = stream.Write([]byte("x"))
	r.NoError(err)
	_, err = stream.Read(make([]byte, 1))
	r.NoError(err)
	r.NoError(stream.Close())
}

func TestStreamLimit(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	client, _ := connect(t, dialDirect, 0)
	target := serve(t, echo)

	stream, _, err := client.Open(t.Context(), &relay.OpenRequest{
		Network: relay.NetworkTCP, Host: target.Addr().String(), Port: target.Port(),
		ConnectTimeout: time.Second, Limit: 50 * time.Millisecond,
	})
	r.NoError(err)

	_, err = stream.Read(make([]byte, 1))
	r.ErrorIs(err, os.ErrDeadlineExceeded)
}

func TestLostConnectionIsOffline(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	client, breakLink := connect(t, dialDirect, 0)
	target := serve(t, echo)

	stream, _, err := open(t, client, target)
	r.NoError(err)

	time.AfterFunc(20*time.Millisecond, breakLink)

	_, err = stream.Read(make([]byte, 1))
	r.ErrorIs(err, relay.ErrOffline)

	_, _, err = open(t, client, target)
	r.ErrorIs(err, relay.ErrOffline)
}

func TestOpenWaitsForASlot(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	client, _ := connect(t, dialDirect, 1)
	target := serve(t, echo)

	first, _, err := open(t, client, target)
	r.NoError(err)

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()

	_, _, err = client.Open(ctx, &relay.OpenRequest{
		Network: relay.NetworkTCP, Host: target.Addr().String(), Port: target.Port(),
	})

	var failure *relay.Error

	r.ErrorAs(err, &failure)
	r.Equal(relay.ReasonBusy, failure.Reason)

	time.AfterFunc(20*time.Millisecond, func() { _ = first.Close() })

	second, _, err := open(t, client, target)
	r.NoError(err)
	r.NoError(second.Close())
}

func TestCanceledOpenFreesTheRelay(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	stopped := make(chan struct{})
	client, _ := connect(t, func(ctx context.Context, _ *relay.OpenRequest) (net.Conn, relay.OpenResult, error) {
		<-ctx.Done()
		close(stopped)

		return nil, relay.OpenResult{}, ctx.Err()
	}, 1)

	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(20*time.Millisecond, cancel)

	_, _, err := client.Open(ctx, &relay.OpenRequest{Network: relay.NetworkTCP, Host: "192.0.2.1", Port: 1})
	r.ErrorIs(err, context.Canceled)

	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		r.Fail("the relay still dials for a stream that is gone")
	}
}

func TestMalformedMessages(t *testing.T) {
	t.Parallel()

	refuse := func(context.Context, *relay.OpenRequest) (net.Conn, relay.OpenResult, error) {
		return nil, relay.OpenResult{}, &relay.Error{Reason: relay.ReasonNotAllowed}
	}
	drop := func([]byte) error { return nil }

	tests := []struct {
		name string
		mux  *relay.Mux
		msg  []byte
		bad  bool
	}{
		{"too short", relay.NewClient(drop, 0), []byte{3, 0, 0}, true},
		{"open sent to the opener", relay.NewClient(drop, 0), append([]byte{1, 0, 0, 1}, make([]byte, 20)...), true},
		{"open without a host", relay.NewRelay(drop, refuse), append([]byte{1, 0, 0, 1}, make([]byte, 16)...), true},
		{"data of an unknown stream", relay.NewClient(drop, 0), []byte{3, 0, 0, 9, 'x'}, false},
		{"unknown type", relay.NewClient(drop, 0), []byte{42, 0, 0, 9}, false},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			err := test.mux.Receive(test.msg)
			require.Equal(t, test.bad, errors.Is(err, relay.ErrMalformed))
		})
	}
}

// The bytes are a contract with the firmware (test/relay_test.c of
// solidping/esp32-agent holds the same ones).
func TestWireFormat(t *testing.T) {
	t.Parallel()

	r := require.New(t)

	var sent [][]byte

	opened := make(chan struct{}, 8)
	client := relay.NewClient(func(msg []byte) error {
		sent = append(sent, msg)
		opened <- struct{}{}

		return nil
	}, 0)

	go func() {
		<-opened
		// Stream 1 is open: 2 ms for the name, 3 ms to connect, 4096 bytes allowed.
		_ = client.Receive(append([]byte{2, 0, 0, 1, 0, 0, 0, 0, 0, 2, 0, 3, 0, 0, 0x10, 0}, "10.0.0.2:22"...))
	}()

	stream, result, err := client.Open(t.Context(), &relay.OpenRequest{
		Network: relay.NetworkTCP, Host: "nas.lan", Port: 22, ConnectTimeout: 5 * time.Second, Limit: 16 * time.Second,
	})
	r.NoError(err)
	r.Equal(append([]byte{
		1, 0, 0, 1, // open, flags, stream 1
		1, 0, 0, 22, // TCP, reserved, port 22
		0, 0, 0x13, 0x88, // 5000 ms to connect
		0, 0, 0x3e, 0x80, // 16000 ms in all
		0, 1, 0, 0, // 65536 bytes allowed
	}, "nas.lan"...), sent[0])
	r.Equal(2*time.Millisecond, result.Lookup)
	r.Equal(3*time.Millisecond, result.Connect)
	r.Equal("10.0.0.2:22", stream.RemoteAddr().String())

	_, err = stream.Write([]byte("hi"))
	r.NoError(err)
	r.Equal([]byte{3, 0, 0, 1, 'h', 'i'}, sent[1])

	r.NoError(client.Receive([]byte{3, 0, 0, 1, 'y', 'o'}))
	r.NoError(client.Receive([]byte{5, 0, 0, 1}))

	got, err := io.ReadAll(stream)
	r.NoError(err)
	r.Equal("yo", string(got))

	r.NoError(stream.Close())
	r.Equal([]byte{6, 0, 0, 1, 0}, sent[2])
}
