---
model: opus
effort: medium
pr: own
---

# A parent check cannot be given to several checks at once

GitHub Issue: https://github.com/fclairamb/solidping-business/issues/260

Implement after `2026-12-28-03-bulk-add-remove-integrations.md`: it adds the relative changes to the bulk PATCH and the `unchanged` skip reason used here.

## Source

Same report as the previous spec. The member then added a dependency to dozens of checks from their edit pages, with the same few parents picked again and again.

## Problem

- Neither the selection bar (`web/dash0/src/routes/orgs/$org/checks.index.tsx:3055`) nor the bulk PATCH (`bulkUpdatableFields`, `server/internal/handlers/checks/bulk_update.go:41`) knows about dependencies. An edge is created one child at a time by `POST /checks/:check/dependencies` (`checkdependencies.Service.Create`, `server/internal/handlers/checkdependencies/service.go:444`).
- `assertNoCycle` (same file) reloads the whole graph of the organization for each edge. Called once per selected check, a batch of 1000 would load it 1000 times.
- `assertNoCycle` can also miss a cycle. Its `depthCap = 32` counts the checks visited, not the depth: the loop stops after 32 nodes and answers "no cycle". A child with more than 32 descendants can then become its own ancestor. `assertEdgeNoCycle` (`server/internal/handlers/checks/service.go:5450`), the copy used by the import, has the same limit. Found by reading the code, to be proven by a test first. Giving one parent to many checks makes such wide graphs ordinary, so this has to be fixed here.

## Why a spec

API contract change (OpenAPI), product decisions, and a cycle check that decides whether a graph stays valid.

## Proposal

### Cycle check

1. In `server/pkg/depgraph`, a pure function that returns every ancestor of a check from the list of edges (parent UID, child UID), with a visited set and no cap: the set ends the walk, even on a graph that already holds a cycle.
2. Adding `parent -> child` closes a cycle exactly when `child` is the parent itself or one of its ancestors. `assertNoCycle` and `assertEdgeNoCycle` both use the function and lose their cap.

### API

1. `BulkCheckChanges` gets `dependsOn: {"parentCheckUid": "<uid or slug>", "kind": "hard" | "soft", "description": "…"}`, on the bulk route only. `description` is optional. It adds one parent and leaves the other parents of each check alone.
2. Request errors, a 400 for the whole batch: `parentCheckUid` missing, unknown, a template, or a check of another organization (one answer for all of them); an invalid or missing `kind`; an unknown key; `dependsOn` together with any other change, `integrations` included.
3. The parent and the graph are loaded once, and the ancestors of the parent computed once. That stays right for the whole batch: every edge it adds starts from the parent, so it can only create a path to the parent through a child that already had one, and that child is refused.
4. Per check, in this order:
   - `read_only`, as today;
   - `rejected` for the parent itself, for a check that would close a cycle, and for a template, with a message each. `BulkUpdateSkip` gets an optional `code`, with `DEPENDENCY_SELF` or `DEPENDENCY_CYCLE` for the first two, so the dashboard can translate them;
   - `unchanged` when the edge exists, whatever its kind and description;
   - otherwise written, and listed in `data`.
5. A dry run gives the same answer and writes nothing.
6. An edge that was removed before must be addable again: the unique constraint on `(parent_check_uid, child_check_uid)` also covers soft-deleted rows. PR #1907 fixes that in `CreateCheckDependency` and adds `models.ErrCheckDependencyExists`. If it is merged, map that error to `unchanged` (a concurrent add). If it is not, don't redo it here: say in the PR that this one depends on it.
7. OpenAPI, `server/pkg/client` and the "supported" list, as in the previous spec.

### Selection bar

1. New `web/dash0/src/components/checks/add-dependency-bulk.tsx`, `AddDependencyBulkDialog`, opened by a button "Depends on…" (`checks-bulk-depends-on-button`) next to "Integrations…".
2. It holds a `CheckPicker` for the parent, the hard / soft select (hard by default, as in the check form) with the help text of `DependsOnFormSection`, and an optional description.
3. The picker does not exclude the selected checks: selecting a whole group and naming one of its members as the parent is the ordinary case. The parent is then skipped.
4. The summary comes from the dry run: "11 checks will depend on Database. 2 already do. 1 is the parent itself. 1 would create a loop." List the names of the checks that would create a loop.
5. On success: toast, selection cleared, and the dependency queries (graph and per check) invalidated. On failure: a toast, the dialog stays open.
6. `data-testid`: `add-dependency-dialog`, `add-dependency-parent`, `add-dependency-kind`, `add-dependency-description`, `add-dependency-preview`, `add-dependency-confirm`.
7. Check the bar again at 375 px wide.

### Texts and docs

- New strings in all the locales.
- `web/docs/docs/features/check-dependencies.md`: a paragraph after "Use **Edit** on the card…" on adding one parent to several checks (*Since v0.79*, or the version that is pending at that time). `web/docs/docs/features/region-placement.md:81-95`: `dependsOn` in the accepted fields.

## Decisions

These were open questions; the recommended answer is the one to implement.

1. **One parent per request, or several?** One. It covers the report, keeps the cycle check simple and the summary readable. Trade-off: two parents take two passes.
2. **Also remove a parent in bulk?** Not now, nobody asked for it. `dependsOn` can get a sibling later without breaking anyone.
3. **An edge that exists with another kind: change it?** No, it is `unchanged`. A bulk "add" must not turn a soft dependency someone chose into a hard one, which stops pages. The edit page changes it.
4. **Default kind?** Hard, as in the form, with the help text next to it since it holds back the children's pages.
5. **Refuse the batch if one check would close a cycle?** No, skip that check and say so, as every other bulk action does.

## Out of scope

Two requests at the same moment that each add one half of a cycle. The single-edge route has the same race today.

## To verify

- That the readers of the graph (rollup, dependency tree) end on a graph that already holds a cycle, since the old cap may have let one in. If one of them does not, bound it with a visited set in this spec.

## Tests

- `server/pkg/depgraph`: ancestors on a chain, a diamond, a graph with a cycle, an unrelated part, and more than 32 nodes.
- `checkdependencies` and the import in `checks`: a cycle behind more than 32 descendants is refused. Both must fail before the fix.
- `bulk_update_test.go`: adds the edge and keeps the other parents; parent in the selection; a cycle skipped while the others are written; `unchanged` keeps the kind; a dry run writes nothing; every 400 above, with a parent of another organization answered like an unknown one; a demo caller's foreign check is `read_only`; the graph is loaded once for the batch.
- Vitest for the dialog: the body sent, the summary with each kind of skip, Confirm disabled without a parent or when nothing would change.
- Playwright (`web/dash0/e2e/check-bulk-depends-on.spec.ts`): select a parent and three children, add the parent to all, and check the three edges on the API and the Dependencies card of one child. Clean up what it creates.

## Closing the issue

This spec and `2026-12-28-03-bulk-add-remove-integrations.md` close fclairamb/solidping-business#260 together. The issue is in another repository, already closed as `converted-to-spec`. The implementing PR body must cite `fclairamb/solidping-business#260`, never `#260`. When both specs are archived, check that the issue is closed; if not:

    gh issue close 260 --repo fclairamb/solidping-business --comment "Implemented by <PR or commit>; specs: <archived spec paths>"

Nothing specific to the reporter may appear in this repository. Use `acme` placeholders.
