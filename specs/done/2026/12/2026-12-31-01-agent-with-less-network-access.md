---
model: opus
effort: high
pr: own
automerge: false
---

# An agent with less network access joins a private location, and nobody is told that the shared checks will fail on it

GitHub Issue: https://github.com/fclairamb/solidping-business/issues/269

## Source

Reported on v0.80.0. A private location has one agent that reaches every network, and its checks target the local network. A second agent is added, with internet access only. The two share the checks of the location, so the new one takes some of them and refuses each: "target is not on a network the checks of this agent may reach, denied by egress policy". The checks of healthy targets fail until the setting is fixed. The register wizard only said "Agent connected!", and the list showed "2/2 online".

The report is right about both screens. How the agent was installed is not known: the wizard's own commands carry the right value, so it was probably an install that did not use them, or dropped the variable.

## Problem

Found by reading the code at `2fbd3118d`, not reproduced on a running server.

1. **The mismatch is computed, and shown on one page only.** `hasLanMismatch` (`web/dash0/src/lib/lan-access.ts`) feeds `LanAccessMismatch` (`web/dash0/src/components/shared/agent-lan-access.tsx`), rendered only by `organization.private-locations.regions.$slug.tsx`. Nothing links to that page when there is a problem.
2. **The wizard does not look at what the agent reports.** The success card of `StepWaitForAgent` (`organization.private-locations.register.tsx`) reads only the name of `connectedAgent`, although `agents` is polled every 4 s there and carries `lanAccess`.
3. **The list stays green.** `LocationStateBadge` (`organization.private-locations.index.tsx`) counts online agents. `LanAccessBanner` on the same page is about agents without a setting (`needsLanSetting`), so an explicit `public` never triggers it.
4. **The existing alert does not say what to do.** It asks for "the same `SP_AGENT_ALLOWED_NETWORKS`" with neither the value nor the agents to change.
5. **A trap for the wizard.** An agent is listed as soon as it enrolls, but its access is stored only with its `describe` frame, or its first claim (`recordLANAccess`, `server/internal/handlers/agentws/lan_access.go`). Until then `lanAccess` is null, which `lanSettingOf` reads as an older agent that reaches everything. Calling `hasLanMismatch` at once would warn wrongly in a location of `public` agents, and say "all is well" for an instant in the reported case.
6. **The server counts the refusal as a failure of the target.** The worker marks the result with `egress_denied` (`applyEgressDenial`, `server/internal/checkworker/egress.go`), but `handleResult` (`server/internal/handlers/agentws/handler.go`) saves it like any other: status Error, incident, then the next tick goes to whichever agent claims first. `AgentScope` (`server/internal/checkworker/checkjobsvc/service.go`) filters on the type, ICMP, plugins and secrets, not on networks. It cannot: the server does not know which address a name resolves to on the agent's network.

## Why a spec

- A product decision the report leaves open: what to do with a run the agent refused.
- That part depends on leases and claim order.
- More than 4 source files, with every dashboard locale.

## Proposal

### 1. One helper for the difference

In `lan-access.ts`, a function that takes the agents of a location and returns nothing, or:

- `setting`: the value that gives every agent the access of the widest ones, built as `locationLanSetting` does, from the online agents;
- `agents`: the active agents whose own setting is not that value.

Agents without the setting (an ESP32 board, `lanSettingOf` undefined) are left out of both. If no agent is online, use the active ones. `hasLanMismatch` keeps its result and its tests.

An agent with neither `lanAccess` nor `version` has not reported yet: it is left out. One with a `version` and no `lanAccess` is an older agent, which reaches everything, as today.

### 2. `LanAccessMismatch`

It names the agents to change, gives the line to copy (`SP_AGENT_ALLOWED_NETWORKS=<setting>`, `CopyableCode`), and says that the shared checks can fail on these agents until they restart with it. It adds the other way out: keep the local checks on one agent with "Run on". It never pretends that the dashboard can change the setting: only the agent decides (spec `2026-12-27-04`).

### 3. Wizard

- Compare the new agent with the other active agents of the location. When they differ, the title is still that the agent is connected, but in the warning style and not the green one, followed by the alert of section 2. "Target this location from a check" becomes the secondary action.
- While the new agent has not reported, show the connection and a short "Checking which networks it reaches…", never a warning nor a plain success. After 30 s without a report, show the plain success.
- The poll goes on, so the card turns into the plain success on its own once the agent restarts with the right setting.
- The first agent of a location, or the same access: today's card, unchanged.

### 4. List of private locations

A warning badge in the "Agents" cell of the location, "Different network access", next to `n/m online`. It links to the page of the location, where the alert gives the line. The agents come from `useAgents`, already loaded on that page. No API change.

### 5. A refused run goes to another agent

When a result of an organization's agent carries `egress_denied: true`, `handleResult` tries to hand the run over before it saves anything. It does so when all of these are true:

