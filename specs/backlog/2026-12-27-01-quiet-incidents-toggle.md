# A check that alerts without filling the incident list

GitHub issue: https://github.com/solidping/solidping/issues/1826 (and #1263)

In `backlog/` until the reporter answers the two questions asked in #1826: is one alert plus one
recovery notice enough, and is a record hidden from the default list acceptable?

## Problem

For some checks, an incident per outage is noise: nobody acts on it and the list fills up. The
answer given in #1263 was a very long confirmation period. It stops the incidents, but it also
silences the alerts, because both hang on the same clock. (It also hid the failure from status
pages, which #1826 fixed on its own.)

The need, in the reporter's words: no automatic incident for this check, incidents created by hand
only, and still a notification after a short confirmation.

## Proposal

A per-check toggle in **Incident tracking**, "Create incidents automatically", on by default. Off
makes the check open **quiet** incidents.

A quiet incident is an ordinary check incident with a flag, not a new path:

- it opens when the confirmation period elapses and resolves after the recovery period, with the
  same flap backoff, reopening and dependency rules;
- it sends the opening alert and the resolved notice to the check's own channels, worded as a
  failure and a recovery, without "incident" vocabulary or acknowledge buttons;
- it has no escalation policy, no `incident.escalated`, no reminder;
- it is never auto-published on a status page and sends nothing to its subscribers. The component
  still reads **Down**, from the check's status;
- it is left out of the default incident list, the dashboard counters and cards, and the insights.
  A filter of the incident list shows quiet incidents.

A declared incident on the same check behaves as today.

## Why not "down without an incident"

`processCheckResult` guarantees that a check never reads `down` with no incident behind it, and
`notifications.Payload` carries an incident that every sender reads. Alerts without one would need
a second implementation of recovery, flapping, dependency suppression and threading.

## Decisions

- The flag is stamped on the incident when it opens. Changing the toggle does not change an incident
  already open.
- Availability and SLOs do not change: a quiet incident is still downtime. Only lists, counters,
  insights, escalation and publication ignore it.
- The confirmation period keeps its 30-day maximum. `features/incidents.md` stops recommending a
  long one to avoid incidents, and points to the toggle.
- No separate alert delay and no repeat (option 3 of #1826): nobody asked for them.

## To verify

- Every caller of `ListIncidents`, one by one: which must see quiet incidents (availability, SLO,
  uptime reports, evidence pack) and which must not. `HideSuppressed` is the precedent for a flag
  that hides rows, and its callers are the starting list.
- What an existing integration that opens a ticket or a page per incident (PagerDuty, Opsgenie) does
  with a quiet one: it needs both the opening and the resolution to close its own alert.

## Acceptance Criteria

- [ ] With the toggle off, an outage longer than the confirmation period sends one alert and one
      recovery notice, and the default incident list stays empty
- [ ] No escalation step, reminder or status page publication comes from a quiet incident
- [ ] The status page component reads Down for the outage, and availability counts it
- [ ] With the toggle on, nothing changes for existing checks
- [ ] Toggle available in the API, the OpenAPI file, config as code and MCP; translated in every
      dashboard locale
- [ ] Docs in English and French
