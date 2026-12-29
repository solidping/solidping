package isolation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"time"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
)

var errNetworkRefused = errors.New("a check process may only open TCP connections and its check's Unix socket")

// Execute runs a check in a child process: the RunFunc its package gave to
// Serve under the same kind. A checker calls it from Execute, so every caller
// (the worker, the sub-checks of a js script, the tools) goes through it.
// timeout is the check's own, already applied by the RunFunc.
//
// The child has no network of its own. It asks for each connection, dialed
// here under ctx: the tunnel, the egress guard and the Unix socket allowlist
// apply as if the check ran in this process.
func Execute(
	ctx context.Context, kind checkerdef.CheckType, cfg checkerdef.Config, timeout time.Duration,
) (*checkerdef.Result, error) {
	start := time.Now()

	raw, err := json.Marshal(cfg)
	if err != nil {
		return nil, fmt.Errorf("encoding the check's config: %w", err)
	}

	req := &request{
		config:        raw,
		dialer:        hostDialer(ctx, cfg, timeout),
		tunneled:      checkerdef.TunnelDialerFrom(ctx) != nil,
		forcedCapture: checkerdef.ForcedCapture(ctx),
		timeout:       timeout,
	}

	done, err := execute(ctx, string(kind), req)
	if err != nil {
		return failedResult(ctx, kind, err, time.Since(start)), nil
	}

	if done.Err != "" {
		return nil, fmt.Errorf("%w: %s", errRunFailed, done.Err)
	}

	return decodeResult(done.Result)
}

// execute runs req in an idle child, or a new one. When a child that served
// earlier runs dies, one of them may be the cause: req is run again, alone in
// a new child, and that verdict is its own. Without the time for that, it timed
// out: how the child died may tell about another organization's check.
func execute(ctx context.Context, kind string, req *request) (*doneMsg, error) {
	if ctx.Err() != nil {
		return nil, errNoTime
	}

	if proc := children.take(kind); proc != nil {
		done, err := executeIn(ctx, proc, req)

		var died *DiedError
		if !errors.As(err, &died) {
			return done, err
		}

		if ctx.Err() != nil {
			slog.WarnContext(ctx, "Check process died, no time left to run the check again",
				"check_type", kind, "reason", died.Reason)

			return nil, errNoTime
		}

		slog.WarnContext(ctx, "Check process died, running the check again in a new one",
			"check_type", kind, "reason", died.Reason)
	}

	// The dials of a child run under its current run's context, not this one.
	proc, err := startProcess(kind, MemoryLimit()) //nolint:contextcheck // Same.
	if err != nil {
		return nil, fmt.Errorf("could not start the check process: %w", err)
	}

	return executeIn(ctx, proc, req)
}

// executeIn runs req in proc, then keeps proc for the next run.
func executeIn(ctx context.Context, proc *process, req *request) (*doneMsg, error) {
	active, err := proc.begin(ctx, req)
	if err != nil {
		return nil, err
	}

	done, err := proc.wait(ctx, active, req.timeout)
	proc.finish(active)

	if err != nil {
		return nil, err
	}

	children.give(proc)

	return done, nil
}

// failedResult is the result of a run whose child did not report.
func failedResult(
	ctx context.Context, kind checkerdef.CheckType, err error, duration time.Duration,
) *checkerdef.Result {
	status := checkerdef.StatusError

	switch {
	case errors.Is(err, ErrRunTimedOut), errors.Is(err, ErrRunCanceled), errors.Is(err, errNoTime):
		status = checkerdef.StatusTimeout
	default:
		slog.WarnContext(ctx, "Isolated check failed", "check_type", kind, "error", err)
	}

	return &checkerdef.Result{
		Status:   status,
		Duration: duration,
		Output:   map[string]any{checkerdef.OutputKeyError: err.Error()},
	}
}

// hostDialer dials for a child, under the rules of the check's execution
// context ctx. It is the one place an isolated check's connections come from.
func hostDialer(ctx context.Context, cfg checkerdef.Config, timeout time.Duration) checkerdef.ContextDialer {
	return checkerdef.DialerFunc(func(dialCtx context.Context, network, addr string) (net.Conn, error) {
		switch {
		case strings.HasPrefix(network, "unix"):
			// Only the socket the config names, through its allowlist.
			_, path, ok := checkerdef.LocalSocketOf(cfg)
			if !ok || path != addr {
				return nil, fmt.Errorf("%w: %s", checkerdef.ErrLocalSocketNotAllowed, addr)
			}

			return checkerdef.LocalSocketDialer(ctx, path, timeout).DialContext(dialCtx, network, addr)
		case strings.HasPrefix(network, "tcp"):
			return checkerdef.OutboundDialerOr(ctx, &net.Dialer{Timeout: timeout}).DialContext(dialCtx, network, addr)
		default:
			return nil, fmt.Errorf("%w: %s", errNetworkRefused, network)
		}
	})
}
