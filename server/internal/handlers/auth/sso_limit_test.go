package auth

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/base"
)

// Every route that links an identity, in the lists of what impersonation and a
// personal access token may not do, is refused to a limited session too
// (GHSA-247m-xrhw-r5jc).
func TestLimitedSessionLinksNoIdentity(t *testing.T) {
	t.Parallel()

	for name, routes := range map[string][]demoAllowedRoute{
		"impersonation": impersonationForbiddenRoutes, "personal access token": patForbiddenRoutes,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := require.New(t)

			var links []string

			for _, route := range routes {
				if !strings.Contains(route.pattern, "/link") {
					continue
				}

				links = append(links, route.pattern)
				inOrg := strings.Contains(route.pattern, "{org}")
				r.False(IsLimitedSessionRoute(route.method, route.pattern, inOrg), route.pattern)
			}

			r.ElementsMatch([]string{
				ImpersonationPathSSOLink, ImpersonationPatternDiscordLink, ImpersonationPatternTelegramLink,
			}, links)
		})
	}
}

// A limited session adds no sign-in factor, on a route that
// IsLimitedSessionRoute lets through by mistake either.
func TestReauthenticateForFactorRefusesALimitedSession(t *testing.T) {
	t.Parallel()

	for name, password := range map[string]*string{"with a password": strPtr(reauthTestPassword), "without": nil} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := require.New(t)
			svc, dbSvc, ctx := setupAuthTestService(t)

			org := models.NewOrganization("acme", "Acme")
			r.NoError(dbSvc.CreateOrganization(ctx, org))

			connection := models.NewSSOConnection(org.UID, "Acme ID")
			r.NoError(dbSvc.SaveSSOConnection(ctx, connection))

			var user *models.User
			if password != nil {
				user = passwordResetUser(t, ctx, dbSvc, "dana@contractor.example")
			} else {
				user = ssoOnlyUser(t, ctx, dbSvc, "dana@contractor.example")
			}

			limited := &Claims{
				UserUID: user.UID, OrgSlug: org.Slug, AuthTime: time.Now().Unix(),
				SignInMethod: AuthMethodOrgOIDC + ":" + connection.UID,
			}

			err := svc.ReauthenticateForFactor(
				context.WithValue(ctx, base.ContextKeyClaims, limited), user, password)
			r.ErrorIs(err, ErrSSOSessionLimited)

			rec := postFactorRoute(t, ctx, limited, "/api/v1/auth/2fa/setup",
				`{"currentPassword":"`+reauthTestPassword+`"}`, NewHandler(svc, &config.Config{}).Setup2FA)
			r.Equal(http.StatusForbidden, rec.Code)
			r.Equal(string(base.ErrorCodeSSOSessionLimited), decodeErrorCode(t, rec))
			r.Empty(storedTOTPSecret(t, ctx, dbSvc, user.UID))

			attempts, err := dbSvc.GetStateEntry(ctx, nil, changePasswordCountKeyPrefix+user.UID)
			r.NoError(err)
			r.Nil(attempts, "no password attempt is spent")

			// The same person, signed in another way.
			r.NoError(svc.ReauthenticateForFactor(signedInCtxFor(ctx, user.UID), user, password))
		})
	}
}
