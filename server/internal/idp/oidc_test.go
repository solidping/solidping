package idp_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/egress"
	"github.com/fclairamb/solidping/server/internal/idp"
	"github.com/fclairamb/solidping/server/internal/idp/idptest"
)

const redirectURL = "https://solidping.acme.com/callback"

func aliceClaims() map[string]any {
	return map[string]any{"sub": "alice-1", "email": "alice@acme.com", "name": "Alice"}
}

func acme(provider *idptest.Provider) *idp.Provider {
	return &idp.Provider{
		Settings:     &models.SSOSettings{Issuer: provider.Issuer(), ClientID: idptest.ClientID},
		ClientSecret: idptest.ClientSecret, RedirectURL: redirectURL,
	}
}

func signIn(t *testing.T, client *idp.Client, server *idptest.Provider, provider *idp.Provider) (*idp.Person, error) {
	t.Helper()

	flow := idp.NewFlow()
	target, err := client.AuthorizeURL(t.Context(), provider, flow, "")
	require.NoError(t, err)

	callback := server.Visit(target).Query()
	require.Equal(t, flow.State, callback.Get("state"))

	return client.Finish(t.Context(), provider, flow, callback.Get("code"))
}

func TestSignInAtAProvider(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		claims, userInfo map[string]any
		settings         models.SSOSettings
		needsVerified    bool
		needsGroups      bool
		want             idp.Person
	}{
		"Entra ID says nothing of the address": {
			claims: aliceClaims(),
			want:   idp.Person{Subject: "alice-1", Email: "alice@acme.com", Name: "Alice", EmailCheck: idp.EmailUnsaid},
		},
		"a verified address": {
			claims: map[string]any{"sub": "alice-1", "email": "alice@acme.com", "email_verified": true},
			want: idp.Person{
				Subject: "alice-1", Email: "alice@acme.com", Name: "alice@acme.com", EmailCheck: idp.EmailVerified,
			},
		},
		"an address that is not": {
			claims: map[string]any{"sub": "alice-1", "email": "alice@acme.com", "email_verified": "no"},
			want: idp.Person{
				Subject: "alice-1", Email: "alice@acme.com", Name: "alice@acme.com", EmailCheck: idp.EmailUnverified,
			},
		},
		"its own claims": {
			claims:   map[string]any{"sub": "alice-1", "upn": "alice@acme.com", "nick": "Al", "hd": "acme.com"},
			settings: models.SSOSettings{EmailClaim: "upn", NameClaim: "nick"},
			want:     idp.Person{Subject: "alice-1", Email: "alice@acme.com", Name: "Al", HostedDomain: "acme.com"},
		},
		"the address in the userinfo": {
			claims:   map[string]any{"sub": "alice-1"},
			userInfo: map[string]any{"sub": "alice-1", "email": "alice@acme.com", "name": "Alice", "email_verified": true},
			want: idp.Person{
				Subject: "alice-1", Email: "alice@acme.com", Name: "Alice", EmailCheck: idp.EmailVerified,
			},
		},
		"the userinfo of somebody else": {
			claims:   map[string]any{"sub": "alice-1"},
			userInfo: map[string]any{"sub": "bob-1", "email": "bob@acme.com"},
			want:     idp.Person{Subject: "alice-1"},
		},
		"the userinfo verifies its own address only": {
			claims:        aliceClaims(),
			userInfo:      map[string]any{"sub": "alice-1", "email": "al@acme.com", "email_verified": true},
			needsVerified: true,
			want:          idp.Person{Subject: "alice-1", Email: "alice@acme.com", Name: "Alice"},
		},
		"the groups of both answers": {
			claims:      map[string]any{"sub": "alice-1", "email": "alice@acme.com", "name": "Alice", "groups": []string{"dev"}},
			userInfo:    map[string]any{"sub": "alice-1", "groups": "dev ops"},
			needsGroups: true,
			want: idp.Person{
				Subject: "alice-1", Email: "alice@acme.com", Name: "Alice", Groups: []string{"dev", "ops"},
			},
		},
		"a groups claim of another name": {
			claims: map[string]any{
				"sub": "alice-1", "email": "alice@acme.com", "name": "Alice",
				"groups": "ignored", "roles": []any{"ops", 42, " ", true, " admins "},
			},
			settings: models.SSOSettings{GroupsClaim: "roles"},
			want: idp.Person{
				Subject: "alice-1", Email: "alice@acme.com", Name: "Alice", Groups: []string{"ops", "admins"},
			},
		},
		"groups that are no list": {
			claims: map[string]any{
				"sub": "alice-1", "email": "alice@acme.com", "name": "Alice", "groups": map[string]any{"ops": true},
			},
			want: idp.Person{Subject: "alice-1", Email: "alice@acme.com", Name: "Alice"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := require.New(t)

			server := idptest.New(t)
			server.SignInAs(test.claims)
			server.UserInfo(test.userInfo)

			provider := acme(server)
			provider.Settings.EmailClaim, provider.Settings.NameClaim = test.settings.EmailClaim, test.settings.NameClaim
			provider.Settings.GroupsClaim = test.settings.GroupsClaim
			provider.NeedsVerifiedEmail, provider.NeedsGroups = test.needsVerified, test.needsGroups

			person, err := signIn(t, idp.NewClient(egress.New(true)), server, provider)
			r.NoError(err)
			r.Equal("alice-1", person.Claims["sub"])

			person.Claims = nil
			r.Equal(&test.want, person)
		})
	}
}

