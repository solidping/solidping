package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/config"
)

func TestRedirectToBaseURL(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		baseURL, address, want string
	}{
		"same host":         {"https://solidping.acme.com", "http://solidping.acme.com/login?org=acme", ""},
		"another port":      {"http://localhost:4000", "http://localhost:5173/login", ""},
		"no base URL":       {"", "http://10.0.0.1/login", ""},
		"already sent once": {"https://solidping.acme.com", "http://10.0.0.1/login?on_base_url=1", ""},
		"another host": {
			"https://solidping.acme.com/", "http://10.0.0.1:4000/login?org=acme",
			"https://solidping.acme.com/login?on_base_url=1&org=acme",
		},
		"a base URL with a path": {
			"https://acme.com/solidping/", "http://10.0.0.1/login", "https://acme.com/solidping/login?on_base_url=1",
		},
		"an escaped path": {
			"https://solidping.acme.com", "http://10.0.0.1/sso/a%2Fb/login",
			"https://solidping.acme.com/sso/a%2Fb/login?on_base_url=1",
		},
		"a path that looks like a host": {
			"https://solidping.acme.com", "http://10.0.0.1//evil.com/login",
			"https://solidping.acme.com//evil.com/login?on_base_url=1",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			cfg := &config.Config{Server: config.ServerConfig{BaseURL: test.baseURL}}
			rec := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, test.address, nil)

			require.Equal(t, test.want != "", RedirectToBaseURL(rec, req, cfg))
			require.Equal(t, test.want, rec.Header().Get("Location"))
		})
	}
}

func TestCheckOrigin(t *testing.T) {
	t.Parallel()

	cfg := &config.Config{Server: config.ServerConfig{BaseURL: "https://solidping.acme.com"}}

	for origin, refused := range map[string]bool{
		"": false, "null": false, "://bad": false, "https://solidping.acme.com": false,
		"http://solidping.acme.com:4000": false, "https://10.0.0.1": true,
	} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/test", nil)
		req.Header.Set("Origin", origin)

		err := CheckOrigin(req, cfg)
		if !refused {
			require.NoError(t, err, origin)

			continue
		}

		require.ErrorIs(t, err, ErrOtherAddress)
		require.ErrorContains(t, err, "https://solidping.acme.com")
	}
}
