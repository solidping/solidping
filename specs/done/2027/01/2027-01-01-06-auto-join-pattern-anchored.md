---
model: opus
effort: medium
pr: own
automerge: false
---

# An auto-join pattern without an end anchor lets other domains in

## Problem

Found by the security scan of 2027-01-01 (finding L1-autojoin, first reported 2026-10-11).

**Severity: Low.** An administrator must have saved a pattern without `$`. Anybody can then use it.

An organization can let in the people whose address matches a pattern (`registration.email_pattern`). The match is done with `MatchString`, which accepts a match anywhere in the address (`server/internal/handlers/auth/service.go:3460`, `join_policy.go:730`). A pattern such as `.+@acme\.com` therefore also accepts an address on a longer domain that starts with `acme.com.`, which anyone can register. `validateAutoJoinRegex` (`autojoin_regex.go:97`) refuses patterns that are too broad but accepts this one, and its own tests list it as allowed (`autojoin_regex_test.go:20`).

**Impact:** an outsider with a verified address on such a domain becomes a member of the organization, with its join role. The examples in the dashboard and in the docs have the `$`.

The pattern that says who may sign up on the instance (`auth.registration_email_pattern`, `service.go:3175`) is matched the same way.

## Proposal

1. At both places where the auto-join pattern is used, compile it through one shared helper that adds the end: `(?:` + pattern + `)\z`. Patterns already saved become safe without a migration.
2. Leave the start open. A pattern that only gives the domain, such as `@acme\.com$`, is the form used in the docs, and only the end decides the domain.
3. `validateAutoJoinRegex` tests its probes with the same helper, so that it judges what is really matched.
4. Leave the sign-up pattern of the instance as it is (`service.go:3189`): operators open the sign-up to everybody with a short pattern such as `@`, which an added end would break. Say in the docs that it needs a `$` to hold people to a domain.
5. dash0 tests the pattern against a sample address (`web/dash0/src/routes/orgs/$org/organization.settings.tsx:327`): same rule, so that the preview tells the truth.
6. Docs: say that the pattern must match up to the end of the address.

## Tests

- `server/internal/handlers/auth/autojoin_regex_test.go`, on the helper: `.+@acme\.com` and `@acme\.com` refuse an address on `acme.com.evilco.example`. Fails before the fix. So does a pattern with an alternative, `@acme\.com|@acme\.org`.
- Positive controls: the same patterns accept `alice@acme.com`, and so do `@acme\.com$` and `^.+@acme\.com$`.
- `join_policy_test.go` and the confirmation of a sign-up (`autoJoinMatchingOrgs`): a verified address on the longer domain does not join, an address on the domain does.
- The sign-up pattern of the instance still accepts everybody with `@`.

## To verify

- A pattern that ends in the middle of an address on purpose, such as `@acme\.` for every country of a company, stops matching. Mention it in the pull request: it also let other domains in.
