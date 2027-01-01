package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/auth"
	"github.com/fclairamb/solidping/server/internal/handlers/usernotifications"
)

// People from outside the domains of the organization (spec 2026-12-31-01),
// through the real routes.

const (
	contractorEmail = "dana@contractor.example"
	linkPath        = authPath + "/sso/link"
)

// contractorEnv is an organization with a connection, and dana, a contractor it
// invited, who has a password and an organization of their own.
type contractorEnv struct {
	*managedEnv

	dana   *models.User
	studio *models.Organization
	// danaToken is a session of dana that a password opened.
	danaToken string
}

func newContractorEnv(t *testing.T, configure ...func(*config.Config)) *contractorEnv {
	t.Helper()

	env := &contractorEnv{managedEnv: newManagedEnv(t, configure...)}
	env.dana = env.newMember(contractorEmail, models.MemberRoleUser)
	env.setPassword(env.dana)

	env.studio = models.NewOrganization("studio", "Studio")
	require.NoError(t, env.server.dbService.CreateOrganization(t.Context(), env.studio))

	owner := models.NewOrganizationMember(env.studio.UID, env.dana.UID, models.MemberRoleOwner)
	owner.JoinedAt = &env.studio.CreatedAt
	require.NoError(t, env.server.dbService.CreateOrganizationMember(t.Context(), owner))

	env.danaToken = env.signInWithPassword(contractorEmail, "studio")

	return env
}

// asked signs in as somebody whose link has to be confirmed first, and returns
// the cookie that holds it.
func (e *contractorEnv) asked(query string, claims map[string]any) *http.Cookie {
	e.t.Helper()
	e.provider.SignInAs(claims)

	callback := e.provider.Visit(e.browse(e.login + query).String()).RequestURI()

	landed, cookies := e.visit(e.cookies, callback)
	require.Equal(e.t, "/d/sso-link", landed.Path)

	cookie := cookieNamed(cookies, "sp_sso_link")
	require.NotNil(e.t, cookie)
	require.True(e.t, cookie.HttpOnly)
	require.Equal(e.t, http.SameSiteLaxMode, cookie.SameSite)
	require.Equal(e.t, linkPath, cookie.Path)

	return cookie
}

func cookieNamed(cookies []*http.Cookie, prefix string) *http.Cookie {
	for _, cookie := range cookies {
		if strings.HasPrefix(cookie.Name, prefix) {
			return cookie
		}
	}

	return nil
}

// link calls the route of the pending link.
func (e *contractorEnv) link(method, token string, cookie *http.Cookie) (int, map[string]any) {
	e.t.Helper()

	req, err := http.NewRequestWithContext(e.t.Context(), method, e.ts.URL+linkPath, strings.NewReader(`{}`))
	require.NoError(e.t, err)

	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	if cookie != nil {
		req.AddCookie(cookie)
	}

	resp, err := e.ts.Client().Do(req)
	require.NoError(e.t, err)

	defer func() { _ = resp.Body.Close() }()

	out := map[string]any{}
	require.NoError(e.t, json.NewDecoder(resp.Body).Decode(&out))

	return resp.StatusCode, out
}

// linked confirms the link of dana, and returns the session it opens.
func (e *contractorEnv) linked() map[string]any {
	e.t.Helper()

	status, out := e.link(http.MethodPost, e.danaToken, e.asked("", person("dana-1", contractorEmail)))
	require.Equal(e.t, http.StatusOK, status, out)
	require.NotEmpty(e.t, out["accessToken"])

	return out
}

func (e *contractorEnv) limitedToken() string {
	e.t.Helper()

	token, _ := e.linked()["accessToken"].(string)

	return token
}

func (e *contractorEnv) requireLimited(method, path, token string, body any) {
	e.t.Helper()

	status, out := e.request(method, path, token, body)
	require.Equalf(e.t, http.StatusForbidden, status, "%s %s: %v", method, path, out)
	require.Equalf(e.t, "SSO_SESSION_LIMITED", out["code"], "%s %s: %v", method, path, out)
}

