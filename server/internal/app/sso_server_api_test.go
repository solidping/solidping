package app

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/idp/idptest"
	"github.com/fclairamb/solidping/server/internal/systemconfig"
)

// The identity provider of the server (spec 2026-12-31-01) through the real
// routes: the same steps as the one of an organization.

const serverIDPPath = "/api/v1/system/identity-provider"

type serverConnection struct {
	*ssoEnv

	provider  *idptest.Provider
	rootToken string
}

func newServerConnection(t *testing.T) *serverConnection {
	t.Helper()

	env := &serverConnection{ssoEnv: newSSOEnv(t), provider: idptest.New(t)}
	env.server.config.Server.BaseURL = env.ts.URL

	root := env.newMember("root@acme.com", models.MemberRoleAdmin)
	super := true
	require.NoError(t, env.server.dbService.UpdateUser(t.Context(), root.UID, &models.UserUpdate{SuperAdmin: &super}))
	env.rootToken = mintTestToken(t, env.server, root.UID, env.org.Slug, string(models.MemberRoleAdmin), false)

	return env
}

func (e *serverConnection) root(want int, method, path string, body any) map[string]any {
	e.t.Helper()

	status, out := e.request(method, serverIDPPath+path, e.rootToken, body)
	require.Equalf(e.t, want, status, "%s %s: %v", method, path, out)

	return out
}

func (e *serverConnection) draft(settings map[string]any, secret string) map[string]any {
	body := map[string]any{"issuer": e.provider.Issuer(), "clientId": idptest.ClientID}
	for key, value := range settings {
		body[key] = value
	}

	return map[string]any{"settings": body, "clientSecret": secret}
}

func (e *serverConnection) test(claims map[string]any) map[string]any {
	e.t.Helper()

	signedIn := person("root-1", "root@acme.com")
	signedIn["email_verified"] = true

	for name, value := range claims {
		signedIn[name] = value
	}

	e.provider.SignInAs(signedIn)

	status, started := e.startTest(serverIDPPath+"/test?org="+e.org.Slug, e.rootToken, e.ts.URL)
	require.Equal(e.t, http.StatusOK, status, started)

	target, _ := started["url"].(string)
	uid, _ := started["uid"].(string)

	back := e.browse(e.provider.Visit(target).RequestURI())
	require.Equal(e.t, "/d/orgs/"+e.org.Slug+"/server/identity-provider?test="+uid, back.RequestURI())

	return e.root(http.StatusOK, http.MethodGet, "/test/"+uid, nil)
}

func (e *serverConnection) activate(settings map[string]any) {
	e.t.Helper()

	e.root(http.StatusOK, http.MethodPut, "/draft", e.draft(settings, idptest.ClientSecret))
	require.Equal(e.t, "passed", e.test(nil)["status"])
	require.Equal(e.t, true, e.root(http.StatusOK, http.MethodPost, "/activate", nil)["active"])
}

func (e *serverConnection) signIn() *url.URL {
	e.t.Helper()

	return e.browse(e.provider.Visit(e.browse("/api/v1/auth/oidc/login?org=" + e.org.Slug).String()).RequestURI())
}

func (e *serverConnection) onSignInPage() bool {
	e.t.Helper()

	_, out := e.request(http.MethodGet, "/api/v1/auth/providers", "", nil)
	list, _ := out["data"].([]any)

	for _, raw := range list {
		if provider, _ := raw.(map[string]any); provider["type"] == "oidc" {
			return true
		}
	}

	return false
}

