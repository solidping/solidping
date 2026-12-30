package auth_test

// Enforced single sign-on (spec 2026-12-30-02), through the real RequireAuth
// middleware and the real settings and token handlers.

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/authhandoff"
	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/auth"
	"github.com/fclairamb/solidping/server/internal/handlers/base"
	"github.com/fclairamb/solidping/server/internal/middleware"
)

const (
	ssoRequiredCode      = "SSO_REQUIRED"
	ssoRequiredActorCode = "SSO_REQUIRED_FOR_ACTOR"
	ssoRequiredTokenCode = "SSO_REQUIRED_FOR_TOKEN"
)

// ssoWorld is a stepUpWorld whose "relaxed" org has an owner, and whose server
// has OIDC and LDAP configured, but not SAML.
type ssoWorld struct {
	*stepUpWorld
	owner *models.User
}

func newSSOWorld(t *testing.T) *ssoWorld {
	t.Helper()

	w := &ssoWorld{stepUpWorld: newStepUpWorld(t)}
	// A configured provider makes the local login switch effective.
	w.cfg.Auth.LocalLoginEnabled = true
	w.cfg.OIDC = config.OIDCOAuthConfig{
		Enabled: true, DisplayName: "Acme ID", IssuerURL: "https://id.acme.com", ClientID: "id", ClientSecret: "secret",
	}
	w.cfg.LDAP = config.LDAPConfig{Enabled: true, ServerURL: "ldap://ldap.acme.com", BaseDN: "dc=acme,dc=com"}

	mw := middleware.NewAuthMiddleware(w.svc, w.dbSvc, w.cfg)
	handler := auth.NewHandler(w.svc, w.cfg)
	group := w.router.NewGroup("/api/v1").Use(mw.RequireAuth)
	group.GET("/orgs/:org/settings", handler.GetOrgSettings)
	group.PATCH("/orgs/:org/settings", handler.UpdateOrgSettings)
	group.POST("/orgs/:org/tokens", handler.CreateToken)

	w.owner = w.user("owner@acme.com", models.MemberRoleOwner)

	return w
}

// user seeds a member of the relaxed org with a password.
func (w *ssoWorld) user(email string, role models.MemberRole) *models.User {
	w.t.Helper()

	user, _ := w.member(email, false)
	member, err := w.dbSvc.GetMemberByUserAndOrg(w.t.Context(), user.UID, w.relaxed.UID)
	require.NoError(w.t, err)
	require.NoError(w.t, w.dbSvc.UpdateOrganizationMember(w.t.Context(), member.UID,
		models.OrganizationMemberUpdate{Role: &role}))

	return user
}

// ssoLogin is a completed federated sign-in with method.
func (w *ssoWorld) ssoLogin(user *models.User, method string) *auth.ProviderLoginResult {
	w.t.Helper()

	result, err := w.svc.CompleteOrgLogin(w.t.Context(), w.relaxed, user, auth.WithLoginMethod(method))
	require.NoError(w.t, err)
	require.NotEmpty(w.t, result.AccessToken)

	return result
}

func (w *ssoWorld) requireProviders(value string) {
	w.t.Helper()
	require.NoError(w.t, w.dbSvc.SetOrgParameter(
		w.t.Context(), w.relaxed.UID, models.ParamKeyAuthRequiredSSOProviders, value, false))
}

// patch is PATCH /orgs/relaxed/settings with the required providers.
func (w *ssoWorld) patch(bearer string, providers ...string) (int, string, *auth.OrgSettingsResponse) {
	w.t.Helper()

	if providers == nil {
		providers = []string{}
	}

	rec := w.do(http.MethodPatch, "/api/v1/orgs/relaxed/settings", bearer,
		map[string]any{"requiredSsoProviders": providers})

	var body struct {
		Code string `json:"code"`
		auth.OrgSettingsResponse
	}
	require.NoError(w.t, json.Unmarshal(rec.Body.Bytes(), &body), rec.Body.String())

	return rec.Code, body.Code, &body.OrgSettingsResponse
}

func (w *ssoWorld) createToken(bearer string) (int, string, string) {
	w.t.Helper()

	rec := w.do(http.MethodPost, "/api/v1/orgs/relaxed/tokens", bearer, map[string]any{"name": "ci"})

	var body struct {
		Code  string `json:"code"`
		Token string `json:"token"`
	}
	require.NoError(w.t, json.Unmarshal(rec.Body.Bytes(), &body))

	return rec.Code, body.Code, body.Token
}

