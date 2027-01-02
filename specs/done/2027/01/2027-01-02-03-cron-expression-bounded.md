---
model: opus
effort: high
pr: own
automerge: false
---

# The cost of parsing a cron expression has no limit

## Problem

From security advisory GHSA-2pjg-66vf-mg57.

**Severity: High** (CVSS 7.7). Any member of an organization can trigger it, viewers included: the schedule preview is a read. Only `main` is affected: the parser came with #2012, after v0.81.0. **It must be fixed before v0.82.0 is released.**

The cron expression of a heartbeat has no length limit, and its parser builds the full list of minutes × hours before it removes the duplicates:

- `server/internal/cronexpr/cronexpr.go:192` (`fieldSpec.parse`) appends the values of each item of a list. Nothing limits the number of items, and a repeated item is added again.
- `cronexpr.go:138` (`newSchedule`) appends one entry per pair of minute and hour values, and only then sorts and compacts the list.

The cost grows with the product of the lengths of the two fields. Measured on the parser alone, an expression of 405 characters allocates 586 MB, and one of 805 characters 2.2 GB. `GET /orgs/:org/schedule-preview` (`server/internal/app/server.go:1395`) parses the query several times per request, and the query may be as long as the HTTP server accepts.

**Impact:** one request can use all the memory of the API server, which serves every organization. A saved expression is parsed again each time the check is shown, signalled or evaluated (`server/internal/heartbeatschedule/heartbeatschedule.go:80`), so the cost comes back after a restart.

## Proposal

1. `server/internal/cronexpr/cronexpr.go`, `Parse`: refuse an expression longer than `MaxLength` (256 bytes, exported), before it is split. The error wraps `ErrInvalid` and gives the limit, without repeating the expression. Every door goes through `Parse`: create, update, upsert, import, validation, preview, MCP.
2. Same file: a field becomes a set of values (an array of booleans, as `days`, `month` and `week` already are). `times` is built from the two sets, in order, so it never holds more than 1,440 entries and needs no compaction. This is the real fix, the limit of step 1 is the second barrier.
3. `f.errorf` quotes the item that is wrong: with the limit of step 1 it stays short.
4. Document the limit: `maxLength` on the `cron` property and on the query parameter in `server/internal/app/openapi/openapi.yaml`, then regenerate the client (`server/pkg/client/client_generated.go`). The form of dash0 (`web/dash0/src/components/checks/form/heartbeat-schedule-fields.tsx`) shows the server's message, as for any other invalid expression.

## Tests

- `server/internal/cronexpr/cronexpr_test.go`:
  - A minute field and an hour field that repeat one item, just under the limit, give the same `Schedule` as the item alone, and `times` has at most 1,440 entries. To fail before the fix without using much memory, test the field parser too: a list with a repeated item holds each value once.
  - An expression one byte over the limit is refused with `ErrInvalid`.
  - The existing fuzz target, if there is one for this package, or a new one: `len(times)` never exceeds 1,440.
- The preview route: an expression over the limit answers a validation error on `cron`, for a viewer too.
- Creating a heartbeat with an expression over the limit is refused, and nothing is stored.
- Positive control: the existing tests of `cronexpr` and `heartbeatschedule` pass unchanged, and a real list (`0,15,30,45 8-18 * * 1-5`) gives the same occurrences as today.

## To verify

- No expression longer than the limit can be stored already: the feature is in no release, but a server built from `main` may hold one. It must then show as an invalid schedule without breaking the list of checks (`heartbeatResponse`, `server/internal/handlers/checks/heartbeat_schedule.go`).
- The Better Stack importer (`server/internal/handlers/checks/importers/betterstack.go`) reports an expression over the limit like any other invalid one.
