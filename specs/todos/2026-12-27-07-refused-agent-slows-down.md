---
model: opus
effort: medium
---

# An agent that was revoked or deleted keeps dialing every 5 to 30 seconds, forever

GitHub Issue: https://github.com/fclairamb/solidping-business/issues/248 (point 2, agent side)

## Source

A daily log review: an agent that was revoked, then deleted, dialed about every 5 s while it was revoked and every 30 s after its deletion, for days. The server side is fixed (`agent connection refused`, `agentws/refusals.go`): the log names the agent and the reason. The agent still hammers, and its own log never says plainly what happened.

The report supposed an old version or another client, because the rates do not match the backoff of the reconnect supervisor (5 s to 60 s). **That is wrong: the current agent does it**, through two other paths.

## Problem

Three independent loops dial, and only the first one backs off:

1. The supervisor, `reconnectUntilConnected` (`server/internal/checkworker/backend/ws.go:955`): 5 s, doubling to 60 s.
2. Every request: `request` → `ensureConn` (`:844`) → `dialOnce(paced)` (`:866`), paced at `reconnectBackoff` (5 s). The fetcher retries a failed claim every `claimRetryDelay` (5 s, `checkworker/worker.go:1031`): **that is the 5 s rate**.
3. A process that starts while refused never gets past `Register`: `retryRegister` (`checkworker/register_retry.go`) doubles from 1 s to `registerRetryMax` (30 s, `worker.go:123`): **that is the 30 s rate**.

Reproduced locally, with a revoked then deleted agent: a refused dial every 5 s from the fetcher next to the supervisor's. After a restart without a token, the dials settle at exactly one every 30 s.

`dial` (`:1279`) makes a 401 `ErrAuthRefused` but gives a 403 no sentinel, so no caller can tell a revocation. The refusal is not a connection loss for `isConnLoss` (`checkworker/conn_outage.go`) either, so the fetcher logs an ERROR "Failed to claim jobs" every 5 s.

## Why a spec

- *Fix plus test over ~4 source files or ~150 changed lines*: `ws.go`, `register_retry.go`, `conn_outage.go`, their tests and the docs.
- *Correctness hinging on concurrency*: the pace has to be shared by the supervisor, the claims, the submits and the registration, without a sleeping dial holding `dialMu`.

## Proposal

### 1. Know a refusal

- A sentinel for the 403 (`ErrAgentRevoked`), next to `ErrAuthRefused`.
- A dial is **refused** when the stored identity got a 403, or got a 401 and no enrollment token is configured. No answer, a 5xx and any other status keep today's behaviour.

### 2. One pace for every path

- `WSBackend` keeps, under `mu`, the refusal in progress: its error, the time of the next dial and the current delay. `dialOnce` is the only place that reads and sets it, so every path obeys it.
- Before the next dial is due, `dialOnce` returns the refusal at once, without dialing and without sleeping under `dialMu`, for paced and unpaced callers.
- Delays: 1 min after the first refusal, then doubling up to 10 min, with the existing ±20% jitter. The short first step covers a refusal that ends quickly.
- **It never gives up**: the agent keeps trying at that pace, so it comes back alone when the refusal ends (its clock is corrected, the server or its database is restored). A successful connection clears the state. So does a dial that fails in another way (no answer, 5xx), which goes back to the normal backoff.
- The state is in memory only: a restart dials at once. This is what an operator does after fixing the cause.
- The supervisor waits for the time the refusal gives, not for its own delay.
- `retryRegister` waits for it too: let the error carry the time left (a typed error read with `errors.As`), and use it when it is longer than its own delay. Another backend's errors change nothing.

### 3. With an enrollment token, the path stays

`dialReconnectOrEnroll` (`:916`) is unchanged: a 401 on the stored identity enrolls again at once with the token, and a 403 never does (a multi-use token must not undo a revocation). A first enrollment (no stored identity) is unchanged too.

### 4. Say it clearly, once

- One ERROR when a refusal starts, in plain words, with the agent UID, the status and `retry_in`. On 403: this agent was revoked, enroll it again with a new token or stop it. On 401: the server does not accept this agent: it was deleted, or its clock is wrong; enroll it with a token, check the clock, or stop it. Do not claim it was deleted for sure: a 401 is also a clock skew or a bad signature.
- Then one WARN per real dial, not per caller. A change of status (403, then 401) logs the ERROR again. One INFO when the agent is accepted again (`agent reconnected` is enough).
- Requests answered from the refusal in progress must not add a line each: make `isConnLoss` recognise the refusal, so that the worker's outage logs one WARN and a summary. Check the other callers of `request` (the worker task loop, `checkworker/tasks/loop.go`, logs a WARN per failed claim).

### 5. Docs

- `web/docs/docs/internal/agent-websocket-protocol.md`: the 401 and 403 rows say how slowly a client must retry (the ESP32 agent follows this page).
- `web/docs/docs/features/private-locations.md` (where it explains that a revoked agent gets a 403) and `wiki/features/deported-agents.md`.

## Tests

Clock and delays injected, no real sleeping. Against the fake server (`ws_reconnect_test.go`), counting the dials it receives:

- 403, and 401 without a token: with the supervisor, repeated claims and a registration all running, one dial per delay, and the delays go 1, 2, 4, 8, 10, 10 min (before jitter).
- The refusal ends: the next due dial connects without a restart, and the delay starts again at 1 min on a later refusal.
- 401 with a token: re-enrolls on the first refusal, without waiting. 403 with a token: never enrolls, slows down.
- 5xx and no answer: today's backoff, also right after a refusal.
- A process started while refused: `retryRegister` dials at that pace, then registers once accepted. Its existing tests pass unchanged for other errors.
- Logs: one ERROR per refusal and status, no ERROR per claim.
- `-race`; and a request made during a refusal returns at once.

## Open questions

- **A token that is refused as well.** A one-shot token often stays in the environment after the enrollment. A deleted agent with such a spent token gets two 401 per try, every 5 s, and the report only asks to slow down agents without a token. **Recommended: slow it down too**, once the server has refused both the identity and the token. Each try still does the reconnect then the enrollment, so the path of section 3 is the same. The first re-enrollment stays immediate, and a new token means a restart, which dials at once. Trade-off: a token refused by mistake takes up to 10 min to be tried again.

## Out of scope

The ESP32 agent (another repository), agents already deployed (they need the upgrade), and blocking an agent on the server.

## Closing the issue

This spec covers the agent side of point 2 of fclairamb/solidping-business#248. The implementing PR body **must** carry `Closes fclairamb/solidping-business#248`. When the spec is archived to `specs/done/`, verify the issue is closed and, if not, close it by hand:

    gh issue close 248 --repo fclairamb/solidping-business --comment "Implemented by <PR or commit>; spec: <archived spec path>"
