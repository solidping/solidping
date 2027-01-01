package auth

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/base"
	"github.com/fclairamb/solidping/server/internal/idp"
)

// oidcWorld is the OIDC service wired to the fake IdP, with one organization.
// It is shared by the subtests of a test: every sign-in uses its own subject
// and address, so they do not see each other's accounts.
type oidcWorld struct {
	svc   *OIDCOAuthService
	ctx   context.Context //nolint:containedctx // test fixture
	idp   *fakeOIDCIdP
	org   *models.Organization
	fault *queryFault
	seq   int
}

func newOIDCWorld(t *testing.T) *oidcWorld {
	t.Helper()

	provider := newFakeOIDCIdP(t)
	svc, ctx := setupOIDCTestService(t, provider, nil)

	return &oidcWorld{
		svc: svc, ctx: ctx, idp: provider, org: setupOIDCTestOrg(ctx, t, svc), fault: installQueryFault(svc.db),
	}
}

// identity makes the IdP answer the next sign-ins with a fresh identity,
// adjusted by mutate, and returns its address.
func (w *oidcWorld) identity(t *testing.T, mutate func(jwt.MapClaims)) string {
	t.Helper()

	w.seq++
	email := fmt.Sprintf("member%d@acme.com", w.seq)

	w.idp.nextIDToken = w.idp.issueIDToken(t, func(claims jwt.MapClaims) {
		claims["sub"] = fmt.Sprintf("oidc-sub-%d", w.seq)
		claims[keyEmail] = email

		if mutate != nil {
			mutate(claims)
		}
	})

	return email
}

func (w *oidcWorld) callback() error {
	_, err := finishOIDC(w.ctx, w.svc, w.org)

	return err
}

func (w *oidcWorld) account(email string) *models.User {
	user, err := w.svc.db.GetUserByEmail(w.ctx, email)
	if err != nil {
		return nil
	}

	return user
}

// TestOIDCCallbackRefusals: what the IdP answers decides whether an account
// may be created.
func TestOIDCCallbackRefusals(t *testing.T) {
	t.Parallel()

	w := newOIDCWorld(t)

	// Token response without an ID token.
	{
		w.idp.nextIDToken = ""

		require.ErrorIs(t, w.callback(), ErrOIDCTokenInvalid)
	}

	// ID token without an email.
	{
		email := w.identity(t, func(claims jwt.MapClaims) { delete(claims, keyEmail) })

		require.ErrorIs(t, w.callback(), ErrEmailNotVerified)
		require.Nil(t, w.account(email))
	}

	// ID token without a name: the address is the name.
	{
		email := w.identity(t, func(claims jwt.MapClaims) { delete(claims, keyName) })

		require.NoError(t, w.callback())
		require.Equal(t, email, w.account(email).Name)
	}

	// Token endpoint down after discovery.
	{
		email := w.identity(t, nil)
		w.idp.tokenDown.Store(true)
		err := w.callback()
		w.idp.tokenDown.Store(false)

		require.ErrorIs(t, err, ErrOIDCTokenExchange)
		require.Nil(t, w.account(email))
	}
}

// TestOIDCCallbackWhenTheStoreFails mirrors
// TestProviderCallbackWhenTheStoreFails for the OIDC provider.
func TestOIDCCallbackWhenTheStoreFails(t *testing.T) { //nolint:tparallel // subtests share one IdP
	t.Parallel()

	w := newOIDCWorld(t)

	steps := []struct {
		name    string
		fault   sqlFault
		wantMsg string
	}{
		{"reading the organization", failingSQL(`FROM "organizations"`), "organization not found"},
		{"looking the link up", failingSQL(`FROM "sso_identities"`), "failed to get the identity"},
		{"looking the account up by email", failingSQL(`FROM "users"`), "failed to get user by email"},
		{"creating the account", failingSQL(`INSERT INTO "users"`), "failed to create user"},
		{"creating the link", failingSQL(`INSERT INTO "sso_identities"`), "failed to create the identity"},
	}
	for _, st := range steps { //nolint:paralleltest // subtests share one fixture and run in order
		t.Run(st.name, func(t *testing.T) {
			email := w.identity(t, nil)

			var err error

			w.fault.during(t, st.fault, func() { err = w.callback() })
			require.ErrorIs(t, err, context.Canceled)
			require.ErrorContains(t, err, st.wantMsg)

			require.NoError(t, w.callback(), "the sign-in works once the store is back")
			require.NotNil(t, w.account(email))
		})
	}

	// Reading the account behind an existing link.
	{
		w.identity(t, nil)
		require.NoError(t, w.callback())

		var err error

		w.fault.during(t, failingSQL(`FROM "users"`), func() { err = w.callback() })
		require.ErrorIs(t, err, context.Canceled)
		require.ErrorContains(t, err, "failed to get user behind the identity")
	}
}

