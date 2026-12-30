---
model: sonnet
effort: medium
pr: own
automerge: false
---

# A check whose chosen agent cannot run it is not an unexplained "No data"

GitHub Issue: https://github.com/fclairamb/solidping-business/issues/265

Finding 2 of the issue. Finding 1 (a stopping worker lost the result it was saving) is fixed by `submitContext` in `server/internal/checkworker/submit.go`.

## Source

A check of a private location runs on one chosen agent ("Run on", spec `2026-12-28-01`), and that agent does not support the check type: an `ssh` check on a small board, next to a full agent. No agent may claim the job, so the check goes to "No data" and stays there. The platform watchdog then warns on each run that "SolidPing itself stopped running it", with a hint to look at the scheduler. That is wrong: the setting of the check is the cause.

The report is right about the watchdog. About the check page it is only partly right, see point 3 below.

## Problem

Found by reading the code at `8fe6de741`, not reproduced on a running server.

1. **The watchdog only looks at the region.** `unexplainedStaleChecks` (`server/internal/watchdog/detect_stale_checks.go:172`) keeps a stale check as soon as one of its regions has an awake worker. For a check with an agent, another agent of the location being awake explains nothing: `AgentScopeWhere` (`checkworker/checkjobsvc/service.go`) only hands the job to the chosen one.
2. **It could not tell anyway.** `models.StaleCheckPlacement` (`db/models/check_freshness.go`) carries neither the agent nor the type of the check. `ListStaleCheckPlacements` does not select them (`db/postgres/check_freshness.go:188`, `db/sqlite/check_freshness.go:186`).
3. **The check page gives the reason, not always the way out.** `GetCheck` already returns `AGENT_CANNOT_RUN_TYPE`, `AGENT_NO_ICMP` and `AGENT_CANNOT_READ_SECRETS` in `regionWarnings` (`handlers/checks/service.go:2227`), and `CheckAgentNotice` (`web/dash0/src/components/checks/check-agent-notice.tsx`) shows them, as well as an offline, revoked or deleted agent. What is missing:
   - nothing on these alerts leads to the fix. The relay button of `AgentWarnings` needs its `relay` prop, which only the form passes. An offline agent has a link for admins only, and it opens the agent, not the check's setting;
   - the text is in the future tense ("the check will not run there") on a check that has already stopped.

## Why a spec

- A product decision the report does not settle: what the operator still sees (see Open questions).
- More than 4 source files: both SQL dialects, a rule shared by two packages, the watchdog, its log, the dashboard and every locale.

## Proposal

### 1. One rule for "this agent cannot run this check"

Add to `server/internal/checkagent` a pure function that returns why the chosen agent does not run a check, or nothing. In this order:

| Reason | Condition |
|---|---|
| `deleted`, `revoked`, `offline` | `checkagent.Status` |
| `cannotRunType` | `!checkjobsvc.AgentRuns(type, capabilities, described)` |
| `noIcmp` | an `icmp` check and `checkjobsvc.NoICMPFromCapabilities` |
| `cannotReadSecrets` | `!sealing.AgentOpens(agent, capabilities, sealed)` |

- An agent that never reported its capabilities gives no capability reason, as today in `agentWarnings` (`handlers/checks/agent_choice.go`).
- Move the lookup of the capabilities (`agentCapabilities`: the description, else the worker row) next to it.
- `agentWarnings` uses the function for its three capability warnings. Its codes, messages and order do not change. In particular it keeps reporting `AGENT_CANNOT_READ_SECRETS` together with a type warning, and still adds nothing for an offline agent.

### 2. Watchdog

