package isolation_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/checkers/isolation"
	"github.com/fclairamb/solidping/server/internal/checkers/isolation/isolationtest"
)

var _ = isolationtest.Setup()

func TestMain(m *testing.M) { isolationtest.Main(m) }

const (
	// Kinds are per test: they are what the pool keeps apart.
	kindPlain   = checkerdef.CheckType("test-plain")
	kindReuse   = checkerdef.CheckType("test-reuse")
	kindLeave   = checkerdef.CheckType("test-leave")
	kindLate    = checkerdef.CheckType("test-late")
	kindStale   = checkerdef.CheckType("test-stale")
	kindSession = "test-session"
)

//nolint:gochecknoinits // The child entry points must run before main.
func init() {
	for _, kind := range []checkerdef.CheckType{kindPlain, kindReuse, kindLeave, kindLate, kindStale} {
		isolation.Serve(kind, runTestCheck)
	}

	isolation.ServeSession(kindSession, openTestSession)
}

// testConfig says what the check does in the child.
type testConfig struct {
	Mode    string        `json:"mode"`
	Network string        `json:"network,omitempty"`
	Addr    string        `json:"addr,omitempty"`
	Sleep   time.Duration `json:"sleep,omitempty"`
	Bad     func()        `json:"-"`
}

func (c *testConfig) FromMap(map[string]any) error { return nil }
func (c *testConfig) GetConfig() map[string]any    { return nil }
func (c *testConfig) Validate() error              { return nil }

// LocalSocket makes the config one that may dial its socket.
func (c *testConfig) LocalSocket() (string, string) {
	if c.Mode == "talk" && c.Network == "unix" {
		return "socket", c.Addr
	}

	return "", ""
}

var errTestCheck = errors.New("the check says no")

//nolint:gochecknoglobals // What a run leaves in the child for the next one.
var leftDialer checkerdef.ContextDialer

// blocks keeps what the memory test allocates.
var blocks [][]byte //nolint:gochecknoglobals // Same.

func runTestCheck(ctx context.Context, raw json.RawMessage) (*checkerdef.Result, error) {
	cfg := &testConfig{}
	if err := json.Unmarshal(raw, cfg); err != nil {
		return nil, err
	}

	output := map[string]any{"pid": os.Getpid()}
	result := &checkerdef.Result{
		Status: checkerdef.StatusUp, Metrics: map[string]any{"int": 3, "float": 3.0}, Output: output,
	}

	switch cfg.Mode {
	case "error":
		return nil, errTestCheck
	case "bad-result":
		output["pid"] = func() {}
	case "print":
		fmt.Println("noise on stdout") //nolint:forbidigo // That is the test.
	case "describe":
		output["tunneled"] = checkerdef.Tunneled(ctx)
		output["forced"] = checkerdef.ForcedCapture(ctx)
		output["secret_env"] = os.Getenv("SP_DB_URL")
		output["nested"] = map[string]any{"list": []any{"a", 1}}
	case "panic":
		// In a goroutine: nothing recovers it.
		go func() { panic("acme library bug") }()
		select {}
	case "exit":
		os.Exit(7)
	case "memory":
		for {
			block := make([]byte, 8<<20)
			for i := range block {
				block[i] = 1
			}

			blocks = append(blocks, block)
		}
	case "hang":
		select {}
	case "sleep":
		time.Sleep(cfg.Sleep)
	case "talk":
		return result, talk(ctx, cfg, output)
	case "other-socket":
		_, err := checkerdef.TunnelDialerFrom(ctx).DialContext(ctx, "unix", cfg.Addr)
		output["denied"] = errors.Is(err, checkerdef.ErrLocalSocketNotAllowed)
	case "impatient-dial":
		short, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
		defer cancel()

		_, err := checkerdef.TunnelDialerFrom(ctx).DialContext(short, "tcp", "acme.com:1")
		output["error"] = fmt.Sprint(err)

		time.Sleep(cfg.Sleep)
	case "leave-panic":
		go func() {
			time.Sleep(cfg.Sleep)
			panic("left behind")
		}()
	case "leave-dialer":
		leftDialer = checkerdef.TunnelDialerFrom(ctx)
	case "use-left-dialer":
		_, err := leftDialer.DialContext(context.Background(), "tcp", cfg.Addr) //nolint:contextcheck // As a leftover would.
		output["error"] = fmt.Sprint(err)
	}

	return result, nil
}

