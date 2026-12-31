# Degraded detection

Specs: `specs/.../2026-09-22-03-degraded-detection-intermittent-failures-and-latency.md`,
`specs/.../2026-12-26-04-slower-than-usual-detection.md` (the automatic slow rule)

A production HTTP check, 1-minute period, 113 probes: 7 failures, 93.81%
availability, one successful probe that took 11.1 s against a 453 ms p95 — and
**zero** incidents, zero notifications, zero history lines. Two different blind
spots produced that:

- **Isolated failures never reach the confirmation period.** With
  `confirmation_period_seconds = 120` against a 60 s period, every failure was
  followed by a success first, so `pickStatus` went `validating` → `up`. The
  confirmation period was doing its job; lowering it turns one silent episode
  into seven separate pages. The flapping layer cannot fill the gap either —
  `bumpFlap` increments at incident ONSET, and there were no incidents.
- **Latency was not a signal at all.** `SlowThresholdMs` in
  `checkworker/scheduling` is lane placement; the HTTP checker has no latency
  assertion. A target answering every probe in 11 s is 100% available and
  unusable.

## The rule primitive

One primitive — `internal/degraded/rule.go`, pure and table-driven-testable:

    fires when M of the last N countable probes match

applied to two populations on the same check:

| Population | Match | Default M of N |
|---|---|---|
| failures | `status NOT IN (up, warning)` | 5 of 60 |
| slow | `status IN (up, warning) AND duration > limit` (see below) | 3 of 6 |

Rules of the primitive:

- **Countable** = status in (up, down, timeout, error, warning). A lifecycle
  marker, an abandoned row and a **maintenance-tagged probe are skipped, not
  counted as a slot** — planned work must neither trip a rule nor push a real
  failure out of the window.
- **Max age**: a probe older than `2 × N × period` does not count. "The last 6
  probes" of a check paused for two days must not include Tuesday.
- **Suppressed while a `kind = "check"` incident is open.** This one rule is what
  makes the feature shippable — measured on 24 h of production `raw` results:
  114 degraded incidents/day without it, 25 with it. Do not weaken it.
- **Resolution**: the condition has been false for N consecutive countable
  probes. When both populations fired, the larger N governs, and the governing N
  is recorded on the incident at open (`degraded_resolve_window`) so a config
  edit mid-episode cannot silently change the exit condition.
- **Multi-region is one stream.** The incident state machine is per check, so a
  3-region check with one dead region has 1 failure in every 3 probes and trips
  5-of-60 on its own. Per-region degradation is a non-goal.

Probes, not seconds: fixed denominator (no `min_samples` floor), the meaning
survives a period change, and alert latency scales with the sampling the operator
already chose. The trade — a 5-minute-period check gets a 5 h failure window — is
accepted.

## What "slow" means: usual time, fixed threshold, or off

| `slow_auto` | `slow_threshold_ms` | Slow rule |
|---|---|---|
| true | 0 | automatic: `limit = max(4 x usual, usual + 1000 ms)` |
| false | > 0 | fixed: `limit = slow_threshold_ms` |
| false | 0 | off |
| true | > 0 | refused by the API with `VALIDATION_ERROR` |

