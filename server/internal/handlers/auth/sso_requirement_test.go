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

// The enrollment of the second factor that ownerFallback asks for (spec
// 2026-12-31-03).

// enrollAnswer is the answer of any of the four routes that add a second factor.
type enrollAnswer struct {
	Code       string `json:"code"`
	Title      string `json:"title"`
	OrgSlug    string `json:"orgSlug"`
	Secret     string `json:"secret"`
	SetupToken string `json:"setupToken"`
	auth.RegisterBeginResponse
}

func (w *ssoWorld) enroll(path, bearer string, body any) (int, *enrollAnswer) {
	w.t.Helper()

	rec := w.do(http.MethodPost, "/api/v1/auth/"+path, bearer, body)

	var answer enrollAnswer
	require.NoError(w.t, json.Unmarshal(rec.Body.Bytes(), &answer), rec.Body.String())

	return rec.Code, &answer
}

func (w *ssoWorld) setupTOTP(bearer string) (int, *enrollAnswer) {
	w.t.Helper()

	return w.enroll("2fa/setup", bearer, map[string]any{"currentPassword": stepUpPassword})
}

// confirmTOTP confirms the setup with the current code.
func (w *ssoWorld) confirmTOTP(bearer string, setup *enrollAnswer) (int, *enrollAnswer) {
	w.t.Helper()

	code, err := totp.GenerateCode(setup.Secret, time.Now())
	require.NoError(w.t, err)

	return w.enroll("2fa/confirm", bearer, map[string]any{"code": code, "setupToken": setup.SetupToken})
}

func (w *ssoWorld) beginPasskey(bearer string) (int, *enrollAnswer) {
	w.t.Helper()

	return w.enroll("passkeys/register/begin", bearer, map[string]any{"currentPassword": stepUpPassword})
}

func (w *ssoWorld) finishPasskey(bearer string, begin *enrollAnswer) (int, *enrollAnswer) {
	w.t.Helper()

	credential := newSoftAuthenticator(w.t).register(w.t, begin.Options.Response.Challenge.String())

	return w.enroll("passkeys/register/finish", bearer,
		map[string]any{"session": begin.Session, "credential": json.RawMessage(credential)})
}

func (w *ssoWorld) requireRefusal(status int, answer *enrollAnswer, org *models.Organization) {
	w.t.Helper()
	require.Equal(w.t, http.StatusForbidden, status)
	require.Equal(w.t, ssoRequiredCode, answer.Code)
	require.Equal(w.t, org.Slug, answer.OrgSlug)
	require.Empty(w.t, answer.Secret)
	require.Empty(w.t, answer.Session)
}

// requireNoFactor checks that the account has no second factor, pending or not.
func (w *ssoWorld) requireNoFactor(user *models.User) {
	w.t.Helper()

	stored, err := w.dbSvc.GetUser(w.t.Context(), user.UID)
	require.NoError(w.t, err)
	require.False(w.t, stored.TOTPEnabled)
	require.False(w.t, w.svc.HasSecondFactor(w.t.Context(), stored))
}

func (w *ssoWorld) requireOrgRefuses(bearer string) {
	w.t.Helper()

	status, code := w.checks(w.relaxed.Slug, bearer)
	require.Equal(w.t, http.StatusForbidden, status)
	require.Equal(w.t, ssoRequiredCode, code)
}

// superAdmin seeds a super admin who is not a member of the relaxed org.
func (w *ssoWorld) superAdmin() *models.User {
	w.t.Helper()

	root := w.user("root@acme.com", models.MemberRoleUser)
	member, err := w.dbSvc.GetMemberByUserAndOrg(w.t.Context(), root.UID, w.relaxed.UID)
	require.NoError(w.t, err)
	require.NoError(w.t, w.dbSvc.DeleteOrganizationMember(w.t.Context(), member.UID))

	enabled := true
	require.NoError(w.t, w.dbSvc.UpdateUser(w.t.Context(), root.UID, &models.UserUpdate{SuperAdmin: &enabled}))

	return root
}