- the lease of the result is still the job's;
- the job has no chosen agent (`agent_uid`), and is not the continuation of a multi-step run (`step_run_uid`);
- the check does not look at its agent's own machine (`checkagent.LooksAtItsAgent`): another agent would look at another machine;
- the job is not already kept for an agent by an earlier hand-over (`sticky_worker_uid` is null). Kept for this agent, every agent asked refused. Kept for another one, that agent did not claim it within the margin (offline, or online with no free slot): handing it over again could loop with no result, so the refusal is saved and the job freed;
- another agent of the same organization and location is online (`regions.IsAgentLive`), can run the check (`checkagent.CapabilityReasons` is empty), and reports an access that allows something this one does not. A missing report counts as `all`, as on the dashboard. Prefer `all`, then the widest list.

Then, in one UPDATE limited to the lease:

- free the lease without moving `scheduled_at` nor `effective_scheduled_at`, so the job is due at once. Keep "Capture now" and run requests pending, as `DeferLeaseRateLimited` does;
- set `sticky_worker_uid` to the worker of the other agent. `stickyScope` then gives it the job, now and on the next ticks, until the lease margin after the due time. If that agent disappears, any agent of the location takes the job back. No migration: update the comment of the column, which says that only broker checks use it.

No result is saved, no incident is touched and the run is not counted twice in the scheduling state. Log it at DEBUG, and count it in a metric without organization label. Answer the agent with the usual `ack`.

A refusal that cannot be handed over is saved as an Error, as today. If the job was sticky, free it, so that the next tick can go to another agent.

Free the sticky jobs of the location (never those of a cloud region, which belong to broker checks) when one of its agents reports another access (`recordLANAccess`), so that a fixed agent shares the work again. Free those of an agent's worker when the agent is revoked or deleted.

The warnings of sections 2 to 4 stay while the settings differ: the location works, but its checks have no spare agent.

### 6. Documentation

- `web/docs/docs/features/private-locations.md`, "Agents of one location share its checks": where the warning shows, and what happens to a refused run, with the version that brings it. Update the translation in `web/docs/i18n/`.
- `wiki/features/deported-agents.md`, "Local networks".

## Resolved open questions

1. **Hand a run refused by the agent's own network setting over to another online agent of the location, rather than count it as a failure of the target.** (autopilot: recommended answer) Implement section 5 in full, along with sections 1 to 4 and 6. The refusal says nothing about the target, the server knows it from the marker, and an agent that may reach it is online. The location then depends on fewer agents than it shows, so keep the warnings of sections 2 to 4 for as long as the settings differ.

## To verify

- An idle agent claims once per idle window. Check that the agent that receives the run is told at once, with the signal that "Run now" uses, or that the delay is acceptable, and say which in the PR.
- A user waiting for "Run now" on a check whose run is handed over still gets a result.

## Out of scope

- Sending the setting from the server to an agent.
- Refusing the enrollment of an agent with less access: it is a valid choice, for example with "Run on".
- Choosing agents before the run from the address of the target.

## Tests

- [ ] Vitest on the helper: less access, more access, same access in another order, three agents, a revoked agent, an ESP32 board, an older agent without a report, an agent that has not reported yet.
- [ ] Vitest on `LanAccessMismatch`: the names of the agents and the exact line.
- [ ] Playwright in `agent-lan-access.spec.ts`, desktop and mobile, wizard: a second agent with less access (warning and exact line), same access (plain success), an older agent without a report next to an agent with `all` (plain success), an agent that reports after a few seconds (no false warning), and the setting fixed while the card is open.
- [ ] Playwright, list: the badge shows for the location whose agents differ, not for another one, and opens its page.
- [ ] Section 5, on the agent WebSocket handler, SQLite and Postgres: the refusal of the first agent saves no result and opens no incident, the first agent cannot claim the job back, the second one can, and its result is saved.
- [ ] Section 5, saved as today: no other agent, one that is offline, revoked, in another location or organization, that cannot run the type or read the secrets, or with the same access; a check with a chosen agent; a check that looks at its agent's machine; a late result whose lease is gone; both agents refuse (one Error, no loop); the other agent is online but does not claim the run past the margin (one Error, the job is freed, no loop).
- [ ] Section 5: the agent that got the job goes offline, and the job is claimed again after the margin. A new `lanAccess` report frees the sticky jobs of that location and no others.
- [ ] A pending "Capture now" request survives the hand-over.

Everything visible in the dashboard has a kebab-case `data-testid`, and a text in every locale.

## Closing the issue

This spec closes fclairamb/solidping-business#269. The implementing PR body **must** carry `Closes fclairamb/solidping-business#269`. When the spec is archived to `specs/done/`, verify that the issue is closed, and if not close it by hand:

    gh issue close 269 --repo fclairamb/solidping-business --comment "Implemented by <PR or commit>; spec: <archived spec path>"
