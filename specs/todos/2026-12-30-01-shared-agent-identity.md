---
model: opus
effort: high
pr: own
automerge: false
---

# Two live processes with one agent identity must not be taken for a restart

GitHub Issue: https://github.com/fclairamb/solidping-business/issues/263

## Source

Two processes run with the same `SP_AGENT_KEYS` (a copied data volume, a second container started by mistake). Each time one of them reconnects, the server frees the leases of the other, which is still running. The same runs execute twice, and the log blames slow probes and a failed upgrade.

The report is right on all three points. One precision: the duplicates come in bursts because only a *connection* flips the stored boot ID. Between two reconnects, the leases protect the runs normally.

## Problem

Line numbers are on `7422fb4a3`.

1. **Any other boot ID counts as a restart.** `ReleaseLeasesOnNewBoot` (`server/internal/checkworker/checkjobsvc/service.go:1631`) compares the connecting boot ID with the single `workers.boot_id`. When they differ, it frees every lease of the worker claimed so far. It never asks whether the previous boot still has a connection, or whether it already saw this boot. `runAgentConnection` calls it on every reconnect (`server/internal/handlers/agentws/handler.go:1139`), so with processes A and B, A's reconnect frees B's leases, then B's frees A's, forever.
2. **The lost-lease line has one explanation.** `ObserveAgentRelease` (`checkjobsvc/lease_metrics.go:83`) always says "arrived after its lease expired". The release sets `lease_token` to NULL and keeps no trace of why.
3. **The upgrade gives up early.** `tryAcquireUpgradeSlot` (`handlers/agentws/upgrade.go:403`) tests `attempts >= maxUpgradeAttempts` before it loads the region's slot. `attempts` is per agent, so the second connection logs "did not come back" right after the first was asked, while the slot's deadline is still 10 minutes away. `releaseFailedUpgrade` (same file) has the same flaw: a drifted reconnect of the *other* process frees the slot and logs "restarted for its upgrade but came back on its old version".

**Reproduced** with a throwaway test in `handlers/agentws` (SQLite): `boot-1` connects and claims a job, `boot-2` connects with the same keys while the first connection is open. The lease is freed at once, `boot-2` claims the same job, and the result of `boot-1` is recorded, then answered `CONFLICT` with the "lease expired" WARN. When `boot-1` reconnects, the lease of `boot-2` is freed in turn.

Two facts constrain the fix:

- **A short overlap is normal.** `web/docs/docs/features/private-locations.md` (High availability) tells Kubernetes users to keep the default rolling update, where the new pod starts before the old one stops. That must not raise a warning.
- **An open connection is not proof of life.** After a power cut, the server only notices after two keepalive cycles (25 s each by default, up to 30 min with an idle window). The restarted agent must still get its leases back quickly.

## Why a spec

- A migration.
- Correctness hinges on concurrency, across server replicas.
- An API field and a dashboard change.
- Well over 4 source files.

## Proposal

### 1. Remember the boots of an agent

New migration (the next free number: `070_v0_79_0` is released), Postgres and SQLite:

- Table `agent_boots`, primary key `(agent_uid, boot_id)`: `first_seen_at`, `last_seen_at`, `conn_id` (NULL when the boot has no open connection). Deleted with the agent, pruned 7 days after `last_seen_at`.
- `check_jobs.lease_boot_id`: the boot that claimed the lease, NULL for an in-process worker or an agent without a boot ID. Set by the agent claim, cleared wherever `lease_token` is.
- `check_jobs.revoked_lease_token`: the token of the last lease freed by a new boot (part 3).

The connection inserts or refreshes its row before the hello frame. It refreshes `last_seen_at` where `UpdateAgentLastSeen` is already called, no more often. On close it sets `conn_id` to NULL only if it is still its own, as `connRegistry.remove` does.

`workers.boot_id` is still written, for replicas on the previous version.

### 2. Free leases only for a real restart

When boot B connects:

| Situation | Action |
|---|---|
| B is known: it has a row, or equals `workers.boot_id` | Free nothing. A known process that reconnects is never a restart. This alone stops the flip-flop, even when a load balancer cuts both connections at the same time. |
| B is new, the worker never had a boot ID | Store it, free nothing (as today). |
| B is new, no other boot has an open connection | Restart: free the leases before the hello (as today). |
| B is new, another boot A has a `conn_id` | Ask A for a sign of life (below). |

**Sign of life.** Publish `agent.probe` with the agent UID on the notifier (`internal/notifier`, which reaches every replica on Postgres). Each replica holding a connection of this agent pings it at once and, on a pong or any frame, refreshes the boot's `last_seen_at`. B waits at most 5 seconds, **without delaying its hello or its claims**:

- A's `last_seen_at` moves past B's connection time: A is alive, free nothing.
- Nothing after 5 seconds: A is dead, free its leases.