func (w *ssoWorld) claims(bearer string) *auth.Claims {
	w.t.Helper()

	claims, err := w.svc.ValidateToken(w.t.Context(), bearer)
	require.NoError(w.t, err)

	return claims
}

// TestSSORequirementRefusesOtherMethods: only a session opened with a required
// provider reaches the org, whatever happened to it since, and the sessions
// opened before the requirement are refused at once.
func TestSSORequirementRefusesOtherMethods(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	w := newSSOWorld(t)
	user := w.user("member@acme.com", models.MemberRoleUser)

	password := w.passwordLogin(w.relaxed.Slug, user)
	oidc := w.ssoLogin(user, "oidc")
	github := w.ssoLogin(user, "github")

	for _, bearer := range []string{password.AccessToken, oidc.AccessToken, github.AccessToken} {
		status, _ := w.checks(w.relaxed.Slug, bearer)
		r.Equal(http.StatusOK, status, "nothing is required yet")
	}

	w.requireProviders("oidc")

	status, _ := w.checks(w.relaxed.Slug, oidc.AccessToken)
	r.Equal(http.StatusOK, status)

	for _, bearer := range []string{password.AccessToken, github.AccessToken} {
		refused, code := w.checks(w.relaxed.Slug, bearer)
		r.Equal(http.StatusForbidden, refused)
		r.Equal(ssoRequiredCode, code)
	}

	// Refreshes and org switches keep the method, both ways.
	refreshed, err := w.svc.Refresh(t.Context(), oidc.RefreshToken)
	r.NoError(err)
	r.Empty(refreshed.User.SSORequired)
	status, _ = w.checks(w.relaxed.Slug, refreshed.AccessToken)
	r.Equal(http.StatusOK, status)

	refreshed, err = w.svc.Refresh(t.Context(), password.RefreshToken)
	r.NoError(err)
	r.Equal([]auth.ProviderInfo{{Name: "Acme ID", Type: "oidc"}}, refreshed.User.SSORequired)

	callerCtx := context.WithValue(t.Context(), base.ContextKeyClaims, w.claims(password.AccessToken))
	switched, err := w.svc.SwitchOrg(callerCtx, user.UID, w.relaxed.Slug, auth.Context{})
	r.NoError(err)
	r.NotEmpty(switched.User.SSORequired)
	_, code := w.checks(w.relaxed.Slug, switched.AccessToken)
	r.Equal(ssoRequiredCode, code)

	// /auth/me tells the dashboard which provider to offer.
	me, err := w.svc.GetUserInfo(t.Context(), w.claims(password.AccessToken))
	r.NoError(err)
	r.Equal([]auth.ProviderInfo{{Name: "Acme ID", Type: "oidc"}}, me.User.SSORequired)
}

// TestSSORequirementUnreadableFailsClosed: a stored list that cannot be read is
// not "nothing is required".
func TestSSORequirementUnreadableFailsClosed(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	w := newSSOWorld(t)
	oidc := w.ssoLogin(w.owner, "oidc")

	w.requireProviders("oidc,carrier-pigeon")

	status, code := w.checks(w.relaxed.Slug, oidc.AccessToken)
	r.Equal(http.StatusForbidden, status)
	r.Equal(ssoRequiredCode, code)
}

// TestSSORequirementLegacySession: a refresh row written before the method was
// recorded on it is judged on its provenance, and refused without one.
func TestSSORequirementLegacySession(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	w := newSSOWorld(t)
	oidc := w.ssoLogin(w.owner, "oidc")
	w.requireProviders("oidc")

	row, err := w.dbSvc.GetUserToken(t.Context(), w.claims(oidc.AccessToken).RefreshUID)
	r.NoError(err)
	r.Equal("oidc", row.Properties["sign_in_method"])
	delete(row.Properties, "sign_in_method")
	r.NoError(w.dbSvc.UpdateUserToken(t.Context(), row.UID, models.UserTokenUpdate{Properties: &row.Properties}))

	refreshed, err := w.svc.Refresh(t.Context(), oidc.RefreshToken)
	r.NoError(err)
	r.Empty(refreshed.User.SSORequired)

	delete(row.Properties, "created_with")
	r.NoError(w.dbSvc.UpdateUserToken(t.Context(), row.UID, models.UserTokenUpdate{Properties: &row.Properties}))

	refreshed, err = w.svc.Refresh(t.Context(), oidc.RefreshToken)
	r.NoError(err)
	r.NotEmpty(refreshed.User.SSORequired)
}

