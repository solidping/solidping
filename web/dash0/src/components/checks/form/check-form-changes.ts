import type { TFunction } from "i18next";
import { configKeyLabel, withoutHint } from "@/lib/check-config-labels";
import { formatDuration } from "@/lib/period-estimate";
import { diffFields, type FieldState, type FormChange } from "@/lib/form-changes";
import { snapshotsEqual } from "@/lib/form-snapshot";
import { REMINDER_INHERIT, reminderDurationLabel } from "@/lib/reminder-interval";
import type { FailQuorumMode } from "@/lib/fail-quorum";
import type { DiscoveryFormSettings } from "@/lib/discovery-from-checks";
import { moduleFor } from "@/components/checks/form/types";
import type { CheckType } from "@/components/checks/form/types/common";

/** Every persisted field of the check form, as the unsaved-changes guard
 * compares it. */
export interface CheckFormSnapshot {
  type: CheckType;
  enabled: boolean;
  name: string;
  slug: string;
  description: string;
  checkGroupUid: string;
  escalationPolicyUid: string;
  periodSeconds: number;
  /** When a heartbeat is expected, null for another type. The cron is "" at a
   * regular interval. */
  heartbeat: { cron: string; graceSeconds: number | null; maxRunSeconds: number | null } | null;
  /** The type module's state, not the submitted config. */
  config: unknown;
  timeoutSeconds: string;
  tunnelCheckUid: string;
  discovery: DiscoveryFormSettings;
  ipVersion: string;
  resultScript: string;
  regions: { placement: string; regionCount: number | undefined; selected: string[] };
  /** The one agent the check runs on, "" for any (spec 2026-12-28-01). */
  agentUid: string;
  regionSpread: { value: string; unit: string };
  tracerouteOnFailure: string;
  reminderInterval: string;
  failQuorum: { mode: FailQuorumMode; count: string };
  flapping: {
    reopenCooldownMultiplier: string;
    flappingWindowSeconds: string;
    flapBackoffFactor: string;
    maxRecoveryMultiplier: string;
  };
  incident: { quietIncidents: boolean; confirmationPeriodSeconds: string; recoveryPeriodSeconds: string };
  degraded: {
    degradedEnabled: boolean;
    degradedFailures: string;
    degradedFailuresWindow: string;
    degradedSlow: string;
    degradedSlowWindow: string;
    slowMode: string;
    slowThresholdMs: string;
  };
  inverted: boolean;
  labels: Record<string, string>;
  connections: string[];
  dependencies: { uid: string; kind: string; description: string }[];
}

/** What turns the snapshot's identifiers into names. */
export interface CheckFormNames {
  secretFields: readonly string[];
  group: (uid: string) => string;
  policy: (uid: string) => string;
  region: (slug: string) => string;
  agent: (uid: string) => string;
  connection: (uid: string) => string;
  check: (uid: string) => string;
}

// A net under the server's own list of secret keys: their values never show.
const SECRET_KEY = /password|basic_?auth|passphrase|secret|token|credential|api_?key|private_?key|community/i;

const isScalar = (value: unknown): value is string | number =>
  typeof value === "string" || typeof value === "number";

/** A config value on one line, or null when it has no readable short form. */
function valueText(value: unknown, onOff: (on: boolean) => string): string | null {
  if (value === undefined || value === null) return "";
  if (typeof value === "boolean") return onOff(value);
  if (isScalar(value)) return String(value);
  if (Array.isArray(value)) return value.every(isScalar) ? value.join(", ") : null;
  if (typeof value === "object") {
    const entries = Object.entries(value);
    return entries.every(([, v]) => isScalar(v)) ? entries.map(([k, v]) => `${k}: ${v}`).join(", ") : null;
  }
  return null;
}

