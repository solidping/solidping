package resultscript

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/checkers/checkjs"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

// The scripts run in this process here: the child process has its own tests in
// checkjs.
func TestMain(m *testing.M) {
	checkjs.SetIsolation(checkjs.IsolationSettings{})
	m.Run()
}

func upResult() *checkerdef.Result {
	return &checkerdef.Result{
		Status: checkerdef.StatusUp, Duration: 12 * time.Millisecond,
		Metrics: map[string]any{"size": 3},
		Output:  map[string]any{"statusCode": 200},
	}
}

func received(body string) Received {
	sink := &checkerdef.PayloadSink{}
	sink.Set([]byte(body))

	return Received{Sink: sink}
}

func TestApply(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		script     string
		base       checkerdef.Status
		wantStatus checkerdef.Status
		wantError  any
		notRun     bool
	}{
		{name: "no script", base: checkerdef.StatusUp, wantStatus: checkerdef.StatusUp, notRun: true},
		{name: "kept", script: `return value.temp < 30;`, base: checkerdef.StatusUp, wantStatus: checkerdef.StatusUp},
		{
			name: "false is down", script: `return value.temp > 30;`,
			base: checkerdef.StatusUp, wantStatus: checkerdef.StatusDown, wantError: msgFailed,
		},
		{
			name: "the script's message is the reason", script: `return {status: "down", output: {message: "cold"}};`,
			base: checkerdef.StatusUp, wantStatus: checkerdef.StatusDown, wantError: "cold",
		},
		{
			name: "warning", script: `return {status: "warning"};`,
			base: checkerdef.StatusUp, wantStatus: checkerdef.StatusWarning, wantError: msgWarning,
		},
		{
			name: "error", script: `return {status: "error"};`,
			base: checkerdef.StatusUp, wantStatus: checkerdef.StatusError, wantError: msgError,
		},
		{
			name: "a warning is not made better", script: `return true;`,
			base: checkerdef.StatusWarning, wantStatus: checkerdef.StatusWarning,
		},
		{
			name: "a failure is never judged", script: `return true;`,
			base: checkerdef.StatusDown, wantStatus: checkerdef.StatusDown, notRun: true,
		},
		{
			name: "a run in progress is never judged", script: `return false;`,
			base: checkerdef.StatusRunning, wantStatus: checkerdef.StatusRunning, notRun: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			result := upResult()
			result.Status = tt.base

			r.NoError(Apply(t.Context(), tt.script, result, received(`{"temp":21}`)))
			r.Equal(tt.wantStatus, result.Status, "output: %v", result.Output)
			r.Equal(tt.wantError, result.Output[checkerdef.OutputKeyError])
			r.Equal(200, result.Output["statusCode"], "what the check wrote stays")

			_, ran := result.Output[checkerdef.OutputKeyResultScript]
			r.Equal(!tt.notRun, ran)
		})
	}
}

func TestApplyFoldsOutputAndMetrics(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	result := upResult()

	r.NoError(Apply(t.Context(),
		`return {output: {statusCode: 1, trunc: result.bodyTruncated}, metrics: {size: 99, temp: value.temp}};`,
		result, received(`{"temp":21}`)))

	r.Equal(200, result.Output["statusCode"])
	r.Equal(3, result.Metrics["size"], "the check's own metric wins")
	r.EqualValues(21, result.Metrics["temp"])

	block, ok := result.Output[checkerdef.OutputKeyResultScript].(map[string]any)
	r.True(ok)
	r.Equal("up", block[keyStatus])
	r.Contains(block, keyDurationMs)

	own, ok := block[keyOutput].(map[string]any)
	r.True(ok)
	r.EqualValues(1, own["statusCode"])
	r.Equal(false, own["trunc"])
}

func TestApplyWithoutMetricsNorPayload(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	result := &checkerdef.Result{Status: checkerdef.StatusUp}

	r.NoError(Apply(t.Context(),
		`return body === null && Object.keys(result.metrics).length === 0;`, result, Received{}))
	r.Equal(checkerdef.StatusUp, result.Status, "output: %v", result.Output)
	r.NoError(Apply(t.Context(), `return false;`, nil, Received{}))
}

// A result whose script got no turn is left alone by Apply, and is an error,
// never an unjudged up, for a caller that has to record something.
//
//nolint:paralleltest // takes every slot of the process
func TestApplyWithoutASlot(t *testing.T) {
	r := require.New(t)

	for range maxConcurrent {
		slots <- struct{}{}
	}

	defer func() {
		for range maxConcurrent {
			<-slots
		}
	}()

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()

	result := upResult()
	r.Error(Apply(ctx, `return true;`, result, Received{}))
	r.Equal(upResult(), result)

	ApplyOrFail(ctx, `return true;`, result, Received{})
	r.Equal(checkerdef.StatusError, result.Status)
	r.Contains(result.Output[checkerdef.OutputKeyError], "did not run")
}

func TestStore(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	up := int(checkerdef.StatusUp)
	row := &models.Result{Status: &up, Output: models.JSONMap{"message": "Heartbeat received"}}

	judged := &checkerdef.Result{
		Status: checkerdef.StatusDown,
		Output: map[string]any{"message": "Heartbeat received", "error": "no rows"},
	}
	Store(judged, row)
	r.Equal(int(checkerdef.StatusDown), *row.Status)
	r.Equal("no rows", row.Output["message"])

	row.Status = &up
	Store(&checkerdef.Result{Status: checkerdef.StatusUp, Output: map[string]any{"message": "ok"}}, row)
	r.Equal("ok", row.Output["message"])
}

func TestMissing(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	scripted := map[string]any{checkerdef.ResultScriptConfigKey: "return true;"}
	marked := map[string]any{checkerdef.OutputKeyResultScript: map[string]any{}}

	r.True(Missing(scripted, checkerdef.StatusUp, nil))
	r.True(Missing(scripted, checkerdef.StatusWarning, nil))
	r.False(Missing(scripted, checkerdef.StatusUp, marked))
	r.False(Missing(scripted, checkerdef.StatusDown, nil))
	r.False(Missing(map[string]any{}, checkerdef.StatusUp, nil))
}

func TestBeatLimiter(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	limiter := NewBeatLimiter()
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)

	for range beatsBurst {
		r.True(limiter.Allow("a", now))
	}

	r.False(limiter.Allow("a", now), "the burst is used up")
	r.True(limiter.Allow("b", now), "another check has its own")
	r.True(limiter.Allow("a", now.Add(time.Second)), "one more each second")

	// Idle checks are forgotten once there are many.
	for i := range limiterSweepSize {
		limiter.Allow(string(rune('A'+i)), now)
	}

	limiter.Allow("late", now.Add(limiterIdle+time.Minute))
	r.Len(limiter.checks, 1)
}
