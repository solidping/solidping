---
model: opus
effort: xhigh
pr: org-enforced-sso
automerge: false
---

# Let an organization require its members to sign in with its identity provider

Issue: solidping/solidping#1912 (first half; SCIM is the second).
Split out of `specs/backlog/2026-09-23-03-org-enforced-sso-provider.md`.

## Problem

Sign-in methods are global: whichever one a user has opens every organization they belong to.
When the identity provider (IdP) disables someone, they keep their access through a password or
another linked provider.

## Decisions (2026-12-30)

- Providers that can be required: OIDC, SAML and LDAP, the ones configured on the server. Google
  and Microsoft later: they need a check of the domain or tenant, not only of the provider type.
- IdP down: owners and super admins can sign in with a passkey, or a password plus TOTP.
- API tokens and OAuth grants already issued keep working. Creating one needs an accepted session.
- The setting applies at once, open sessions included.
- It can only be turned on from a session opened with a listed provider.
- No migration and no plan gate.

## Proposal

1. Org parameter `auth.required_sso_providers`, a comma-separated list; absent means any method.
2. `requiredSsoProviders`, `availableSsoProviders` and `ownersWithSsoFallback` in the org settings
   API; `requiredSsoProviders` in PATCH.
3. The session records how it was opened (`Claims.SignInMethod`, refresh token property
   `sign_in_method`) and keeps it across refresh, organization switch, two-factor steps and the
   sign-in handoff. Older sessions fall back on `created_with`.
4. `OrgGateForSlug` runs the SSO gate, then the two-factor gate, and refuses on a read error.
5. Codes: 403 `SSO_REQUIRED`, 403 `SSO_REQUIRED_FOR_TOKEN`, 409 `SSO_REQUIRED_FOR_ACTOR`.
6. Dashboard: a card in the organization settings, and the `/sso-required` screen.
7. Password reset emails name the organizations that will still ask for the provider.
8. Audit events `org.sso_requirement.enabled` and `.disabled`.

## Acceptance criteria

- [x] A session opened with a password, GitHub or any unlisted method is refused on the org only.
- [x] The same session is refused after a refresh and after an organization switch.
- [x] An owner with a password and TOTP, or a passkey, gets in; an admin does not.
- [x] An existing API token works; a new one cannot be created from a refused session, for the
      organization itself or from another one.
- [x] An E2E test goes from a refused password session through the provider and back in.
