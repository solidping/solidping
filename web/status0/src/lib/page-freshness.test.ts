import { describe, expect, test } from "bun:test";
import {
  formatCountdown,
  formatUpdatedAt,
  pageFreshness,
} from "./page-freshness";

const T = Date.UTC(2026, 0, 5, 9, 41, 7);

describe("pageFreshness", () => {
  const ok = { updatedAt: T, failedAt: 0, paused: false, interval: 30_000 };

  test("a successful read plans the next one an interval later", () => {
    expect(pageFreshness(ok)).toEqual({
      updatedAt: T,
      refreshFailed: false,
      nextRefreshAt: T + 30_000,
    });
  });

  test("a failed read keeps the last good time and counts from the failure", () => {
    expect(pageFreshness({ ...ok, failedAt: T + 31_000 })).toEqual({
      updatedAt: T,
      refreshFailed: true,
      nextRefreshAt: T + 61_000,
    });
  });

  test("a failure older than the last answer is forgotten", () => {
    expect(pageFreshness({ ...ok, failedAt: T - 1 }).refreshFailed).toBe(false);
  });

  test("offline, the page is not fresh and has no planned refresh", () => {
    expect(pageFreshness({ ...ok, paused: true })).toEqual({
      updatedAt: T,
      refreshFailed: true,
      nextRefreshAt: undefined,
    });
  });

  test("automatic refresh off: no next refresh", () => {
    expect(
      pageFreshness({ ...ok, interval: false }).nextRefreshAt,
    ).toBeUndefined();
  });

  test("before the first answer there is nothing to say", () => {
    expect(pageFreshness({ ...ok, updatedAt: 0, failedAt: T })).toEqual({
      updatedAt: 0,
      refreshFailed: false,
      nextRefreshAt: undefined,
    });
  });
});

describe("formatCountdown", () => {
  test("minutes and seconds", () => {
    expect(formatCountdown(24_900)).toBe("0:24");
    expect(formatCountdown(299_000)).toBe("4:59");
    expect(formatCountdown(5_000)).toBe("0:05");
  });

  test("never negative", () => {
    expect(formatCountdown(-3_000)).toBe("0:00");
  });
});

describe("formatUpdatedAt", () => {
  test("time only today, date added on another day", () => {
    const at = new Date(2026, 0, 5, 9, 41, 7).getTime();
    const today = formatUpdatedAt(at, at + 60_000, "fr");
    expect(today).toBe("09:41:07");

    const later = formatUpdatedAt(at, at + 24 * 3_600_000, "fr");
    expect(later).toContain("2026");
    expect(later).toContain("09:41:07");
  });
});