func (e *contractorEnv) requireStatus(want int, method, path, token string, body any) map[string]any {
	e.t.Helper()

	status, out := e.request(method, path, token, body)
	require.Equalf(e.t, want, status, "%s %s: %v", method, path, out)

	return out
}

func organizationSlugs(out map[string]any) []string {
	organizations, _ := out["organizations"].([]any)
	slugs := make([]string, 0, len(organizations))

	for _, raw := range organizations {
		organization, _ := raw.(map[string]any)
		slug, _ := organization["slug"].(string)
		slugs = append(slugs, slug)
	}

	return slugs
}

func TestSSOContractorConfirmsTheLink(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newContractorEnv(t)

	// Whoever is not a member gets the same answer, with or without an account.
	outsider := models.NewUser("erin@contractor.example")
	r.NoError(env.server.dbService.CreateUser(t.Context(), outsider))

	for _, address := range []string{"nobody@contractor.example", outsider.Email} {
		env.provider.SignInAs(person("x-"+address, address))

		reason, refusal := env.refused(env.signIn(""))
		r.Equal("EMAIL_OUTSIDE_DOMAINS", reason)
		r.Equal("contractor.example", refusal["detail"])
	}

	cookie := env.asked("?redirect_uri=/d/orgs/"+env.org.Slug+"/checks", person("dana-1", contractorEmail))

	status, out := env.link(http.MethodGet, "", nil)
	r.Equal(http.StatusNotFound, status, out)

	status, out = env.link(http.MethodGet, "", cookie)
	r.Equal(http.StatusOK, status, out)
	r.Equal(map[string]any{
		"organization": map[string]any{"slug": env.org.Slug, "name": env.org.Name},
		"provider":     "Acme SSO", "email": contractorEmail,
	}, out)

	// Only a session of dana confirms it, not a token of theirs.
	apiToken, _ := env.requireStatus(http.StatusCreated, http.MethodPost, "/api/v1/orgs/studio/tokens",
		env.danaToken, map[string]string{"name": "ci"})["token"].(string)

	for token, want := range map[string]int{
		"": http.StatusUnauthorized, env.bobToken: http.StatusForbidden, apiToken: http.StatusForbidden,
	} {
		status, out = env.link(http.MethodPost, token, cookie)
		r.Equal(want, status, out)
	}

	status, out = env.link(http.MethodPost, env.danaToken, cookie)
	r.Equal(http.StatusOK, status, out)
	r.Equal("/d/orgs/"+env.org.Slug+"/checks", out["returnTo"])
	r.Equal(env.dana.UID, userUID(out))
	r.Equal([]string{env.org.Slug}, organizationSlugs(out))
	r.Equal(map[string]any{"slug": env.org.Slug, "organization": env.org.Name, "provider": "Acme SSO"},
		out["user"].(map[string]any)["limitedTo"]) //nolint:forcetypeassert // a test

	// It works once.
	status, out = env.link(http.MethodPost, env.danaToken, cookie)
	r.NotEqual(http.StatusOK, status, out)

	linked := env.audit(models.EventTypeOrgSSOAccountLinked)
	r.NotEmpty(linked)
	r.Equal(true, linked[0].Payload["confirmed"])
	r.Equal(contractorEmail, linked[0].Payload["email"])

	// The next time, the provider is enough, whatever address it gives: the one
	// of the account belongs to dana.
	for _, address := range []string{contractorEmail, "dana.new@contractor.example"} {
		session := env.open("dana-1", address)
		r.Equal(env.dana.UID, userUID(session))
		r.Equal([]string{env.org.Slug}, organizationSlugs(session))
	}

	user, err := env.server.dbService.GetUser(t.Context(), env.dana.UID)
	r.NoError(err)
	r.Equal(contractorEmail, user.Email)
}

