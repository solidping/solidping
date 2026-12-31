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
func (s *Server) registerSSOConnectionRoutes(api, owner *httpx.Group) {
	s.sso = sso.NewService(&sso.Options{
		DB: s.dbService, Jobs: s.services.Jobs, Config: s.config, Auth: s.authService,
		Resolver:  idp.NewResolver(s.services.EgressGuard),
		Secrets:   idp.Secrets{Org: s.services.Credentials, System: s.sysParams.Sealer()},
		Providers: idp.NewClient(s.services.EgressGuard),
	})
	handler := sso.NewHandler(s.sso, s.config)

	owner.GET("/domains", handler.ListDomains)
	owner.POST("/domains", handler.AddDomain)
	owner.GET("/domains/:domainUid", handler.GetDomain)
	owner.POST("/domains/:domainUid/check", handler.CheckDomain)
	owner.DELETE("/domains/:domainUid", handler.RemoveDomain)

	owner.GET("/identity-provider", handler.GetConnection)
	owner.POST("/identity-provider", handler.CreateConnection)
	owner.PATCH("/identity-provider", handler.UpdateConnection)
	owner.DELETE("/identity-provider", handler.DeleteConnection)
	owner.PUT("/identity-provider/draft", handler.SaveDraft)
	owner.DELETE("/identity-provider/draft", handler.DropDraft)
	owner.POST("/identity-provider/activate", handler.Activate)
	owner.POST("/identity-provider/test", handler.StartTest)
	owner.GET("/identity-provider/test/:testUid", handler.GetTest)
	owner.GET("/identity-provider/refusals", handler.ListRefusals)
	owner.POST("/identity-provider/refusals/:refusalUid/resolve", handler.ResolveRefusal)

	public := api.NewGroup("/auth/sso")
	public.POST("/lookup", handler.Lookup)
	public.GET("/:uid/login", handler.Login)
	public.GET("/:uid/callback", handler.Callback)
}
