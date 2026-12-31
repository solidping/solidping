package app

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/utils/passwords"
)

// SCIM and the verified domains (spec 2026-12-31-01): on the hosted service, the
// identity provider of an organization only decides for the domains it proved.

// newHostedSCIMEnv is an organization of the hosted service that proved acme.com
// and connected its identity provider.
func newHostedSCIMEnv(t *testing.T) *ssoEnv {
	t.Helper()

	env := newSSOEnv(t)
	env.server.config.Deployment.Mode = config.DeploymentModeSaaS
	env.verifyDomain("acme.com")

	return env
}

// newAccount creates an account that is a member of nothing.
func (e *ssoEnv) newAccount(email string, verified bool) *models.User {
	e.t.Helper()

	user := models.NewUser(email)
	if verified {
		now := time.Now()
		user.EmailVerifiedAt = &now
	}

	hash, err := passwords.Hash(managedPassword)
	require.NoError(e.t, err)

	user.PasswordHash = &hash
	require.NoError(e.t, e.server.dbService.CreateUser(e.t.Context(), user))

	return user
}

// refuse checks that the identity provider cannot give access to an address, and
// returns the reason it gets.
func (e *ssoEnv) refuse(want int, email string) string {
	e.t.Helper()

	out := e.mustSCIM(want, http.MethodPost, "/Users", `{"userName":"`+email+`"}`)
	detail, _ := out["detail"].(string)

	return detail
}

// loseDomain removes the only domain of the organization.
func (e *ssoEnv) loseDomain() {
	e.t.Helper()

	domains, _ := e.must(http.StatusOK, http.MethodGet, "/domains", ``)["data"].([]any)
	require.Len(e.t, domains, 1)

	domain, _ := domains[0].(map[string]any)
	uid, _ := domain["uid"].(string)
	e.must(http.StatusNoContent, http.MethodDelete, "/domains/"+uid, ``)
}

func TestSCIMOnTheHostedServiceNeedsADomain(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newSSOEnv(t)
	env.server.config.Deployment.Mode = config.DeploymentModeSaaS

	refused := func() {
		out := env.must(http.StatusForbidden, http.MethodPost, "/scim/tokens", `{"name":"Okta"}`)
		r.Equal("SCIM_UNAVAILABLE", out["code"])
		r.Equal(false, env.must(http.StatusOK, http.MethodGet, "/scim", ``)["available"])
	}

	refused()

	// Asked for, not proved yet.
	uid, value := env.addDomain("acme.com")
	refused()

	env.publish("acme.com", value)
	env.must(http.StatusOK, http.MethodPost, "/domains/"+uid+"/check", ``)
	r.Equal(true, env.must(http.StatusOK, http.MethodGet, "/scim", ``)["available"])
	env.must(http.StatusCreated, http.MethodPost, "/scim/tokens", `{"name":"Okta"}`)
}

// On the hosted service, an address outside the verified domains is only
// managed once its holder joined.
func TestSCIMOnTheHostedServiceKeepsToTheDomains(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newHostedSCIMEnv(t)
	ctx := t.Context()

	env.provision("alice@acme.com")
	env.requireRole("alice@acme.com", models.MemberRoleUser)

	// Neither created nor linked, with the same answer: it says nothing about who
	// has an account.
	env.newAccount("carol@studio.example", true)
	known, unknown := env.refuse(http.StatusForbidden, "carol@studio.example"),
		env.refuse(http.StatusForbidden, "nobody@studio.example")
	r.Contains(known, "outside the verified domains")
	r.Equal(strings.ReplaceAll(known, "carol", "nobody"), unknown)
	r.Nil(env.member("carol@studio.example"))

	_, err := env.server.dbService.GetUserByEmail(ctx, "nobody@studio.example")
	r.Error(err)

	// A subdomain is another domain.
	env.refuse(http.StatusForbidden, "eve@paris.acme.com")

	// Dana accepted an invitation. The provider can manage them, and let them
	// back in after it removed them, which an invitation cannot do.
	env.newMember("dana@studio.example", models.MemberRoleViewer)
	dana := env.provision("dana@studio.example")
	env.requireRole("dana@studio.example", models.MemberRoleViewer)

	env.mustSCIM(http.StatusOK, http.MethodPatch, "/Users/"+dana, oktaDeactivate)
	r.Nil(env.member("dana@studio.example"))
	env.mustSCIM(http.StatusOK, http.MethodPatch, "/Users/"+dana, activate)
	r.NotNil(env.member("dana@studio.example"))

	env.mustSCIM(http.StatusNoContent, http.MethodDelete, "/Users/"+dana, ``)
	r.Nil(env.member("dana@studio.example"))
	env.provision("dana@studio.example")
	r.NotNil(env.member("dana@studio.example"))
}

