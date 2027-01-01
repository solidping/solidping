package app

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/email"
	"github.com/fclairamb/solidping/server/internal/utils/passwords"
)

// Managed accounts (spec 2026-12-31-01) through the real routes.

const (
	managedPassword = "correct-horse-1"
	authPath        = "/api/v1/auth"
)

// managedEnv is an organization that is about to manage the accounts of
// acme.com, with bob, a member who has a password and an organization of their own.
type managedEnv struct {
	*ssoConnection

	domain   string
	password string // the session of the owner that a password opened
	bob      *models.User
	bobToken string
	hobby    *models.Organization
}

func newManagedEnv(t *testing.T, configure ...func(*config.Config)) *managedEnv {
	t.Helper()

	env := &managedEnv{ssoConnection: newSSOConnection(t, configure...)}
	env.server.config.Auth.RegistrationEmailPattern = ".*"

	domains, _ := env.must(http.StatusOK, http.MethodGet, "/domains", ``)["data"].([]any)
	domain, _ := domains[0].(map[string]any)
	env.domain, _ = domain["uid"].(string)

	env.bob = env.newMember("bob@acme.com", models.MemberRoleUser)
	env.setPassword(env.bob)

	env.hobby = models.NewOrganization("hobby", "Hobby")
	require.NoError(t, env.server.dbService.CreateOrganization(t.Context(), env.hobby))

	owner := models.NewOrganizationMember(env.hobby.UID, env.bob.UID, models.MemberRoleOwner)
	owner.JoinedAt = &env.hobby.CreatedAt
	require.NoError(t, env.server.dbService.CreateOrganizationMember(t.Context(), owner))

	env.bobToken = env.signInWithPassword("bob@acme.com", "hobby")

	env.password = env.ownerToken
	env.ownerToken, _ = env.open("owner-1", "owner@acme.com")["accessToken"].(string)

	return env
}

func (e *managedEnv) setPassword(user *models.User) {
	e.t.Helper()

	hash, err := passwords.Hash(managedPassword)
	require.NoError(e.t, err)
	require.NoError(e.t, e.server.dbService.UpdateUser(e.t.Context(), user.UID, &models.UserUpdate{PasswordHash: &hash}))
}

func (e *managedEnv) logIn(identifier, password, org string) (int, map[string]any) {
	e.t.Helper()

	return e.request(http.MethodPost, authPath+"/login", "",
		map[string]string{"email": identifier, "password": password, "org": org})
}

func (e *managedEnv) signInWithPassword(identifier, org string) string {
	e.t.Helper()

	status, out := e.logIn(identifier, managedPassword, org)
	require.Equal(e.t, http.StatusOK, status, out)

	token, _ := out["accessToken"].(string)
	require.NotEmpty(e.t, token)

	return token
}

// hobbyToken creates an API token of bob on their own organization.
func (e *managedEnv) hobbyToken() string {
	e.t.Helper()

	status, out := e.request(http.MethodPost, "/api/v1/orgs/hobby/tokens", e.bobToken, map[string]string{"name": "ci"})
	require.Equal(e.t, http.StatusCreated, status, out)

	token, _ := out["token"].(string)
	require.NotEmpty(e.t, token)

	return token
}

func (e *managedEnv) manage(on bool) {
	e.t.Helper()

	body := `{"managed":false}`
	if on {
		body = `{"managed":true}`
	}

	out := e.must(http.StatusOK, http.MethodPatch, "/domains/"+e.domain, body)
	require.Equal(e.t, on, out["managedAt"] != nil, out)
}

// requireWayIn checks that a refusal says which connection to use instead.
func (e *managedEnv) requireWayIn(status int, out map[string]any) {
	e.t.Helper()
	require.Equal(e.t, http.StatusForbidden, status, out)
	require.Equal(e.t, "SSO_SIGN_IN_REQUIRED", out["code"], out)
	require.Equal(e.t, map[string]any{"name": "Acme SSO", "type": "org", "loginUrl": e.login}, out["provider"])
}

