package auth_test

// Turning TOTP on and the sessions of the user that did not take part (spec
// 2026-12-29-05), through the real RequireAuth middleware and handlers.

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/auth"
	"github.com/fclairamb/solidping/server/internal/handlers/base"
	"github.com/fclairamb/solidping/server/internal/httpx"
)

const totpStepUpPath = "/api/v1/auth/2fa/step-up"

// enrollTOTP turns TOTP on from the session, spending the code of the previous
// time step so the current one is left for the test. It returns the secret and
// the answer of the confirm call.
func (w *stepUpWorld) enrollTOTP(bearer string) (string, *auth.Confirm2FAResponse) {
	w.t.Helper()
	r := require.New(w.t)

	rec := w.do(http.MethodPost, "/api/v1/auth/2fa/setup", bearer, map[string]any{"currentPassword": stepUpPassword})
	r.Equal(http.StatusOK, rec.Code, rec.Body.String())

	var setup auth.Setup2FAResponse
	r.NoError(json.Unmarshal(rec.Body.Bytes(), &setup))

	rec = w.do(http.MethodPost, "/api/v1/auth/2fa/confirm", bearer, map[string]any{
		"code": w.totpCode(setup.Secret, -30*time.Second), "setupToken": setup.SetupToken,
	})
	r.Equal(http.StatusOK, rec.Code, rec.Body.String())

	var confirm auth.Confirm2FAResponse
	r.NoError(json.Unmarshal(rec.Body.Bytes(), &confirm))
	r.Len(confirm.RecoveryCodes, 10)

	if confirm.AccessToken != "" {
		r.Contains(rec.Header().Get("Set-Cookie"), confirm.AccessToken, "the cookie follows the new token")
	}

	return setup.Secret, &confirm
}

func (w *stepUpWorld) totpCode(secret string, offset time.Duration) string {
	w.t.Helper()

	code, err := totp.GenerateCode(secret, time.Now().Add(offset))
	require.NoError(w.t, err)

	return code
}