// TestSSOEnrollmentFromPasswordSession is the finding: the refused session of an
// owner or a super admin must not enroll the factor that would let it in.
func TestSSOEnrollmentFromPasswordSession(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		user func(w *ssoWorld) (*models.User, string)
	}{
		{"owner", func(w *ssoWorld) (*models.User, string) { return w.owner, w.relaxed.Slug }},
		{"super admin outside the org", func(w *ssoWorld) (*models.User, string) {
			return w.superAdmin(), w.strict.Slug
		}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			w := newSSOWorld(t)
			w.requireProviders("oidc")
			user, org := test.user(w)
			session := w.passwordLogin(org, user)
			w.requireOrgRefuses(session.AccessToken)

			status, answer := w.setupTOTP(session.AccessToken)
			w.requireRefusal(status, answer, w.relaxed)
			require.Contains(t, answer.Title, "sign in with Acme ID first")

			status, answer = w.beginPasskey(session.AccessToken)
			w.requireRefusal(status, answer, w.relaxed)

			w.requireNoFactor(user)
			w.requireOrgRefuses(session.AccessToken)
		})
	}
}

// TestSSOEnrollmentRequiredMeanwhile: the requirement is checked again when the
// enrollment finishes.
func TestSSOEnrollmentRequiredMeanwhile(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	w := newSSOWorld(t)
	bearer := w.passwordLogin(w.relaxed.Slug, w.owner).AccessToken

	status, setup := w.setupTOTP(bearer)
	r.Equal(http.StatusOK, status)
	status, begin := w.beginPasskey(bearer)
	r.Equal(http.StatusOK, status)

	w.requireProviders("oidc")

	status, answer := w.confirmTOTP(bearer, setup)
	w.requireRefusal(status, answer, w.relaxed)
	status, answer = w.finishPasskey(bearer, begin)
	w.requireRefusal(status, answer, w.relaxed)

	// The session of somebody else, accepted or not concerned, does not finish it.
	other := w.ssoLogin(w.user("other@acme.com", models.MemberRoleOwner), "oidc")
	status, answer = w.finishPasskey(other.AccessToken, begin)
	w.requireRefusal(status, answer, w.relaxed)

	w.requireNoFactor(w.owner)
	w.requireOrgRefuses(bearer)

	// Positive control: an accepted session of the owner finishes both.
	oidc := w.ssoLogin(w.owner, "oidc").AccessToken
	status, _ = w.finishPasskey(oidc, begin)
	r.Equal(http.StatusOK, status)
	status, _ = w.confirmTOTP(oidc, setup)
	r.Equal(http.StatusOK, status)
}

// TestSSOEnrollmentEveryOrgMustAccept: the provider of one org does not open
// another one of the same owner. A deleted org asks for nothing.
func TestSSOEnrollmentEveryOrgMustAccept(t *testing.T) {
	t.Parallel()

	for _, super := range []bool{false, true} {
		name := "owner of both"
		if super {
			name = "super admin"
		}

		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := require.New(t)
			w := newSSOWorld(t)
			w.requireProviders("oidc")

			second := models.NewOrganization("second", "Second")
			r.NoError(w.dbSvc.CreateOrganization(t.Context(), second))
			r.NoError(w.dbSvc.SetOrgParameter(
				t.Context(), second.UID, models.ParamKeyAuthRequiredSSOProviders, "ldap", false))

			user := w.owner
			if super {
				user = w.user("root@acme.com", models.MemberRoleUser)
				r.NoError(w.dbSvc.UpdateUser(t.Context(), user.UID, &models.UserUpdate{SuperAdmin: &super}))
			} else {
				r.NoError(w.dbSvc.CreateOrganizationMember(t.Context(),
					models.NewOrganizationMember(second.UID, user.UID, models.MemberRoleOwner)))
			}

			oidc := w.ssoLogin(user, "oidc").AccessToken
			status, answer := w.setupTOTP(oidc)
			w.requireRefusal(status, answer, second)

			ldap := w.ssoLogin(user, "ldap").AccessToken
			status, answer = w.beginPasskey(ldap)
			w.requireRefusal(status, answer, w.relaxed)

			r.NoError(w.dbSvc.DeleteOrganization(t.Context(), second.UID))

			status, _ = w.setupTOTP(oidc)
			r.Equal(http.StatusOK, status)
		})
	}
}

