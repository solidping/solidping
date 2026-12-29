package app

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/app/services"
	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/db/sqlite"
	"github.com/fclairamb/solidping/server/internal/entitlements"
	"github.com/fclairamb/solidping/server/internal/handlers/statuspages"
)

// whiteLabelPreviewServer seeds one opted-in page per visibility, each on its
// own custom domain, in a SaaS deployment whose organization is on a paid plan
// or not. Every preview below therefore goes through the real entitlement
// resolution.
func whiteLabelPreviewServer(t *testing.T, paid bool) (context.Context, *Server) {
	t.Helper()
	r := require.New(t)
	ctx := t.Context()

	dbService, err := sqlite.New(ctx, sqlite.Config{InMemory: true})
	r.NoError(err)
	r.NoError(dbService.Initialize(ctx))
	t.Cleanup(func() { _ = dbService.Close() })

	org := models.NewOrganization("acme", "Acme")
	r.NoError(dbService.CreateOrganization(ctx, org))

	ent := entitlements.NewService(dbService, entitlements.DefaultsFor(config.DeploymentModeSaaS), 0)
	r.NoError(ent.Set(ctx, org.UID, entitlements.Entitlements{
		Limits: entitlements.Limits{WhiteLabel: entitlements.Bool(paid)},
		Source: models.EntitlementSourceBilling,
	}, "test", "plan"))

	verifiedAt := time.Now().UTC()

	for slug, visibility := range map[string]string{
		"open":   models.StatusPageVisibilityPublic,
		"locked": models.StatusPageVisibilityPassword,
	} {
		page := models.NewStatusPage(org.UID, "Acme Status", slug)
		page.Visibility = visibility

		if visibility == models.StatusPageVisibilityPassword {
			page.PasswordHash = strPtr("not-a-real-hash-but-non-empty")
		}

		r.NoError(dbService.CreateStatusPage(ctx, page))
		r.NoError(dbService.UpdateStatusPage(ctx, page.UID, &models.StatusPageUpdate{HideBranding: boolPtr(true)}))

		domain := slug + ".acme.com"
		r.NoError(dbService.UpdateStatusPageCustomDomain(ctx, page.UID, &models.StatusPageCustomDomainUpdate{
			Domain: &domain, VerifiedAt: &verifiedAt, State: models.CustomDomainStateActive,
		}))
	}

	return ctx, &Server{
		dbService:          dbService,
		services:           &services.Registry{Entitlements: ent},
		statusPagesService: statuspages.NewService(dbService, &config.Config{}, ent),
	}
}

// TestLinkPreviewFollowsTheWhiteLabelEntitlement: an opted-in page drops the
// SolidPing banner and name from its link preview on a paid plan, and keeps
// them on the Free one, on both ways a page is served. The password page is on
// its custom domain only: its path-based shell carries no metadata at all.
func TestLinkPreviewFollowsTheWhiteLabelEntitlement(t *testing.T) {
	t.Parallel()

	previews := map[string]func(ctx context.Context, r *require.Assertions, srv *Server) ogMetadata{
		"path": func(ctx context.Context, r *require.Assertions, srv *Server) ogMetadata {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://solidping.example/s/acme/open", nil)
			r.NoError(err)

			meta, ok := srv.status0MetaForPath(req, "/acme/open")
			r.True(ok)

			return meta
		},
		"custom domain":               customDomainPreview("open.acme.com"),
		"password page on its domain": customDomainPreview("locked.acme.com"),
	}

	for name, preview := range previews {
		for _, paid := range []bool{true, false} {
			t.Run(name+map[bool]string{true: ", paid plan", false: ", free plan"}[paid], func(t *testing.T) {
				t.Parallel()
				r := require.New(t)

				ctx, srv := whiteLabelPreviewServer(t, paid)
				meta := preview(ctx, r, srv)
				block := buildStatus0MetaTags(&meta)

				r.Contains(block, "<title>Acme Status — Status</title>")

				if paid {
					r.Contains(block, `<meta property="og:site_name" content="Acme" />`)
					r.NotContains(block, "og:image")
					r.NotContains(block, "SolidPing")
				} else {
					r.Contains(block, `<meta property="og:site_name" content="SolidPing" />`)
					r.Contains(block, "/s/og-default.png")
				}
			})
		}
	}
}

func customDomainPreview(host string) func(context.Context, *require.Assertions, *Server) ogMetadata {
	return func(ctx context.Context, r *require.Assertions, srv *Server) ogMetadata {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+host+"/", nil)
		r.NoError(err)

		resolved := srv.lookupCustomDomain(ctx, host)
		r.NotNil(resolved.page)

		return srv.status0MetaForCustomHost(req, resolved.page)
	}
}