// managedEmails returns the data of the account-managed emails by recipient.
func (e *managedEnv) managedEmails() map[string][]map[string]any {
	e.t.Helper()

	jobs, err := e.server.dbService.ListJobs(e.t.Context(), nil, 1000)
	require.NoError(e.t, err)

	sent := map[string][]map[string]any{}

	for _, job := range jobs {
		raw, marshalErr := json.Marshal(job.Config)
		require.NoError(e.t, marshalErr)

		var config struct {
			To           []string       `json:"to"`
			Template     string         `json:"template"`
			TemplateData map[string]any `json:"templateData"`
		}

		require.NoError(e.t, json.Unmarshal(raw, &config))

		if config.Template == email.TemplateAccountManaged {
			sent[config.To[0]] = append(sent[config.To[0]], config.TemplateData)
		}
	}

	return sent
}

// Before the switch, the owner sees who it concerns.
func TestSSOManagedAccountsList(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newManagedEnv(t)
	ctx := t.Context()

	stranger := models.NewUser("carol@acme.com")
	r.NoError(env.server.dbService.CreateUser(ctx, stranger))

	root := env.newMember("root@acme.com", models.MemberRoleUser)
	r.NoError(env.server.dbService.UpdateUser(ctx, root.UID, &models.UserUpdate{SuperAdmin: new(true)}))

	agent := models.NewUser("agent@acme.com")
	agent.ServiceAccountType = new(models.ServiceAccountSCIM)
	r.NoError(env.server.dbService.CreateUser(ctx, agent))

	r.NoError(env.server.dbService.CreateUser(ctx, models.NewUser("eve@sub.acme.com")))

	out := env.must(http.StatusOK, http.MethodGet, "/domains/"+env.domain+"/accounts", ``)
	r.EqualValues(1, out["others"])
	r.EqualValues(0, out["ownersWithSsoFallback"])

	accounts, _ := out["data"].([]any)
	r.Len(accounts, 2)

	bob, _ := accounts[0].(map[string]any)
	r.Equal("bob@acme.com", bob["email"])
	r.NotContains(bob, "signedInAt")

	owner, _ := accounts[1].(map[string]any)
	r.Equal("owner@acme.com", owner["email"])
	r.NotEmpty(owner["signedInAt"])

	env.manage(true)
	r.ElementsMatch([]string{"bob@acme.com", "carol@acme.com"}, slices.Collect(maps.Keys(env.managedEmails())),
		"one email for each concerned account, none for whoever turned it on")
	r.Equal("owner@acme.com", env.managedEmails()["bob@acme.com"][0]["Contact"])

	events := env.audit(models.EventTypeOrgDomainManaged)
	r.Len(events, 1)
	r.Equal("acme.com", events[0].Payload["domain"])

	pending, _ := env.addDomain("acme.org")
	env.must(http.StatusConflict, http.MethodGet, "/domains/"+pending+"/accounts", ``)
}

func TestSSOManagingNeedsTheConnection(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newManagedEnv(t)
	path := "/domains/" + env.domain

	// Not from the session of a password, which would be the first one refused.
	status, out := env.call(http.MethodPatch, path, env.password, `{"managed":true}`)
	r.Equal(http.StatusConflict, status, out)
	r.Equal("SSO_REQUIRED_FOR_ACTOR", out["code"])

	pending, _ := env.addDomain("acme.org")
	r.Equal("CONFLICT",
		env.must(http.StatusConflict, http.MethodPatch, "/domains/"+pending, `{"managed":true}`)["code"])

	created := env.must(http.StatusCreated, http.MethodPost, "/tokens", `{"name":"terraform"}`)
	token, _ := created["token"].(string)
	status, out = env.call(http.MethodPatch, path, token, `{"managed":true}`)
	r.Equal(http.StatusForbidden, status, out)
	r.Equal("PAT_FORBIDDEN", out["code"])

	env.manage(true)
	r.Equal("DOMAIN_MANAGED", env.must(http.StatusConflict, http.MethodDelete, path, ``)["code"])
	r.Equal("DOMAIN_MANAGED", env.must(http.StatusConflict, http.MethodDelete, idpPath, ``)["code"])

	env.manage(false)
	r.Len(env.audit(models.EventTypeOrgDomainUnmanaged), 1)
	env.must(http.StatusNoContent, http.MethodDelete, idpPath, ``)

	// The connection took the sessions it opened with it.
	r.Equal("INVALID_TOKEN", env.must(http.StatusUnauthorized, http.MethodPatch, path, `{"managed":true}`)["code"])

	status, out = env.call(http.MethodPatch, path, env.password, `{"managed":true}`)
	r.Equal(http.StatusConflict, status, out)
	r.Equal("CONFLICT", out["code"])
}

