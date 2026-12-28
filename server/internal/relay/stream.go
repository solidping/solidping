package relay

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"strconv"
	"sync"
	"syscall"
	"time"
)

const networkTCP = "tcp"

// Stream is one connection through the relay. It is a net.Conn.
type Stream struct {
	mux     *Mux
	id      uint16
	request OpenRequest
	// started is when MessageOpen left, or arrived.
	started time.Time
	// writeMu keeps the messages of one Write together.
	writeMu sync.Mutex

	mu sync.Mutex
	// changed is closed and replaced each time the fields below change.
	changed chan struct{}
	result  *OpenResult
	// received is what the other side sent and nobody read yet.
	received []byte
	// consumed is what was read since the last MessageWindow.
	consumed uint32
	// allowed is what the other side may still send.
	allowed uint32
	// window is what this side may still send.
	window uint32
	// peerEnded and ended: no more data from the other side, from this one.
	peerEnded bool
	ended     bool
	// over ends the stream: what was received can still be read.
	over error

	readDeadline  deadline
	writeDeadline deadline
}

var _ net.Conn = (*Stream)(nil)

func newStream(mux *Mux, id uint16, req *OpenRequest) *Stream {
	return &Stream{
		mux: mux, id: id, request: *req, started: time.Now(),
		changed:       make(chan struct{}),
		readDeadline:  newDeadline(),
		writeDeadline: newDeadline(),
	}
}

// notify wakes up everyone waiting on the stream. The caller holds mu.
func (s *Stream) notify() {
	close(s.changed)
	s.changed = make(chan struct{})
}

// Read implements net.Conn.
func (s *Stream) Read(buf []byte) (int, error) {
	for {
		s.mu.Lock()

		if len(s.received) > 0 {
			n := copy(buf, s.received)
			s.received = s.received[n:]
			more := s.creditLocked(n)
			s.mu.Unlock()

			if more > 0 {
				_ = s.mux.write(encodeWindow(s.id, more))
			}

			return n, nil
		}

		if s.peerEnded {
			s.mu.Unlock()

			return 0, io.EOF
		}

		if s.over != nil {
			err := s.over
			s.mu.Unlock()

			return 0, s.readError(err)
		}

		changed := s.changed
		s.mu.Unlock()

		select {
		case <-changed:
		case <-s.readDeadline.expired():
			return 0, os.ErrDeadlineExceeded
		}
	}
}

// creditLocked counts n bytes as read and returns how many more the other side
// may be told to send, zero while that is not worth a message.
func (s *Stream) creditLocked(n int) uint32 {
	s.consumed += uint32(n)

	if s.peerEnded || s.over != nil || s.consumed < receiveWindow/2 {
		return 0
	}

	more := s.consumed
	s.consumed = 0
	s.allowed += more

	return more
}

func (s *Stream) readError(err error) error {
	var failure *Error

	if !errors.As(err, &failure) {
		return err
	}

	// The other side needs the stream no more: the end of the data.
	if failure.Reason == ReasonNone {
		return io.EOF
	}

	return targetError("read", s.RemoteAddr(), s.request.Host, failure)
}

// Write implements net.Conn.
func (s *Stream) Write(data []byte) (int, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	written := 0

	for written < len(data) {
		n, err := s.reserve(len(data) - written)
		if err != nil {
			return written, err
		}

		if err := s.mux.write(encodeData(s.id, data[written:written+n])); err != nil {
			return written, err
		}

		written += n
	}

	return written, nil
}

// reserve waits until the other side accepts more data and returns how many of
// the wanted bytes fit in the next message.
func (s *Stream) reserve(wanted int) (int, error) {
	for {
		s.mu.Lock()

		if s.over != nil || s.ended {
			err := s.over
			s.mu.Unlock()

			return 0, s.writeError(err)
		}

		if s.window > 0 {
			n := min(wanted, MaxData, int(s.window))
			s.window -= uint32(n)
			s.mu.Unlock()

			return n, nil
		}

		changed := s.changed
		s.mu.Unlock()

		select {
		case <-changed:
		case <-s.writeDeadline.expired():
			return 0, os.ErrDeadlineExceeded
		}
	}
}

func (s *Stream) writeError(err error) error {
	var failure *Error

	switch {
	case err == nil, errors.As(err, &failure) && failure.Reason == ReasonNone:
		return &net.OpError{
			Op: "write", Net: networkTCP, Addr: s.RemoteAddr(), Err: os.NewSyscallError("write", syscall.EPIPE),
		}
	case failure != nil:
		return targetError("write", s.RemoteAddr(), s.request.Host, failure)
	default:
		return err
	}
}

// CloseWrite says that this side has no more data to send. The other side can
// still send.
func (s *Stream) CloseWrite() error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	s.mu.Lock()

	if s.over != nil || s.ended {
		s.mu.Unlock()

		return nil
	}

	s.ended = true
	finished := s.peerEnded
	s.notify()
	s.mu.Unlock()

	err := s.mux.write(newMessage(MessageEnd, s.id, 0))

	if finished {
		s.mux.forget(s)
	}

	return err
}

