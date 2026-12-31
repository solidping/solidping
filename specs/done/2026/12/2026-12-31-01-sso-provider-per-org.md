---
model: opus
effort: xhigh
---

# Give each organization its own identity provider, and let it manage the accounts of its domain

**Status:** done (solidping/solidping#1970), except the run against real tenants. Direction agreed on 2026-12-31.
Follows `specs/done/2026/12/2026-12-30-02-org-enforced-sso.md` and
`specs/done/2026/12/2026-12-30-03-scim-provisioning.md`. SCIM is on self-hosted servers only
(`scim.Service.available`): this spec is what lets it open on the hosted service (solidping/solidping#1912).

Checked against `main` on 2026-12-31, after the SCIM merge (#1951).

## Problem

OIDC, SAML and LDAP are configured once for the whole server. That fits a self-hosted server used by
one company. On the hosted service, a customer cannot connect their own provider, so they can neither
require it nor cut somebody's access from it.

Opening the server-wide code to each organization as it is would be an account takeover:

- An account is global and found by email. Whoever runs an identity provider can make it assert any
  email, so an organization could sign in to the account of anybody, in every organization of that person.
- `user_providers` is unique on `(provider_type, provider_id)`, without the issuer. Two providers that use
  the same `sub` would share one account.

## Who sets it up

An IT administrator, a DevOps engineer or a CTO. They know what an issuer and a redirect URI are. They rarely hold the
identity provider, the DNS zone and SolidPing at the same time, and they do not turn on something they could not try.
So the design gives them exact values to copy, a test before anything changes, the real reason of each failure, and
an answer to "what happens when somebody leaves".

## Decisions (2026-12-31)

- One OIDC connection per organization, tied to domains the organization proved it owns. SAML later, if
  somebody needs it.
- The OIDC provider of the server is the same thing without an organization: same table, same code, same settings form,
  test, refused sign-ins and secret reminders. The other server-wide providers (SAML, LDAP, Google, GitHub...) do
  not change.
- Once an organization **manages** a domain, every account of that domain signs in through its
  provider, in every organization, whether or not the account is a member.
- What a session opens depends on the email of the account:

| Account | Sign-in | What the session opens |
|---|---|---|
| On a verified domain of the organization | The connection; the only way in once the domain is managed | The whole account |
| Outside it (a contractor) | The connection for this organization, their usual method elsewhere | This organization only |

- Verifying a domain and managing its accounts are two steps: the first never locks anybody out.
- Available on every plan and self-hosted.

Why the whole account for the first row: whoever controls the mail of a domain can already reset the
passwords of its accounts. A second factor of the account is still asked, and the other organizations keep
their own single sign-on and two-factor requirements.

## Proposal

### 1. Verified domains

- `org_domains`: domain, token, `verified_at`, `last_checked_at`, failures, `managed_at`.
- Proof: a TXT record on `_solidping-challenge.acme.com` holding the token. A new lookup:
  `internal/domainverify` only knows CNAME.
- The page shows the record as separate fields to copy: type, name (full, and relative to the zone), value. The value
  never changes nor expires, so the person can send it to whoever runs the DNS and come back later. It says to leave
  the record in place.
- "Check now" says what was found: nothing, another value, or the right one. It asks the name servers of the zone, so
  that a cached "not found" does not make the person wait, and falls back to the usual resolver.
- Refused: free mail domains (`isFreeMailDomain`) and public suffixes. Exact match: `eu.acme.com` is proved
  on its own. Compare in lower case and in punycode.
- One organization per domain, enforced by a partial unique index on the verified rows. Another organization
  can take the domain only when its own record is found and the first one is gone.
- Checked again every day. Three days of failures: the owners get an email. Fourteen days: the domain is no
  longer verified nor managed, and its accounts go back to the usual methods.

### 2. The connection

- `sso_connections`: name, issuer, client ID, client secret (sealed like the other credentials), scopes,
  claim names, date the secret expires, state (draft or active). Written by owners only, never with an API token. The
  secret is never returned.
- Choices for Okta, Entra ID, Google Workspace, Keycloak and "other". Each asks only for what differs (Okta address,
  Entra tenant ID, realm) and builds the issuer. The discovery document is read at once, and its error is shown
  next to the field: unreachable, private address, issuer that does not match.
- **Test**: a real sign-in through the draft connection, which nobody else sees. It shows the claims received and what
  would happen (account linked, created or refused, and why), and changes nothing: no account, no link, no session.
  A connection becomes active only after a test that succeeded.
- A new issuer, client ID or secret is tested the same way before it replaces the active one. A wrong secret pasted
  on a Friday evening changes nothing.
- A new issuer or client ID drops the links: a `sub` belongs to one issuer, and in Entra ID to one application. The
  accounts of the domain are linked again by email at the next sign-in.
- Client secrets expire (after two years at most in Entra ID), and then nobody signs in. The owners get an email 30,
  7 and 1 days before the date they entered.
- Discovery, keys, token and userinfo requests go through `internal/egress`, over HTTPS, with a timeout and a
  size limit: the issuer is an address chosen by a customer. The provider cache is per connection.
- One callback per connection, `/api/v1/auth/sso/{connectionUid}/callback`, so that the answer of one provider
  can never be read as the answer of another. The state carries the connection. PKCE and a nonce.
- The links between accounts and people of the provider have their own table, `sso_identities`, unique on
  `(connection_uid, subject)`. `user_providers` does not change: the lookup of another provider can never find one of
  these links, and the previous version of the server keeps working during a rollout.
- The email is trusted because its domain is verified, not because the provider says so. Entra ID sends no
  `email_verified`: accept its absence, refuse an explicit `false`.
- That trust only holds for an issuer that belongs to the organization. `https://accounts.google.com` serves everybody:
  a personal Google account can carry a work address, and keeps it after the person left. For Google, the `hd` claim
  must be a verified domain. The issuers of Microsoft that are not one tenant (`common`, `organizations`, `consumers`
  and the tenant of personal accounts) and the other public ones (GitLab.com, Slack...) are refused.

#### The connection of the server

The row without an organization, edited by a super admin in the server settings. What differs from an organization's:

| | Organization | Server |
|---|---|---|
| Addresses accepted | Its verified domains | Any, when the provider says `email_verified: true` |
| Groups | Not read | `superAdminGroups` and `orgAdminGroups`, as today |
| Avatar claim | Not read | As today |
| Joins | The organization, with its role and mode | The rules of today (email patterns, invitation, first organization) |
| Shared issuers (Google, GitLab.com...) | Refused, or `hd` required | Accepted: the administrator of the server chose them |
| Session method | `org_oidc` | `oidc` |

- The callback stays `/api/v1/auth/oidc/callback` and the login `/api/v1/auth/oidc/login`: nothing to change at the
  provider.
- `SP_OIDC_*` still wins, field by field: the API names the fields it decides (`environment`), and the dashboard shows
  them read-only. A provider set up outside the dashboard alone gets a row at its first sign-in, so that links and
  refused sign-ins have something to refer to, and cannot be deleted there.
- The system parameters `auth.oidc.*` are copied into the row once, at startup, already active (or as a draft when they
  could not sign anybody in). They stay in place for the previous version of the server during the rollout, and go with
  the first change made in the new settings. Writing one is refused, with the address of the new settings.
- The links of `user_providers` (`oidc`, `sub`) are copied when the row is created, and no longer read. Whoever signed in
  on an old instance in between is linked again by their verified address.
- A draft of the server is tested like the others. The test comes back to the same callback, before the provider is in
  use: a provider only knows one address.

### 3. Signing in

- "Single sign-on" on the sign-in page asks for the email and sends the person to the connection of its domain.
  The answer depends on the domain only, never on whether the account exists. The sign-in page of the
  organization shows its connection directly.
- The first sign-in of an address of a verified domain creates the account and the membership, within the seat limit.
  Over it, a membership request, as today. This is a new rule of `JoinOrgViaLogin`, given as a
  `LoginOption` like the Slack workspace: it comes after `settleWithoutMembership`, so somebody SCIM removed
  stays out.
- An existing account of the domain is linked. When its email is not verified, its password, passkeys,
  provider links, sessions and API tokens are dropped first: somebody else may have created it. "Is not", rather
  than "never was": an email change clears `email_verified_at`. The server-wide `findOrCreateUser` links by email
  without looking at it, so it cannot be reused here.
- Service accounts (AI agents, SCIM) and demo users are never linked.
- The owner chooses the role of the people who join this way, `viewer` or `user` (default), and whether they join at once
  (default) or an admin approves. In Entra ID every account of the tenant can use an application unless
  "Assignment required" is on. Other roles come from SCIM teams, or by hand.
- The connection has an address that starts a sign-in, `/api/v1/auth/sso/{connectionUid}/login`, for the tile in Okta
  ("Initiate login URI") or in My Apps. It reads `iss`, `login_hint` and `target_link_uri` (own origin only) and always
  starts a new request: a callback without our state stays refused.
- The provider gives somebody a new address (a marriage, a new company name): the link is by `sub`, so they still get
  in, and their account takes the new address when it is on a verified domain and free.
- The provider gives an old address to a new person: same email, another `sub`. The sign-in is
  refused, or the newcomer would open the account of the person who left. An owner then says which case it is: the
  same person, deleted and created again, and the link is replaced; or somebody else, and the old account gives up the
  address, so that the newcomer gets a new one.
- A contractor needs an invitation, which proves their email. They sign in with their usual method, then confirm
  the link to the connection. The connection alone never creates nor links an account outside its domains.

### 4. What a session opens

- The session records its connection next to `Claims.SignInMethod` (new method `org_oidc`), and keeps it like
  the method: refresh, organization switch, two-factor steps, handoff, mobile app.
- Outside the domain, `OrgGateForSlug` refuses every other organization (403 `SSO_SESSION_LIMITED`), and the
  account routes are refused with a list like `patForbiddenRoutes`: password, passkeys, two-factor, linked
  identities, organization switch and creation, invitations, account export and deletion. A device can still be
  approved, for that organization only: the session it receives has the same limit. The
  email change is refused in `changeOwnEmail`, because it shares `PATCH /auth/me` with harmless fields. The rule is
  evaluated on each request, so losing the domain narrows the open sessions.
- `requiredSsoProviders` accepts `org`, the organization's own connection. `oidc` keeps meaning the server's.

### 5. Managing the accounts of a domain

- A switch per domain, for an owner whose session was opened with the connection. Before turning it on, the
  dashboard shows how many accounts are concerned. It names the members only: the others are a count. Super admins,
  service accounts and demo users are not concerned: not counted, not notified, not refused.
- The list says which members have already signed in with the connection. The others are who would be blocked: a person
  not assigned in the provider, or a shared address such as `ops@acme.com`.
- It applies at once. There is no notice period: it would need reminders, a rule for the accounts created meanwhile, and
  a way to move to another address before the deadline, to protect something the switch does not destroy. Nothing is
  deleted, passwords are kept, and turning it off gives everybody their usual methods back.
- Each concerned account gets one email when it is turned on: which organization manages the domain, that they now sign
  in with its provider, and who to contact. A person who is refused reads the same on the sign-in page.
- From then on, for every account of the domain:
  - A session opened another way is refused, everywhere, including the ones already open
    (403 `SSO_REQUIRED`, with the address of the connection).
  - Password, provider and passkey sign-in, sign-up, password reset and invitations with a password are refused, and
    offer the connection instead.
  - The email cannot be changed by the person, and no account can take an address of the domain by an email change.
  - Existing API tokens keep working, as in the requirement of an organization. Creating one needs an accepted
    session.
- When SCIM removes or deactivates somebody, the sessions of the connection end on every organization, and all their
  sessions when the organization manages the account. Before, `RevokeOrgTokens` only ended those of the organization
  that asks, so a session opened with the connection on another one lived on. The API tokens of the other
  organizations stay.
- Without SCIM, disabling somebody in the provider only blocks their next sign-in, and a session has no maximum length
  by default. So a session opened with the connection ends after the session length of its organization, 7 days
  when none is set, on every organization. The browser then goes through the provider again, without a
  password if the person is still signed in there. Their API tokens keep working until an admin revokes them.
- Provider down: the owners of the organization that manages the domain sign in with a passkey, or a password plus an
  authenticator app. The settings warn when no owner can. When all of them are locked out, a super admin turns the
  switch off, on the hosted service after a new TXT record proves who is asking.
- The connection cannot be deleted while it manages a domain. Deleting the organization releases its domains.

### 6. SCIM on the hosted service

- `available` becomes: self-hosted, or the organization has a verified domain. It decides who can create a token, not
  what a token does: an organization that lost its last domain must still be able to take access away.
- `ProvisionAccount` takes the organization. On the hosted service it accepts an address of its verified domains, or
  somebody who is already a member through an invitation, or who was until SCIM removed them (an invitation cannot let
  those back in). Today it links any verified account and creates one,
  marked verified, for any address: right on a server that belongs to one company, an open door on a shared one.
- Everywhere, it creates no account on a domain that another organization manages.
- On a verified domain, an account whose email is not verified is cleaned then linked, as at sign-in, instead of
  the 409 of today. The rule must be the same on both sides: whichever comes first links the account. A super
  admin keeps the 409: an organization never takes over the account that runs the server.

### 7. The rest

- One settings page, "Identity provider", with the steps in order and the state of each: domain, connection, test,
  required for the members, managed domain, SCIM. The "Single sign-on" and "User provisioning" cards move there.
  Issuer, client ID and redirect URI keep the names the providers use, in every language.
- The page lists the last 20 refused sign-ins with the reason: no email claim, address outside the domains, secret
  refused, issuer or `hd` that does not match, no seat left. The person who is refused sees a short message and a
  reference to give to their administrator, never the details.
- API: with an owner's API token, one can read everything but the secret, add a domain, check it, and remove one that is
  not managed. Terraform can then create the domain and its TXT record together (`solidping_org_domain`, and the same
  in Ansible). Writing the connection and turning the switch on go in `patForbiddenRoutes`: a stolen token could plug
  another provider. Every write goes in `impersonationForbiddenRoutes`.
- Audit: domain verified, lost, managed or released; connection created, tested, changed or deleted; account linked,
  released or given a new address.
- The code that lists how an account signs in from `user_providers` must read the new links too: the access review,
  which auditors read, the account export, and the emails about the sign-in methods.
- Docs: one section per provider (Okta, Entra ID, Google Workspace, Keycloak) with the menus to open and the values to
  paste, and three answers at the top: which setup do I need (server-wide provider for a self-hosted server of one
  company, connection otherwise), what happens when somebody leaves (with and without SCIM), how to get back in when
  the provider is down. A provider behind a firewall cannot be used from the hosted service: say it.
- Routes in `openapi.yaml`. The SCIM page says "not on the hosted service": it changes with step 4.
- `wiki/features/sso.md` and `wiki/database-model/auth.md`.

## Traps

- **Super admins.** A connection never links, signs in nor manages a super admin's account, whatever its domain:
  the provider of a customer would open the whole server. The server's group claims (`super_admin_groups`,
  `org_admin_groups`) never read a token of a connection.
- **`oidc` is not `org_oidc`.** Reusing the method would let the provider of one organization satisfy the
  requirement of another.
- **`CompleteOrgLogin` joins other organizations** by email pattern, and falls back to a personal one. Neither may
  happen in a session limited to one organization.
- **Every way in.** Password, LDAP, passkey, each provider, sign-up, invitation, password reset, device and app
  sign-in, MCP authorization, impersonation. Check the managed domain where a session is used, and not in each
  connector.
- **`OrgGateForSlug` is not enough for a managed domain.** It returns early without an organization, and
  `RequireAuth` skips it on the routes exempt from two-factor. The managed check runs on its own in `RequireAuth`
  (only `GET /auth/me` and logout stay open), in the live updates socket, and in the MCP consent page, which reads
  the session itself (`oauth/authorize.go`).

## Order

1. Verified domains, the connection with its test and its list of refused sign-ins, and sign-in for the accounts of the
   domain. Then the OIDC provider of the server moves onto the same connection.
2. Managed accounts.
3. Contractors, with the session limited to one organization.
4. SCIM on the hosted service.

Until step 3, an account outside the domains is refused by the connection.

## Acceptance criteria

- [x] A provider that asserts an email outside the verified domains opens and creates nothing.
- [x] A Google account with an address of the domain and no `hd` is refused, and so are the shared Microsoft issuers.
- [x] Two connections with the same `sub` open two accounts.
- [x] A server with OIDC set by environment variables, by its configuration file or in the dashboard keeps it after the
      upgrade: same callback, same accounts, same super admins.
- [x] A group claim never makes a super admin through the connection of an organization.
- [x] A test shows the claims and the outcome, and leaves no account, link or session.
- [x] A wrong new secret does not replace the one that works.
- [x] A click on the Okta tile signs in. A callback we did not ask for is refused.
- [x] A new person with the address of somebody who left does not open their account.
- [x] Each refused sign-in appears in the settings with its reason.
- [x] An owner's API token adds and checks a domain, and can write neither the connection nor the switch.
- [x] Verifying a domain changes nothing for its accounts.
- [x] Once managed, an account of the domain that is not a member is refused with a password, GitHub and a
      passkey, on its other organizations too, open sessions included, and gets in with the connection.
- [x] That session opens the other organizations of the account, except those with a requirement it does not meet.
- [x] The session of a contractor opens no other organization and no account route, after a refresh and an
      organization switch too.
- [x] A super admin whose email is on a managed domain is neither managed nor signed in by the connection.
- [x] An account created on the domain without a verified email loses its password and tokens when linked.
- [x] Somebody SCIM removed cannot come back through the connection, and their open sessions end on their other
      organizations too.
- [x] On the hosted service, SCIM refuses an address outside the verified domains that never joined, and no token can
      be created without a verified domain. An organization that lost its last one can still remove people.
- [x] Turning the switch on sends one email to each concerned account, and turning it off lets them sign in with their
      old password again.
- [x] Turning the switch on neither counts, notifies nor blocks a service account.
- [x] Without SCIM, the session of somebody disabled in the provider ends within the session length.
- [x] Provider down: an owner with a passkey gets in, a member does not.
- [x] A domain whose record disappears warns the owners, then stops being managed.
- [x] On the hosted service, an issuer on a private address is refused.
- [x] An E2E test covers the domain, the connection, the switch and a refused password.
- [ ] Run against real Okta, Entra ID and Google Workspace tenants, by following the docs only.

## Answers (2026-12-31)

- The provider already asks for a second factor: a box for the owners, "our provider asks for a second factor",
  satisfies the two-factor requirement of this organization only, for the sessions of the connection. SolidPing cannot
  check it: not every provider sends `amr`.
- No exception to a managed domain, for a shared address or a wall screen. The list of members who never used the
  connection shows them beforehand, a kiosk or API token covers most of them, and an exception is a password that
  outlives the person who knew it.
- A company with several organizations: only the one holding the domain can require the connection. Letting the
  others accept it can wait for a request.
- Somebody with an organization of their own under their work address loses it when they leave, or at once if the
  provider does not know them: a super admin moves the account to another address on request, as today. A managed
  account cannot create an organization.