The release takes only the leases claimed before B connected (`claimedBefore`, the existing guard) whose `lease_boot_id` is NULL or belongs to a boot that is not alive. It never takes B's own. Compare database timestamps written by one clock source (the database's), not the clocks of two replicas.

If B disconnects or the server stops during the wait, the leases expire normally. The same applies when A exits after having been seen alive. Say both in the interface comment.

### 3. Say why a lease was lost

The new-boot release copies `lease_token` to `revoked_lease_token`. `workers.Service` passes to `ObserveAgentRelease` whether the result's token equals it. The WARN then reads "Agent result refused: its lease was released when another process of the same agent connected". Otherwise the current text stays. `solidping_check_lease_lost_total` counts both, as today.

### 4. Say that the identity is shared

An agent's identity is **shared** when two of its boots are live (`regions.LivenessWindow`) and have been seen side by side for at least 2 minutes: the older boot's `last_seen_at` is at least 2 minutes after the newer one's `first_seen_at`. A rolling update or a restart stays below that. The state clears by itself once one of the two stops being seen.

- **Log**: one WARN per agent per hour (reuse `DeprecationThrottle`, as `legacyWarn` does): `two processes use the identity of this agent: enroll the second one separately`, with the agent UID and both boot IDs.
- **API**: `identitySharedSince` (nullable timestamp) on the agent, in the list and the detail, and in `openapi.yaml`. Boot IDs stay in the server log.
- **Dashboard**: on the private locations page, a warning badge "Shared identity" on the agent's row. On the agent's page, a warning `Alert`: "Two processes use the identity of this agent. Stop one of them, or enroll it separately so that it gets its own keys.", with a link to the docs section. `data-testid`: `agent-shared-identity-badge-<uid>` and `agent-shared-identity-alert`. Strings in every locale (`locale-parity.test.ts`). Usable on mobile.

### 5. Upgrade

- `tryAcquireUpgradeSlot` loads the slot first. While this agent holds it, unreleased and before its deadline, return without a WARN. After the deadline, the current WARN stays.
- `releaseFailedUpgrade` acts only when the connecting boot was first seen after the slot was taken (`agent_boots.first_seen_at` after the slot's `updated_at`). An agent without a boot ID keeps the current behavior.

### Tests

In `handlers/agentws`, on SQLite, with the timings injected (no sleeping for 5 seconds or 2 minutes):

- Two active connections, same keys, different boot IDs: no lease freed, the second claim gets no job already leased, one result per run, no lost-lease WARN. Then each side reconnects in turn, and both at once: still nothing freed. This fails today.
- Old connection open but silent (a peer that never answers pings): the leases are freed after the sign-of-life timeout, not after the keepalive's. The hello of the new process is not delayed.
- `TestAgentRestartFreesLeasesReconnectKeepsThem` still passes unchanged.
- New boot releasing after having claimed: its own leases stay.
- Overlap shorter than the threshold: no WARN, `identitySharedSince` null. Longer: one WARN with both boot IDs over many frames, field set, then null again once one process is gone.
- Upgrade: the second connection logs nothing before the deadline, and the WARN after it.

In `checkjobsvc`: both messages of `ObserveAgentRelease`, and the release on SQLite and Postgres. On Postgres: two handlers on one database (as `upgrade_postgres_internal_test.go`), the probe crossing replicas.

Dashboard: a Vitest test for the badge and the alert, present and absent. Before and after screenshots in the PR.

### Docs

- `web/docs/docs/features/private-locations.md`: a "Two processes with the same identity" section (what the badge means, how to fix it, `Since v<next release>`). High availability: fix the garbled "Never point two pod replicas at the same keys Secret" sentence and link to the section.
- `wiki/features/deported-agents.md`, `wiki/api-specification/agents.md`, `wiki/runbooks/operations-gotchas.md`, `wiki/features/agent-auto-upgrade.md`: they say a changed boot ID frees the leases.
- The comments of `models.Worker.BootID` and `ReleaseLeasesOnNewBoot`.

### Out of scope

- Refusing the second connection: during a rolling update it is the good one.
- `connRegistry` keeps one connection per agent, so with a shared identity a screenshot request can reach the wrong process. The remedy is the same: enroll the second one.

## Open questions

1. **Should the shared identity also notify someone (event, email)?** Recommended: no, only the dashboard and the log. Once the leases are safe, checks run correctly, so it is a configuration mistake and not an outage. Trade-off: an owner who never opens the page does not learn it.
2. **Is a 2-minute overlap the right threshold?** Recommended: yes. It covers a rolling update with a slow drain, and a copied volume runs for hours. Trade-off: two processes that overlap for less are never reported, though their leases are protected from the start.

## Closing the issue

This spec closes fclairamb/solidping-business#263. The implementing PR body **must** carry the line `Closes fclairamb/solidping-business#263`. When the spec is archived to `specs/done/`, verify the issue is closed and, if it is not:

    gh issue close 263 --repo fclairamb/solidping-business --comment "Implemented by <PR or commit>; spec: <archived spec path>"
