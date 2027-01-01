---
model: opus
effort: high
pr: own
---

# A heartbeat expects its job at the times of a cron expression

## Problem
A heartbeat only knows a fixed period. A job that runs at 3:15 from Monday to Friday cannot be watched with one:

| Period | A run missed on Tuesday | Weekend |
|---|---|---|
| 24 h | detected | false alarm from Saturday 3:15 to Monday 3:15, every week |
| 72 h | never detected: Wednesday's beat resets the period | silent |
| Cron with 30 min of grace | alert on Tuesday at 3:45 | silent |

There is also no grace time (a beat is late one second after the period), and a run that started may last 2 periods, whatever the job.

Two defects of today's heartbeats, both reproduced on a test server built from `main` (e7e39bc):

- **A heartbeat with a long period goes down falsely.** `GetLastSignalForChecks` reads raw rows only, and they are rolled up and deleted after 24 h by default. With a period of 7 days and a beat 3 days old, the evaluation wrote "No heartbeat received" and the check left `up`.
- **The incident opens one evaluation late.** The confirmation period (120 s by default) is only read when a new result arrives (`handlers/incidents/service.go`). With a period of 1 min and a confirmation of 5 s, the incident opened 60 s after the failure. A daily heartbeat waits for the next day.

## Proposal

### 1. Database
Seven nullable columns on `checks`, no new table. `checks` already holds the live state of a check (status, streak, `first_failure_at`), written on each result. `check_jobs` does not fit: its rows can be deleted and created again when a check is edited.

Next free migration number, both engines (`073_v0_82_0.tx.up.sql` today: 072 shipped in v0.81.0, so it is frozen). Check the tags again before writing it, and append to an unreleased file if there is one.

```sql
-- Settings
alter table checks add column if not exists cron_expression text;
alter table checks add column if not exists cron_timezone   text;
alter table checks add column if not exists grace_seconds   integer check (grace_seconds >= 0);
alter table checks add column if not exists max_run_seconds integer check (max_run_seconds > 0);
alter table checks add constraint checks_cron_timezone_check
  check ((cron_expression is null) = (cron_timezone is null));

-- State, written by the server
alter table checks add column if not exists expected_at      timestamptz;
alter table checks add column if not exists last_beat_at     timestamptz;
alter table checks add column if not exists last_beat_status smallint;
```

| Column | Meaning |
|---|---|
| `cron_expression` | When the job runs. NULL: the check follows `period`. |
| `cron_timezone` | IANA name. Set if and only if `cron_expression` is. |
| `grace_seconds` | Accepted delay. NULL: none, the rules of today. |
| `max_run_seconds` | How long a started run may last. NULL: 2 periods, or with a cron the next occurrence plus the grace. |
| `expected_at` | The occurrence awaited. NULL without a cron. |
| `last_beat_at` | Time of the last inbound signal. When it was `running`, the start of the run. |
| `last_beat_status` | Raw status of that signal, before inversion (`resultinvert.RawStatus`). |

- The PostgreSQL file carries a `comment on column` for each. SQLite has no `add column if not exists` and no `add constraint`: follow the previous SQLite files, and let the service enforce the pair.
- `period` stays NOT NULL. With a cron, the server writes the longest gap between two occurrences (72 h in the example), so staleness, reopen cooldown and correlation keep working. It is read-only then.
- No backfill. The state is filled by the next beat, or by the first evaluation from the newest raw signal still there.

### 2. Last signal (fixes the first defect)
- `recordBeat` writes `last_beat_at` and `last_beat_status`, for the three transports. A beat never moves `last_beat_at` back.
- The evaluation of every heartbeat reads these columns first and falls back on `GetLastSignalForChecks` when they are NULL. The link to the last signal (`lastSignalResultUid`) is given only while its raw row exists.
- Same for `email` checks if the change stays small, because they have the same defect. Otherwise say so in the PR.