// Only the browser that started the sign-in can confirm the link: somebody who
// signs in at the provider as dana cannot have dana open their callback.
func TestSSOContractorLinkStaysInItsBrowser(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newContractorEnv(t)
	env.provider.SignInAs(person("mallory-1", contractorEmail))

	callback := env.provider.Visit(env.browse(env.login).String()).RequestURI()

	landed, cookies := env.elsewhere(callback)
	r.Equal("INVALID_STATE", landed.Query().Get("error"))
	r.Empty(cookies)

	status, out := env.link(http.MethodGet, env.danaToken, cookieNamed(cookies, "sp_sso_link"))
	r.Equal(http.StatusNotFound, status, out)

	// Nobody exchanged the code, and the browser that started it still can.
	landed, cookies = env.visit(env.cookies, callback)
	r.Equal("/d/sso-link", landed.Path)

	status, out = env.link(http.MethodPost, env.danaToken, cookieNamed(cookies, "sp_sso_link"))
	r.Equal(http.StatusOK, status, out)
	r.Equal(env.dana.UID, userUID(out))
}

// Another person of the provider with the same address is not dana, until dana
// says so.
func TestSSOContractorLinkIsForOnePerson(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newContractorEnv(t)
	env.linked()

	env.danaToken = env.signInWithPassword(contractorEmail, "studio")
	cookie := env.asked("", person("dana-2", contractorEmail))
	r.Equal(env.dana.UID, userUID(env.open("dana-1", contractorEmail)))

	status, out := env.link(http.MethodPost, env.danaToken, cookie)
	r.Equal(http.StatusOK, status, out)
	r.Equal(env.dana.UID, userUID(env.open("dana-2", contractorEmail)))

	// The first person has to be confirmed again.
	env.asked("", person("dana-1", contractorEmail))
}

func TestSSOContractorIsRefused(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newContractorEnv(t)
	database := env.server.dbService

	// The organization can change between the sign-in and the confirmation.
	pending := env.asked("", person("dana-1", contractorEmail))

	now := time.Now()
	domain := models.NewOrgDomain(env.studio.UID, "contractor.example", "token")
	domain.VerifiedAt, domain.ManagedAt = &now, &now
	r.NoError(database.SaveOrgDomain(t.Context(), domain))

	env.provider.SignInAs(person("dana-1", contractorEmail))
	reason, refusal := env.refused(env.signIn(""))
	r.Equal("MANAGED_ELSEWHERE", reason)
	r.Equal("contractor.example", refusal["detail"])

	domain.ManagedAt = nil
	r.NoError(database.SaveOrgDomain(t.Context(), domain))

	member, err := database.GetMemberByUserAndOrg(t.Context(), env.dana.UID, env.org.UID)
	r.NoError(err)
	r.NoError(database.DeleteOrganizationMember(t.Context(), member.UID))

	status, out := env.link(http.MethodPost, env.danaToken, pending)
	r.Equal(http.StatusForbidden, status, out)
	r.Equal("SSO_REFUSED", out["code"])
	r.Regexp(`^[2-9A-Z]{4}-[2-9A-Z]{4}$`, out["title"])

	root := env.newMember("root@contractor.example", models.MemberRoleUser)
	r.NoError(database.UpdateUser(t.Context(), root.UID, &models.UserUpdate{SuperAdmin: new(true)}))
	env.provider.SignInAs(person("root-1", root.Email))
	reason, _ = env.refused(env.signIn(""))
	r.Equal("ACCOUNT_PROTECTED", reason)
}

// Somebody who left does not come back on their own, whatever the join mode.
func TestSSOContractorRemoved(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newContractorEnv(t)
	token := env.limitedToken()
	checks := "/api/v1/orgs/" + env.org.Slug + "/checks"
	env.requireStatus(http.StatusOK, http.MethodGet, checks, token, nil)

	member, err := env.server.dbService.GetMemberByUserAndOrg(t.Context(), env.dana.UID, env.org.UID)
	r.NoError(err)
	env.must(http.StatusNoContent, http.MethodDelete, "/members/"+member.UID, ``)

	status, _ := env.request(http.MethodGet, checks, token, nil)
	r.Contains([]int{http.StatusUnauthorized, http.StatusForbidden}, status)

	env.provider.SignInAs(person("dana-1", contractorEmail))
	reason, _ := env.refused(env.signIn(""))
	r.Equal("EMAIL_OUTSIDE_DOMAINS", reason)
	r.Nil(env.member(contractorEmail))
}

