package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/idp"
	"github.com/fclairamb/solidping/server/internal/oauthstate"
)

// refusals lists what the connection of the server kept.
func refusals(ctx context.Context, t *testing.T, svc *OIDCOAuthService) []*models.SSORefusal {
	t.Helper()

	connection, err := svc.db.GetSSOConnection(ctx, "")
	require.NoError(t, err)

	list, err := svc.db.ListSSORefusals(ctx, connection.UID)
	require.NoError(t, err)

	return list
}

// keepBinding gives the request of a callback the cookie its login set.
func keepBinding(req *http.Request, binding *oauthstate.SignInBinding) {
	login := httptest.NewRecorder()
	binding.SetCookie(login, req, time.Minute)

	answer := login.Result()
	defer func() { _ = answer.Body.Close() }()

	for _, cookie := range answer.Cookies() {
		req.AddCookie(cookie)
	}
}

// bindingValue is what the browser that started a sign-in holds.
func bindingValue(ctx context.Context, binding *oauthstate.SignInBinding) string {
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
	keepBinding(req, binding)

	return req.Cookies()[0].Value
}

// TestOIDCSignInIsTiedToItsBrowser covers what the login sends and what the
// callback asks for: a nonce in the ID token, a verifier with the code.
func TestOIDCSignInIsTiedToItsBrowser(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	provider := newFakeOIDCIdP(t)
	svc, ctx := setupOIDCTestService(t, provider, nil)
	org := setupOIDCTestOrg(ctx, t, svc)

	target, binding, err := svc.startLogin(ctx, "/d", org.Slug)
	r.NoError(err)

	sent, err := url.Parse(target)
	r.NoError(err)
	r.Equal("S256", sent.Query().Get("code_challenge_method"))
	r.NotEmpty(sent.Query().Get("nonce"))

	// Another browser is refused, and does not use the state up.
	for _, other := range []string{"", "of-another"} {
		_, err = svc.ValidateOAuthState(ctx, sent.Query().Get("state"), other)
		r.ErrorIs(err, ErrInvalidOAuthState)
	}

	state, err := svc.ValidateOAuthState(ctx, sent.Query().Get("state"), bindingValue(ctx, binding))
	r.NoError(err)

	// The ID token of another sign-in is refused, and the administrator sees why.
	provider.nextIDToken = provider.issueIDToken(t, func(claims jwt.MapClaims) { claims["nonce"] = "of-another" })
	_, err = svc.HandleCallback(ctx, "fake-code", state)
	r.ErrorIs(err, ErrOIDCTokenInvalid)
	r.Equal(state.Verifier, provider.lastToken.Get("code_verifier"))

	kept := refusals(ctx, t, svc)
	r.Len(kept, 1)
	r.Equal(string(idp.ReasonTokenInvalid), kept[0].Reason)

	provider.nextIDToken = provider.issueIDToken(t, func(claims jwt.MapClaims) {
		claims["nonce"] = sent.Query().Get("nonce")
	})
	_, err = svc.HandleCallback(ctx, "fake-code", state)
	r.NoError(err)
}

// TestOIDCLinkToADeletedAccount covers the person whose account was deleted:
// they get a new one, not a link to nothing.
func TestOIDCLinkToADeletedAccount(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	provider := newFakeOIDCIdP(t)
	svc, ctx := setupOIDCTestService(t, provider, nil)
	org := setupOIDCTestOrg(ctx, t, svc)

	provider.nextIDToken = provider.issueIDToken(t, nil)
	first, err := finishOIDC(ctx, svc, org)
	r.NoError(err)

	r.NoError(svc.db.DeleteUser(ctx, first.UserUID))

	provider.nextIDToken = provider.issueIDToken(t, nil)
	second, err := finishOIDC(ctx, svc, org)
	r.NoError(err)
	r.NotEqual(first.UserUID, second.UserUID)
	r.Equal(second.UserUID, linkedAccount(ctx, t, svc, "oidc-user-123"))
}

// TestOIDCAccountFollowsItsAddress covers a provider that was reinstalled: the
// same people, under other subjects.
func TestOIDCAccountFollowsItsAddress(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	provider := newFakeOIDCIdP(t)
	svc, ctx := setupOIDCTestService(t, provider, nil)
	org := setupOIDCTestOrg(ctx, t, svc)

	provider.nextIDToken = provider.issueIDToken(t, nil)
	first, err := finishOIDC(ctx, svc, org)
	r.NoError(err)

	provider.nextIDToken = provider.issueIDToken(t, func(claims jwt.MapClaims) { claims["sub"] = "reinstalled-1" })
	second, err := finishOIDC(ctx, svc, org)
	r.NoError(err)
	r.Equal(first.UserUID, second.UserUID)
	r.Equal(first.UserUID, linkedAccount(ctx, t, svc, "reinstalled-1"))

	links, err := svc.db.ListSSOIdentitiesByUsers(ctx, []string{first.UserUID})
	r.NoError(err)
	r.Len(links, 1)
}

// TestOIDCProviderErrors covers the callbacks that carry an error: the ones of
// our own sign-ins are kept, a forged or a canceled one is not.
func TestOIDCProviderErrors(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		query  url.Values
		forged bool
		want   string
	}{
		"the person is not assigned": {
			query: url.Values{"error": {"access_denied"}, "error_description": {"User is not assigned"}},
			want:  "access_denied: User is not assigned",
		},
		"another error":    {query: url.Values{"error": {"server_error"}}, want: "server_error"},
		"a change of mind": {query: url.Values{"error": {"access_denied"}}},
		"a forged one":     {query: url.Values{"error": {"server_error"}}, forged: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := require.New(t)

			svc, ctx := setupOIDCTestService(t, newFakeOIDCIdP(t), nil)
			org := setupOIDCTestOrg(ctx, t, svc)
			_, err := svc.connection(ctx)
			r.NoError(err)

			flow := idp.NewFlow()
			binding, err := svc.storeOAuthState(ctx, flow, "/d", org.Slug)
			r.NoError(err)
			test.query.Set("state", flow.State)

			if test.forged {
				test.query.Set("state", "forged")
			}

			rec := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(ctx, http.MethodGet,
				"/api/v1/auth/oidc/callback?"+test.query.Encode(), nil)
			keepBinding(req, binding)
			r.NoError(NewOIDCOAuthHandler(svc, svc.cfg).Callback(rec, req))
			r.Equal(http.StatusFound, rec.Code)

			kept := refusals(ctx, t, svc)
			if test.want == "" {
				r.Empty(kept)

				return
			}

			r.Len(kept, 1)
			r.Equal(string(idp.ReasonProviderError), kept[0].Reason)
			r.Equal(&test.want, kept[0].Detail)
		})
	}
}
