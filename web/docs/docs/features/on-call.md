---
sidebar_position: 5
title: On-Call & Escalation
---

# On-Call & Escalation

SolidPing can route incidents to the right person at the right time using **on-call schedules** and **escalation policies**. Together they answer two questions: *who is responsible right now?* and *what happens if they don't respond?*

## On-Call Schedules

A schedule defines a rotation of users who take turns being on call.

| Setting | Description |
|---------|-------------|
| Name / Slug | Schedule identity |
| Timezone | Local timezone used for handoff calculations (DST-safe) |
| Rotation Type | `daily` or `weekly` |
| Handoff Time | Wall-clock time of day the rotation hands off (`HH:MM`) |
| Handoff Weekday | Day of week for weekly rotations |
| Start At | Anchor point for the first handoff, at most 10 years ago (since v0.82.0) |
| Roster | Ordered list of users in the rotation |
| On-call hours | `Always`, or certain hours of the week (since v0.82.0) |
| Outside these hours | Nobody, or another schedule that takes over (since v0.82.0) |

A schedule has at most one person on call at a time. Without on-call hours, somebody is always on call once the schedule has started.

### On-call hours

*Since v0.82.0.*

By default a schedule is on call 24 hours a day. Pick **Certain hours** to limit it: 1 to 20 ranges, each with its days, a start and an end, in the timezone of the schedule. An end before the start, or equal to it, is on the next day, so `Monday 18:00 to 09:00` ends on Tuesday morning. On the days the clocks change, the hours follow the local time.

The hours change who is paged, not the rotation: handoffs stay at their usual time. With a daily rotation, the days without any on-call hours are skipped, so a team on call from Monday to Friday shares the weekdays evenly.

Then choose what happens **outside these hours**:

- **Another schedule takes over.** It has its own rotation, timezone and hours, and it can hand over to a third one. An escalation policy only targets the first schedule. A schedule that would come back to itself is refused.
- **Nobody: the page waits** for the next opening (see below).

The form shows the week that results, one row per day, with the hours without anybody. The calendar of the schedule page shows the next 14 days the same way: read the calendar of the schedule your policy targets, because the calendar of a schedule that takes over shows its whole rotation, 24 hours a day.

A schedule that takes over from others cannot be deleted until they stop using it.

### When nobody is on call, the page waits

When an escalation step targets a schedule that is outside its hours and nothing takes over, the page is kept until the schedule opens. The incident timeline says until when: *"Bureau: nobody on call, the page waits until Monday 09:00"*.

- At the opening, SolidPing checks the incident again. If it is still open and nobody acknowledged it, the person on call at that time is paged, once, whatever the number of repeats.
- Acknowledging, resolving or snoozing the incident cancels the waiting page. Removing the acknowledgment brings it back.
- The other targets of the step, the next steps and the repeats are not delayed. To be told at once as well, add a channel, or a person, to the policy.
- Two steps that wait for the same opening keep the time between them: steps 15 minutes apart page at 09:00 and 09:15.
- Editing the policy does not lose the page. Extending the hours does not bring it forward.

### Examples

**An office and a night team.** Create `Nights and weekends`, always on call, then `Bureau`, on call from Monday to Friday, 09:00 to 18:00, with `Nights and weekends` outside these hours. The policy targets `Bureau` only.

**Three time zones.** One schedule per office, each in its own timezone: `Paris`, 09:00 to 17:00, hands over to `New York`, 10:00 to 21:00, which hands over to `Singapore`, 09:00 to 17:00. Outside its hours, a schedule asks the next one, and the policy targets `Paris` only. Overlaps are fine: the first schedule that is inside its hours answers. Hours that none of the three covers are hatched in the calendar of `Paris`. Leave an hour of margin, because countries do not change their clocks on the same day.

**One person alone.** A schedule with one member, on call every day from 08:00 to 22:00, and nobody outside these hours. An incident of the night pages at 08:00 if it is still open.

### Overrides

Need someone to cover a shift? Add a time-bounded **override** that temporarily replaces the scheduled user between a start and end time, with an optional reason. Overrides take precedence over the normal rotation. An override replaces the person, never the hours: it does not put anybody on call outside the on-call hours of the schedule. Add it from the **Overrides** card of the schedule page. Adding or removing an override is recorded in the [audit log](./audit-log.md), with who made the change.

### iCal Feed

Each schedule can publish a private **iCal feed**, so on-call shifts show up in Google Calendar, Apple Calendar, or Outlook. It shows what the calendar of the schedule shows: overrides and the schedules that take over included. The feed token can be enabled, disabled, or rotated at any time.

## Escalation Policies

An escalation policy is an ordered list of **steps**. When an incident fires, the policy walks down the steps, waiting between each, until the incident is acknowledged or the policy is exhausted.

### Steps and Targets

Each step waits a configurable delay, then notifies one or more **targets** in parallel. A target can be:

| Target Type | Notifies |
|-------------|----------|
| `user` | A specific user |
| `schedule` | Whoever is currently on call for an on-call schedule, or for the one that takes over outside its hours |
| `connection` | A notification connection (Slack channel, webhook, etc.) |
| `all_admins` | Every administrator in the organization |

A target must belong to the policy's organization: a user must be a current member, and a schedule or an integration must be one of its own. Saving steps with any other target is refused, naming the step and the target. A target that stops being valid later, such as a member who left (named directly, or on call through a schedule), is skipped when the step fires: the incident records it, and the other targets and steps continue.

### Repeats

A policy can **repeat** its whole sequence a configurable number of times, with a delay between repeats — useful for "keep paging until someone acknowledges" behavior.

### Check that your policies reach someone

A policy can look complete and still page nobody: a step that targets a schedule with nobody in it, a user who left, a disabled integration. The [monitoring coverage](./monitoring-coverage.md) report, on **Organization > Compliance**, lists the checks that alert nobody, the gaps of every policy and the members no policy reaches.

## How It Fits Together

```mermaid
flowchart TD
    Created["Incident created"] --> S1["Escalation step 1<br/>notify on-call user (via schedule)"]
    S1 -->|wait, no ack| S2["Escalation step 2<br/>notify backup user + Slack channel"]
    S2 -->|wait, no ack| S3["Escalation step 3<br/>notify all admins"]
    S3 -.->|repeat?| S1
```

Acknowledging the incident stops the escalation. See [Incidents](/features/incidents#acknowledge-snooze-resolve) for acknowledgment, snooze, and resolution.