// TestSSORequirementOwnerFallback: with the provider down, an owner gets in
// with SolidPing's own credentials and a second factor. Nobody else does.
func TestSSORequirementOwnerFallback(t *testing.T) {
	t.Parallel()
	w := newSSOWorld(t)
	w.requireProviders("oidc")

	admin := w.user("admin@acme.com", models.MemberRoleAdmin)
	root := w.user("root@acme.com", models.MemberRoleUser)
	superAdmin := true
	require.NoError(t, w.dbSvc.UpdateUser(t.Context(), root.UID, &models.UserUpdate{SuperAdmin: &superAdmin}))

	tests := []struct {
		name    string
		user    *models.User
		method  string
		mfa     bool
		allowed bool
	}{
		{"owner, password and code", w.owner, "password", true, true},
		{"owner, passkey", w.owner, "passkey", true, true},
		{"owner, password alone", w.owner, "password", false, false},
		{"owner, another provider and code", w.owner, "github", true, false},
		{"owner, unknown method and code", w.owner, "", true, false},
		{"admin, password and code", admin, "password", true, false},
		{"super admin, password and code", root, "password", true, true},
		{"super admin, password alone", root, "password", false, false},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			user, err := w.dbSvc.GetUser(t.Context(), test.user.UID)
			require.NoError(t, err)

			// OrgGateForSlug on the relaxed org: only the SSO half can refuse.
			refusal := w.svc.OrgGateForSlug(t.Context(), user,
				&auth.Claims{UserUID: user.UID, SignInMethod: test.method, MFA: test.mfa}, w.relaxed.Slug)
			if test.allowed {
				require.Nil(t, refusal)

				return
			}

			require.NotNil(t, refusal)
			require.Equal(t, base.ErrorCodeSSORequired, refusal.Code)
			require.Contains(t, refusal.Message, "Acme ID")
		})
	}
}

// TestSSORequirementAPITokens: the tokens already issued keep working, a new
// one needs an accepted session, and a token cannot create another one.
func TestSSORequirementAPITokens(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	w := newSSOWorld(t)
	password := w.passwordLogin(w.relaxed.Slug, w.owner)

	status, _, issued := w.createToken(password.AccessToken)
	r.Equal(http.StatusCreated, status)

	status, _, _ = w.createToken(issued)
	r.Equal(http.StatusCreated, status, "a token creates tokens while nothing is required")

	w.requireProviders("oidc")

	status, _ = w.checks(w.relaxed.Slug, issued)
	r.Equal(http.StatusOK, status, "an issued token keeps working")

	status, code, _ := w.createToken(issued)
	r.Equal(http.StatusForbidden, status)
	r.Equal(ssoRequiredTokenCode, code)

	status, code, _ = w.createToken(password.AccessToken)
	r.Equal(http.StatusForbidden, status)
	r.Equal(ssoRequiredCode, code)

	status, _, _ = w.createToken(w.ssoLogin(w.owner, "oidc").AccessToken)
	r.Equal(http.StatusCreated, status)
}

// TestSSORequirementTokenForAnotherOrg: the device consent page and the OAuth
// grant pick the org of the credential, so it is that org's requirement that
// counts, not the one of the session.
func TestSSORequirementTokenForAnotherOrg(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	w := newSSOWorld(t)
	w.requireProviders("oidc")

	password := &auth.Claims{UserUID: w.owner.UID, OrgSlug: w.strict.Slug, SignInMethod: "password"}
	r.NoError(w.svc.RequireSSOSessionForToken(t.Context(), password, w.strict.Slug))
	r.ErrorIs(w.svc.RequireSSOSessionForToken(t.Context(), password, w.relaxed.Slug), auth.ErrSSOSessionRequired)
	r.ErrorIs(w.svc.RequireSSOSessionForToken(t.Context(), nil, w.relaxed.Slug), auth.ErrSSOSessionRequired)
	r.NoError(w.svc.RequireSSOSessionForToken(t.Context(), password, "ghost"))

	device, err := w.svc.StartDeviceAuthorization(t.Context(), "sp cli", auth.DeviceRequester{})
	r.NoError(err)
	_, err = w.svc.DecideDeviceConsent(t.Context(), password,
		&auth.DeviceConsentRequest{UserCode: device.UserCode, Approve: true, Org: w.relaxed.Slug})
	r.ErrorIs(err, auth.ErrSSOSessionRequired)
}

