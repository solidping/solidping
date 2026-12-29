package registry

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/checkers/isolation/isolationtest"
	"github.com/fclairamb/solidping/server/internal/egress"
)

const hostileTimeout = "5s"

func runType(
	ctx context.Context, t *testing.T, checkType checkerdef.CheckType, cfgMap map[string]any,
) *checkerdef.Result {
	t.Helper()

	checker, ok := GetChecker(checkType)
	require.True(t, ok)

	cfg, ok := ParseConfig(checkType)
	require.True(t, ok)
	require.NoError(t, cfg.FromMap(cfgMap))

	start := time.Now()
	result, err := checker.Execute(ctx, cfg)
	require.NoError(t, err)
	require.Less(t, time.Since(start), 30*time.Second)

	return result
}

// Every type that runs in a child process, against a server that answers
// anything with sizes that are all ones, then hangs up (spec 2026-12-29-02).
func TestIsolatedTypesSurviveGarbage(t *testing.T) {
	t.Parallel()

	for _, filler := range []byte{0xff, 0x7f} {
		port := isolationtest.Listen(t, func(conn net.Conn) {
			garbage := bytes.Repeat([]byte{filler}, 64<<10)

			// Some clients speak first, some wait for the server.
			_ = conn.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
			_, _ = conn.Read(make([]byte, 4096))
			_, _ = conn.Write(garbage)
			time.Sleep(200 * time.Millisecond)
		})

		target := func(extra map[string]any) map[string]any {
			cfg := map[string]any{
				"host": "127.0.0.1", "port": port, "username": "acme", "password": "secret", "timeout": hostileTimeout,
			}
			for key, value := range extra {
				cfg[key] = value
			}

			return cfg
		}

		cases := map[checkerdef.CheckType]map[string]any{
			checkerdef.CheckTypeRedis:      target(nil),
			checkerdef.CheckTypePostgreSQL: target(map[string]any{"database": "acme"}),
			checkerdef.CheckTypeMySQL:      target(nil),
			checkerdef.CheckTypeMSSQL:      target(nil),
			checkerdef.CheckTypeOracle:     target(map[string]any{"serviceName": "acme"}),
			checkerdef.CheckTypeMongoDB:    target(nil),
			checkerdef.CheckTypeClickHouse: target(nil),
			checkerdef.CheckTypeFTP:        target(map[string]any{"path": "/acme"}),
			checkerdef.CheckTypeRDP:        target(nil),
			checkerdef.CheckTypeKafka: {
				"brokers": []any{net.JoinHostPort("127.0.0.1", strconv.Itoa(port))}, "timeout": hostileTimeout,
			},
			// In the worker process, but bounded.
			checkerdef.CheckTypeMinecraft: {"host": "127.0.0.1", "port": port, "timeout": hostileTimeout},
			checkerdef.CheckTypeMQTT:      target(nil),
			checkerdef.CheckTypeSMTP:      {"host": "127.0.0.1", "port": port, "timeout": hostileTimeout},
			checkerdef.CheckTypePOP3:      {"host": "127.0.0.1", "port": port, "timeout": hostileTimeout},
			checkerdef.CheckTypeIMAP:      {"host": "127.0.0.1", "port": port, "timeout": hostileTimeout},
		}

		for checkType, cfgMap := range cases {
			t.Run(fmt.Sprintf("%s %#x", checkType, filler), func(t *testing.T) {
				t.Parallel()

				if !isolationtest.InSubprocess(t) {
					return
				}

				result := runType(t.Context(), t, checkType, cfgMap)
				require.NotEqual(t, checkerdef.StatusUp, result.Status, "%v", result.Output)
			})
		}
	}
}

// A greeting that never ends stops at the limit, long before the timeout.
func TestEndlessGreeting(t *testing.T) {
	t.Parallel()

	for checkType, greeting := range map[checkerdef.CheckType]string{
		checkerdef.CheckTypeSMTP: "220 ", checkerdef.CheckTypePOP3: "+OK ", checkerdef.CheckTypeIMAP: "* OK ",
	} {
		t.Run(string(checkType), func(t *testing.T) {
			t.Parallel()

			port := isolationtest.Listen(t, func(conn net.Conn) {
				_, err := conn.Write([]byte(greeting))
				for err == nil {
					_, err = conn.Write(bytes.Repeat([]byte("a"), 64<<10))
				}
			})

			result := runType(t.Context(), t, checkType,
				map[string]any{"host": "127.0.0.1", "port": port, "timeout": "20s"})
			require.Contains(t, []checkerdef.Status{checkerdef.StatusDown, checkerdef.StatusError}, result.Status)
		})
	}
}

// A js script runs in a child too, but its sub-checks and RDP sessions are
// served by the worker process.
func TestHostileSubCheckOfAScript(t *testing.T) {
	t.Parallel()

	if !isolationtest.InSubprocess(t) {
		return
	}

	r := require.New(t)
	run := func(reply isolationtest.Reply) *checkerdef.Result {
		return runType(t.Context(), t, checkerdef.CheckTypeJS, map[string]any{"script": fmt.Sprintf(
			`var r = solidping.check("mysql", {host: "127.0.0.1", port: %d, username: "acme"});
			return {status: "up", output: {sub: r.status, error: r.output.error, result: r.output.result}};`,
			isolationtest.Listen(t, isolationtest.MySQL(reply)),
		)})
	}

	result := run(isolationtest.Oversized)
	r.Equal(checkerdef.StatusUp, result.Status, "%v", result.Output)
	r.Equal("error", result.Output["sub"], "%v", result.Output)
	r.Contains(result.Output["error"], "the server's reply made the check fail")

	result = run(isolationtest.WellFormed)
	r.Equal("up", result.Output["sub"], "%v", result.Output)
	r.Equal("1", result.Output["result"])
}

