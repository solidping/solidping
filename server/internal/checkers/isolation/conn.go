package isolation

import (
	"context"
	"net"
	"sync"
	"time"
)

// childDialer is the dialer of a run in the child: the parent dials, under the
// rules of the check's own execution context, and keeps the connection.
type childDialer struct {
	link *childLink
	run  uint64
}

// DialContext implements checkerdef.ContextDialer.
func (d *childDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err //nolint:wrapcheck // The context's own error is what a dial returns.
	}

	deadline, _ := ctx.Deadline()
	reply := d.link.ask(&opMsg{
		Run: d.run, Kind: opDial, Network: network, Addr: addr, TimeNs: timeToWire(deadline),
	})

	select {
	case got := <-reply:
		if got.Err != nil {
			return nil, got.Err.Err()
		}

		return d.conn(got), nil
	case <-ctx.Done():
		// The parent may still connect: close what it opens.
		go func() {
			if got := <-reply; got.Err == nil {
				_ = d.conn(got).Close()
			}
		}()

		return nil, ctx.Err() //nolint:wrapcheck // Same.
	}
}

func (d *childDialer) conn(reply *replyMsg) *childConn {
	return &childConn{
		link: d.link, run: d.run, id: reply.Conn, local: reply.Local.Addr(), remote: reply.Remote.Addr(),
	}
}

// childConn is a connection the parent holds. A read asks for data only when
// the library wants some, so a server cannot fill the child faster than it
// reads.
type childConn struct {
	link   *childLink
	run    uint64
	id     uint64
	local  net.Addr
	remote net.Addr

	readMu  sync.Mutex
	pending []byte
	readErr error
}

func (c *childConn) do(operation *opMsg) *replyMsg {
	operation.Run, operation.Conn = c.run, c.id

	return <-c.link.ask(operation)
}

// Read implements net.Conn.
func (c *childConn) Read(buf []byte) (int, error) {
	if len(buf) == 0 {
		return 0, nil
	}

	c.readMu.Lock()
	defer c.readMu.Unlock()

	if len(c.pending) == 0 && c.readErr == nil {
		reply := c.do(&opMsg{Kind: opRead})
		c.pending, c.readErr = reply.Data, reply.Err.Err()
	}

	if len(c.pending) > 0 {
		n := copy(buf, c.pending)
		c.pending = c.pending[n:]

		return n, nil
	}

	// Reported once: after a timeout, a new deadline allows a new read.
	err := c.readErr
	c.readErr = nil

	return 0, err
}

// Write implements net.Conn.
func (c *childConn) Write(data []byte) (int, error) {
	written := 0

	for written < len(data) {
		chunk := data[written:min(len(data), written+maxWriteBytes)]
		reply := c.do(&opMsg{Kind: opWrite, Data: chunk})
		written += reply.N

		if reply.Err != nil {
			return written, reply.Err.Err()
		}
	}

	return written, nil
}

// Close implements net.Conn.
func (c *childConn) Close() error {
	return c.do(&opMsg{Kind: opClose}).Err.Err()
}

// LocalAddr implements net.Conn.
func (c *childConn) LocalAddr() net.Addr { return c.local }

// RemoteAddr implements net.Conn.
func (c *childConn) RemoteAddr() net.Addr { return c.remote }

// SetDeadline implements net.Conn.
func (c *childConn) SetDeadline(at time.Time) error {
	return c.do(&opMsg{Kind: opDeadline, ForRead: true, ForWrite: true, TimeNs: timeToWire(at)}).Err.Err()
}

// SetReadDeadline implements net.Conn.
func (c *childConn) SetReadDeadline(at time.Time) error {
	return c.do(&opMsg{Kind: opDeadline, ForRead: true, TimeNs: timeToWire(at)}).Err.Err()
}

// SetWriteDeadline implements net.Conn.
func (c *childConn) SetWriteDeadline(at time.Time) error {
	return c.do(&opMsg{Kind: opDeadline, ForWrite: true, TimeNs: timeToWire(at)}).Err.Err()
}
