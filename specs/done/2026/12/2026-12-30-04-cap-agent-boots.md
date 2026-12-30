---
model: opus
effort: high
pr: own
automerge: false
---

# One agent can record an unlimited number of processes, and the server compares them all

## Problem

From security advisory GHSA-7q5r-gfvh-j68c.

Severity: High. Who can trigger it: an admin of any organization, with an agent they enrolled themselves (anyone, where self-registration is open), or the holder of an agent key.

Spec 2026-12-30-01 (#1947) records each process of an agent in `agent_boots`, one row per boot ID. The agent chooses that ID. Nothing limits how many an agent may record, and several paths load and compare all of them, so one organization can make the API server spend CPU and memory without a bound. On a shared server, every organization is affected.

- `server/internal/handlers/agentws/boots.go:51` (`registerBoot`) records the boot ID of every connection. `ValidBootID` (`server/internal/checkworker/checkjobsvc/boot_release.go`) checks its length only.
- `server/internal/agentboots/agentboots.go:44` (`Connect`) inserts one row per `(agent_uid, boot_id)`. `Prune` (`:115`) only removes the rows last seen more than 7 days ago.
- `agentboots.go:94` (`List`) loads every row, in the transaction of each new connection (`ReleaseLeasesOnNewBoot`), in `ReleaseSilentBootLeases`, in the periodic check of each connection (`agentws/boots.go:209`), and in both agent lists (`server/internal/handlers/agents/service.go:891` and `:1198`).
- `agentboots.go:142` (`FindShared`) compares every pair of the rows seen within the liveness window, and takes no context. The window is 5 minutes, or up to 2.5 hours with the idle time the agent sets for itself.
- `/api/v1/agent/ws` is exempt from the HTTP rate limiter (`server/internal/middleware/ratelimit.go:213`).

Measured on 34ff17383 (SQLite, laptop): the server accepted and kept over 500 new boot IDs per second from one agent. Listing the agents of the organization took 0.9 ms with 2 boot IDs, 0.78 s with 10,000 and 13 s with 40,000. The effect on a whole server was not tested, nor was memory use.

No released version is affected: #1947 was merged after v0.80.0. This should be merged before v0.81.0 is released.

## Proposal

1. `server/internal/agentboots/agentboots.go`: add `MaxPerAgent` (20). `Connect`, in the caller's transaction, deletes the rows of the agent beyond the 20 seen last after it inserts. Never delete the row it just wrote. Keep first the rows with an open connection (`conn_id` not null) and a recent `last_seen_at`: a live process must not lose its row to a flood, or its leases would be freed as those of a silent one.
2. `List`: bound the read in SQL to `MaxPerAgent` rows per agent, most recently seen first, so rows written before this fix cannot be loaded either. PostgreSQL and SQLite both support `row_number() over (partition by agent_uid order by last_seen_at desc)`.
3. `FindShared`: keep its result, but sort by `first_seen_at` and do one pass instead of comparing every pair.
4. `server/internal/handlers/agentws/handler.go` (`serveReconnect`): limit how often one agent may connect with a boot ID the server does not know, per agent UID and after the signature is checked, before anything is written. Over the limit, answer 429 with `Retry-After`. A reconnect with a known boot ID is never limited, so a network blip still recovers at once. The limit must let a crash-looping container through at its usual rate (suggested: 30 new boot IDs per 10 minutes).
5. Check that the agent waits before it retries after a 429 (`server/internal/checkworker/backend/ws.go`), as it does for its other refusals.

## Tests

- `server/internal/agentboots/agentboots_test.go`: recording many boot IDs leaves at most `MaxPerAgent` rows. Fails before the fix.
- Same file: the row of a process with an open connection that is still heard from survives the flood.
- Same file: `List` returns at most `MaxPerAgent` rows per agent when the table already holds more, and does not mix agents.
- Same file: `FindShared` gives the same answer as the current version on a table of cases (restart, rolling update, two live processes, three processes).
- `server/internal/handlers/agentws/shared_identity_test.go`: an agent connecting with new boot IDs over the limit gets 429 and nothing is written. Fails before the fix.
- Positive controls, same file: a reconnect with a known boot ID is accepted while the limit is reached, two live processes are still reported, and a restarted agent still frees the leases of the process it replaces.
- The database cases run on SQLite and PostgreSQL.

## To verify

- Whether system agents that share one enrollment token each have their own agent UID (expected, spec 2026-07-27-01), so a fleet restart does not reach the limit of one agent.