func TestServerIdentityProvider(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newServerConnection(t)

	// Super admins only, and never through the path of an organization.
	status, _ := env.request(http.MethodGet, serverIDPPath, env.ownerToken, nil)
	r.Equal(http.StatusForbidden, status)
	status, _ = env.request(http.MethodGet, "/api/v1/orgs/*"+idpPath, env.rootToken, nil)
	r.NotEqual(http.StatusOK, status)

	env.root(http.StatusNotFound, http.MethodGet, "", nil)

	out := env.root(http.StatusCreated, http.MethodPost, "", map[string]any{"name": "Acme SSO"})
	r.Equal(false, out["active"])
	r.Equal(env.ts.URL+"/api/v1/auth/oidc/callback", out["redirectUri"])
	r.NotContains(out, "joinRole")
	r.NotContains(out, "loginUri")
	env.root(http.StatusConflict, http.MethodPost, "", map[string]any{})

	// Nobody signs in with a draft, and it needs its secret.
	env.root(http.StatusUnprocessableEntity, http.MethodPut, "/draft", env.draft(nil, ""))

	groups := map[string]any{"groupsClaim": "roles", "superAdminGroups": "root, ops", "orgAdminGroups": "team-leads"}
	out = env.root(http.StatusOK, http.MethodPut, "/draft", env.draft(groups, idptest.ClientSecret))
	draft, _ := out["draft"].(map[string]any)
	settings, _ := draft["settings"].(map[string]any)
	r.Equal("roles", settings["groupsClaim"])
	r.False(env.onSignInPage())
	env.root(http.StatusConflict, http.MethodPost, "/activate", nil)

	// An address the provider does not vouch for opens nothing here.
	test := env.test(map[string]any{"email_verified": false})
	r.Equal("failed", test["status"])
	r.Equal("EMAIL_NOT_VERIFIED", test["reason"])

	test = env.test(map[string]any{"roles": []string{"ops", "team-leads"}})
	r.Equal("passed", test["status"])
	r.Equal("link", test["account"])
	r.Equal([]any{"super_admin", "org_admin"}, test["roles"])
	r.NotContains(test, "membership")

	out = env.root(http.StatusOK, http.MethodPost, "/activate", nil)
	r.Equal(true, out["active"])
	r.InDelta(0, out["linkedAccounts"], 0, "a test links nobody")
	r.True(env.onSignInPage())

	// The callback a test used signs people in now.
	landed := env.signIn()
	r.Empty(landed.Query().Get("error"), landed.String())
	r.InDelta(1, env.root(http.StatusOK, http.MethodGet, "", nil)["linkedAccounts"], 0)

	// Any address, unlike the provider of an organization.
	env.provider.SignInAs(map[string]any{"sub": "bob-1", "email": "bob@elsewhere.com", "email_verified": true})
	landed = env.signIn()
	r.Empty(landed.Query().Get("error"), landed.String())

	// A refused sign-in shows in the settings of the server.
	env.provider.SignInAs(person("eve-1", "eve@acme.com"))
	r.Equal("EMAIL_NOT_VERIFIED", env.signIn().Query().Get("error"))

	refusals, _ := env.root(http.StatusOK, http.MethodGet, "/refusals", nil)["data"].([]any)
	r.Len(refusals, 1)
	refusal, _ := refusals[0].(map[string]any)
	r.Equal("EMAIL_NOT_VERIFIED", refusal["reason"])

	out = env.root(http.StatusOK, http.MethodPatch, "", map[string]any{"name": "Acme", "secretExpiresOn": "2028-01-31"})
	r.Equal("Acme", out["name"])
	settings, _ = out["settings"].(map[string]any)
	r.Equal("2028-01-31", settings["secretExpiresOn"])
	r.Equal("Acme", env.server.config.SSO().OIDC.DisplayName)
	env.root(http.StatusUnprocessableEntity, http.MethodPatch, "", map[string]any{"joinMode": "approval"})

	env.root(http.StatusNoContent, http.MethodDelete, "", nil)
	r.False(env.onSignInPage())
	env.root(http.StatusNotFound, http.MethodGet, "", nil)
}

// TestServerIdentityProviderComesFromItsParameters covers an upgrade: the
// accounts keep their links, and the parameters go with the first change.
func TestServerIdentityProviderComesFromItsParameters(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newServerConnection(t)
	ctx, store := t.Context(), env.server.dbService

	for key, value := range map[systemconfig.ParameterKey]any{
		systemconfig.KeyOIDCEnabled: true, systemconfig.KeyOIDCDisplayName: "Acme",
		systemconfig.KeyOIDCIssuerURL: env.provider.Issuer(), systemconfig.KeyOIDCClientID: idptest.ClientID,
		systemconfig.KeyOIDCClientSecret: idptest.ClientSecret,
	} {
		r.NoError(store.SetSystemParameter(ctx, string(key), value, key == systemconfig.KeyOIDCClientSecret))
	}

	bob := env.newMember("bob@acme.com", models.MemberRoleUser)
	r.NoError(store.CreateUserProvider(ctx, models.NewUserProvider(bob.UID, models.ProviderTypeOIDC, "bob-1")))

	r.NoError(systemconfig.AdoptOIDCParameters(ctx, store, env.server.config))
	r.NoError(systemconfig.RefreshSSOConfig(ctx, store, env.server.config))

	out := env.root(http.StatusOK, http.MethodGet, "", nil)
	r.Equal(true, out["active"])
	r.Equal("Acme", out["name"])
	r.InDelta(1, out["linkedAccounts"], 0)

	// Bob changed address at the provider: the link still finds the account.
	env.provider.SignInAs(map[string]any{"sub": "bob-1", "email": "robert@acme.com", "email_verified": true})
	landed := env.signIn()
	r.Empty(landed.Query().Get("error"), landed.String())
	r.InDelta(1, env.root(http.StatusOK, http.MethodGet, "", nil)["linkedAccounts"], 0)

	env.root(http.StatusNoContent, http.MethodDelete, "", nil)

	left, err := store.GetSystemParameter(ctx, string(systemconfig.KeyOIDCIssuerURL))
	r.NoError(err)
	r.Nil(left, "the deleted provider would come back at the next start")
}

