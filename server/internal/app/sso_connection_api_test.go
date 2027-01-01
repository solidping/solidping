package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/egress"
	"github.com/fclairamb/solidping/server/internal/handlers/auth"
	"github.com/fclairamb/solidping/server/internal/idp"
	"github.com/fclairamb/solidping/server/internal/idp/idptest"
)

// The identity provider of an organization (spec 2026-12-31-01) through the
// real routes, with a provider that checks what a real one does.

const idpPath = "/identity-provider"

// verifyDomain adds a domain and proves it.
func (e *ssoEnv) verifyDomain(name string) {
	e.t.Helper()

	uid, value := e.addDomain(name)
	e.publish(name, value)
	require.Equal(e.t, "verified", e.must(http.StatusOK, http.MethodPost, "/domains/"+uid+"/check", ``)["status"])
}

// request calls a public route, or one of the account.
func (e *ssoEnv) request(method, path, token string, body any) (int, map[string]any) {
	e.t.Helper()

	raw, err := json.Marshal(body)
	require.NoError(e.t, err)

	req, err := http.NewRequestWithContext(e.t.Context(), method, e.ts.URL+path, bytes.NewReader(raw))
	require.NoError(e.t, err)

	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := e.ts.Client().Do(req)
	require.NoError(e.t, err)

	defer func() { _ = resp.Body.Close() }()

	out := map[string]any{}
	_ = json.NewDecoder(resp.Body).Decode(&out)

	return resp.StatusCode, out
}

// browse opens an address of the server like a browser, and returns where it is
// sent.
func (e *ssoEnv) browse(path string) *url.URL {
	e.t.Helper()

	target, _ := e.visit(e.cookies, path)

	return target
}

// elsewhere is browse in another browser, which has no cookie yet. It also
// returns the cookies it got.
func (e *ssoEnv) elsewhere(path string) (*url.URL, []*http.Cookie) {
	e.t.Helper()

	return e.visit(newCookies(e.t), path)
}

func (e *ssoEnv) visit(cookies http.CookieJar, path string) (*url.URL, []*http.Cookie) {
	e.t.Helper()

	browser := &http.Client{
		Jar:           cookies,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}

	req, err := http.NewRequestWithContext(e.t.Context(), http.MethodGet, e.ts.URL+path, nil)
	require.NoError(e.t, err)

	resp, err := browser.Do(req)
	require.NoError(e.t, err)
	require.NoError(e.t, resp.Body.Close())
	require.Equal(e.t, http.StatusFound, resp.StatusCode, path)

	target, err := resp.Location()
	require.NoError(e.t, err)

	return target, resp.Cookies()
}

// startTest starts a test sign-in from the dashboard opened at origin.
func (e *ssoEnv) startTest(path, token, origin string) (int, map[string]any) {
	e.t.Helper()

	req, err := http.NewRequestWithContext(e.t.Context(), http.MethodPost, e.ts.URL+path, strings.NewReader(`{}`))
	require.NoError(e.t, err)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Origin", origin)

	resp, err := (&http.Client{Jar: e.cookies}).Do(req)
	require.NoError(e.t, err)

	defer func() { _ = resp.Body.Close() }()

	out := map[string]any{}
	require.NoError(e.t, json.NewDecoder(resp.Body).Decode(&out))

	return resp.StatusCode, out
}

// connection is the organization's, in use, with its provider.
type ssoConnection struct {
	*ssoEnv

	provider *idptest.Provider
	uid      string
	login    string
}

func draftBody(issuer, secret string) string {
	return `{"settings":{"preset":"okta","issuer":"` + issuer + `","clientId":"` + idptest.ClientID + `"},` +
		`"clientSecret":"` + secret + `"}`
}

func newSSOConnection(t *testing.T, configure ...func(*config.Config)) *ssoConnection {
	t.Helper()

	env := &ssoConnection{ssoEnv: newSSOEnv(t, configure...), provider: idptest.New(t)}
	env.server.config.Server.BaseURL = env.ts.URL
	env.verifyDomain("acme.com")

	out := env.must(http.StatusCreated, http.MethodPost, idpPath, `{"name":"Acme SSO"}`)
	env.uid, _ = out["uid"].(string)
	env.login = "/api/v1/auth/sso/" + env.uid + "/login"
	require.Equal(t, env.ts.URL+env.login, out["loginUri"])

	env.must(http.StatusOK, http.MethodPut, idpPath+"/draft", draftBody(env.provider.Issuer(), idptest.ClientSecret))
	env.provider.SignInAs(person("owner-1", "owner@acme.com"))
	require.Equal(t, "passed", env.test()["status"])
	require.Equal(t, true, env.must(http.StatusOK, http.MethodPost, idpPath+"/activate", ``)["active"])

	return env
}