// Every way of opening a session of the account says to use the connection.
func TestSSOManagedAccountSignsInWithTheConnection(t *testing.T) {
	t.Parallel()
	env := newManagedEnv(t)
	r := require.New(t)

	username := "bobby"
	r.NoError(env.server.dbService.UpdateUser(t.Context(), env.bob.UID, &models.UserUpdate{Username: &username}))

	invited := env.must(http.StatusCreated, http.MethodPost, "/invitations", `{"email":"dan@acme.com","role":"user"}`)
	invite, _ := invited["token"].(string)

	env.manage(true)

	for name, call := range map[string]func() (int, map[string]any){
		"password":               func() (int, map[string]any) { return env.logIn("bob@acme.com", managedPassword, "") },
		"password, other org":    func() (int, map[string]any) { return env.logIn("bob@acme.com", managedPassword, "hobby") },
		"password, username":     func() (int, map[string]any) { return env.logIn(username, managedPassword, "") },
		"wrong password":         func() (int, map[string]any) { return env.logIn("bob@acme.com", "wrong-password", "") },
		"address of nobody":      func() (int, map[string]any) { return env.logIn("nobody@acme.com", "wrong-password", "") },
		"owner without a factor": func() (int, map[string]any) { return env.logIn("owner@acme.com", managedPassword, "") },
		"sign-up": func() (int, map[string]any) {
			return env.request(http.MethodPost, authPath+"/register", "",
				map[string]string{"name": "Fay", "email": "fay@acme.com", "password": managedPassword})
		},
		"invitation": func() (int, map[string]any) {
			return env.request(http.MethodPost, authPath+"/accept-invite", "",
				map[string]string{"token": invite, "name": "Dan", "password": managedPassword})
		},
	} {
		status, out := call()
		require.Equal(t, http.StatusForbidden, status, "%s: %v", name, out)
		env.requireWayIn(status, out)
	}

	status, out := env.logIn(username, "wrong-password", "")
	r.Equal(http.StatusUnauthorized, status, "a username does not tell whose account it is: %v", out)

	status, out = env.request(http.MethodGet, authPath+"/invite/"+invite, "", nil)
	r.Equal(http.StatusOK, status)
	r.Equal(map[string]any{"name": "Acme SSO", "type": "org", "loginUrl": env.login}, out["provider"])

	session := env.open("bob-1", "bob@acme.com")
	r.Equal(env.bob.UID, userUID(session))

	user, _ := session["user"].(map[string]any)
	r.Equal(map[string]any{
		"domain": "acme.com", "organization": env.org.DisplayName(), "provider": "Acme SSO",
	}, user["managedBy"])
	r.NotContains(user, "ssoRequired")

	// The session opens the organization of their own too.
	token, _ := session["accessToken"].(string)
	status, out = env.request(http.MethodPost, authPath+"/switch-org", token, map[string]string{"org": "hobby"})
	r.Equal(http.StatusOK, status, out)
	token, _ = out["accessToken"].(string)
	status, _ = env.request(http.MethodGet, "/api/v1/orgs/hobby/checks", token, nil)
	r.Equal(http.StatusOK, status)

	// It does not stand for the provider that another organization requires.
	r.NoError(env.server.dbService.SetOrgParameter(
		t.Context(), env.hobby.UID, models.ParamKeyAuthRequiredSSOProviders, "saml", false))
	status, out = env.request(http.MethodGet, "/api/v1/orgs/hobby/checks", token, nil)
	r.Equal(http.StatusForbidden, status)
	r.Equal("SSO_REQUIRED", out["code"])
	r.NoError(env.server.dbService.SetOrgParameter(
		t.Context(), env.hobby.UID, models.ParamKeyAuthRequiredSSOProviders, "", false))

	// Everything is back once nobody manages the account.
	env.manage(false)
	env.signInWithPassword("bob@acme.com", "")
}

