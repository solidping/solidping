// Pure timezone helpers for one-time maintenance windows (issue #1877).
//
// The API stays UTC-only: instants go in and come out as UTC RFC 3339. Only
// the form interprets the wall clock (and renders it back) in the operator's
// selected IANA zone. Everything here is Intl-based and side-effect free.
//
// DST rules (spec 2026-12-27-01):
//  - a nonexistent local time (spring-forward gap) shifts forward by the gap
//    (02:30 → 03:30 on the transition day), deterministically;
//  - an ambiguous fall-back time (01:30 happens twice) uses the earlier
//    offset (the first occurrence, EDT in America/New_York).

const MIN = 60_000;

// Wall-clock parts of an instant in a zone, via Intl formatToParts.
interface WallClock {
  year: number;
  month: number; // 1-based
  day: number;
  hour: number;
  minute: number;
}

const wallFormatters = new Map<string, Intl.DateTimeFormat>();

function wallFormatter(tz: string): Intl.DateTimeFormat {
  let fmt = wallFormatters.get(tz);
  if (!fmt) {
    fmt = new Intl.DateTimeFormat("en-US", {
      timeZone: tz,
      hour12: false,
      year: "numeric",
      month: "2-digit",
      day: "2-digit",
      hour: "2-digit",
      minute: "2-digit",
    });
    wallFormatters.set(tz, fmt);
  }
  return fmt;
}

export function normalizeWallClockHour(w: WallClock): WallClock {
  if (w.hour !== 24) return w;
  // h24 runtimes render midnight as hour 24 *with the previous day's date*;
  // treat it as 00:00 of the following day.
  const next = new Date(Date.UTC(w.year, w.month - 1, w.day + 1));
  return {
    year: next.getUTCFullYear(),
    month: next.getUTCMonth() + 1,
    day: next.getUTCDate(),
    hour: 0,
    minute: w.minute,
  };
}

function wallInTz(tz: string, instantMs: number): WallClock {
  const parts = wallFormatter(tz).formatToParts(new Date(instantMs));
  const get = (type: string) =>
    Number(parts.find((p) => p.type === type)?.value);
  return normalizeWallClockHour({
    year: get("year"),
    month: get("month"),
    day: get("day"),
    hour: get("hour"),
    minute: get("minute"),
  });
}

// Nominal UTC ms of a wall clock read as if it were UTC.
function wallAsNominal(w: WallClock): number {
  return Date.UTC(w.year, w.month - 1, w.day, w.hour, w.minute);
}

// Offset (ms) of `tz` at the given instant: wallAsUTC - instantUTC.
function offsetAt(tz: string, instantMs: number): number {
  return wallAsNominal(wallInTz(tz, instantMs)) - instantMs;
}

export function defaultBrowserTimezone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
  } catch {
    return "UTC";
  }
}

// The searchable IANA list behind the shared TimezoneCombobox. Falls back to
// a minimal list when Intl.supportedValuesOf is unavailable (older engines).
const TIMEZONE_FALLBACK = ["UTC"];

// Pure list builder behind the shared TimezoneCombobox. Real browsers do not
// include the bare "UTC" entry in Intl.supportedValuesOf("timeZone"), but the
// form promises a UTC option; always put it first, keep the rest sorted, and
// make sure the currently selected value is present even when the runtime
// omits it (some engines list exotic subsets).
export function timezoneOptions(
  supported: string[],
  current?: string,
): string[] {
  const set = new Set<string>(supported);
  set.add("UTC");
  if (current) set.add(current);
  const rest = [...set]
    .filter((tz) => tz !== "UTC")
    .sort((a, b) => a.localeCompare(b));
  return ["UTC", ...rest];
}

export function supportedTimezones(): string[] {
  const intl = Intl as typeof Intl & {
    supportedValuesOf?: (k: string) => string[];
  };
  try {
    const list = intl.supportedValuesOf?.("timeZone");
    if (list && list.length > 0) return list;
  } catch {
    // fall through to the fallback list
  }
  return TIMEZONE_FALLBACK;
}

export function getTimezones(): string[] {
  return timezoneOptions(supportedTimezones());
}

export interface ZonedInput {
  date: string; // "YYYY-MM-DD"
  time: string; // "HH:mm"
}

// Parse a datetime-local value ("YYYY-MM-DDTHH:mm") into its pieces.
function parseInput(date: string, time: string): WallClock | null {
  const dm = /^(\d{4})-(\d{2})-(\d{2})$/.exec(date);
  const tm = /^(\d{2}):(\d{2})$/.exec(time);
  if (!dm || !tm) return null;
  const year = Number(dm[1]);
  const month = Number(dm[2]);
  const day = Number(dm[3]);
  const hour = Number(tm[1]);
  const minute = Number(tm[2]);
  if (
    month < 1 || month > 12 || day < 1 || day > 31 ||
    hour > 23 || minute > 59
  ) {
    return null;
  }
  return { year, month, day, hour, minute };
}

const pad2 = (n: number) => String(n).padStart(2, "0");

export function wallToInput(w: WallClock): ZonedInput {
  return {
    date: `${w.year}-${pad2(w.month)}-${pad2(w.day)}`,
    time: `${pad2(w.hour)}:${pad2(w.minute)}`,
  };
}

