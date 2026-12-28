---
model: opus
effort: high
pr: own
automerge: false
---

# Run a check of a private location on one chosen agent

## Source

A user (`5b125769`) has one private location with one agent, on a server whose containers it monitors through `unix:///var/run/docker.sock`. They want a second agent on another machine, as a backup for their network checks. As soon as it joins, the container checks report outages, because the second machine does not have those containers. On 2026-12-28 Florent approved this spec.

## Problem

A private location assumes that its agents are interchangeable. That holds for a check of `https://intranet.acme.com`. It does not hold for a check that looks at the agent's own machine: a local Docker socket, a `host` or `systemd` check, a target on `localhost`.

What the code does today (main at `c93050c`; read, not run):

1. **The checks flip, they do not simply go down.** There is one `check_jobs` row per check and region, and any agent of the location may claim it (`checkjobsvc.AgentScope`). Each run goes to whichever agent takes it first, so the result alternates between the right machine and the wrong one.
2. **Listings alternate too, and can pause checks.** `listingtask.createTask` targets a region, not an agent. With `autoCreate` (spec `2026-12-22-01`), a container missing from `goneAfter` listings (2 by default for `docker`) gets its automatic checks paused. Two listings taken by the wrong machine silently pause the checks of containers that run fine.
3. **The only workaround is a second location.** The docs say to give such a check a location with one agent. Checks shared by both machines must then select both locations, so they run twice.
4. **Pinning alone would hide an outage.** This is the main correction to the first idea:
   - A check that stops producing results becomes `stale` ("No data") after max(3 periods, 5 minutes). `stale` never opens an incident and never notifies.
   - The location's `private-location` monitor goes Down only when no agent is left. With one agent of two offline it is Warning, which opens no incident.
   - So the loss of the chosen agent would page nobody.

## Decisions

Decided by Florent (2026-12-28):

| # | Decision |
|---|---|
| D1 | A check in a private location has a "Run on" setting: "Any agent" (default) or one named agent. |
| D2 | When the chosen agent is offline, no other agent takes over. The check shows "No data". |
| D3 | One alert says the agent is offline, not one per check. |
| D4 | The form suggests choosing an agent for a local Docker socket or `localhost`, once the location has several agents. |
| D5 | When an agent is reinstalled, its checks are easy to move to the new one. |
| D6 | No agent tags or groups for now. |

Assumed. Overrule them in the review of this spec, not during the implementation.

| # | Assumption |
|---|---|
| A1 | The one alert of D3 is the existing monitor of the location, which goes **Down** (not Warning) when an offline agent has checks that only run on it. No new check type, no new notification path. |
| A2 | The choice is routing, not a secrecy boundary. Secrets stay sealed to every agent of the location (section 5). |
| A3 | A check that runs on one agent has exactly one region, the private location of that agent. |
| A4 | Existing checks keep "Any agent". Nothing is pinned without a click, including when a second agent joins. |
| A5 | Revoking an agent is a security action and is never blocked by the checks that depend on it. |

## Proposal

### 1. Data and API

