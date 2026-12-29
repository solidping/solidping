package checkjs

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/dop251/goja"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
)

const (
	// ResultScriptTimeout is how long a result script may run. It computes on
	// data it already has, so it needs far less than a js check.
	ResultScriptTimeout = time.Second
	// resultScriptDeadline is the whole budget, the start of the script
	// process included: a loaded host must not eat the script's own second.
	resultScriptDeadline = 5 * time.Second
	// maxResultScriptOutput caps the JSON of what a result script returns: it
	// is stored with every result of the check.
	maxResultScriptOutput = 16 * 1024
)

// ResultScriptInput is what a result script reads, each field a read-only
// global of the same meaning: `result`, `value` and `body`.
type ResultScriptInput struct {
	// Result is the check's result: status, durationMs, metrics, output.
	Result map[string]any `json:"result"`
	// Value is the received value. Left nil with a Body, it is Body parsed as
	// JSON, null when it is not JSON.
	Value any `json:"value"`
	// Body is the received text, nil when the check has none to give.
	Body *string `json:"body"`
}

// ExecuteResultScript runs a result script on its input (spec 2026-12-29-01).
//
// It runs like a js check, in a memory-limited child process, minus every
// binding that reaches outside: no http, sockets, browser or sub-checks, and
// no env or secrets. The returned status is the script's own verdict; what it
// does to the check's is the caller's business.
func ExecuteResultScript(ctx context.Context, script string, input *ResultScriptInput) *checkerdef.Result {
	ctx, cancel := context.WithTimeout(ctx, resultScriptDeadline)
	defer cancel()

	start := time.Now()

	raw, err := json.Marshal(input)
	if err != nil {
		return resultScriptError(start, "the result cannot be read by a script: "+err.Error())
	}

	cfg := &JSConfig{Script: script, Timeout: ResultScriptTimeout, ResultInput: raw}

	var result *checkerdef.Result

	if settings := currentIsolation(); settings.Enabled {
		result = executeResultScriptIsolated(ctx, cfg, settings, start)
	} else {
		result = executeResultScriptInProcess(ctx, cfg)
	}

	// Only the clock of the script ends in `timeout`, and the target had
	// nothing to do with it.
	if result.Status == checkerdef.StatusTimeout {
		result.Status = checkerdef.StatusError
	}

	if size := jsonSize(result.Output) + jsonSize(result.Metrics); size > maxResultScriptOutput {
		return resultScriptError(start, fmt.Sprintf(
			"the script returned %d bytes of output and metrics, the limit is %d", size, maxResultScriptOutput))
	}

	return result
}

func executeResultScriptIsolated(
	ctx context.Context, cfg *JSConfig, settings IsolationSettings, start time.Time,
) *checkerdef.Result {
	deadline, _ := ctx.Deadline()

	// No Globals: nothing of this process is served to the child.
	setup := &wireInit{
		Script:      cfg.Script,
		ResultInput: cfg.ResultInput,
		TimeoutNs:   int64(ResultScriptTimeout),
		DeadlineNs:  deadline.UnixNano(),
		MemoryLimit: settings.MemoryLimit,
	}

	channel := &hostChannel{runtime: newJSRuntime(ctx, cfg)}

	return channel.run(ctx, setup, settings, start, ResultScriptTimeout)
}

func executeResultScriptInProcess(ctx context.Context, cfg *JSConfig) *checkerdef.Result {
	ctx, cancel := context.WithTimeout(ctx, ResultScriptTimeout)
	defer cancel()

	runtime := newJSRuntime(ctx, cfg)
	runtime.registerLocalGlobals()
	runtime.guardBindings()

	return runtime.runScript(time.Now(), ResultScriptTimeout)
}

func resultScriptError(start time.Time, msg string) *checkerdef.Result {
	return &checkerdef.Result{
		Status:   checkerdef.StatusError,
		Duration: time.Since(start),
		Output:   map[string]any{checkerdef.OutputKeyError: msg},
	}
}