// zonedInputToUtc converts a wall clock in `tz` to a UTC RFC 3339 instant.
// Returns null when the input cannot be parsed.
//
// Gap handling: the input wall clock does not exist, so the result is the
// instant whose wall clock is the input shifted forward by the gap.
// Overlap handling: both instants map back to the input; the earlier offset
// (earlier instant) wins.
export function zonedInputToUtc(
  date: string,
  time: string,
  tz: string,
): string | null {
  const input = parseInput(date, time);
  if (!input) return null;
  const nominal = wallAsNominal(input);

  // Refine an initial offset guess against the zone.
  let instant = nominal - offsetAt(tz, nominal);
  for (let i = 0; i < 3; i++) {
    instant = nominal - offsetAt(tz, instant);
  }

  const SEARCH_WINDOW = 26 * 60 * MIN; // beyond any real offset (~±14h)

  if (wallAsNominal(wallInTz(tz, instant)) === nominal) {
    // Exact wall-clock match. For a fall-back overlap the match region is
    // contiguous; binary-search its lower bound to take the EARLIER offset.
    let lo = instant - SEARCH_WINDOW;
    let hi = instant;
    while (hi - lo > MIN) {
      const mid = Math.floor((lo + hi) / 2 / MIN) * MIN;
      if (wallAsNominal(wallInTz(tz, mid)) === nominal) {
        hi = mid;
      } else {
        lo = mid;
      }
    }
    return new Date(hi).toISOString();
  }

  // No exact match: the input falls in a spring-forward gap. Find the first
  // instant whose wall clock is past the input (binary search on the
  // predicate wallNominal > nominal within the search window), then shift by
  // the difference so 02:30 lands on 03:30, not the first minute after the gap.
  let lo = instant - SEARCH_WINDOW;
  let hi = instant + SEARCH_WINDOW;
  // The predicate is monotonic across a gap: below the transition the wall is
  // before the input, above it the wall is after (same date). Binary search
  // the boundary, then micro-step forward while the wall is still <= input.
  if (wallAsNominal(wallInTz(tz, hi)) <= nominal) return null; // input not reachable
  while (hi - lo > MIN) {
    const mid = Math.floor((lo + hi) / 2 / MIN) * MIN;
    if (wallAsNominal(wallInTz(tz, mid)) > nominal) {
      hi = mid;
    } else {
      lo = mid;
    }
  }
  const firstAfter = hi;
  const wallAfter = wallAsNominal(wallInTz(tz, firstAfter));
  return new Date(firstAfter + (wallAfter - nominal)).toISOString();
}

// utcToZonedInput renders a stored UTC instant as a datetime-local value in
// `tz`, for the form fields and the UTC-equivalent cross-check.
export function utcToZonedInput(iso: string, tz: string): ZonedInput | null {
  const ms = new Date(iso).getTime();
  if (Number.isNaN(ms)) return null;
  return wallToInput(wallInTz(tz, ms));
}

// formatUtcEquivalent renders the UTC wall clock ("HH:mm", plus the date when
// it differs from the entered local date) of a wall clock entered in `tz` —
// the mono cross-check line under the Start/End fields.
export function formatUtcEquivalent(
  date: string,
  time: string,
  tz: string,
): string {
  const iso = zonedInputToUtc(date, time, tz);
  if (!iso) return "";
  const utc = utcToZonedInput(iso, "UTC")!;
  if (utc.date !== date) return `${utc.date} ${utc.time}`;
  return utc.time;
}

// addMinutesWall shifts a datetime-local value by n minutes on the wall clock
// (used for the End = Start + 30 min default; DST transitions inside that 30
// minutes keep the wall arithmetic — the instant conversion happens later).
export function addMinutesWall(value: string, minutes: number): string {
  const m = /^(\d{4}-\d{2}-\d{2})T(\d{2}):(\d{2})$/.exec(value);
  if (!m) return value;
  const base = Date.UTC(
    Number(m[1].slice(0, 4)),
    Number(m[1].slice(5, 7)) - 1,
    Number(m[1].slice(8, 10)),
    Number(m[2]),
    Number(m[3]) + minutes,
  );
  if (Number.isNaN(base)) return value;
  const d = new Date(base);
  return `${d.getUTCFullYear()}-${pad2(d.getUTCMonth() + 1)}-${pad2(d.getUTCDate())}T${pad2(d.getUTCHours())}:${pad2(d.getUTCMinutes())}`;
}

// defaultStartInput returns "now rounded up to the next 5 minutes" as a
// datetime-local value in `tz` (create-mode prefill for Start).
export function defaultStartInput(tz: string, now = new Date()): string {
  const w = wallInTz(tz, now.getTime());
  const rounded = Math.ceil(w.minute / 5) * 5;
  // Rounding can overflow to the next hour (55 → 60) or even the next day.
  const nominal = Date.UTC(w.year, w.month - 1, w.day, w.hour, rounded);
  const d = new Date(nominal);
  return `${d.getUTCFullYear()}-${pad2(d.getUTCMonth() + 1)}-${pad2(d.getUTCDate())}T${pad2(d.getUTCHours())}:${pad2(d.getUTCMinutes())}`;
}

// defaultEndInput returns Start + 30 minutes as a datetime-local value.
export function defaultEndInput(startValue: string): string {
  return addMinutesWall(startValue, 30);
}