func TestSSOLimitedSession(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newContractorEnv(t)
	studioToken := env.requireStatus(http.StatusCreated, http.MethodPost, "/api/v1/orgs/studio/tokens",
		env.danaToken, map[string]string{"name": "studio"})
	session := env.linked()
	token, _ := session["accessToken"].(string)
	org := "/api/v1/orgs/" + env.org.Slug

	me := env.requireStatus(http.StatusOK, http.MethodGet, authPath+"/me", token, nil)
	r.Equal([]string{env.org.Slug}, organizationSlugs(me))

	// Its organization, and the harmless part of the account.
	env.requireStatus(http.StatusOK, http.MethodGet, org+"/checks", token, nil)
	env.requireStatus(http.StatusOK, http.MethodPatch, authPath+"/me", token, map[string]string{"name": "Dana"})

	// Nothing that belongs to the rest of the account.
	env.requireLimited(http.MethodGet, "/api/v1/orgs/studio/checks", token, nil)
	env.requireLimited(http.MethodGet, "/api/v1/orgs/studio/events/ws", token, nil)
	env.requireLimited(http.MethodPost, "/api/v1/orgs", token, map[string]string{"name": "Mine", "slug": "mine"})
	env.requireLimited(http.MethodPatch, authPath+"/me", token, map[string]string{"email": "dana@acme.com"})
	env.requireLimited(http.MethodPatch, authPath+"/me", token, map[string]string{"username": "dana"})
	env.requireLimited(http.MethodDelete, authPath+"/me", token, nil)
	env.requireLimited(http.MethodGet, authPath+"/me/export", token, nil)
	env.requireLimited(http.MethodPost, authPath+"/change-password", token,
		map[string]string{"currentPassword": managedPassword, "newPassword": "another-horse-2"})
	env.requireLimited(http.MethodGet, authPath+"/passkeys", token, nil)
	env.requireLimited(http.MethodPost, authPath+"/switch-org", token, map[string]string{"org": "studio"})

	// The tokens of the other organization are neither shown nor revoked.
	listed := env.requireStatus(http.StatusOK, http.MethodGet, authPath+"/tokens", token, nil)
	raw, err := json.Marshal(listed)
	r.NoError(err)
	r.NotContains(string(raw), "studio")

	studioUID, _ := studioToken["uid"].(string)
	r.NotEmpty(studioUID, studioToken)
	env.requireStatus(http.StatusNotFound, http.MethodDelete, authPath+"/tokens/"+studioUID, token, nil)

	created := env.requireStatus(http.StatusCreated, http.MethodPost, org+"/tokens", token,
		map[string]string{"name": "mine"})
	createdUID, _ := created["uid"].(string)
	env.requireStatus(http.StatusNoContent, http.MethodDelete, authPath+"/tokens/"+createdUID, token, nil)

	// It stays limited when it is renewed, and when it goes back to its
	// organization.
	renewed := env.requireStatus(http.StatusOK, http.MethodPost, authPath+"/refresh", "",
		map[string]any{"refreshToken": session["refreshToken"]})
	renewedToken, _ := renewed["accessToken"].(string)
	env.requireLimited(http.MethodGet, "/api/v1/orgs/studio/checks", renewedToken, nil)

	back := env.requireStatus(http.StatusOK, http.MethodPost, authPath+"/switch-org", renewedToken,
		map[string]string{"org": env.org.Slug})
	backToken, _ := back["accessToken"].(string)
	env.requireLimited(http.MethodGet, "/api/v1/orgs/studio/checks", backToken, nil)
	env.requireStatus(http.StatusOK, http.MethodGet, org+"/checks", backToken, nil)

	// The password still opens all of it.
	env.requireStatus(http.StatusOK, http.MethodGet, "/api/v1/orgs/studio/checks",
		env.signInWithPassword(contractorEmail, "studio"), nil)
}

