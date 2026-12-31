package app

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/config"
)

// TestServeAppRootRedirect covers the "/" hop. It is a 302, never a 301: the
// destination depends on the visitor and has already moved once, and browsers
// cache a permanent redirect essentially forever.
func TestServeAppRootRedirect(t *testing.T) {
	t.Parallel()

	const dashboard = "/d/"

	for _, tc := range []struct {
		name, host, cookie, want string
	}{
		{"cloud, newcomer or crawler", "solidping.io", "", marketingSiteURL},
		{"cloud, any spelling of the host", "SolidPing.io.:443", "", marketingSiteURL},
		{"cloud, unrelated cookie", "solidping.io", "sidebar_state=true", marketingSiteURL},
		{"cloud, empty marker", "solidping.io", "signed_in_before=", marketingSiteURL},
		{"cloud, live session", "solidping.io", "access_token=tok", dashboard},
		{"cloud, expired session", "solidping.io", "signed_in_before=1", dashboard},
		{"self-hosted", "monitor.acme.com", "", dashboard},
		{"localhost", "localhost:4000", "", dashboard},
		{"lookalike host", "solidping.io.evil.test", "", dashboard},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := require.New(t)

			server := &Server{config: &config.Config{}}
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", http.NoBody)
			req.Host = tc.host

			if tc.cookie != "" {
				req.Header.Set("Cookie", tc.cookie)
			}

			w := httptest.NewRecorder()
			r.NoError(server.serveAppRoot(w, req))

			resp := w.Result()
			defer func() { _ = resp.Body.Close() }()

			r.Equal(http.StatusFound, resp.StatusCode)
			r.Equal(tc.want, resp.Header.Get("Location"))
		})
	}
}