- `StaleCheckPlacement` and both queries get the check's `agent_uid`, `type` and `config_sealed`. Read them from `checks`, not from `check_jobs`, which may have no row. No migration.
- `detectStaleChecks` loads the chosen agents of the stale checks in one query, across organizations, deleted ones included, and the capabilities of those that need it. No query when no stale check has an agent.
- A stale check with a reason from section 1 leaves the `unexplained` anomaly: neither its count nor its severity includes it.
- Those checks go into a second anomaly of the same detector: subject `chosen-agent`, always `SeverityInfo`, folded into one with the count and the three longest-silent checks. Each line names the check, the agent and the cause: `acme/ssh-nas: the agent "board" chosen for it cannot run ssh checks`, `... is offline`. The remediation says that it is the organization's to fix, on the check: choose another agent, or go through the relay of the location.
- A check with a healthy chosen agent, or with none, is judged exactly as today, idle windows included.
- If the agents cannot be read, the detector fails, as it does without region health. It must not guess.
- `report.StaleChecks` (`watchdog.go:286`) sums a detector's anomalies. It must keep counting the unexplained ones only, so count by subject.
- `logWatchdogReport` (`jobs/jobtypes/job_platform_watchdog.go`) logs every anomaly at WARN. Log a `SeverityInfo` one at INFO.
- `solidping_checks_stale` does not change: it counts "No data" checks, whatever the cause.

### 3. Check page

- In `CheckAgentNotice`, give the "cannot run", "no ICMP", "cannot read secrets" and "away" alerts a button to the edit page of the check, "Change where it runs", for whoever can edit the check. The form already offers the other agents and the relay, so the page does not repeat the choice.
- When the status of the check is `stale`, the "cannot run" and "no ICMP" texts are in the present: "board cannot run this type of check, so it has no data." Otherwise they stay as they are.
- Kebab-case `data-testid` on the button, mobile layout, every dashboard locale.
- No API or OpenAPI change.

### 4. Documentation

- `wiki/features/platform-watchdog.md`, section `stale-checks`: the second subject, its severity, and what it leaves out of `unexplained`.
- `web/docs/docs/features/incidents.md`, "No data": a chosen agent that is offline or cannot run the check is a cause, and the check page says so.

## Open questions

1. **What does the operator still see of these checks?**
   - **Recommended: an `info` anomaly.** It stays in the log and the metrics with its cause, and the digest leaves it out at the default `minSeverity` (`warning`). The operator of a hosted instance cannot fix a customer's setting. Trade-off: on a self-hosted instance the operator is often also the owner of the check, and gets no email. The check page and the location's monitor, which goes Down for an offline chosen agent, still tell them.
   - Alternative: a `warning` with the right cause. Nothing is missed, but a badly configured check mails the operator every day until its owner changes it.

## Out of scope

- Telling the owner of the check by email. An offline agent is already the location monitor's to report.
- Refusing to save a check on an agent that cannot run it: spec `2026-12-28-01` decided that it is a warning.
- Checks with "Any agent" in a location where no agent runs the type.

## Tests

- [ ] The function of section 1, one case per reason, their order, and an agent that never reported its capabilities.
- [ ] Watchdog, with another agent of the location awake in each case: the chosen agent does not run the type, is offline, revoked, deleted, cannot ping (an `icmp` check), cannot open the secrets. Each is out of `unexplained`, and named with its cause in `chosen-agent`.
- [ ] Positive controls: a stale check whose chosen agent is online and able stays `unexplained`, and so does one without a chosen agent.
- [ ] One of each in the same run: two anomalies, and `report.StaleChecks` is 1.
- [ ] `ListStaleCheckPlacements` returns the new columns, SQLite and Postgres.
- [ ] The `info` anomaly is logged at INFO, and the digest leaves it out at the default `minSeverity`.
- [ ] The existing tests of `agentWarnings` pass unchanged.
- [ ] Vitest on `CheckAgentNotice`: the button, for an editor and not for a viewer, and the text of a stale check. Playwright in `check-agent-choice.spec.ts`, desktop and mobile: from the page of a check whose agent cannot run it, the button opens the form, which offers the relay.

## Closing the issue

This spec closes fclairamb/solidping-business#265 (its finding 2). The implementing PR body **must** carry `Closes fclairamb/solidping-business#265`. When the spec is archived to `specs/done/`, verify that the issue is closed, and if not close it by hand:

    gh issue close 265 --repo fclairamb/solidping-business --comment "Implemented by <PR or commit>; spec: <archived spec path>"
