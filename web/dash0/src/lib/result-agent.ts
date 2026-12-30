import type { OrgResult, RegionDefinition } from "@/api/hooks";

/**
 * Whether the Recent Results table names the agent that ran the rows of a
 * region (spec 2026-12-30-05): the location has several active agents, or the
 * rows on screen come from several agents of it (one was replaced or revoked).
 * A cloud region has no agent, so it is always false.
 */
export function showResultAgent(
  region: string | undefined,
  regions: RegionDefinition[] | undefined,
  rows: OrgResult[] | undefined,
): boolean {
  if (!region?.startsWith("@")) return false;

  const active = regions?.find((r) => r.slug === region)?.agents?.length ?? 0;
  if (active > 1) return true;

  const seen = new Set<string>();
  for (const row of rows ?? []) {
    if (row.region === region && row.agent) seen.add(row.agent.uid);
  }
  return seen.size > 1;
}

/** The name of the agent the table is filtered on, from whatever knows it. */
export function resultAgentName(
  uid: string,
  regions: RegionDefinition[] | undefined,
  rows: OrgResult[] | undefined,
): string {
  return (
    rows?.find((row) => row.agent?.uid === uid)?.agent?.name ??
    regions?.flatMap((r) => r.agents ?? []).find((a) => a.uid === uid)?.name ??
    uid.slice(0, 8)
  );
}
