package auth_test

// Managed accounts (spec 2026-12-31-01): the ways in that need a provider or an
// authenticator. The others are in internal/app/sso_managed_api_test.go.

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/auth"
	"github.com/fclairamb/solidping/server/internal/handlers/base"
)

// managedWorld is a stepUpWorld whose "strict" org has a provider, and manages
// acme.com once manage is called.
type managedWorld struct {
	*stepUpWorld

	connection *models.SSOConnection
	domain     *models.OrgDomain
}

func newManagedWorld(t *testing.T) *managedWorld {
	t.Helper()

	w := &managedWorld{stepUpWorld: newStepUpWorld(t)}
	secret, now := "secret", time.Now()

	w.connection = models.NewSSOConnection(w.strict.UID, "Acme SSO")
	w.connection.Settings = &models.SSOSettings{Issuer: "https://id.acme.com", ClientID: "id"}
	w.connection.ClientSecret = &secret
	require.NoError(t, w.dbSvc.SaveSSOConnection(t.Context(), w.connection))

	w.domain = models.NewOrgDomain(w.strict.UID, "acme.com", "token")
	w.domain.VerifiedAt = &now
	require.NoError(t, w.dbSvc.SaveOrgDomain(t.Context(), w.domain))

	return w
}

func (w *managedWorld) manage() {
	w.t.Helper()

	now := time.Now()
	w.domain.ManagedAt = &now
	require.NoError(w.t, w.dbSvc.SaveOrgDomain(w.t.Context(), w.domain))
}

func (w *managedWorld) promote(user *models.User, org *models.Organization) {
	w.t.Helper()

	member, err := w.dbSvc.GetMemberByUserAndOrg(w.t.Context(), user.UID, org.UID)
	require.NoError(w.t, err)

	role := models.MemberRoleOwner
	require.NoError(w.t, w.dbSvc.UpdateOrganizationMember(
		w.t.Context(), member.UID, models.OrganizationMemberUpdate{Role: &role}))
}

func (w *managedWorld) passkeyLogin(
	user *models.User, device *softAuthenticator, org string,
) (*auth.LoginResponse, error) {
	w.t.Helper()

	begin, err := w.pk.BeginLogin(w.t.Context(), user.Email)
	require.NoError(w.t, err)

	return w.pk.FinishLogin(w.t.Context(), begin.Session,
		device.assert(w.t, begin.Options.Response.Challenge.String(), []byte(user.UID)), org, auth.Context{})
}

// TestManagedAccountOtherMethods: the button of another provider and a passkey
// are refused on every organization, the server-wide provider included.
func TestManagedAccountOtherMethods(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	w := newManagedWorld(t)
	user, device := w.member("bob@acme.com", true)

	before, err := w.passkeyLogin(user, device, w.relaxed.Slug)
	r.NoError(err)

	w.manage()

	var refused *auth.ManagedError

	for _, method := range []string{
		"google", "github", "gitlab", "microsoft", "discord", "slack", "telegram", "oidc", "saml", "ldap",
	} {
		for _, org := range []*models.Organization{w.strict, w.relaxed, nil} {
			_, err = w.svc.CompleteOrgLogin(t.Context(), org, user, auth.WithLoginMethod(method))
			r.ErrorAs(err, &refused, method)
			r.Equal("/api/v1/auth/sso/"+w.connection.UID+"/login", refused.Provider.LoginURL)
		}
	}

	_, err = w.passkeyLogin(user, device, w.relaxed.Slug)
	r.ErrorAs(err, &refused)
	r.NotContains(refused.Message(), w.strict.Name, "anybody can ask with an address of the domain")

	status, code := w.checks(w.relaxed.Slug, before.AccessToken)
	r.Equal(http.StatusForbidden, status, "the session that a passkey had opened")
	r.Equal(ssoRequiredCode, code)

	// The connection of another organization is not the one that decides.
	other := models.NewSSOConnection(w.relaxed.UID, "Other")
	_, err = w.svc.CompleteOrgLogin(t.Context(), w.relaxed, user, auth.WithConnection(other))
	r.ErrorAs(err, &refused)

	login, err := w.svc.CompleteOrgLogin(t.Context(), w.relaxed, user, auth.WithConnection(w.connection))
	r.NoError(err)
	status, _ = w.checks(w.relaxed.Slug, login.AccessToken)
	r.Equal(http.StatusOK, status)
}

