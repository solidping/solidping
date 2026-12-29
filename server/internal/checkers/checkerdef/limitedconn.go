package checkerdef

import (
	"errors"
	"net"
)

// ErrTooMuchData fails a read of a LimitedConn that reached its limit.
var ErrTooMuchData = errors.New("the server sent too much data")

// MaxDialogBytes is a generous limit for the connection of a line protocol
// (SMTP, POP3, IMAP, WHOIS): what a check exchanges on it is a few KiB.
const MaxDialogBytes = 1 << 20

// LimitedConn is a connection that stops reading after a fixed amount: a line
// that never ends is otherwise kept whole in memory until the timeout.
type LimitedConn struct {
	net.Conn

	// OnLimit, when set, is called by the read that finds the limit reached.
	OnLimit func()

	left int
}

// LimitConn lets conn read up to limit bytes, then fail with ErrTooMuchData.
func LimitConn(conn net.Conn, limit int) *LimitedConn {
	return &LimitedConn{Conn: conn, left: limit}
}

// Read implements net.Conn.
func (c *LimitedConn) Read(buf []byte) (int, error) {
	if c.left <= 0 {
		if c.OnLimit != nil {
			c.OnLimit()
		}

		return 0, ErrTooMuchData
	}

	n, err := c.Conn.Read(buf[:min(len(buf), c.left)])
	c.left -= n

	return n, err //nolint:wrapcheck // The connection's own error is what the libraries expect.
}