func person(subject, email string) map[string]any {
	return map[string]any{"sub": subject, "email": email, "name": "Somebody"}
}

// test runs a test sign-in as whoever is signed in at the provider.
func (e *ssoConnection) test() map[string]any {
	e.t.Helper()

	status, started := e.startTest("/api/v1/orgs/"+e.org.Slug+idpPath+"/test", e.ownerToken, e.ts.URL)
	require.Equal(e.t, http.StatusOK, status, started)

	target, _ := started["url"].(string)
	uid, _ := started["uid"].(string)

	require.Equal(e.t, "pending", e.must(http.StatusOK, http.MethodGet, idpPath+"/test/"+uid, ``)["status"])

	back := e.browse(e.provider.Visit(target).RequestURI())
	require.Equal(e.t, "/d/orgs/"+e.org.Slug+"/organization/identity-provider?test="+uid, back.RequestURI())

	return e.must(http.StatusOK, http.MethodGet, idpPath+"/test/"+uid, ``)
}

// signIn signs in as whoever is signed in at the provider, and returns the page
// the browser ends on.
func (e *ssoConnection) signIn(query string) *url.URL {
	e.t.Helper()

	return e.browse(e.provider.Visit(e.browse(e.login + query).String()).RequestURI())
}

// session opens the session of a sign-in that succeeded.
func (e *ssoConnection) session(landed *url.URL) map[string]any {
	e.t.Helper()
	require.Empty(e.t, landed.Query().Get("error"), landed.String())

	status, out := e.request(http.MethodPost, "/api/v1/auth/handoff/exchange", "",
		map[string]string{"code": landed.Query().Get("code")})
	require.Equal(e.t, http.StatusOK, status, out)

	return out
}

func (e *ssoConnection) open(subject, email string) map[string]any {
	e.t.Helper()
	e.provider.SignInAs(person(subject, email))

	return e.session(e.signIn(""))
}

// refused checks that the page only tells a reference, and returns the reason
// the settings show for it.
func (e *ssoConnection) refused(landed *url.URL) (string, map[string]any) {
	e.t.Helper()
	require.Equal(e.t, "SSO_REFUSED", landed.Query().Get("error"), landed.String())

	reference := landed.Query().Get("error_description")
	require.Regexp(e.t, `^[2-9A-Z]{4}-[2-9A-Z]{4}$`, reference)

	refusals, _ := e.must(http.StatusOK, http.MethodGet, idpPath+"/refusals", ``)["data"].([]any)
	for _, raw := range refusals {
		if refusal, _ := raw.(map[string]any); refusal["reference"] == reference {
			reason, _ := refusal["reason"].(string)

			return reason, refusal
		}
	}

	require.Fail(e.t, "no refusal has the reference "+reference)

	return "", nil
}

func userUID(session map[string]any) string {
	user, _ := session["user"].(map[string]any)
	uid, _ := user["uid"].(string)

	return uid
}