### 3. Cron package
`server/internal/cronexpr`, without dependency: `Parse`, `Next(after, location)`, longest and shortest gap.
- 5 fields, month and day names, lists, ranges, steps, `0` and `7` for Sunday, `@hourly`, `@daily`, `@midnight`, `@weekly`, `@monthly`, `@yearly`, `@annually`.
- Vixie rule: when day of month and day of week are both restricted, either one matches.
- Refused with a message that names the field: `@reboot`, seconds, `L`, `W`, `#`, and an expression that matches no date.
- Daylight saving: a fixed time inside the skipped hour is not expected that day. A fixed time inside the repeated hour is expected once, the first time. An expression with a wildcard hour follows real hours.
- Gaps are measured over enough occurrences to be right for yearly and leap-day expressions, with a bound on the work.

The cron parser of the website (`solidping-website`, `src/lib/tools/cron.ts`) follows the same rules: reuse its test vectors.

### 4. Evaluation by deadline
It applies to a heartbeat with a cron or with `grace_seconds`. Every other heartbeat keeps the rules and the rows of today, apart from section 2.

Deadline = `expected_at` + grace with a cron, `last_beat_at` + period + grace without one.

- **Good beat on time**: `expected_at` moves to the next occurrence. The evaluation writes no row, so an occurrence that was met counts once.
- **Nothing at the deadline**: one `down` row, "Heartbeat missed", with `expectedAt`, `deadlineAt` and `timezone` in its output. `expected_at` moves on.
- **Early beat**: it counts for the coming occurrence when it arrives at most 5 minutes before it, and at most 10 % of the gap between the two occurrences. Earlier, it is recorded, it closes an open incident, and the coming occurrence is still awaited.
- **Late beat**: it is `up` and closes the incident. The missed row stays.
- **Duplicate beat**: recorded, nothing else.
- **`running`**: the deadline becomes the start plus `max_run_seconds`. Occurrences that fall during the run are covered by it. Past the deadline: `timeout`, "Run started but never completed".
- **`down` or `error`**: incident at once, and the occurrence is answered.
- **Confirmation and recovery are 0** in this mode: the grace replaces them, the incident opens at the deadline and closes at the first good beat. The server stores 0 when the mode is turned on, and refuses another value.
- **New check**: the first occurrence awaited is at least 1 hour after the creation.
- **Edit of the schedule, timezone or grace, or check enabled again**: `expected_at` is computed again from now.
- **Maintenance, inverted checks and result scripts**: as today.
- **After a server stop that covered several occurrences**: one missed row at most, for the last one whose deadline passed, then the next future occurrence.

Concurrency:
- `expected_at` only moves with an update conditional on its previous value, in the same transaction as the missed row. A beat that lands during the evaluation wins, and the evaluation then writes nothing.
- A beat does not have to move the job: at its `scheduled_at` the evaluation reads the state, and reschedules itself at the next deadline. The exception is a beat that brings the deadline forward (`running` with a short `max_run_seconds`, or a beat before the awaited occurrence), which pulls `scheduled_at` earlier.
- The lease of a passive job is capped at 2 minutes. Today `LeaseDuration` is the period plus a margin, so a crash during an evaluation could hold a weekday job back for 72 h.

### 5. API
```json
{
  "type": "heartbeat",
  "name": "Nightly backup",
  "config": {},
  "schedule": { "cron": "15 3 * * 1-5", "timezone": "Europe/Paris" },
  "graceSeconds": 1800,
  "maxRunSeconds": 3600
}
```
- Responses repeat these fields and add, read-only, `heartbeat: { expectedAt, deadlineAt, lastBeatAt, runStartedAt }`.
- `"schedule": null` with a `period` goes back to a period. `schedule` with `period`, or `period` alone on a cron check, is a `VALIDATION_ERROR`.
- Also refused: these fields on another check type, an unknown timezone, a grace not shorter than the shortest gap, a confirmation or recovery other than 0 in this mode.
- `GET /api/v1/orgs/{org}/schedule-preview?cron=…&timezone=…&graceSeconds=…` returns the next 5 occurrences with their deadlines, the shortest and longest gaps, or the validation error. The form shows what this returns: one implementation of the rules.
- `openapi.yaml` in the same PR, and the generated client.
- Config as code (`schedule`, `grace: 30m`, `maxRun: 1h`) in the export, import, validation and diff. Check versions (`checkversion.Snapshot`), templates, duplication and the MCP tools carry the settings, never the state.
- Better Stack importer: `grace` becomes `graceSeconds`, no longer the confirmation period. Update `mapping.md`.

