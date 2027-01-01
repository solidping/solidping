package auth

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/httpx"
)

// paramOnBaseURL marks a sign-in that was already sent to the base URL. A proxy
// that rewrites the Host header would make it look misplaced forever.
const paramOnBaseURL = "on_base_url"

// ErrOtherAddress means that the browser is on another host than the base URL,
// where the provider sends it back.
var ErrOtherAddress = errors.New("the provider cannot send the browser back to this address")

// RedirectToBaseURL sends a sign-in that starts on another host than the base
// URL there first, and reports whether it did. The provider answers on the base
// URL, and the cookie that ties the sign-in to the browser has to be there.
// Cookies ignore the port, so only the names are compared.
func RedirectToBaseURL(writer http.ResponseWriter, req *http.Request, cfg *config.Config) bool {
	own := cfg.BaseURLHost()
	if own == "" || own == httpx.HostOnly(req.Host) || req.URL.Query().Has(paramOnBaseURL) {
		return false
	}

	// Built from the configured address, and only the path and the query come
	// from the request: nothing in it can change the host.
	target, err := url.Parse(strings.TrimRight(cfg.Server.BaseURL, "/"))
	if err != nil {
		return false
	}

	query := req.URL.Query()
	query.Set(paramOnBaseURL, "1")

	target.RawPath = target.EscapedPath() + req.URL.EscapedPath()
	target.Path += req.URL.Path
	target.RawQuery = query.Encode()

	http.Redirect(writer, req, target.String(), http.StatusFound)

	return true
}

// CheckOrigin refuses a sign-in that a page of another host than the base URL
// starts with a call to the API, which cannot be redirected. It looks at the
// Origin header, which says what the browser shows whatever the proxies do.
func CheckOrigin(req *http.Request, cfg *config.Config) error {
	own := cfg.BaseURLHost()

	origin, err := url.Parse(req.Header.Get("Origin"))
	if err != nil || own == "" || origin.Host == "" || httpx.HostOnly(origin.Host) == own {
		return nil //nolint:nilerr // no usable Origin: not a page of another host
	}

	return fmt.Errorf("%w: open the dashboard at %s", ErrOtherAddress, cfg.Server.BaseURL)
}