// talk sends a line and reads what the server answers until it closes.
func talk(ctx context.Context, cfg *testConfig, output map[string]any) error {
	dialer := checkerdef.TunnelDialerFrom(ctx)
	if cfg.Network == "unix" {
		dialer = checkerdef.LocalSocketDialer(ctx, cfg.Addr, 0)
	}

	conn, err := dialer.DialContext(ctx, cfg.Network, cfg.Addr)
	if err != nil {
		output["dial_error"] = err.Error()
		output["denied"] = errors.Is(err, checkerdef.ErrLocalSocketNotAllowed)
		output["refused"] = errors.Is(err, syscall.ECONNREFUSED)

		return nil
	}

	output["remote"] = conn.RemoteAddr().String()
	output["local"] = conn.LocalAddr().Network()

	// A read deadline alone, which passes: the error is a timeout.
	if err = conn.SetReadDeadline(time.Now().Add(-time.Second)); err != nil {
		return err
	}

	var netErr net.Error

	_, err = conn.Read(make([]byte, 1))
	output["read_timeout"] = errors.As(err, &netErr) && netErr.Timeout() && errors.Is(err, os.ErrDeadlineExceeded)

	if err = conn.SetDeadline(time.Time{}); err != nil {
		return err
	}

	if err = conn.SetWriteDeadline(time.Now().Add(time.Minute)); err != nil {
		return err
	}

	// More than one frame each way.
	if _, err = conn.Write([]byte(strings.Repeat("x", talkBytes) + "\n")); err != nil {
		return err
	}

	got, err := io.ReadAll(conn)
	output["read"] = len(got)

	if closeErr := conn.Close(); closeErr != nil {
		return closeErr
	}

	_, afterClose := conn.Write([]byte("x"))
	output["closed"] = errors.Is(afterClose, net.ErrClosed)

	return err
}

const talkBytes = 300_000

// echoServer reads a line and sends it back.
func echoServer(t *testing.T, network, addr string) net.Listener {
	t.Helper()

	listener, err := (&net.ListenConfig{}).Listen(t.Context(), network, addr)
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })

	go func() {
		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}

			go func() {
				defer func() { _ = conn.Close() }()

				buf := make([]byte, talkBytes+1)
				_, _ = io.ReadFull(conn, buf)
				_, _ = conn.Write(buf)
			}()
		}
	}()

	return listener
}

func execute(
	ctx context.Context, t *testing.T, kind checkerdef.CheckType, cfg *testConfig, timeout time.Duration,
) *checkerdef.Result {
	t.Helper()

	result, err := isolation.Execute(ctx, kind, cfg, timeout)
	require.NoError(t, err)

	return result
}

func TestExecuteFailures(t *testing.T) {
	t.Parallel()

	tests := []struct {
		mode    string
		timeout time.Duration
		want    checkerdef.Status
		message string
	}{
		{"panic", 20 * time.Second, checkerdef.StatusError, "panic: acme library bug"},
		{"exit", 20 * time.Second, checkerdef.StatusError, "exited unexpectedly"},
		{"memory", 60 * time.Second, checkerdef.StatusError, "memory limit"},
		{"hang", 200 * time.Millisecond, checkerdef.StatusTimeout, "did not report in time"},
	}

	for _, tt := range tests {
		t.Run(tt.mode, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			result := execute(t.Context(), t, kindPlain, &testConfig{Mode: tt.mode}, tt.timeout)
			r.Equal(tt.want, result.Status, "%v", result.Output)
			r.Contains(result.Output[checkerdef.OutputKeyError], tt.message)

			if tt.want == checkerdef.StatusError {
				r.Contains(result.Output[checkerdef.OutputKeyError], "the server's reply made the check fail")
			}
		})
	}
}

func TestExecuteErrors(t *testing.T) {
	t.Parallel()

	r := require.New(t)

	_, err := isolation.Execute(t.Context(), kindPlain, &testConfig{Mode: "error"}, time.Minute)
	r.ErrorContains(err, errTestCheck.Error())

	_, err = isolation.Execute(t.Context(), kindPlain, &testConfig{Mode: "bad-result"}, time.Minute)
	r.ErrorContains(err, "encoding the result")

	_, err = isolation.Execute(t.Context(), kindPlain, badConfig{}, time.Minute)
	r.ErrorContains(err, "encoding the check's config")
}

// badConfig has no JSON form.
type badConfig struct{ Bad chan int }

func (badConfig) FromMap(map[string]any) error { return nil }
func (badConfig) GetConfig() map[string]any    { return nil }
func (badConfig) Validate() error              { return nil }

