import { describe, expect, it } from "vitest";

import i18n, { loadLanguage } from "@/i18n";
import {
  incidentKindOf,
  incidentKindTextClass,
  incidentLook,
  incidentLookOf,
  incidentRowClass,
  incidentStateLabel,
  isDegradedPrecursor,
} from "./incident-kind";

describe("incidentKindOf", () => {
  it("keeps the three known kinds", () => {
    expect(incidentKindOf("check")).toBe("check");
    expect(incidentKindOf("degraded")).toBe("degraded");
    expect(incidentKindOf("slo_burn")).toBe("slo_burn");
  });

  it("reads a missing or unknown kind as an outage", () => {
    expect(incidentKindOf(undefined)).toBe("check");
    expect(incidentKindOf(null)).toBe("check");
    expect(incidentKindOf("")).toBe("check");
    expect(incidentKindOf("maintenance")).toBe("check");
  });
});

describe("incidentLook", () => {
  it("is an alert when another tool opened the incident", () => {
    expect(incidentLook({ kind: "check", alertSource: { uid: "s", name: "acme" } })).toBe("alert");
    expect(incidentLook({ kind: "degraded" })).toBe("degraded");
    expect(incidentLook({})).toBe("check");
  });

  it("keeps the alert colours", () => {
    expect(incidentLookOf("alert")).toBe("alert");
    expect(incidentKindTextClass("alert")).toContain("primary");
    expect(incidentRowClass("active", "alert")).toContain("primary");
  });
});

describe("isDegradedPrecursor", () => {
  const outage = { checkUid: "check-1" };

  it("is true for a degraded incident of the same check", () => {
    expect(isDegradedPrecursor({ kind: "degraded", checkUid: "check-1" }, outage)).toBe(true);
  });

  it("is false for any other cause", () => {
    expect(isDegradedPrecursor(undefined, outage)).toBe(false);
    expect(isDegradedPrecursor({ kind: "check", checkUid: "check-1" }, outage)).toBe(false);
    expect(isDegradedPrecursor({ kind: "degraded", checkUid: "check-2" }, outage)).toBe(false);
    // A declared incident can have no check at all.
    expect(isDegradedPrecursor({ kind: "degraded" }, {})).toBe(false);
  });
});

describe("incidentKindTextClass", () => {
  it("gives each kind its own colour", () => {
    const classes = new Set(
      ["check", "degraded", "slo_burn"].map((k) => incidentKindTextClass(k)),
    );
    expect(classes.size).toBe(3);
    expect(incidentKindTextClass(undefined)).toBe(incidentKindTextClass("check"));
  });
});

describe("incidentRowClass", () => {
  it("tints an open row in its kind's colour", () => {
    expect(incidentRowClass("active", "check")).toContain("bg-red-500/5");
    expect(incidentRowClass("active", "degraded")).toContain("bg-amber-500/5");
    expect(incidentRowClass("active", "slo_burn")).toContain("bg-violet-500/5");

    const classes = new Set(
      ["check", "degraded", "slo_burn"].map((k) => incidentRowClass("active", k)),
    );
    expect(classes.size).toBe(3);
  });

  it("carries its own hover, so an open row never falls back to muted", () => {
    for (const kind of ["check", "degraded", "slo_burn"]) {
      const cls = incidentRowClass("active", kind);
      expect(cls).toContain("hover:");
      expect(cls).not.toContain("bg-muted");
      expect(cls).toContain("dark:");
    }
  });

  it("keeps a resolved row — or one with no state — on the card background", () => {
    expect(incidentRowClass("resolved", "check")).toBe("hover:bg-muted/40");
    expect(incidentRowClass(undefined, "check")).toBe("hover:bg-muted/40");
    expect(incidentRowClass(null, "degraded")).toBe("hover:bg-muted/40");
    expect(incidentRowClass("resolved", "degraded")).not.toMatch(
      /bg-(red|amber|violet)-/,
    );
  });

  it("reads a missing or unknown kind as an outage", () => {
    expect(incidentRowClass("active", undefined)).toBe(
      incidentRowClass("active", "check"),
    );
    expect(incidentRowClass("active", "maintenance")).toBe(
      incidentRowClass("active", "check"),
    );
  });
});

describe("incidentStateLabel", () => {
  // fclairamb/solidping-business#8: the check page showed the raw "resolved".
  it("translates the state", async () => {
    await loadLanguage("fr");
    const fr = i18n.getFixedT("fr");
    expect(incidentStateLabel(fr, "resolved")).toBe("Résolu");
    expect(incidentStateLabel(fr, "active")).toBe("Actif");
    expect(incidentStateLabel(i18n.getFixedT("en"), "resolved")).toBe("Resolved");
  });
});
