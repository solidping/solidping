---
model: opus
effort: low
pr: own
automerge: false
---

# Editing a status update accepts an incident of another organization

## Problem

Found by the security scan of 2027-01-02 (finding L9, first reported 2026-10-12).

**Severity: Low.** A member with the `user` role can trigger it, and has to know the UID of an incident of another organization.

When a status update is created, its incident is looked up in the organization (`server/internal/handlers/statusupdates/service.go:422`, `resolveIncidentCheck`). When it is edited, `UpdateStatusUpdate` only checks that the value is not empty, then stores it (`service.go:847`).

**Impact:** a status update can point to an incident of another organization, or to one that does not exist. No content of that incident was found to leak: the public page returns the UID the member typed (`server/internal/handlers/statuspages/service.go:3341`). It is a missing check between organizations, which later code may rely on.

The check of the incident is skipped too: on creation, an incident and a check that do not match are refused (`ErrCheckUIDMismatch`).

## Proposal

1. In `UpdateStatusUpdate`, when the request sets an incident, call `resolveIncidentCheck` with the organization and the check the update will have after the edit. Store the check it returns, as on creation.
2. Do it after `applySectionAndCheck`, so that a request that changes both is judged on its result.
3. An incident that is not in the organization answers `404 Incident not found`, as on creation (`handler.go:202`). Clearing the incident with `null` still works.

## Tests

- `server/internal/handlers/statusupdates/service_update_presence_test.go`:
  - An edit that sets an incident of another organization is refused with `ErrIncidentNotFound`, and the stored update does not change. Fails before the fix.
  - Same for a UID that does not exist.
  - An edit whose incident belongs to another check than the update's is refused with `ErrCheckUIDMismatch`.
- Positive controls: an edit that sets an incident of the same organization is stored, `null` clears it, and an edit without the field leaves it alone.

## To verify

- An update stored with a foreign incident before the fix can still be edited when the request does not touch the incident.
- The other writers of `IncidentUID` on a status update (publications, MCP tools, manifests) go through the same check.