/** Both sides of the type-specific config, key by key. */
function configChanges(
  before: CheckFormSnapshot,
  after: CheckFormSnapshot,
  secretFields: readonly string[],
  t: TFunction,
): FormChange[] {
  if (snapshotsEqual(before.config, after.config)) return [];
  const type = after.type;
  const from = moduleFor(before.type).toConfig(before.config).config;
  const to = moduleFor(type).toConfig(after.config).config;
  const onOff = (on: boolean) => t(on ? "checks:form.invertedOn" : "checks:form.invertedOff");

  const fields = (config: Record<string, unknown>, other: Record<string, unknown>): FieldState[] =>
    Object.keys({ ...to, ...from }).map((key) => {
      const raw = config[key];
      const secret = secretFields.includes(key) || SECRET_KEY.test(key);
      // Only the value that is not the default is written, so the side of a
      // switch that lacks the key is the opposite of the other one.
      const shown = raw === undefined && typeof other[key] === "boolean" ? !other[key] : raw;
      return {
        key: `config.${key}`,
        label: configKeyLabel(type, key, t),
        raw,
        text: secret ? null : valueText(shown, onOff),
      };
    });

  const changes = diffFields(fields(from, to), fields(to, from));
  // The form holds more than it writes: a half-typed value is still an edit.
  return changes.length > 0
    ? changes
    : [{ key: "config", label: t("checks:form.identityTitle"), before: null, after: null }];
}