func TestSignInRefusals(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		prepare func(server *idptest.Provider)
		want    idp.Reason
	}{
		"another secret": {
			prepare: func(server *idptest.Provider) { server.RotateSecret("new") },
			want:    idp.ReasonSecretRefused,
		},
		"an ID token of another sign-in": {
			prepare: func(server *idptest.Provider) {
				server.Edit(func(claims jwt.MapClaims) { claims["nonce"] = "stolen" })
			},
			want: idp.ReasonTokenInvalid,
		},
		"without a nonce": {
			prepare: func(server *idptest.Provider) {
				server.Edit(func(claims jwt.MapClaims) { delete(claims, "nonce") })
			},
			want: idp.ReasonTokenInvalid,
		},
		"for another application": {
			prepare: func(server *idptest.Provider) {
				server.Edit(func(claims jwt.MapClaims) { claims["aud"] = "other" })
			},
			want: idp.ReasonTokenInvalid,
		},
		"from another issuer": {
			prepare: func(server *idptest.Provider) {
				server.Edit(func(claims jwt.MapClaims) { claims["iss"] = "https://idp.other.com" })
			},
			want: idp.ReasonTokenInvalid,
		},
		"expired": {
			prepare: func(server *idptest.Provider) {
				server.Edit(func(claims jwt.MapClaims) { claims["exp"] = time.Now().Add(-time.Hour).Unix() })
			},
			want: idp.ReasonTokenInvalid,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			server := idptest.New(t)
			server.SignInAs(aliceClaims())
			test.prepare(server)

			_, err := signIn(t, idp.NewClient(egress.New(true)), server, acme(server))
			require.Error(t, err)
			require.Equal(t, test.want, idp.AsError(err).Reason, err)
			require.NotContains(t, idp.AsError(err).Detail, idptest.ClientSecret)
		})
	}
}

func TestACodeIsTiedToItsSignIn(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	server := idptest.New(t)
	server.SignInAs(aliceClaims())

	client, provider := idp.NewClient(egress.New(true)), acme(server)
	target, err := client.AuthorizeURL(t.Context(), provider, idp.NewFlow(), "alice@acme.com")
	r.NoError(err)
	r.Contains(target, "login_hint=alice%40acme.com")

	// The code of one sign-in, with the state of another.
	_, err = client.Finish(t.Context(), provider, idp.NewFlow(), server.Visit(target).Query().Get("code"))
	r.Equal(idp.ReasonCodeRefused, idp.AsError(err).Reason)
}

func TestScopesAlwaysIncludeOpenID(t *testing.T) {
	t.Parallel()

	server := idptest.New(t)
	client := idp.NewClient(egress.New(true))

	for configured, want := range map[string]string{
		"":                "openid email profile",
		"email groups":    "openid email groups",
		"groups openid":   "groups openid",
		"  openid\temail": "openid email",
	} {
		provider := acme(server)
		provider.Settings.Scopes = configured

		target, err := client.AuthorizeURL(t.Context(), provider, idp.NewFlow(), "")
		require.NoError(t, err)

		asked, err := url.Parse(target)
		require.NoError(t, err)
		require.Equal(t, want, asked.Query().Get("scope"), "configured %q", configured)
	}
}

// TestIssuerTrailingSlash covers the providers that name themselves with a
// trailing slash (Authentik) when the administrator typed none, and the
// reverse. ID tokens are still checked against the advertised form (#1046).
func TestIssuerTrailingSlash(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		advertised, typed bool
		inToken           string
		refused           bool
	}{
		"the provider adds it":                 {advertised: true},
		"the administrator adds it":            {typed: true},
		"a token without the advertised one":   {advertised: true, inToken: "without", refused: true},
		"a token with the administrator's one": {typed: true, inToken: "with", refused: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			server := idptest.New(t)
			server.SignInAs(aliceClaims())

			if test.advertised {
				server.AddSlash()
			}

			provider := acme(server)
			if test.typed {
				provider.Settings.Issuer += "/"
			}

			if test.inToken != "" {
				server.Edit(func(claims jwt.MapClaims) {
					claims["iss"] = map[string]string{"with": server.Issuer() + "/", "without": server.Issuer()}[test.inToken]
				})
			}

			_, err := signIn(t, idp.NewClient(egress.New(true)), server, provider)
			if test.refused {
				require.Equal(t, idp.ReasonTokenInvalid, idp.AsError(err).Reason)

				return
			}

			require.NoError(t, err)
		})
	}
}

func TestDiscoveryRefusals(t *testing.T) {
	t.Parallel()

	page := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		_, _ = writer.Write([]byte("<html>private words</html>"))
	}))
	t.Cleanup(page.Close)

	missing := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(missing.Close)

	other := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		_, _ = writer.Write([]byte(`{"issuer":"https://idp.other.com"}`))
	}))
	t.Cleanup(other.Close)

	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()

	for name, test := range map[string]struct {
		client *idp.Client
		issuer string
		want   idp.Reason
	}{
		"not a provider":       {idp.NewClient(egress.New(true)), page.URL, idp.ReasonIssuerInvalid},
		"nothing there":        {idp.NewClient(egress.New(true)), missing.URL, idp.ReasonIssuerInvalid},
		"another issuer":       {idp.NewClient(egress.New(true)), other.URL, idp.ReasonIssuerMismatch},
		"no answer":            {idp.NewClient(egress.New(true)), closed.URL, idp.ReasonIssuerUnreachable},
		"a private address":    {idp.NewClient(egress.New(false)), "https://127.0.0.1:1", idp.ReasonIssuerPrivate},
		"http on the internet": {idp.NewClient(egress.New(true)), "http://idp.acme.com", idp.ReasonIssuerUnreachable},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := test.client.Discover(t.Context(), test.issuer, true)
			require.Error(t, err)
			require.Equal(t, test.want, idp.AsError(err).Reason, err)
			require.NotContains(t, idp.AsError(err).Detail, "private words")
		})
	}
}