// TestSSOEnrollmentUnreadableFailsClosed: a requirement that cannot be read
// refuses, even a session opened with the provider.
func TestSSOEnrollmentUnreadableFailsClosed(t *testing.T) {
	t.Parallel()
	w := newSSOWorld(t)
	oidc := w.ssoLogin(w.owner, "oidc").AccessToken
	w.requireProviders("carrier-pigeon")

	status, answer := w.setupTOTP(oidc)
	w.requireRefusal(status, answer, w.relaxed)
	require.Contains(t, answer.Title, "its identity provider")
}

// TestSSOEnrollmentKeepsTheFallback: the factor enrolled from a single sign-on
// session, or before the requirement, opens the org with the password, and that
// session can add another one.
func TestSSOEnrollmentKeepsTheFallback(t *testing.T) {
	t.Parallel()

	for _, before := range []bool{false, true} {
		name := "enrolled from single sign-on"
		if before {
			name = "enrolled before the requirement"
		}

		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := require.New(t)
			w := newSSOWorld(t)

			var bearer string
			if before {
				bearer = w.passwordLogin(w.relaxed.Slug, w.owner).AccessToken
			} else {
				w.requireProviders("oidc")
				bearer = w.ssoLogin(w.owner, "oidc").AccessToken
			}

			status, setup := w.setupTOTP(bearer)
			r.Equal(http.StatusOK, status)
			status, _ = w.confirmTOTP(bearer, setup)
			r.Equal(http.StatusOK, status)

			w.requireProviders("oidc")

			login, err := w.svc.Login(t.Context(), w.relaxed.Slug, w.owner.Email, stepUpPassword, auth.Context{})
			r.NoError(err)
			r.True(login.Requires2FA)

			// The next code: each one works once.
			code, err := totp.GenerateCode(setup.Secret, time.Now().Add(30*time.Second))
			r.NoError(err)
			verified, err := w.svc.Verify2FA(t.Context(), login.TempToken, code, auth.Context{})
			r.NoError(err)

			status, _ = w.checks(w.relaxed.Slug, verified.AccessToken)
			r.Equal(http.StatusOK, status)

			status, begin := w.beginPasskey(verified.AccessToken)
			r.Equal(http.StatusOK, status)
			status, _ = w.finishPasskey(verified.AccessToken, begin)
			r.Equal(http.StatusOK, status)
		})
	}
}

// TestSSOEnrollmentUnconcerned: whoever the fallback does not let in enrolls
// from a password session as before.
func TestSSOEnrollmentUnconcerned(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		role     models.MemberRole
		required string
	}{
		{"plain member", models.MemberRoleUser, "oidc"},
		{"admin", models.MemberRoleAdmin, "oidc"},
		{"owner, nothing required", models.MemberRoleOwner, ""},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			r := require.New(t)
			w := newSSOWorld(t)
			user := w.user("someone@acme.com", test.role)

			if test.required != "" {
				w.requireProviders(test.required)
			}

			bearer := w.passwordLogin(w.relaxed.Slug, user).AccessToken

			status, begin := w.beginPasskey(bearer)
			r.Equal(http.StatusOK, status)
			status, _ = w.finishPasskey(bearer, begin)
			r.Equal(http.StatusOK, status)

			status, setup := w.setupTOTP(bearer)
			r.Equal(http.StatusOK, status)
			status, _ = w.confirmTOTP(bearer, setup)
			r.Equal(http.StatusOK, status)
		})
	}
}
