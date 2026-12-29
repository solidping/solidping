import type { FieldError } from "@/hooks/use-check-validation";

// The one agent a check of a private location runs on (spec 2026-12-28-01).

/** The private location a check may choose an agent of: its only region.
 * Null with several regions, a cloud one or automatic placement. */
export function agentLocation(
  placement: string | undefined,
  regions: readonly string[],
): string | null {
  return placement !== "auto" && regions.length === 1 && regions[0].startsWith("@") ? regions[0] : null;
}

/** The chosen agent does not run the check type. */
export const AGENT_CANNOT_RUN_TYPE = "AGENT_CANNOT_RUN_TYPE";

/** The advisory codes of the server on `agentUid`, and the catalog text of
 * each under `checks:agentChoice.warnings`. */
const AGENT_WARNINGS: Record<string, string> = {
  AGENT_CHOICE_SUGGESTED: "suggested",
  [AGENT_CANNOT_RUN_TYPE]: "cannotRun",
  AGENT_NO_ICMP: "noIcmp",
  AGENT_CANNOT_READ_SECRETS: "secrets",
  AGENT_NOT_MONITORED: "notMonitored",
};

/** The catalog key of an agent finding, or undefined for one this build does
 * not know: its English message is shown then. */
export function agentWarningKey(code: string | undefined): string | undefined {
  return code ? AGENT_WARNINGS[code] : undefined;
}

export function isAgentFinding(finding: { name: string }): boolean {
  return finding.name === "agentUid";
}

/** What the form sends: nothing when the choice did not change, null for any
 * agent. */
export function agentPayload(
  stored: string | undefined,
  chosen: string,
): { agentUid?: string | null } {
  return (stored ?? "") === chosen ? {} : { agentUid: chosen || null };
}

export type AgentFinding = Pick<FieldError, "name" | "message" | "code">;
