package auth

import (
	"context"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// enrollingWorld is a member with a password and a session who is one
// Confirm2FA away from TOTP.
type enrollingWorld struct {
	*edgeWorld

	slug   string
	user   *models.User
	claims *Claims
	req    Confirm2FARequest
}

func newEnrollingWorld(t *testing.T) *enrollingWorld {
	t.Helper()

	w := newEdgeWorld(t)
	slug, user, session := w.signedIn(t, models.MemberRoleOwner)
	w.withPassword(t, user)

	claims, err := w.svc.ValidateToken(w.ctx, session.AccessToken)
	require.NoError(t, err)

	setup, err := w.svc.Setup2FA(w.ctx, user.UID, Setup2FARequest{CurrentPassword: strPtr(edgePassword)})
	require.NoError(t, err)

	code, err := totp.GenerateCode(setup.Secret, time.Now())
	require.NoError(t, err)

	return &enrollingWorld{
		edgeWorld: w, slug: slug, user: user, claims: claims,
		req: Confirm2FARequest{Code: code, SetupToken: setup.SetupToken},
	}
}

// TestConfirm2FAKeepsTheCodesWhenTheSessionIsNotRaised: 2FA is on and the
// recovery codes are answered whatever happens to the session, which then
// carries no claim it did not earn.
func TestConfirm2FAKeepsTheCodesWhenTheSessionIsNotRaised(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		spoil func(t *testing.T, w *enrollingWorld)
		fault *sqlFault
	}{
		{name: "the session cannot be marked", fault: new(failingSQL(`UPDATE "user_tokens"`, "properties"))},
		{name: "the session was signed out", spoil: func(t *testing.T, w *enrollingWorld) {
			t.Helper()

			_, err := w.dbSvc.DeleteUserToken(w.ctx, w.claims.RefreshUID)
			require.NoError(t, err)
		}},
		{name: "the member left the organization", spoil: func(t *testing.T, w *enrollingWorld) {
			t.Helper()
			w.leave(t, w.slug, w.user.UID)
		}},
		{name: "the row is an OAuth grant", spoil: func(t *testing.T, w *enrollingWorld) {
			t.Helper()

			orgUID := w.org(t, w.slug).UID
			_, row := w.token(t, w.user.UID, &orgUID, models.TokenTypeOAuthRefresh, nil)
			w.claims.RefreshUID = row.UID
		}},
		{name: "the credential is an MCP token", spoil: func(t *testing.T, w *enrollingWorld) {
			t.Helper()
			w.claims.Scopes = []string{"mcp"}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			w := newEnrollingWorld(t)

			if tt.spoil != nil {
				tt.spoil(t, w)
			}

			var (
				resp *Confirm2FAResponse
				err  error
			)

			if tt.fault != nil {
				w.fault.during(t, *tt.fault, func() { resp, err = w.svc.Confirm2FA(w.ctx, w.claims, w.req) })
			} else {
				resp, err = w.svc.Confirm2FA(w.ctx, w.claims, w.req)
			}

			r.NoError(err)
			r.Len(resp.RecoveryCodes, recoveryCodeCount)
			r.Empty(resp.AccessToken)
			r.Zero(resp.ExpiresIn)

			stored, err := w.dbSvc.GetUser(w.ctx, w.user.UID)
			r.NoError(err)
			r.True(stored.TOTPEnabled)
		})
	}
}

// TestConfirm2FAOrglessSession: a session without an organization has no
// refresh row; its new access token carries the claim, and every stored
// session ends.
func TestConfirm2FAOrglessSession(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	w := newEnrollingWorld(t)
	signedInAt := time.Now().Add(-time.Hour).Unix()

	resp, err := w.svc.Confirm2FA(w.ctx, &Claims{UserUID: w.user.UID, AuthTime: signedInAt}, w.req)
	r.NoError(err)

	claims, err := w.svc.ValidateToken(w.ctx, resp.AccessToken)
	r.NoError(err)
	r.True(claims.MFA)
	r.Empty(claims.OrgSlug)
	r.Empty(claims.RefreshUID)
	r.Equal(signedInAt, claims.AuthTime)
	r.Zero(w.sessionCount(t, w.user.UID))
}

func TestStepUp2FAFailures(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		fault sqlFault
	}{
		{"memberships cannot be read", sqlFault{fragments: []string{`"organization_members"`}}},
		{"session cannot be stored", sqlFault{fragments: []string{`INSERT INTO "user_tokens"`}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			w := newTwoFAWorld(t)
			sessions := w.sessionCount(t, w.user.UID)

			var (
				resp *LoginResponse
				err  error
			)

			w.fault.during(t, tt.fault, func() {
				resp, err = w.svc.StepUp2FA(w.ctx,
					&Claims{UserUID: w.user.UID, OrgSlug: w.slug}, w.code(t), edgeAuthContext)
			})
			require.ErrorIs(t, err, context.Canceled)
			require.Nil(t, resp)
			require.Equal(t, sessions, w.sessionCount(t, w.user.UID))
		})
	}
}

// TestStepUp2FAWhenTheOldSessionCannotBeSignedOut: the user is in, the old
// session is left to expire.
func TestStepUp2FAWhenTheOldSessionCannotBeSignedOut(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	w := newTwoFAWorld(t)
	rows, err := w.dbSvc.ListUserTokensByType(w.ctx, w.user.UID, models.TokenTypeRefresh)
	r.NoError(err)
	r.Len(rows, 1)

	var resp *LoginResponse

	w.fault.during(t, failingSQL(`UPDATE "user_tokens"`, "deleted_at"), func() {
		resp, err = w.svc.StepUp2FA(w.ctx,
			&Claims{UserUID: w.user.UID, OrgSlug: w.slug, RefreshUID: rows[0].UID}, w.code(t), edgeAuthContext)
	})
	r.NoError(err)
	r.NotEmpty(resp.RefreshToken)
}

// TestStepUp2FAOrgless: an org-less session stays org-less, proved.
func TestStepUp2FAOrgless(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	w := newTwoFAWorld(t)

	resp, err := w.svc.StepUp2FA(w.ctx, &Claims{UserUID: w.user.UID}, w.code(t), edgeAuthContext)
	r.NoError(err)
	r.Empty(resp.RefreshToken)

	claims, err := w.svc.ValidateToken(w.ctx, resp.AccessToken)
	r.NoError(err)
	r.True(claims.MFA)
	r.Empty(claims.OrgSlug)
}

// TestFirstFactorOf: the audit trail names how the replaced session was opened.
func TestFirstFactorOf(t *testing.T) {
	t.Parallel()

	w := newEdgeWorld(t)
	slug, user, _ := w.signedIn(t, models.MemberRoleUser)
	orgUID := w.org(t, slug).UID

	for method, want := range map[string]string{
		AuthMethodLDAP:               AuthMethodLDAP,
		AuthMethodPassword + "+totp": AuthMethodPassword,
		"":                           AuthMethodSwitchOrg,
	} {
		_, row := w.token(t, user.UID, &orgUID, models.TokenTypeRefresh, func(row *models.UserToken) {
			row.Properties = models.JSONMap{keyCreatedWith: map[string]any{keyMethod: method}}
		})
		require.Equal(t, want, w.svc.firstFactorOf(w.ctx, &Claims{RefreshUID: row.UID}), method)
	}

	require.Empty(t, w.svc.firstFactorOf(w.ctx, &Claims{RefreshUID: "gone"}))
	require.Empty(t, w.svc.firstFactorOf(w.ctx, &Claims{}))
}
