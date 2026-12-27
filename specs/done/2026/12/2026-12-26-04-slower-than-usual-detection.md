---
model: opus
effort: high
---

# Detect a check that answers much slower than usual, with no threshold to choose

## Problem

Degraded detection has a slow rule (spec 2026-09-22-03): 3 of the last 6 successful probes over
`slowThresholdMs`. The threshold defaults to 0, which means off, and nothing else reports latency. So a
check has no latency detection at all until someone opens "Degraded detection" in its form and picks a
number. The form suggests one (about 2x the observed p95), but only on an existing check, one check at a time.

A fixed number also ages badly:

- it does not follow a target that becomes faster or slower for good;
- it is the same for every region, so a far region needs a limit that is too high for a near one.

The idea comes from [sitewatcher](https://github.com/NikKurkov/sitewatcher) (MIT). In
`sitewatcher/latency_rechecks.py`, a response is suspicious when it is at least 3 times the median of the
last 7 good ones **and** at least 1 second slower. It then probes 3 more times, 20 seconds apart. Two things
to know before copying it:

- it never alerts on slowness. A "confirmed" series only replaces the point on the chart with the median of
  the 3 probes. What we take is the comparison, not the workflow;
- its last-7 baseline is replaced by the slow responses themselves after 4 slow probes. Ours must not be.

### This reverses a non-goal

Spec 2026-09-22-03 listed "auto-baselined latency thresholds" as a non-goal: the operator commits to a
number. This spec changes that on purpose. The fixed threshold stays and works as today. Update
`wiki/features/degraded-detection.md` and the comments that state the old rule (`check-form.tsx`,
`slow-threshold-suggestion.ts`).

## Proposal

### The rule

The slow rule keeps its shape: M of the last N probes are slow (3 of 6), same evaluator, same incident kind,
same resolution. Only the definition of "slow" gets a second form, **automatic**:

    usual = median duration of the check in that region over the last 24 h
    limit = max(3 x usual, usual + 500 ms)
    slow  = the probe succeeded and took longer than limit

| Usual | Limit |
|---|---|
| 20 ms | 520 ms |
| 200 ms | 700 ms |
| 400 ms | 1200 ms |
| 2000 ms | 6000 ms |

- The factor (3) and the floor (500 ms) are Go constants, not settings. Someone who wants another
  sensitivity sets a fixed threshold.
- The floor stops a 5 ms DNS check from firing at 15 ms. sitewatcher uses 1 s, which would hide a 200 ms API
  that starts answering in 1 s.
- No extra probes. "3 of the last 6" already confirms, and it does not depend on how fast we can recheck.
- Each probe is compared with the usual time of **its own region**. The probes stay one stream, as today, so
  one slow region out of three gives 2 of 6 and does not fire.

### The baseline

Computed by the `degradedeval` sweep, stored on the check, refreshed when it is more than 1 hour old:

- Source: `AggregateResponseTimeBins` over the 24 h look-back with 1 h bins. It already returns a median per
  region and per bin, on both databases, so a refresh reads at most about 24 rows per region.
- Skip a bin that has maintenance probes, or where fewer than half of the probes succeeded (its median would
  be a timeout).
- `usual` = median of the remaining bins' `DurationP50`, weighted by their `Up` count.
- At least 20 successful probes in the region, otherwise the region has no baseline and its probes are never
  slow. A check that runs less often than about every 70 minutes therefore never gets one: the form says so.
- Passive checks (`CheckType.IsPassive()`) get no baseline: their duration is not a response time.

An episode shorter than about 12 hours does not move the median. A change that lasts longer becomes the new
usual, and the incident then resolves on its own. That is wanted: a target that moved to a slower host must
not stay degraded forever. Do not freeze the baseline while an incident is open.

A target that is slow every night at the same time will fire every night. Accepted: use a maintenance window,
a fixed threshold, or turn the rule off.

### Configuration

| Column on `checks` | Type | Existing rows | New checks | Meaning |
|---|---|---|---|---|
| `slow_auto` | boolean not null default false | false | true | the slow rule compares with the usual time |
| `slow_baseline` | jsonb / text, null | null | null | evaluator state: per region `usualMs`, `samples` |
| `slow_baseline_at` | timestamptz / text, null | null | null | evaluator state: last refresh |

API field: `slowAuto`, handled everywhere `degradedEnabled` is (create, update, upsert, clone, plan, diff,
export, import, `/apply`, MCP). Like it, a plain bool: false on any path that does not set it, true only
through `NewCheck`. Upgrading must never start notifying.

How it combines with `slowThresholdMs`:

| `slowAuto` | `slowThresholdMs` | Slow rule |
|---|---|---|
| true | 0 | automatic |
| false | > 0 | fixed, as today |
| false | 0 | off, as today |
| true | > 0 | refused with `VALIDATION_ERROR` when one request sends both |

So that clients that do not know the new field keep working:

- a create that sends `slowThresholdMs` (0 included) without `slowAuto` stores `slowAuto = false`;
- an update that sends `slowThresholdMs` > 0 without `slowAuto` sets `slowAuto` to false;
- an update that sends `slowThresholdMs: 0` without `slowAuto` leaves `slowAuto` alone (a client that
  re-sends the whole check must not turn it off);
- an update that sends `slowAuto: true` without `slowThresholdMs` sets the threshold to 0.

`degradedSlow: 0` still turns the rule off in every mode. `SlowRuleActive()` must be true in automatic mode.

The check response also carries a read-only `slowBaseline`: a list of `{ region, usualMs, limitMs, samples }`,
empty while learning. It is state, so it is never exported, imported or diffed.

Migration: append a `SECTION` to the current unreleased file for both databases (068 when this was written).
Check that no tag contains it, otherwise add the next number (`wiki/conventions/migrations.md`).

### What people see

**Check form**, in "Degraded detection": the threshold input becomes a choice.

- *Automatic*: "Slower than usual". Under it, for each region: "Usually 320 ms. A probe over 960 ms counts as
  slow." Without a baseline: "Learning: needs 20 successful probes in the last 24 hours."
- *Fixed threshold*: today's input and its suggestion.
- *Off*.

The section summary follows: "3 of 6 probes slower than usual".

**Incident and notifications**:

- Title: "acme.com is degraded: 3 of the last 6 probes were much slower than usual (usually 320 ms)". With
  several regions, the usual time of the region with the most slow probes. New title key beside
  `degradedSlow`, in every dashboard and server locale.
- The incident details record, per region, the usual time and the limit at opening, so the incident still
  explains itself after the baseline moves.
- When it resolves while the last probes are still over the limit recorded at opening, the notification must
  not say "steady again". It says: "acme.com has a new usual response time: 1.4 s (was 320 ms)".

**Docs**: `web/docs/docs/features/incidents.md#degraded`, with "Since v0.79" (use the real release).

## Calibration before merging

The factor and the floor are not measured yet. Replay the rule, read-only, on 24 h of production `raw` results
and compare with the numbers in `wiki/features/degraded-detection.md` (159 checks; slow 3 of 6 at 2x p95 gave
23 incidents a day). A single replay can take the baseline from the same 24 h.

- Target: at most 10 incidents a day for 159 checks, that is about 1 per 16 checks.
- Above it, raise the floor to 1000 ms first, then the factor to 4.
- Commit the query and the result (counts only, no check or organization name) to that wiki page.

**Result (2026-12-27, 795 active checks, 24 h).** The target is about 50 incidents a day. 3x and 500 ms gave 116,
3x and 1000 ms gave 53, 4x and 1000 ms gave 40 on 9 checks. So the constants are **4 and 1000 ms**:
`limit = max(4 x usual, usual + 1000 ms)`. This replaces the 3 and 500 ms written above, the table of limits, and
the "960 ms" example. Query and full numbers: `wiki/features/degraded-detection.md`.

If the implementer cannot reach production, implement with 3 and 500 ms, leave the PR as a draft and say that
the calibration is missing. Do not label it `automerge`.

## Acceptance criteria

- [x] A new HTTP check with no latency setting, usually at 200 ms, opens a degraded incident after 3 successful probes at 1.5 s within 6
- [x] The same check opens nothing with 2 slow probes, or with 6 probes at 600 ms (3x, but under the floor)
- [x] A 2000 ms check opens nothing at 5000 ms (over the floor, but under 4x)
- [x] A check that existed before the migration opens nothing until someone turns it on
- [x] No baseline (under 20 probes) or a passive check: the slow rule never fires, the failure rule still works
- [x] Two regions usually at 50 ms and 900 ms: 1100 ms in the far region is not slow, in the near one it is (900 ms before the calibration; the near limit is now 1050 ms)
- [x] Maintenance bins and mostly failed bins do not enter the baseline
- [x] A slowdown of 2 hours leaves the baseline in place; one that lasts resolves on its own with the "new usual" text
- [x] Every row of the two configuration tables above has a test, over the API and in the export round trip
- [x] Both databases: baseline refresh and migration
- [x] The baseline is not recomputed at every sweep (test: two sweeps a minute apart, one refresh)
- [x] Playwright: choose each of the three modes, save, reload, the mode is kept; usable on mobile
- [x] OpenAPI, documentation and `wiki/features/degraded-detection.md` updated
- [x] Calibration result committed, or the PR left as a draft

## Resolved open questions

1. Existing checks do not get it on upgrade: `slow_auto` is false on every existing row, and someone turns it
   on per check, the same rule as degraded detection itself. (autopilot: recommended answer)
2. The factor is not a setting in this version: it stays a Go constant, and the fixed threshold covers the
   special cases. (autopilot: recommended answer)

## Not in scope

- Detecting a response *faster* than usual.
- Time-of-day or day-of-week baselines.
- Alerting on one slow region out of several.
- Bulk activation on existing checks.
- `slowAuto` in the Terraform provider, the Ansible collection and the SDKs: their API coverage checks will
  flag it at their next SolidPing bump.