func TestSSOConnectionSettings(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := &ssoConnection{ssoEnv: newSSOEnv(t), provider: idptest.New(t)}

	env.must(http.StatusNotFound, http.MethodGet, idpPath, ``)
	env.must(http.StatusNotFound, http.MethodPut, idpPath+"/draft", draftBody(env.provider.Issuer(), "one"))

	out := env.must(http.StatusCreated, http.MethodPost, idpPath, `{}`)
	r.Equal("SSO", out["name"])
	r.Equal(false, out["active"])
	r.Equal("user", out["joinRole"])
	r.Equal("auto", out["joinMode"])
	r.Contains(out["redirectUri"], "/callback")
	env.must(http.StatusConflict, http.MethodPost, idpPath, `{}`)
	env.must(http.StatusConflict, http.MethodPost, idpPath+"/test", ``)
	env.must(http.StatusConflict, http.MethodPost, idpPath+"/activate", ``)

	// The secret is required, never returned, and never sent to another application.
	env.must(http.StatusUnprocessableEntity, http.MethodPut, idpPath+"/draft", draftBody(env.provider.Issuer(), ""))
	out = env.must(http.StatusOK, http.MethodPut, idpPath+"/draft", draftBody(env.provider.Issuer(), "wrong"))
	raw, err := json.Marshal(out)
	r.NoError(err)
	r.NotContains(string(raw), "wrong")

	out = env.must(http.StatusOK, http.MethodPut, idpPath+"/draft", draftBody(env.provider.Issuer(), ""))
	draft, _ := out["draft"].(map[string]any)
	r.Equal(true, draft["newSecret"])

	other := idptest.New(t)
	env.must(http.StatusUnprocessableEntity, http.MethodPut, idpPath+"/draft", draftBody(other.Issuer(), ""))

	// A draft that does not sign anybody in cannot be used.
	env.must(http.StatusConflict, http.MethodPost, idpPath+"/activate", ``)

	env.verifyDomain("acme.com")
	env.provider.SignInAs(person("owner-1", "owner@acme.com"))

	test := env.test()
	r.Equal("failed", test["status"])
	r.Equal("SECRET_REFUSED", test["reason"])
	env.must(http.StatusConflict, http.MethodPost, idpPath+"/activate", ``)

	env.must(http.StatusOK, http.MethodPut, idpPath+"/draft", draftBody(env.provider.Issuer(), idptest.ClientSecret))
	r.Equal("passed", env.test()["status"])

	// Saving the draft again asks for another test.
	env.must(http.StatusOK, http.MethodPut, idpPath+"/draft", draftBody(env.provider.Issuer(), ""))
	env.must(http.StatusConflict, http.MethodPost, idpPath+"/activate", ``)
	r.Equal("passed", env.test()["status"])

	out = env.must(http.StatusOK, http.MethodPost, idpPath+"/activate", ``)
	r.Equal(true, out["active"])
	r.Nil(out["draft"])
	r.Len(env.audit(models.EventTypeSSOConnectionActivated), 1)
	r.Len(env.audit(models.EventTypeSSOConnectionTested), 3)

	out = env.must(http.StatusOK, http.MethodPatch, idpPath,
		`{"name":"Okta","joinRole":"viewer","joinMode":"approval","secretExpiresOn":"2028-01-31"}`)
	r.Equal("Okta", out["name"])
	r.Equal("viewer", out["joinRole"])
	settings, _ := out["settings"].(map[string]any)
	r.Equal("2028-01-31", settings["secretExpiresOn"])
	env.must(http.StatusUnprocessableEntity, http.MethodPatch, idpPath, `{"joinRole":"admin"}`)
	env.must(http.StatusUnprocessableEntity, http.MethodPatch, idpPath, `{"secretExpiresOn":"soon"}`)

	env.must(http.StatusNoContent, http.MethodDelete, idpPath, ``)
	env.must(http.StatusNotFound, http.MethodGet, idpPath, ``)
}

func TestSSOConnectionRefusesSharedIssuers(t *testing.T) {
	t.Parallel()
	env := newSSOEnv(t)
	env.must(http.StatusCreated, http.MethodPost, idpPath, `{}`)

	const personalTenant = "9188040d-6c67-4c5b-b112-36a304b66dad"

	for name, test := range map[string]struct{ issuer, code string }{
		"every Microsoft tenant":    {"https://login.microsoftonline.com/common/v2.0", "TENANT_ID_REQUIRED"},
		"the personal accounts":     {"https://login.microsoftonline.com/consumers/v2.0", "TENANT_ID_REQUIRED"},
		"GitLab.com":                {"https://gitlab.com", "SHARED_ISSUER"},
		"plain http":                {"http://idp.acme.com", "ISSUER_NOT_HTTPS"},
		"not an address":            {"acme", "INVALID_ISSUER"},
		"the tenant of nobody":      {"https://login.microsoftonline.com/" + personalTenant + "/v2.0", "TENANT_ID_REQUIRED"},
		"a provider that is silent": {"https://127.0.0.1:1", "ISSUER_UNREACHABLE"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			status, out := env.call(http.MethodPut, idpPath+"/draft", env.ownerToken, draftBody(test.issuer, "s"))
			require.Equal(t, http.StatusUnprocessableEntity, status, out)

			raw, err := json.Marshal(out)
			require.NoError(t, err)
			require.Contains(t, string(raw), test.code)
		})
	}
}