// errorCode decodes the error code of a refused request.
func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()

	var body struct {
		Code string `json:"code"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))

	return body.Code
}

// TestTOTPEnrollmentRefusesTheOtherSession is the finding: a second password
// session of the member is not let in by the first one's enrollment.
func TestTOTPEnrollmentRefusesTheOtherSession(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	w := newStepUpWorld(t)
	user, _ := w.member("enroll@acme.com", false)

	enrolling := w.passwordLogin(w.strict.Slug, user)
	other := w.passwordLogin(w.strict.Slug, user)

	for _, session := range []*auth.LoginResponse{enrolling, other} {
		status, code := w.checks(w.strict.Slug, session.AccessToken)
		r.Equal(http.StatusForbidden, status)
		r.Equal("TWO_FACTOR_REQUIRED", code)
	}

	secret, confirm := w.enrollTOTP(enrolling.AccessToken)

	status, code := w.checks(w.strict.Slug, other.AccessToken)
	r.Equal(http.StatusForbidden, status, "the other session proved nothing")
	r.Equal(stepUpCode, code)

	_, err := w.svc.Refresh(t.Context(), other.RefreshToken)
	r.ErrorIs(err, auth.ErrInvalidToken, "and it is ended")

	otherClaims, err := w.svc.ValidateToken(t.Context(), other.AccessToken)
	r.NoError(err)
	me, err := w.svc.GetUserInfo(t.Context(), otherClaims)
	r.NoError(err)
	r.True(me.User.TwoFactorStepUpRequired, "/auth/me tells the dashboard to ask for the code")
	r.False(me.User.TwoFactorEnrollmentRequired)

	// The session that enrolled goes on, before and after a refresh.
	r.NotEmpty(confirm.AccessToken)
	r.Equal(3600, confirm.ExpiresIn)

	status, _ = w.checks(w.strict.Slug, confirm.AccessToken)
	r.Equal(http.StatusOK, status)

	refreshed, err := w.svc.Refresh(t.Context(), enrolling.RefreshToken)
	r.NoError(err)
	r.False(refreshed.User.TwoFactorStepUpRequired)
	status, _ = w.checks(w.strict.Slug, refreshed.AccessToken)
	r.Equal(http.StatusOK, status)

	// Its sign-in time is the one of the sign-in, not of the enrollment.
	before, err := w.svc.ValidateToken(t.Context(), enrolling.AccessToken)
	r.NoError(err)
	after, err := w.svc.ValidateToken(t.Context(), confirm.AccessToken)
	r.NoError(err)
	r.Equal(before.AuthTime, after.AuthTime)
	r.Equal(before.RefreshUID, after.RefreshUID)
	r.True(after.MFA)

	// A new sign-in with the password and the code gets in.
	challenge, err := w.svc.Login(t.Context(), w.strict.Slug, user.Email, stepUpPassword, auth.Context{})
	r.NoError(err)
	r.True(challenge.Requires2FA)
	signedIn, err := w.svc.Verify2FA(t.Context(), challenge.TempToken, w.totpCode(secret, 0), auth.Context{})
	r.NoError(err)
	status, _ = w.checks(w.strict.Slug, signedIn.AccessToken)
	r.Equal(http.StatusOK, status)
}

// TestTOTPEnrollmentEndsSessionsWithoutTheRequirement: the other sessions end
// on an organization that does not require 2FA too, and personal access tokens
// survive.
func TestTOTPEnrollmentEndsSessionsWithoutTheRequirement(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	ctx := t.Context()
	w := newStepUpWorld(t)
	user, _ := w.member("enroll-relaxed@acme.com", false)

	enrolling := w.passwordLogin(w.relaxed.Slug, user)
	other := w.passwordLogin(w.relaxed.Slug, user)
	pat, err := w.svc.CreatePAT(ctx, w.relaxed.Slug, user.UID, auth.CreateTokenRequest{Name: "ci"})
	r.NoError(err)

	_, confirm := w.enrollTOTP(enrolling.AccessToken)

	_, err = w.svc.Refresh(ctx, other.RefreshToken)
	r.ErrorIs(err, auth.ErrInvalidToken)

	_, err = w.svc.Refresh(ctx, enrolling.RefreshToken)
	r.NoError(err)

	for _, bearer := range []string{confirm.AccessToken, pat.Token} {
		status, _ := w.checks(w.relaxed.Slug, bearer)
		r.Equal(http.StatusOK, status)
	}
}

// TestTOTPEnrollmentKeepsNonInteractiveCredentials: a personal access token, an
// MCP token and an impersonation token of a TOTP member keep their rule.
func TestTOTPEnrollmentKeepsNonInteractiveCredentials(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	ctx := t.Context()
	w := newStepUpWorld(t)
	user, _ := w.member("enroll-pat@acme.com", false)
	admin, _ := w.member("enroll-admin@acme.com", false)
	w.cfg.Auth.ImpersonationEnabled = true
	superAdmin := true
	r.NoError(w.dbSvc.UpdateUser(ctx, admin.UID, &models.UserUpdate{SuperAdmin: &superAdmin}))

	pat, err := w.svc.CreatePAT(ctx, w.strict.Slug, user.UID, auth.CreateTokenRequest{Name: "ci"})
	r.NoError(err)

	w.enrollTOTP(w.passwordLogin(w.strict.Slug, user).AccessToken)

	status, _ := w.checks(w.strict.Slug, pat.Token)
	r.Equal(http.StatusOK, status)

	impersonation, err := w.svc.Impersonate(ctx, admin.UID, user.UID, w.strict.Slug, auth.Context{})
	r.NoError(err)
	status, _ = w.checks(w.strict.Slug, impersonation.AccessToken)
	r.Equal(http.StatusOK, status)

	mcp, err := w.svc.GenerateMCPAccessToken(
		ctx, user.UID, w.strict.Slug, []string{"mcp"}, "https://acme.example/api/v1/mcp", time.Hour, "", "")
	r.NoError(err)
	claims, err := w.svc.ValidateToken(ctx, mcp)
	r.NoError(err)
	stored, err := w.dbSvc.GetUser(ctx, user.UID)
	r.NoError(err)
	r.Nil(w.svc.TwoFactorGateForSlug(ctx, stored, claims, w.strict.Slug))
}

// TestTOTPStepUpRaisesTheSession: the code replaces a session the enrollment
// ended with one that proved it, once per code.
func TestTOTPStepUpRaisesTheSession(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	ctx := t.Context()
	w := newStepUpWorld(t)
	user, _ := w.member("totp-step@acme.com", false)

	enrolling := w.passwordLogin(w.strict.Slug, user)
	other := w.passwordLogin(w.strict.Slug, user)
	secret, confirm := w.enrollTOTP(enrolling.AccessToken)

	code := w.totpCode(secret, 0)
	rec := w.do(http.MethodPost, totpStepUpPath, other.AccessToken, map[string]any{"code": code})
	r.Equal(http.StatusOK, rec.Code, rec.Body.String())

	var stepped auth.LoginResponse
	r.NoError(json.Unmarshal(rec.Body.Bytes(), &stepped))
	r.Equal(w.strict.Slug, stepped.Organization.Slug, "the step-up keeps the caller's org")
	r.False(stepped.User.TwoFactorStepUpRequired)
	r.Contains(rec.Header().Get("Set-Cookie"), stepped.AccessToken)

	refreshed, err := w.svc.Refresh(ctx, stepped.RefreshToken)
	r.NoError(err)

	for _, bearer := range []string{stepped.AccessToken, refreshed.AccessToken} {
		status, _ := w.checks(w.strict.Slug, bearer)
		r.Equal(http.StatusOK, status)
	}

	before, err := w.svc.ValidateToken(ctx, other.AccessToken)
	r.NoError(err)
	after, err := w.svc.ValidateToken(ctx, stepped.AccessToken)
	r.NoError(err)
	r.Equal(before.AuthTime, after.AuthTime, "a code is not a primary sign-in")

	// The same code is refused, at the step-up and from any session.
	for _, bearer := range []string{other.AccessToken, confirm.AccessToken} {
		rec = w.do(http.MethodPost, totpStepUpPath, bearer, map[string]any{"code": code})
		r.Equal(http.StatusUnauthorized, rec.Code, rec.Body.String())
		r.Equal("INVALID_2FA_CODE", errorCode(t, rec))
	}
}

// TestTOTPStepUpReplacesALiveSession: a session opened before the claim
// existed (its row and token carry none) goes through the step-up once, and
// the row it replaces is signed out.
func TestTOTPStepUpReplacesALiveSession(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	ctx := t.Context()
	w := newStepUpWorld(t)
	user, _ := w.member("totp-legacy@acme.com", false)
	legacy := w.passwordLogin(w.strict.Slug, user)

	key, err := totp.Generate(totp.GenerateOpts{Issuer: "SolidPing Test", AccountName: user.Email})
	r.NoError(err)
	secret, enabled := key.Secret(), true
	r.NoError(w.dbSvc.UpdateUser(ctx, user.UID, &models.UserUpdate{TOTPSecret: &secret, TOTPEnabled: &enabled}))

	status, code := w.checks(w.strict.Slug, legacy.AccessToken)
	r.Equal(http.StatusForbidden, status)
	r.Equal(stepUpCode, code)

	rec := w.do(http.MethodPost, totpStepUpPath, legacy.AccessToken, map[string]any{"code": w.totpCode(secret, 0)})
	r.Equal(http.StatusOK, rec.Code, rec.Body.String())

	_, err = w.svc.Refresh(ctx, legacy.RefreshToken)
	r.ErrorIs(err, auth.ErrInvalidToken, "a copy of the old session is not raised")
}

// TestTOTPStepUpSharesTheSignInBudget: wrong codes at the step-up spend the
// attempts of the sign-in, and the other way round.
func TestTOTPStepUpSharesTheSignInBudget(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	ctx := t.Context()
	w := newStepUpWorld(t)
	user, _ := w.member("totp-budget@acme.com", false)
	enrolling := w.passwordLogin(w.strict.Slug, user)
	other := w.passwordLogin(w.strict.Slug, user)
	secret, _ := w.enrollTOTP(enrolling.AccessToken)

	wrong := "000000"
	if w.totpCode(secret, 0) == wrong {
		wrong = "000001"
	}

	challenge, err := w.svc.Login(ctx, w.strict.Slug, user.Email, stepUpPassword, auth.Context{})
	r.NoError(err)

	for range 2 {
		_, err = w.svc.Verify2FA(ctx, challenge.TempToken, wrong, auth.Context{})
		r.ErrorIs(err, auth.ErrInvalid2FACode)
	}

	for range 3 {
		rec := w.do(http.MethodPost, totpStepUpPath, other.AccessToken, map[string]any{"code": wrong})
		r.Equal(http.StatusUnauthorized, rec.Code, rec.Body.String())
	}

	rec := w.do(http.MethodPost, totpStepUpPath, other.AccessToken, map[string]any{"code": w.totpCode(secret, 0)})
	r.Equal(http.StatusTooManyRequests, rec.Code, "even the right code is refused once the budget is spent")

	_, err = w.svc.Verify2FA(ctx, challenge.TempToken, w.totpCode(secret, 0), auth.Context{})
	r.ErrorIs(err, auth.ErrRateLimited)
}

// TestTOTPStepUpHandlerRefusals covers the request validation of the endpoint.
func TestTOTPStepUpHandlerRefusals(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	w := newStepUpWorld(t)
	user, _ := w.member("totp-refusals@acme.com", false)
	login := w.passwordLogin(w.relaxed.Slug, user)

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, totpStepUpPath, bytes.NewBufferString("{"))
	req.Header.Set("Authorization", "Bearer "+login.AccessToken)
	rec := httptest.NewRecorder()
	w.router.ServeHTTP(rec, req)
	r.Equal(http.StatusUnprocessableEntity, rec.Code)

	rec = w.do(http.MethodPost, totpStepUpPath, login.AccessToken, map[string]any{})
	r.Equal(http.StatusUnprocessableEntity, rec.Code)

	rec = w.do(http.MethodPost, totpStepUpPath, login.AccessToken, map[string]any{"code": "123456"})
	r.Equal(http.StatusBadRequest, rec.Code, "TOTP is not enabled")

	// Reached without RequireAuth, the handler asks for authentication.
	var stepUp httpx.HandlerFunc = auth.NewHandler(w.svc, w.cfg).StepUp2FA
	rec = httptest.NewRecorder()
	r.NoError(stepUp(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", http.NoBody)))
	r.Equal(http.StatusUnauthorized, rec.Code)
	r.Equal(string(base.ErrorCodeUnauthorized), errorCode(t, rec))
}
