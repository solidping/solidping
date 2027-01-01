package app

import (
	"net/http"
	"strings"

	"github.com/fclairamb/solidping/server/internal/httpx"
)

// headerRobotsTag carries indexing rules for one response. robots.txt must let
// a crawler fetch the page for it to be seen.
const headerRobotsTag = "X-Robots-Tag"

// subscriptionSegment ends the address of the page a subscriber changes their
// subscription on: `/{org}/{slug}/subscription` under the status base path, and
// `/subscription` on a custom domain.
const subscriptionSegment = "subscription"

// isSubscriptionPath reports whether a shell path is a subscription page, which
// is private to one subscriber and never indexed. `/{org}/subscription` is a
// status page that has this slug.
func isSubscriptionPath(reqPath string) bool {
	segments := strings.Split(strings.Trim(reqPath, "/"), "/")
	last := len(segments) - 1

	return segments[last] == subscriptionSegment && last != 1
}

// robotsStatusPages opens the public status pages and what they load: the
// pages, their data and their images. It is served on every host, so that a
// page its owner made public can be read by any robot. The Allow lines come
// before the Disallow ones for crawlers that stop at the first match.
const robotsStatusPages = `User-agent: *
Allow: /s/
Allow: /api/v1/status-pages/
Allow: /pub/
`

// robotsCloud is served on the public cloud, the only hostname where more than
// the status pages may be indexed: the public pages are (and /docs, which
// redirects to the documentation site), the rest of the API, the dashboard, its
// legacy prefix and the analytics proxy are not. "/" must never redirect a
// crawler to one of those (see serveHome).
const robotsCloud = robotsStatusPages + `Disallow: /api/
Disallow: /d/
Disallow: /dash0/
Disallow: /ingest/
Allow: /

Sitemap: https://docs.solidping.io/sitemap.xml
`

// robotsOtherHost is served on every other host of an instance (self-hosted,
// nonprod, the raw IP): only its status pages are open, so a test or private
// instance never shows up in search results next to solidping.io.
const robotsOtherHost = robotsStatusPages + `Disallow: /
`

// robotsCustomDomain is served on a status page's own domain. Such a host
// serves nothing but the page and the public API it needs (serveCustomHost).
const robotsCustomDomain = `User-agent: *
Allow: /
`

// serveRobotsTxt answers /robots.txt on the instance's own hosts. Custom
// domains get robotsCustomDomain from serveCustomHost.
func (s *Server) serveRobotsTxt(writer http.ResponseWriter, req *http.Request) error {
	body := robotsOtherHost
	if httpx.IsCloudHost(req) {
		body = robotsCloud
	}

	writeRobotsTxt(writer, body)

	return nil
}

func writeRobotsTxt(writer http.ResponseWriter, body string) {
	writer.Header().Set("Content-Type", "text/plain; charset=utf-8")
	writer.Header().Set("Cache-Control", "public, max-age=3600")
	_, _ = writer.Write([]byte(body))
}
