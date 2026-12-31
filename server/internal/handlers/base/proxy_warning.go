package base

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
)

// UndeclaredProxyWarning logs, at most once, that a forwarded request reached a
// per-IP attempt limit while no trusted proxy is declared. Behind a real proxy
// every visitor then shares one budget, which the operator can only fix if
// something names the setting.
type UndeclaredProxyWarning struct {
	logger *slog.Logger // nil: slog.Default()
	once   sync.Once
}

// NewUndeclaredProxyWarning returns a warning that has not fired yet. Handlers
// use ProcessProxyWarning, so that the process logs it once.
func NewUndeclaredProxyWarning(logger *slog.Logger) *UndeclaredProxyWarning {
	return &UndeclaredProxyWarning{logger: logger}
}

//nolint:gochecknoglobals // "once per process" is process-wide state by definition
var processProxyWarning = NewUndeclaredProxyWarning(nil)

// ProcessProxyWarning returns the warning shared by every limit of the process.
func ProcessProxyWarning() *UndeclaredProxyWarning {
	return processProxyWarning
}

// Check logs the warning when req carries X-Forwarded-For and trustedProxies
// declares no proxy. The header's content is left out: anyone can write it.
func (w *UndeclaredProxyWarning) Check(ctx context.Context, req *http.Request, trustedProxies int) {
	if trustedProxies > 0 || req.Header.Get("X-Forwarded-For") == "" {
		return
	}

	w.once.Do(func() {
		logger := w.logger
		if logger == nil {
			logger = slog.Default()
		}

		logger.WarnContext(ctx,
			"A request with X-Forwarded-For reached a per-IP attempt limit, but no trusted proxy is declared: "+
				"the header is ignored. If this server is behind a reverse proxy, every visitor shares the "+
				"proxy's address and its budget until the setting gives the number of proxies",
			"setting", "SP_SERVER_RATE_LIMITING_TRUSTED_PROXIES")
	})
}
