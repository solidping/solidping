package base_test

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/handlers/base"
)

const forwardedAddr = "203.0.113.7"

func requestWithXFF(t *testing.T, xff string) *http.Request {
	t.Helper()

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", http.NoBody)
	if xff != "" {
		req.Header.Set("X-Forwarded-For", xff)
	}

	return req
}

func TestUndeclaredProxyWarning(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	var logs bytes.Buffer

	warning := base.NewUndeclaredProxyWarning(slog.New(slog.NewTextHandler(&logs, nil)))

	warning.Check(requestWithXFF(t, ""), 0)
	r.Empty(logs.String(), "a direct request says nothing about a proxy")

	warning.Check(requestWithXFF(t, forwardedAddr), 1)
	r.Empty(logs.String(), "the proxy is declared")

	warning.Check(requestWithXFF(t, forwardedAddr), 0)
	warning.Check(requestWithXFF(t, forwardedAddr), 0)
	r.Equal(1, strings.Count(logs.String(), "level=WARN"), "one warning, not one per request")
	r.Contains(logs.String(), "SP_SERVER_RATE_LIMITING_TRUSTED_PROXIES")
	r.NotContains(logs.String(), forwardedAddr, "the header is written by the caller")
}

// TestProcessProxyWarningIsShared: "once per process" holds across handlers
// because they all get the same warning.
func TestProcessProxyWarningIsShared(t *testing.T) {
	t.Parallel()

	require.Same(t, base.ProcessProxyWarning(), base.ProcessProxyWarning())
}

// TestUndeclaredProxyWarningDefaultLogger swaps slog.Default(), hence no
// t.Parallel().
//
//nolint:paralleltest // process-wide logger
func TestUndeclaredProxyWarningDefaultLogger(t *testing.T) {
	var logs bytes.Buffer

	previous := slog.Default()

	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	base.NewUndeclaredProxyWarning(nil).Check(requestWithXFF(t, forwardedAddr), 0)
	require.Contains(t, logs.String(), "SP_SERVER_RATE_LIMITING_TRUSTED_PROXIES")
}

func TestTrustedProxies(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	withoutConfig := base.NewHandlerBase(nil)
	r.Zero(withoutConfig.TrustedProxies())

	cfg := &config.Config{}
	handler := base.NewHandlerBase(cfg)
	r.Zero(handler.TrustedProxies())

	cfg.Server.RateLimiting.TrustedProxies = 2
	r.Equal(2, handler.TrustedProxies(), "read live")
}