function describe(s: CheckFormSnapshot, names: CheckFormNames, t: TFunction): FieldState[] {
  const label = (key: string) => withoutHint(t(`checks:${key}`));
  const onOff = (on: boolean) => t(on ? "checks:form.invertedOn" : "checks:form.invertedOff");
  const seconds = (value: string) => (value.trim() === "" ? "" : `${value.trim()} s`);
  const text = (key: string, name: string, value: string): FieldState => ({
    key,
    label: name,
    raw: value,
    text: value.trim(),
  });

  const slowModes: Record<string, string> = {
    auto: "form.degraded.slowModeAuto",
    fixed: "form.degraded.slowModeFixed",
    off: "form.degraded.slowModeOff",
  };
  const ipVersions: Record<string, string> = {
    "": "ipVersion.auto",
    auto: "ipVersion.auto",
    ipv4: "ipVersion.ipv4Only",
    ipv6: "ipVersion.ipv6Only",
  };
  const traceroutes: Record<string, string> = {
    on: "form.tracerouteOn",
    off: "form.tracerouteOff",
  };
  const quorums: Record<string, string> = {
    all: "form.failQuorumAll",
    majority: "form.failQuorumMajority",
    default: "form.failQuorumDefault",
  };

  const spreadUnits: Record<string, string> = {
    seconds: "form.unitSeconds",
    minutes: "form.unitMinutes",
    hours: "form.unitHours",
  };

  const { regions, flapping, incident, degraded, heartbeat } = s;
  const duration = (value: number | null | undefined) =>
    value === null || value === undefined ? "" : formatDuration(value);

  return [
    { key: "type", label: t("checks:form.type"), raw: s.type, text: s.type },
    { key: "enabled", label: t("checks:form.enabled"), raw: s.enabled, text: onOff(s.enabled) },
    text("name", t("checks:form.name"), s.name),
    text("description", t("common:description"), s.description),
    text("slug", t("checks:form.slug"), s.slug),
    { key: "group", label: t("checks:form.group"), raw: s.checkGroupUid, text: names.group(s.checkGroupUid) },
    { key: "labels", label: t("checks:form.labels"), raw: s.labels, text: valueText(s.labels, onOff) },
    { key: "period", label: t("checks:form.checkInterval"), raw: s.periodSeconds, text: formatDuration(s.periodSeconds) },
    text("schedule", t("checks:form.heartbeat.cron"), heartbeat?.cron ?? ""),
    text("grace", t("checks:form.heartbeat.grace"), duration(heartbeat?.graceSeconds)),
    text("maxRun", t("checks:form.heartbeat.maxRun"), duration(heartbeat?.maxRunSeconds)),
    {
      key: "regions",
      label: t("checks:form.regions"),
      raw: regions,
      text:
        regions.placement === "auto"
          ? t("checks:form.placement.autoSummary", { count: regions.regionCount ?? 2 })
          : regions.selected.map(names.region).join(", "),
    },
    {
      key: "agent",
      label: t("checks:agentChoice.label"),
      raw: s.agentUid,
      text: s.agentUid ? names.agent(s.agentUid) : t("checks:agentChoice.any"),
    },
    {
      key: "regionSpread",
      label: t("checks:form.regionSpread"),
      raw: s.regionSpread,
      text: s.regionSpread.value.trim() === "" ? "" : `${s.regionSpread.value} ${t(`checks:${spreadUnits[s.regionSpread.unit]}`).toLowerCase()}`,
    },
    { key: "discovery", label: t("discovery:form.toggle"), raw: s.discovery, text: onOff(s.discovery.enabled) },
    {
      key: "connections",
      label: t("checks:form.notifyVia"),
      raw: s.connections,
      text: s.connections.map(names.connection).join(", "),
    },
    {
      key: "escalation",
      label: t("checks:escalation.policy"),
      raw: s.escalationPolicyUid,
      text: s.escalationPolicyUid === "" ? "" : names.policy(s.escalationPolicyUid),
    },
    {
      key: "autoIncidents",
      label: t("checks:form.autoIncidents"),
      raw: incident.quietIncidents,
      text: onOff(!incident.quietIncidents),
    },
    text("confirmationPeriod", t("checks:form.confirmationPeriod"), seconds(incident.confirmationPeriodSeconds)),
    text("recoveryPeriod", t("checks:form.recoveryPeriod"), seconds(incident.recoveryPeriodSeconds)),
    {
      key: "failQuorum",
      label: t("checks:form.failQuorum"),
      raw: s.failQuorum,
      text: s.failQuorum.mode === "count" ? s.failQuorum.count : t(`checks:${quorums[s.failQuorum.mode]}`),
    },
    {
      key: "reminderInterval",
      label: t("checks:form.reminderInterval"),
      raw: s.reminderInterval,
      text:
        s.reminderInterval === REMINDER_INHERIT
          ? t("checks:form.reminderIntervalInherit")
          : (reminderDurationLabel(Number(s.reminderInterval)) ?? t("checks:form.reminderIntervalOff")),
    },
    { key: "degradedEnabled", label: t("checks:form.degraded.enabled"), raw: degraded.degradedEnabled, text: onOff(degraded.degradedEnabled) },
    text("degradedFailures", t("checks:form.degraded.failures"), degraded.degradedFailures),
    text("degradedFailuresWindow", t("checks:form.degraded.failuresWindow"), degraded.degradedFailuresWindow),
    { key: "slowMode", label: t("checks:form.degraded.slowMode"), raw: degraded.slowMode, text: t(`checks:${slowModes[degraded.slowMode]}`) },
    text("slowThresholdMs", t("checks:form.degraded.slowThreshold"), degraded.slowThresholdMs),
    text("degradedSlow", t("checks:form.degraded.slow"), degraded.degradedSlow),
    text("degradedSlowWindow", t("checks:form.degraded.slowWindow"), degraded.degradedSlowWindow),
    text("reopenCooldown", t("checks:form.reopenCooldown"), flapping.reopenCooldownMultiplier),
    text("flappingWindow", t("checks:form.flappingWindow"), flapping.flappingWindowSeconds),
    text("flapBackoffFactor", t("checks:form.flapBackoffFactor"), flapping.flapBackoffFactor),
    text("maxRecoveryMultiplier", t("checks:form.maxRecoveryMultiplier"), flapping.maxRecoveryMultiplier),
    {
      key: "dependencies",
      label: t("checks:form.dependencies"),
      raw: s.dependencies,
      text: s.dependencies.map((d) => `${names.check(d.uid)} (${t(d.kind === "hard" ? "dependencies:kindHard" : "dependencies:kindSoft").toLowerCase()})`).join(", "),
    },
    { key: "inverted", label: t("checks:form.inverted"), raw: s.inverted, text: onOff(s.inverted) },
    text("timeout", label("form.timeout"), seconds(s.timeoutSeconds)),
    { key: "tunnel", label: label("tunnel.label"), raw: s.tunnelCheckUid, text: s.tunnelCheckUid === "" ? "" : names.check(s.tunnelCheckUid) },
    { key: "ipVersion", label: label("ipVersion.label"), raw: s.ipVersion, text: t(`checks:${ipVersions[s.ipVersion] ?? "ipVersion.auto"}`) },
    text("resultScript", t("checks:resultScript.title"), s.resultScript),
    {
      key: "traceroute",
      label: t("checks:form.tracerouteOnFailure"),
      raw: s.tracerouteOnFailure,
      text: t(`checks:${traceroutes[s.tracerouteOnFailure] ?? "form.tracerouteInherit"}`),
    },
  ];
}

/** The unsaved changes of the check form, old value and new value, with the
 * type's own settings first. Secret values are never part of it. */
export function checkFormChanges(
  before: CheckFormSnapshot,
  after: CheckFormSnapshot,
  names: CheckFormNames,
  t: TFunction,
): FormChange[] {
  return [
    ...configChanges(before, after, names.secretFields, t),
    ...diffFields(describe(before, names, t), describe(after, names, t)),
  ];
}
