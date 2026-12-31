package statuspages

import (
	"context"
	"log/slog"

	"github.com/fclairamb/solidping/server/internal/utils/ctxerr"
)

// logLoadFailure logs the failure of one of the best-effort loaders behind a
// status page view (updates, incidents, response times, coverage…), each of
// which degrades the page rather than failing it. A visitor who closes the tab
// or navigates away cancels every loader still running: ctxerr.LogFailure logs
// nothing for those.
func logLoadFailure(ctx context.Context, level slog.Level, msg string, err error, args ...any) {
	ctxerr.LogFailure(ctx, slog.Default(), level, msg, err, args...)
}
