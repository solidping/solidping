// Pure helpers of the on-call pages (spec 2027-01-01-08). Who is on call is
// always computed by the server: nothing here applies the hours.
import type {
  OnCallHoursRange,
  OnCallPreviewSlot,
  OnCallSchedule,
} from "@/api/hooks";
import { ApiError } from "@/api/client";
import { utcToZonedInput } from "@/lib/maintenance-window-timezone";

export const DAY_MINUTES = 24 * 60;

/** A stretch of one day with one answer. userUid is null when nobody is on call. */
export interface CalendarSegment {
  startMinute: number;
  endMinute: number;
  userUid: string | null;
  scheduleUid?: string | null;
  overrideUid?: string | null;
}

export interface CalendarDay {
  /** YYYY-MM-DD in the timezone of the schedule. */
  date: string;
  segments: CalendarSegment[];
}

function sameAnswer(a: CalendarSegment, b: CalendarSegment): boolean {
  return (
    a.userUid === b.userUid &&
    a.scheduleUid === b.scheduleUid &&
    a.overrideUid === b.overrideUid
  );
}

function wall(iso: string, timezone: string): { date: string; minute: number } | null {
  const input = utcToZonedInput(iso, timezone);
  if (!input) return null;
  const [hour, minute] = input.time.split(":").map(Number);
  return { date: input.date, minute: hour * 60 + minute };
}

/** The day after a YYYY-MM-DD date. */
export function nextDate(date: string): string {
  const d = new Date(`${date}T00:00:00Z`);
  d.setUTCDate(d.getUTCDate() + 1);
  return d.toISOString().slice(0, 10);
}

// calendarDays cuts the slots of a preview at each midnight of the timezone: one
// row per day, positioned on the wall clock. A handoff to the same person is not
// shown. On the day clocks go back, the repeated hour keeps its first answer.
export function calendarDays(slots: OnCallPreviewSlot[], timezone: string): CalendarDay[] {
  const days: CalendarDay[] = [];

  const dayOf = (date: string): CalendarDay => {
    const last = days[days.length - 1];
    if (last && last.date === date) return last;
    // A hole between two slots still gets its empty rows.
    if (last && last.date < date) {
      for (let d = nextDate(last.date); d < date; d = nextDate(d)) {
        days.push({ date: d, segments: [] });
      }
    }
    const day = { date, segments: [] };
    days.push(day);
    return day;
  };

  for (const slot of slots) {
    const from = wall(slot.from, timezone);
    const to = wall(slot.to, timezone);
    if (!from || !to) continue;

    for (let date = from.date; date <= to.date; date = nextDate(date)) {
      const endMinute = date === to.date ? to.minute : DAY_MINUTES;
      if (endMinute === 0) break;

      const day = dayOf(date);
      const last = day.segments[day.segments.length - 1];
      const segment: CalendarSegment = {
        startMinute: Math.max(date === from.date ? from.minute : 0, last?.endMinute ?? 0),
        endMinute,
        userUid: slot.userUid,
        scheduleUid: slot.scheduleUid,
        overrideUid: slot.overrideUid,
      };
      if (segment.startMinute >= segment.endMinute) continue;

      if (last && last.endMinute === segment.startMinute && sameAnswer(last, segment)) {
        last.endMinute = segment.endMinute;
      } else {
        day.segments.push(segment);
      }
    }
  }

  return days;
}

export function formatMinute(minute: number): string {
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${pad(Math.floor(minute / 60))}:${pad(minute % 60)}`;
}

/** The people of a calendar in order of appearance, which is their color. */
export function calendarPeople(slots: OnCallPreviewSlot[]): string[] {
  return [...new Set(slots.flatMap((slot) => (slot.userUid ? [slot.userUid] : [])))];
}

/** Hours of the slots without anybody, rounded to the half hour. */
export function hoursWithoutAnybody(slots: OnCallPreviewSlot[]): number {
  const ms = slots
    .filter((slot) => slot.userUid === null)
    .reduce((sum, slot) => sum + Date.parse(slot.to) - Date.parse(slot.from), 0);
  return Math.round(ms / 1_800_000) / 2;
}

export interface CurrentShift {
  userUid: string | null;
  until: string;
  /** undefined: the preview ends before the change. null: nobody. */
  nextUserUid?: string | null;
}

/** Who is on call when the preview starts, until when, and who follows. */
export function currentShift(slots: OnCallPreviewSlot[]): CurrentShift | null {
  if (slots.length === 0) return null;

  let end = 0;
  while (end + 1 < slots.length && slots[end + 1].userUid === slots[0].userUid) end++;

  return {
    userUid: slots[0].userUid,
    until: slots[end].to,
    nextUserUid: slots[end + 1]?.userUid,
  };
}

/** A schedule followed by the ones that take over from it. Stops at a loop. */
export function scheduleChain(
  schedule: OnCallSchedule,
  all: OnCallSchedule[],
): OnCallSchedule[] {
  const chain: OnCallSchedule[] = [];
  let current: OnCallSchedule | undefined = schedule;

  while (current && !chain.some((s) => s.uid === current!.uid)) {
    chain.push(current);
    const next: string | null | undefined = current.activeHours
      ? current.offHoursScheduleUid
      : null;
    current = next ? all.find((s) => s.uid === next) : undefined;
  }

  return chain;
}

/** The schedules that can take over from `uid` without coming back to it. */
export function offHoursCandidates(
  all: OnCallSchedule[],
  uid: string | undefined,
): OnCallSchedule[] {
  return all
    .filter((s) => !uid || !scheduleChain(s, all).some((link) => link.uid === uid))
    .sort((a, b) => a.name.localeCompare(b.name));
}

/** What the server says went wrong, which names the schedules involved. */
export function apiErrorText(err: unknown, fallback: string): string {
  if (err instanceof ApiError) return err.detail || err.message || fallback;
  return err instanceof Error ? err.message : fallback;
}

/** The name of a day of the week, 0 being Monday. */
export function weekdayName(
  day: number,
  locale: string,
  width: "short" | "long" = "short",
): string {
  // 2024-01-01 is a Monday.
  return new Date(Date.UTC(2024, 0, 1 + day)).toLocaleDateString(locale, {
    weekday: width,
    timeZone: "UTC",
  });
}

/** "Mon, Tue, Wed 09:00 - 18:00" */
export function formatHoursRange(range: OnCallHoursRange, locale: string): string {
  const days = [...range.days].sort((a, b) => a - b).map((day) => weekdayName(day, locale));
  return `${days.join(", ")} ${range.from} - ${range.to}`;
}

/** "Monday 09:00", with the date when it is a week away or more. */
export function formatWhen(
  iso: string,
  timezone: string,
  locale: string,
  now: number = Date.now(),
): string {
  const far = Date.parse(iso) - now >= 6 * 24 * 3_600_000;
  return new Date(iso).toLocaleString(locale, {
    timeZone: timezone,
    weekday: "long",
    ...(far ? { day: "numeric", month: "long" } : {}),
    hour: "2-digit",
    minute: "2-digit",
  });
}
