---
model: opus
effort: high
pr: own
automerge: false
---

# One organization can take every result script slot, and the other ones get false errors

## Problem

Found by the security scan of 2026-12-30 (finding N2).

Severity: Medium. Who can trigger it: any `user` who can create a check on a server shared by several organizations. Where self-registration is open, that is anyone.

Result scripts (spec 2026-12-29-01, #1929) share 4 slots per process, whatever the organization (`server/internal/resultscript/resultscript.go:31` and `:69`). A script that never ends holds its slot for its whole second, so a process runs about 4 of them per second. A result that gets no slot within 10 seconds is not judged (`acquire`, `:142`).

One organization can keep the 4 slots busy:

- Heartbeats run their script on the API server, on every beat. The only cap is per check, one beat per second (`BeatLimiter`), and `/api/v1/heartbeat/` is exempt from the HTTP rate limiter (`server/internal/middleware/ratelimit.go`). The free plan allows 100 checks, and heartbeats do not count toward the checks per minute. About 5 heartbeat checks are enough.
- Emails have no cap at all, not even per check (`server/internal/handlers/emailcheck/result_script.go`). They are handled one after the other (`dispatch`, `server/internal/jmap/manager.go`), so each slow script also delays the emails of every other organization.

What the other organizations see, on any check with a result script handled by the same process:

- A heartbeat gets a `503` and is not recorded (`server/internal/handlers/heartbeat/result_script.go`). A sender that does not try again ends up with an overdue check and an incident.
- An email, an active check or an MQTT message is recorded as `error` (`ApplyOrFail`, `resultscript.go:101`), which can open an incident although the target is fine.
- An active check also holds its worker's runner for the 10 seconds of waiting.

Measured on 34ff17383 with `Apply`, 20 checks of one organization at the one beat per second they are allowed, each with a script that never ends: a script of another organization, which takes 2 ms on an idle process, waited 10 seconds and gave `error` 5 times out of 5.

No released version is affected: #1929 was merged after v0.80.0.

## Proposal

1. `server/internal/resultscript/resultscript.go`: `Apply` and `ApplyOrFail` take the organization's UID, and `acquire` lets one organization hold at most 2 of the 4 slots. Waiting must be fair between organizations: serve the waiting organizations in turn, not the waiting results in order, or a long queue of one organization still makes the others time out. `testruns.Limiter` (`server/internal/testruns/limiter.go`) has a cap per organization, but it polls and is not fair, so it cannot be reused as is.
2. Bound how many results of one organization may wait at once (suggested: 20). Over it, refuse at once with `ErrBusy`, so a flood does not hold HTTP requests or runners for 10 seconds.
3. Pass the organization at every call: `server/internal/handlers/heartbeat/result_script.go` and `server/internal/handlers/emailcheck/result_script.go` (`check.OrganizationUID`), `server/internal/checkworker/result_script.go` (`job.OrganizationUID`, for the check itself and for the checks listening through it).
4. Emails: apply the per check limit heartbeats have (`BeatLimiter`). An email over it is recorded as an `error` that says so, without running the script: the sender cannot be told to try again.
5. `web/docs/docs/features/result-script.md`, section Limits: say that an organization runs at most 2 scripts at once per server process, and give the limit on emails.

## Tests

- `server/internal/resultscript/resultscript_test.go`: one organization fills its slots with scripts that never end and keeps a queue waiting, and a script of another organization still runs and gives its own verdict well under the 10 seconds. Fails before the fix.
- Same file, with several organizations waiting: each gets its turn. Fails before the fix.
- Same file: over the waiting limit, `Apply` returns `ErrBusy` at once and leaves the result untouched.
- Positive control, same file: with a single organization, its scripts all run, never more than 2 at once, and a slot is given back after a timeout or an exception.
- `server/internal/handlers/emailcheck`: over the limit, an email is recorded as `error` and its script does not run. Under it, the script's verdict is recorded.
- `server/internal/handlers/heartbeat`: a beat of another organization is recorded while the first one floods.

## To verify

- Whether a private location's agent needs anything: it only runs the checks of one organization, so the cap of 2 would slow it down for no gain. If so, keep the 4 slots there.
