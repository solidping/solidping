---
model: opus
effort: medium
pr: own
automerge: false
---

# A test report can be sent to any address without a limit

## Problem

Found by the security scan of 2027-01-02 (finding T7, first reported 2026-10-13).

**Severity: Low.** A member with the `user` role can trigger it.

`POST /orgs/:org/report-schedules/:uid/test` takes an optional recipient (`server/internal/handlers/reportschedules/handler.go:109`). `TestSend` (`service.go:279`) checks that the address is valid and not unsubscribed, and nothing counts the sends.

**Impact:** a member can have the server send any number of reports to addresses of people who asked for nothing. This hurts the reputation of the sending domain, which every organization shares. The name of the schedule and of the checks, chosen by the member, are in the message. It reveals nothing that the member cannot read.

A schedule can also have any address as a recipient, but it sends once per period. Only the test can be repeated at will.

## Proposal

1. Keep the choice of the address: sending a test to a colleague is the purpose of the field.
2. In `TestSend`, count the sends before the job is queued, with `BumpGlobalCounterInWindow` (`server/internal/db/service.go`), which is atomic across replicas:
   - 20 per hour for each organization;
   - 3 per hour for each address, all organizations together, when it is not the address of the caller. Key it on a SHA-256 of the lowercase address: an address is personal data and must not be in a key.
3. Over a budget, answer `429` with the code `RATE_LIMITED` and a `Retry-After` header, and queue nothing.
4. A send refused for another reason (invalid or unsubscribed address, unknown schedule) uses no budget.
5. The dashboard shows the message of the server. Add the `429` to `server/internal/app/openapi/openapi.yaml` and a line to the docs page of the reports.

## Tests

- `server/internal/handlers/reportschedules`, with a fake enqueuer:
  - The fourth test to one outside address within the hour is refused, and no job is queued. Fails before the fix.
  - The same address spelled with other capitals uses the same budget.
  - The budget of an organization stops sends spread over many addresses, and another organization can still send.
- Route test: the answer is a `429` with `Retry-After`.
- Positive controls: tests to the caller's own address go on past 3, within the budget of the organization. A refused address uses no budget.

## To verify

- The MCP tools or the command line may offer the same test: they must go through `TestSend`.
