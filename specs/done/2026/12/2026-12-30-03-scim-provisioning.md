---
model: opus
effort: xhigh
pr: scim-provisioning
automerge: false
---

# Let an identity provider manage the members and the teams of an organization (SCIM)

Issue: solidping/solidping#1912 (second half; the first is
`2026-12-30-02-org-enforced-sso.md`). Moved from
`specs/backlog/2026-09-23-03-org-enforced-sso-provider.md`.

## Problem

Members only change when someone signs in or when an admin edits them. A person disabled in the
identity provider (IdP) stays a member, keeps their seat, and their API tokens keep working.

## Decisions (2026-12-30)

- Self-hosted only, free. The hosted service first needs an IdP per org and verified domains:
  without them an org could link to itself the account of anybody.
- Hand-written, no library: the protocol surface is small and the behavior of Okta and Entra
  decides most of it.
- A SCIM user is an identity record of the org (`scim_users`) linked to an account by verified
  email. Members who joined before are linked on the first sync.
- SCIM never changes the email, name or password of an account, and never deletes one.
- A group is a team. Its name and members are read-only in SolidPing; an admin chooses its rights
  and the role it gives (`viewer`, `user`, `admin`, never `owner`).
- A role given by hand is raised, never lowered. An owner is never touched.
- The person SCIM removed is refused by every way back in (invitation, membership request, email
  pattern, Slack workspace, OIDC groups) until SCIM sends them again.
- A deactivated person leaves every team, the managed ones included. Okta does not send the removal from a
  group when it also takes the application away, and sends the groups again when the person comes back.
- On-call schedules and escalation policies are not edited: the admins get an email naming those
  that still count on the person.
- Removing the last owner or admin is refused, with an email to the owners (one a day).
- Disconnecting leaves members and teams in place, managed by hand, and forgets the removed people.
- The protocol routes are not in `openapi.yaml`; the owner routes are.

## Proposal

1. Migration 071: `scim_connections`, `scim_users`, and `scim_managed`, `scim_external_id`,
   `scim_role` on `teams`.
2. `GET` / `DELETE /orgs/:org/scim` and `POST /orgs/:org/scim/token`, owner only. The token is
   hashed, shown once and valid for the SCIM routes only.
3. `/orgs/:org/scim/v2`: `Users`, `Groups`, `ServiceProviderConfig`, `ResourceTypes`, `Schemas`;
   filters with `eq` and `and`; `PATCH` operations in any case; `excludedAttributes=members`.
4. Dashboard: a card in the organization settings, and the managed teams.
5. Audit events `org.scim.token_created` and `org.scim.disconnected`, and `source: scim` on the
   member and team events.
6. Docs page `configuration/scim.md` for Okta and Entra ID.

## Acceptance criteria

- [x] Create, deactivate, reactivate and delete a user, through PUT and PATCH as Okta and Entra send them.
- [x] A deactivated person loses the membership, the teams and the tokens at once, and cannot rejoin.
- [x] Removing the last owner is refused and the owners are told.
- [x] Removing someone who is on call tells the admins.
- [x] Run against a real Okta organization (2026-12-30): create, update, deactivate, reactivate, push, rename and leave a group.
- [ ] Run against a real Entra ID tenant and its SCIM validator.
