package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestSignedInCookieFollowsTheSession: on the public cloud a sign-in leaves the
// marker and a sign-out removes it. No other host gets it (the single-cookie
// assertions of session_cookie_test.go run on another host).
func TestSignedInCookieFollowsTheSession(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/auth/login", http.NoBody)
	req.Host = "solidping.io"
	req.Header.Set("X-Forwarded-Proto", "https")

	marker := func(rec *httptest.ResponseRecorder) *http.Cookie {
		cookies := (&http.Response{Header: rec.Header()}).Cookies()
		r.Len(cookies, 2)
		r.Equal(CookieAuthToken, cookies[0].Name)
		r.Equal(signedInCookie, cookies[1].Name)

		return cookies[1]
	}

	rec := httptest.NewRecorder()
	setAccessTokenCookie(rec, req, "tok", 3600)

	set := marker(rec)
	r.Equal("1", set.Value)
	r.Equal(int(signedInCookieTTL.Seconds()), set.MaxAge)
	r.True(set.HttpOnly)
	r.True(set.Secure)

	rec = httptest.NewRecorder()
	(&Handler{}).clearAuthCookie(rec, req)

	cleared := marker(rec)
	r.Empty(cleared.Value)
	r.Equal(-1, cleared.MaxAge)
	r.Equal(set.Path, cleared.Path)
}