func TestSSOTestSignInChangesNothing(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newSSOConnection(t)
	ctx := t.Context()

	env.provider.SignInAs(person("alice-1", "alice@acme.com"))
	test := env.test()
	r.Equal("passed", test["status"])
	r.Equal("create", test["account"])
	r.Equal("joins", test["membership"])
	r.Equal("user", test["role"])
	claims, _ := test["claims"].(map[string]any)
	r.Equal("alice-1", claims["sub"])

	_, err := env.server.dbService.GetUserByEmail(ctx, "alice@acme.com")
	r.Error(err)

	env.provider.SignInAs(person("owner-1", "owner@acme.com"))
	test = env.test()
	r.Equal("link", test["account"])
	r.Equal("member", test["membership"])
	r.Equal("owner", test["role"])

	identities, err := env.server.dbService.ListSSOIdentities(ctx, env.uid)
	r.NoError(err)
	r.Empty(identities)

	env.provider.SignInAs(person("eve-1", "eve@other.com"))
	test = env.test()
	r.Equal("failed", test["status"])
	r.Equal("EMAIL_OUTSIDE_DOMAINS", test["reason"])
	r.Equal("other.com", test["detail"])

	// A test is not a refused sign-in.
	refusals, _ := env.must(http.StatusOK, http.MethodGet, idpPath+"/refusals", ``)["data"].([]any)
	r.Empty(refusals)
}

func TestSSOANewSecretIsTestedBeforeItIsUsed(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newSSOConnection(t)

	uid := userUID(env.open("alice-1", "alice@acme.com"))

	env.must(http.StatusOK, http.MethodPut, idpPath+"/draft", draftBody(env.provider.Issuer(), "wrong"))
	r.Equal("SECRET_REFUSED", env.test()["reason"])
	env.must(http.StatusConflict, http.MethodPost, idpPath+"/activate", ``)

	// The one in use still works, and the links stay for the same application.
	r.Equal(uid, userUID(env.open("alice-1", "alice@acme.com")))

	env.provider.RotateSecret("new")
	env.must(http.StatusOK, http.MethodPut, idpPath+"/draft", draftBody(env.provider.Issuer(), "new"))
	r.Equal("open", env.test()["account"])
	out := env.must(http.StatusOK, http.MethodPost, idpPath+"/activate", ``)
	r.InDelta(1, out["linkedAccounts"], 0)

	// Another application of the provider: the links are dropped.
	other := idptest.New(t)
	other.SignInAs(person("alice-1", "alice@acme.com"))
	env.provider = other
	env.must(http.StatusOK, http.MethodPut, idpPath+"/draft", draftBody(other.Issuer(), idptest.ClientSecret))
	r.Equal("link", env.test()["account"])
	out = env.must(http.StatusOK, http.MethodPost, idpPath+"/activate", ``)
	r.InDelta(0, out["linkedAccounts"], 0)
	r.Equal(uid, userUID(env.open("alice-1", "alice@acme.com")))
}

func TestSSOSignIn(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newSSOConnection(t)
	ctx := t.Context()

	env.provider.SignInAs(person("alice-1", "Alice@Acme.com"))
	session := env.session(env.signIn("?redirect_uri=" + url.QueryEscape("/d/orgs/"+env.org.Slug+"/checks")))
	r.Equal("/d/orgs/"+env.org.Slug+"/checks", session["returnTo"])

	token, _ := session["accessToken"].(string)
	status, _ := env.call(http.MethodGet, "/checks", token, ``)
	r.Equal(http.StatusOK, status)

	user, err := env.server.dbService.GetUserByEmail(ctx, "alice@acme.com")
	r.NoError(err)
	r.Equal("alice@acme.com", user.Email)
	r.NotNil(user.EmailVerifiedAt)
	r.Equal(models.MemberRoleUser, env.member("alice@acme.com").Role)
	r.Len(env.audit(models.EventTypeOrgSSOAccountLinked), 1)

	// The session ends after 7 days when the organization sets no length.
	tokens, err := env.server.dbService.ListUserTokens(ctx, user.UID)
	r.NoError(err)
	r.Len(tokens, 1)
	r.WithinDuration(time.Now().Add(24*time.Hour), *tokens[0].ExpiresAt, time.Minute) // the refresh expiry of the test

	// A refresh keeps the method, and nothing shows the connection.
	refresh, _ := session["refreshToken"].(string)
	status, out := env.request(http.MethodPost, "/api/v1/auth/refresh", "", map[string]string{"refreshToken": refresh})
	r.Equal(http.StatusOK, status, out)

	raw, err := json.Marshal(env.audit("auth.login"))
	r.NoError(err)
	r.NotContains(string(raw), env.uid)

	// The provider changes the address: same account.
	r.Equal(user.UID, userUID(env.open("alice-1", "alice.martin@acme.com")))
	user, err = env.server.dbService.GetUser(ctx, user.UID)
	r.NoError(err)
	r.Equal("alice.martin@acme.com", user.Email)
	r.Len(env.audit(models.EventTypeOrgSSOAccountRenamed), 1)

	// Not when another account has the new one.
	r.Equal(user.UID, userUID(env.open("alice-1", "owner@acme.com")))
	user, err = env.server.dbService.GetUser(ctx, user.UID)
	r.NoError(err)
	r.Equal("alice.martin@acme.com", user.Email)
}

