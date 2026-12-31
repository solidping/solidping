import type { CheckGroup, EscalationPolicy } from "@/api/hooks";
import { groupAncestors, MAX_CHECK_GROUP_DEPTH } from "@/lib/check-group-tree";

/** What inheriting currently gives: a policy, nothing, or not known yet. */
export type InheritedEscalation =
  | { kind: "policy"; policy: EscalationPolicy }
  | { kind: "none" }
  | { kind: "unknown" };

/**
 * Mirrors escalationcoverage.ResolvePolicy on the server, without the check's
 * own policy: the nearest group's policy (walking at most
 * MAX_CHECK_GROUP_DEPTH levels), then the organization default, then none. A
 * uid that is not in the policies list names a deleted policy and is skipped.
 *
 * Unknown while the policies, or the groups when there is a starting group, are
 * not loaded (or failed to load).
 */
export function resolveInheritedEscalation(
  policies: readonly EscalationPolicy[] | undefined,
  groups: readonly CheckGroup[] | undefined,
  startGroupUid: string | undefined,
): InheritedEscalation {
  if (!policies || (startGroupUid && !groups)) return { kind: "unknown" };

  const start = groups?.find((g) => g.uid === startGroupUid);
  const chain = start
    ? [start, ...groupAncestors(groups ?? [], start.uid)].slice(0, MAX_CHECK_GROUP_DEPTH)
    : [];
  for (const group of chain) {
    const policy = policies.find((p) => p.uid === group.escalationPolicyUid);
    if (policy) return { kind: "policy", policy };
  }

  const fallback = policies.find((p) => p.isDefault);
  return fallback ? { kind: "policy", policy: fallback } : { kind: "none" };
}