// The sessions that were already open are refused at once, on every
// organization. The API tokens are not.
func TestSSOManagedAccountOpenSessions(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newManagedEnv(t)

	apiToken := env.hobbyToken()

	_, login := env.logIn("bob@acme.com", managedPassword, "hobby")
	refresh, _ := login["refreshToken"].(string)

	env.manage(true)

	for _, call := range [][2]string{
		{http.MethodGet, "/api/v1/orgs/hobby/checks"},
		{http.MethodPost, "/api/v1/orgs/hobby/tokens"},
		{http.MethodPatch, authPath + "/me"},
		{http.MethodPost, authPath + "/change-password"},
		{http.MethodPost, authPath + "/switch-org"},
		{http.MethodGet, "/api/v1/orgs/" + env.org.Slug + "/checks"},
	} {
		status, out := env.request(call[0], call[1], env.bobToken, map[string]string{"name": "x"})
		r.Equal(http.StatusForbidden, status, "%v: %v", call, out)
		r.Equal("SSO_REQUIRED", out["code"], call)
	}

	// The dashboard can still tell why, and which provider to use.
	status, out := env.request(http.MethodGet, authPath+"/me", env.bobToken, nil)
	r.Equal(http.StatusOK, status, out)
	user, _ := out["user"].(map[string]any)
	r.Equal([]any{map[string]any{"name": "Acme SSO", "type": "org", "loginUrl": env.login}}, user["ssoRequired"])
	managedBy, _ := user["managedBy"].(map[string]any)
	r.Equal(true, managedBy["refused"])

	status, _ = env.request(http.MethodGet, "/api/v1/orgs/hobby/checks", apiToken, nil)
	r.Equal(http.StatusOK, status)

	// A renewed session is the same session.
	status, out = env.request(http.MethodPost, authPath+"/refresh", "", map[string]string{"refreshToken": refresh})
	if status == http.StatusOK {
		renewed, _ := out["accessToken"].(string)
		status, _ = env.request(http.MethodGet, "/api/v1/orgs/hobby/checks", renewed, nil)
	}

	r.Equal(http.StatusForbidden, status)

	status, _ = env.request(http.MethodPost, authPath+"/logout", env.bobToken, map[string]string{})
	r.Less(status, http.StatusBadRequest)
}

// The organization decides the address of a managed account, and whether it has
// an organization of its own.
func TestSSOManagedAccountDecidesLess(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newManagedEnv(t)

	dave := env.newMember("dave@acme.org", models.MemberRoleUser)
	env.setPassword(dave)
	daveToken := env.signInWithPassword("dave@acme.org", "")

	env.manage(true)

	token, _ := env.open("bob-1", "bob@acme.com")["accessToken"].(string)

	status, out := env.request(http.MethodPatch, authPath+"/me", token,
		map[string]string{"email": "bob@acme.org", "currentPassword": managedPassword})
	r.Equal(http.StatusForbidden, status, out)
	r.Equal("ACCOUNT_MANAGED", out["code"])

	status, out = env.request(http.MethodPatch, authPath+"/me", token, map[string]string{"name": "Robert"})
	r.Equal(http.StatusOK, status, out)

	status, out = env.request(http.MethodPost, "/api/v1/orgs", token, map[string]string{"name": "Side", "slug": "side"})
	r.Equal(http.StatusForbidden, status, out)
	r.Equal("ACCOUNT_MANAGED", out["code"])

	// Nobody takes an address of the domain by themselves.
	status, out = env.request(http.MethodPatch, authPath+"/me", daveToken,
		map[string]string{"email": "dave@acme.com", "currentPassword": managedPassword})
	r.Equal(http.StatusForbidden, status, out)
	r.Equal("ACCOUNT_MANAGED", out["code"])
}

// A password reset says how to sign in instead of sending a link.
func TestSSOManagedPasswordReset(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newManagedEnv(t)
	env.manage(true)

	for _, address := range []string{"bob@acme.com", "nobody@acme.com"} {
		status, _ := env.request(http.MethodPost, authPath+"/request-password-reset", "", map[string]string{"email": address})
		r.Equal(http.StatusOK, status, "the answer does not tell who has an account")
	}

	sent := env.managedEmails()
	r.NotContains(sent, "nobody@acme.com")
	r.Len(sent["bob@acme.com"], 2)
	r.True(slices.ContainsFunc(sent["bob@acme.com"], func(data map[string]any) bool { return data["Reset"] == true }))
	r.Equal(env.ts.URL+env.login, sent["bob@acme.com"][0]["SignInURL"])
}

