package auth

import (
	"net/http"
	"time"

	"github.com/fclairamb/solidping/server/internal/httpx"
)

const (
	// signedInCookie tells the root of the public cloud that this browser
	// belongs to a user, so "/" opens the dashboard rather than the marketing
	// site. The session cookie cannot say it alone: it expires with the access
	// token, long before the session does. It holds no identity and grants
	// nothing.
	signedInCookie    = "signed_in_before"
	signedInCookieTTL = 365 * 24 * time.Hour
)

// setSignedInCookie writes the marker, or removes it when maxAge is negative.
// Only the public cloud reads it, so no other host sets it. It is always Secure:
// that host is served over HTTPS only.
func setSignedInCookie(writer http.ResponseWriter, req *http.Request, value string, maxAge int) {
	if !httpx.IsCloudHost(req) {
		return
	}

	http.SetCookie(writer, &http.Cookie{
		Name:     signedInCookie,
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	})
}

// HasSignedInBefore reports whether the browser holds a session cookie or the
// marker of an earlier sign-in. It is a hint for choosing a landing page, never
// an authentication check.
func HasSignedInBefore(req *http.Request) bool {
	for _, name := range []string{CookieAuthToken, signedInCookie} {
		if cookie, err := req.Cookie(name); err == nil && cookie.Value != "" {
			return true
		}
	}

	return false
}
