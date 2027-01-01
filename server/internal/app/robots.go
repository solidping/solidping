package app

import (
	"net/http"
)

// robotsIndexedHost is the hostname of the public cloud. Search engines may
// index it and robotsStatusHost only. Every other host this binary answers on
// (self-hosted instances, nonprod, a customer's custom status domain, the
// raw IP) gets a robots.txt that blocks all crawling, so a test or private
// instance never shows up in search results next to solidping.io.
const robotsIndexedHost = "solidping.io"

// robotsStatusHost is the public status page of solidping.io itself, a custom
// domain of the status instance. Crawlers may read all of it: a custom domain
// serves nothing but its status page and the public API that page needs.
const robotsStatusHost = "status.solidping.io"

// robotsAllow is served on robotsIndexedHost: the public pages are
// indexable (and /docs, which redirects to the documentation site), the API, the dashboard, its legacy prefix and the
// analytics proxy are not.
const robotsAllow = `User-agent: *
Disallow: /api/
Disallow: /d/
Disallow: /dash0/
Disallow: /ingest/
Allow: /

Sitemap: https://docs.solidping.io/sitemap.xml
`

const robotsAllowAll = `User-agent: *
Allow: /
`

const robotsDisallow = `User-agent: *
Disallow: /
`

// serveRobotsTxt answers /robots.txt on every host, custom domains
// included (serveCustomHost routes it here). Before it, the path fell
// through to the SPA catch-all and crawlers got an HTML "Not found" page.
func (s *Server) serveRobotsTxt(writer http.ResponseWriter, req *http.Request) error {
	body := robotsDisallow

	switch hostOnly(req.Host) {
	case robotsIndexedHost:
		body = robotsAllow
	case robotsStatusHost:
		body = robotsAllowAll
	}

	writer.Header().Set("Content-Type", "text/plain; charset=utf-8")
	writer.Header().Set("Cache-Control", "public, max-age=3600")
	_, _ = writer.Write([]byte(body))

	return nil
}
