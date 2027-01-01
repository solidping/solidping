---
model: opus
effort: high
pr: own
automerge: false
---

# Nothing limits the number of wrong passwords tried on one account

## Problem

Found by the security scan of 2027-01-01 (finding N7, first reported 2026-10-12).

**Severity: Medium.** Anyone who can reach the sign-in page can trigger it, without an account.

`Login` (`server/internal/handlers/auth/service.go:938`) checks the password as often as it is asked. The other secrets a person types have a budget: the second factor (`bumpTwoFAAttemptCounter`, `:6008`), the current password (`bumpChangePasswordCounter`, `:3972`), the password reset, the unlock of a status page. The password itself has none.

What exists does not replace it:

- The request limit per address (`server/internal/middleware/ratelimit.go:291`) is made for normal traffic. A caller who sends an unverified bearer token with each request gets a separate allowance per token, up to `TokenBucketsPerIP` of them.
- `recordLoginFailed` only folds the audit rows.

**Impact:** slow, unlimited guessing on a chosen account, from one address or many. An account with a second factor is still protected by it. With LDAP on, each guess on an account without a local password also reaches the directory, where it can lock the person's directory account.

## Proposal

1. Count the failed sign-ins with `db.BumpGlobalCounter`, as the other budgets do, under two keys:
   - the account and the client address: 10 in 15 minutes;
   - the account alone: 100 in 1 hour, against guesses spread over many addresses.
2. The account is the user UID when the identifier resolves to one, so that an email and a username share a budget. Otherwise it is a hash of the normalized identifier. An unknown identifier gets the same answers as a known one.
3. The client address comes from `base.ExtractTrustedClientIP`, never from a raw header (see `specs/done/2026/12/2026-12-31-07-spoofable-ip-attempt-limits.md`).
4. Count before checking the password, so that parallel guesses each spend one, and give the attempt back when the password is right, as the status page unlock does (`statuspages/password.go:180`). The global counters have no way to take one back yet: add it next to `BumpGlobalCounter` (`server/internal/db/service.go:1229`), for both databases, with the same serialization. A right password over the budget is refused too, otherwise the limit still tells which guess was right.
5. Over the budget: `429` with `Retry-After` (`ErrRateLimited`, already mapped in `handler.go`), before the password hash and before the directory. One audit event when a budget runs out, not one per attempt.
6. A completed password reset clears both counters of the account. Passkeys, single sign-on and open sessions are not affected.
7. dash0 and the CLI show "too many attempts, try again in N minutes", with the link to reset the password.
8. `web/docs/docs/configuration/authentication.md`: the two limits, and the need for `SP_SERVER_RATE_LIMITING_TRUSTED_PROXIES` behind a proxy.

## Tests

- `server/internal/handlers/auth`:
  - the 11th wrong password from one address is refused with `ErrRateLimited`, and so is the right password after it. Fails before the fix.
  - positive control: 9 wrong passwords then the right one signs in, and the next attempts start from a full budget.
  - from another address, the right password still signs in after the first budget ran out.
  - 101 wrong passwords from different addresses: the account budget refuses.
  - email and username share a budget. An unknown identifier is refused at the same count, with the same body.
  - 20 parallel wrong passwords: at most 10 are checked.
  - LDAP: over the budget, the fake directory receives no bind.
  - a password reset clears the counters.
- `server/internal/app`: the answer is `429` with `Retry-After`, and a changing `X-Forwarded-For` from an undeclared proxy gives no fresh budget.
- `web/dash0/e2e`: the message on the sign-in page. The suites sign in many times as the same user: check that they stay under the limit.

## Resolved open questions

1. **May somebody block the password sign-in of a colleague by spending the account budget on purpose?** Yes, accept it: keep the account budget (100 failed sign-ins in 1 hour), which blocks the password sign-in for at most 1 hour and only with guesses from several addresses. (Corrected during the implementation: the address budget reopens every 15 minutes, so about 3 addresses guessing for an hour are enough, not 10.) The password reset, passkeys and single sign-on must keep working for that person. (autopilot: recommended answer)
2. **With LDAP on, does a local account that signs in by username get its attempts back after a right password or a password reset?** No, not on the count kept on the spelling of the username. Its owner chose that username, and the same name can be somebody else's entry in the directory: refilling the count would give more guesses on that entry. Signing in with the email works at once, otherwise the person waits for the window to end (15 minutes or 1 hour). Documented as an exception in `web/docs/docs/configuration/authentication.md` and `wiki/api-specification/auth.md`. (autopilot: recommended answer)
