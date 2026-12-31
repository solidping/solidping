package auth

import (
	"net/http"

	"github.com/fclairamb/solidping/server/internal/httpx"
)

const (
	// signUpCookie holds the nonce that ties a pending sign-up to the browser
	// that submitted it. It is not a session: only the confirmation route
	// receives it, and it is worth nothing without the emailed token.
	signUpCookie     = "sign_up"
	signUpCookiePath = "/api/v1/auth/confirm-registration"
)

// newSignUpNonce mints the nonce of a sign-up, or returns "" when the request
// was started by another site. Such a page can post the form from the victim's
// browser with a password of its own: the cookie must not vouch for that.
func newSignUpNonce(req *http.Request) string {
	if http.NewCrossOriginProtection().Check(req) != nil {
		return ""
	}

	return newRegistrationToken()
}

// setSignUpCookie leaves the nonce in the browser for as long as the link lives.
// Secure is dynamic for the reason given on httpx.IsTLS.
func setSignUpCookie(writer http.ResponseWriter, req *http.Request, nonce string) {
	http.SetCookie(writer, &http.Cookie{
		Name:     signUpCookie,
		Value:    nonce,
		Path:     signUpCookiePath,
		MaxAge:   int(registrationTTL.Seconds()),
		HttpOnly: true,
		Secure:   httpx.IsTLS(req),
		SameSite: http.SameSiteLaxMode,
	})
}

// signUpNonce returns the nonce the browser holds, or "".
func signUpNonce(req *http.Request) string {
	cookie, err := req.Cookie(signUpCookie)
	if err != nil {
		return ""
	}

	return cookie.Value
}
