---
model: opus
effort: high
pr: own
automerge: false
---

# Someone else's sign-up can set the password of my new account

## Problem
Found by the security scan of 2026-12-31 (finding N6, first reported on 2026-10-12, checked again in the code today).

**Severity: Medium.** **Who can trigger it:** anyone who can reach the sign-up form, without an account. The victim must click the link of a confirmation email.

`Register` (`server/internal/handlers/auth/service.go:3002`) stores the pending sign-up of an address, with the password hash of whoever submitted the form. `ConfirmRegistration` (`:3157`) creates the account from it: that password (`user.PasswordHash = &regHash`), the address marked as verified, and the memberships given by `autoJoinMatchingOrgs`.

The link proves that the reader owns the mailbox. It does not prove that they chose the password. An attacker who submits a victim's address with their own password only needs the victim to click. That is likely when the victim is signing up at the same time: a later sign-up for the same address replaces the pending one, so the last email received is the attacker's. The attacker then signs in to the victim's verified account, with the organizations it joined by its domain.

The rule that a newer sign-up replaces the previous link is deliberate (`specs/done/2026/12/2026-12-25-02-confirm-email-before-sign-in.md`) and stays.

## Proposal
1. Bind the pending sign-up to the browser that submitted it. `Register` returns a random nonce in an `HttpOnly`, `SameSite=Lax` cookie (`Secure` following the connection, like the other cookies) limited to the confirmation route, and stores only its hash in the pending entry. It sets one in every case, including for an address that already has an account, so the answer still reveals nothing.
2. `ConfirmRegistration` with a matching nonce works as today: one click.
3. Without a matching nonce (another browser, another device, or someone else's sign-up), the server creates nothing and answers with a new machine code, for example `REGISTRATION_PASSWORD_REQUIRED`. The page then asks for the password chosen at sign-up, and the request carries it. The account is created only when it matches the stored hash.
4. A wrong password creates nothing and does not use up the link, within a small number of attempts per token (reuse `bumpCounter`, `service.go:3666`). The page explains that somebody else may have used the address, and offers to sign up again, which replaces the pending entry.
5. `web/dash0/src/routes/confirm-registration.$token.tsx`: the password step, in every locale, usable on mobile. Never tell the reader to type a password they did not choose.
6. `POST /auth/confirm-registration`: an optional `password` field and the new error, declared in `server/internal/app/openapi/openapi.yaml`.
7. A pending sign-up created before the upgrade has no nonce hash: it follows the password path.

The invitation path has the same family of problem and stays in `specs/backlog/2026-10-16-20-invite-new-user-pre-account-takeover.md`. Add a line there saying that this half is done, and by which spec.

## Tests
In `server/internal/handlers/auth/pending_registration_test.go`:
- The regression, which fails before the fix: a sign-up for an address by one client, confirmed by another client without the nonce. No account exists afterwards, and nobody can sign in with the first client's password.
- The order that matters: the owner signs up, somebody else signs up for the same address, the owner opens the newest link in their own browser. Refused, no account.
- A wrong password is refused, and the attempts are limited.
- Positive control: same browser, one click, the account exists and can sign in.
- Positive control: another device with the right password, the account exists and can sign in.
- A pending entry without a nonce hash takes the password path.
- `register_anti_enum_test.go`: the answer, its headers and its cookie have the same shape for a taken and a free address.
- Playwright, `web/dash0/e2e/`: confirmation from a second browser context, with the wrong password and then the right one.

## To verify
- That the resent email (`ResendConfirmation`) keeps the nonce of the pending entry.
- That a client which is not a browser (SDK, tests) can confirm with the password alone.

## Open questions
1. Should the confirmation from another device ask for the password chosen at sign-up, or let the reader choose a new one? **Recommended: ask for the one chosen at sign-up.** Letting the reader choose a new one is simpler for them, but it gives an account to whoever opens a forwarded link, and hides from the owner that somebody else used their address.
