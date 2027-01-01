// Package maildial opens the connection of the mail checks (SMTP, IMAP, POP3).
package maildial

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"time"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
)

// Options is what Dial needs besides the dialer.
type Options struct {
	Target      string
	ServerName  string
	ImplicitTLS bool
	TLSVerify   bool
}

// Dial establishes a connection, with TLS from the first byte when asked to. The
// duration covers the TLS handshake. The connection carries the deadline of ctx
// and stops reading past checkerdef.MaxDialogBytes.
func Dial(
	ctx context.Context, dialer checkerdef.ContextDialer, opts Options,
) (net.Conn, time.Duration, error) {
	connectStart := time.Now()

	conn, err := dialer.DialContext(ctx, "tcp", opts.Target)
	if err != nil {
		return nil, time.Since(connectStart), err
	}

	conn = checkerdef.LimitConn(conn, checkerdef.MaxDialogBytes)

	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}

	if !opts.ImplicitTLS {
		return conn, time.Since(connectStart), nil
	}

	tlsConn := tls.Client(conn, &tls.Config{
		ServerName:         opts.ServerName,
		InsecureSkipVerify: !opts.TLSVerify,
	})

	if err := tlsConn.HandshakeContext(ctx); err != nil {
		_ = conn.Close()

		return nil, time.Since(connectStart), fmt.Errorf("TLS handshake failed: %w", err)
	}

	return tlsConn, time.Since(connectStart), nil
}

// Failure is the result of a check that Dial could not connect: a timeout when
// the check ran out of time, and down otherwise.
func Failure(ctx context.Context, err error, start time.Time) *checkerdef.Result {
	if ctx.Err() != nil {
		return Timeout(start)
	}

	return &checkerdef.Result{
		Status:   checkerdef.StatusDown,
		Duration: time.Since(start),
		Output:   map[string]any{checkerdef.OutputKeyError: fmt.Sprintf("connection failed: %v", err)},
	}
}

// Timeout is the result of a check that ran out of time.
func Timeout(start time.Time) *checkerdef.Result {
	return &checkerdef.Result{
		Status:   checkerdef.StatusTimeout,
		Duration: time.Since(start),
		Output:   map[string]any{checkerdef.OutputKeyError: "connection timeout"},
	}
}
