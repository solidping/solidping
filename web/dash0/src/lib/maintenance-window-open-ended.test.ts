import { describe, expect, it } from "vitest";

import type { MaintenanceWindow } from "@/api/hooks";
import { describeSchedule, nextOccurrences } from "@/lib/maintenance-window-schedule";
import {
  computeMaintenanceStatus,
  isActiveAt,
  maintenanceStatusBadgeVariant,
} from "@/lib/maintenance-window-status";
import { asTranslateFn } from "@/lib/i18n-types";

// Open-ended one-time windows (issue #1877): endAt is null. List filters /
// status must treat a null end as still running (active once started, upcoming
// before it — never past), and the summary must read "no end time".

function openWindow(
  startAt: string,
  overrides: Partial<MaintenanceWindow> = {},
): MaintenanceWindow {
  return {
    uid: "mw-1",
    title: "Database maintenance",
    startAt,
    endAt: null,
    recurrence: "none",
    createdAt: startAt,
    updatedAt: startAt,
    ...overrides,
  };
}

describe("isActiveAt — open-ended one-time", () => {
  it("is active from the start on (never expires)", () => {
    const w = openWindow("2026-03-01T09:00:00Z");
    expect(isActiveAt(w, new Date("2026-03-01T09:00:00Z"))).toBe(true);
    expect(isActiveAt(w, new Date("2026-04-01T00:00:00Z"))).toBe(true);
  });

  it("is not active before the start", () => {
    expect(
      isActiveAt(openWindow("2026-03-01T09:00:00Z"), new Date("2026-03-01T08:59:59Z")),
    ).toBe(false);
  });

  it("is never active for a malformed recurring null-end (degrades safely)", () => {
    expect(
      isActiveAt(
        openWindow("2026-03-01T09:00:00Z", { recurrence: "weekly" }),
        new Date("2026-03-03T09:00:00Z"),
      ),
    ).toBe(false);
  });
});

describe("computeMaintenanceStatus — open-ended one-time", () => {
  it("is active while running", () => {
    expect(
      computeMaintenanceStatus(openWindow("2026-03-01T09:00:00Z"), new Date("2026-03-01T10:00:00Z")),
    ).toBe("active");
  });

  it("is upcoming before the start", () => {
    expect(
      computeMaintenanceStatus(openWindow("2026-03-01T09:00:00Z"), new Date("2026-02-01T10:00:00Z")),
    ).toBe("upcoming");
  });

  it("never becomes past, however long it runs", () => {
    expect(
      computeMaintenanceStatus(openWindow("2026-03-01T09:00:00Z"), new Date("2027-03-01T09:00:00Z")),
    ).toBe("active");
  });

  it("maps the active badge variant for the list", () => {
    expect(maintenanceStatusBadgeVariant("active")).toBe("success");
  });
});

describe("nextOccurrences — open-ended one-time", () => {
  it("returns the single occurrence with a null end while upcoming", () => {
    const occ = nextOccurrences(
      openWindow("2026-03-01T09:00:00Z"),
      new Date("2026-02-01T00:00:00Z"),
      3,
    );
    expect(occ).toEqual([{ startAt: "2026-03-01T09:00:00Z", endAt: null }]);
  });

  it("returns the single live occurrence with a null end once started too (never past)", () => {
    const occ = nextOccurrences(
      openWindow("2026-03-01T09:00:00Z"),
      new Date("2026-03-01T09:00:00Z"),
      3,
    );
    expect(occ).toEqual([{ startAt: "2026-03-01T09:00:00Z", endAt: null }]);
  });
});

describe("describeSchedule — open-ended one-time", () => {
  const t = asTranslateFn((key: string) => {
    const en: Record<string, string> = {
      "summary.onceOpen": "One-time: {{start}} – no end time",
    };
    return en[key] ?? key;
  });

  it("reads 'no end time' instead of an end clock", () => {
    const text = describeSchedule(openWindow("2026-03-01T09:00:00Z"), t);
    expect(text).toContain("no end time");
    expect(text).not.toMatch(/–\s*$|–\s*Invalid/);
  });
});
