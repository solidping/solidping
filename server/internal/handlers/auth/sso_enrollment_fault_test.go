package auth

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// TestSSOEnrollmentFailedReadRefuses: when the orgs to check cannot be listed,
// the account may be a protected one, so the enrollment is refused.
func TestSSOEnrollmentFailedReadRefuses(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		superAdmin bool
		fault      sqlFault
	}{
		{"memberships of an owner", false, failingSQL(`FROM "organization_members"`)},
		{"requirements, for a super admin", true, failingSQL(`FROM "parameters"`, "organization_uid IS NOT NULL")},
		{"an org with a requirement, for a super admin", true, failingSQL(`FROM "organizations"`)},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			r := require.New(t)
			w := newEnrollingWorld(t)
			w.user.SuperAdmin = test.superAdmin
			r.NoError(w.dbSvc.SetOrgParameter(
				w.ctx, w.org(t, w.slug).UID, models.ParamKeyAuthRequiredSSOProviders, "oidc", false))
			w.claims.SignInMethod = signupMethodOIDC

			// Positive control: the session is accepted when the reads work.
			r.NoError(w.svc.requireSSOForFactor(w.ctx, w.user, w.claims))

			var err error
			w.fault.during(t, test.fault, func() { err = w.svc.requireSSOForFactor(w.ctx, w.user, w.claims) })

			var refusal *SSOEnrollmentError
			r.ErrorAs(err, &refusal)
			r.Empty(refusal.OrgSlug)

			// A credential that is not a session proves nothing.
			w.claims.Scopes = []string{"mcp"}
			r.ErrorAs(w.svc.requireSSOForFactor(w.ctx, w.user, w.claims), &refusal)
			r.NotEmpty(refusal.OrgSlug)
		})
	}
}
