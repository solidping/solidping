---
model: opus
effort: high
pr: own
automerge: false
---

# On-call hours: a schedule can cover certain hours, and another one takes over

## Problem

An on-call schedule is one rotation that runs 24 hours a day, 7 days a week. Two common needs cannot be expressed:

- one team during office hours, another one at night and at weekends, or three teams that follow the sun;
- one person who does not want to be woken up, and accepts that an alert of the night waits until the morning.

The only way today is to put two schedules in every escalation policy and accept that both people are paged.

Two defects of the overrides also exist today, with or without hours. Hours would make both more visible:

- **The calendar ignores overrides.** `Resolve` applies them (`server/internal/handlers/oncallschedules/resolver.go:19`),
  `Preview` does not (`:236`). During an override the page goes to Bob, while the 14-day calendar and the iCal feed
  still show Alice. Reproduced on `main` at `e7e39bc`. `Preview` also shows deleted users, whom `Resolve` skips.
- **No screen creates an override.** The schedule page lists and deletes them. The API creates them, and the text
  `oncall:detail.addOverride` is translated, but no button shows it. The hook `useCreateOnCallOverride` was never used and
  #2011 removed it as dead code: add it back.

No user asked for on-call hours so far, in the issues or in the feedback. The solution is kept small for that reason:
two columns, no table, and nothing changes for a schedule without hours.

## Decisions (2027-01-01)

Chosen on a proposal with mockups and a prototype:

- **Two nullable columns on `on_call_schedules`**: the hours, and the schedule that takes over outside them.
- **A chain, not parallel schedules.** The hours are written once, and the next schedule covers everything else. With two
  schedules side by side, the complement has to be typed by hand. The obvious one (Monday to Friday 18:00 to 09:00,
  plus Saturday and Sunday) leaves every Monday from 00:00 to 09:00 empty: 459 hours over 2027. Three teams in Paris, New
  York and Sydney whose hours fit in winter get 1 to 2 empty hours a day from 14 March to 7 November. A chain: none.
- **Nobody on call because of the hours: the page waits for the next opening.** No setting. Who wants to know at once adds
  a channel or a person to the same step.
- **The override defects are fixed first**, in their own commits.
- **The backlog spec of May 2026 is cancelled** (several rotations per schedule, overrides as events). It needed three
  tables and an incompatible API, and left the hours out.

## Proposal

### 1. Overrides, first

Commits of their own, before anything else: they are useful without the rest.

- One pure function answers "who is on call at this instant" from loaded data: schedule, roster with the live users,
  overrides of the window. `Resolve` loads one instant and calls it. `Preview` loads the window once, cuts it at each
  handoff and at each start and end of an override, and calls it for each piece. The two can no longer disagree.
- The latest created override wins, as today. An override whose user is deleted is ignored and the rotation applies.
  Today `Resolve` wraps `sql.ErrNoRows` (`resolver.go:83`), which `IsLookupFailure` takes for an answer: the schedule
  pages nobody for the whole override.
- Keep one slot per handoff, even when the same person follows themself. The iCal event UIDs are built from the start
  of the slot (`ical.go`), so a schedule without override keeps the same UIDs.
- New route `/orgs/$org/on-call/$uid/overrides/new` (an edit is never a dialog), opened by an "Add override" button in the
  overrides card. Fields: member, start, end, reason. Any member of the organization can replace somebody, not only the
  roster. Times are typed in the timezone of the schedule, and the form names it. End must be after start.

### 2. Columns

Next free migration number in both engines: `073`, since `072` is in the tag `v0.81.0`. If an unreleased migration file
exists by then, append a `SECTION:` to it instead (`wiki/conventions/migrations.md`). No row is rewritten.

```sql
-- PostgreSQL
alter table on_call_schedules add column if not exists active_hours jsonb
  check (active_hours is null or jsonb_typeof(active_hours) = 'array');
alter table on_call_schedules add column if not exists off_hours_schedule_uid uuid
  references on_call_schedules(uid) on delete set null;
alter table on_call_schedules add constraint on_call_schedules_off_hours_check
  check (off_hours_schedule_uid is null
     or (active_hours is not null and off_hours_schedule_uid <> uid));

-- SQLite
alter table on_call_schedules add column active_hours text
  check (active_hours is null or json_type(active_hours) = 'array');
alter table on_call_schedules add column off_hours_schedule_uid text
  references on_call_schedules(uid) on delete set null
  check (off_hours_schedule_uid is null
     or (active_hours is not null and off_hours_schedule_uid <> uid));
```