func TestOIDCState(t *testing.T) { //nolint:tparallel // subtests share one IdP
	t.Parallel()

	w := newOIDCWorld(t)

	var held string

	runOAuthStateRefusals(t, oauthStateStore{
		"oidc", oidcOAuthStatePrefix, w.svc.db,
		func() (string, error) {
			flow := idp.NewFlow()

			binding, err := w.svc.storeOAuthState(w.ctx, flow, "/d", w.org.Slug)
			if err == nil {
				held = bindingValue(w.ctx, binding)
			}

			return flow.State, err
		},
		func(nonce string) (*OAuthState, error) { return w.svc.ValidateOAuthState(w.ctx, nonce, held) },
	})
}

// TestOIDCLoginRoute covers the answers of GET /auth/oidc/login that are not
// a redirect to the IdP.
func TestOIDCLoginRoute(t *testing.T) {
	t.Parallel()

	w := newOIDCWorld(t)
	handler := NewOIDCOAuthHandler(w.svc, w.svc.cfg)
	target := "http://localhost:4000/api/v1/auth/oidc/login?org=" + w.org.Slug

	// Unknown organization.
	{
		_, code, _ := errorRedirect(t, serveRoute(t, handler.Login,
			"http://localhost:4000/api/v1/auth/oidc/login?org=no-such-org"))
		require.Equal(t, string(base.ErrorCodeOrganizationNotFound), code)
	}

	// State cannot be stored.
	{
		var rec *httptest.ResponseRecorder

		w.fault.during(t, failingSQL(`"state_entries"`), func() { rec = serveRoute(t, handler.Login, target) })
		require.Equal(t, http.StatusInternalServerError, rec.Code)
		require.Empty(t, rec.Header().Get("Location"))
	}

	// Control: redirects to the IdP.
	{
		rec := serveRoute(t, handler.Login, target)
		require.Equal(t, http.StatusFound, rec.Code, rec.Body.String())
		require.Contains(t, rec.Header().Get("Location"), w.idp.server.URL+"/authorize")
	}

	// Callback denied at the IdP.
	{
		_, code, _ := errorRedirect(t, serveRoute(t, handler.Callback, "/api/v1/auth/oidc/callback?error=access_denied"))
		require.Equal(t, "access_denied", code)
	}

	// Callback without its parameters.
	{
		_, code, _ := errorRedirect(t, serveRoute(t, handler.Callback, "/api/v1/auth/oidc/callback?state=abc"))
		require.Equal(t, "INVALID_REQUEST", code)
	}

	// The two cases below change the configuration, so they run last.
	// Issuer that does not answer discovery.
	{
		w.svc.cfg.OIDC.IssuerURL = w.idp.server.URL + "/no-such-issuer"

		rec := serveRoute(t, handler.Login, target)
		require.Equal(t, http.StatusInternalServerError, rec.Code)
		require.Equal(t, string(base.ErrorCodeInternalError), errorBody(t, rec)["code"])
	}

	// Provider switched off.
	{
		w.svc.cfg.OIDC.Enabled = false

		rec := serveRoute(t, handler.Login, target)
		require.Equal(t, http.StatusNotFound, rec.Code)
		require.Equal(t, string(base.ErrorCodeNotFound), errorBody(t, rec)["code"])

		require.ErrorIs(t, w.callback(), ErrOIDCNotConfigured)
	}
}
