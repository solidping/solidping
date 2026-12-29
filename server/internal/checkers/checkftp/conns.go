package checkftp

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"sync/atomic"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
)

const (
	// maxListingBytes is how much of a listing is read: far more than a
	// directory a check would point at, and little enough to keep.
	maxListingBytes = 8 << 20
	// maxControlBytes is how much is read of the control connection.
	maxControlBytes = 1 << 20
)

var errTooMuchData = errors.New("the server sent more data than the check reads")

// connections opens the connections of one FTP session: the control one first,
// then one per transfer. Each has the check's deadline, and a limit on what is
// read from it: the library keeps every line of a listing.
type connections struct {
	//nolint:containedctx // The library's dial func takes none.
	ctx       context.Context
	dialer    checkerdef.ContextDialer
	tlsConfig *tls.Config
	// implicitTLS wraps the control connection from the start. With explicit
	// TLS the library upgrades it.
	implicitTLS bool

	control   net.Conn
	overLimit atomic.Bool
}

// dial is the library's dial func. It replaces the library's own dial, TLS
// included.
func (c *connections) dial(network, address string) (net.Conn, error) {
	conn, err := c.dialer.DialContext(c.ctx, network, address)
	if err != nil {
		return nil, err
	}

	if deadline, ok := c.ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}

	if c.control != nil {
		limited := &limitedConn{Conn: conn, left: maxListingBytes, onLimit: c.stop}
		if c.tlsConfig == nil {
			return limited, nil
		}

		// The first read does the handshake: some servers only answer it once
		// the transfer command came (jlaffaye/ftp#282).
		return tls.Client(limited, c.tlsConfig), nil
	}

	c.control = conn
	limited := &limitedConn{Conn: conn, left: maxControlBytes}

	if !c.implicitTLS {
		return limited, nil
	}

	tlsConn := tls.Client(limited, c.tlsConfig)
	if err := tlsConn.HandshakeContext(c.ctx); err != nil {
		_ = conn.Close()

		return nil, err
	}

	return tlsConn, nil
}

// stop ends the session once a listing is over the limit: the library would
// wait on the control connection for the end of a transfer that has none.
func (c *connections) stop() {
	c.overLimit.Store(true)

	_ = c.control.Close()
}

// limitedConn fails its reads once left bytes were read.
type limitedConn struct {
	net.Conn

	left    int
	onLimit func()
}

func (c *limitedConn) Read(buf []byte) (int, error) {
	if c.left <= 0 {
		if c.onLimit != nil {
			c.onLimit()
		}

		return 0, errTooMuchData
	}

	n, err := c.Conn.Read(buf[:min(len(buf), c.left)])
	c.left -= n

	return n, err
}

// isTimeout reports whether a failure is the check's deadline: the context's,
// or the same one on a connection, which can fire a hair before.
func isTimeout(ctx context.Context, err error) bool {
	if ctx.Err() != nil {
		return true
	}

	var netErr net.Error

	return errors.As(err, &netErr) && netErr.Timeout()
}