| Column | Value | Meaning |
|---|---|---|
| `active_hours` | `NULL` | Always. Every existing schedule |
| | `[{"days":[0,1,2,3,4],"from":"09:00","to":"18:00"}]` | These hours only, on the clock of the schedule's timezone. Monday is 0, as in `handoff_weekday` |
| `off_hours_schedule_uid` | `NULL` | Nobody outside the hours: the page waits |
| | a schedule | This one answers outside the hours |

- JSON because the ranges are always read and written with the schedule. No query looks inside.
- bun writes a nil slice as the JSON value `null`, not as SQL `NULL`. The model needs `nullzero`, and a clear sets `NULL`
  explicitly. The `check` on the column refuses the JSON value, so the mistake fails instead of closing the schedule.
- The foreign key only matters when a row is really deleted. Deleting a schedule is a soft delete: see the 409 below.

### 3. Who is on call

At the instant of the page, never earlier, so a step due at 18:10 goes to the night team:

1. Inside the hours: the override if there is one, else the rotation.
2. Outside: the same question to the next schedule, and so on along the chain.
3. Nobody left in the chain: nobody is on call until the next opening.

| Case | Rule |
|---|---|
| Override | Changes the person, never the hours. Replacing an office colleague for a week does not page the replacement at night |
| Range that crosses midnight | Belongs to the day it starts: Friday 22:00 to 06:00 ends on Saturday morning |
| `from` equal to `to` | 24 hours from that time |
| Ranges that touch or overlap | Count once |
| Two teams that overlap | The first of the chain is paged |
| Clock changes | Wall clock of the schedule. In Paris, 22:00 to 06:00 lasts 7 h on 27 March 2027 and 9 h on 30 October |
| Daily rotation | A day, from handoff to handoff, without any active time does not count. With 7 people on weekdays, each gets 35 or 36 days over 50 weeks. If these days counted, 2 of the 7 would never be on call |
| Weekly rotation, or no hours | The rotation does not change |
| Schedule in the chain that is empty, deleted or not started | As today for a single schedule: `schedule_resolve_failed`, no wait, and the chain stops there |
| Chain that loops | Refused when saved. The resolver also stops at a schedule it has already seen, since two saves can cross |

Changing the hours of a daily rotation can change who is on call right away. The preview of the form shows it before the
save.

The resolver returns a typed error for "outside the hours", with the next opening: the earliest instant at which a
schedule of the chain opens. It always exists within 8 days. It goes through `newOnCallResolver`
(`server/internal/app/oncall_resolver.go`) and is an answer, not a failure: add it to `IsLookupFailure`. The mentions in
Slack (`jobtypes/mentions.go:236`) use the same resolver, so they follow the chain and mention nobody during a wait.

### 4. The page that waits

When a schedule target has nobody on call because of the hours, the step job queues one more `escalation_step` job for
that target, due at the next opening. The other targets of the step, the next steps and the repeats go on as usual.

The job carries a new `hold` object: target row UID, schedule UID, severity UID, when it was held, and the opening it waits
for. It is never the last step and never queues a cycle.

- **At the opening** everything is checked again: incident still open, not acknowledged, not snoozed, not rolled up
  (`incidentNeedsPaging`, `job_escalation_step.go:316`), then who is on call. Still nobody, because the hours changed: it
  waits again, for the opening itself.
- **One wait per incident and per target of the policy.** A repeat that reaches the same target while a page is
  already waiting adds nothing (`jobsvc.ListForIncident`, pending and not deleted rows only).
- **Two steps that wait for the same opening keep their distance.** Steps 15 minutes apart, both held on Saturday
  night, page at 09:00 and 09:15 on Monday, and the second one is cancelled by an acknowledgment of the first. Due time:
  the opening, plus the time between this hold and the first pending hold for the same opening.
