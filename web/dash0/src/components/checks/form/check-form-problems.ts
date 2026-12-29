/** The groups of sections of the check form, as the section bar links to them. */
export type CheckFormGroup = "basics" | "scheduling" | "notifications" | "incidents" | "advanced-settings";

export interface CheckFormProblem {
  /** Field name, lower case and without separators. */
  field: string;
  /** Collapsible section to open, null when the field is always in sight. */
  section: string | null;
  group: CheckFormGroup;
}

const AUTH_FIELDS = ["username", "password", "basicauth", "secretheaders", "secretmetadata"];
const SCHEDULING_FIELDS = ["period", "regions", "regioncount", "regionspread", "placement", "agentuid"];
const ADVANCED_FIELDS = [
  "timeout",
  "tunnelcheckuid",
  "ipversion",
  "expectedfinalurl",
  "unixsocket",
  "maxage",
  "maxpages",
  "maxrunduration",
  "metadata",
];

/** Where a field of the check form lives. Everything the lists do not name is
 * one of the type's own fields, next to the target. */
function locate(field: string, hasAuthSection: boolean): Omit<CheckFormProblem, "field"> {
  if (field === "slug") return { section: "organization", group: "basics" };
  if (field === "failquorum") return { section: "incident-tracking", group: "incidents" };
  if (SCHEDULING_FIELDS.includes(field)) return { section: null, group: "scheduling" };
  if (field === "resultscript") return { section: "result-script", group: "advanced-settings" };
  if (ADVANCED_FIELDS.includes(field)) return { section: "advanced", group: "advanced-settings" };
  if (hasAuthSection && AUTH_FIELDS.includes(field)) return { section: "authentication", group: "basics" };
  return { section: null, group: "basics" };
}

/** One entry per field to fix, whoever reported it (the server, the type
 * module, the form itself) and however it spells the name. */
export function checkFormProblems(names: readonly string[], hasAuthSection: boolean): CheckFormProblem[] {
  const fields = new Set(names.map((name) => name.toLowerCase().replace(/[^a-z0-9]/g, "")));
  return [...fields].map((field) => ({ field, ...locate(field, hasAuthSection) }));
}

/** Empty (the default applies) or a whole number of seconds from 1 to 30. */
export function isValidTimeout(value: string): boolean {
  if (value === "") return true;
  const seconds = parseInt(value, 10);
  return seconds >= 1 && seconds <= 30;
}
