package app

import (
	"github.com/fclairamb/solidping/server/internal/handlers/sso"
	"github.com/fclairamb/solidping/server/internal/httpx"
	"github.com/fclairamb/solidping/server/internal/idp"
)

// registerSSOConnectionRoutes registers the identity provider of an organization
// (spec 2026-12-31-01). The settings are owner only: whoever writes them
// decides who signs in to the accounts of a mail domain.
func (s *Server) registerSSOConnectionRoutes(owner *httpx.Group) {
	s.sso = sso.NewService(&sso.Options{
		DB: s.dbService, Jobs: s.services.Jobs, Config: s.config,
		Resolver: idp.NewResolver(s.services.EgressGuard),
	})
	handler := sso.NewHandler(s.sso, s.config)

	owner.GET("/domains", handler.ListDomains)
	owner.POST("/domains", handler.AddDomain)
	owner.GET("/domains/:domainUid", handler.GetDomain)
	owner.POST("/domains/:domainUid/check", handler.CheckDomain)
	owner.DELETE("/domains/:domainUid", handler.RemoveDomain)
}
