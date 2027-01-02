package app

import (
	"bytes"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

var errAccessLogBoom = errors.New("boom")

// TestAccessLogCarriesStatus pins that the "HTTP request" line tells a refused
// request apart from a successful one: a 413 written by the handler (which
// returns nil to the chain) used to log exactly like a 200.
func TestAccessLogCarriesStatus(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name    string
		handler func(http.ResponseWriter, *http.Request) error
		want    []string
	}{
		{
			name: "refused upload",
			handler: func(w http.ResponseWriter, _ *http.Request) error {
				w.WriteHeader(http.StatusRequestEntityTooLarge)
				_, _ = w.Write([]byte(`{"title":"too large"}`))

				return nil
			},
			want: []string{"status=413", "size=21"},
		},
		{
			name: "implicit 200",
			handler: func(w http.ResponseWriter, _ *http.Request) error {
				_, _ = w.Write([]byte("ok"))

				return nil
			},
			want: []string{"status=200", "size=2"},
		},
		{
			name: "error without a written status",
			handler: func(_ http.ResponseWriter, _ *http.Request) error {
				return errAccessLogBoom
			},
			want: []string{"status=500", "size=0", "error=boom"},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var out bytes.Buffer

			logger := slog.New(slog.NewTextHandler(&out, nil))
			handler := accessLogMiddleware(func() *slog.Logger { return logger })(tc.handler)

			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/orgs/acme/status-pages/x/logo", nil)
			_ = handler(httptest.NewRecorder(), req)

			line := out.String()
			require.Contains(t, line, `msg="HTTP request"`)
			require.Contains(t, line, "path=/api/v1/orgs/acme/status-pages/x/logo")

			for _, want := range tc.want {
				require.Contains(t, line, want)
			}
		})
	}
}

// TestAccessLogHidesTheQuery: the token of an alert source or of a heartbeat
// may come in the query string (spec 2027-01-02-02).
func TestAccessLogHidesTheQuery(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	logger := slog.New(slog.NewTextHandler(&out, nil))
	handler := accessLogMiddleware(func() *slog.Logger { return logger })(
		func(http.ResponseWriter, *http.Request) error { return errAccessLogBoom })

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost,
		"/api/v1/alerts/acme/prometheus-prod?token=spa_secret", nil)
	req.Header.Set("Authorization", "Bearer spa_secret")

	_ = handler(httptest.NewRecorder(), req)

	require.Contains(t, out.String(), "path=/api/v1/alerts/acme/prometheus-prod")
	require.NotContains(t, out.String(), "spa_secret")
}
