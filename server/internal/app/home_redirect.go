package app

import (
	"net/http"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/handlers/auth"
	"github.com/fclairamb/solidping/server/internal/httpx"
)

// marketingSiteURL is where a newcomer to the public cloud's root lands.
const marketingSiteURL = "https://www.solidping.io/"

// serveHome answers "/". It redirects to the dashboard, except on the public
// cloud for a browser that has never signed in: that one is a newcomer or a
// crawler, and goes to the marketing site. The dashboard is closed to crawlers
// (robotsAllow), so sending them there made the homepage itself unreadable.
//
// Always a 302: the answer depends on the visitor, and a cached one would keep
// a new user away from the dashboard after they sign up.
func (s *Server) serveHome(writer http.ResponseWriter, req *http.Request) {
	target := config.DashboardBasePath + "/"

	if httpx.IsCloudHost(req) {
		writer.Header().Set("Cache-Control", "private, no-store")
		writer.Header().Add("Vary", "Cookie")

		if !auth.HasSignedInBefore(req) {
			target = marketingSiteURL
		}
	}

	http.Redirect(writer, req, target, http.StatusFound)
}