// Close implements net.Conn.
func (s *Stream) Close() error {
	s.end(net.ErrClosed, ReasonNone, "")

	return nil
}

// end ends the stream on this side with err and tells the other side why,
// unless the stream is over already.
func (s *Stream) end(err error, reason Reason, text string) {
	s.mu.Lock()

	if s.over != nil {
		s.mu.Unlock()

		return
	}

	// Both sides said they were done: there is nothing left to tell.
	silent := s.ended && s.peerEnded
	s.over = err
	s.notify()
	s.mu.Unlock()

	if !silent {
		_ = s.mux.write(encodeReset(s.id, reason, text))
	}

	s.mux.forget(s)
}

// fail ends the stream without telling the other side, which said it itself or
// is gone.
func (s *Stream) fail(err error) {
	s.mu.Lock()

	if s.over == nil {
		s.over = err
		s.notify()
	}

	s.mu.Unlock()
	s.mux.forget(s)
}

// Lost reports whether the stream ended because its relay went away.
func (s *Stream) Lost() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return errors.Is(s.over, ErrOffline)
}

func (s *Stream) isOver() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.over != nil
}

// awaitOpened waits for the answer to MessageOpen.
func (s *Stream) awaitOpened(ctx context.Context) (*OpenResult, error) {
	for {
		s.mu.Lock()
		result, over, changed := s.result, s.over, s.changed
		s.mu.Unlock()

		if result != nil {
			return result, nil
		}

		if over != nil {
			return nil, over
		}

		select {
		case <-changed:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// receiveOpened handles MessageOpened.
func (s *Stream) receiveOpened(res *OpenResult) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.result != nil {
		return
	}

	s.result, s.window = res, res.window
	s.notify()
}

// receiveData handles MessageData. It returns false when the other side sent
// more than it was allowed to.
func (s *Stream) receiveData(data []byte) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.over != nil {
		return true
	}

	if len(data) > int(s.allowed) || s.peerEnded {
		return false
	}

	s.allowed -= uint32(len(data))
	s.received = append(s.received, data...)
	s.notify()

	return true
}

// receiveCredit handles MessageWindow.
func (s *Stream) receiveCredit(more uint32) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.window += min(more, maxWindow-min(s.window, maxWindow))
	s.notify()
}

// receiveEnd handles MessageEnd.
func (s *Stream) receiveEnd() {
	s.mu.Lock()
	s.peerEnded = true
	finished := s.ended
	s.notify()
	s.mu.Unlock()

	if finished {
		s.mux.forget(s)
	}
}

// LocalAddr implements net.Conn. The address the relay connects from is not
// known.
func (s *Stream) LocalAddr() net.Addr { return address("relay") }

// RemoteAddr implements net.Conn: the address the relay connected to, or the
// one asked for as long as it has not.
func (s *Stream) RemoteAddr() net.Addr {
	s.mu.Lock()
	result := s.result
	s.mu.Unlock()

	return remoteAddr(&s.request, result)
}

func remoteAddr(req *OpenRequest, result *OpenResult) net.Addr {
	target := net.JoinHostPort(req.Host, strconv.Itoa(int(req.Port)))

	if result != nil && result.Reason == ReasonNone && result.Text != "" {
		target = result.Text
	}

	if parsed, err := netip.ParseAddrPort(target); err == nil {
		return net.TCPAddrFromAddrPort(parsed)
	}

	return address(target)
}

// SetDeadline implements net.Conn.
func (s *Stream) SetDeadline(at time.Time) error {
	s.readDeadline.set(at)
	s.writeDeadline.set(at)

	return nil
}

// SetReadDeadline implements net.Conn.
func (s *Stream) SetReadDeadline(at time.Time) error {
	s.readDeadline.set(at)

	return nil
}

// SetWriteDeadline implements net.Conn.
func (s *Stream) SetWriteDeadline(at time.Time) error {
	s.writeDeadline.set(at)

	return nil
}

// address is a net.Addr that is not an IP address.
type address string

func (a address) Network() string { return networkTCP }
func (a address) String() string  { return string(a) }

// deadline is a point in time that can move, as a channel closed once it is
// past.
type deadline struct {
	mu    sync.Mutex
	timer *time.Timer
	done  chan struct{}
}

func newDeadline() deadline {
	return deadline{done: make(chan struct{})}
}

func (d *deadline) set(when time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.timer != nil && !d.timer.Stop() {
		// The timer fired: wait for it to close the channel.
		<-d.done
	}

	d.timer = nil

	closed := isClosed(d.done)

	if when.IsZero() {
		if closed {
			d.done = make(chan struct{})
		}

		return
	}

	if wait := time.Until(when); wait > 0 {
		if closed {
			d.done = make(chan struct{})
		}

		done := d.done
		d.timer = time.AfterFunc(wait, func() { close(done) })

		return
	}

	if !closed {
		close(d.done)
	}
}

func (d *deadline) expired() <-chan struct{} {
	d.mu.Lock()
	defer d.mu.Unlock()

	return d.done
}

func isClosed(done <-chan struct{}) bool {
	select {
	case <-done:
		return true
	default:
		return false
	}
}
