package app

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/config"
)

// TestServeRobotsTxt: every host opens its public status pages and what they
// load. Only solidping.io (any case, port or trailing dot) opens more.
func TestServeRobotsTxt(t *testing.T) {
	t.Parallel()

	s := &Server{}

	for host, want := range map[string]string{
		"solidping.io":           robotsCloud,
		"SolidPing.io:443":       robotsCloud,
		"solidping.io.":          robotsCloud,
		"www.solidping.io":       robotsOtherHost,
		"monitor.example.com":    robotsOtherHost,
		"localhost:4000":         robotsOtherHost,
		"10.0.0.5":               robotsOtherHost,
		"solidping.io.evil.test": robotsOtherHost,
	} {
		r := require.New(t)
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/robots.txt", http.NoBody)
		req.Host = host
		w := httptest.NewRecorder()
		r.NoError(s.serveRobotsTxt(w, req))

		r.Equal(http.StatusOK, w.Code, "host %s", host)
		r.Equal("text/plain; charset=utf-8", w.Header().Get("Content-Type"), "host %s", host)
		r.Equal(want, w.Body.String(), "host %s", host)
	}

	r := require.New(t)

	for _, body := range []string{robotsCloud, robotsOtherHost} {
		r.Contains(body, "Allow: /s/\n")
		r.Contains(body, "Allow: /api/v1/status-pages/\n")
		r.Contains(body, "Allow: /pub/\n")
	}

	r.Contains(robotsCloud, "Disallow: /api/\n")
	r.Contains(robotsOtherHost, "Disallow: /\n")
}

// TestCustomDomainRobots: a status page's own domain is open to robots. A
// password page is too, so that they can read its noindex.
func TestCustomDomainRobots(t *testing.T) {
	t.Parallel()

	handler := newCustomHostTestServer(t).handlerWithCustomDomains(http.NotFoundHandler())
	get := func(host, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, http.NoBody)
		req.Host = host
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		return rec
	}

	r := require.New(t)

	for host, tag := range map[string]string{"status.acme.com": "", "locked.acme.com": "noindex"} {
		r.Equal(robotsCustomDomain, get(host, "/robots.txt").Body.String(), host)

		page := get(host, "/")
		r.Equal(http.StatusOK, page.Code, host)
		r.Equal(tag, page.Header().Get(headerRobotsTag), host)

		manage := get(host, "/subscription?token=t")
		r.Equal(http.StatusOK, manage.Code, host)
		r.Equal("noindex", manage.Header().Get(headerRobotsTag), host)
	}
}

// TestPathShellNoindex: under /s/, only a page visitors can see is indexable.
// A page that is missing and one that asks for a password get the same answer.
func TestPathShellNoindex(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx, srv := whiteLabelPreviewServer(t, false)
	srv.config = &config.Config{}
	srv.status0FS = newTestStatus0FS()

	for path, tag := range map[string]string{
		"/s/acme/open":              "",
		"/s/acme/locked":            "noindex",
		"/s/acme/missing":           "noindex",
		"/s/acme/open/subscription": "noindex",
		"/s/nobody/main":            "noindex",
		"/s/":                       "",
	} {
		rec := httptest.NewRecorder()
		r.NoError(srv.serveStatus0Static(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, path, http.NoBody)))
		r.Equal(http.StatusOK, rec.Code, path)
		r.Equal(tag, rec.Header().Get(headerRobotsTag), path)
	}

	r.False(isStatus0PageHidden(errors.New("database is down"))) //nolint:err113 // any other error
}
