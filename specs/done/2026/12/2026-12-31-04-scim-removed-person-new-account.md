---
model: opus
effort: high
pr: own
automerge: false
---

# A person removed over SCIM can come back with another account

## Problem
Found by the security scan of 2026-12-31 (finding N2).

**Severity: Medium** (low likelihood). Not released yet: it came with SCIM (#1951), after v0.80.0. It should be fixed before v0.81.0 ships.

**Who can trigger it:** a person the identity provider deactivated or deleted, who still receives mail at an address the organization accepts. The organization has an email pattern, or an admin invites or approves the person without knowing.

`CheckNotDeprovisioned` (`server/internal/db/scim.go:27`) refuses a membership to somebody the identity provider removed. It looks the SCIM record up by account UID only (`GetSCIMUserByAccount`). A new account has a new UID, so the check finds nothing:

- The person deletes their own account (`server/internal/handlers/auth/account_delete.go`, `db.AnonymizeUser` in `server/internal/db/useranonymize.go:30`), then signs up again with the same address.
- Or they sign up with a variant of the address that reaches the same mailbox (a `+tag`) and also matches the email pattern.

`autoJoinMatchingOrgs` (`server/internal/handlers/auth/service.go:3308`) then makes the new account a member with the `user` role. The scan confirmed both cases with a throwaway Go test; the unchanged account is refused, as expected.

The documentation says the opposite (`web/docs/docs/configuration/scim.md`): a removed person "cannot come back through an invitation, a membership request, the email pattern or a linked Slack workspace".

## Proposal
1. Make the check also compare addresses. It refuses when a deprovisioned record of the organization (`SCIMUser.Deprovisioned()`, `server/internal/db/models/`) names the candidate's address through any of:
   - the record's `user_name`, when it is an address,
   - the email stored in its `attributes`,
   - the address the linked account had when it was removed.
2. Compare a normalized form on both sides: trimmed, lower case, without the `+tag` of the local part. Put it in one helper. Do not strip dots: that is specific to one provider and would confuse two people elsewhere.
3. Keep the account's address on the record: `AnonymizeUser` rewrites the account's email, so it is lost after a deletion. Store the normalized addresses in the record when it is created and refreshed, in a column that can be indexed, or in a small table when a record needs several. Add the migration for both engines (`071_v0_81_0` is not in a tag today: check with the command in `AGENTS.md`, step 4b, and add the next number if it is by then). Backfill the existing records from the linked account.
4. Change the signature so a caller cannot forget the address: `CheckNotDeprovisioned(ctx, svc, orgUID, user)` with the user instead of its UID. Update every caller:
   - `server/internal/handlers/auth/service.go:3359` and `:4769`
   - `server/internal/handlers/auth/membership_requests.go:69` and `:257`
   - `server/internal/handlers/auth/scim_access.go:28`
   - `server/internal/handlers/auth/join_policy.go:424` and `:598`
   - `server/internal/handlers/members/service.go:308`
5. An active record always wins: when the identity provider provisions the person again, with the same or a new account, the address is no longer refused. A person deleted and then created again in the identity provider has two records: the active one decides.
6. A read error keeps refusing, as today.

## Tests
- `server/internal/app/scim_api_test.go`, next to `TestSCIMRemovedPersonCannotSignBackIn`, the regressions, which fail before the fix:
  - the removed person deletes their account, signs up again with the same address and confirms it: not a member;
  - the removed person signs up with a `+tag` variant that matches the pattern: not a member;
  - the same new account is refused through an invitation, a membership request and an admin adding a member.
- Different case in the address: refused.
- Positive control: another person whose address matches the pattern still joins on their own.
- Positive control: the identity provider activates the person again, and the new account becomes a member.
- Another organization with the same pattern and no SCIM record still accepts the person.
- `server/internal/db/dbcontract/scim.go`: the lookup by address on both engines, and the backfill.

## To verify
- What `userName` and the email attribute contain for the supported identity providers. An opaque `userName` must be ignored by the comparison.
- That the privacy text on account deletion stays right: the organization's record keeps the address its identity provider sent, as it does today with `user_name`.