func jsonSize(val map[string]any) int {
	if len(val) == 0 {
		return 0
	}

	raw, err := json.Marshal(val)
	if err != nil {
		return 0
	}

	return len(raw)
}

// registerResultInput exposes a result script's input as deep-frozen globals.
// A js check has none of them.
func (r *jsRuntime) registerResultInput() {
	if r.config.ResultInput == nil {
		return
	}

	const parse = `(function (raw) {` + deepFreezeJS + `
  var input = JSON.parse(raw);
  if (input.value === null && input.body !== null) {
    try { input.value = JSON.parse(input.body); } catch (e) { input.value = null; }
  }
  return deepFreeze(input);
})`

	input, ok := r.callHelper(parse, string(r.config.ResultInput)).(*goja.Object)
	if !ok {
		return
	}

	for _, name := range []string{"result", "value", "body"} {
		_ = r.vm.Set(name, input.Get(name))
	}
}

// deepFreezeJS declares deepFreeze inside a helper function.
const deepFreezeJS = `
  var deepFreeze = function (o) {
    if (o === null || typeof o !== "object") { return o; }
    Object.getOwnPropertyNames(o).forEach(function (k) { deepFreeze(o[k]); });
    return Object.freeze(o);
  };`

// callHelper runs a function expression of ours on one string. nil when it
// failed.
func (r *jsRuntime) callHelper(source, arg string) goja.Value {
	fn, err := r.vm.RunString(source)
	if err != nil {
		return nil
	}

	call, ok := goja.AssertFunction(fn)
	if !ok {
		return nil
	}

	value, err := call(goja.Undefined(), r.vm.ToValue(arg))
	if err != nil {
		return nil
	}

	return value
}

// parseResultVerdict turns what a result script returned into its verdict:
// true or false like an assertion, or an object as a js check returns, whose
// status may be left out to keep the check's.
func (r *jsRuntime) parseResultVerdict(val goja.Value, duration time.Duration) *checkerdef.Result {
	if passed, ok := val.Export().(bool); ok {
		status := checkerdef.StatusUp
		if !passed {
			status = checkerdef.StatusDown
		}

		return &checkerdef.Result{Status: status, Duration: duration, Output: r.consoleOutput()}
	}

	obj, ok := val.(*goja.Object)
	if !ok || obj.ClassName() != "Object" {
		return &checkerdef.Result{
			Status: checkerdef.StatusError, Duration: duration,
			Output: r.buildOutput("the script must return true, false or an object"),
		}
	}

	status := checkerdef.StatusUp

	if raw := obj.Get(jsKeyStatus); raw != nil && !goja.IsUndefined(raw) {
		parsed, known := checkerdef.ParseStatus(raw.String())
		if !known || parsed == checkerdef.StatusTimeout {
			return &checkerdef.Result{
				Status: checkerdef.StatusError, Duration: duration,
				Output: r.buildOutput(fmt.Sprintf(
					"the script returned the unknown status %q: use up, warning, down or error", raw.String())),
			}
		}

		status = parsed
	}

	var metrics map[string]any
	if raw := obj.Get("metrics"); raw != nil && !goja.IsUndefined(raw) {
		metrics, _ = raw.Export().(map[string]any)
		dropNonFinite(metrics)
	}

	return &checkerdef.Result{
		Status: status, Duration: duration, Metrics: metrics, Output: r.buildOutputFromObj(obj),
	}
}

// noResultMessage is the error of a script that returned nothing.
func (r *jsRuntime) noResultMessage() string {
	if r.config.ResultInput != nil {
		return "the script returned nothing: return true, false or an object"
	}

	return "script must return a result object"
}

func (r *jsRuntime) consoleOutput() map[string]any {
	out := map[string]any{}
	if r.consoleBuf.Len() > 0 {
		out["console"] = r.consoleBuf.String()
	}

	return out
}
