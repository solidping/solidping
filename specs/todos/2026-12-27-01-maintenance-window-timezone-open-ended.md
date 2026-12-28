# Maintenance windows: timezone picker, sensible defaults, open-ended windows

Issue: [#1877](https://github.com/solidping/solidping/issues/1877)

## Problem

One-time maintenance windows are entered and displayed as UTC wall-clock, forcing
operators to do mental zone math. They also cannot represent "until I stop it" —
every one-time window requires an end, so an operator must keep editing to extend a
window that is still in progress.

## Proposal

1. **Timezone picker on one-time windows** (`recurrence === "none"`): searchable IANA
   combobox defaulting to the browser timezone, falling back to UTC, with a
   "Use my timezone ({{tz}})" reset link when the selection differs. Times are entered
   in that zone and converted to UTC instants on save; the API remains UTC-only. A UTC
   equivalent is shown under Start/End. Recurring windows keep their UTC-labeled fields
   unchanged (storing an IANA zone on the window is a follow-up).
2. **Defaults**: on create, Start = now rounded up to the next 5 minutes and
   End = Start + 30 min in the selected zone. End follows Start while it has not been
   edited by hand; once edited it stops following. Picking a date keeps the prefilled
   time.
3. **Open-ended one-time windows**: `endAt` becomes optional/nullable for one-time
   windows only. UI checkbox "Open-ended (no end time)" clears and disables End
   (unticking restores Start + 30 min). Summary reads "no end time". Detail page gains
   **End now** (server-stamped, confirm dialog, open-ended + active windows only).
   Public status page renders "Until further notice" (and a not-yet-started open-ended
   window shows its start time with no end time). Clearing End on an already-ended
   one-time window re-opens it and makes it active immediately when now >= Start.

## Decisions

- `endAt` is nullable in DB/model; the service enforces "null only for recurrence none".
- Response `endAt` is always serialized (`null` when open-ended), never omitted.
- "End now" stamps server time (never client); `POST /api/v1/orgs/{org}/maintenance-windows/{uid}/end`;
  409 when recurrence != none, now < Start, or already ended.
- DST: a nonexistent local time (spring-forward gap) shifts forward deterministically;
  an ambiguous fall-back time uses the earlier offset. Both unit-tested.
- Existing rows unchanged; recurring schedule behavior untouched (UTC anchor).
- MCP / `sp apply` / CLI: omitted `endAt` = open-ended for one-time only; clearing an
  end via MCP is out of scope; `sp apply` treats the manifest as authoritative
  (`ClearEndAt` when omitted).

## Acceptance criteria

- [ ] AC1: One-time create/edit show a timezone combobox defaulting to the browser zone (UTC fallback); entered times round-trip to the same UTC instants and the UTC equivalent is visible.
- [ ] AC2: Defaults populate Start = now↑5min, End = Start + 30 min; End follows Start until edited; date-only changes preserve the time.
- [ ] AC3: One-time windows can be created/updated with `endAt: null`; recurring create/update still reject missing/empty `endAt`.
- [ ] AC4: "End now" sets `end_at` = server now for open-ended active windows; 409 otherwise; audited.
- [ ] AC5: Public page shows "Until further notice" for ongoing open-ended and start-with-no-end for upcoming open-ended.
- [ ] AC6: List filters/status treat a null end as running (active/upcoming), never past.
- [ ] AC7: `sp apply` / MCP accept omitted `endAt` for one-time; existing manifests and MCP calls keep working.
- [ ] AC8: Postgres + SQLite migrations apply and `make lint-migrations` passes.
