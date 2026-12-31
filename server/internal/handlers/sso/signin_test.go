package sso

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/db/sqlite"
	"github.com/fclairamb/solidping/server/internal/idp"
)

// TestGoogleNeedsTheWorkspace: everybody has the same issuer at Google, so only
// the Workspace of the account tells whose it is.
func TestGoogleNeedsTheWorkspace(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	ctx := t.Context()

	store, err := sqlite.New(ctx, sqlite.Config{InMemory: true})
	r.NoError(err)
	r.NoError(store.Initialize(ctx))
	t.Cleanup(func() { _ = store.Close() })

	acme, other := models.NewOrganization("acme", "Acme"), models.NewOrganization("other", "Other")
	now := time.Now()

	for name, org := range map[string]*models.Organization{"acme.com": acme, "acme.org": acme, "other.com": other} {
		if org.Slug != "acme" || name == "acme.com" {
			r.NoError(store.CreateOrganization(ctx, org))
		}

		domain := models.NewOrgDomain(org.UID, name, "token-"+name)
		domain.VerifiedAt = &now
		r.NoError(store.SaveOrgDomain(ctx, domain))
	}

	svc := NewService(&Options{DB: store})
	google := &models.SSOSettings{Preset: "google", Issuer: "https://accounts.google.com"}
	okta := &models.SSOSettings{Preset: "okta", Issuer: "https://acme.okta.com"}

	for name, test := range map[string]struct {
		settings  *models.SSOSettings
		email     string
		workspace string
		own       bool
		want      idp.Reason
	}{
		"the workspace":                   {google, "alice@acme.com", "acme.com", true, ""},
		"another domain of the workspace": {google, "alice@acme.org", "acme.com", true, ""},
		"a guest of the workspace":        {google, "bob@other.com", "acme.com", false, ""},
		"a personal account":              {google, "alice@acme.com", "", false, ReasonHostedDomain},
		"another workspace":               {google, "alice@acme.com", "other.com", false, ReasonHostedDomain},
		"nobody we know":                  {google, "eve@evil.com", "evil.com", false, ReasonEmailOutside},
		"another provider":                {okta, "alice@acme.com", "", true, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			own, refused, err := svc.checkPerson(t.Context(), acme, test.settings,
				&idp.Person{Subject: "1", Email: test.email, HostedDomain: test.workspace})
			require.NoError(t, err)
			require.Equal(t, test.own, own)

			if test.want == "" {
				require.Nil(t, refused)

				return
			}

			require.NotNil(t, refused)
			require.Equal(t, test.want, refused.Reason)
		})
	}
}
