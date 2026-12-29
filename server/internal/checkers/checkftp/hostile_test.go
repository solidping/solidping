package checkftp

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"runtime"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/checkers/isolation/isolationtest"
)

// countedConn counts itself out when it is closed.
type countedConn struct {
	net.Conn

	open   *atomic.Int32
	closed atomic.Bool
}

func (c *countedConn) Close() error {
	if c.closed.CompareAndSwap(false, true) {
		c.open.Add(-1)
	}

	return c.Conn.Close()
}

// countingDialer counts the connections it opens. After the first, the control
// connection, it dials dataPort instead of what is asked when it is set.
func countingDialer(dialed, open *atomic.Int32, dataPort int) checkerdef.ContextDialer {
	return checkerdef.DialerFunc(func(ctx context.Context, network, addr string) (net.Conn, error) {
		if dialed.Add(1) > 1 && dataPort != 0 {
			addr = net.JoinHostPort("127.0.0.1", strconv.Itoa(dataPort))
		}

		conn, err := (&net.Dialer{}).DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}

		open.Add(1)

		return &countedConn{Conn: conn, open: open}, nil
	})
}

type ftpRun func(context.Context, checkerdef.Config) (*checkerdef.Result, error)

func runListing(
	t *testing.T, run ftpRun, listing isolationtest.Reply, timeout time.Duration, dataPort int,
) *checkerdef.Result {
	t.Helper()

	var dialed, open atomic.Int32

	ctx := checkerdef.WithTunnelDialer(t.Context(), countingDialer(&dialed, &open, dataPort))
	start := time.Now()

	result, err := run(ctx, &FTPConfig{
		Host: "127.0.0.1", Port: isolationtest.Listen(t, isolationtest.FTP(listing)),
		Username: "acme", Password: "secret", Path: "/", Timeout: timeout,
	})
	require.NoError(t, err)
	require.Less(t, time.Since(start), timeout+3*time.Second)
	require.Equal(t, int32(2), dialed.Load())
	require.Eventually(t, func() bool { return open.Load() == 0 }, 5*time.Second, 10*time.Millisecond,
		"a connection is still open")

	return result
}

// silentPort accepts a connection and never writes on it.
func silentPort(t *testing.T) int {
	t.Helper()

	return isolationtest.Listen(t, func(conn net.Conn) { _, _ = conn.Read(make([]byte, 1)) })
}

// A listing that never ends stops at the limit; one that never comes, at the
// timeout, on the data connection too (spec 2026-12-29-02).
func TestHostileListing(t *testing.T) {
	t.Parallel()

	if !isolationtest.InSubprocess(t) {
		return
	}

	checker := &FTPChecker{}

	result := runListing(t, checker.Execute, isolationtest.Oversized, 30*time.Second, 0)
	require.Equal(t, checkerdef.StatusDown, result.Status, "%v", result.Output)
	require.Contains(t, result.Output[checkerdef.OutputKeyError], "the listing is over the 8 MiB limit")

	result = runListing(t, checker.Execute, isolationtest.Oversized, time.Second, silentPort(t))
	require.Equal(t, checkerdef.StatusTimeout, result.Status, "%v", result.Output)

	// Cut in the middle of an entry, and the server is gone.
	result = runListing(t, checker.Execute, isolationtest.Truncated, 5*time.Second, 0)
	require.NotEqual(t, checkerdef.StatusUp, result.Status, "%v", result.Output)

	result = runListing(t, checker.Execute, isolationtest.WellFormed, 5*time.Second, 0)
	require.Equal(t, checkerdef.StatusUp, result.Status, "%v", result.Output)
}

// The same without the check process, in one of the test's own where the
// goroutines can be looked at: no other test has FTP goroutines there.
func TestHostileListingLeavesNoReader(t *testing.T) {
	t.Parallel()

	if !isolationtest.InSubprocess(t) {
		return
	}

	run := func(ctx context.Context, cfg checkerdef.Config) (*checkerdef.Result, error) {
		raw, err := json.Marshal(cfg)
		require.NoError(t, err)

		return runIsolated(ctx, raw)
	}

	result := runListing(t, run, isolationtest.Oversized, 30*time.Second, 0)
	require.Contains(t, result.Output[checkerdef.OutputKeyError], "over the 8 MiB limit")

	result = runListing(t, run, isolationtest.Oversized, 500*time.Millisecond, silentPort(t))
	require.Equal(t, checkerdef.StatusTimeout, result.Status, "%v", result.Output)

	require.Eventually(t, func() bool {
		stacks := make([]byte, 1<<20)

		return !bytes.Contains(stacks[:runtime.Stack(stacks, true)], []byte("jlaffaye/ftp"))
	}, 5*time.Second, 10*time.Millisecond, "a goroutine still reads the listing")

	_, err := runIsolated(t.Context(), json.RawMessage("[]"))
	require.Error(t, err)
}
