---
model: opus
effort: xhigh
---

# An organization cannot require its own SSO, nor manage its members from its identity provider (SCIM)

**Status:** backlog. Split out of
`specs/todos/2026-09-23-02-password-reset-for-sso-users.md`, which makes password
reset always available to SSO-only users. Once that lands, any member can give
themselves a password, so an org that wants "SSO only" has no way to get it.

Two parts, to ship in this order:

1. **Enforced SSO**: members can only enter the org through its provider.
2. **SCIM**: the identity provider (IdP) creates and removes the members (added 2026-12-24).

Part 2 starts right after part 1 (decided on 2026-12-30), tested with a real Okta tenant.

## Part 1: enforced SSO

Done in `specs/done/2026/12/2026-12-30-02-org-enforced-sso.md`.

## Part 2: SCIM provisioning

### Problem

Members only change when someone signs in or when an admin edits them. A person
disabled in the IdP stays a member, keeps their seat, and their API tokens keep
working until an admin removes them. Enforced SSO blocks their next sign-in, not
the rest. SCIM 2.0 (RFC 7643, RFC 7644) is what Okta and Microsoft Entra ID use
to push these changes without a sign-in.

### Proposal

- **Scope**: one SCIM connection per org, with its own base URL
  (`/api/v1/orgs/{org}/scim/v2`) and its own bearer token: created and revoked by
  an owner, shown once, stored hashed, valid for the SCIM routes only.
- **Self-hosted first.** Free, like every feature: no plan gate.
- **Endpoints**: `Users` and `Groups` (list, get, create, PUT, PATCH, delete),
  `ServiceProviderConfig`, `ResourceTypes`, `Schemas`. Filters: `eq` and `and` on
  `userName`, `externalId`, `emails[type eq "work"]` and `displayName`. No bulk, no
  sorting. PATCH accepts `Add` / `Replace` / `Remove` in any case. Group reads
  honor `excludedAttributes=members`.
- **Users are memberships.** A SCIM user is an identity record of the org
  (`externalId`, `userName`, `active`) linked to a `users` row. It outlives the
  membership, because a deactivated user must still be returned by the API.
  - Create: add the member with the `user` role, within the seat limit.
  - `active=false` or DELETE: remove the membership, never the global account,
    which can belong to other orgs. `active=true` puts the member back.
  - SCIM never changes the email, name or password of a global account.
- **Groups are teams** (`teams`, `team_members`). A team managed by SCIM is
  read-only in the dashboard. An optional group-to-role mapping grants `viewer`,
  `user` or `admin`, never `owner`, with a new `role_source` value next to
  `oidc_group`: a role given by hand is never changed.
- **Audit**: each change goes through the existing `member.*` and `team.*` events,
  with SCIM as the actor.

### Traps (checked in the code on 2026-12-24)

- **Rejoining.** `JoinOrgViaLogin` lets a non-member back in through a pending
  invitation, the linked Slack workspace or the email pattern. A person SCIM
  deactivated must be refused by all three, with no membership request filed.
- **On-call.** `RemoveOrganizationMember` deletes the person's contacts and
  notification routes, but does not touch on-call rosters or escalation targets.
  An unattended removal can leave a shift nobody answers: notify the admins with
  the list of schedules and policies that still name the person.
- **Leftovers.** The same function leaves `team_members` rows and API tokens in
  place. They are inert without a membership and come back to life with it:
  delete the first and revoke the second on a SCIM removal, and evict the PAT
  cache (`pat_cache.go`, 5 minutes) so that access ends at once.
- **Last owner or admin.** `members.RemoveMember` refuses to remove them. SCIM must
  answer an explicit error and notify the owners, not report a success.

### Hosted version (solidping.io)

Not possible as is: OIDC, SAML and LDAP are configured once for the whole server.
It first needs an IdP per org and verified domains. Without a verified domain, an
org could provision, and so link to itself, the account of anybody.

### Acceptance

- Run against real Okta and Entra ID tenants, plus the Entra SCIM validator.
- Deactivate, then sign in with every other method: the person stays out.
- Deactivating someone who is on call notifies the admins.
- Removing the last owner is refused.
- Every route is in `openapi.yaml`, and a docs page covers the Okta and Entra setup.

### Open questions

- Library or hand-written? `elimity-com/scim` (Go, MIT) covers CRUD, PATCH and the
  discovery endpoints, not bulk or sorting. Check its maintenance and its PATCH
  behavior with Entra before choosing.
- Decided on 2026-12-30: members who joined before SCIM are linked automatically by
  verified email on the first sync.
- Being listed in the Entra gallery needs OAuth client credentials instead of a
  long-lived token. A non-gallery app accepts the token, which is enough to start.

References: [Entra ID SCIM requirements](https://learn.microsoft.com/en-us/Entra/Identity/app-provisioning/use-scim-to-provision-users-and-groups),
[RFC 7644](https://www.rfc-editor.org/rfc/rfc7644).
