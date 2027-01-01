import { describe, expect, it } from "vitest";
import {
  amountError,
  amountOf,
  amountSeconds,
  evaluatesByDeadline,
  formatSignalTime,
  heartbeatFormState,
  heartbeatPhase,
  heartbeatRequestFields,
  proposedGraceSeconds,
  switchHeartbeatMode,
} from "./heartbeat-schedule";

const plain = heartbeatFormState(undefined, "Europe/Paris");
const cron = heartbeatFormState(
  { schedule: { cron: "15 3 * * 1-5", timezone: "UTC" }, graceSeconds: 1800, maxRunSeconds: 5400 },
  "Europe/Paris",
);

describe("amounts", () => {
  it("writes a duration in its largest whole unit, and reads it back", () => {
    for (const [seconds, value, unit] of [
      [45, "45", "seconds"],
      [5400, "90", "minutes"],
      [7200, "2", "hours"],
      [172800, "2", "days"],
      [0, "0", "seconds"],
    ] as const) {
      expect(amountOf(seconds)).toEqual({ value, unit });
      expect(amountSeconds({ value, unit })).toBe(seconds);
    }
    expect(amountSeconds(amountOf(null))).toBeNull();
  });

  it("refuses what the server refuses", () => {
    expect(amountError({ value: "", unit: "hours" }, 1)).toBe(false);
    expect(amountError({ value: "0", unit: "hours" }, 0)).toBe(false);
    expect(amountError({ value: "0", unit: "hours" }, 1)).toBe(true);
    expect(amountError({ value: "-1", unit: "hours" }, 0)).toBe(true);
    expect(amountError({ value: "367", unit: "days" }, 0)).toBe(true);
  });
});

describe("the two modes", () => {
  it("starts from what is stored, in the browser's timezone otherwise", () => {
    expect(plain).toMatchObject({ mode: "interval", timezone: "Europe/Paris", grace: { value: "" }, maxRun: { value: "" } });
    expect(cron).toMatchObject({ mode: "cron", cron: "15 3 * * 1-5", timezone: "UTC", grace: { value: "30" } });
  });

  it("proposes a grace time and a run of one hour with a cron, and takes them back", () => {
    const proposed = switchHeartbeatMode(plain, "cron");
    expect(proposed).toMatchObject({ graceProposed: true, maxRun: { value: "1", unit: "hours" } });
    const back = switchHeartbeatMode({ ...proposed, grace: amountOf(1800) }, "interval");
    expect(amountSeconds(back.grace)).toBeNull();
    expect(amountSeconds(back.maxRun)).toBeNull();
  });

  it("keeps what was written", () => {
    const interval = switchHeartbeatMode(cron, "interval");
    expect(amountSeconds(interval.grace)).toBe(1800);
    expect(switchHeartbeatMode(interval, "cron")).toMatchObject({ graceProposed: false, maxRunProposed: false });
    expect(switchHeartbeatMode(cron, "cron")).toBe(cron);
  });

  it("proposes 30 minutes, or half the shortest gap", () => {
    expect(proposedGraceSeconds(86400)).toBe(1800);
    expect(proposedGraceSeconds(600)).toBe(300);
  });

  it("is evaluated by deadline with a cron or a grace time", () => {
    expect(evaluatesByDeadline(cron)).toBe(true);
    expect(evaluatesByDeadline(plain)).toBe(false);
    expect(evaluatesByDeadline({ ...plain, grace: amountOf(60) })).toBe(true);
  });
});

describe("the request", () => {
  it("sends a cron without a period", () => {
    expect(heartbeatRequestFields(cron, "01:00:00", true, false)).toEqual({
      period: undefined,
      schedule: { cron: "15 3 * * 1-5", timezone: "UTC" },
      graceSeconds: 1800,
      maxRunSeconds: 5400,
    });
  });

  it("removes the cron with a period, on a check that had one only", () => {
    expect(heartbeatRequestFields(plain, "01:00:00", true, true)).toEqual({
      period: "01:00:00",
      schedule: null,
      graceSeconds: null,
      maxRunSeconds: null,
    });
    expect(heartbeatRequestFields(plain, "01:00:00", true, false).schedule).toBeUndefined();
    expect(heartbeatRequestFields(plain, "01:00:00", false, false)).toEqual({ period: "01:00:00" });
  });
});

describe("the check page", () => {
  const at = (minutes: number) => new Date(Date.UTC(2027, 0, 4, 3, minutes)).toISOString();
  const now = (minutes: number) => Date.UTC(2027, 0, 4, 3, minutes);

  it("tells the phases apart", () => {
    const heartbeat = { expectedAt: at(15), deadlineAt: at(45) };
    expect(heartbeatPhase(heartbeat, now(0))).toBe("waiting");
    expect(heartbeatPhase(heartbeat, now(20))).toBe("late");
    expect(heartbeatPhase(heartbeat, now(50))).toBe("overdue");
    expect(heartbeatPhase({ expectedAt: at(15) }, now(20))).toBe("overdue");
    expect(heartbeatPhase({ ...heartbeat, runStartedAt: at(10) }, now(20))).toBe("running");
    expect(heartbeatPhase({ lastBeatAt: at(0) }, now(20))).toBeNull();
    expect(heartbeatPhase(undefined, now(20))).toBeNull();
  });

  it("writes a time in the timezone of the cron, in the browser's when it is unknown", () => {
    expect(formatSignalTime("2027-01-04T02:15:00Z", "en-GB", "Europe/Paris")).toContain("03:15");
    expect(formatSignalTime("2027-01-04T02:15:00Z", "en-GB", "Mars/Olympus")).toContain("2027");
    expect(formatSignalTime("2027-01-04T02:15:30Z", "en-GB", "UTC")).toContain("02:15:30");
  });
});
