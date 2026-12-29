---
model: opus
effort: medium
pr: own
---

# Turning on TOTP lets the user's other password-only sessions through the organization's 2FA rule

## Problem

Found by the security scan of 2026-12-29 (finding N4).

**Severity: Low.** Triggered by someone who already holds a session of a member, opened without a second factor (a stolen or forgotten session).

An organization can require two-factor authentication. The gate refuses a member who has no second factor, and asks a passkey-only member to prove the passkey on this session (spec 2026-12-20-02). For a member with TOTP it accepts every session: `twoFactorGate` (`server/internal/handlers/auth/two_factor_requirement.go:185`) and `TwoFactorGateForSlug` return early on `user.TOTPEnabled`, without looking at the session's `MFA` claim.

The comment on `twoFactorGate` says such a session proved the code, or was opened before enrollment "from a session the gate already let in". That holds for the session that enrolls, not for the user's other sessions:

1. Somebody else has a password-only session of the member. The organization requires 2FA, so the gate refuses that session.
2. The member does what they are asked and turns on TOTP.
3. The gate now accepts the other session, which never proved any factor.

`Confirm2FA` (`server/internal/handlers/auth/service.go`) does not end the other sessions, while a password change and an email change do (`revokeRefreshTokensForUserExcept`, `service.go:3851`, `email_change.go:200`). So enrolling, which a member may do because they suspect a stolen session, opens the organization to that session.

## Proposal

1. `Confirm2FA`: once TOTP is on, end the user's other sessions with `revokeRefreshTokensForUserExcept`, keeping the one that enrolled. Pass its refresh token UID the way the password change does. Say it in the confirmation screen and in the notification email.
2. Mark the enrolling session as having proved a second factor: the code was just checked. Its refresh row and its new access token carry `MFA`.
3. The access tokens of the ended sessions live until they expire. In the gate, stop accepting a TOTP user whose interactive session has no `MFA` claim: refuse it with the step-up code, as for a passkey, and let the user enter the TOTP code to raise the session. If sessions opened before spec 2026-12-20-02 have no claim, they go through that step-up once.
4. Registering a first passkey in the same situation: the gate already asks the other sessions for the passkey, so nothing changes there.
5. Correct the comment on `twoFactorGate`, and the case of `TestTwoFactorGateForSlugEdges` that accepts a TOTP user with empty claims.
6. Docs: `web/docs/docs/configuration/authentication.md`, section "Requiring two-factor authentication".

## Tests

- `server/internal/handlers/auth`: two password sessions of one member, organization requiring 2FA. The first enrolls TOTP. The second is refused by the gate, and its refresh token no longer works. Fails before the fix.
- Positive controls: the enrolling session keeps working, before and after a refresh; a new sign-in with password and code gets in; a personal access token, an MCP token and an impersonation token keep their current rule.
- An organization that does not require 2FA: the other sessions are still ended by the enrollment.
- The step-up with a TOTP code raises a session, spends the same attempt budget as the sign-in, and refuses a code already used.
