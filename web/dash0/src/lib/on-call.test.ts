import { describe, expect, it } from "vitest";

import { ApiError } from "@/api/client";
import type { OnCallPreviewSlot, OnCallSchedule } from "@/api/hooks";
import {
  apiErrorText,
  calendarDays,
  calendarPeople,
  currentShift,
  formatHoursRange,
  formatMinute,
  formatWhen,
  hoursWithoutAnybody,
  nextDate,
  offHoursCandidates,
  scheduleChain,
  weekdayName,
} from "./on-call";

const slot = (
  userUid: string | null,
  from: string,
  to: string,
  extra: Partial<OnCallPreviewSlot> = {},
): OnCallPreviewSlot => ({ userUid, from: `${from}:00Z`, to: `${to}:00Z`, ...extra });

const rows = (slots: OnCallPreviewSlot[], timezone = "UTC") =>
  calendarDays(slots, timezone).map(
    (day) =>
      `${day.date}: ` +
      day.segments
        .map(
          (s) => `${formatMinute(s.startMinute)}-${formatMinute(s.endMinute)} ${s.userUid ?? "nobody"}`,
        )
        .join(", "),
  );

describe("calendarDays", () => {
  it("cuts at each midnight and keeps the hours without anybody", () => {
    expect(
      rows([
        slot("ada", "2027-01-08T09:00", "2027-01-08T18:00"),
        slot(null, "2027-01-08T18:00", "2027-01-10T00:00"),
        slot("dave", "2027-01-10T00:00", "2027-01-10T12:30"),
      ]),
    ).toEqual([
      "2027-01-08: 09:00-18:00 ada, 18:00-24:00 nobody",
      "2027-01-09: 00:00-24:00 nobody",
      "2027-01-10: 00:00-12:30 dave",
    ]);
  });

  it("uses the days of the timezone", () => {
    expect(rows([slot("ada", "2027-01-08T20:00", "2027-01-09T01:00")], "America/New_York")).toEqual([
      "2027-01-08: 15:00-20:00 ada",
    ]);
    expect(rows([slot("ada", "2027-01-08T20:00", "2027-01-09T01:00")], "Asia/Tokyo")).toEqual([
      "2027-01-09: 05:00-10:00 ada",
    ]);
  });

  it("hides a handoff to the same person, and shows an override", () => {
    expect(
      rows([
        slot("ada", "2027-01-08T00:00", "2027-01-08T09:00"),
        slot("ada", "2027-01-08T09:00", "2027-01-08T12:00"),
        slot("ada", "2027-01-08T12:00", "2027-01-08T13:00", { overrideUid: "o1" }),
      ]),
    ).toEqual(["2027-01-08: 00:00-12:00 ada, 12:00-13:00 ada"]);
  });

  it("keeps one row per day on the days the clocks change", () => {
    const paris = (from: string, to: string) =>
      rows([slot("ada", from, "2027-10-31T00:30"), slot("dave", "2027-10-31T00:30", to)], "Europe/Paris");
    // 02:00 to 03:00 happens twice: it is shown once.
    expect(paris("2027-10-30T22:00", "2027-10-31T01:15")).toEqual(["2027-10-31: 00:00-02:30 ada"]);
    expect(rows([slot("ada", "2027-03-27T23:00", "2027-03-28T22:00")], "Europe/Paris")).toEqual([
      "2027-03-28: 00:00-24:00 ada",
    ]);
  });

  it("gives a row to a day without any slot, and skips what it cannot read", () => {
    expect(
      rows([
        slot("ada", "2027-01-08T09:00", "2027-01-08T10:00"),
        { userUid: "ada", from: "never", to: "never" },
        slot("dave", "2027-01-10T09:00", "2027-01-10T10:00"),
      ]),
    ).toEqual(["2027-01-08: 09:00-10:00 ada", "2027-01-09: ", "2027-01-10: 09:00-10:00 dave"]);
  });
});

describe("summaries of a preview", () => {
  const slots = [
    slot("ada", "2027-01-08T09:00", "2027-01-08T12:00"),
    slot("ada", "2027-01-08T12:00", "2027-01-08T18:00"),
    slot(null, "2027-01-08T18:00", "2027-01-11T09:00"),
    slot("dave", "2027-01-11T09:00", "2027-01-11T18:00"),
  ];

  it("lists people once and counts the hours without anybody", () => {
    expect(calendarPeople(slots)).toEqual(["ada", "dave"]);
    expect(hoursWithoutAnybody(slots)).toBe(63);
    expect(hoursWithoutAnybody([])).toBe(0);
  });

  it("says until when and who follows", () => {
    expect(currentShift(slots)).toEqual({
      userUid: "ada",
      until: "2027-01-08T18:00:00Z",
      nextUserUid: null,
    });
    expect(currentShift(slots.slice(2))?.nextUserUid).toBe("dave");
    expect(currentShift(slots.slice(3))?.nextUserUid).toBeUndefined();
    expect(currentShift([])).toBeNull();
  });
});

describe("chains of schedules", () => {
  const hours = [{ days: [0], from: "09:00", to: "18:00" }];
  const schedule = (uid: string, next: string | null, activeHours: typeof hours | null = hours) =>
    ({ uid, name: uid, activeHours, offHoursScheduleUid: next }) as OnCallSchedule;
  const office = schedule("office", "nights");
  const nights = schedule("nights", "weekends");
  const weekends = schedule("weekends", null, null);
  const other = schedule("other", "deleted");
  const all = [office, nights, weekends, other];
  const uids = (list: OnCallSchedule[]) => list.map((s) => s.uid);

  it("follows the schedules that take over", () => {
    expect(uids(scheduleChain(office, all))).toEqual(["office", "nights", "weekends"]);
    expect(uids(scheduleChain(other, all))).toEqual(["other"]);
    const loop = [schedule("a", "b"), schedule("b", "a")];
    expect(uids(scheduleChain(loop[0], loop))).toEqual(["a", "b"]);
  });

  it("does not offer a schedule that would loop, nor itself", () => {
    expect(uids(offHoursCandidates(all, "nights"))).toEqual(["other", "weekends"]);
    expect(uids(offHoursCandidates(all, undefined))).toEqual(["nights", "office", "other", "weekends"]);
  });
});

describe("wording", () => {
  it("names days, hours and instants", () => {
    expect(weekdayName(0, "en")).toBe("Mon");
    expect(weekdayName(6, "fr", "long")).toBe("dimanche");
    expect(nextDate("2027-12-31")).toBe("2028-01-01");
    expect(formatHoursRange({ days: [4, 0], from: "09:00", to: "18:00" }, "en")).toBe(
      "Mon, Fri 09:00 - 18:00",
    );

    const now = Date.parse("2027-01-08T20:00:00Z");
    const soon = formatWhen("2027-01-11T08:00:00Z", "Europe/Paris", "fr", now);
    expect(soon).toMatch(/^lundi/);
    expect(soon).toContain("09:00");
    expect(formatWhen("2027-01-25T08:00:00Z", "Europe/Paris", "fr", now)).toContain("25 janvier");
  });

  it("prefers what the server says", () => {
    expect(apiErrorText(new ApiError("Conflict", "CONFLICT", "used by Bureau"), "x")).toBe("used by Bureau");
    expect(apiErrorText(new ApiError("Conflict", "CONFLICT"), "x")).toBe("Conflict");
    expect(apiErrorText(new Error("boom"), "x")).toBe("boom");
    expect(apiErrorText("?", "x")).toBe("x");
  });
});