- **Editing the policy does not lose the page.** Saving a policy replaces its steps with new UIDs, and the dashboard
  sends the steps even for a rename. A queued step whose row is gone is dropped (`Run`, `sql.ErrNoRows`). That is fine for
  a step due in minutes, not for a page promised for Monday. A held job whose step or policy is gone pages from what it
  carries: the schedule and the severity. If the schedule is deleted, it ends in `schedule_resolve_failed`.
- **Acknowledge, resolve and snooze** cancel it through the existing sweep, since `incidentUid` is in its config. A snooze
  only sweeps the jobs due before it ends, but it also acknowledges the incident, so a later page finds it handled.
- **Unacknowledge brings it back.** `resumableEscalationSteps` (`handlers/incidents/unack_notice.go`) identifies a rung
  by step and repeat, and never recreates a rung that already ran. A held page has the same step and repeat as the job
  that queued it, which did run, so it would be lost. The key must include the held target. A resumed hold keeps its own
  due time, or now if it is past: it is neither shifted with the other rungs nor counted to compute their shift.
- **Timeline.** A new event `incident.escalation_waiting` with the schedule and the time: "Bureau: nobody on call, the
  page waits until Monday 09:00". Written once per hold, sent to no channel. No `escalation_failed` and no skipped
  notification. The target does not appear in the `incident.escalated` event of the step, and a step whose targets
  are all waiting writes none. The exhaustive lists of event types to extend: `queueLifecycleNotifications`, `postmortem.go`,
  `web/dash0/src/lib/event-types.ts`, `event-display.tsx`, and `events.json` in every locale.

Known limit: a page already waiting is not brought forward when the hours are extended.

### 5. API

Additions only. A client that ignores them keeps working.

| Route | Change |
|---|---|
| `POST`, `PATCH /orgs/{org}/on-call-schedules` | Accept `activeHours` and `offHoursScheduleUid` |
| Schedule in every response | `activeHours`, `offHoursScheduleUid`, `currentlyOnCall.scheduleUid` (the schedule of the chain that answered), and `nextActiveAt`: read-only, only set when nobody is on call because of the hours |
| `GET .../{uid}/preview` | Each slot also carries `scheduleUid` and `overrideUid`. A slot with nobody has `userUid: null`, which only a schedule with hours can return |
| `POST .../preview` | New, writes nothing. Takes the body of a create, plus `uid` for an existing schedule so that its overrides count. Same answer as the `GET`. The form uses it: the rules are never copied in TypeScript |
| `DELETE .../{uid}` | 409 `CONFLICT` when the schedule takes over from others, with their names |

- `PATCH` distinguishes an absent field from `null`. `"activeHours": null` goes back to "always" and also clears the next
  schedule. `"offHoursScheduleUid": null` clears the next schedule only.
- 400 `VALIDATION_ERROR`, with the reason: no range or more than 20, no day, a day outside 0 to 6, a time that is not
  `HH:MM`, a next schedule without hours, unknown or in another organization, itself, or a loop.
- Both fields go in the audit snapshot (`auditSnapshot`, `service.go:141`).
- In the same PR: `server/internal/app/openapi/openapi.yaml`, the generated client, and the CLI
  (`server/pkg/cli/oncall.go`). Flags: `--hours "mon-fri 09:00-18:00"` (repeatable), `--off-hours-schedule <uid>` and
  `--always`. `get` and `list` name the schedule that answered, `preview` names the one of each slot.

### 6. Dashboard

Mockups: in the description of the PR that carries this spec. They are drawings, and their text is in French.

- **Form** (`components/oncall/on-call-schedule-form.tsx`). "On-call hours": Always (default) or Certain hours, with one or
  several ranges (day buttons, from, to). Then "Outside these hours": nobody, the page waits, or another schedule.
  Schedules that would loop are not offered. Below, the week from `POST /preview`, one row per day, and one sentence on the
  hours without anybody.
- **Schedule page** (`on-call.$uid.index.tsx`). Who is on call now and through which schedule, until when, and who
  follows. The single 14-day bar (`CalendarStrip`) becomes one row per day, from 0 to 24 h in the timezone of the
  schedule, for every schedule: with hours, the bar would hold about twenty unreadable pieces. Hours without
  anybody are hatched and named, never only a color. Add the calendar to the design reference.
