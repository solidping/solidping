package oauthstate

import (
	"net/http"
	"time"
)

// signInCookiePrefix starts the name of the cookie that ties a sign-in to its
// browser. The rest is the state: two sign-ins started at once in one browser
// each have their cookie, and both finish.
const signInCookiePrefix = "sp_sso_state_"

// SignInBinding ties one sign-in at a provider to the browser that starts it.
type SignInBinding struct {
	state       string
	callbackURL string
	value       string
}

// NewSignInBinding returns the binding of the sign-in that has this state, and
// the hash to store with it.
func NewSignInBinding(state, callbackURL string) (*SignInBinding, string, error) {
	value, hash, err := NewBinding()
	if err != nil {
		return nil, "", err
	}

	return &SignInBinding{state: state, callbackURL: callbackURL, value: value}, hash, nil
}

// SetCookie gives the binding to the browser. It is only sent to the callback.
func (b *SignInBinding) SetCookie(writer http.ResponseWriter, req *http.Request, ttl time.Duration) {
	SetBindingCookie(writer, req, signInCookiePrefix+b.state, BindingCookiePath(b.callbackURL), b.value, ttl)
}

// SignInBindingFromRequest returns what the browser of a callback holds for
// this state, "" when it did not start the sign-in.
func SignInBindingFromRequest(req *http.Request, state string) string {
	return BindingFromRequest(req, signInCookiePrefix+state)
}

// TakeSignInBinding is SignInBindingFromRequest, and removes the cookie: a
// state works once.
func TakeSignInBinding(writer http.ResponseWriter, req *http.Request, state, callbackURL string) string {
	value := SignInBindingFromRequest(req, state)
	if value != "" {
		ClearBindingCookie(writer, req, signInCookiePrefix+state, BindingCookiePath(callbackURL))
	}

	return value
}