- `checks.agent_uid` and `check_jobs.agent_uid`, both nullable. `NULL` means any agent. Both dialects, in the migration that is unreleased at that time (`069_v0_79_0` today: check with `git tag --contains`, and add the next one if a tag has it).
- The value is the **agent uid**, not `workers.uid` and not the name: agent names are not unique.
- API field `agentUid` on the check, for create and `PATCH`. `null` puts it back to any agent. Responses also carry a read-only `agent` object: `uid`, `name`, `status` (`online`, `offline`, `revoked`, `deleted`).
- Validation, with a `VALIDATION_ERROR` on `agentUid`:
  - the agent is active, in the same organization, and enrolled in the check's region;
  - the check has exactly one region, and it is private;
  - the check type runs on an agent (not a passive type, not a template's own run).
- A `PATCH` that does not touch `agentUid` or `regions` stays valid when the agent has since been revoked or deleted. Renaming such a check must not fail.
- A change of `regions` that makes the stored agent invalid is refused, unless the same request changes or clears `agentUid`. The form clears it and says so.
- The job row copies the value in `newCheckJobFor` and `syncExistingJob`. A change must not move the schedule. The boot repair `ReconcileStaleJobSchedules` covers it.
- `sticky_worker_uid` is not reused: it is a preference that expires so another worker can take over, the opposite of D2.

Every place that carries a check field carries this one: handlers (`handler.go`, `service.go`, `versions.go`, `diff.go`, `bulk_update.go`, `plan.go`, `validate.go`, `validate_document.go`), `checkversion/snapshot.go`, `db/checkversions.go`, clone, OpenAPI, `pkg/client`, MCP. The closest example to follow is `failQuorum`.

**Export and import** (`export_v2.go`). The export writes the uid and the name. On import, the uid wins when it is an active agent of the location, else the name when exactly one active agent of the location has it. Otherwise the import fails on that check with a message that names the agent. It never falls back to "any agent" silently.

### 2. Claims

- `AgentScope` gets `AgentUID`, and `AgentScope.apply` adds `agent_uid IS NULL OR agent_uid = ?`. The next-eligible hint uses the same function, so an agent does not wake up for jobs that are not its own.
- `agentOwnsJob` (`agentws/handler.go`) applies the same rule. A run already in flight when the choice changes is a normal race: its result is dropped without a security warning, and the job becomes claimable by the new agent when its lease ends.
- Cloud workers never see these jobs, the region is private.
- "Run now" and "Capture now" act on the job row, so they follow the choice. When the agent is offline they answer that it is, by name, instead of queuing a run nobody will take.
- Update the claim-path table of `wiki/conventions/regions.md`.

### 3. Listings, crawls and promoted checks

- `worker_tasks.target_worker_uid` already means "only this agent may claim the task". `listingtask.createTask` and the crawl tasks (`crawltask/server.go`, `startRun`) set it when the check has an agent.
- The claim of due crawl jobs, and its next-due query (`scopeJobs`), apply the rule of section 2.
- "Is there a live agent able to do it" (`HasLiveAgentWith`) looks at the chosen agent only.
- A check promoted from a listing, by hand or automatically, inherits the agent of its source (`promoteOne`).
- Changing the agent of a check that lists must not pause anything because the new machine has other containers. The missed-listing counters restart, and the form warns: "This check will list the containers of `nas`. Checks created from `umbrel` keep running on `umbrel`."

### 4. When the agent is offline

The check itself does nothing new: no result, then "No data" by the existing freshness sweep. An incident already open stays open.

The location's monitor (`privateLocationEvaluation`) changes:

| Situation | Status | Output |
|---|---|---|
| every active agent live, no enabled check depends on a revoked or deleted agent | Up | unchanged |
| an agent is offline, no enabled check runs only on it | Warning | unchanged |
| an agent is offline and enabled checks run only on it | **Down** | `umbrel offline since 13:41 UTC: 10 checks only run on it` |
| a revoked or deleted agent still has enabled checks | **Down** | `umbrel was revoked: 10 checks only run on it` |
| no agent live | Down | unchanged, plus the count when there is one |

- Liveness stays `regions.IsAgentLive`. The count covers enabled checks, not paused ones.
- One incident per location, with the monitor's own confirmation and escalation. The result lists the agents and the counts, not the names of the checks.
- When a second agent goes offline while the incident is open, the output changes and no second incident opens. This is a known limit.
- The monitor can be disabled or deleted. In that case the form (when an agent is chosen) and the location page say: "Nobody is alerted if `umbrel` goes offline", with a link to restore the monitor.

### 5. Secrets

Secrets of a private-only check are sealed to every active agent of the location (`sealing.RecipientsForRegions`). This does not change:

- the server cannot read a sealed secret, so a check sealed to one agent only could not move to another without typing its secrets again, and would lose them if that machine died;
- moving a check (section 7) then needs no secret.

The docs say plainly that choosing an agent does not hide the check's secrets from the other agents of the location. A separate location does.

An agent that joined later may not be able to open an older secret yet (`sealScope` keeps the job away from it, until another agent re-wraps it). Choosing it for such a check is accepted, with a warning in the response and in the form: "`nas` cannot read this check's secrets yet. The check will not run until they are shared with it or entered again."

### 6. Dashboard

- **Check form**: a "Run on" select under the regions, shown when the only region is a private location. Options: "Any agent of this location", then each active agent with its online state. With one agent in the location it is still available, so the choice can be made before a second one joins.
- **Suggestion** (D4), when the location has at least two agents and the setting is "Any agent": "This check looks at the agent's own machine. Choose the agent it runs on." It appears for what `checkerdef.IsHostLocal` already covers (`host`, `systemd`, a local socket, the agent's own Kubernetes cluster) and for a target on `localhost`, `127.0.0.0/8` or `::1`. A `docker` check on a remote `tcp://` host is the exception: `IsHostLocal` covers it by type, but any agent can reach it. One helper on the server decides, next to `IsHostLocal` and without changing it (it is a security gate in SaaS mode), so that the API, the form and section 7 agree. It never blocks saving.
- **Capability**: when the chosen agent does not support the check type, or has no ICMP for a ping, the form says that the check will not run there.
- **Check page**: shows "Runs on `umbrel`" and its state. When the state is "No data" and the agent is offline, revoked or deleted, it says so and links to the agent.
- **Agent page**: lists the checks that only run on it.
- The form needs the agents' names, but the agent routes are admin-only and editors can edit checks. `GET /orgs/:org/regions` returns, for each private location, its active agents: `uid`, `name`, online or not. Nothing else.
- Mobile layout, every dashboard locale, and the design reference if a new pattern is added.

### 7. Adding and replacing an agent

**A second agent joins.** The checks of the user above break at this moment, before they open any form. In the "Add an agent" dialog, when the location has exactly one active agent and checks that look at its machine with "Any agent", list them before the enrollment token is shown, with one button: "Keep these 10 checks on `umbrel`". It is offered, not automatic (A4). If skipped, or if the agent is enrolled through the API, the location page shows the same offer as long as such checks exist.

**An agent is replaced.** A reinstalled agent enrolls again and gets a new uid, so its checks still point to the old one.

- `POST /api/v1/orgs/:org/agents/:uid/move-checks`, admin only, body `{ "toAgentUid": "..." }`, or `null` for any agent. The target is an active agent of the same location. It moves every check of the source agent in one transaction, records a version for each, and answers with the count and the checks whose secrets the target cannot read yet.
- The source may be offline, revoked or deleted: a deleted agent's row stays, so its name still resolves.
- The dashboard offers it on the agent page, in the location's list for an offline or revoked agent, and in the revoke dialog, which states how many checks only run on the agent (A5: a warning, not a block).

The "Keep these checks" button needs the reverse operation, from "any agent" to one. It uses the bulk update of checks (`PATCH /orgs/:org/checks`, `bulk_update.go`), with `agentUid` added to `bulkUpdatableFields`. `move-checks` stays a separate route because it must be all or nothing and must also find the checks of a deleted agent.

### 8. Documentation

- `features/private-locations.md`: the setting, what happens when the agent is offline, replacing an agent, the secrets note of section 5. Replace "give such a check a location with one agent". State that the plan limits the number of agents, in all locations together.
- `features/check-types.md` (`docker`, `host`, `systemd`, the monitor's table) and `features/discovery.md`.
- `wiki/features/deported-agents.md`, `wiki/conventions/regions.md`, `wiki/database-model/checks.md`, `wiki/api-specification/`.
- The Terraform provider and the Ansible collection get the option in their own repositories, after the release.

## Out of scope

- Tags, groups, or an ordered list of agents with failover.
- Choosing a cloud worker.
- Choosing the agent of a relay or a tunnel (#1900). That PR, #1884 and this spec touch the same migration and the same scope code: whoever merges second rebases.
- Attaching the checks to the monitor as dependencies. They never open an incident while the agent is offline, so there is nothing to suppress.
- Plan limits.

## Tests

- [ ] Claims, SQLite and Postgres: with two agents in a location, a job with an agent is only ever claimed by it, including when it is offline. Positive control: a job without one is claimed by the other agent.
- [ ] The next-eligible hint of the other agent ignores the job. Its result for that job is refused.
- [ ] Changing the agent during a run: the late result is dropped, and the new agent runs the check once the lease ends.
- [ ] A listing and a crawl are only claimed by the chosen agent. With `autoCreate`, a second agent without the containers pauses nothing over more than `goneAfter` listings. Without a chosen agent the same test does pause them (positive control).
- [ ] A promoted check and an automatic one inherit the agent.
- [ ] The monitor, one test per row of section 4. Ten checks on the offline agent give one incident and one notification, and it closes when the agent returns.
- [ ] Validation: another organization's agent, another location's, a revoked one, two regions, a cloud region. A rename of a check whose agent is deleted succeeds.
- [ ] Moving checks: from an offline, a revoked and a deleted agent, to an agent and to any. Sealed secrets still open on the target. A target that cannot read them is reported.
- [ ] Export then import, with the uid, with the name, with an ambiguous name (refused).
- [ ] The setting survives a clone, a version restore and an apply, and appears in a diff.
- [ ] Playwright, desktop and mobile: choose an agent, the suggestion, the enrollment offer, moving checks at revocation. An editor who is not an admin can choose an agent.

## To verify

- With two real agents, only one having Docker: container checks stay up for an hour, then stopping that agent gives one alert, and the network checks go on from the other.
- Whether a location's monitor that goes Down changes anything for users who made their checks depend on it by hand. With this spec it goes Down while part of the location still works, which would file the incidents of checks on the other agent under it. If so, say it in the docs.
