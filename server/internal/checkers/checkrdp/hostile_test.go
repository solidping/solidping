package checkrdp

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/checkers/isolation/isolationtest"
)

func runFakeRDP(t *testing.T, server *isolationtest.RDP, timeout time.Duration) *checkerdef.Result {
	t.Helper()

	start := time.Now()
	result, err := (&RDPChecker{}).Execute(t.Context(), &RDPConfig{
		Host: "127.0.0.1", Port: isolationtest.Listen(t, server.Serve(t)),
		Username: "acme", Password: "secret", Timeout: timeout, Screenshot: true,
	})
	require.NoError(t, err)
	require.Less(t, time.Since(start), timeout+10*time.Second)

	return result
}

func TestAuthenticatedLogon(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	result := runFakeRDP(t, &isolationtest.RDP{}, 20*time.Second)
	r.Equal(checkerdef.StatusUp, result.Status, "%v", result.Output)
	r.Equal(true, result.Output["authenticated"])
	r.Equal("logoff", result.Output["end_session"])
	r.Contains(result.Metrics, "logon_ms")
	r.NotNil(result.Diagnostics)
}

// Each packet used to panic a parser in the read loop of the library: the end
// of the worker (spec 2026-12-29-02).
func TestHostileServer(t *testing.T) {
	t.Parallel()

	servers := map[string]*isolationtest.RDP{
		"empty packet":           {InsteadOfConnect: isolationtest.EmptyPacket()},
		"empty packet later":     {OnDesktop: isolationtest.EmptyPacket()},
		"truncated connect":      {InsteadOfConnect: []byte{3, 0, 0, 9, 2, 0xf0, 0x80, 0x7f, 0x66}},
		"unexpected fast path":   {InsteadOfConnect: []byte{0, 4, 1, 1}},
		"announced, never there": {InsteadOfConnect: []byte{3, 0, 0xff, 0xff, 2, 0xf0, 0x80}},
	}

	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if !isolationtest.InSubprocess(t) {
				return
			}

			result := runFakeRDP(t, server, 5*time.Second)
			require.NotEqual(t, checkerdef.StatusUp, result.Status, "%v", result.Output)
			require.NotEmpty(t, result.Output[checkerdef.OutputKeyError])
		})
	}
}
