---
model: opus
effort: medium
pr: own
automerge: false
---

# The dashboard still accepts a session from the address of the page

## Problem

Found by the security scan of 2027-01-02 (finding T4, first reported 2026-10-13).

**Severity: Low.** Anybody who gets a signed-in user to open a link can trigger it.

At each page load, `web/dash0/src/main.tsx:64` reads a session from the query string (`parseOAuthHandoff`, `web/dash0/src/lib/oauth-handoff.ts:40`) and stores it in place of the current one. Nothing checks that this browser started a sign-in.

**Impact:** somebody can replace the session of a person with one of their own account. What the person enters next, such as a check secret or a channel, is then saved in that other account.

Sign-ins no longer use this. They redirect to `/auth/complete` with a one-time code since September 2026 (#439). The module was kept for one release, for the time of a rolling update, and is marked `TODO(remove after next release)`.

## Proposal

1. Delete `web/dash0/src/lib/oauth-handoff.ts` and its test, and the block that calls it in `web/dash0/src/main.tsx`.
2. Remove the old parameters from the address at load without reading them, so that an old link leaves no token in the history. Keep this in `main.tsx`, before the router mounts.
3. Keep the redaction of these parameters in `web/dash0/src/lib/analytics-redaction.ts`: old links still exist.
4. Correct the comments that point to the removed module (`confirm-registration-handoff.test.ts`, `login-destination.ts`).

## Tests

- Playwright, in `web/dash0/e2e/session-continuity.spec.ts`: a signed-in user opens a dashboard address that carries the old parameters with the session of another account. The session stays theirs, and the parameters are gone from the address. Fails before the fix.
- Same file: without a session, the same address leads to the login page.
- Positive control: a sign-in through a provider still opens the dashboard on the page asked for, through `/auth/complete`. The tests of `auth-handoff.ts` pass unchanged.

## To verify

- No server code still writes these parameters. A search of `server/internal` only finds the one that hides them (`scrub/scrub.go`).
