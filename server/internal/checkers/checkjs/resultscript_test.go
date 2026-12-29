package checkjs

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
)

func scriptInput(body string) *ResultScriptInput {
	return &ResultScriptInput{
		Result: map[string]any{
			"status": "up", "durationMs": 12.5,
			"metrics": map[string]any{"size": 3}, "output": map[string]any{"statusCode": 200},
		},
		Body: &body,
	}
}

func TestExecuteResultScriptVerdicts(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		script     string
		wantStatus checkerdef.Status
		wantOutput map[string]any
		wantError  string
	}{
		{name: "true passes", script: `return value.temp < 30;`, wantStatus: checkerdef.StatusUp},
		{name: "false fails", script: `return value.temp > 30;`, wantStatus: checkerdef.StatusDown},
		{
			name:       "an object without a status keeps the check's",
			script:     `return { output: { temp: value.temp } };`,
			wantStatus: checkerdef.StatusUp,
			wantOutput: map[string]any{"temp": 21.5},
		},
		{
			name:       "an object with a status",
			script:     `return { status: "warning", output: { message: "warm" } };`,
			wantStatus: checkerdef.StatusWarning,
			wantOutput: map[string]any{"message": "warm"},
		},
		{
			name: "reads the result",
			script: `return result.status === "up" && result.durationMs === 12.5 &&
				result.metrics.size === 3 && result.output.statusCode === 200;`,
			wantStatus: checkerdef.StatusUp,
		},
		{name: "reads the raw body", script: `return body.indexOf("21.5") > 0;`, wantStatus: checkerdef.StatusUp},
		{
			name:       "the input is read-only",
			script:     `"use strict"; result.output.statusCode = 500; return true;`,
			wantStatus: checkerdef.StatusError, wantError: "statusCode",
		},
		{
			name: "a throw is an error", script: `throw new Error("boom");`,
			wantStatus: checkerdef.StatusError, wantError: "boom",
		},
		{
			name: "nothing returned is an error", script: `value.temp;`,
			wantStatus: checkerdef.StatusError, wantError: "returned nothing",
		},
		{
			name: "a number is an error", script: `return 1;`,
			wantStatus: checkerdef.StatusError, wantError: "true, false or an object",
		},
		{
			name: "an array is an error", script: `return [];`,
			wantStatus: checkerdef.StatusError, wantError: "true, false or an object",
		},
		{
			name: "an unknown status is an error", script: `return { status: "great" };`,
			wantStatus: checkerdef.StatusError, wantError: "unknown status",
		},
		{
			name: "too much output is an error", script: `return { output: { x: "a".repeat(20000) } };`,
			wantStatus: checkerdef.StatusError, wantError: "the limit is",
		},
		{
			name: "no http", script: `return http.get("http://127.0.0.1/").status === 200;`,
			wantStatus: checkerdef.StatusError, wantError: "http",
		},
		{
			name: "no sub-check", script: `return check.run({}).status === "up";`,
			wantStatus: checkerdef.StatusError, wantError: "check",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			result := ExecuteResultScript(t.Context(), tt.script, scriptInput(`{"temp":21.5}`))

			r.Equal(tt.wantStatus, result.Status, "output: %v", result.Output)

			for key, want := range tt.wantOutput {
				r.EqualValues(want, result.Output[key])
			}

			if tt.wantError != "" {
				r.Contains(result.Output[checkerdef.OutputKeyError], tt.wantError)
			}
		})
	}
}

func TestExecuteResultScriptBodyNotJSON(t *testing.T) {
	t.Parallel()

	r := require.New(t)

	result := ExecuteResultScript(t.Context(), `return value === null && body === "OK";`, scriptInput("OK"))
	r.Equal(checkerdef.StatusUp, result.Status, "output: %v", result.Output)

	// Without any payload both are null, and a decoded value is used as is.
	result = ExecuteResultScript(t.Context(), `return value === null && body === null;`, &ResultScriptInput{})
	r.Equal(checkerdef.StatusUp, result.Status, "output: %v", result.Output)

	result = ExecuteResultScript(t.Context(), `return value.rows === 3 && body === null;`,
		&ResultScriptInput{Value: map[string]any{"rows": 3}})
	r.Equal(checkerdef.StatusUp, result.Status, "output: %v", result.Output)
}