- **Page of the next schedule**: "Takes over from Bureau", with a link. Its own calendar shows its whole rotation,
  24 hours a day, and says that the calendar of the first schedule is the one to trust.
- **List**: "Dave, via Nights and weekends", or "Nobody, resumes Monday 09:00".
- **Escalation step** (`components/escalation/step-target-row.tsx:146`): same text beside the schedule.
- **My on-call** (`components/dashboard/my-on-call.tsx`): also the schedules that reach me through their chain.
- **Notes** (`oncall:detail.v1Notes`): the text says that only one layer exists. Rewrite it.
- Every text in the 13 languages. Usable on a phone, day buttons included.

### 7. Coverage, iCal, documentation

- `escalationcoverage` (`Rosters`) and `monitoringcoverage` (`evaluateSchedule`, `policies.go:250`) follow the chain: a
  member reached only through a next schedule is covered. The existing gaps are reported for each schedule of the
  chain. New kind `schedule_off_hours` when the chain leaves hours without anybody: shown as information, it does not
  count as a gap and does not change `reachesPerson`.
- The iCal feed contains what the calendar shows: night team and overrides included, no event for the hours without
  anybody.
- `web/docs/docs/features/on-call.md` and its translations: the hours, the next schedule, the page that waits, an example
  with an office and a night team, one with three time zones, one for a person alone. Marked with the version that ships it.
  The sentence "the schedule resolves to exactly one on-call user" is no longer true.
- `wiki/features/notifications-and-escalation.md` and `wiki/roadmap.md` §3.2.

## Out of scope

- Public holidays, several people at once in one schedule, other rotation lengths.
- A severity that depends on the time, quiet hours per person, being on call once outside the hours of the schedule.
- A personal iCal feed with all my shifts.
- Terraform provider, Ansible collection and SDKs: once the version is released.

## Acceptance criteria

- During an override, the calendar, the iCal feed and the page name the same person. An override can be created from
  the dashboard, on a phone too.
- With "Bureau" (Monday to Friday, 09:00 to 18:00) followed by "Nights and weekends", a policy that only targets "Bureau"
  pages the office in the day and the night team otherwise, with no empty hour over 2027.
- Without a next schedule, an incident of Saturday 02:14 that stays open pages on Monday at 09:00, once. It pages nobody if it
  was acknowledged or resolved in between.
- That page survives an edit of the policy, and an acknowledgment followed by an unacknowledgment.
- A schedule without hours behaves exactly as before: same people, same handoffs, same iCal UIDs.

## Tests

- **Overrides**: preview and iCal during an override (fails on `main`), deleted user in the roster, override of a deleted user.
- **Preview equals Resolve**: for a set of schedules, over 60 days that include a clock change, each slot is compared
  with `Resolve` at its start, its middle and its last second.
- **Hours**: Monday 00:00 to 09:00; 14 and 28 March, 4 April, 3 and 31 October and 7 November 2027 with the three time
  zones; midnight crossing on clock changes; daily rotation of 7 on weekdays, everybody between 35 and 36 days over 50
  weeks; loop built by hand in the database.
- **Waiting page**: sent at the opening; cancelled by acknowledge, resolve, snooze; one wait across repeats; two steps that
  keep their distance; policy renamed in between; acknowledge then unacknowledge; the other targets of the step paged at
  once. The "nobody is paged" tests need a positive control.
- **API**: each refusal, `null` against absent, another organization, 409 on delete with the names.
- **Both engines** for the columns, the constraint and the SQL `NULL` of a cleared list.
- **Playwright**, desktop and phone: create hours, chain two schedules, add an override, read the calendar.

## To verify while implementing

- The router accepts the static `/preview` beside `/:uid` for the same prefix.
- Whether the `check` on the added SQLite column survives the table rebuilds of later migrations. It was tried on SQLite 3.55
  with existing rows: a next schedule without hours and a schedule that follows itself are both refused.
- Other open pull requests plan a migration `073` too: the last one to merge takes the next number, or the section.
