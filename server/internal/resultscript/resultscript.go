// Package resultscript runs a check's result script (spec 2026-12-29-01) on a
// result and folds the script's verdict into it.
//
// The rules, wherever the result comes from:
//
//   - The script runs only on a result that is up or warning. It can keep the
//     status or make it worse, never hide a failure (`inverted` does that).
//   - It runs before the inversion, on the executor that holds the result:
//     the worker or the private location's agent for a probe, the server for
//     a beat, an email or an MQTT message.
//   - It never runs on an evaluation of a passive check: silence is judged by
//     the period alone.
package resultscript

import (
	"context"
	"errors"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/checkers/checkjs"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

const (
	// maxConcurrent caps the result scripts a process runs at once: each one
	// is a process of its own.
	maxConcurrent = 4
	// slotWait is how long a result waits for its turn.
	slotWait = 10 * time.Second

	// Beats a check with a result script accepts: one per second on average,
	// with room for a burst.
	beatsPerSecond = 1
	beatsBurst     = 30
	// limiterIdle is when the limiter of a silent check is forgotten.
	limiterIdle = 5 * time.Minute
	// limiterSweepSize is the number of limiters past which idle ones are
	// looked for.
	limiterSweepSize = 1024
)

// Keys of the block a run leaves under checkerdef.OutputKeyResultScript.
const (
	keyStatus     = "status"
	keyDurationMs = "durationMs"
	keyOutput     = "output"
)

const (
	msgFailed  = "The result script returned false"
	msgWarning = "The result script reported a warning"
	msgError   = "The result script reported an error"
)

var (
	// ErrBusy is returned when the script got no turn: the result is left as
	// it was, and nothing says whether it is good.
	ErrBusy = errors.New("too many result scripts are running, try again")
	// ErrTooManyBeats is returned when a check with a result script receives
	// more beats than it may run scripts for.
	ErrTooManyBeats = errors.New("too many heartbeats for a check with a result script (limit: 1 per second)")
)

//nolint:gochecknoglobals // Process-wide limit.
var slots = make(chan struct{}, maxConcurrent)

// Received is what a check received, for the script's `body` and `value`.
type Received struct {
	// Sink holds the raw payload. `value` is it parsed as JSON.
	Sink *checkerdef.PayloadSink
	// Value is the received value when it is already decoded.
	Value any
}

// Apply runs script on result and folds its verdict in. A no-op without a
// script or on a result that already failed. The only error is ErrBusy (or
// the end of ctx while waiting), with result untouched.
func Apply(ctx context.Context, script string, result *checkerdef.Result, received Received) error {
	if script == "" || result == nil || !judged(result.Status) {
		return nil
	}

	release, err := acquire(ctx)
	if err != nil {
		return err
	}
	defer release()

	verdict := checkjs.ExecuteResultScript(ctx, script, buildInput(result, received))
	fold(result, verdict)

	return nil
}

// ApplyOrFail is Apply for a caller that has to record something: a result
// whose script got no turn becomes an error, never an unjudged up.
func ApplyOrFail(ctx context.Context, script string, result *checkerdef.Result, received Received) {
	if err := Apply(ctx, script, result, received); err != nil {
		fold(result, &checkerdef.Result{
			Status: checkerdef.StatusError,
			Output: map[string]any{checkerdef.OutputKeyError: "the result script did not run: " + ErrBusy.Error()},
		})
	}
}

// Store writes a judged result back into the row of a passive check. The reason
// of a worse status replaces the message too: that is what such a row shows.
func Store(judged *checkerdef.Result, row *models.Result) {
	before := *row.Status
	status := int(judged.Status)
	row.Status = &status
	row.Metrics = models.JSONMap(judged.Metrics)
	row.Output = models.JSONMap(judged.Output)

	if status != before {
		row.Output[checkerdef.OutputKeyMessage] = row.Output[checkerdef.OutputKeyError]
	}
}

// judged reports whether a script runs on a result of this status.
func judged(status checkerdef.Status) bool {
	return status == checkerdef.StatusUp || status == checkerdef.StatusWarning
}

// Missing reports whether a submitted result should carry the mark of its
// check's script and does not: the agent that produced it is too old to know
// about result scripts.
func Missing(config map[string]any, status checkerdef.Status, output map[string]any) bool {
	if checkerdef.ResultScriptFromConfig(config) == "" || !judged(status) {
		return false
	}

	_, ran := output[checkerdef.OutputKeyResultScript]

	return !ran
}

func acquire(ctx context.Context) (func(), error) {
	timer := time.NewTimer(slotWait)
	defer timer.Stop()

	select {
	case slots <- struct{}{}:
		return func() { <-slots }, nil
	case <-timer.C:
		return nil, ErrBusy
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func buildInput(result *checkerdef.Result, received Received) *checkjs.ResultScriptInput {
	view := map[string]any{
		"status":     result.Status.String(),
		"durationMs": float64(result.Duration.Microseconds()) / 1000,
		"metrics":    orEmpty(result.Metrics),
		"output":     orEmpty(result.Output),
	}

	input := &checkjs.ResultScriptInput{Result: view, Value: received.Value}

	if payload, truncated, ok := received.Sink.Payload(); ok {
		body := string(payload)
		input.Body = &body
		view["bodyTruncated"] = truncated
	}

	return input
}

func orEmpty(values map[string]any) map[string]any {
	if values == nil {
		return map[string]any{}
	}

	return values
}

// rank orders the statuses a script and a judged result can have.
func rank(status checkerdef.Status) int {
	switch status { //nolint:exhaustive // every other status is a failure
	case checkerdef.StatusUp:
		return 0
	case checkerdef.StatusWarning:
		return 1
	default:
		return 2
	}
}

// fold writes the script's verdict into the result. The script's own output
// stays under one key, so it can never replace what the check wrote.
func fold(result, verdict *checkerdef.Result) {
	output := make(map[string]any, len(result.Output)+2)
	for key, value := range result.Output {
		output[key] = value
	}

	block := map[string]any{
		keyStatus:     verdict.Status.String(),
		keyDurationMs: verdict.Duration.Milliseconds(),
	}

	if len(verdict.Output) > 0 {
		block[keyOutput] = verdict.Output
	}

	output[checkerdef.OutputKeyResultScript] = block

	if rank(verdict.Status) > rank(result.Status) {
		result.Status = verdict.Status
		output[checkerdef.OutputKeyError] = reason(verdict)
	}

	result.Output = output

	if len(verdict.Metrics) > 0 {
		metrics := make(map[string]any, len(result.Metrics)+len(verdict.Metrics))
		for key, value := range verdict.Metrics {
			metrics[key] = value
		}

		for key, value := range result.Metrics {
			metrics[key] = value
		}

		result.Metrics = metrics
	}
}

// reason is why the script changed the status: what it said, or a default.
func reason(verdict *checkerdef.Result) string {
	for _, key := range []string{checkerdef.OutputKeyError, checkerdef.OutputKeyMessage} {
		if text, ok := verdict.Output[key].(string); ok && text != "" {
			return text
		}
	}

	switch verdict.Status { //nolint:exhaustive // the statuses a verdict has
	case checkerdef.StatusWarning:
		return msgWarning
	case checkerdef.StatusError:
		return msgError
	default:
		return msgFailed
	}
}

// BeatLimiter caps how often each check may run its script on inbound beats:
// whoever holds a heartbeat token decides how many arrive.
type BeatLimiter struct {
	mu     sync.Mutex
	checks map[string]*beatBucket
}

type beatBucket struct {
	limiter *rate.Limiter
	last    time.Time
}

// NewBeatLimiter returns an empty limiter.
func NewBeatLimiter() *BeatLimiter {
	return &BeatLimiter{checks: map[string]*beatBucket{}}
}

// Allow reports whether the check may take one more beat now.
func (l *BeatLimiter) Allow(checkUID string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	bucket, known := l.checks[checkUID]
	if !known {
		if len(l.checks) >= limiterSweepSize {
			l.sweep(now)
		}

		bucket = &beatBucket{limiter: rate.NewLimiter(beatsPerSecond, beatsBurst)}
		l.checks[checkUID] = bucket
	}

	bucket.last = now

	return bucket.limiter.AllowN(now, 1)
}

func (l *BeatLimiter) sweep(now time.Time) {
	for uid, bucket := range l.checks {
		if now.Sub(bucket.last) > limiterIdle {
			delete(l.checks, uid)
		}
	}
}