// Provider down: an owner gets in with a password and an authenticator app, a
// member does not.
func TestSSOManagedOwnerFallback(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newManagedEnv(t)
	ctx := t.Context()

	secret := env.enrollTOTP(env.owner)
	env.setPassword(env.owner)
	env.enrollTOTP(env.bob)

	accounts := env.must(http.StatusOK, http.MethodGet, "/domains/"+env.domain+"/accounts", ``)
	r.EqualValues(1, accounts["ownersWithSsoFallback"])
	env.manage(true)

	status, out := env.logIn("owner@acme.com", managedPassword, env.org.Slug)
	r.Equal(http.StatusOK, status, out)
	r.Equal(true, out["requires2Fa"], out)

	code, err := totp.GenerateCode(secret, time.Now())
	r.NoError(err)

	temporary, _ := out["tempToken"].(string)
	status, out = env.request(http.MethodPost, authPath+"/2fa/verify", temporary, map[string]string{"code": code})
	r.Equal(http.StatusOK, status, out)

	env.ownerToken, _ = out["accessToken"].(string)
	env.must(http.StatusOK, http.MethodGet, "/checks", ``)

	status, out = env.logIn("bob@acme.com", managedPassword, "")
	env.requireWayIn(status, out)

	// They can hand the accounts back.
	env.manage(false)

	// Not once they are an owner no more.
	env.manage(true)

	member, err := env.server.dbService.GetMemberByUserAndOrg(ctx, env.owner.UID, env.org.UID)
	r.NoError(err)
	role := models.MemberRoleAdmin
	r.NoError(env.server.dbService.UpdateOrganizationMember(ctx, member.UID, models.OrganizationMemberUpdate{Role: &role}))

	status, out = env.call(http.MethodGet, "/checks", env.ownerToken, ``)
	r.Equal(http.StatusForbidden, status, out)
	r.Equal("SSO_REQUIRED", out["code"])
}

func (e *managedEnv) enrollTOTP(user *models.User) string {
	e.t.Helper()

	key, err := totp.Generate(totp.GenerateOpts{Issuer: "SolidPing", AccountName: user.Email})
	require.NoError(e.t, err)

	secret, on := key.Secret(), true
	require.NoError(e.t, e.server.dbService.UpdateUser(e.t.Context(), user.UID,
		&models.UserUpdate{TOTPSecret: &secret, TOTPEnabled: &on}))

	return secret
}

// The provider of a customer never decides about whoever runs the server.
func TestSSOManagedSuperAdminIsExempt(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newManagedEnv(t)

	r.NoError(env.server.dbService.UpdateUser(t.Context(), env.bob.UID, &models.UserUpdate{SuperAdmin: new(true)}))
	env.manage(true)

	token := env.signInWithPassword("bob@acme.com", "hobby")
	status, out := env.request(http.MethodGet, authPath+"/me", token, nil)
	r.Equal(http.StatusOK, status)
	user, _ := out["user"].(map[string]any)
	r.NotContains(user, "managedBy")
	r.NotContains(env.managedEmails(), "bob@acme.com")

	// They are the last way out, from any session.
	member, err := env.server.dbService.GetMemberByUserAndOrg(t.Context(), env.bob.UID, env.org.UID)
	r.NoError(err)
	r.NoError(env.server.dbService.UpdateOrganizationMember(t.Context(), member.UID,
		models.OrganizationMemberUpdate{Role: new(models.MemberRoleOwner)}))

	env.ownerToken = env.signInWithPassword("bob@acme.com", env.org.Slug)
	env.manage(false)
	r.Equal("SSO_REQUIRED_FOR_ACTOR",
		env.must(http.StatusConflict, http.MethodPatch, "/domains/"+env.domain, `{"managed":true}`)["code"])
}

// Another domain, a sub-domain included, is nobody's.
func TestSSOManagedOtherDomains(t *testing.T) {
	t.Parallel()
	env := newManagedEnv(t)
	env.manage(true)

	for _, address := range []string{"erin@sub.acme.com", "erin@acme.org"} {
		erin := env.newMember(address, models.MemberRoleUser)
		env.setPassword(erin)
		env.signInWithPassword(address, "")
	}
}

