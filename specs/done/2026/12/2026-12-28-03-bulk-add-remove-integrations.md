---
model: sonnet
effort: high
pr: own
---

# An integration cannot be added to existing checks without editing each check

GitHub Issue: https://github.com/fclairamb/solidping-business/issues/260

## Source

A session replay shows a member who created an integration and wanted their existing checks to notify it. They selected all the checks, found nothing for it in the selection bar, looked in the settings and the escalation policies, then opened, ticked and saved the edit page of dozens of checks one by one.

The report is right on the cause. It also asks for a bulk "Depends on…": that is the next spec, `2026-12-28-04-bulk-add-dependency.md`, which builds on this one.

## Problem

- The selection bar (`web/dash0/src/routes/orgs/$org/checks.index.tsx:3055`) offers delete, enable / disable, regions, period and group. Nothing for integrations.
- The bulk `PATCH /api/v1/orgs/:org/checks` refuses anything outside `bulkUpdatableFields` (`server/internal/handlers/checks/bulk_update.go:41`). Integrations are not a field of the single-check PATCH either: they go through `/checks/:check/integrations` (`server/internal/app/server.go:1611`).
- A new integration is "Default for new checks", and the form says "Existing checks are unaffected" (`form.defaultHelp`, `web/dash0/src/components/integrations/integration-form.tsx:295-315`). Nothing says how to reach the existing ones. A check incident notifies only the integrations bound to its check (`IncidentChannels`, `server/internal/jobs/jobtypes/incident_check.go:111`), with no fallback to the default ones. So the new integration stays silent for every existing check.
- Trap: `SetCheckConnections` (`server/internal/db/postgres/postgres.go:6558`, `sqlite/sqlite.go:6492`) deletes every binding of the check and inserts them again without `settings`. A bulk action built on it, or on `PUT /checks/:check/integrations`, would erase the per-check overrides (such as another Teams conversation).

## Why a spec

API contract change (OpenAPI), product decisions the report leaves open, and more than 4 source files.

## Proposal

### API

1. `BulkCheckChanges` gets `integrations: {"add": ["<uid>"], "remove": ["<uid>"]}`, on the bulk route only. It is relative: the other bindings of each check, and the `settings` of a binding already there, are untouched.
2. Request errors, a 400 for the whole batch, reported by `IsBulkUpdateRequestError`:
   - both lists empty or absent, or an unknown key inside `integrations`;
   - the same UID in both lists;
   - more than 100 UIDs in total;
   - a UID that is unknown, deleted, or belongs to another organization. The answer is the same in the three cases;
   - in `add` only: an integration that cannot notify (`models.CapabilitiesFor(type).CanNotify`), as `checkchannels.AddChannel` does. Removing one is allowed, to clean up an old binding. A disabled integration can be added.
   - `integrations` together with any other change (see Decisions).
3. Integrations are loaded and validated once for the batch, never per check.
4. Per check, in this order: the existing `assertDemoMayWriteCheck` gives `read_only`; a check already in the wanted state gives the new skip reason `unchanged`; otherwise it is written and listed in `data`. A dry run gives the same answer and writes nothing. A storage failure on one check is `error`, as today, and the others go on.
5. This change does not call `prepareCheckUpdate` / `writeCheckUpdate`: a check whose stored config would no longer validate must still get its integration, and check versions do not cover bindings.
6. New method of `db.Service`, in both engines: `ChangeCheckConnections(ctx, check *models.Check, addUIDs, removeUIDs []string) error`, one transaction per check. Insert with `ON CONFLICT (check_uid, integration_uid) DO NOTHING` (the unique index exists: `check_channels_check_integration_idx`), so a concurrent add is not an error. Read the current bindings of the batch in one query, by chunks if the engine needs it (see `bulk_update_uid_cap_test.go`), not one query per check.
7. Declare it in `server/internal/app/openapi/openapi.yaml` (`BulkCheckChanges`, the `unchanged` reason, the 400 text), regenerate `server/pkg/client`, and update `bulkUpdatableFields` so the "supported" list in the error names it.

### Selection bar

1. New `web/dash0/src/components/checks/set-integrations-bulk.tsx`, `SetIntegrationsBulkDialog`, modelled on `set-regions-bulk.tsx`, opened by a button "Integrations…" (`checks-bulk-integrations-button`) after "Set period…".
2. The dialog has an "Add" / "Remove" choice (Add by default) and the list of integrations with checkboxes, drawn like `NotifyViaSection` (icon, name, type, "disabled" badge). Take the row out of `form/sections/notifications.tsx` into a shared component instead of copying it.
   - Add lists the enabled, notify-capable integrations. Remove lists the disabled ones too.
   - Switching between Add and Remove clears the ticks.
   - No integration yet: the empty state of `NotifyViaSection`, with its link to create one.