func TestExecuteCanceled(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(300*time.Millisecond, cancel)

	start := time.Now()
	result := execute(ctx, t, kindPlain, &testConfig{Mode: "hang"}, time.Minute)
	r.Equal(checkerdef.StatusTimeout, result.Status)
	r.Contains(result.Output[checkerdef.OutputKeyError], "canceled")
	r.Less(time.Since(start), 30*time.Second)

	// Over before it starts.
	result = execute(ctx, t, kindPlain, &testConfig{}, time.Minute)
	r.Equal(checkerdef.StatusTimeout, result.Status)
}

// The deadline of the context counts too when it comes first.
func TestExecuteContextDeadline(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()

	start := time.Now()
	result := execute(ctx, t, kindPlain, &testConfig{Mode: "hang"}, time.Minute)
	require.Equal(t, checkerdef.StatusTimeout, result.Status)
	require.Less(t, time.Since(start), 30*time.Second)
}

func TestExecuteConnections(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	addr := echoServer(t, "tcp", "127.0.0.1:0").Addr().String()

	result := execute(t.Context(), t, kindPlain, &testConfig{Mode: "talk", Network: "tcp", Addr: addr}, time.Minute)
	r.Equal(addr, result.Output["remote"], "%v", result.Output)
	r.Equal("tcp", result.Output["local"])
	r.Equal(talkBytes+1, result.Output["read"])
	r.Equal(true, result.Output["read_timeout"])
	r.Equal(true, result.Output["closed"])

	// The error the library sees is the one of the real connection.
	result = execute(t.Context(), t, kindPlain,
		&testConfig{Mode: "talk", Network: "tcp", Addr: "127.0.0.1:1"}, time.Minute)
	r.Equal(true, result.Output["refused"], "%v", result.Output)

	// Nothing but TCP.
	result = execute(t.Context(), t, kindPlain,
		&testConfig{Mode: "talk", Network: "udp", Addr: addr}, time.Minute)
	r.Contains(result.Output["dial_error"], "may only open TCP connections")
}

