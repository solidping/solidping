package app

import (
	"github.com/fclairamb/solidping/server/internal/handlers/sso"
	"github.com/fclairamb/solidping/server/internal/httpx"
	"github.com/fclairamb/solidping/server/internal/idp"
)

// registerSSOConnectionRoutes registers the identity provider of an organization
// (spec 2026-12-31-01). The settings are owner only: whoever writes them
// decides who signs in to the accounts of a mail domain.
//
// The sign-in itself is public. Each connection has its own callback: a code
// issued for one can never be replayed on another.
// The provider of the server is served the same way to the super admins. Its
// sign-in stays at /auth/oidc (mountSSORoutes).
func (s *Server) registerSSOConnectionRoutes(api, account, owner, superAdmin *httpx.Group) {
	s.sso = sso.NewService(&sso.Options{
		DB: s.dbService, Jobs: s.services.Jobs, Config: s.config, Auth: s.authService,
		Resolver:  idp.NewResolver(s.services.EgressGuard),
		Secrets:   idp.Secrets{Org: s.services.Credentials, System: s.sysParams.Sealer()},
		Providers: idp.NewClient(s.services.EgressGuard), ServerProviders: idp.NewServerClient(),
	})
	handler := sso.NewHandler(s.sso, s.config)

	owner.GET("/domains", handler.ListDomains)
	owner.POST("/domains", handler.AddDomain)
	owner.GET("/domains/:domainUid", handler.GetDomain)
	owner.POST("/domains/:domainUid/check", handler.CheckDomain)
	owner.GET("/domains/:domainUid/accounts", handler.ListDomainAccounts)
	owner.PATCH("/domains/:domainUid", handler.UpdateDomain)
	owner.DELETE("/domains/:domainUid", handler.RemoveDomain)

	registerIdentityProvider(owner, handler)
	registerIdentityProvider(superAdmin, handler.ForServer())
	owner.POST("/identity-provider/refusals/:refusalUid/resolve", handler.ResolveRefusal)

	public := api.NewGroup("/auth/sso")
	public.POST("/lookup", handler.Lookup)
	public.GET("/:uid/login", handler.Login)
	public.GET("/:uid/callback", handler.Callback)

	// Somebody from outside the domains of the organization confirms the link
	// of their account, from a session of their own.
	public.GET("/link", handler.GetLink)
	account.POST("/sso/link", handler.ConfirmLink)
}

func registerIdentityProvider(group *httpx.Group, handler *sso.Handler) {
	group.GET("/identity-provider", handler.GetConnection)
	group.POST("/identity-provider", handler.CreateConnection)
	group.PATCH("/identity-provider", handler.UpdateConnection)
	group.DELETE("/identity-provider", handler.DeleteConnection)
	group.PUT("/identity-provider/draft", handler.SaveDraft)
	group.DELETE("/identity-provider/draft", handler.DropDraft)
	group.POST("/identity-provider/activate", handler.Activate)
	group.POST("/identity-provider/test", handler.StartTest)
	group.GET("/identity-provider/test/:testUid", handler.GetTest)
	group.GET("/identity-provider/refusals", handler.ListRefusals)
}
