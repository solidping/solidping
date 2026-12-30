---
model: sonnet
effort: medium
---

# A result from a private location says which agent ran it

GitHub Issue: https://github.com/fclairamb/solidping/issues/1958

## Source

A private location can have several agents, and a check with no chosen agent runs on any of them. When one agent is configured differently (another DNS server, another network), some runs fail and others pass. Every row of "Recent Results" shows the same location, so nothing tells which agent fails. Example: agent A uses the local DNS and agent B a public one, and a check on an internal host name is Up from A and Down from B with `no such host`.

The issue asks to store the agent of a result, to show its name in "Recent Results", in the result detail and in the incident, and optionally to filter by agent. It suggests to show it only when the location has more than one agent.

The report is right about what is shown, and wrong on one point: the agent is already stored.

## Problem

Found by reading the code at `456b1e95a`, not reproduced on a running server.

1. **The data is there.** The agent handler registers a worker row whose `uid` is the agent's `uid` (`ensureWorkerRow`, `server/internal/handlers/agentws/handler.go:792`), and saves each result with that worker (`WorkerUID: state.workerUID`, same file). So `results.worker_uid` (`server/internal/db/models/result.go:252`) equals `agents.uid` for a run on an agent. The archive keeps the column too (`server/internal/archive/encode.go:32`, `reader.go:222`). **No migration, and past results can be named as well.**
2. **The API drops it.** `ResultResponse` (`server/internal/handlers/results/service.go:118`) has `region` and nothing about the worker. `applyDetailFields` (same file, line 524) only copies the region. There is no filter for it in `ListResultsOptions` or `models.ListResultsFilter`.
3. **The incident drops it.** `resultSnapshot` (`server/internal/handlers/incidents/failure_details.go`) writes `resultUid`, `status`, `region`, `duration`, `periodStart` and `output`. The raw result is deleted later by retention, so the agent is then lost.
4. **The dashboard cannot work it out alone.** `GET /agents` is for admins (`server/internal/app/server.go:1707`). `GET /regions` gives every member the active agents of a location (`RegionAgent`, `web/dash0/src/api/hooks.ts:468`), but not the revoked or deleted ones that ran older results.

## Why a spec

- A changed API: new response fields, a new `with` value and a new query parameter, so an OpenAPI change.
- More than 4 source files: results service, both SQL dialects, archive, incident snapshot, three dashboard pages, every locale.
- Product decisions the issue leaves open (see Open questions).

## Proposal

### 1. Results API

- New optional field `agent` on a result: `{ "uid": "...", "name": "..." }`, returned with `with=agent`, and always on the result detail (`allWithFields`).
- Only on a raw row of a private region (`@…`) whose `worker_uid` is an agent of **the same organization**. Never expose a cloud worker or a system agent, by uid or by name. Rollup rows never carry it: a bucket can mix agents.
- Resolve the names once per page, with one query on the distinct `worker_uid` values: `checkagent.Load` (`server/internal/checkagent/checkagent.go:47`) takes an organization and a list of uids. It already returns revoked and soft-deleted agents, which ran older results. No query when `agent` is not requested or when no row is from a private region.
- The name is the agent's current one: a rename applies to older rows.
- Same conversion for a page served from the archive (`handlers/results/archive.go`).
- If the lookup fails, the request fails like any other database error. An unknown uid only omits the field.

### 2. Filter by agent

- `agentUid` query parameter on `GET /api/v1/orgs/{org}/results`, comma-separated like `region`. It filters on `worker_uid`, in `ListResultsFilter`, both `ListResults` (`db/postgres/postgres.go:3661`, `db/sqlite/sqlite.go:3623`) and `matchesFilter` of the archive.
- It keeps raw rows only, since a rollup has no agent.
- It requires `checkUid`, else 400 `VALIDATION_ERROR`: `worker_uid` has no index, and the check bounds the scan.
- A uid that is not an agent of the organization matches nothing, with no error that would reveal that it exists elsewhere.

### 3. Incident

- `first_result` and `last_failure` get `agentUid` and `agentName`, under the same rule as section 1. The name is copied when the incident opens or reopens, because the snapshot must survive the agent.
- Resolve the agent in the callers of `failureDetails` and `lastFailureDetails` (`handlers/incidents/service.go:1589` and `:1819`), which have the database. A failed lookup is logged and leaves the two keys out: it must never stop or delay an incident.
- Older incidents have no agent, and are not backfilled.
- `incidents.details` stays private. Do not add the agent to a status page, a badge or a notification.

