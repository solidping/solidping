package sso

import (
	"net/url"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/fclairamb/solidping/server/internal/idp"
)

const (
	maxIssuerLen = 2048

	googleIssuer = "https://accounts.google.com"
	// microsoftPersonalTenant is the tenant of the personal Microsoft accounts.
	microsoftPersonalTenant = "9188040d-6c67-4c5b-b112-36a304b66dad"
)

// sharedIssuers serve everybody: anybody can have an account there, with an
// address the provider vouches for, so they cannot speak for an organization.
// Google is not one of them, because its tokens name the Workspace.
//
//nolint:gochecknoglobals // constant list
var sharedIssuers = []string{
	"gitlab.com", "slack.com", "login.live.com", "appleid.apple.com", "account.apple.com",
	"www.facebook.com", "limited.facebook.com", "www.linkedin.com", "id.twitch.tv", "api.login.yahoo.com",
	"login.yahoo.com", "access.line.me", "discord.com", "oauth.telegram.org", "token.actions.githubusercontent.com",
}

// microsoftHosts serve one tenant per path.
var microsoftHosts = []string{ //nolint:gochecknoglobals // constant list
	"login.microsoftonline.com", "sts.windows.net", "login.microsoftonline.us", "login.partner.microsoftonline.cn",
	"login.microsoft.com", "login.windows.net",
}

// issuerProblem is a reason to refuse an issuer before asking it anything.
type issuerProblem struct {
	code, message string
}

// checkIssuer refuses the addresses that cannot be the provider of an
// organization, or of the server (shared: it can be one everybody uses, since
// it only signs in the addresses it verified).
func checkIssuer(client *idp.Client, issuer string, shared bool) *issuerProblem {
	parsed, err := url.Parse(issuer)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" ||
		len(issuer) > maxIssuerLen {
		return &issuerProblem{"INVALID_ISSUER", "enter the address of the issuer, such as https://acme.okta.com"}
	}

	if !client.AllowsIssuer(parsed) {
		return &issuerProblem{"ISSUER_NOT_HTTPS", "the address must start with https://"}
	}

	if shared {
		return nil
	}

	host := strings.ToLower(parsed.Hostname())

	if slices.Contains(sharedIssuers, host) {
		return &issuerProblem{
			"SHARED_ISSUER", "anybody can have an account at this provider: it cannot belong to an organization",
		}
	}

	if slices.Contains(microsoftHosts, host) {
		tenant, _, _ := strings.Cut(strings.TrimPrefix(parsed.Path, "/"), "/")

		// common, organizations and consumers accept the accounts of others. A
		// domain name works too, but the tokens name the ID.
		id, parseErr := uuid.Parse(tenant)
		if parseErr != nil || len(tenant) != len(id.String()) || id.String() == microsoftPersonalTenant {
			return &issuerProblem{"TENANT_ID_REQUIRED", "use the tenant ID of your organization, not " +
				"common, organizations, consumers or a domain name"}
		}
	}

	return nil
}

// isGoogle reports whether the issuer is the one all Google accounts share.
func isGoogle(issuer string) bool {
	return sameIssuer(issuer, googleIssuer)
}
