package relay

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"time"
)

const (
	// receiveWindow is how much one stream may receive before it is read. A
	// relay gives a smaller one: a board has little memory.
	receiveWindow = 64 << 10
	// maxWindow keeps a wrong MessageWindow from overflowing the counters.
	maxWindow = 1 << 30
	// maxServed bounds the streams the other side may open at the same time.
	maxServed = 64
	// defaultConnectTimeout is for a MessageOpen that gives none.
	defaultConnectTimeout = 15 * time.Second
	// answerMargin is how much earlier than the caller the relay gives up, so
	// that it is the one to say that the target did not answer.
	answerMargin = time.Second
	// answerMarginShare is that margin for a short timeout, as a share of it.
	answerMarginShare = 10
)

// SendFunc sends one binary message. It is safe for concurrent use, and an
// error means that the connection is lost.
type SendFunc func(msg []byte) error

// DialFunc opens the connection a MessageOpen asks for. The result's Reason is
// taken from the error when there is one.
type DialFunc func(ctx context.Context, req *OpenRequest) (net.Conn, OpenResult, error)

// Mux is one end of the streams that share a connection: the end that opens
// them (NewClient) or the end that serves them (NewRelay).
type Mux struct {
	send SendFunc
	// dial is nil on the end that opens the streams.
	dial DialFunc
	// slots bounds the streams open at the same time, nil for no bound.
	slots chan struct{}
	done  chan struct{}

	mu      sync.Mutex
	streams map[uint16]*Stream
	lastID  uint16
	closed  error
}

// NewClient returns the end that opens streams, at most maxStreams at the same
// time (zero: no limit).
func NewClient(send SendFunc, maxStreams int) *Mux {
	mux := &Mux{send: send, streams: map[uint16]*Stream{}, done: make(chan struct{})}

	if maxStreams > 0 {
		mux.slots = make(chan struct{}, maxStreams)
	}

	return mux
}

// NewRelay returns the end that opens the connections with dial and moves
// their bytes.
func NewRelay(send SendFunc, dial DialFunc) *Mux {
	return &Mux{send: send, dial: dial, streams: map[uint16]*Stream{}, done: make(chan struct{})}
}

// Done is closed when the connection is lost or closed.
func (m *Mux) Done() <-chan struct{} { return m.done }

// Err is why the connection ended, nil while it is up.
func (m *Mux) Err() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.closed
}

// Close ends every stream with err. The WebSocket belongs to the caller.
func (m *Mux) Close(err error) {
	m.mu.Lock()

	if m.closed != nil {
		m.mu.Unlock()

		return
	}

	m.closed = err
	streams := make([]*Stream, 0, len(m.streams))

	for _, stream := range m.streams {
		streams = append(streams, stream)
	}

	close(m.done)
	m.mu.Unlock()

	for _, stream := range streams {
		stream.fail(err)
	}
}

// Open opens a connection through the relay. A failure the relay reported is an
// *Error. ctx bounds the opening only.
func (m *Mux) Open(ctx context.Context, req *OpenRequest) (*Stream, *OpenResult, error) {
	// The other side takes a malformed message for a broken connection, and
	// ends the streams of every check with it.
	if req.Host == "" || len(req.Host) > maxText {
		return nil, nil, &Error{Reason: ReasonNameNotFound, Text: fmt.Sprintf("a name of %d characters", len(req.Host))}
	}

	if err := m.takeSlot(ctx); err != nil {
		return nil, nil, err
	}

	request := *req
	request.window = receiveWindow

	// The time spent waiting for a slot is gone.
	if until, ok := ctx.Deadline(); ok {
		left := time.Until(until)
		request.ConnectTimeout = left - min(answerMargin, left/answerMarginShare)
	}

	stream, err := m.add(&request)
	if err != nil {
		m.freeSlot()

		return nil, nil, err
	}

	if err = m.write(encodeOpen(stream.id, &request)); err != nil {
		return nil, nil, err
	}

	result, err := stream.awaitOpened(ctx)
	if err != nil {
		_ = stream.Close()

		// The relay answers before the caller gives up, whatever the target
		// does: silent, it is the one that is gone.
		if errors.Is(err, context.DeadlineExceeded) {
			err = ErrOffline
		}

		return nil, nil, err
	}

	if result.Reason != ReasonNone {
		failure := &Error{Reason: result.Reason, Text: result.Text}
		stream.fail(failure)

		return nil, result, failure
	}

	return stream, result, nil
}

func (m *Mux) takeSlot(ctx context.Context) error {
	if m.slots == nil {
		return nil
	}

	select {
	case m.slots <- struct{}{}:
		return nil
	case <-m.done:
		return m.Err()
	case <-ctx.Done():
		return &Error{Reason: ReasonBusy}
	}
}

func (m *Mux) freeSlot() {
	if m.slots != nil {
		<-m.slots
	}
}

// add registers a new stream of the end that opens them.
func (m *Mux) add(req *OpenRequest) (*Stream, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.closed != nil {
		return nil, m.closed
	}

	// Every number is used in turn, so a late message about a finished stream
	// does not reach a new one. Zero is never used.
	for {
		m.lastID++

		if _, used := m.streams[m.lastID]; !used && m.lastID != 0 {
			break
		}
	}

	stream := newStream(m, m.lastID, req)
	stream.allowed = req.window
	m.streams[stream.id] = stream

	return stream, nil
}

