package app

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// A sign-in belongs to the browser that started it (spec 2027-01-01-02).

func TestSSOSignInStaysInItsBrowser(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newSSOConnection(t)
	env.provider.SignInAs(person("alice-1", "alice@acme.com"))

	target, cookies := env.visit(env.cookies, env.login)
	binding := cookieNamed(cookies, "sp_sso_state_")
	r.NotNil(binding)
	r.Equal("sp_sso_state_"+target.Query().Get("state"), binding.Name)
	r.Equal("/api/v1/auth/sso/"+env.uid+"/callback", binding.Path)
	r.True(binding.HttpOnly)
	r.Equal(http.SameSiteLaxMode, binding.SameSite)

	callback := env.provider.Visit(target.String()).RequestURI()

	landed, cookies := env.elsewhere(callback)
	r.Equal("INVALID_STATE", landed.Query().Get("error"))
	r.Empty(landed.Query().Get("code"))
	r.Empty(cookies, "no session")

	landed, cookies = env.visit(env.cookies, callback)
	r.Equal("alice@acme.com", env.session(landed)["user"].(map[string]any)["email"]) //nolint:forcetypeassert // a test

	cleared := cookieNamed(cookies, "sp_sso_state_")
	r.NotNil(cleared)
	r.Negative(cleared.MaxAge)
}

func TestSSOTwoSignInsInOneBrowser(t *testing.T) {
	t.Parallel()
	env := newSSOConnection(t)
	env.provider.SignInAs(person("alice-1", "alice@acme.com"))

	first := env.browse(env.login)
	second := env.browse(env.login)

	for _, target := range []*url.URL{first, second} {
		env.session(env.browse(env.provider.Visit(target.String()).RequestURI()))
	}
}

// The provider answers on the base URL: a sign-in that starts on another host
// goes there first, or its cookie would not come back.
func TestSSOSignInFromAnotherHost(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newSSOConnection(t)
	env.provider.SignInAs(person("alice-1", "alice@acme.com"))

	own := env.ts.URL
	other := strings.Replace(own, "127.0.0.1", "localhost", 1)
	r.NotEqual(own, other)

	env.server.config.Server.BaseURL = other
	target, cookies := env.visit(env.cookies, env.login+"?login_hint=alice")
	r.Equal(other+env.login+"?login_hint=alice&on_base_url=1", target.String())
	r.Empty(cookies)

	// Only once: a proxy can hide the host from the server.
	target = env.browse(target.RequestURI())
	r.Equal(env.provider.Issuer(), target.Scheme+"://"+target.Host)
	env.session(env.browse(env.provider.Visit(target.String()).RequestURI()))

	// A call to the API cannot be redirected: the owner is told where to go.
	path := "/api/v1/orgs/" + env.org.Slug + idpPath + "/test"
	status, out := env.startTest(path, env.ownerToken, own)
	r.Equal(http.StatusConflict, status, out)
	r.Contains(out["title"], other)

	status, out = env.startTest(path, env.ownerToken, other)
	r.Equal(http.StatusOK, status, out)
}

func TestSSOTestStaysInItsBrowser(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newSSOConnection(t)

	status, started := env.startTest("/api/v1/orgs/"+env.org.Slug+idpPath+"/test", env.ownerToken, env.ts.URL)
	r.Equal(http.StatusOK, status, started)

	target, _ := started["url"].(string)
	uid, _ := started["uid"].(string)
	callback := env.provider.Visit(target).RequestURI()

	landed, _ := env.elsewhere(callback)
	r.Equal("INVALID_STATE", landed.Query().Get("error"))
	r.Equal("pending", env.must(http.StatusOK, http.MethodGet, idpPath+"/test/"+uid, ``)["status"])

	env.browse(callback)
	r.Equal("passed", env.must(http.StatusOK, http.MethodGet, idpPath+"/test/"+uid, ``)["status"])
}

// The connection of the whole server, for its sign-ins and its tests.
func TestServerSignInStaysInItsBrowser(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newServerConnection(t)
	env.root(http.StatusCreated, http.MethodPost, "", nil)
	env.activate(nil)

	login := "/api/v1/auth/oidc/login?org=" + env.org.Slug

	first := env.provider.Visit(env.browse(login).String()).RequestURI()
	second := env.provider.Visit(env.browse(login).String()).RequestURI()

	landed, cookies := env.elsewhere(first)
	r.Equal("INVALID_STATE", landed.Query().Get("error"))
	r.Empty(cookies, "no session")

	for _, callback := range []string{first, second} {
		landed = env.browse(callback)
		r.Empty(landed.Query().Get("error"), landed.String())
		r.NotEmpty(landed.Query().Get("code"))
	}

	status, started := env.startTest(serverIDPPath+"/test?org="+env.org.Slug, env.rootToken, env.ts.URL)
	r.Equal(http.StatusOK, status, started)

	target, _ := started["url"].(string)
	uid, _ := started["uid"].(string)
	callback := env.provider.Visit(target).RequestURI()

	landed, _ = env.elsewhere(callback)
	r.Equal("INVALID_STATE", landed.Query().Get("error"))
	r.Equal("pending", env.root(http.StatusOK, http.MethodGet, "/test/"+uid, nil)["status"])

	env.browse(callback)
	r.Equal("passed", env.root(http.StatusOK, http.MethodGet, "/test/"+uid, nil)["status"])

	env.server.config.Server.BaseURL = "https://solidping.acme.com"
	r.Equal("https://solidping.acme.com/api/v1/auth/oidc/login?on_base_url=1&org="+env.org.Slug,
		env.browse(login).String())
}