// TestServerIdentityProviderOfTheEnvironment covers SP_OIDC_*, which wins over
// the dashboard.
func TestServerIdentityProviderOfTheEnvironment(t *testing.T) {
	r := require.New(t)
	env := newServerConnection(t)

	t.Setenv("SP_OIDC_CLIENT_SECRET", idptest.ClientSecret)
	t.Setenv("SP_OIDC_SCOPES", "openid email groups")

	out := env.root(http.StatusCreated, http.MethodPost, "", map[string]any{"name": "Acme SSO"})
	r.ElementsMatch([]any{"clientSecret", "scopes"}, out["environment"])

	// No secret to enter, and the scopes are not the ones sent.
	out = env.root(http.StatusOK, http.MethodPut, "/draft", env.draft(map[string]any{"scopes": "openid"}, ""))
	draft, _ := out["draft"].(map[string]any)
	settings, _ := draft["settings"].(map[string]any)
	r.Equal("openid email groups", settings["scopes"])

	r.Equal("passed", env.test(nil)["status"])
	r.Equal(true, env.root(http.StatusOK, http.MethodPost, "/activate", nil)["active"])
	r.Empty(env.signIn().Query().Get("error"))

	// The whole provider in the environment: it can only be removed there.
	t.Setenv("SP_OIDC_ENABLED", "true")
	t.Setenv("SP_OIDC_ISSUER_URL", env.provider.Issuer())
	t.Setenv("SP_OIDC_CLIENT_ID", idptest.ClientID)
	t.Setenv("SP_OIDC_DISPLAY_NAME", "From the environment")
	env.root(http.StatusConflict, http.MethodDelete, "", nil)
	env.root(http.StatusUnprocessableEntity, http.MethodPatch, "", map[string]any{"name": "Mine"})
}

// TestServerIdentityProviderOnlyInTheConfiguration covers the settings page of
// a server whose provider was never saved there, before anybody signed in.
func TestServerIdentityProviderOnlyInTheConfiguration(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	env := newServerConnection(t)

	env.root(http.StatusNotFound, http.MethodGet, "", nil)

	env.server.config.EnableLiveSSO()

	configured := *env.server.config.SSO()
	configured.OIDC = config.OIDCOAuthConfig{
		Enabled: true, IssuerURL: env.provider.Issuer(), ClientID: idptest.ClientID,
		ClientSecret: idptest.ClientSecret, DisplayName: "Acme SSO",
	}
	env.server.config.PublishSSO(&configured)

	out := env.root(http.StatusOK, http.MethodGet, "", nil)
	r.Equal("Acme SSO", out["name"])
	r.Equal(true, out["active"])
}

// TestServerIdentityProviderAnotherApplication covers a move to another
// application, whose people have other subjects.
func TestServerIdentityProviderAnotherApplication(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newServerConnection(t)

	env.root(http.StatusCreated, http.MethodPost, "", nil)
	env.activate(nil)

	env.provider.SignInAs(map[string]any{"sub": "root-1", "email": "root@acme.com", "email_verified": true})
	r.Empty(env.signIn().Query().Get("error"))
	r.InDelta(1, env.root(http.StatusOK, http.MethodGet, "", nil)["linkedAccounts"], 0)

	env.provider = idptest.New(t)
	env.root(http.StatusUnprocessableEntity, http.MethodPut, "/draft", env.draft(nil, ""))
	env.root(http.StatusOK, http.MethodPut, "/draft", env.draft(nil, idptest.ClientSecret))

	// The subject means nothing there: the test looks for the address.
	r.Equal("link", env.test(nil)["account"])
	r.InDelta(0, env.root(http.StatusOK, http.MethodPost, "/activate", nil)["linkedAccounts"], 0)
}