### 4. Dashboard

One helper decides whether the agent is shown, for the three places. It is shown when the location has more than one active agent in `GET /regions`, **or** when the rows on screen come from more than one agent of that location (one was replaced or revoked).

- **Recent Results** (`web/dash0/src/components/checks/detail/check-recent-results-card.tsx`): the agent's name next to the region badge, in the same cell, so that no column is added on mobile. A click on it filters by this agent, as the region badge does. Request `agent` in the `with` of the two `useResults` queries of `checks.$checkUid.index.tsx`.
- An active agent filter is a chip next to the region chips, with a way to clear it, and is kept in the URL like `region`. Changing the region clears it. It applies to the table only, not to the chart. It also applies to the archived rows shown in the table.
- **Result detail** (`checks.$checkUid.results.$resultUid.tsx`): "Agent" under "Region". Always shown when the API returns it: there is room, and it is the page to diagnose from. Previous and next do not follow the agent filter.
- **Incident** (`FailureSnapshotBlock`, `incidents.$incidentUid.tsx`): "Agent" next to "Region", shown when the snapshot has a name.
- Kebab-case `data-testid` on each new element, every dashboard locale, and the new cell in the design reference if it becomes a shared component.

### 5. API contract and documentation

- `openapi.yaml`: `OrgResult.agent`, the `with` description, the `agentUid` parameter, and the `first_result` shape in the description of the incident `details`.
- The MCP results tool (`server/internal/mcp/tools_results.go`) passes `with` through: name `agent` in its description, and add the `agentUid` filter.
- `web/docs/docs/features/private-locations.md`, near "Run a check on one agent": how to find the agent that fails, with the version that introduces it (`Since vX.Y`).
- `wiki/api-specification/`: the results page.

## Open questions

1. **When is the agent shown?** Recommended: only when the location has several agents, as the issue suggests, plus always on the result detail and in the incident. Trade-off: with a single agent the table hides which one it is, but the location already says it.
2. **Is the optional filter part of this?** Recommended: yes, on the results of one check. The column is stored and both dialects only need one more condition. Trade-off: no filter across the whole organization, which would need an index on the largest table.
3. **Which name after a rename?** Recommended: the current name on results, the name at that time in an incident. Trade-off: the two can differ after a rename, but the incident stays readable once the agent is deleted.

## Out of scope

- Telling apart several processes that share one agent identity: they have the same `agents.uid`. The "Shared identity" badge reports them.
- The agent in the response-time chart, in rollups, or in notifications.
- Opening an incident for one agent of a location: the quorum stays per region.
- The agent of a check that goes through a relay: the cloud worker runs it, and its region is a cloud region.

## Tests

- [ ] Results service: `with=agent` names the agent of a private region, an agent that is revoked, and one that is soft-deleted. A renamed agent shows its new name.
- [ ] Nothing is returned for a cloud worker, a system agent, an agent of another organization, a rollup row, or without `with=agent`. Positive control in the same page.
- [ ] One agent query for a page with several agents, and none when no row is from a private region.
- [ ] `agentUid`: one agent, two agents, an unknown uid, another organization's uid (empty), without `checkUid` (400), with a cursor across two pages. SQLite and Postgres.
- [ ] The same field and filter on a page served from the archive.
- [ ] Incident: `first_result` and `last_failure` carry the agent of their own run, and an incident still opens when the lookup fails.
- [ ] End to end on the agent handler: a result sent by an enrolled agent comes back from the results API with that agent. This guards `workers.uid = agents.uid`.
- [ ] Vitest on the helper: one agent (hidden), two active agents (shown), one active and one revoked in the rows (shown), a cloud region (hidden).
- [ ] Playwright, desktop and mobile: a location with two agents, one failing. The table names both, a click on a name keeps only its rows, the filter clears, and the result detail and the incident name the failing agent.

## Closing the issue

This spec closes #1958. The implementing PR body **must** carry `Closes #1958`. When the spec is archived to `specs/done/`, verify that the issue is closed, and if not close it by hand:

    gh issue close 1958 --comment "Implemented by <PR or commit>; spec: <archived spec path>"