### 6. Dashboard
**Form, Scheduling card of a heartbeat**
- A switch: "At a regular interval" (default, the form of today) or "At fixed times (cron)".
- Cron: expression with a few presets, timezone (`TimezoneCombobox`, prefilled from the browser), and the next 5 occurrences with the time of their alert, from the preview endpoint. An error shows under the field.
- Both modes: grace and maximum run time. The form proposes 30 min of grace with a cron, or half the shortest gap when that is less, and 1 h of run time. With an interval both stay empty by default.
- When the evaluation is by deadline, the incident section replaces confirmation and recovery with one sentence: opened at the end of the grace, closed at the first good signal.

**Check page**
- The header shows the expression and the timezone instead of "Every 1d".
- "Last signal" replaces "Last check" for every heartbeat. A card gives the next signal expected and the time of its alert.
- While the grace runs: a "Signal late" badge. During a run: since when, and until when it may last.
- Recent results get an "Expected at" column for a cron.

**Alerts**: "Expected Tuesday 5 January at 03:15 (Europe/Paris). Nothing received at 03:45, after 30 minutes of grace.", then the last signal and the next occurrence. For a run that is too long: when it started and the limit.

Texts in the 13 languages. Usable on a phone. A new pattern goes in the design reference.

### 7. Documentation
Heartbeat section of `check-types.md`, config as code, API pages, the Better Stack guide, with the version that introduces it.

## Decisions
Validated by the maintainer on 2027-01-01:
- State on `checks`, no new table.
- Confirmation and recovery are hidden and refused when the evaluation is by deadline.
- 30 minutes of grace proposed by default. It is a starting value, not a measure.
- No history of every occurrence: missed ones stay visible as incidents. A table can come later.

## Out of scope
- The second defect for a heartbeat without cron or grace: its confirmation still waits for the next result.
- Cron for `email` and `mqtt-listen` checks, several expressions per check, holidays, a description of the expression in words.
- SDKs, Terraform and Ansible: in their repositories, once the version is released.

## Tests
- `cronexpr`: table of expressions, errors with the field named, Europe/Paris on 28 March and 31 October 2027, a timezone without daylight saving, leap day, day of month and day of week together, gaps.
- **Regression, fails before the fix**: period of 7 days, beat 3 days old, raw rows rolled up by the aggregation job. The check stays up. Positive control: a beat 8 days old takes it down.
- Evaluation with a controlled clock: each rule of section 4, and the week of the table above (one incident on Tuesday, none during the weekend).
- A beat and an evaluation at the same time, on both engines: never a missed row for an occurrence that was met.
- A heartbeat without cron and grace writes the same rows as before.
- A crash during an evaluation is picked up after 2 minutes, with a period of 72 h.
- API: each refusal, the switch in both directions, export then import gives an empty diff, a restored version has its schedule.
- Playwright: create a cron heartbeat, see its next occurrences and an error, open its page in each state, on desktop and on a phone.

## To verify
- Availability: one row per occurrence, so 1 miss in 20 nights gives 95 %, and a late beat adds a success. The minutes of downtime are derived from the share of failed rows (`handlers/availability/service.go`): check what they give for rare occurrences, and say so in the PR if the number misleads.
- The freshness sweep and the stale badge with a `period` of a month or a year.
- The next release: if v0.82.0 is tagged first, the migration takes the name of the following version.
