package app

import (
	"github.com/fclairamb/solidping/server/internal/handlers/scim"
	"github.com/fclairamb/solidping/server/internal/httpx"
)

// registerSCIMRoutes registers SCIM provisioning (spec 2026-12-30-03).
//
// The settings are owner only: the token creates members and gives them their
// role. The protocol routes stand outside orgGroup on purpose. Their caller is
// the identity provider of the organization, not a member: its credential is
// a SCIM token, checked against the organization of the path by RequireToken,
// which gives access to nothing else. They answer a renamed organization
// themselves, since identity providers do not follow a redirect on a write.
func (s *Server) registerSCIMRoutes(api, owner *httpx.Group, handler *scim.Handler) {
	owner.GET("/scim", handler.Status)
	owner.POST("/scim/tokens", handler.CreateToken)
	owner.DELETE("/scim/tokens/:tokenUid", handler.RevokeToken)
	owner.DELETE("/scim", handler.Disconnect)

	protocol := api.NewGroup("/orgs/:org/scim/v2").Use(handler.RequireToken)
	protocol.GET("/ServiceProviderConfig", handler.ProviderConfig)
	protocol.GET("/ResourceTypes", handler.ListResourceTypes)
	protocol.GET("/ResourceTypes/:id", handler.GetResourceType)
	protocol.GET("/Schemas", handler.ListSchemas)
	protocol.GET("/Schemas/:id", handler.GetSchema)

	protocol.GET("/Users", handler.ListUsers)
	protocol.POST("/Users", handler.CreateUser)
	protocol.GET("/Users/:id", handler.GetUser)
	protocol.PUT("/Users/:id", handler.ReplaceUser)
	protocol.PATCH("/Users/:id", handler.PatchUser)
	protocol.DELETE("/Users/:id", handler.DeleteUser)

	protocol.GET("/Groups", handler.ListGroups)
	protocol.POST("/Groups", handler.CreateGroup)
	protocol.GET("/Groups/:id", handler.GetGroup)
	protocol.PUT("/Groups/:id", handler.ReplaceGroup)
	protocol.PATCH("/Groups/:id", handler.PatchGroup)
	protocol.DELETE("/Groups/:id", handler.DeleteGroup)
}
