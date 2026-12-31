# Single sign-on connections

An OpenID Connect provider of one organization, or of the whole server (spec
2026-12-31-01). The user docs are in
`web/docs/docs/configuration/identity-provider.md`. The other federated
providers (Google, GitHub, SAML, LDAP...) are not connections: see
[sso.md](sso.md).

## Where things are

| What | Where |
|---|---|
| DNS proof, OIDC client, secret sealing, daily job | `server/internal/idp` |
| Settings, sign-in, test sign-in, refusals | `server/internal/handlers/sso` |
| Account creation, link, membership, session | `server/internal/handlers/auth` (`sso_account.go`) |
| Fake provider for the Go tests | `server/internal/idp/idptest` |
| Fake provider for the browser tests | `web/dash0/e2e/fake-oidc.ts` |
| Settings page | `web/dash0/src/components/identity-provider` |

Tables: `org_domains`, `sso_connections`, `sso_identities`, `sso_refusals`
([database-model/auth.md](../database-model/auth.md)). A connection without an
organization is the one of the server.

## Rules that must hold

- **The email is trusted because its domain is verified**, not because the
  provider says so. An absent `email_verified` is accepted (Entra ID sends
  none), an explicit `false` is not. The server's connection has no domain, so
  it needs `email_verified: true`.
- **That trust needs an issuer of the organization.** Google needs an `hd` claim
  on a verified domain. Shared issuers, and the Microsoft ones that are not one
  tenant, are refused (`issuer.go`).
- **A `sub` is the identity, never the email.** The same email with another
  `sub` is refused (`OTHER_PERSON`) until an owner says who it is.
- **A super admin, a service account or a demo user is never linked** by the
  connection of an organization (`ACCOUNT_PROTECTED`).
- **An unverified account loses its credentials when it is linked**: whoever
  created it may not own the address.
- **One callback per connection**, a state that names the connection, PKCE and a
  nonce. The nonce must come back: a provider that drops it is refused.
- **Nothing is used before a test sign-in succeeded.** New settings live in
  `draft_*` until `POST .../activate`. A new issuer or client ID drops the links.
- **Every request to a provider goes through the egress guard**, with a timeout
  and a size limit. Plain HTTP only works on a loopback address, when the guard
  lets private addresses through.
- **The person who is refused only gets a reference.** The reason goes to the
  owners (`sso_refusals`, 20 per connection), because it can describe an account.
- **`POST /auth/sso/lookup` answers from the domain**, never from the account:
  it must not tell whether somebody has one.

## The connection of the server

`sso/server.go`. `SP_OIDC_*` and the configuration file win field by field; the
API lists the fields they decide in `environment`. At startup, `auth.oidc.*` and
the `oidc` rows of `user_providers` are copied once into the new tables. A
provider described only by the environment gets its row at its first use.

The login and callback stay `/api/v1/auth/oidc/{login,callback}`, and the session
method stays `oidc`. A connection of an organization gives the method `org_oidc`.

## Daily job

`idp/daily.go` checks each verified domain. Three days without the record: an
email to the owners. Fourteen days: the domain is released. The same job sends
the emails 30, 7 and 1 days before a client secret expires.

## Trying it by hand

In test mode, `PUT /api/v1/test/dns-txt {name, values}` answers the TXT lookup of
a name. `web/dash0/e2e/identity-provider.spec.ts` uses it for the whole path:
prove a domain, connect, test, put in use, sign in, refuse.