// A linked Telegram account signs in to the whole account (GHSA-247m-xrhw-r5jc).
// dana has no password, so only the limit of the session refuses the link.
func TestSSOLimitedSessionLinksNoTelegramAccount(t *testing.T) {
	t.Parallel()

	for name, loginEnabled := range map[string]bool{"sign-in on": true, "sign-in off": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := require.New(t)
			env := newContractorEnv(t, func(cfg *config.Config) {
				cfg.Telegram = config.TelegramConfig{
					BotToken: "123456789:AAtest", BotUsername: "acme_bot", WebhookSecret: "secret",
					BaseURL: "http://127.0.0.1:1", LoginEnabled: loginEnabled,
				}
				// Off by default next to another way to sign in.
				cfg.Auth.LocalLoginEnabled = true
			})
			r.Equal(loginEnabled, env.server.config.Telegram.LoginActive())

			otherWay := env.signInWithPassword(contractorEmail, env.org.Slug)
			r.NoError(env.server.dbService.UpdateUser(t.Context(), env.dana.UID, &models.UserUpdate{PasswordHash: new("")}))

			links := func() int {
				entries, err := env.server.dbService.ListStateEntries(
					t.Context(), nil, usernotifications.TelegramLinkStatePrefix)
				r.NoError(err)

				return len(entries)
			}

			path := "/api/v1/orgs/" + env.org.Slug + "/users/me/telegram/link"
			env.requireLimited(http.MethodPost, path, env.limitedToken(), nil)
			r.Zero(links())

			// The same person, signed in another way.
			out := env.requireStatus(http.StatusCreated, http.MethodPost, path, otherWay, nil)
			r.Contains(out["url"], "https://t.me/acme_bot?start=")
			r.Equal(1, links())
		})
	}
}

// A command line signed in from a limited session gets a token of its
// organization, and of no other.
func TestSSOLimitedSessionSignsACommandLineIn(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newContractorEnv(t)
	token := env.limitedToken()

	for org, want := range map[string]int{"studio": http.StatusForbidden, env.org.Slug: http.StatusOK} {
		started := env.requireStatus(http.StatusOK, http.MethodPost, authPath+"/device", "",
			map[string]string{"clientName": "sp"})
		status, out := env.request(http.MethodPost, authPath+"/device/consent", token,
			map[string]any{"userCode": started["user_code"], "org": org, "approve": true})
		r.Equal(want, status, out)
	}
}

// An organization that requires its connection still lets somebody confirm the
// link that lets them in.
func TestSSOContractorOfAnOrganizationThatRequiresIt(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newContractorEnv(t)
	env.must(http.StatusOK, http.MethodPatch, "/settings", `{"requireSso":["org"]}`)

	status, out := env.request(http.MethodGet, "/api/v1/orgs/"+env.org.Slug+"/checks", env.danaToken, nil)
	r.Equal(http.StatusForbidden, status, out)

	env.requireStatus(http.StatusOK, http.MethodGet, "/api/v1/orgs/"+env.org.Slug+"/checks", env.limitedToken(), nil)
}

// A sign-in that a mobile app started goes through the provider again, and ends
// in the app.
func TestSSOContractorInAMobileApp(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newContractorEnv(t)

	app := "/d/auth/app?client=android&challenge=" + strings.Repeat("a", 43)
	cookie := env.asked("?redirect_uri="+url.QueryEscape(app), person("dana-1", contractorEmail))

	status, out := env.link(http.MethodPost, env.danaToken, cookie)
	r.Equal(http.StatusOK, status, out)
	r.Empty(out["accessToken"])

	next, _ := out["continueUrl"].(string)
	r.True(strings.HasPrefix(next, env.login+"?redirect_uri="), next)

	// The session of the browser is not the one of the app.
	env.requireStatus(http.StatusOK, http.MethodGet, "/api/v1/orgs/studio/checks", env.danaToken, nil)

	landed := env.browse(env.provider.Visit(env.browse(next).String()).RequestURI())
	r.Equal("/d/auth/app/confirm", landed.Path)
}

