package checkredis_test

import (
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/checkers/checkredis"
	"github.com/fclairamb/solidping/server/internal/checkers/isolation/isolationtest"
)

func runFake(t *testing.T, reply isolationtest.Reply) *checkerdef.Result {
	t.Helper()

	const timeout = 10 * time.Second

	start := time.Now()
	result, err := (&checkredis.RedisChecker{}).Execute(t.Context(), &checkredis.RedisConfig{
		Host: "127.0.0.1", Port: isolationtest.Listen(t, isolationtest.Redis(reply)),
		Password: "secret", Timeout: timeout,
	})
	require.NoError(t, err)
	require.Less(t, time.Since(start), 2*timeout)

	return result
}

// A hostile reply ends the check process, never the caller's (spec
// 2026-12-29-02).
func TestHostileReply(t *testing.T) {
	t.Parallel()

	if !isolationtest.InSubprocess(t) {
		return
	}

	result := runFake(t, isolationtest.Oversized)
	require.Equal(t, checkerdef.StatusError, result.Status, "%v", result.Output)
	require.Contains(t, result.Output[checkerdef.OutputKeyError], "the server's reply made the check fail")

	// The next check is not affected.
	result = runFake(t, isolationtest.WellFormed)
	require.Equal(t, checkerdef.StatusUp, result.Status, "%v", result.Output)
}

func TestTruncatedReply(t *testing.T) {
	t.Parallel()

	result := runFake(t, isolationtest.Truncated)
	require.NotEqual(t, checkerdef.StatusUp, result.Status, "%v", result.Output)
	require.NotEmpty(t, result.Output[checkerdef.OutputKeyError])
}

func TestWellFormedReply(t *testing.T) {
	t.Parallel()

	result := runFake(t, isolationtest.WellFormed)
	require.Equal(t, checkerdef.StatusUp, result.Status, "%v", result.Output)
	require.Equal(t, map[string]any{
		"host": "127.0.0.1", "port": result.Output["port"], "result": "PONG",
	}, result.Output)
	require.ElementsMatch(t, []string{"ping_time_ms", "total_time_ms"}, slices.Collect(maps.Keys(result.Metrics)))
}