// The parent dials the socket the config names, when its allowlist has it.
func TestExecuteUnixSocket(t *testing.T) {
	t.Parallel()

	r := require.New(t)

	// Not t.TempDir: a socket path has about 100 characters.
	dir, err := os.MkdirTemp("", "iso") //nolint:usetesting // Same.
	r.NoError(err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	path := filepath.Join(dir, "acme.sock")
	echoServer(t, "unix", path)

	cfg := &testConfig{Mode: "talk", Network: "unix", Addr: path}
	allowed := checkerdef.WithLocalSocketAllowlist(t.Context(), []string{dir + "/"})

	result := execute(allowed, t, kindPlain, cfg, time.Minute)
	r.Equal(talkBytes+1, result.Output["read"], "%v", result.Output)

	result = execute(checkerdef.WithLocalSocketAllowlist(t.Context(), nil), t, kindPlain, cfg, time.Minute)
	r.Equal(true, result.Output["denied"], "%v", result.Output)

	// Allowed for the worker, but not the one of this check.
	result = execute(allowed, t, kindPlain, &testConfig{Mode: "other-socket", Addr: path}, time.Minute)
	r.Equal(true, result.Output["denied"], "%v", result.Output)
}

// A dial given up on must not leave its connection open.
func TestDialGivenUp(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	closed := make(chan struct{})
	ctx := checkerdef.WithTunnelDialer(t.Context(), checkerdef.DialerFunc(
		func(context.Context, string, string) (net.Conn, error) {
			time.Sleep(300 * time.Millisecond)

			client, server := net.Pipe()

			go func() {
				_, _ = server.Read(make([]byte, 1))
				close(closed)
			}()

			return client, nil
		}))

	result := execute(ctx, t, kindPlain, &testConfig{Mode: "impatient-dial", Sleep: time.Second}, time.Minute)
	r.Contains(result.Output["error"], context.DeadlineExceeded.Error())

	select {
	case <-closed:
	case <-time.After(10 * time.Second):
		r.Fail("the connection is still open")
	}
}

func TestFrames(t *testing.T) {
	t.Parallel()

	r := require.New(t)

	var buf bytes.Buffer

	r.NoError(isolation.WriteFrame(&buf, "hello"))

	size := buf.Len()
	body, err := isolation.ReadFrameBody(bufio.NewReader(bytes.NewReader(buf.Bytes())), 100)
	r.NoError(err)
	r.JSONEq(`"hello"`, string(body))

	_, err = isolation.ReadFrameBody(bufio.NewReader(bytes.NewReader(buf.Bytes())), 3)
	r.ErrorIs(err, isolation.ErrFrameTooLarge)

	_, err = isolation.ReadFrameBody(bufio.NewReader(bytes.NewReader(buf.Bytes()[:size-1])), 100)
	r.Error(err)

	r.Error(isolation.WriteFrame(&buf, func() {}))
}

func TestExecuteRunsOnTheTunnel(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	addr := echoServer(t, "tcp", "127.0.0.1:0").Addr().String()

	var asked []string

	ctx := checkerdef.WithTunnelDialer(t.Context(), checkerdef.DialerFunc(
		func(ctx context.Context, network, target string) (net.Conn, error) {
			asked = append(asked, target)

			return (&net.Dialer{}).DialContext(ctx, network, addr)
		}))

	result := execute(ctx, t, kindPlain, &testConfig{Mode: "talk", Network: "tcp", Addr: "db.acme.com:5"}, time.Minute)
	r.Equal(talkBytes+1, result.Output["read"], "%v", result.Output)
	r.Equal([]string{"db.acme.com:5"}, asked)

	result = execute(ctx, t, kindPlain, &testConfig{Mode: "describe"}, time.Minute)
	r.Equal(true, result.Output["tunneled"])
	r.Equal(false, result.Output["forced"])
}

func TestReuseAndRerun(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	kind := string(kindReuse)
	pid := func() any {
		return execute(t.Context(), t, kindReuse, &testConfig{}, time.Minute).Output["pid"]
	}

	first := pid()
	r.NotEqual(os.Getpid(), first)
	r.Equal(1, isolation.IdleCount(kind))
	r.Equal(first, pid(), "an idle child serves the next run")

	// Prints of a library must not break the channel.
	r.Equal(first, execute(t.Context(), t, kindReuse, &testConfig{Mode: "print"}, time.Minute).Output["pid"])

	isolation.AgeIdle(kind)
	r.Equal(first, pid())
	r.Zero(isolation.IdleCount(kind), "a child is replaced after its last run")

	second := pid()
	r.NotEqual(first, second)

	isolation.KillIdle(kind)
	r.NotEqual(second, pid(), "a dead idle child is not used")

	isolation.ExpireIdle(kind)
	r.Zero(isolation.IdleCount(kind))

	// No more than MaxIdle wait.
	var group sync.WaitGroup
	for range isolation.MaxIdle + 2 {
		group.Go(func() {
			_, _ = isolation.Execute(t.Context(), kindReuse, &testConfig{Mode: "sleep", Sleep: time.Second}, time.Minute)
		})
	}

	group.Wait()
	r.Equal(isolation.MaxIdle, isolation.IdleCount(kind))
}

// What a hostile server leaves in a child must not fail the next check.
func TestRerunAfterALeftover(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	first := execute(t.Context(), t, kindLeave,
		&testConfig{Mode: "leave-panic", Sleep: 500 * time.Millisecond}, time.Minute)
	r.Equal(checkerdef.StatusUp, first.Status)

	second := execute(t.Context(), t, kindLeave,
		&testConfig{Mode: "sleep", Sleep: 2 * time.Second}, time.Minute)
	r.Equal(checkerdef.StatusUp, second.Status, "%v", second.Output)
	r.NotEqual(first.Output["pid"], second.Output["pid"], "run again in a new child")
}

// The same with no time left to run again: the check timed out, and does not
// report what the leftover died of, which is another check's.
func TestLeftoverAfterTheDeadline(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	first := execute(t.Context(), t, kindLate,
		&testConfig{Mode: "leave-panic", Sleep: 1200 * time.Millisecond}, time.Minute)
	r.Equal(checkerdef.StatusUp, first.Status)

	// Killed one second after its deadline, so the leftover panics before that.
	ctx, cancel := context.WithTimeout(t.Context(), 800*time.Millisecond)
	defer cancel()

	second := execute(ctx, t, kindLate, &testConfig{Mode: "hang"}, time.Minute)
	r.Equal(checkerdef.StatusTimeout, second.Status, "%v", second.Output)
	r.Equal(map[string]any{checkerdef.OutputKeyError: "connection timeout"}, second.Output)
}

// A dialer kept from a run has no rights in the next one.
func TestStaleDialerIsRefused(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	addr := echoServer(t, "tcp", "127.0.0.1:0").Addr().String()

	first := execute(t.Context(), t, kindStale, &testConfig{Mode: "leave-dialer"}, time.Minute)
	second := execute(t.Context(), t, kindStale, &testConfig{Mode: "use-left-dialer", Addr: addr}, time.Minute)
	r.Equal(first.Output["pid"], second.Output["pid"])
	r.Contains(second.Output["error"], "the check is over")
}

func TestSettingsFromEnv(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	env := func(values map[string]string) func(string) string {
		return func(name string) string { return values[name] }
	}

	r.Equal(isolation.Settings{MemoryLimit: isolation.DefaultMemoryLimit}, isolation.SettingsFromEnv(env(nil)))
	r.Equal(isolation.Settings{MemoryLimit: 256 << 20, CgroupDir: "/sys/fs/cgroup/acme"},
		isolation.SettingsFromEnv(env(map[string]string{
			"SP_CHECK_MEMORY_LIMIT_MB": " 256 ", "SP_JS_CGROUP": "/sys/fs/cgroup/acme",
		})))

	for _, bad := range []string{"8", "lots", "-1"} {
		r.EqualValues(isolation.DefaultMemoryLimit,
			isolation.SettingsFromEnv(env(map[string]string{"SP_CHECK_MEMORY_LIMIT_MB": bad})).MemoryLimit, bad)
	}
}

// Not parallel: it changes the settings of the whole process.
//
//nolint:paralleltest // Same.
func TestChildThatCannotStart(t *testing.T) {
	r := require.New(t)

	previous := isolation.SetSettings(isolation.Settings{Executable: filepath.Join(t.TempDir(), "missing")})
	defer isolation.SetSettings(previous)

	r.EqualValues(isolation.DefaultMemoryLimit, isolation.MemoryLimit())

	result, err := isolation.Execute(context.Background(), "test-missing", &testConfig{}, time.Minute)
	r.NoError(err)
	r.Equal(checkerdef.StatusError, result.Status)
	r.Contains(result.Output[checkerdef.OutputKeyError], "could not start the check process")

	_, err = isolation.OpenSession(context.Background(), "test-missing", nil, &net.Dialer{}, 0, nil)
	r.ErrorContains(err, "could not start the check process")

	// A program that is not a check process.
	falseBin, lookErr := os.Stat("/usr/bin/false")
	if lookErr != nil || falseBin.IsDir() {
		t.Skip("no /usr/bin/false")
	}

	isolation.SetSettings(isolation.Settings{Executable: "/usr/bin/false"})

	result, err = isolation.Execute(context.Background(), "test-missing", &testConfig{}, time.Minute)
	r.NoError(err)
	r.Equal(checkerdef.StatusError, result.Status)
	r.Contains(result.Output[checkerdef.OutputKeyError], "exited unexpectedly")
}

// Not parallel: it sets the environment of the process.
func TestExecuteKeepsTypesAndHidesTheEnvironment(t *testing.T) {
	t.Setenv("SP_DB_URL", "postgres://acme")
	t.Setenv("TZ", "UTC")

	r := require.New(t)
	result := execute(checkerdef.WithForcedCapture(t.Context()), t, "test-plain",
		&testConfig{Mode: "describe"}, time.Minute)
	r.Equal(checkerdef.StatusUp, result.Status)
	r.Equal(map[string]any{"int": 3, "float": 3.0}, result.Metrics)
	r.Equal(map[string]any{"list": []any{"a", 1}}, result.Output["nested"])
	r.Equal(false, result.Output["tunneled"])
	r.Equal(true, result.Output["forced"])
	r.Empty(result.Output["secret_env"])
}

func TestErrorsOverTheWire(t *testing.T) {
	t.Parallel()

	r := require.New(t)

	r.NoError(isolation.ErrorOverTheWire(nil))
	r.Equal(io.EOF, isolation.ErrorOverTheWire(io.EOF), "libraries compare it with ==")

	wrapped := isolation.ErrorOverTheWire(fmt.Errorf("read: %w", io.ErrUnexpectedEOF))
	r.ErrorIs(wrapped, io.ErrUnexpectedEOF)
	r.EqualError(wrapped, "read: unexpected EOF")

	reset := isolation.ErrorOverTheWire(&net.OpError{Op: "read", Err: syscall.ECONNRESET})
	r.ErrorIs(reset, syscall.ECONNRESET)

	var netErr net.Error

	r.ErrorAs(isolation.ErrorOverTheWire(os.ErrDeadlineExceeded), &netErr)
	r.True(netErr.Timeout())
	r.ErrorAs(isolation.ErrorOverTheWire(errTestCheck), &netErr)
	r.False(netErr.Timeout())
	r.False(netErr.Temporary()) //nolint:staticcheck // Part of the interface.

	at := time.Unix(1000, 5)
	r.True(isolation.WireTime(at).Equal(at))
	r.True(isolation.WireTime(time.Time{}).IsZero())
	r.False(isolation.WireTime(time.Unix(-5, 0)).IsZero(), "a deadline far in the past stays one")
}

// openTestSession is the child's side of the sessions below.
func openTestSession(ctx context.Context, raw json.RawMessage) (isolation.Handler, any, error) {
	cfg := &testConfig{}
	if err := json.Unmarshal(raw, cfg); err != nil {
		return nil, nil, err
	}

	switch cfg.Mode {
	case "error":
		return nil, nil, errTestCheck
	case "bad-value":
		return nil, func() {}, nil
	case "refused":
		return nil, "refused", nil
	case "hang":
		select {}
	}

	return func(callCtx context.Context, method string, args json.RawMessage) (any, error) {
		switch method {
		case "echo":
			return args, nil
		case "wait":
			<-callCtx.Done()

			return "waited", nil
		case "over":
			return ctx.Err() != nil, nil
		case "crash":
			go func() { panic("acme session bug") }()
			select {}
		case "hang":
			select {}
		default:
			return nil, errTestCheck
		}
	}, "opened", nil
}

func openSession(ctx context.Context, mode string, out any) (*isolation.Session, error) {
	return isolation.OpenSession(ctx, kindSession, &testConfig{Mode: mode}, &net.Dialer{}, 1<<20, out)
}

func TestSession(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)

	defer cancel()

	var state string

	session, err := openSession(ctx, "", &state)
	r.NoError(err)
	r.Equal("opened", state)
	r.True(session.Alive())

	var text string

	r.NoError(session.Call(ctx, "echo", "hello", &text))
	r.Equal("hello", text)

	var over bool

	r.NoError(session.Call(ctx, "over", nil, &over))
	r.False(over, "the session's context lives on after the opening")

	var number int

	r.ErrorContains(session.Call(ctx, "echo", "hello", &number), "decoding the reply of echo")
	r.ErrorContains(session.Call(ctx, "unknown", nil, &text), errTestCheck.Error())
	r.ErrorContains(session.Call(ctx, "echo", make(chan int), &text), "encoding the arguments of echo")

	// The child sees the deadline of a call by itself.
	short, stop := context.WithTimeout(ctx, 200*time.Millisecond)
	defer stop()

	r.NoError(session.Call(short, "wait", nil, &text))
	r.Equal("waited", text)

	// It does not have to.
	short2, stop2 := context.WithTimeout(ctx, 100*time.Millisecond)
	defer stop2()

	r.ErrorIs(session.Call(short2, "hang", nil, &text), context.DeadlineExceeded)
	r.True(session.Alive())

	session.Close()
	session.Close()
	r.False(session.Alive())

	session, err = openSession(ctx, "", &state)
	r.NoError(err)

	var died *isolation.DiedError

	err = session.Call(ctx, "crash", nil, &text)
	r.ErrorAs(err, &died)
	r.ErrorContains(err, "acme session bug")
	r.False(session.Alive())

	r.ErrorAs(session.Call(ctx, "echo", "hello", &text), &died)
	session.Close()
}

func TestSessionThatDoesNotOpen(t *testing.T) {
	t.Parallel()

	r := require.New(t)

	var state string

	_, err := openSession(t.Context(), "error", &state)
	r.ErrorContains(err, errTestCheck.Error())

	_, err = openSession(t.Context(), "bad-value", &state)
	r.ErrorContains(err, "json")

	var number int

	_, err = openSession(t.Context(), "", &number)
	r.ErrorContains(err, "decoding the session's reply")

	_, err = isolation.OpenSession(t.Context(), kindSession, make(chan int), &net.Dialer{}, 0, &state)
	r.ErrorContains(err, "encoding the session's config")

	// The value says why it was refused, and it takes no call.
	session, err := openSession(t.Context(), "refused", &state)
	r.NoError(err)
	r.Equal("refused", state)
	r.ErrorContains(session.Call(t.Context(), "echo", "x", &state), "no session is open")
	session.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()

	_, err = openSession(ctx, "hang", &state)
	r.ErrorIs(err, isolation.ErrRunTimedOut)
}
