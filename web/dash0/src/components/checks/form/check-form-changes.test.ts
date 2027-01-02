import { describe, expect, it } from "vitest";
import i18n from "@/i18n";
import { discoverySettingsFrom } from "@/lib/discovery-from-checks";
import { moduleFor } from "./types";
import { checkFormChanges, type CheckFormNames, type CheckFormSnapshot } from "./check-form-changes";

const http = (config: Record<string, unknown>) => moduleFor("http").fromConfig(config);

const snapshot = (patch: Partial<CheckFormSnapshot> = {}): CheckFormSnapshot => ({
  type: "http",
  enabled: true,
  name: "API",
  slug: "api",
  description: "",
  checkGroupUid: "",
  escalationPolicyUid: "",
  periodSeconds: 60,
  heartbeat: null,
  config: http({ url: "https://acme.com" }),
  timeoutSeconds: "",
  tunnelCheckUid: "",
  discovery: discoverySettingsFrom(undefined),
  ipVersion: "auto",
  resultScript: "",
  regions: { placement: "pinned", regionCount: undefined, selected: ["eu1"] },
  agentUid: "",
  regionSpread: { value: "", unit: "seconds" },
  tracerouteOnFailure: "inherit",
  reminderInterval: "inherit",
  failQuorum: { mode: "default", count: "" },
  flapping: { reopenCooldownMultiplier: "", flappingWindowSeconds: "", flapBackoffFactor: "", maxRecoveryMultiplier: "" },
  incident: { quietIncidents: false, confirmationPeriodSeconds: "", recoveryPeriodSeconds: "" },
  degraded: {
    degradedEnabled: true,
    degradedFailures: "",
    degradedFailuresWindow: "",
    degradedSlow: "",
    degradedSlowWindow: "",
    slowMode: "auto",
    slowThresholdMs: "",
  },
  inverted: false,
  labels: {},
  connections: [],
  dependencies: [],
  ...patch,
});

const names: CheckFormNames = {
  secretFields: ["password", "secretHeaders"],
  group: (uid) => (uid ? `group ${uid}` : "No group"),
  policy: (uid) => `policy ${uid}`,
  region: (slug) => slug.toUpperCase(),
  agent: (uid) => `agent ${uid}`,
  connection: (uid) => `channel ${uid}`,
  check: (uid) => `check ${uid}`,
};

const changes = (patch: Partial<CheckFormSnapshot>, from: Partial<CheckFormSnapshot> = {}) =>
  checkFormChanges(snapshot(from), snapshot({ ...from, ...patch }), names, i18n.getFixedT("en"));

describe("checkFormChanges", () => {
  it("is empty without a change", () => {
    expect(changes({})).toEqual([]);
  });

  it("tells the old and the new value of a setting of the type", () => {
    expect(changes({ config: http({ url: "https://status.acme.com" }) })).toEqual([
      { key: "config.url", label: "URL", before: "https://acme.com", after: "https://status.acme.com" },
    ]);
  });

  it("never carries a secret", () => {
    const list = changes({
      config: { ...(http({ url: "https://acme.com" }) as object), username: "bob", password: "hunter2-secret", authDirty: true },
    });
    expect(list.map((c) => c.key)).toContain("config.password");
    expect(JSON.stringify(list)).not.toContain("hunter2");
  });

  // Shown to the person who edits, on purpose: what keeps the address (its local
  // part is a token) out of the session replay is the `ph-no-capture` of the
  // list, see form-section-bar.test.tsx.
  it("reports both values of a changed delivery address", () => {
    const smtp = (address: string) =>
      moduleFor("smtp").fromConfig({ host: "mail.acme.com", send_email: "true", mail_from: "probe@acme.com", delivery_to: address });
    const list = changes(
      { config: smtp("new-token@inbox.acme.com") },
      { type: "smtp", config: smtp("old-token@inbox.acme.com") },
    );
    expect(list).toEqual([
      expect.objectContaining({
        key: "config.delivery_to",
        before: "old-token@inbox.acme.com",
        after: "new-token@inbox.acme.com",
      }),
    ]);
  });

  it("still reports an edit that the config does not carry yet", () => {
    const config = { ...(http({ url: "https://acme.com" }) as object), draft: "x" };
    expect(changes({ config })).toEqual([{ key: "config", label: "Identity & target", before: null, after: null }]);
  });

  it("reports the automatic incidents as the switch reads, not as the stored flag", () => {
    const quiet = { quietIncidents: true, confirmationPeriodSeconds: "", recoveryPeriodSeconds: "" };
    expect(changes({ incident: quiet })).toEqual([
      { key: "autoIncidents", label: "Create incidents automatically", before: "On", after: "Off" },
    ]);
  });

  it("names what the form stores as identifiers", () => {
    const list = changes({
      checkGroupUid: "g1",
      connections: ["c1", "c2"],
      dependencies: [{ uid: "d1", kind: "hard", description: "" }],
      regions: { placement: "pinned", regionCount: undefined, selected: ["eu1", "us1"] },
      timeoutSeconds: "10",
    });
    expect(Object.fromEntries(list.map((c) => [c.label, [c.before, c.after]]))).toEqual({
      Group: ["No group", "group g1"],
      Regions: ["EU1", "EU1, US1"],
      "Notify via": ["", "channel c1, channel c2"],
      Dependencies: ["", "check d1 (hard)"],
      Timeout: ["", "10 s"],
    });
  });

  it("says that only the description of a dependency changed", () => {
    const list = changes(
      { dependencies: [{ uid: "d1", kind: "hard", description: "new" }] },
      { dependencies: [{ uid: "d1", kind: "hard", description: "" }] },
    );
    expect(list).toEqual([{ key: "dependencies", label: "Dependencies", before: null, after: null }]);
  });

  it("reads a switch as on or off, also when the default is not written", () => {
    const off = http({ url: "https://acme.com", followRedirects: false });
    expect(changes({ config: off })).toEqual([
      expect.objectContaining({ label: "Follow redirects", before: "On", after: "Off" }),
    ]);
  });
});

describe("the schedule of a heartbeat", () => {
  it("lists the cron, the grace time and the run limit", () => {
    const interval = { cron: "", graceSeconds: null, maxRunSeconds: null };
    const cron = { cron: "15 3 * * 1-5 (Europe/Paris)", graceSeconds: 1800, maxRunSeconds: 3600 };
    expect(
      changes({ heartbeat: cron }, { heartbeat: interval }).map(({ key, before, after }) => [key, before, after]),
    ).toEqual([
      ["schedule", "", "15 3 * * 1-5 (Europe/Paris)"],
      ["grace", "", "30 min"],
      ["maxRun", "", "1 h"],
    ]);
  });
});
