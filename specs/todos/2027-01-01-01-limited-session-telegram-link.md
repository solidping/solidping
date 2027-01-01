---
model: opus
effort: high
pr: own
---

# A single sign-on session limited to one organization can link a Telegram account that signs in to the whole account

## Problem

From security advisory GHSA-247m-xrhw-r5jc.

**Severity: High.** Affects v0.81.0, the first release with an identity provider per organization (#1970).

A member whose address is outside the domains of an organization gets a *limited* session from its identity provider: it opens that organization only, because whoever runs the provider can sign in as that person there. The session can still link a Telegram account. With Sign in with Telegram on, a linked Telegram account signs in to the account without any limit, so it reaches every other organization of the person.

**Who can trigger it:** whoever controls the identity provider of an organization, against a member from outside its domains, when all of this is true:

- the instance has Sign in with Telegram on (`SP_TELEGRAM_LOGIN_ENABLED`, off by default);
- the member confirmed the link between their account and the provider;
- the account has no password. With one, the link asks for it and is refused.

A second factor is still asked at the Telegram sign-in, managed accounts are refused already, and the person gets an email about the new Telegram account.

**Where:**

- `server/internal/handlers/auth/sso_limit.go:191`: `limitedOrgForbiddenRoutes` holds only `ImpersonationPatternDiscordLink`, "a Discord identity signs in to all of it". `ImpersonationPatternTelegramLink` is missing. It is in both sibling lists: `impersonation_guard.go:134` and `pat_guard.go:112`.
- `server/internal/handlers/usernotifications/telegram.go:111`: with `LoginActive()`, the link asks `ReauthenticateForFactor`. For an account without a password that is a sign-in less than 10 minutes old (`auth/factor_reauth.go:215`), which the limited sign-in itself is.
- `server/internal/handlers/auth/telegram_service.go` (`HandleCallback`): the sign-in with the linked account goes through `CompleteOrgLogin`, with no limit.

Verified with a temporary test on d40b45613. Control: with a password on the account, the link is refused.

## Proposal

1. `auth/sso_limit.go`: add `{POST, ImpersonationPatternTelegramLink}` to `limitedOrgForbiddenRoutes`, and update its comment. Refuse it whether Sign in with Telegram is on or off: a contact linked while it is off becomes a way to sign in the day it is turned on.
2. Second barrier, so that the next route missing from the list is not enough: `reauthenticateForFactor` (`auth/factor_reauth.go:265`) refuses a limited session with `ErrSSOSessionLimited`, before the password is looked at. It is the one check that every route adding a sign-in factor goes through. Reuse `refuseLimitedChange` (`sso_limit.go:286`).
3. The handlers that answer its errors (`WriteReauthError`) give `403 SSO_SESSION_LIMITED` for it, like the other refusals of a limited session.
4. dash0: where the Telegram link is offered, a limited session gets the same treatment as the Discord link today.
5. `wiki/features/sso-connections.md`: list the Telegram link with what a limited session cannot do.
6. The pull request description says what to do after upgrading: on an instance that ran v0.81.0 with both features on, people who sign in through the provider of an organization that does not manage their account check the Telegram account in their notification settings, and remove one they do not know.

## Tests

- `server/internal/app/sso_contractor_api_test.go`, next to `TestSSOLimitedSession`, with Sign in with Telegram on and a member without a password:
  - the limited session is refused the Telegram link with `SSO_SESSION_LIMITED`, and no link token is stored. Fails before the fix.
  - the same with Sign in with Telegram off.
  - positive control: a recent session of the same person opened another way still gets the link.
- `server/internal/handlers/auth`: a table test over the three lists. Every route that links an identity in `impersonationForbiddenRoutes` and `patForbiddenRoutes` is refused to a limited session (`IsLimitedSessionRoute` is false). Fails before the fix on Telegram, and its control is that Discord passes.
- `server/internal/handlers/auth`: `ReauthenticateForFactor` refuses a limited session, for an account with and without a password, and spends no password attempt. A normal recent session passes.

## To verify

- The claims of the caller are reachable from `reauthenticateForFactor` through the context, as `callerAuthTime` does.
- No route that a limited session is meant to use goes through `reauthenticateForFactor`. `limitedAccountRoutes` (`sso_limit.go:154`) has the second-factor step-up, which should not.