// Without its domain, the provider can still take access away, never give it.
func TestSCIMOnTheHostedServiceAfterTheDomainIsLost(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newHostedSCIMEnv(t)

	alice := env.provision("alice@acme.com")
	env.loseDomain()

	status := env.must(http.StatusOK, http.MethodGet, "/scim", ``)
	r.Equal(false, status["available"])
	r.Equal(true, status["enabled"])
	env.must(http.StatusForbidden, http.MethodPost, "/scim/tokens", `{"name":"Okta 2"}`)

	env.refuse(http.StatusForbidden, "bob@acme.com")
	env.mustSCIM(http.StatusOK, http.MethodGet, "/Users", ``)
	env.mustSCIM(http.StatusNoContent, http.MethodDelete, "/Users/"+alice, ``)
	r.Nil(env.member("alice@acme.com"))
}

// On a domain the organization proved, an account that never verified its
// address loses every way in, then is linked, as at sign-in. Elsewhere, and for
// a super admin, it is refused.
func TestSCIMTakesOverUnverifiedAccountsOfTheDomain(t *testing.T) {
	t.Parallel()

	for _, mode := range []string{config.DeploymentModeSaaS, config.DeploymentModeSelfHosted} {
		r := require.New(t)
		env := newSSOEnv(t)
		env.server.config.Deployment.Mode = mode
		env.verifyDomain("acme.com")
		ctx := t.Context()

		squatter := env.newAccount("alice@acme.com", false)
		session := models.NewUserToken(squatter.UID, nil, "squatter-session", models.TokenTypeRefresh)
		r.NoError(env.server.dbService.CreateUserToken(ctx, session))

		env.provision("alice@acme.com")
		env.requireRole("alice@acme.com", models.MemberRoleUser)

		alice, err := env.server.dbService.GetUserByEmail(ctx, "alice@acme.com")
		r.NoError(err)
		r.Equal(squatter.UID, alice.UID)
		r.NotNil(alice.EmailVerifiedAt)
		r.Nil(alice.PasswordHash)

		tokens, err := env.server.dbService.ListUserTokens(ctx, alice.UID)
		r.NoError(err)
		r.Empty(tokens)

		root := env.newAccount("root@acme.com", false)
		r.NoError(env.server.dbService.UpdateUser(ctx, root.UID, &models.UserUpdate{SuperAdmin: new(true)}))
		r.Contains(env.refuse(http.StatusConflict, "root@acme.com"), "has not verified")

		root, err = env.server.dbService.GetUser(ctx, root.UID)
		r.NoError(err)
		r.NotNil(root.PasswordHash)

		// A self-hosted server trusts the provider for the other domains, not for
		// an address that nobody proved.
		env.newAccount("carol@studio.example", false)

		want := http.StatusConflict
		if mode == config.DeploymentModeSaaS {
			want = http.StatusForbidden
		}

		env.refuse(want, "carol@studio.example")
	}
}

// On a self-hosted server, the accounts of a domain that another organization
// manages are created by its provider only.
func TestSCIMCreatesNobodyOnADomainManagedElsewhere(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newSSOEnv(t)
	ctx := t.Context()

	other := models.NewOrganization("studio", "Studio")
	r.NoError(env.server.dbService.CreateOrganization(ctx, other))

	now := time.Now()
	domain := models.NewOrgDomain(other.UID, "studio.example", "token")
	domain.VerifiedAt, domain.ManagedAt = &now, &now
	r.NoError(env.server.dbService.SaveOrgDomain(ctx, domain))

	r.Contains(env.refuse(http.StatusForbidden, "carol@studio.example"), "studio.example")

	_, err := env.server.dbService.GetUserByEmail(ctx, "carol@studio.example")
	r.Error(err)

	// An account that exists joins like anybody an organization invites.
	env.newAccount("dana@studio.example", true)
	env.provision("dana@studio.example")
	r.NotNil(env.member("dana@studio.example"))
}
