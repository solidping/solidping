---
model: opus
effort: low
pr: own
automerge: false
---

# Viewers can read the recipients of the report schedules

## Problem

Found by the security scan of 2027-01-01 (finding T6, first reported 2026-10-13).

**Severity: Low.** Any member with the `viewer` role can trigger it, and so can their API tokens.

`GET /api/v1/orgs/{org}/report-schedules` and `GET /api/v1/orgs/{org}/report-schedules/{uid}` return the email addresses a report goes to (`toResponse`, `server/internal/handlers/reportschedules/service.go:331`). These can be customers or people outside the organization. The code says they are "returned only to authenticated org admins" (`service.go:82`), but the routes are in `orgGroup` (`server/internal/app/server.go:2697`), and `RequireOrgWrite` lets every member read (`server/internal/middleware/auth.go:995`).

## Proposal

1. In the answers of `List` and `Get`, leave the addresses out for a member who cannot edit report schedules (a viewer): `recipients` is an empty list, and a new `recipientCount` gives their number to everybody. Members with the `user` role keep seeing them: they can edit the list.
2. Decide from the role that the middleware resolved for this request, never from the role claim of the token.
3. Correct the two comments in `service.go` (`:4`, `:82`): members who can edit, not admins.
4. dash0 (`web/dash0/src/components/slos/report-schedule-form.tsx` and the list page): show the count to a viewer. An empty list must not look like a schedule without recipients.
5. `server/internal/app/openapi/openapi.yaml`: `recipientCount`, and when `recipients` is empty. Regenerate the client.

## Tests

- `server/internal/app`, through the API: a viewer gets no address from the list nor from the single schedule, and the right `recipientCount`. Fails before the fix. Check that the body does not contain the address at all.
- The same with an API token of a viewer.
- Positive control: a `user` and an `admin` get the addresses.

## To verify

- No other answer holds these addresses for a viewer: the organization export, the audit events, the MCP tools.