func TestSSOSignInFromATile(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newSSOConnection(t)
	env.provider.SignInAs(person("alice-1", "alice@acme.com"))

	page := "/d/orgs/" + env.org.Slug + "/incidents"
	session := env.session(env.signIn("?" + url.Values{
		"iss": {env.provider.Issuer() + "/"}, "login_hint": {"alice@acme.com"}, "target_link_uri": {env.ts.URL + page},
	}.Encode()))
	r.Equal(page, session["returnTo"])

	session = env.session(env.signIn("?target_link_uri=" + url.QueryEscape("https://evil.com/d")))
	r.Equal("/d/orgs/"+env.org.Slug, session["returnTo"])

	target := env.browse(env.login + "?iss=" + url.QueryEscape("https://idp.other.com"))
	r.Equal("SSO_NOT_AVAILABLE", target.Query().Get("error"))
	target = env.browse("/api/v1/auth/sso/unknown/login")
	r.Equal("SSO_NOT_AVAILABLE", target.Query().Get("error"))
}

func TestSSOCallbackNeedsItsRequest(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newSSOConnection(t)
	env.provider.SignInAs(person("alice-1", "alice@acme.com"))
	callback := "/api/v1/auth/sso/" + env.uid + "/callback"

	r.Equal("INVALID_STATE", env.browse(callback+"?code=stolen").Query().Get("error"))
	r.Equal("INVALID_STATE", env.browse(callback+"?code=stolen&state=made-up").Query().Get("error"))

	// Once only, and only on the callback of its connection.
	answer := env.provider.Visit(env.browse(env.login).String()).RequestURI()
	env.session(env.browse(answer))
	r.Equal("INVALID_STATE", env.browse(answer).Query().Get("error"))

	answer = env.provider.Visit(env.browse(env.login).String()).RequestURI()
	r.Equal("INVALID_STATE", env.browse(strings.Replace(answer, env.uid, "other", 1)).Query().Get("error"))

	// What the provider says when it refuses somebody.
	state := env.browse(env.login).Query().Get("state")
	r.Equal("access_denied", env.browse(callback+"?error=access_denied&state="+state).Query().Get("error"))

	state = env.browse(env.login).Query().Get("state")
	reason, refusal := env.refused(env.browse(callback + "?error=access_denied&error_description=" +
		url.QueryEscape("User is not assigned to the client application.") + "&state=" + state))
	r.Equal("PROVIDER_ERROR", reason)
	r.Contains(refusal["detail"], "not assigned")
}