// What a session opens follows the domains and the connection, without waiting
// for it to be renewed.
func TestSSOSessionFollowsTheConnection(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newContractorEnv(t)
	database := env.server.dbService
	org := "/api/v1/orgs/" + env.org.Slug + "/checks"

	bob := env.open("bob-1", "bob@acme.com")
	bobToken, _ := bob["accessToken"].(string)
	danaToken := env.limitedToken()

	env.requireStatus(http.StatusOK, http.MethodPost, authPath+"/switch-org", bobToken, map[string]string{"org": "hobby"})
	env.requireLimited(http.MethodPost, authPath+"/switch-org", danaToken, map[string]string{"org": "studio"})

	// The organization loses the domain of bob, and proves the one of dana.
	domain, err := database.GetVerifiedOrgDomain(t.Context(), "acme.com")
	r.NoError(err)
	domain.Release()
	r.NoError(database.SaveOrgDomain(t.Context(), domain))
	env.verifyDomain("contractor.example")

	env.requireLimited(http.MethodPost, authPath+"/switch-org", bobToken, map[string]string{"org": "hobby"})
	env.requireStatus(http.StatusOK, http.MethodGet, org, bobToken, nil)
	env.requireStatus(http.StatusOK, http.MethodPost, authPath+"/switch-org", danaToken,
		map[string]string{"org": "studio"})

	// A super admin is never signed in by the provider of an organization.
	r.NoError(database.UpdateUser(t.Context(), env.dana.UID, &models.UserUpdate{SuperAdmin: new(true)}))
	env.requireStatus(http.StatusUnauthorized, http.MethodGet, org, danaToken, nil)

	// Nobody vouches for the session once the connection is gone.
	env.ownerToken = env.password
	env.must(http.StatusNoContent, http.MethodDelete, idpPath, ``)
	env.requireStatus(http.StatusUnauthorized, http.MethodGet, org, bobToken, nil)
	env.requireStatus(http.StatusUnauthorized, http.MethodPost, authPath+"/refresh", "",
		map[string]any{"refreshToken": bob["refreshToken"]})
}

// TestEveryAccountRouteIsClosedToALimitedSession walks the real route table: a
// route outside the organizations that needs somebody signed in refuses a
// limited session, unless auth.LimitedSessionRoutes names it.
func TestEveryAccountRouteIsClosedToALimitedSession(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newContractorEnv(t)
	token := env.limitedToken()

	named := map[string]bool{}
	for _, route := range auth.LimitedSessionRoutes() {
		named[route[0]+" "+route[1]] = false
	}

	closed := 0

	// Nothing leaves the server: some public routes redirect to a provider.
	call := func(method, path, credential string) (int, string) {
		req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(`{}`))
		if credential != "" {
			req.Header.Set("Authorization", "Bearer "+credential)
		}

		answer := httptest.NewRecorder()
		env.server.Handler().ServeHTTP(answer, req)

		var body struct {
			Code string `json:"code"`
		}

		_ = json.Unmarshal(answer.Body.Bytes(), &body)

		return answer.Code, body.Code
	}

	r.NoError(env.server.router.Walk(func(method, pattern string) error {
		key := method + " " + pattern
		if _, ok := named[key]; ok {
			named[key] = true

			return nil
		}

		if method == http.MethodOptions || method == http.MethodHead ||
			!strings.HasPrefix(pattern, "/api/") || strings.Contains(pattern, "{org}") ||
			// MCP has its own gate, and the agents credentials of their own.
			strings.HasPrefix(pattern, "/api/v1/mcp") || strings.HasPrefix(pattern, "/api/v1/agent/") {
			return nil
		}

		path, ok := concreteURLForPattern(pattern, env.org.Slug)
		r.True(ok, pattern)

		if status, code := call(method, path, ""); status != http.StatusUnauthorized || code != "NO_TOKEN" {
			return nil // public, or behind a credential of its own
		}

		status, code := call(method, path, token)
		r.Equalf(http.StatusForbidden, status, "%s: %s", key, code)
		r.Equalf("SSO_SESSION_LIMITED", code, "%s", key)

		closed++

		return nil
	}))

	r.Greater(closed, 25)

	for key, seen := range named {
		r.Truef(seen, "%s is not a route any more", key)
	}
}