// TestSSORequirementSettings: what can be required, by whom, and what is
// recorded.
func TestSSORequirementSettings(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	w := newSSOWorld(t)
	password := w.passwordLogin(w.relaxed.Slug, w.owner).AccessToken
	oidc := w.ssoLogin(w.owner, "oidc").AccessToken

	status, code, _ := w.patch(password, "oidc")
	r.Equal(http.StatusConflict, status, "the caller would lock themselves out")
	r.Equal(ssoRequiredActorCode, code)

	for _, provider := range []string{"google", "saml", "password"} {
		status, code, _ = w.patch(oidc, "oidc", provider)
		r.Equal(http.StatusBadRequest, status, provider)
		r.Equal("VALIDATION_ERROR", code)
	}

	status, _, settings := w.patch(oidc, "ldap", "OIDC", "oidc")
	r.Equal(http.StatusOK, status)
	r.Equal([]string{"oidc", "ldap"}, settings.RequiredSSOProviders)
	r.Equal([]auth.ProviderInfo{{Name: "Acme ID", Type: "oidc"}, {Name: "LDAP", Type: "ldap"}},
		settings.AvailableSSOProviders)
	r.Zero(settings.OwnersWithSSOFallback)

	// The same list again changes nothing; dropping the caller's own provider
	// is refused.
	status, _, _ = w.patch(oidc, "oidc", "ldap")
	r.Equal(http.StatusOK, status)
	status, code, _ = w.patch(oidc, "ldap")
	r.Equal(http.StatusConflict, status)
	r.Equal(ssoRequiredActorCode, code)

	// An owner with a password and an authenticator app is a way back in.
	totp := true
	r.NoError(w.dbSvc.UpdateUser(t.Context(), w.owner.UID, &models.UserUpdate{TOTPEnabled: &totp}))
	status, _, settings = w.patch(oidc)
	r.Equal(http.StatusOK, status)
	r.Empty(settings.RequiredSSOProviders)
	r.NotNil(settings.RequiredSSOProviders, "always an array")
	r.Equal(1, settings.OwnersWithSSOFallback)

	events, err := w.dbSvc.ListEvents(t.Context(), &models.ListEventsFilter{
		OrganizationUID: w.relaxed.UID,
		EventTypes: []models.EventType{
			models.EventTypeOrgSSORequirementEnabled, models.EventTypeOrgSSORequirementDisabled,
		},
	})
	r.NoError(err)
	r.Len(events, 2)

	for _, event := range events {
		if event.EventType == models.EventTypeOrgSSORequirementEnabled {
			r.Equal("oidc,ldap", event.Payload["providers"])
		} else {
			r.Equal("oidc,ldap", event.Payload["previousProviders"])
		}
	}
}

// TestSSORequirementAcrossSignInSteps: the method survives what stands between
// the provider and the dashboard, the handoff code and the TOTP challenge. And
// an owner who types a password and a code gets in through the fallback.
func TestSSORequirementAcrossSignInSteps(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	w := newSSOWorld(t)
	w.requireProviders("oidc")

	session := w.ssoLogin(w.owner, "oidc")
	code, err := authhandoff.Issue(t.Context(), w.dbSvc, &authhandoff.Session{
		AccessToken: session.AccessToken, RefreshToken: session.RefreshToken,
		UserUID: w.owner.UID, OrgSlug: w.relaxed.Slug,
	})
	r.NoError(err)
	exchanged, err := w.svc.ExchangeHandoffCode(t.Context(), code, "")
	r.NoError(err)
	r.Empty(exchanged.User.SSORequired)

	secret := "JBSWY3DPEHPK3PXP"
	enabled := true
	r.NoError(w.dbSvc.UpdateUser(t.Context(), w.owner.UID,
		&models.UserUpdate{TOTPSecret: &secret, TOTPEnabled: &enabled}))
	w.owner.TOTPSecret, w.owner.TOTPEnabled = &secret, true

	federated, err := w.svc.CompleteOrgLogin(t.Context(), w.relaxed, w.owner, auth.WithLoginMethod("oidc"))
	r.NoError(err)
	r.True(federated.Requires2FA)

	password, err := w.svc.Login(t.Context(), w.relaxed.Slug, w.owner.Email, stepUpPassword, auth.Context{})
	r.NoError(err)
	r.True(password.Requires2FA)

	// Two codes: each one works once.
	for i, tempToken := range []string{federated.TempToken, password.TempToken} {
		totpCode, codeErr := totp.GenerateCode(secret, time.Now().Add(time.Duration(i)*30*time.Second))
		r.NoError(codeErr)

		verified, verifyErr := w.svc.Verify2FA(t.Context(), tempToken, totpCode, auth.Context{})
		r.NoError(verifyErr)
		r.Empty(verified.User.SSORequired)

		status, _ := w.checks(w.relaxed.Slug, verified.AccessToken)
		r.Equal(http.StatusOK, status)
	}
}
