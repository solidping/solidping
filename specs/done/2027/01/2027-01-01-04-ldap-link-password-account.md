---
model: opus
effort: medium
pr: own
automerge: false
---

# An LDAP sign-in by username takes over the local account that has the same email

## Problem

Found by the security scan of 2027-01-01 (finding L2-LDAP, first reported 2026-10-11).

**Severity: Medium.** LDAP must be on, with a filter that finds people by something else than their email (`uid`, `sAMAccountName`).

On the first LDAP sign-in of a directory entry, `findOrCreateLDAPUser` (`server/internal/handlers/auth/ldap_service.go:442`) looks for an account with the address in the entry's `mail` attribute, and links it, whatever that account is. It can have a local password, or be a super admin.

The code says this cannot happen. The test `TestLogin_LDAPLinksExistingPasswordlessUserByEmail` (`ldap_service_test.go:488`) is written for accounts without a password, and its comment states "a user with a local password never reaches this code path at all". That holds when the person types an email: `checkLoginCredentials` (`service.go:1004`) finds the account and stops at its local password. It does not hold when they type a directory name that SolidPing does not know: no account is found, the directory accepts the password, and the account is found by `mail` afterwards.

**Who can trigger it:** a person of the directory who can change their own `mail` attribute, or who manages entries without being an administrator of SolidPing.

**Impact:** they sign in as the account with that address, with all its organizations. An account with a second factor still asks for it.

## Proposal

1. In `findOrCreateLDAPUser`, before creating the link to an account found by email, refuse when the account has a local password or is a super admin. Service accounts are refused too, if they are not already.
2. Accounts without a password keep being linked by email: it is how people move from another sign-in to LDAP, and it is tested.
3. An existing link (`GetUserProviderByProviderID` on the DN) is not touched: people already linked keep signing in.
4. The refusal answers like a wrong password, so that it does not say that the address has an account. It logs a warning with the user UID and the way out, without the address.
5. Way out for somebody who has both: sign in with the local password, as today. An operator who wants the directory to take over removes the local password first. Document it in the LDAP section of `web/docs/docs/configuration/authentication.md`, with the advice to keep `mail` read-only for the people of the directory.
6. Correct the comments of `authenticateViaLDAP` (`:350`) and of the test.

## Tests

- `server/internal/handlers/auth/ldap_service_test.go`:
  - an account with a local password, a directory entry with the same `mail` and another name, sign-in with that name and the directory password: refused, and no LDAP link is created. Fails before the fix.
  - the same with a super admin without a password.
  - positive controls: an account without a password is still linked, and a directory entry with an unused address still creates its account.
  - an account with a local password that was linked before the fix still signs in through LDAP.
  - the answer is the same as for a wrong directory password.

## To verify

- How to recognize a super admin and a service account at this point (`refuseServiceAccount` runs in `checkLoginCredentials`, before the directory is asked).
- Whether an operator has a supported way to remove the local password of an account. If not, document the existing link as the only path, and do not add one here.
