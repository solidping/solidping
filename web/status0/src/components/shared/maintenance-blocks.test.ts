import { describe, expect, it } from "bun:test";
import { formatEnd, formatRange } from "../../lib/maintenance-format";
import enStatus from "../../locales/en/status.json";
import frStatus from "../../locales/fr/status.json";
import deStatus from "../../locales/de/status.json";
import esStatus from "../../locales/es/status.json";
import zhStatus from "../../locales/zh/status.json";
import ruStatus from "../../locales/ru/status.json";
import plStatus from "../../locales/pl/status.json";
import jaStatus from "../../locales/ja/status.json";
import koStatus from "../../locales/ko/status.json";
import itStatus from "../../locales/it/status.json";
import ukStatus from "../../locales/uk/status.json";
import nlStatus from "../../locales/nl/status.json";
import ptBRStatus from "../../locales/pt-BR/status.json";
import ptPTStatus from "../../locales/pt-PT/status.json";

// Issue #1877: a one-time window may be open-ended — the API serializes
// `endsAt` as null. The blocks must never print "Invalid Date" and the
// ongoing block must swap in the "until further notice" copy.

const START = "2026-03-05T09:00:00Z";
const END = "2026-03-05T11:00:00Z";

describe("formatRange", () => {
  it("formats a normal start-end range in both instants", () => {
    const range = formatRange(START, END, "en");
    expect(range).toContain("2026");
    expect(range).toContain("-");
  });

  it("shows only the start for an open-ended (null) end", () => {
    const range = formatRange(START, null, "en");
    expect(range).not.toContain("-");
    expect(range).toContain("2026");
  });

  it("treats a missing (undefined) end as open-ended", () => {
    const range = formatRange(START, undefined, "en");
    expect(range).not.toContain("-");
  });

  it("falls back to the raw strings for unparseable input", () => {
    expect(formatRange("not-a-date", "also-bad", "en")).toBe(
      "not-a-date - also-bad",
    );
  });

  it("honours the display language", () => {
    expect(formatRange(START, END, "de")).toContain("März");
  });
});

describe("formatEnd", () => {
  it("formats a real end instant", () => {
    expect(formatEnd(END, "en")).toContain("2026");
  });

  it("returns an empty string for a null end (open-ended)", () => {
    expect(formatEnd(null, "en")).toBe("");
  });

  it("returns an empty string for a missing end", () => {
    expect(formatEnd(undefined, "en")).toBe("");
  });

  it("echoes the raw string when unparseable", () => {
    expect(formatEnd("garbage", "en")).toBe("garbage");
  });
});

describe("maintenanceUntilFurtherNotice locale parity", () => {
  const CATALOGS: Record<string, string> = {
    fr: frStatus.maintenanceUntilFurtherNotice,
    de: deStatus.maintenanceUntilFurtherNotice,
    es: esStatus.maintenanceUntilFurtherNotice,
    zh: zhStatus.maintenanceUntilFurtherNotice,
    ru: ruStatus.maintenanceUntilFurtherNotice,
    pl: plStatus.maintenanceUntilFurtherNotice,
    ja: jaStatus.maintenanceUntilFurtherNotice,
    ko: koStatus.maintenanceUntilFurtherNotice,
    it: itStatus.maintenanceUntilFurtherNotice,
    uk: ukStatus.maintenanceUntilFurtherNotice,
    nl: nlStatus.maintenanceUntilFurtherNotice,
    "pt-BR": ptBRStatus.maintenanceUntilFurtherNotice,
    "pt-PT": ptPTStatus.maintenanceUntilFurtherNotice,
  };

  const en = enStatus.maintenanceUntilFurtherNotice;

  it("exists in every non-English catalog and is not an English copy", () => {
    expect(Object.keys(CATALOGS).length).toBe(13);
    for (const [locale, value] of Object.entries(CATALOGS)) {
      expect(value, `${locale} must translate the key`).toBeTruthy();
      expect(value, `${locale} must not copy English`).not.toBe(en);
    }
  });
});