This reverses a non-goal of spec 2026-09-22-03 ("the operator commits to a
number"): in practice nobody opened the section, so no check had any latency
detection. The fixed threshold still works as before.

- `SlowFactor` (4) and `SlowFloorMs` (1000) are Go constants in
  `internal/degraded/baseline.go`, not settings. They come from the replay below.
  The floor keeps a 5 ms DNS check from firing at 20 ms.
- **usual** is the median response time of the check **in that region** over 24 h.
  The probes stay one stream, so one slow region out of three gives 2 of 6 and
  does not fire.
- `ComputeBaseline` folds `AggregateResponseTimeBins` (1 h bins): the median of the
  bins' `DurationP50`, weighted by `Up`. A bin with maintenance probes, or where
  fewer than half of the probes succeeded, stays out. Under 20 successful probes
  the region has no baseline and its probes are never slow.
- Passive checks never get a baseline: their duration is not a response time.
- The sweep stores it on the check (`slow_baseline`, `slow_baseline_at`) and
  computes it again when it is more than 1 h old. So a new check starts to detect
  up to an hour after its 20th probe. It is state: never exported, cloned or
  diffed, and the API shows it read-only as `slowBaseline`.
- **It is not frozen while an incident is open.** An episode shorter than about
  12 h does not move the median; a longer one becomes the new usual, and the
  incident resolves on its own. The usual times and limits at opening are kept in
  the incident details (`degraded_baseline`). When the last probes would still trip
  the rule under those limits, the resolved notification says "new usual response
  time: 1.4 s (was 320 ms)" and never "steady again".
- A target that is slow every night fires every night. Accepted: a maintenance
  window, a fixed threshold, or the rule off.

Clients that do not know `slowAuto` keep working (`resolveSlowMode` in
`internal/handlers/checks/degraded.go`): a create that sends `slowThresholdMs`, 0
included, is not automatic; an update with a threshold above 0 turns the automatic
form off; an update with 0 leaves it alone, because such a client re-sends the
whole check. `slowAuto: true` alone resets the threshold.

## The evaluator

`internal/handlers/degradedeval` is a periodic sweep shaped exactly like
`handlers/sloalerts`: bounded batch (500), checks read **oldest-evaluated first**
(`checks.degraded_evaluated_at`) so a large install never starves its tail,
per-check failures logged and skipped. Driven by the self-rescheduling
`degraded_eval` job (`internal/jobs/jobtypes/job_degraded_eval.go`), once a
minute, seeded by the startup job and reached through
`services.DegradedEvaluator` (an interface, to break the
jobtypes → handlers/incidents import cycle).

The look-back is **24 h**, because that is the measured `raw` retention in
production and the rules need the per-probe sequence only `raw` carries. Do not
extend it.

**The worker, the result status and the check status are not touched.** The chart
already draws an 11 s probe at 11 s; leaving `ResultStatus` alone keeps
`PageStatus` and `ComputeGroupStatus` out of this entirely, and there is no live
`CheckStatusDegraded` in v1.

## The third incident kind

`IncidentKindDegraded = "degraded"` joins `check` and `slo_burn`, so history,
timeline, notifications, status pages, MCP and ack/snooze come for free. Three
deliberate differences from a check outage:

1. **No dependency cascade, in either direction.** A degraded ancestor must never
   suppress a descendant's real outage.
   `FindActiveIncidentsForChecksInWindow` already filters `kind = 'check'`, and
   `OpenDegradedIncident` never calls `applyRollup`.
2. **No escalation policy** — notify-only. The wording requirement ("must not
   resemble an outage or people mute both") is undone the moment the same
   incident wakes on-call, so `queueLifecycleNotifications` skips the escalation
   branch for this kind. Channel fan-out still runs.
3. **No auto-publish** to a status page unless that page set
   `status_pages.publish_degraded` (false everywhere, including new pages).

**No in-place promotion.** When a real outage opens on a degraded check, the
degraded incident resolves with `resolution_type = "escalated"` and the outage's
`caused_by_incident_uid` points back at it — provenance, not suppression
(`paging_suppressed` stays false, and the pointer is only written when rollup has
not already claimed that column for a real parent). Readers of the column must
tell the two apart by the cause (`kind = degraded`, same check): the dependency
tree's rolled-up flag and the blast radius ignore it, and the incident page links
to it as the degraded episode that came before. Nothing keyed on `kind` ever
has to cope with a kind changing mid-life. When the outage resolves, the
evaluator simply runs again.

## Configuration

Per check, code defaults, no org-level layer:

| Column | Type | Default | Meaning |
|---|---|---|---|
| `degraded_failures` | `integer` NULL | 5 | M for failures; 0 disables |
| `degraded_failures_window` | `integer` NULL | 60 | N for failures |
| `degraded_slow` | `integer` NULL | 3 | M for slow |
| `degraded_slow_window` | `integer` NULL | 6 | N for slow |
| `slow_threshold_ms` | `integer` NULL | 0 | fixed form of the slow rule, 0 = none; the form suggests ~2× the observed p95 |
| `slow_auto` | `boolean NOT NULL` | false on existing rows, true on new | automatic form of the slow rule |
| `slow_baseline`, `slow_baseline_at` | `jsonb`, `timestamptz` NULL | null | evaluator state: usual time per region, and when it was computed |
| `degraded_enabled` | `boolean NOT NULL` | false on existing rows, true on new | evaluated at all |
| `degraded_evaluated_at` | `timestamptz` NULL | null | evaluator rotation state, not configuration |

### NULL is the unset marker; the default is resolved at READ time

**The five numeric columns are nullable with no SQL default clause**, and the
struct fields are `*int`. Three states, and `nil` is the interesting one:

| Value | Column | Means |
|---|---|---|
| `nil` | NULL | not configured → the code default (`models.Default*`) |
| `&0` | 0 | explicitly OFF (the documented way to disable a rule) |
| `&7` | 7 | explicitly 7 |

Every reader goes through `Check.EffectiveDegradedFailures()` and its four
siblings — never the raw pointer. `paramsFor`/`snapshotFor` in
`internal/handlers/degradedeval/service.go` and the API's `CheckResponse`
mapping are the three call sites.

**Why not `not null default 5`.** None of these carries a bun `default:` clause:
with `default:5` on the tag, `degraded_failures: 0` never reaches the database
and the rule cannot be turned off at creation (the
`StatusPage.AutoPublishDelaySeconds` / `flappingWindowSeconds: 0` trap, spec
2026-08-30-04; `internal/db/models/default_tag_guard_test.go` enforces the
absence). But without the tag bun always SENDS the column, so the SQL default
never fired either and the defaulting burden landed in Go at write time:
`models.NewCheck` hardcoded 5/60/3/6/0, and any other insert path building a
`models.Check` silently wrote 0 for all five — five rules quietly off, the exact
failure mode this feature exists to eliminate. Resolving at read time instead
means a caller that never mentions these fields gets the documented defaults for
free. `NewCheck` now leaves them nil on purpose; do not add a SQL default back
alongside the nullable column, or "unset" gets two spellings.

**`degraded_enabled` is the deliberate exception** and stays `NOT NULL DEFAULT
false`: NULL cannot carry the rollout rule. The `ADD COLUMN` backfill is what
turns the feature off on every pre-existing row, nil-means-true would start
paging on upgrade, and nil-means-false would silently disable checks created by
a path that does not set the flag. A plain bool makes every such path fail SAFE:
the check is not evaluated and nobody is paged.

**M ≤ N is validated against the EFFECTIVE window**, not only when both arrive
in the same request: a PATCH raising M alone (or shrinking N alone) would
otherwise store a rule that can never fire. `validateDegradedRule` in
`internal/handlers/checks/degraded.go`.

There is currently **no way to put a configured column back to NULL** over the
API — `nil` in an `UpdateCheckRequest` means "leave unchanged", as it does for
every other field. Re-typing the default value is the workaround; a dedicated
clear spelling would need its own design.

Pinned by `internal/db/models/check_degraded_test.go` (the accessors' three
states), `internal/handlers/checks/degraded_api_test.go` (NULL in the row, a
resolved default on the wire, a bypassing insert, the partial-PATCH validation)
and `internal/db/postgres/degraded_nullable_postgres_test.go` (the catalog shape
and the NULL round-trip on the production dialect).

All the knobs are editable in the check form's own "Degraded detection" section
(`web/dash0/src/components/shared/check-form.tsx`). The threshold field shows a
suggestion of about 2x the check's observed p95 — read from the hour rollups'
`DurationP95` via `lib/slow-threshold-suggestion.ts`, which needs at least three
samples and otherwise suggests nothing — behind a one-click "use suggestion". It
is never auto-applied: a fixed threshold is the operator's own number. `buildDegradedPayload` is the form's 0-vs-blank guard: a
typed 0 reaches the server (that is how a rule is turned off), a blank field is
omitted so the code default stands.

The form's payload reaches the API through `lib/check-request.ts`. That module is
here because of this feature: both check routes used to hand-pick which keys of
the payload to forward, so the six fields rendered, saved without error and never
reached the database — the same way `confirmationPeriodSeconds` was lost in spec
2026-07-15-04, under a comment warning about precisely that. It is now a
DENY-list (channel bindings, dependency edges and the diff baseline, all of which
have their own endpoints), so a new form field reaches the server by default and
dropping one has to be deliberate. `lib/check-request.test.ts` asserts the
request BODY, not the form's internal state — that distinction is the whole bug.

## Rollout: off for existing checks, on for new ones

`slow_auto` follows the same rule as `degraded_enabled`, for the same reason.

Upgrading must never start notifying on its own, so `degraded_enabled` defaults
to false on every row that exists when the migration runs, and `models.NewCheck`
sets it to true for every check created from then on. Turning it on for an
existing check is a per-check decision (the "Degraded detection" section of the
check form, `degradedEnabled` over the API, `/apply`, import or MCP).

A check with `degraded_enabled` false is **not evaluated at all**:
`ListChecksForDegradedEval` filters on it (and `idx_checks_degraded_eval`
carries it in its predicate), and `EvaluateCheck` returns before writing
anything on the row.

**Turning it off closes the open degraded incident in the same request.** The
sweep never looks at a disabled check again, so an incident it opened would
otherwise stay open forever. The hook is `checks.Service.UpdateCheck` →
`DegradedIncidentResolver` (implemented by
`incidents.Service.ResolveDegradedOnDisable`), which every write path goes
through: PATCH, `UpsertCheck`, `/apply`, import and MCP `update_check`. It fires
on any write that sets the flag to false, not only on a true → false
transition, so a retry after a failed close still closes it. The incident
resolves with `resolution_type = "disabled"` and a `degraded_turned_off`
detail, and the Slack and email resolved notifications say detection was
turned off instead of "steady again". The resolver is an injected interface
because `checks` cannot import `incidents` (incidents → jobs/jobtypes →
checks); a new service that serves a check write path must call
`SetDegradedIncidentResolver`.

History: v0.32.0 shipped a dry run instead (the evaluator swept every check,
stamped a timestamp column on disabled ones and fed a check-page banner and a
checks-list filter). Spec 2026-09-24-08 removed it; migration
`024_v0_33_0` drops the column and closes any degraded incident already open on
a disabled check. The same migration widens Postgres' `incidents_kind_check`,
which since v0.32.0 had refused the `degraded` kind, so degraded incidents
could not open on Postgres at all.

## Reporting

- **Notification wording** must not resemble an outage: "acme.com is degraded: 7
  failures in the last 60 probes (93.8% available). Currently up." plus a `graphFrom` /
  `graphTo` deep link into the window. `internal/notifications/degraded.go`,
  wired into the Slack sender (amber, not red) and two dedicated email templates.
- **Chart**: an amber `ReferenceArea` over the episode's span. Isolated red dots
  do not read as an event; a band does. It carries `ifOverflow="hidden"`, because
  recharts otherwise DISCARDS a band whose edge falls outside the domain — an
  hour-long episode that began before a 24 h view would disappear, which is the
  isolated-dots problem again. An open episode is drawn to the chart's own right
  edge rather than to a clock read during render.
- **Status pages**: per-page opt-in, never automatic.

## Fleet calibration (24 h of production `raw`, 159 checks, 21 orgs)

| Rule | Degraded incidents / 24 h |
|---|---|
| failures 5 of 60 | 40 |
| failures 10 of 60 | 6 |
| slow 3 of 6 at 2× p95 | 23 |
| (reference) failures 3 of 6, no suppression | 114 |
| (reference) failures 3 of 6, suppressed | 25 |

49 of the 159 checks had at least one failure and zero incidents that day — that
is the size of the problem. `5 of 60` is the noisiest failure rule and the only
one that catches the motivating episode, so it ships; it is the number most likely
to be retuned once operators turn it on and see what it produces. The slow rule is
the priority, not the add-on: 9 of the 11 checks it fired on had no real incident
that day.

### Replay of the automatic slow rule (2026-12-27)

Run before merging spec 2026-12-26-04, read-only, on 24 h of production `raw`
results: 795 active checks (passive ones left out), 650 of them with a baseline.
The baseline comes from the same 24 h. The target was at most 1 incident a day per
16 checks, so 49 for this fleet.

| Rule | Incidents / 24 h | Checks that fired | Checks per incident |
|---|---|---|---|
| 3 x usual, + 500 ms | 116 | 41 | 7 |
| 3 x usual, + 1000 ms | 53 | 17 | 15 |
| **4 x usual, + 1000 ms** (shipped) | 40 | 9 | 20 |
| (reference) 2× p95 of the same day | 50 | 41 | 16 |

The middle row misses the target by 4 incidents, and a few flapping checks make
most of every total, so one day does not separate the last two candidates by much.
Limits of the replay: one day only, a baseline that does not roll, and it counts
every probe where the evaluator sweeps once a minute.

The statement, run on a quarter of the checks at a time (`shards` = 16, `pick` =
`{0,1,2,3}` and so on), about 6 s each. Without the hash joins it takes over a
minute.

```sql
set default_transaction_read_only=on; set statement_timeout='25s'; set work_mem='64MB'; set enable_nestloop=off; set jit=off;
with c as (
  select uid, extract(epoch from period) as period_s from checks
  where deleted_at is null and enabled and not internal and abs(hashtext(uid::text)) % :shards = any(:'pick'::int[]) and type not in ('heartbeat','email','private-location','mqtt-listen')
),
raw as (
  select r.check_uid, coalesce(r.region,'') as region, r.period_start as at, r.status, r.duration as ms, coalesce(r.maintenance,false) as maint, c.period_s
  from results r join c on c.uid = r.check_uid
  where r.period_type='raw' and r.period_start > now() - interval '24 hours' and r.status in (3,4,5,6,8)
),
bins as (
  select check_uid, region, date_trunc('hour', at) as bin, count(*) as total,
         count(*) filter (where status in (3,8)) as up, count(*) filter (where maint) as maint,
         percentile_disc(0.5) within group (order by ms) as p50
  from raw group by 1,2,3
),
usable as (select * from bins where maint = 0 and up * 2 >= total and p50 is not null),
ranked as (
  select check_uid, region, p50, up,
         sum(up) over (partition by check_uid, region order by p50, bin) as cum,
         sum(up) over (partition by check_uid, region) as samples
  from usable
),
usual as (
  select check_uid, region, min(p50) as usual, max(samples) as samples
  from ranked where cum * 2 >= samples and samples >= 20 group by 1,2
),
p95 as (
  select check_uid, percentile_disc(0.95) within group (order by ms) as p95
  from raw where status in (3,8) and not maint group by 1
),
inc as (
  select i.check_uid, i.started_at, coalesce(i.resolved_at, now()) as until, i.resolved_at
  from incidents i join c on c.uid = i.check_uid
  where i.kind = 'check' and coalesce(i.resolved_at, now()) > now() - interval '24 hours'
),
res as (select check_uid, array_agg(resolved_at) as at from inc where resolved_at is not null group by 1),
probes as (
  select r.check_uid, r.at, r.period_s,
         case when res.at is null then 0 else (select count(*) from unnest(res.at) x where x < r.at) end as epoch,
         r.status not in (3,8) as failed,
         coalesce(r.status in (3,8) and r.ms > greatest(3*u.usual, u.usual+500), false) as s1,
         coalesce(r.status in (3,8) and r.ms > greatest(3*u.usual, u.usual+1000), false) as s2,
         coalesce(r.status in (3,8) and r.ms > greatest(4*u.usual, u.usual+1000), false) as s3,
         coalesce(r.status in (3,8) and r.ms > 2*p.p95, false) as s4
  from raw r
  left join usual u on u.check_uid = r.check_uid and u.region = r.region
  left join res on res.check_uid = r.check_uid
  left join p95 p on p.check_uid = r.check_uid
  where not r.maint
    and not exists (select 1 from inc i where i.check_uid = r.check_uid and i.started_at <= r.at and i.until >= r.at)
),
win as (
  select check_uid, epoch, at,
         sum(s1::int) over w as m1, sum((s1 or failed)::int) over w as d1,
         sum(s2::int) over w as m2, sum((s2 or failed)::int) over w as d2,
         sum(s3::int) over w as m3, sum((s3 or failed)::int) over w as d3,
         sum(s4::int) over w as m4, sum((s4 or failed)::int) over w as d4,
         count(*) over w as slots,
         extract(epoch from at - min(at) over w) <= 12 * period_s as fresh
  from probes
  window w as (partition by check_uid, epoch order by at rows between 5 preceding and current row)
),
ev as (
  select v.rule, check_uid, epoch, at, case when v.m >= 3 and fresh then 1 else 0 end as fire
  from win cross join lateral (values
    ('a: 3x, +500 ms', m1, d1), ('b: 3x, +1000 ms', m2, d2), ('c: 4x, +1000 ms', m3, d3), ('ref: 2x p95', m4, d4)
  ) as v(rule, m, d)
  where (v.m >= 3 and fresh) or (v.d = 0 and slots = 6)
),
opens as (
  select rule, check_uid, fire = 1 and coalesce(lag(fire) over (partition by rule, check_uid, epoch order by at), 0) = 0 as opened from ev
)
select rule, count(*) filter (where opened) as incidents, count(distinct check_uid) filter (where opened) as checks_fired,
       (select count(distinct check_uid) from raw) as checks,
       (select count(distinct check_uid) from usual) as with_baseline,
       (select count(*) from probes) as probes
from opens group by 1 order by 1;
```

## The regression to watch

**A degraded incident leaking into an availability, SLO or uptime-report
denominator.** Every filter that derives downtime from incidents must pass
`Kinds: []string{models.IncidentKindCheck}`:

- `internal/uptimereport/report.go`
- `internal/handlers/availability/service.go`
- `internal/handlers/slos/service.go`
- `internal/handlers/incidentpublications/group.go`

`TestEveryDowntimeFilterRestrictsKind` parses those four files and fails if a
`ListIncidentsFilter` literal in any of them omits `Kinds` — a source guard,
because the real risk is a NEW call site added by somebody who never read this
page.

## Non-goals

Time-of-day or day-of-week baselines; detecting a response faster than usual;
per-region degradation (one slow region out of several does not alert); live `CheckStatusDegraded`; org-level defaults; a 30-day look-back; touching SLO
burn-rate alerting.
