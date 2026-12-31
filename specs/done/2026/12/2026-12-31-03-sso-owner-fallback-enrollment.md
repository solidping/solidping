---
model: opus
effort: high
pr: own
automerge: false
---

# An owner's password alone gets past required single sign-on

## Problem
Found by the security scan of 2026-12-31 (finding N1).

**Severity: Medium.** Not released yet: it came with required single sign-on (#1950), after v0.80.0. It should be fixed before v0.81.0 ships.

**Who can trigger it:** someone who knows the password of an owner (or of a super admin) who has no second factor, on a server where local login is on.

When an organization requires single sign-on, `ownerFallback` (`server/internal/handlers/auth/sso_requirement.go:186`) lets an owner or a super admin in with SolidPing's own credentials when the session proved a second factor. It is the way in when the identity provider is down.

A password session of an owner without a second factor is refused with `SSO_REQUIRED`. That refused session can still enroll the missing factor by itself:

- `twoFactorExemptRoutes` (`server/internal/handlers/auth/two_factor_requirement.go:326`) keeps the TOTP setup and confirm routes and the passkey registration routes open.
- `Setup2FA` (`server/internal/handlers/auth/service.go:5660`) asks only for the current password again (`reauthenticateForFactor`, `factor_reauth.go:257`), which this caller knows. Passkey registration uses the same proof.
- `Confirm2FA` ends with `raiseEnrollingSession` (`totp_step_up.go:23`), which marks the same session as having proved a second factor.

The session then satisfies `ownerFallback`: full owner access to the organization, with only the password. The scan confirmed it with a throwaway Go test: `403 SSO_REQUIRED` before the enrollment, `200` after it.

The documentation promises the opposite (`web/docs/docs/configuration/authentication.md`, "Requiring single sign-on"): "A password alone is not enough", and "set one up before you need it". The original spec (`specs/done/2026/12/2026-12-30-02-org-enforced-sso.md`) did not consider an enrollment from a refused session.

## Proposal
1. Add one check in `server/internal/handlers/auth/sso_requirement.go`: a session may not add a factor to an account that is an owner of at least one organization requiring single sign-on, or a super admin while at least one organization requires it, unless the session's sign-in method is one such an organization accepts, or the session already satisfies `ownerFallback` (an earlier factor was proved in it).
   - When the account owns several organizations with different requirements, the session must be accepted by every one of them. Otherwise the provider accepted by one organization would open another.
   - A failed read refuses, like `ssoGate`.
2. Call it when the enrollment starts and again when it finishes: `Setup2FA` and `Confirm2FA`, `PasskeyService.BeginRegistration` and `FinishRegistration` (`passkey_service.go:197`, `:248`). The requirement may be turned on between the two steps.
3. Answer `403` with the existing code `SSO_REQUIRED` and a message that says to sign in with the provider first. Keep the enrollment routes in `twoFactorExemptRoutes`: a member who is not concerned by the rule still needs them.
4. A factor enrolled before the requirement, or from a single sign-on session, keeps working as the fallback. An owner with no factor while the identity provider is down stays locked out, as documented.
5. dash0's security page: show the refusal as a message with the "sign in with the provider" action already used by `sso-required.tsx`, not as a generic error.
6. Documentation: one sentence in "Requiring single sign-on" saying that the second factor of an owner must be set up from a single sign-on session. Declare the new `403` in `server/internal/app/openapi/openapi.yaml` for the four routes.

## Tests
In `server/internal/handlers/auth/sso_requirement_test.go`:
- The regression, which fails before the fix: an owner without a factor signs in with a password to an organization that requires OIDC. TOTP setup answers `SSO_REQUIRED`, the account has no factor, and the organization still refuses the session.
- The same with a passkey registration.
- The same for a super admin who is not a member of the organization.
- Setup done before the requirement is turned on, confirm after it: refused.
- An owner of two organizations requiring different providers: a session of one provider only is refused.
- Positive control: the owner enrolls TOTP from an `oidc` session, then signs in with password and code, and gets in.
- Positive control: an owner with a factor enrolled before the requirement still gets in with password and code.
- Positive control: a plain member, and an owner of an organization without the requirement, still enroll from a password session.

## To verify
- Other routes that add a sign-in factor or a sign-in identity from a session (`ReauthenticateForFactor`, `factor_reauth.go:269`): linking an identity does not satisfy `ownerFallback` today, so no change is expected there. Confirm it.
- Whether an administrator route can set a user's TOTP or passkey. If so, it is not concerned by this rule.