func TestSSOSignInRefusals(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		claims  map[string]any
		prepare func(env *ssoConnection)
		want    string
	}{
		"no address":     {claims: map[string]any{"sub": "alice-1"}, want: "EMAIL_MISSING"},
		"not an address": {claims: person("alice-1", "alice"), want: "EMAIL_MISSING"},
		"another domain": {claims: person("eve-1", "eve@other.com"), want: "EMAIL_OUTSIDE_DOMAINS"},
		"a subdomain":    {claims: person("eve-1", "eve@mail.acme.com"), want: "EMAIL_OUTSIDE_DOMAINS"},
		"two at signs":   {claims: person("eve-1", `"eve@other.com"@evil.com`), want: "EMAIL_MISSING"},
		"an unverified address": {
			claims: map[string]any{"sub": "a", "email": "alice@acme.com", "email_verified": false},
			want:   "EMAIL_NOT_VERIFIED",
		},
		"a super admin": {
			claims: person("root-1", "root@acme.com"),
			prepare: func(env *ssoConnection) {
				granted := true
				root := env.newMember("root@acme.com", models.MemberRoleOwner)
				require.NoError(env.t, env.server.dbService.UpdateUser(
					env.t.Context(), root.UID, &models.UserUpdate{SuperAdmin: &granted}))
			},
			want: "ACCOUNT_PROTECTED",
		},
		"a service account": {
			claims: person("bot-1", "bot@acme.com"),
			prepare: func(env *ssoConnection) {
				bot := models.NewServiceAccount(env.org.UID, "bot", "Bot")
				bot.Email = "bot@acme.com"
				require.NoError(env.t, env.server.dbService.CreateUser(env.t.Context(), bot))
			},
			want: "ACCOUNT_PROTECTED",
		},
		"somebody SCIM removed": {
			claims: person("bob-1", "bob@acme.com"),
			prepare: func(env *ssoConnection) {
				id := env.provision("bob@acme.com")
				env.mustSCIM(http.StatusOK, http.MethodPatch, "/Users/"+id, oktaDeactivate)
			},
			want: "DEPROVISIONED",
		},
		"somebody SCIM removed, whose account is gone": {
			claims: person("bob-1", "bob@acme.com"),
			prepare: func(env *ssoConnection) {
				id := env.provision("bob@acme.com")
				env.mustSCIM(http.StatusOK, http.MethodPatch, "/Users/"+id, oktaDeactivate)

				bob, err := env.server.dbService.GetUserByEmail(env.t.Context(), "bob@acme.com")
				require.NoError(env.t, err)
				require.NoError(env.t, env.server.authService.DeleteAccount(
					env.t.Context(), bob.UID, auth.DeleteAccountRequest{Email: bob.Email}))
			},
			want: "DEPROVISIONED",
		},
		"the address of somebody who left": {
			claims:  person("alice-2", "alice@acme.com"),
			prepare: func(env *ssoConnection) { env.open("alice-1", "alice@acme.com") },
			want:    "OTHER_PERSON",
		},
		"another client secret": {
			claims:  person("alice-1", "alice@acme.com"),
			prepare: func(env *ssoConnection) { env.provider.RotateSecret("new") },
			want:    "SECRET_REFUSED",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := newSSOConnection(t)

			if test.prepare != nil {
				test.prepare(env)
			}

			env.provider.SignInAs(test.claims)
			reason, _ := env.refused(env.signIn(""))
			require.Equal(t, test.want, reason)
		})
	}
}

// Two people of the provider have had the same address.
func TestSSOAnAddressGivenToSomebodyElse(t *testing.T) {
	t.Parallel()

	refuse := func(t *testing.T) (*ssoConnection, string, string) {
		t.Helper()

		env := newSSOConnection(t)
		former := userUID(env.open("alice-1", "alice@acme.com"))
		env.provider.SignInAs(person("alice-2", "alice@acme.com"))
		_, refusal := env.refused(env.signIn(""))
		uid, _ := refusal["uid"].(string)
		env.must(http.StatusUnprocessableEntity, http.MethodPost, idpPath+"/refusals/"+uid+"/resolve", `{}`)

		return env, former, idpPath + "/refusals/" + uid + "/resolve"
	}

	t.Run("the same person, created again", func(t *testing.T) {
		t.Parallel()
		env, former, resolve := refuse(t)

		env.must(http.StatusNoContent, http.MethodPost, resolve, `{"decision":"same_person"}`)
		require.Equal(t, former, userUID(env.open("alice-2", "alice@acme.com")))
		env.must(http.StatusNotFound, http.MethodPost, resolve, `{"decision":"same_person"}`)
	})

	t.Run("a new person", func(t *testing.T) {
		t.Parallel()
		env, former, resolve := refuse(t)

		env.must(http.StatusNoContent, http.MethodPost, resolve, `{"decision":"new_person"}`)

		newcomer := userUID(env.open("alice-2", "alice@acme.com"))
		require.NotEqual(t, former, newcomer)

		// The former one was only renamed at the provider: the account follows.
		require.Equal(t, former, userUID(env.open("alice-1", "alice.martin@acme.com")))

		user, err := env.server.dbService.GetUser(t.Context(), former)
		require.NoError(t, err)
		require.Equal(t, "alice.martin@acme.com", user.Email)
	})
}