func TestExecuteResultScriptStopsAtItsTimeout(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	start := time.Now()
	result := ExecuteResultScript(t.Context(), `while (true) {}`, scriptInput("{}"))

	r.Equal(checkerdef.StatusError, result.Status, "a script that hangs is not the target timing out")
	r.NotEmpty(result.Output[checkerdef.OutputKeyError])
	r.Less(time.Since(start), 10*time.Second)
}

func TestExecuteResultScriptRunsInAChild(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	result := ExecuteResultScript(t.Context(), `return { output: { pid: __childPid() } };`, scriptInput("{}"))

	r.Equal(checkerdef.StatusUp, result.Status, "output: %v", result.Output)
	r.NotEqual(int64(os.Getpid()), result.Output["pid"])
}

func TestExecuteResultScriptUnserializableInput(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	result := ExecuteResultScript(t.Context(), `return true;`, &ResultScriptInput{Value: make(chan int)})

	r.Equal(checkerdef.StatusError, result.Status)
	r.Contains(result.Output[checkerdef.OutputKeyError], "cannot be read by a script")
}

// Isolation off (SP_JS_ISOLATION) runs the same script in this process, with
// the same globals and still nothing that reaches outside.
func TestExecuteResultScriptInProcess(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	run := func(script string) *checkerdef.Result {
		return executeResultScriptInProcess(context.Background(), &JSConfig{
			Script: script, Timeout: ResultScriptTimeout,
			ResultInput: []byte(`{"result":{"status":"up"},"value":null,"body":"{\"a\":1}"}`),
		})
	}

	result := run(`console.log("seen"); return { output: { a: value.a }, metrics: { a: value.a, bad: NaN } };`)
	r.Equal(checkerdef.StatusUp, result.Status, "output: %v", result.Output)
	r.EqualValues(1, result.Output["a"])
	r.Contains(result.Output["console"], "seen")
	r.EqualValues(1, result.Metrics["a"])
	r.NotContains(result.Metrics, "bad")

	result = run(`console.log("why"); return false;`)
	r.Equal(checkerdef.StatusDown, result.Status)
	r.Contains(result.Output["console"], "why")

	r.Equal(checkerdef.StatusError, run(`return typeof http.get("http://127.0.0.1/");`).Status)
}

// A js check sees none of the result script's globals and must still return an
// object.
func TestJSCheckHasNoResultGlobals(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	result := runIsolated(t, `return { status: typeof result === "undefined" ? "up" : "down" };`, 5*time.Second)
	r.Equal(checkerdef.StatusUp, result.Status, "output: %v", result.Output)

	r.Equal(checkerdef.StatusError, runIsolated(t, `return true;`, 5*time.Second).Status)
}

// The examples of the result script page run as they are.
func TestResultScriptDocExamples(t *testing.T) {
	t.Parallel()

	examples := extractJSExamplesFrom(t, "../../../../web/docs/docs/features/result-script.md")

	for _, tt := range []struct {
		example string
		body    string
		want    checkerdef.Status
	}{
		{example: "queue", body: `{"queue":12}`, want: checkerdef.StatusUp},
		{example: "queue", body: `{"queue":100}`, want: checkerdef.StatusDown},
		{example: "temperature", body: `{"temperature":60}`, want: checkerdef.StatusUp},
		{example: "temperature", body: `{"temperature":75}`, want: checkerdef.StatusWarning},
		{example: "temperature", body: `{"temperature":90}`, want: checkerdef.StatusDown},
	} {
		result := ExecuteResultScript(t.Context(), requireExample(t, examples, tt.example), scriptInput(tt.body))
		require.Equal(t, tt.want, result.Status, "%s on %s: %v", tt.example, tt.body, result.Output)
	}
}
