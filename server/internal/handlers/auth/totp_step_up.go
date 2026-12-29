package auth

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// The TOTP side of "the session must prove the second factor" (spec
// 2026-12-29-05). A session opened before its user turned TOTP on proved
// nothing: enrolling ends it, and an org requiring two-factor authentication
// refuses the access token it still holds until the code is given here.

// raiseEnrollingSession marks the session that just turned TOTP on as having
// proved a second factor, on its refresh row (so refreshes keep it) and on the
// access token it returns. The sign-in time is unchanged: the code is not a
// primary sign-in.
//
// A credential that is not an interactive session gets nothing: a session
// token would give it more than it was issued for.
func (s *Service) raiseEnrollingSession(ctx context.Context, caller *Claims, user *models.User) (string, error) {
	if caller.IsPAT() || caller.IsNarrowCredential() || caller.IsImpersonation() {
		return "", nil
	}

	signIn := sessionSignIn{at: caller.AuthTime, mfa: true}

	// An org-less session has no refresh row.
	if caller.RefreshUID == "" {
		return s.generateAccessToken(user.UID, "", caller.Role, "", user.Demo, signIn) //nolint:contextcheck // own context
	}

	row, err := s.db.GetUserToken(ctx, caller.RefreshUID)
	if err != nil {
		return "", fmt.Errorf("load the session: %w", err)
	}

	if row.UserUID != user.UID || row.Type != models.TokenTypeRefresh {
		return "", ErrInvalidToken
	}

	stampSignIn(row, sessionSignIn{at: signedInAtOf(row), mfa: true})

	if err = s.db.UpdateUserToken(ctx, row.UID, models.UserTokenUpdate{Properties: &row.Properties}); err != nil {
		return "", fmt.Errorf("mark the session: %w", err)
	}

	session, err := s.sessionOfRefreshRow(ctx, row)
	if err != nil {
		return "", err
	}

	return session.AccessToken, nil
}

// StepUp2FA verifies a TOTP code of the signed-in user and mints a session for
// the caller's org that proved it. The caller's previous session is signed
// out: a copy of it in somebody else's hands must not be raised too.
//
// It spends the attempt budget of the sign-in before the code is looked at,
// and the code works once, like every other TOTP check.
func (s *Service) StepUp2FA(
	ctx context.Context, caller *Claims, code string, authContext Context,
) (*LoginResponse, error) {
	user, err := s.checkTOTPAttempt(ctx, caller.UserUID, code)
	if err != nil {
		return nil, err
	}

	// The session stays where it was; an org-less one stays org-less.
	orgSlug, role := "", caller.Role

	if caller.OrgSlug != "" {
		org, orgRole, _, _, orgErr := s.resolveOrgPreference(ctx, caller.OrgSlug, user)
		if orgErr != nil {
			return nil, orgErr
		}

		role = orgRole

		if org != nil {
			orgSlug = org.Slug
		}
	}

	// The code is not a primary sign-in: the session keeps the time of its own.
	resp, err := s.completeLoginAfter2FA(ctx, user, orgSlug, role,
		withSecondFactor(s.firstFactorOf(ctx, caller), SecondFactorTOTP),
		sessionSignIn{at: caller.AuthTime, mfa: true}, authContext)
	if err != nil {
		return nil, err
	}

	if caller.RefreshUID != "" {
		if logoutErr := s.LogoutSession(ctx, caller.UserUID, caller.RefreshUID); logoutErr != nil {
			slog.WarnContext(ctx, "Failed to sign out the session replaced by a TOTP step-up",
				"userUID", caller.UserUID, "error", logoutErr)
		}
	}

	return resp, nil
}

// firstFactorOf is the method the caller's session was opened with, for the
// audit trail; "" when the session is gone. A session waiting for a step-up
// with no method on its row comes from an org switch.
func (s *Service) firstFactorOf(ctx context.Context, caller *Claims) string {
	if caller.RefreshUID == "" {
		return ""
	}

	row, err := s.db.GetUserToken(ctx, caller.RefreshUID)
	if err != nil {
		return ""
	}

	createdWith, _ := row.Properties[keyCreatedWith].(map[string]any)

	method, _ := createdWith[keyMethod].(string)
	if method == "" {
		return AuthMethodSwitchOrg
	}

	first, _, _ := strings.Cut(method, "+")

	return first
}