// Somebody created the account before its owner came: nothing they set lives on.
func TestSSOTakesOverAnUnverifiedAccount(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newSSOConnection(t)
	ctx := t.Context()

	hash := "$argon2id$squatter"
	squatted := models.NewUser("alice@acme.com")
	squatted.PasswordHash = &hash
	r.NoError(env.server.dbService.CreateUser(ctx, squatted))
	r.NoError(env.server.dbService.CreateUserProvider(ctx,
		models.NewUserProvider(squatted.UID, models.ProviderTypeGitHub, "squatter")))

	env.provider.SignInAs(person("alice-1", "alice@acme.com"))
	test := env.test()
	r.Equal("link", test["account"])
	r.Equal(true, test["cleaned"])

	r.Equal(squatted.UID, userUID(env.session(env.signIn(""))))

	user, err := env.server.dbService.GetUser(ctx, squatted.UID)
	r.NoError(err)
	r.Nil(user.PasswordHash)
	r.NotNil(user.EmailVerifiedAt)

	providers, err := env.server.dbService.ListUserProvidersByUser(ctx, squatted.UID)
	r.NoError(err)
	r.Empty(providers)
}

func TestSSOJoinWithApproval(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newSSOConnection(t)
	env.must(http.StatusOK, http.MethodPatch, idpPath, `{"joinMode":"approval"}`)

	env.provider.SignInAs(person("alice-1", "alice@acme.com"))
	r.Equal("request", env.test()["membership"])
	r.Equal(env.org.Slug, env.session(env.signIn(""))["membershipPending"])

	user, err := env.server.dbService.GetUserByEmail(t.Context(), "alice@acme.com")
	r.NoError(err)
	_, err = env.server.dbService.GetMemberByUserAndOrg(t.Context(), user.UID, env.org.UID)
	r.Error(err)
}

// Two organizations whose providers give the same sub.
func TestSSOConnectionsDoNotShareLinks(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newSSOConnection(t)
	alice := userUID(env.open("person-1", "alice@acme.com"))

	other := models.NewOrganization("other", "Other")
	r.NoError(env.server.dbService.CreateOrganization(t.Context(), other))

	owner := env.org
	env.org = other
	boss := env.newMember("boss@other.com", models.MemberRoleOwner)
	env.ownerToken = mintTestToken(t, env.server, boss.UID, other.Slug, string(models.MemberRoleOwner), false)
	env.verifyDomain("other.com")

	out := env.must(http.StatusCreated, http.MethodPost, idpPath, `{}`)
	uid, _ := out["uid"].(string)
	env.login = "/api/v1/auth/sso/" + uid + "/login"
	env.must(http.StatusOK, http.MethodPut, idpPath+"/draft", draftBody(env.provider.Issuer(), idptest.ClientSecret))
	env.provider.SignInAs(person("person-1", "bob@other.com"))
	r.Equal("create", env.test()["account"])
	env.must(http.StatusOK, http.MethodPost, idpPath+"/activate", ``)

	bob := env.open("person-1", "bob@other.com")
	r.NotEqual(alice, userUID(bob))

	// The provider of one organization says nothing about the domain of the other.
	env.provider.SignInAs(person("person-1", "alice@acme.com"))
	reason, _ := env.refused(env.signIn(""))
	r.Equal("EMAIL_OUTSIDE_DOMAINS", reason)

	r.NotEqual(owner.UID, other.UID)
}

func TestSSOLookup(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newSSOConnection(t)

	for _, address := range []string{"owner@acme.com", " nobody@ACME.com "} {
		status, out := env.request(http.MethodPost, "/api/v1/auth/sso/lookup", "", map[string]string{"email": address})
		r.Equal(http.StatusOK, status, out)
		r.Equal(env.login, out["loginUrl"])
		r.Equal("Acme SSO", out["name"])
	}

	for _, address := range []string{"owner@other.com", "acme.com", ""} {
		status, _ := env.request(http.MethodPost, "/api/v1/auth/sso/lookup", "", map[string]string{"email": address})
		r.Equal(http.StatusNotFound, status, address)
	}

	status, out := env.request(http.MethodGet, "/api/v1/auth/providers?org="+env.org.Slug, "", nil)
	r.Equal(http.StatusOK, status)
	r.Equal(true, out["ssoLookup"])
	r.Equal([]any{map[string]any{"name": "Acme SSO", "type": "org", "loginUrl": env.login}}, out["data"])

	_, out = env.request(http.MethodGet, "/api/v1/auth/providers", "", nil)
	r.Equal([]any{}, out["data"])
}