// TestManagedAccountOwnerPasskey: provider down, a passkey opens the account of
// an owner of the organization that manages the domain, not of another one.
func TestManagedAccountOwnerPasskey(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	w := newManagedWorld(t)
	owner, ownerDevice := w.member("owner@acme.com", true)
	stranger, strangerDevice := w.member("carol@acme.com", true)
	w.promote(owner, w.strict)
	w.promote(stranger, w.relaxed)
	w.manage()

	login, err := w.passkeyLogin(owner, ownerDevice, w.strict.Slug)
	r.NoError(err)
	status, _ := w.checks(w.strict.Slug, login.AccessToken)
	r.Equal(http.StatusOK, status)

	var refused *auth.ManagedError

	_, err = w.passkeyLogin(stranger, strangerDevice, w.relaxed.Slug)
	r.ErrorAs(err, &refused)
}

// TestManagedAccountStepUp: a passkey confirms a session of the connection on an
// organization that asks for two factors, and the session stays the connection's.
func TestManagedAccountStepUp(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	w := newManagedWorld(t)
	user, device := w.member("bob@acme.com", true)
	w.manage()

	login, err := w.svc.CompleteOrgLogin(t.Context(), w.strict, user, auth.WithConnection(w.connection))
	r.NoError(err)
	status, code := w.checks(w.strict.Slug, login.AccessToken)
	r.Equal(http.StatusForbidden, status)
	r.Equal(stepUpCode, code)

	begin := w.stepUpBegin(login.AccessToken)
	rec := w.stepUpFinish(login.AccessToken, begin.Session,
		device.assert(t, begin.Options.Response.Challenge.String(), []byte(user.UID)))
	r.Equal(http.StatusOK, rec.Code, rec.Body.String())

	var session auth.LoginResponse
	r.NoError(json.Unmarshal(rec.Body.Bytes(), &session))

	status, code = w.checks(w.strict.Slug, session.AccessToken)
	r.Equal(http.StatusOK, status, code)

	refreshed, err := w.svc.Refresh(t.Context(), session.RefreshToken)
	r.NoError(err)
	status, code = w.checks(w.strict.Slug, refreshed.AccessToken)
	r.Equal(http.StatusOK, status, code)
}

// TestManagedAccountSkipsPasswordRotation: the password of a managed account
// opens nothing, so the session of its provider does not have to change it.
func TestManagedAccountSkipsPasswordRotation(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	w := newManagedWorld(t)
	user, _ := w.member("bob@acme.com", false)
	r.NoError(w.dbSvc.UpdateUser(t.Context(), user.UID, &models.UserUpdate{MustChangePassword: new(true)}))
	user.MustChangePassword = true
	w.manage()

	login, err := w.svc.CompleteOrgLogin(t.Context(), w.relaxed, user, auth.WithConnection(w.connection))
	r.NoError(err)
	status, code := w.checks(w.relaxed.Slug, login.AccessToken)
	r.Equal(http.StatusOK, status, code)
}

// TestRequiringTheConnectionWithAWayIn: whoever keeps a way in can require the
// connection from a session that it did not open, which a super admin has to: the
// connection never signs one in.
func TestRequiringTheConnectionWithAWayIn(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		role       models.MemberRole
		superAdmin bool
		method     string
		mfa        bool
		allowed    bool
	}{
		"owner, passkey":             {models.MemberRoleOwner, false, "passkey", true, true},
		"owner, password and code":   {models.MemberRoleOwner, false, "password", true, true},
		"owner, password alone":      {models.MemberRoleOwner, false, "password", false, false},
		"admin, passkey":             {models.MemberRoleAdmin, false, "passkey", true, false},
		"super admin, passkey":       {models.MemberRoleUser, true, "passkey", true, true},
		"super admin, password only": {models.MemberRoleUser, true, "password", false, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := require.New(t)
			w := newManagedWorld(t)
			user, _ := w.member("alice@acme.com", false)
			r.NoError(w.dbSvc.UpdateUser(t.Context(), user.UID, &models.UserUpdate{SuperAdmin: &test.superAdmin}))

			member, err := w.dbSvc.GetMemberByUserAndOrg(t.Context(), user.UID, w.strict.UID)
			r.NoError(err)
			r.NoError(w.dbSvc.UpdateOrganizationMember(
				t.Context(), member.UID, models.OrganizationMemberUpdate{Role: &test.role}))

			ctx := context.WithValue(t.Context(), base.ContextKeyClaims,
				&auth.Claims{UserUID: user.UID, SignInMethod: test.method, MFA: test.mfa})
			required := []string{"org"}
			settings, err := w.svc.UpdateOrgSettings(ctx, w.strict.Slug,
				auth.UpdateOrgSettingsRequest{RequiredSSOProviders: &required})

			if !test.allowed {
				r.ErrorIs(err, auth.ErrSSORequiredForActor)

				return
			}

			r.NoError(err)
			r.Equal(required, settings.RequiredSSOProviders)
		})
	}
}
