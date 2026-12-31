import { describe, expect, it } from "vitest";
import type { CheckGroup, EscalationPolicy } from "@/api/hooks";
import { resolveInheritedEscalation } from "./inherited-escalation";

function policy(uid: string, isDefault = false): EscalationPolicy {
  return { uid, name: uid, repeatMax: 0, isDefault };
}

function group(uid: string, parentUid?: string, escalationPolicyUid?: string): CheckGroup {
  return {
    uid,
    name: uid,
    slug: uid,
    sortOrder: 0,
    checkCount: 0,
    parentUid,
    escalationPolicyUid,
    createdAt: "",
    updatedAt: "",
  };
}

const POLICIES = [policy("def", true), policy("direct"), policy("parent"), policy("grand")];

function chain(direct?: string, parent?: string, grand?: string): CheckGroup[] {
  return [group("g", "p", direct), group("p", "gp", parent), group("gp", undefined, grand)];
}

function resolvedUid(groups: CheckGroup[], start = "g", policies = POLICIES) {
  const result = resolveInheritedEscalation(policies, groups, start);
  return result.kind === "policy" ? result.policy.uid : result.kind;
}

describe("resolveInheritedEscalation", () => {
  it("takes the policy of the direct group, the parent or the grandparent", () => {
    expect(resolvedUid(chain("direct"))).toBe("direct");
    expect(resolvedUid(chain(undefined, "parent"))).toBe("parent");
    expect(resolvedUid(chain(undefined, undefined, "grand"))).toBe("grand");
  });

  it("prefers the nearest group over a farther one and over the default", () => {
    expect(resolvedUid(chain("direct", "parent", "grand"))).toBe("direct");
    expect(resolvedUid(chain(undefined, "parent", "grand"))).toBe("parent");
  });

  it("stops after three levels", () => {
    const groups = [
      group("g", "p"),
      group("p", "gp"),
      group("gp", "ggp"),
      group("ggp", undefined, "grand"),
    ];
    expect(resolvedUid(groups)).toBe("def");
  });

  it("falls through a group naming a deleted policy", () => {
    expect(resolvedUid(chain("gone", "parent"))).toBe("parent");
    expect(resolvedUid(chain("gone"))).toBe("def");
  });

  it("uses the default without a group, or for a group missing from the list", () => {
    expect(resolveInheritedEscalation(POLICIES, undefined, "")).toMatchObject({ kind: "policy" });
    expect(resolvedUid(chain("direct"), "unlisted")).toBe("def");
  });

  it("gives none when no level names a policy", () => {
    expect(resolvedUid(chain(), "g", [policy("direct")])).toBe("none");
    expect(resolveInheritedEscalation([], [], undefined)).toEqual({ kind: "none" });
  });

  it("is unknown while the policies or the needed groups are not loaded", () => {
    expect(resolveInheritedEscalation(undefined, chain(), "g")).toEqual({ kind: "unknown" });
    expect(resolveInheritedEscalation(undefined, undefined, undefined)).toEqual({ kind: "unknown" });
    expect(resolveInheritedEscalation(POLICIES, undefined, "g")).toEqual({ kind: "unknown" });
  });
});