// The members can be required to sign in with the connection.
func TestSSORequiringTheConnection(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newSSOConnection(t)
	password := env.ownerToken

	settings := env.must(http.StatusOK, http.MethodGet, "/settings", ``)
	r.Equal([]any{map[string]any{"name": "Acme SSO", "type": "org", "loginUrl": env.login}},
		settings["availableSsoProviders"])

	// Not from a session that would be locked out.
	env.must(http.StatusConflict, http.MethodPatch, "/settings", `{"requiredSsoProviders":["org"]}`)

	env.ownerToken, _ = env.open("owner-1", "owner@acme.com")["accessToken"].(string)
	env.must(http.StatusOK, http.MethodPatch, "/settings", `{"requiredSsoProviders":["org"]}`)
	refused := env.must(http.StatusConflict, http.MethodDelete, idpPath, ``)
	r.Equal("CONNECTION_REQUIRED", refused["code"])

	status, out := env.call(http.MethodGet, "/checks", password, ``)
	r.Equal(http.StatusForbidden, status)
	r.Equal("SSO_REQUIRED", out["code"])

	status, out = env.request(http.MethodGet, "/api/v1/auth/me", env.ownerToken, nil)
	r.Equal(http.StatusOK, status, out)

	env.must(http.StatusOK, http.MethodPatch, "/settings", `{"requiredSsoProviders":[]}`)
	env.must(http.StatusNoContent, http.MethodDelete, idpPath, ``)
}

// An API token of an owner manages the domains, never the provider.
func TestSSOConnectionIsNotForAPITokens(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newSSOConnection(t)

	created := env.must(http.StatusCreated, http.MethodPost, "/tokens", `{"name":"terraform"}`)
	env.ownerToken, _ = created["token"].(string)
	r.NotEmpty(env.ownerToken)

	env.must(http.StatusOK, http.MethodGet, idpPath, ``)
	env.addDomain("acme.org")

	for _, call := range [][2]string{
		{http.MethodPost, idpPath},
		{http.MethodPatch, idpPath},
		{http.MethodDelete, idpPath},
		{http.MethodPut, idpPath + "/draft"},
		{http.MethodPost, idpPath + "/test"},
		{http.MethodPost, idpPath + "/activate"},
		{http.MethodPost, idpPath + "/refusals/x/resolve"},
	} {
		r.Equal("PAT_FORBIDDEN", env.must(http.StatusForbidden, call[0], call[1], `{}`)["code"], call)
	}
}

func TestSSOConnectionIsForOwners(t *testing.T) {
	t.Parallel()
	env := newSSOConnection(t)

	admin := env.newMember("admin@acme.com", models.MemberRoleAdmin)
	token := mintTestToken(t, env.server, admin.UID, env.org.Slug, string(models.MemberRoleAdmin), false)

	status, _ := env.call(http.MethodGet, idpPath, token, ``)
	require.Equal(t, http.StatusForbidden, status)
}

// The groups of the provider of an organization give no role on the server, nor
// in the organization: only the provider of the server has such settings.
func TestSSOGroupsOfAnOrganizationGiveNoRole(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newSSOConnection(t)

	draft := env.must(http.StatusOK, http.MethodPut, idpPath+"/draft",
		`{"settings":{"preset":"okta","issuer":"`+env.provider.Issuer()+`","clientId":"`+idptest.ClientID+`",`+
			`"groupsClaim":"groups","superAdminGroups":"admins","orgAdminGroups":"admins"}}`)
	r.NotContains(fmt.Sprint(draft), "admins")

	claims := person("alice-1", "alice@acme.com")
	claims["groups"] = []string{"admins"}
	env.provider.SignInAs(claims)

	r.NotContains(env.test(), "roles")
	env.must(http.StatusOK, http.MethodPost, idpPath+"/activate", ``)

	alice := userUID(env.session(env.signIn("")))
	user, err := env.server.dbService.GetUser(t.Context(), alice)
	r.NoError(err)
	r.False(user.SuperAdmin)

	member, err := env.server.dbService.GetMemberByUserAndOrg(t.Context(), alice, env.org.UID)
	r.NoError(err)
	r.Equal(models.MemberRoleUser, member.Role)
}

// A server that refuses private targets does not call a provider on its own
// network for an organization. The hosted service is one.
func TestSSOProviderOnAPrivateNetwork(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newSSOConnection(t)
	env.server.sso.Providers = idp.NewClient(egress.New(false))

	for _, issuer := range []string{"https://10.0.0.5", "https://127.0.0.1:1/realms/acme", "https://[::1]:1"} {
		out := env.must(http.StatusUnprocessableEntity, http.MethodPut, idpPath+"/draft", draftBody(issuer, "secret"))
		fields, _ := out["fields"].([]any)
		r.Len(fields, 1)

		field, _ := fields[0].(map[string]any)
		r.Equal("ISSUER_PRIVATE_ADDRESS", field["code"], issuer)
	}
}
