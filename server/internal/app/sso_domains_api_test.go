package app

import (
	"context"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/idp"
)

// Verified mail domains (spec 2026-12-31-01) through the real routes.

// ssoEnv is an organization with an owner, and a DNS that the test writes.
type ssoEnv struct {
	*scimEnv

	// cookies are the ones of the browser of the test. Only browse and
	// startTest send them: request is a client of the API.
	cookies http.CookieJar

	mutex sync.Mutex
	zone  map[string][]string
}

func newCookies(t *testing.T) http.CookieJar {
	t.Helper()

	jar, err := cookiejar.New(nil)
	require.NoError(t, err)

	return jar
}

func newSSOEnv(t *testing.T, configure ...func(*config.Config)) *ssoEnv {
	t.Helper()

	env := &ssoEnv{scimEnv: newSCIMEnv(t, configure...), cookies: newCookies(t), zone: map[string][]string{}}
	env.server.sso.Resolver = &idp.Resolver{
		LookupNS: func(context.Context, string) ([]string, error) { return []string{"ns1.acme.com"}, nil },
		AskServer: func(_ context.Context, _, name string) ([]string, error) {
			env.mutex.Lock()
			defer env.mutex.Unlock()

			return env.zone[name], nil
		},
	}

	return env
}

// publish writes the TXT values of a domain.
func (e *ssoEnv) publish(domain string, values ...string) {
	e.mutex.Lock()
	defer e.mutex.Unlock()

	e.zone[idp.RecordName(domain)] = values
}

func (e *ssoEnv) must(want int, method, path, body string) map[string]any {
	e.t.Helper()

	status, out := e.call(method, path, e.ownerToken, body)
	require.Equalf(e.t, want, status, "%s %s: %v", method, path, out)

	return out
}

// addDomain adds a domain, and returns its uid and the value to publish.
func (e *ssoEnv) addDomain(name string) (string, string) {
	e.t.Helper()

	out := e.must(http.StatusCreated, http.MethodPost, "/domains", `{"domain":"`+name+`"}`)
	record, _ := out["record"].(map[string]any)
	value, _ := record["value"].(string)
	uid, _ := out["uid"].(string)

	return uid, value
}

func TestSSODomainVerification(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newSSOEnv(t)

	out := env.must(http.StatusCreated, http.MethodPost, "/domains", `{"domain":" @ACME.com "}`)
	r.Equal("acme.com", out["domain"])
	r.Equal("pending", out["status"])

	record, _ := out["record"].(map[string]any)
	r.Equal("TXT", record["type"])
	r.Equal("_solidping-challenge.acme.com", record["name"])
	r.Equal("_solidping-challenge", record["host"])

	uid, _ := out["uid"].(string)
	value, _ := record["value"].(string)
	r.True(strings.HasPrefix(value, "solidping-domain-verification="))

	out = env.must(http.StatusOK, http.MethodPost, "/domains/"+uid+"/check", ``)
	r.Equal("pending", out["status"])
	r.Equal("missing", out["lastCheckResult"])

	env.publish("acme.com", "something else")
	out = env.must(http.StatusOK, http.MethodPost, "/domains/"+uid+"/check", ``)
	r.Equal("pending", out["status"])
	r.Equal([]any{"something else"}, out["foundValues"])

	env.publish("acme.com", "something else", value)
	out = env.must(http.StatusOK, http.MethodPost, "/domains/"+uid+"/check", ``)
	r.Equal("verified", out["status"])
	r.NotEmpty(out["verifiedAt"])
	r.Len(env.audit(models.EventTypeOrgDomainVerified), 1)

	// A manual check never takes a verified domain away.
	env.publish("acme.com")
	out = env.must(http.StatusOK, http.MethodPost, "/domains/"+uid+"/check", ``)
	r.Equal("failing", out["status"])
	r.NotEmpty(out["lostAt"])

	list, _ := env.must(http.StatusOK, http.MethodGet, "/domains", ``)["data"].([]any)
	r.Len(list, 1)

	env.must(http.StatusNoContent, http.MethodDelete, "/domains/"+uid, ``)
	env.must(http.StatusNotFound, http.MethodGet, "/domains/"+uid, ``)
	r.Len(env.audit(models.EventTypeOrgDomainRemoved), 1)
}

func TestSSODomainRefusals(t *testing.T) {
	t.Parallel()
	env := newSSOEnv(t)
	env.addDomain("acme.com")

	for name, test := range map[string]struct {
		domain string
		status int
	}{
		"a free mail provider": {domain: "gmail.com", status: http.StatusUnprocessableEntity},
		"a public suffix":      {domain: "co.uk", status: http.StatusUnprocessableEntity},
		"a shared host":        {domain: "github.io", status: http.StatusUnprocessableEntity},
		"an address":           {domain: "10.0.0.1", status: http.StatusUnprocessableEntity},
		"nothing":              {domain: "", status: http.StatusUnprocessableEntity},
		"the same one":         {domain: "acme.com", status: http.StatusConflict},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			status, out := env.call(http.MethodPost, "/domains", env.ownerToken, `{"domain":"`+test.domain+`"}`)
			require.Equal(t, test.status, status, out)
		})
	}

	t.Run("a member who is not an owner", func(t *testing.T) {
		t.Parallel()

		for _, token := range []string{env.viewerToken, env.userToken, env.token} {
			status, _ := env.call(http.MethodGet, "/domains", token, ``)
			require.Contains(t, []int{http.StatusForbidden, http.StatusUnauthorized}, status)
		}
	})
}

// TestSSODomainHeldByAnotherOrganization: a domain follows whoever controls
// the zone, and never leaves an organization whose value is still published.
func TestSSODomainHeldByAnotherOrganization(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	ctx := t.Context()
	env := newSSOEnv(t)

	other := models.NewOrganization("acme-old", "Acme (old)")
	r.NoError(env.server.dbService.CreateOrganization(ctx, other))

	theirs := models.NewOrgDomain(other.UID, "acme.com", "solidping-domain-verification=theirs")
	theirs.VerifiedAt = &theirs.CreatedAt
	r.NoError(env.server.dbService.SaveOrgDomain(ctx, theirs))

	uid, value := env.addDomain("acme.com")
	env.publish("acme.com", theirs.Token, value)

	status, out := env.call(http.MethodPost, "/domains/"+uid+"/check", env.ownerToken, ``)
	r.Equal(http.StatusConflict, status, out)
	r.Equal("DOMAIN_HELD", out["code"])

	env.publish("acme.com", value)
	r.Equal("verified", env.must(http.StatusOK, http.MethodPost, "/domains/"+uid+"/check", ``)["status"])

	left, err := env.server.dbService.GetOrgDomain(ctx, other.UID, theirs.UID)
	r.NoError(err)
	r.Nil(left.VerifiedAt)
}
