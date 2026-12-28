import { describe, expect, it } from "vitest";
import {
  addMinutesWall,
  defaultEndInput,
  defaultStartInput,
  normalizeWallClockHour,
  formatUtcEquivalent,
  getTimezones,
  timezoneOptions,
  utcToZonedInput,
  zonedInputToUtc,
} from "./maintenance-window-timezone";

describe("zonedInputToUtc", () => {
  it("round-trips through utcToZonedInput in a fixed-offset zone (UTC)", () => {
    const iso = zonedInputToUtc("2026-03-01", "09:05", "UTC");
    expect(iso).toBe("2026-03-01T09:05:00.000Z");
    expect(utcToZonedInput(iso!, "UTC")).toEqual({
      date: "2026-03-01",
      time: "09:05",
    });
  });

  it("converts a plain zone offset (Europe/Paris winter)", () => {
    // CET = UTC+1 in March before the DST switch.
    expect(zonedInputToUtc("2026-02-15", "12:00", "Europe/Paris")).toBe(
      "2026-02-15T11:00:00.000Z",
    );
  });

  it("round-trips in a DST zone (America/New_York, summer)", () => {
    const iso = zonedInputToUtc("2026-07-01", "09:30", "America/New_York");
    expect(iso).toBe("2026-07-01T13:30:00.000Z"); // EDT = UTC-4
    expect(utcToZonedInput(iso!, "America/New_York")).toEqual({
      date: "2026-07-01",
      time: "09:30",
    });
  });

  it("round-trips across a date line (Pacific/Auckland)", () => {
    const iso = zonedInputToUtc("2026-07-01", "00:30", "Pacific/Auckland");
    expect(iso).toBe("2026-06-30T12:30:00.000Z"); // NZST = UTC+12
    expect(utcToZonedInput(iso!, "Pacific/Auckland")).toEqual({
      date: "2026-07-01",
      time: "00:30",
    });
  });

  it("shifts a nonexistent spring-forward time forward by the gap", () => {
    // 2026-03-08 02:30 does not exist in America/New_York (clocks 02:00→03:00).
    // Result must be 03:30 local = 07:30 UTC (EDT, UTC-4).
    expect(zonedInputToUtc("2026-03-08", "02:30", "America/New_York")).toBe(
      "2026-03-08T07:30:00.000Z",
    );
  });

  it("picks the earlier offset for an ambiguous fall-back time", () => {
    // 2026-11-01 01:30 happens twice in America/New_York (EDT then EST).
    // Earlier offset = EDT (UTC-4) → 05:30 UTC, not 06:30 UTC.
    expect(zonedInputToUtc("2026-11-01", "01:30", "America/New_York")).toBe(
      "2026-11-01T05:30:00.000Z",
    );
  });

  it("returns null for malformed input", () => {
    expect(zonedInputToUtc("2026-03-01", "9:05", "UTC")).toBeNull();
    expect(zonedInputToUtc("not-a-date", "09:05", "UTC")).toBeNull();
    expect(zonedInputToUtc("2026-03-01", "25:00", "UTC")).toBeNull();
    expect(zonedInputToUtc("", "", "UTC")).toBeNull();
  });
});

describe("utcToZonedInput", () => {
  it("renders a UTC instant in the target zone", () => {
    expect(utcToZonedInput("2026-03-01T08:05:00Z", "Europe/Paris")).toEqual({
      date: "2026-03-01",
      time: "09:05",
    });
  });

  it("returns null for unparseable input", () => {
    expect(utcToZonedInput("garbage", "UTC")).toBeNull();
    expect(utcToZonedInput("", "UTC")).toBeNull();
  });
});

describe("formatUtcEquivalent", () => {
  it("shows the UTC wall clock when the date matches", () => {
    expect(formatUtcEquivalent("2026-03-01", "09:05", "Europe/Paris")).toBe(
      "08:05",
    );
  });

  it("includes the UTC date when it differs from the entered date", () => {
    // 00:30 NZST = 12:30 the previous day in UTC.
    expect(formatUtcEquivalent("2026-07-01", "00:30", "Pacific/Auckland")).toBe(
      "2026-06-30 12:30",
    );
  });

  it("is empty for malformed input", () => {
    expect(formatUtcEquivalent("bad", "09:05", "UTC")).toBe("");
  });
});