3. The dry run (`useBulkUpdateChecksPreview`) feeds the summary: "12 checks will be updated. 3 already have it." (`unchanged`; "3 don't have it" for Remove), plus the other skips as "left untouched". Confirm is disabled while nothing is ticked or nothing would change.
4. In Remove mode, one line says that a check left without any integration notifies nobody through its integrations.
5. On success: toast, selection cleared, queries of the check bindings invalidated in `useBulkUpdateChecks`. On failure: a toast, the dialog stays open.
6. `data-testid`: `set-integrations-dialog`, `set-integrations-mode-add`, `set-integrations-mode-remove`, `set-integrations-option-<uid>`, `set-integrations-preview`, `set-integrations-confirm`.
7. The bar wraps today. With one more button, check it at 375 px wide: every button reachable, the last row of the list still readable above it.

### Integration page

1. On `integrations.$integrationUid.tsx`, a card "Existing checks" (`integration-existing-checks`) for a saved, enabled, notify-capable integration: "12 of 40 checks do not notify this integration." and a button "Add to existing checks…" (`integration-add-to-checks-button`). When all have it: "Every check notifies this integration.", no button. No check in the organization: no card.
2. The counts come from a dry run over every check of the organization (`useChecksMatching` with no filter). Make the bulk update helper split its list by `MAX_BULK_CHECKS` (`hooks.ts:1916`), as the bulk delete does (`hooks.ts:10936`), and merge the answers.
3. The button opens a confirmation dialog that states the count, then applies `integrations.add` to those checks. It links to the checks list for whoever wants only some of them.
4. The page is where every creation ends, except the types with their own flow (Slack and other OAuth installs, Freebox): the card covers those too, since it does not depend on how the integration was made.
5. After a creation from the form, and after a save that turns "Default for new checks" on, the success toast carries an "Add to existing checks…" action that opens the same dialog, only when a check lacks the integration. Nothing opens by itself.
6. `form.defaultHelp` becomes "Pre-checked when creating a new check. To add it to existing checks, use the button on this integration's page."
7. Hide the card from viewers (`useIsViewer`). A `user` sees it: they can already bind an integration to a check.

### Texts and docs

- New strings in all the locales of `web/dash0/src/locales` (parity is tested).
- `web/docs/docs/configuration/notifications.md`: a short section "Add an integration to existing checks" (*Since v0.79*, or the version that is pending at that time), selection bar and integration page. `web/docs/docs/features/region-placement.md:81-95`: `integrations` in the accepted fields and `unchanged` in the reasons.
- `design-reference.tsx`: only if a new shared pattern comes out of it.

## Decisions

These were open questions; the recommended answer is the one to implement.

1. **Relative add / remove, or replace the whole list?** Relative. Replacing would drop what each check already has, which the report asks to avoid. Trade-off: no "make them all identical" in one step; Remove then Add does it.
2. **Inside `changes`, or a new endpoint?** Inside `changes`: same permission, dry run, limits and answer as the other bulk actions. Trade-off: this key is not a field of the single-check PATCH, so the OpenAPI description must say it.
3. **`integrations` combined with other changes in one request?** Refused with a 400. The field update and the bindings are not written in one transaction, so a check could end half-updated. No screen needs it, and it can be allowed later without breaking anyone.
4. **Checks that need no change: `data` or `skipped`?** `skipped` with `unchanged`, so the dialog can tell them apart and `data` stays "what was written".
5. **Open a dialog by itself after a creation?** No, a toast action and a card. An integration meant for a few checks is common.

## Out of scope

- `PUT /checks/:check/integrations` erasing the per-check `settings` (see Problem): an existing bug of the check form's save, to be fixed on its own.
- An MCP tool or a CLI command for bulk updates: neither has one for the other fields.

## Tests

- `server/internal/db/dbcontract`: `ChangeCheckConnections` adds, removes, does both, keeps the `settings` of the bindings it does not touch, and adding twice keeps one row. Run on both engines.
- `server/internal/handlers/checks/bulk_update_test.go`: add keeps the other bindings; an override in `settings` survives; remove; `unchanged`; a dry run writes nothing; every 400 above, with an integration of another organization answered like an unknown one; a check of another organization is `not_found` and gets no binding; a demo caller's foreign check is `read_only`; a check with an invalid stored config still gets the integration.
- Vitest for the dialog (`set-integrations-bulk.test.tsx`): the body sent for Add and for Remove, the summary with `unchanged`, Confirm disabled when nothing changes. For the split over `MAX_BULK_CHECKS`: 1001 checks make two requests and one merged answer.
- Playwright (`web/dash0/e2e/check-bulk-integrations.spec.ts`): select three checks of which one already has the integration, add, and read the bindings over the API; remove; then the card of the integration page, from the count to "Every check notifies this integration.". Clean up what it creates.

## Closing the issue

This spec and `2026-12-28-04-bulk-add-dependency.md` close fclairamb/solidping-business#260 together. The issue is in another repository, already closed as `converted-to-spec`. The implementing PR body must cite `fclairamb/solidping-business#260`, never `#260`. When both specs are archived, check that the issue is closed; if not:

    gh issue close 260 --repo fclairamb/solidping-business --comment "Implemented by <PR or commit>; specs: <archived spec paths>"

Nothing specific to the reporter may appear in this repository. Use `acme` placeholders.
