package app

import (
	"net/http"

	"github.com/fclairamb/solidping/server/internal/httpx"
)

// robotsStatusHost is the public status page of solidping.io itself, a custom
// domain of the status instance. Crawlers may read all of it: a custom domain
// serves nothing but its status page and the public API that page needs.
const robotsStatusHost = "status.solidping.io"

// robotsAllow is served on the public cloud, one of the two hostnames search
// engines may index (see robotsStatusHost): the public pages are indexable (and
// /docs, which redirects to the documentation site), the API, the dashboard,
// its legacy prefix and the analytics proxy are not. "/" must never redirect a
// crawler to one of those (see serveHome).
const robotsAllow = `User-agent: *
Disallow: /api/
Disallow: /d/
Disallow: /dash0/
Disallow: /ingest/
Allow: /

Sitemap: https://docs.solidping.io/sitemap.xml
`

// robotsAllowAll is served on robotsStatusHost.
const robotsAllowAll = `User-agent: *
Allow: /
`

// robotsDisallow is served on every other host this binary answers on
// (self-hosted instances, nonprod, a customer's custom status domain, the raw
// IP), so a test or private instance never shows up in search results next to
// solidping.io.
const robotsDisallow = `User-agent: *
Disallow: /
`

// serveRobotsTxt answers /robots.txt on every host, custom domains
// included (serveCustomHost routes it here). Before it, the path fell
// through to the SPA catch-all and crawlers got an HTML "Not found" page.
func (s *Server) serveRobotsTxt(writer http.ResponseWriter, req *http.Request) error {
	body := robotsDisallow

	switch {
	case httpx.IsCloudHost(req):
		body = robotsAllow
	case hostOnly(req.Host) == robotsStatusHost:
		body = robotsAllowAll
	}

	writer.Header().Set("Content-Type", "text/plain; charset=utf-8")
	writer.Header().Set("Cache-Control", "public, max-age=3600")
	_, _ = writer.Write([]byte(body))

	return nil
}