// Somebody SCIM removes loses the sessions of the provider on every organization,
// not the API tokens of the others, nor a session they opened in another way.
func TestSSOManagedAccountRemovedOverSCIM(t *testing.T) {
	t.Parallel()

	for _, managed := range []bool{true, false} {
		r := require.New(t)
		env := newManagedEnv(t)

		apiToken := env.hobbyToken()
		status, out := env.logIn("bob@acme.com", managedPassword, "hobby")
		r.Equal(http.StatusOK, status, out)
		own, _ := out["refreshToken"].(string)

		if managed {
			env.manage(true)
		}

		record := env.provision("bob@acme.com")
		session := env.open("bob-1", "bob@acme.com")
		token, _ := session["accessToken"].(string)
		status, out = env.request(http.MethodPost, authPath+"/switch-org", token, map[string]string{"org": "hobby"})
		r.Equal(http.StatusOK, status, out)
		refresh, _ := out["refreshToken"].(string)
		r.NotEmpty(refresh, out)

		env.mustSCIM(http.StatusNoContent, http.MethodDelete, "/Users/"+record, ``)

		status, out = env.request(http.MethodPost, authPath+"/refresh", "", map[string]string{"refreshToken": refresh})
		r.Equal(http.StatusUnauthorized, status, out)

		want := http.StatusOK
		if managed {
			want = http.StatusUnauthorized
		}

		status, out = env.request(http.MethodPost, authPath+"/refresh", "", map[string]string{"refreshToken": own})
		r.Equal(want, status, out)

		status, _ = env.request(http.MethodGet, "/api/v1/orgs/hobby/checks", apiToken, nil)
		r.Equal(http.StatusOK, status)
	}
}

// "Our provider asks for a second factor" answers the requirement of the
// organization, for the sessions of the connection.
func TestSSOProviderTwoFactor(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newManagedEnv(t)

	r.Equal(false, env.must(http.StatusOK, http.MethodGet, idpPath, ``)["providerTwoFactor"])
	env.enrollTOTP(env.owner)
	env.must(http.StatusOK, http.MethodPatch, idpPath, `{"providerTwoFactor":true}`)
	out := env.must(http.StatusOK, http.MethodPatch, "/settings", `{"requireTwoFactor":true}`)
	r.Equal(true, out["requireTwoFactor"], out)

	checks := "/api/v1/orgs/" + env.org.Slug + "/checks"
	token, _ := env.open("bob-1", "bob@acme.com")["accessToken"].(string)
	status, out := env.request(http.MethodGet, checks, token, nil)
	r.Equal(http.StatusOK, status, out)

	status, out = env.request(http.MethodGet, checks, env.signInWithPassword("bob@acme.com", env.org.Slug), nil)
	r.Equal(http.StatusForbidden, status, out)
	r.True(strings.HasPrefix(out["code"].(string), "TWO_FACTOR"), out) //nolint:forcetypeassert // a test

	env.must(http.StatusOK, http.MethodPatch, idpPath, `{"providerTwoFactor":false}`)
	status, out = env.request(http.MethodGet, checks, token, nil)
	r.Equal(http.StatusForbidden, status, out)
}

// An organization that requires its own provider does not let the password of an
// owner add the second factor that would get past it (spec 2026-12-31-03).
func TestSSORequiredConnectionProtectsTheSecondFactor(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newManagedEnv(t)

	const setup = authPath + "/2fa/setup"

	status, out := env.request(http.MethodPatch, "/api/v1/orgs/"+env.org.Slug+"/settings", env.ownerToken,
		map[string][]string{"requiredSsoProviders": {"org"}})
	r.Equal(http.StatusOK, status, out)

	status, out = env.request(http.MethodPost, setup, env.password, map[string]string{})
	r.Equal(http.StatusForbidden, status, out)
	r.Equal("SSO_REQUIRED", out["code"])
	r.Equal(env.org.Slug, out["orgSlug"])
	r.Contains(out["title"], "Acme SSO")

	status, out = env.request(http.MethodPost, setup, env.ownerToken, map[string]string{})
	r.Equal(http.StatusOK, status, out)
	r.NotEmpty(out["setupToken"])
}
