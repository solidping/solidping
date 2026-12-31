// Package ctxerr tells a real failure from the echo of a canceled context.
package ctxerr

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
)

// CallerCanceled reports whether err is only the echo of ctx having been
// canceled: a client that closed the tab or dropped the connection, or the
// process shutting down. Neither is a server fault, so callers do not log or
// report it as one. A deadline (ours or an outgoing call's) is not filtered: a
// timeout stays a fault.
//
// database/sql rolls a transaction back as soon as its context is canceled, so
// the COMMIT that follows fails with sql.ErrTxDone, which does not wrap
// context.Canceled. On a canceled context that error is the same echo. With a
// live context it is a real double commit or rollback and stays a fault.
func CallerCanceled(ctx context.Context, err error) bool {
	if ctx == nil || !errors.Is(ctx.Err(), context.Canceled) {
		return false
	}

	return errors.Is(err, context.Canceled) || errors.Is(err, sql.ErrTxDone)
}

// LogFailure logs the failure of a best-effort step, one that degrades the
// response rather than failing it, unless the failure is only the echo of the
// caller having gone away (see CallerCanceled).
func LogFailure(ctx context.Context, logger *slog.Logger, level slog.Level, msg string, err error, args ...any) {
	if CallerCanceled(ctx, err) {
		return
	}

	logger.Log(ctx, level, msg, append([]any{"error", err}, args...)...)
}