// forget drops a finished stream.
func (m *Mux) forget(stream *Stream) {
	m.mu.Lock()
	known := m.streams[stream.id] == stream

	if known {
		delete(m.streams, stream.id)
	}
	m.mu.Unlock()

	if known {
		m.freeSlot()
	}
}

func (m *Mux) write(msg []byte) error {
	if err := m.Err(); err != nil {
		return err
	}

	if err := m.send(msg); err != nil {
		m.Close(ErrOffline)

		return ErrOffline
	}

	return nil
}

// Receive handles one binary message. It never blocks. An error means that the
// other side does not follow the protocol: the caller closes the connection.
func (m *Mux) Receive(msg []byte) error {
	head, payload, err := parseHeader(msg)
	if err != nil {
		return err
	}

	if head.kind == MessageOpen {
		return m.receiveOpen(head.stream, payload)
	}

	m.mu.Lock()
	stream := m.streams[head.stream]
	m.mu.Unlock()

	// A stream this side just ended: the other side does not know yet.
	if stream == nil {
		return nil
	}

	return stream.receive(head.kind, payload)
}

func (m *Mux) receiveOpen(id uint16, payload []byte) error {
	if m.dial == nil {
		return fmt.Errorf("%w: a relay does not open streams", ErrMalformed)
	}

	req, err := decodeOpen(payload)
	if err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.closed != nil {
		return nil
	}

	if _, used := m.streams[id]; used {
		return fmt.Errorf("%w: stream %d is open already", ErrMalformed, id)
	}

	stream := newStream(m, id, req)
	stream.allowed, stream.window = receiveWindow, req.window

	if len(m.streams) >= maxServed {
		go func() { _ = m.write(encodeOpened(id, &OpenResult{Reason: ReasonBusy})) }()

		return nil
	}

	m.streams[id] = stream

	go m.serve(stream)

	return nil
}

func (s *Stream) receive(kind MessageType, payload []byte) error {
	switch kind {
	case MessageOpened:
		result, err := decodeOpened(payload)
		if err != nil {
			return err
		}

		if s.mux.dial == nil {
			s.receiveOpened(result)
		}
	case MessageData:
		if !s.receiveData(payload) {
			return fmt.Errorf("%w: stream %d sent more than allowed", ErrMalformed, s.id)
		}
	case MessageWindow:
		if len(payload) < windowSize {
			return fmt.Errorf("%w: window of %d bytes", ErrMalformed, len(payload))
		}

		s.receiveCredit(windowOf(payload))
	case MessageEnd:
		s.receiveEnd()
	case MessageReset:
		if len(payload) < resetSize {
			return fmt.Errorf("%w: empty reset", ErrMalformed)
		}

		s.fail(&Error{Reason: Reason(payload[0]), Text: clip(string(payload[resetSize:]))})
	case MessageOpen:
	default:
		// A message of a later version.
	}

	return nil
}

// serve opens the connection a stream asked for and moves its bytes until
// either side is done.
func (m *Mux) serve(stream *Stream) {
	req := &stream.request
	if req.ConnectTimeout <= 0 {
		req.ConnectTimeout = defaultConnectTimeout
	}

	ctx, cancel := context.WithTimeout(context.Background(), req.ConnectTimeout)
	defer cancel()

	// A stream ended before it opened, or a lost connection, stops the dial.
	go func() {
		_, _ = stream.awaitOpened(ctx)
		cancel()
	}()

	conn, result, err := m.dial(ctx, req)
	if err != nil {
		if result.Reason == ReasonNone {
			result.Reason = reasonOf(err)
		}

		if result.Text == "" {
			result.Text = detailOf(err)
		}

		m.answer(stream, &result)
		m.forget(stream)

		return
	}

	defer func() { _ = conn.Close() }()

	result.window = receiveWindow
	if !m.answer(stream, &result) {
		return
	}

	if req.Limit > 0 {
		limit := time.AfterFunc(time.Until(stream.started.Add(req.Limit)), func() {
			stream.end(os.ErrDeadlineExceeded, ReasonExpired, "")
		})
		defer limit.Stop()
	}

	splice(stream, conn)
}

// answer sends MessageOpened, unless the stream is over.
func (m *Mux) answer(stream *Stream, result *OpenResult) bool {
	stream.mu.Lock()
	over := stream.over != nil
	stream.result = result
	stream.notify()
	stream.mu.Unlock()

	return !over && m.write(encodeOpened(stream.id, result)) == nil
}

// splice moves the bytes between a stream and the connection to its target,
// each way until its end, then closes both.
func splice(stream *Stream, conn net.Conn) {
	toTarget := make(chan struct{})

	go func() {
		defer close(toTarget)

		_, err := io.Copy(conn, stream)
		if err == nil && !stream.isOver() {
			err = closeWrite(conn)
		}

		if err != nil {
			stream.end(err, reasonOf(err), detailOf(err))
		}

		// Unblocks the other way. Half closed, it goes on.
		if stream.isOver() {
			_ = conn.Close()
		}
	}()

	if _, err := io.Copy(stream, conn); err != nil {
		stream.end(err, reasonOf(err), detailOf(err))
	} else {
		_ = stream.CloseWrite()
	}

	<-toTarget
	_ = stream.Close()
}

func closeWrite(conn net.Conn) error {
	half, ok := conn.(interface{ CloseWrite() error })
	if !ok {
		return nil
	}

	return half.CloseWrite()
}

// detailOf is the text sent with a failure: the relay's own when it has one,
// nothing about the addresses of the machine otherwise.
func detailOf(err error) string {
	var failure *Error
	if errors.As(err, &failure) {
		return failure.Text
	}

	return ""
}
