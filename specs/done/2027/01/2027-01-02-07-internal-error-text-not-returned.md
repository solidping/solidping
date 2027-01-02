---
model: opus
effort: medium
pr: own
automerge: false
---

# The text of internal errors is returned to the client

## Problem

Found by the security scan of 2027-01-02 (finding L1, first reported 2026-10-11).

**Severity: Low.** Anybody who can make a request fail with a `500` can read it, on public routes too.

`writeJSONError` (`server/internal/handlers/base/base.go:349`) puts the text of the error in the `detail` field of the answer. Its comment says "in development mode", but nothing checks the mode. `WriteInternalError` (`base.go:419`) goes through it for every unexpected error, from more than 200 places.

**Impact:** the text of a database, file or network error can name tables, columns, paths and internal addresses. #1986 removed it from the `503` answers for that reason ("the text of a connection error holds the address of the database"), and the `500` answers kept it.

The error is not written to the log either: without Sentry, the answer is the only place where it can be read. Removing it from the answer alone would leave the operator of a self-hosted server with nothing.

## Proposal

1. `WriteInternalError`: write the error to the log at ERROR level, with the method and the path of the request, then answer without `detail`.
2. In test and demo run modes, keep `detail` only if a test needs it. Prefer changing the test.
3. `WriteErrorErr` with status `500` (`server/internal/handlers/auth/handler.go:1819` is the only direct caller): same rule, the title already says what to do.
4. Leave `detail` on the `4xx` answers, which clients show, and on the `502` answers of the tests of an integration, where it is what the user asked for.
5. Correct the comment of `writeJSONError`.
6. OpenAPI: say that `detail` is absent from a `500` answer.

## Tests

- `server/internal/handlers/base/base_test.go`: the body of `WriteInternalError` has no `detail` and does not hold the text of the error. Fails before the fix.
- Same file: the error is in the log, once, with the path.
- Same file: `WriteErrorErr` with a `500` has no `detail` either.
- Positive controls: a `422` and a `404` written with `WriteErrorErr` keep their `detail`, and the error still reaches Sentry.

## To verify

- The path logged holds no secret. Some routes have a token in their path (heartbeats, iCal feeds): use what the access log already does for them.
- No client relies on the `detail` of a `500`. The dashboard falls back on the title (`web/dash0/src/api/client.ts:840`).
