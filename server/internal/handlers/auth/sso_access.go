package auth

// The identity provider of an organization (spec 2026-12-31-01), seen from the
// sign-in side. Its settings and its OpenID Connect exchange are
// internal/handlers/sso.

// IsFreeMailDomain reports whether anybody can get an address on the domain.
func IsFreeMailDomain(domain string) bool {
	return isFreeMailDomain(domain)
}
