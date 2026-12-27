package base

import "log/slog"

// SetLogger injects the logger of a handler, so that a parallel test does not
// have to swap slog.Default().
func (h *HandlerBase) SetLogger(logger *slog.Logger) {
	h.logger = logger
}
