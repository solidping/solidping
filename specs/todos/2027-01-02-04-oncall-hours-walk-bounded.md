---
model: opus
effort: high
pr: own
automerge: false
---

# Finding who is on call costs unbounded CPU on a schedule with hours

## Problem

From security advisory GHSA-fwxw-287w-fvhv.

**Severity: High** (CVSS 7.7). A member with the `user` role can save such a schedule. A viewer can then run the cost again by opening the list. Only `main` is affected: the hours came with #2015, after v0.81.0. **It must be fixed before v0.82.0 is released.**

With a daily rotation and hours, `periodAt` (`server/internal/oncall/rotation.go:30`) walks every day since the start of the schedule, up to 200,000. At each one, `counts` calls `worksBetween`, then `openings` (`server/internal/oncall/hours.go:120`), which goes through every range of three days or more, allocates and sorts. Three values that the user chooses multiply each other:

- the start date: `validateScheduleParams` (`server/internal/handlers/oncallschedules/service.go:682`) does not look at it;
- the number of ranges, limited to 20;
- the number of entries in `days`: `ValidateHours` (`hours.go:31`) checks each one but not how many there are, so the same day can be repeated without limit.

Measured, one call: 15 s with a start 540 years ago and 20 full ranges, 3.5 s with a start 20 years ago and 5,000 entries per range. The walk takes no context, so it goes on after the request has ended.

**Impact:** the walk runs for each schedule of the list, for both previews, for the iCal feed and in the escalation job. A few requests at once keep every CPU of the API server busy, for all organizations, and pages are late.

## Proposal

1. `server/internal/oncall/hours.go`, `ValidateHours`: refuse a range that names a day twice. This limits `days` to 7 entries.
2. `server/internal/oncall/rotation.go`: make a step of the walk cheap. The hours repeat every week, so whether a turn has active time depends on its weekday, except around a change of the clocks. Work it out once per weekday and keep it on `Schedule`, and only call `openings` for a turn that touches a change of the offset of the zone. The answers must stay the same as today.
3. `server/internal/handlers/oncallschedules/service.go`: refuse a start date more than 10 years in the past on create and preview, and on update when the request changes it. A schedule already saved with an older one still resolves, and can still be edited.
4. Pass the context to the walk (`Chain.At`, `Chain.Slots`, `periodAt`) and stop when it ends, checked every few hundred steps.
5. Document the limits in `server/internal/app/openapi/openapi.yaml` (`uniqueItems` and `maxItems: 7` on `days`), then regenerate the client.

## Tests

- `server/internal/oncall/hours_test.go` (new): a range with a repeated day is refused. Fails before the fix.
- `server/internal/oncall/rotation_test.go`: resolving a daily schedule with 20 ranges and a start 540 years ago works out the hours a bounded number of times. Count the calls instead of measuring time. Fails before the fix.
- Same file: a context that is already canceled stops the walk with its error.
- `server/internal/handlers/oncallschedules`: create and preview refuse a start date before the limit. An update that does not touch the start of an old schedule is accepted.
- Positive controls:
  - For a sample of schedules (weekdays only, ranges past midnight, a weekend range, zones with a change of the clocks at midnight), the turn and its index are the same as with the current code, day by day over several years. Keep the current computation in the test as the reference.
  - The existing tests of `oncall` and `oncallschedules` pass unchanged.

## To verify

- Whether a real schedule may need a start more than 10 years ago. The dashboard proposes the current date.
- The same walk without hours (200,000 date additions) stays as it is: it is in every release, and it is cheap.