describe("wall-clock defaults", () => {
  it("addMinutesWall rolls over hours and days on the wall clock", () => {
    expect(addMinutesWall("2026-03-01T09:45", 30)).toBe("2026-03-01T10:15");
    expect(addMinutesWall("2026-03-01T23:45", 30)).toBe("2026-03-02T00:15");
    expect(addMinutesWall("garbage", 30)).toBe("garbage");
  });

  it("defaultStartInput rounds now up to the next 5 minutes in the zone", () => {
    // 12:03 → 12:05; 12:32 → 12:35; exact minute stays (ceil of x/5).
    const start = defaultStartInput("UTC", new Date("2026-03-01T12:03:07Z"));
    expect(start).toBe("2026-03-01T12:05");
    const exact = defaultStartInput("UTC", new Date("2026-03-01T12:05:00Z"));
    expect(exact).toBe("2026-03-01T12:05");
    const roll = defaultStartInput("UTC", new Date("2026-03-01T12:57:00Z"));
    expect(roll).toBe("2026-03-01T13:00");
  });

  it("defaultEndInput is Start + 30 minutes", () => {
    expect(defaultEndInput("2026-03-01T09:05")).toBe("2026-03-01T09:35");
  });
});

describe("timezoneOptions", () => {
  // Typical real-browser output: Intl.supportedValuesOf("timeZone") contains
  // Area/Location zones but NOT the bare "UTC" entry.
  const BROWSER_LIKE = [
    "America/New_York",
    "Europe/Paris",
    "Asia/Tokyo",
  ];

  it("always includes UTC first, even when supportedValuesOf omits it", () => {
    const options = timezoneOptions(BROWSER_LIKE);
    expect(options[0]).toBe("UTC");
    expect(options).toContain("UTC");
    expect(options).toContain("Europe/Paris");
  });

  it("sorts the remaining zones alphabetically", () => {
    expect(timezoneOptions(BROWSER_LIKE)).toEqual([
      "UTC",
      "America/New_York",
      "Asia/Tokyo",
      "Europe/Paris",
    ]);
  });

  it("deduplicates when the runtime already lists UTC", () => {
    const options = timezoneOptions([...BROWSER_LIKE, "UTC", "UTC"]);
    expect(options[0]).toBe("UTC");
    expect(options.filter((tz) => tz === "UTC")).toHaveLength(1);
  });

  it("includes the currently selected value even if missing from the runtime list", () => {
    const options = timezoneOptions(BROWSER_LIKE, "Pacific/Chatham");
    expect(options).toContain("Pacific/Chatham");
    expect(options.filter((tz) => tz === "Pacific/Chatham")).toHaveLength(1);
  });

  it("works on the minimal fallback list", () => {
    expect(timezoneOptions(["UTC"])).toEqual(["UTC"]);
  });

  it("getTimezones on the real runtime includes UTC exactly once", () => {
    const real = getTimezones();
    expect(real[0]).toBe("UTC");
    expect(real.filter((tz) => tz === "UTC")).toHaveLength(1);
    expect(real).toContain("Europe/Paris");
  });
});

describe("normalizeWallClockHour", () => {
  it("leaves a normal wall clock untouched", () => {
    expect(
      normalizeWallClockHour({
        year: 2026,
        month: 3,
        day: 1,
        hour: 9,
        minute: 5,
      }),
    ).toEqual({ year: 2026, month: 3, day: 1, hour: 9, minute: 5 });
  });

  it("maps h24 midnight to 00:00 of the following day", () => {
    // Some runtimes (hourCycle h24) render midnight as hour 24 with the
    // previous day's date parts; normalization must advance the date.
    expect(
      normalizeWallClockHour({
        year: 2026,
        month: 3,
        day: 1,
        hour: 24,
        minute: 0,
      }),
    ).toEqual({ year: 2026, month: 3, day: 2, hour: 0, minute: 0 });
  });

  it("rolls over month and year boundaries", () => {
    expect(
      normalizeWallClockHour({
        year: 2026,
        month: 12,
        day: 31,
        hour: 24,
        minute: 30,
      }),
    ).toEqual({ year: 2027, month: 1, day: 1, hour: 0, minute: 30 });
  });
});