const rdpScript = `var s = rdp.connect({host: "rdp.acme.com", username: "acme", password: "secret"});
	if (s.ok === false) { return {status: "down", output: {error: s.error}}; }
	var change = s.waitForStable();
	var pixel = s.pixel(1, 1);
	return {status: "up", output: {pixel: pixel, stable: change}};`

// runRDPScript runs the script with every dial sent to the fake server.
func runRDPScript(t *testing.T, server *isolationtest.RDP) *checkerdef.Result {
	t.Helper()

	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(isolationtest.Listen(t, server.Serve(t))))
	ctx := checkerdef.WithTunnelDialer(t.Context(), checkerdef.DialerFunc(
		func(ctx context.Context, network, target string) (net.Conn, error) {
			if target != "rdp.acme.com:3389" {
				return nil, fmt.Errorf("unexpected target %s", target) //nolint:err113 // Test.
			}

			return (&net.Dialer{}).DialContext(ctx, network, addr)
		}))

	return runType(ctx, t, checkerdef.CheckTypeJS, map[string]any{"script": rdpScript, "timeout": "20s"})
}

func TestRDPSessionOfAScript(t *testing.T) {
	t.Parallel()

	result := runRDPScript(t, &isolationtest.RDP{})
	require.Equal(t, checkerdef.StatusUp, result.Status, "%v", result.Output)
	require.Equal(t, map[string]any{"r": int64(30), "g": int64(20), "b": int64(10), "ok": true}, result.Output["pixel"])
}

func TestHostileRDPSessionOfAScript(t *testing.T) {
	t.Parallel()

	for name, server := range map[string]*isolationtest.RDP{
		"at the logon":   {InsteadOfConnect: isolationtest.EmptyPacket()},
		"on the desktop": {OnDesktop: isolationtest.EmptyPacket()},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if !isolationtest.InSubprocess(t) {
				return
			}

			result := runRDPScript(t, server)
			require.NotEqual(t, checkerdef.StatusUp, result.Status, "%v", result.Output)
			require.Contains(t, fmt.Sprint(result.Output), "invalid RDP data")
		})
	}
}

// Each type that runs in a child process, against a healthy server under an
// enforcing guard: refused when nothing allows the address, up when the guard
// does. Kafka and MongoDB have the same test next to their fake servers.
func TestIsolatedTypesFollowTheEgressPolicy(t *testing.T) {
	t.Parallel()

	loopback := []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}
	allowing := egress.New(false, egress.WithAgentPolicy(loopback, false))

	cases := map[checkerdef.CheckType]struct {
		serve func(net.Conn)
		extra map[string]any
	}{
		checkerdef.CheckTypeMySQL:      {serve: isolationtest.MySQL(isolationtest.WellFormed)},
		checkerdef.CheckTypeRedis:      {serve: isolationtest.Redis(isolationtest.WellFormed)},
		checkerdef.CheckTypeClickHouse: {serve: isolationtest.ClickHouse(isolationtest.WellFormed)},
		// The data connection goes through the guard too.
		checkerdef.CheckTypeFTP: {isolationtest.FTP(isolationtest.WellFormed), map[string]any{"path": "/acme"}},
		checkerdef.CheckTypeRDP: {serve: (&isolationtest.RDP{}).Serve(t)},
	}

	for checkType, tt := range cases {
		t.Run(string(checkType), func(t *testing.T) {
			t.Parallel()

			cfg := map[string]any{
				"host": "127.0.0.1", "port": isolationtest.Listen(t, tt.serve),
				"username": "acme", "password": "secret", "timeout": "20s",
			}
			maps.Copy(cfg, tt.extra)

			denied, text := runRegistered(t, egress.New(false), checkType, cfg)
			require.NotNil(t, denied, text)

			denied, text = runRegistered(t, allowing, checkType, cfg)
			require.Nil(t, denied, text)
			require.True(t, strings.HasPrefix(text, checkerdef.StatusUp.String()+" "), text)
		})
	}
}

// An authenticated RDP session dials through the guard, from a check and from
// a script.
func TestAuthenticatedRDPFollowsTheEgressPolicy(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	port := isolationtest.Listen(t, (&isolationtest.RDP{}).Serve(t))
	check := map[string]any{"host": "127.0.0.1", "port": port, "username": "acme", "password": "secret", "timeout": "20s"}
	script := map[string]any{
		"script": `var s = rdp.connect({host: "127.0.0.1", username: "acme", password: "secret"});
			return {status: s.ok === false ? "down" : "up", output: {error: s.error}};`,
	}

	denied, text := runRegistered(t, egress.New(false), checkerdef.CheckTypeRDP, check)
	r.NotNil(denied, text)

	allowed, text := runRegistered(t, egress.New(true), checkerdef.CheckTypeRDP, check)
	r.Nil(allowed, text)
	r.Contains(text, "up")

	denied, text = runRegistered(t, egress.New(false), checkerdef.CheckTypeJS, script)
	r.NotNil(denied, text)
}
