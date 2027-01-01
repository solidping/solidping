package httpx

import (
	"net"
	"net/http"
	"strings"
)

// cloudHost is the hostname of the public cloud. A few behaviors only make
// sense there (search engine indexing, sending newcomers to the marketing
// site) and must never reach a self-hosted instance or a custom domain.
const cloudHost = "solidping.io"

// HostOnly strips any port and one FQDN trailing dot, and lowercases a
// request Host.
func HostOnly(reqHost string) string {
	host := reqHost
	if h, _, err := net.SplitHostPort(reqHost); err == nil {
		host = h
	}

	return strings.ToLower(strings.TrimSuffix(host, "."))
}

// IsCloudHost reports whether the request was made to the public cloud's own
// hostname.
func IsCloudHost(req *http.Request) bool {
	return HostOnly(req.Host) == cloudHost
}
