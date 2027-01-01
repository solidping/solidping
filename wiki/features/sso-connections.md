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
| Link of a contractor, and what their session opens | `handlers/sso/outside.go`, `handlers/auth/sso_limit.go` |
| Fake provider for the Go tests | `server/internal/idp/idptest` |
| Fake provider for the browser tests | `web/dash0/e2e/fake-oidc.ts` |
| Settings page | `web/dash0/src/components/identity-provider` |

Tables: `org_domains`, `sso_connections`, `sso_identities`, `sso_refusals`
([database-model/auth.md](../database-model/auth.md)). A connection without an
organization is the one of the server.

`idp.Secrets` seals the client secrets under the key of the organization, or of the
system for the server's. `SealStored` seals at startup, and with
`solidping encrypt-credentials`, those stored before the server had a master key.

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
- **A sign-in belongs to the browser that started it**, and so does a test. The state
  keeps the hash of a random value, and the browser has the value in an HttpOnly
  cookie named after the state (`sp_sso_state_<state>`, `oauthstate/signin.go`), so two
  sign-ins at once both finish. A callback opened in another browser gets
  `INVALID_STATE` before the code is exchanged, and does not use the state up. The
  sign-in and the tests of the server's connection do the same.
- **A sign-in starts on the host of the base URL**, where the provider answers: the
  cookie has to be there. The login routes redirect to it once (`on_base_url`), and a
  test asked from a page of another host is refused with the address to open (`auth/sign_in_host.go`).
- **Nothing is used before a test sign-in succeeded.** New settings live in
  `draft_*` until `POST .../activate`. A new issuer or client ID drops the links.
- **Every request to a provider goes through the egress guard**, with a timeout
  and a size limit. Plain HTTP only works on a loopback address, when the guard
  lets private addresses through.
- **The person who is refused only gets a reference.** The reason goes to the
  owners (`sso_refusals`, 20 per connection), because it can describe an account.
- **`POST /auth/sso/lookup` answers from the domain**, never from the account:
  it must not tell whether somebody has one.

## Managed domains

`org_domains.managed_at`, code in `auth/sso_managed.go`. An account whose address
is on a managed domain is only accepted with a session of the connection that
manages it (`org_oidc:<uid>`).

- **The check runs where a session is used**, `ManagedGate` in `RequireAuth`, in the
  live updates socket and in the MCP consent page. Only `GET /auth/me` and
  the sign-out are open. Checking in each connector would miss one.
- **Opening a session is refused too** (`SSO_SIGN_IN_REQUIRED`), so that the person
  is told where to go. The answer comes after the password was checked, and
  a password reset says it by email: neither tells whether an account exists.
- **Super admins, service accounts and demo users are exempt** (`ManagedExempt`):
  not counted, not told, not refused.
- **The way back in** is for the owners of the organization that manages the domain:
  a passkey, or a password with a TOTP code (`MayManageAccounts`, `ownerFallback`).
- **Turning it on needs a session of the connection**, so that nobody locks
  everybody out with a provider that does not work. API tokens and
  impersonated sessions can never do it.
- **A managed domain needs its connection**: neither can be removed before the switch
  is off. The daily job releases a domain without its record, which ends it too.
- API tokens keep working. A session of the connection lasts 7 days, or the
  session length of its organization (`capConnectionSession`).

`providerTwoFactor` on a connection makes its sessions meet the two-factor
requirement of its own organization, and of no other.

## People from outside the domains

The provider of an organization can send any address. It speaks for the ones on
its verified domains, and for nobody else without the holder's word.

- **Only a current member can be linked**, because the invitation proved the
  address. Everybody else gets `EMAIL_OUTSIDE_DOMAINS`, account or not. A sign-in
  never makes them a member: somebody who was removed stays out.
- **The holder confirms the link** from a session opened another way
  (`sso_identities.confirmed_at`). The pending link is in a state entry, and its
  token only in an HttpOnly cookie, which the callback sets. The callback only answers
  the browser that started the sign-in (the `sp_sso_state_` cookie above), so neither
  the page nor a callback sent to somebody else confirms anything.
  An account that leaves the domains loses a link that was not confirmed.
- **The session opens one organization** (`SessionLimitGate`, 403
  `SSO_SESSION_LIMITED`), and nothing of the account: whoever runs the provider would
  add a passkey, or see where else the person works. The routes outside
  `/orgs/:org` are an allowlist (`limitedAccountRoutes`), so a new one starts refused, and
  `TestEveryAccountRouteIsClosedToALimitedSession` walks the route table.
- **It links no Discord or Telegram account** (`limitedOrgForbiddenRoutes`), since both
  sign in to the whole account. Telegram is refused with Sign in with Telegram off too:
  a chat linked today signs in the day it is turned on. `reauthenticateForFactor` refuses a
  limited session too, for the routes that add a factor through it. The Telegram link
  calls it only while Sign in with Telegram is on, so the list is what covers the rest.
- **The limit is worked out at each request**, from the domain of the account and
  the connection in the session method. A domain that is lost limits the sessions that
  are open, and a deleted connection ends them.
- **The command line works**: `/auth/device/consent` stays open, and gives a token of
  that organization only.
- An account that another organization manages is refused (`MANAGED_ELSEWHERE`).

## Provisioning (SCIM)

The identity provider of an organization also decides who has access, over SCIM
(`internal/handlers/scim`, `ProvisionAccount`).

- **On the hosted service, it decides for the verified domains only.** Another address must
  belong to a member, or to somebody SCIM removed before. The refusal is the same whether
  the account exists or not. A self-hosted server trusts it for any address.
- **Creating a token needs a verified domain, using one does not**: an organization that
  lost its last domain must still be able to take access away.
- **An account that never verified its address** is emptied, then linked, on a domain of the
  organization (`TakeOverUnverified`, as at sign-in), except a super admin. Elsewhere it is refused.
- **A removal ends the sessions the connection opened** on every organization, and every
  session when the organization manages the account (`RevokeOrgTokens`).

## The connection of the server

`sso/server.go`. `SP_OIDC_*` and the configuration file win field by field; the
API lists the fields they decide in `environment`. At startup, `auth.oidc.*` and
the `oidc` rows of `user_providers` are copied once into the new tables. A
provider described only by the environment gets its row at its first use.

The login and callback stay `/api/v1/auth/oidc/{login,callback}`, and the session
method stays `oidc`. A connection of an organization gives the method
`org_oidc:<uid>`, shown as `org_oidc`.

## Daily job

`idp/daily.go` checks each verified domain. Three days without the record: an
email to the owners. Fourteen days: the domain is released. The same job sends
the emails 30, 7 and 1 days before a client secret expires.

## Trying it by hand

In test mode, `PUT /api/v1/test/dns-txt {name, values}` answers the TXT lookup of
a name. `web/dash0/e2e/identity-provider.spec.ts` uses it for the whole path:
prove a domain, connect, test, put in use, sign in, refuse.
