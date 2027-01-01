import type { CheckHeartbeat, CheckSchedule } from "@/api/hooks";

/**
 * When a heartbeat is expected (spec 2027-01-01-07): at a regular interval, or
 * at the times of a cron expression. The state the check form edits, and the
 * state the check page shows.
 */

export type AmountUnit = "seconds" | "minutes" | "hours" | "days";

const UNIT_SECONDS: Record<AmountUnit, number> = { seconds: 1, minutes: 60, hours: 3600, days: 86400 };

export const AMOUNT_UNITS = ["seconds", "minutes", "hours", "days"] as const;

/** A duration as it is typed. An empty value is none. */
export interface Amount {
  value: string;
  unit: AmountUnit;
}

export interface HeartbeatFormState {
  mode: "interval" | "cron";
  cron: string;
  timezone: string;
  grace: Amount;
  maxRun: Amount;
  /** The form wrote the value itself: it follows the cron until it is edited,
   * and leaves with it. */
  graceProposed: boolean;
  maxRunProposed: boolean;
}

const DEFAULT_CRON = "0 3 * * *";
const DEFAULT_GRACE_SECONDS = 30 * 60;
const DEFAULT_MAX_RUN_SECONDS = 3600;

/** The expressions one click writes, and the key of their label. */
export const CRON_PRESETS = [
  { cron: "0 * * * *", label: "hourly" },
  { cron: "0 3 * * *", label: "daily" },
  { cron: "0 3 * * 1-5", label: "weekdays" },
  { cron: "0 3 * * 1", label: "weekly" },
  { cron: "0 3 1 * *", label: "monthly" },
] as const;

export function amountSeconds(amount: Amount): number | null {
  const value = Number(amount.value.trim() || NaN);
  return Number.isFinite(value) ? Math.round(value * UNIT_SECONDS[amount.unit]) : null;
}

/** The largest unit that writes the duration as a whole number. */
export function amountOf(seconds: number | null | undefined, emptyUnit: AmountUnit = "minutes"): Amount {
  if (seconds === null || seconds === undefined) return { value: "", unit: emptyUnit };
  const unit = [...AMOUNT_UNITS].reverse().find((u) => seconds > 0 && seconds % UNIT_SECONDS[u] === 0) ?? "seconds";
  return { value: String(seconds / UNIT_SECONDS[unit]), unit };
}

export interface HeartbeatSettings {
  schedule?: CheckSchedule | null;
  graceSeconds?: number | null;
  maxRunSeconds?: number | null;
}

export function heartbeatFormState(stored: HeartbeatSettings | undefined, browserTimezone: string): HeartbeatFormState {
  return {
    mode: stored?.schedule ? "cron" : "interval",
    cron: stored?.schedule?.cron ?? DEFAULT_CRON,
    timezone: stored?.schedule?.timezone ?? browserTimezone,
    grace: amountOf(stored?.graceSeconds),
    maxRun: amountOf(stored?.maxRunSeconds, "hours"),
    graceProposed: false,
    maxRunProposed: false,
  };
}

/** The other mode. A cron proposes a grace time and a run limit; what was
 * proposed leaves with it. */
export function switchHeartbeatMode(state: HeartbeatFormState, mode: HeartbeatFormState["mode"]): HeartbeatFormState {
  if (mode === state.mode) return state;
  if (mode === "interval") {
    return {
      ...state,
      mode,
      grace: state.graceProposed ? amountOf(null) : state.grace,
      maxRun: state.maxRunProposed ? amountOf(null, "hours") : state.maxRun,
      graceProposed: false,
      maxRunProposed: false,
    };
  }
  const maxRunEmpty = amountSeconds(state.maxRun) === null;
  return {
    ...state,
    mode,
    graceProposed: amountSeconds(state.grace) === null,
    maxRun: maxRunEmpty ? amountOf(DEFAULT_MAX_RUN_SECONDS) : state.maxRun,
    maxRunProposed: maxRunEmpty,
  };
}

/** 30 minutes, or half the shortest time between two occurrences when that is
 * less. */
export function proposedGraceSeconds(shortestGapSeconds: number): number {
  return Math.min(DEFAULT_GRACE_SECONDS, Math.floor(shortestGapSeconds / 2));
}

/** The incident opens at the end of the grace and closes at the first good
 * signal: no confirmation nor recovery period. */
export function evaluatesByDeadline(state: HeartbeatFormState): boolean {
  return state.mode === "cron" || amountSeconds(state.grace) !== null;
}

/** What the request says about it. On create, none is left out; on edit it is
 * sent as null, which removes the stored value. */
export function heartbeatRequestFields(state: HeartbeatFormState, period: string, edit: boolean, hadSchedule: boolean) {
  const none = edit ? null : undefined;
  return {
    ...(state.mode === "cron"
      ? { period: undefined, schedule: { cron: state.cron.trim(), timezone: state.timezone } }
      : { period, schedule: edit && hadSchedule ? null : undefined }),
    graceSeconds: amountSeconds(state.grace) ?? none,
    maxRunSeconds: amountSeconds(state.maxRun) ?? none,
  };
}

/** A limit of zero, or a negative one, is refused before it is sent. */
export function amountError(amount: Amount, minSeconds: number): boolean {
  if (amount.value.trim() === "") return false;
  const seconds = amountSeconds(amount);
  return seconds === null || seconds < minSeconds || seconds > 366 * 86400;
}

/** "Mon, 4 Jan 2027, 03:15" in the timezone of the cron, else the browser's. */
export function formatSignalTime(iso: string, language: string, timeZone?: string): string {
  const date = new Date(iso);
  const options: Intl.DateTimeFormatOptions = {
    weekday: "short",
    day: "numeric",
    month: "short",
    year: "numeric",
    hour: "2-digit",
    minute: "2-digit",
    // The seconds of a signal or of a short grace time, not ":00" everywhere.
    ...(date.getUTCSeconds() === 0 ? {} : { second: "2-digit" }),
  };
  try {
    return new Intl.DateTimeFormat(language, { ...options, timeZone }).format(date);
  } catch {
    // A timezone this browser does not know.
    return new Intl.DateTimeFormat(language, options).format(date);
  }
}

export type HeartbeatPhase = "waiting" | "late" | "overdue" | "running";

/** Where a heartbeat stands. Overdue lasts until the server writes the missed
 * signal and waits for the next one. Null when it waits for nothing (disabled, or
 * nothing received yet at a regular interval). */
export function heartbeatPhase(heartbeat: CheckHeartbeat | undefined, now: number): HeartbeatPhase | null {
  if (!heartbeat) return null;
  if (heartbeat.runStartedAt) return "running";
  if (!heartbeat.expectedAt) return null;
  if (now < new Date(heartbeat.expectedAt).getTime()) return "waiting";
  return heartbeat.deadlineAt && now < new Date(heartbeat.deadlineAt).getTime() ? "late" : "overdue";
}
