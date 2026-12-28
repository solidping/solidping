import { describe, expect, it } from "vitest";

import type { AgentInfo } from "@/api/hooks";
import { hasLanMismatch, lanSettingOf, locationLanSetting, needsLanSetting, normalizeLanSetting, refusesPublic } from "./lan-access";

type Access = AgentInfo["lanAccess"];

function agent(lanAccess: Access, over: Partial<AgentInfo> = {}): AgentInfo {
  return {
    uid: "a", name: "acme", region: "@dc1", fingerprint: "fp", status: "active", enrolledAt: "", online: true,
    lanAccess, ...over,
  };
}

const list = (...networks: string[]): Access => ({ mode: "list", networks });
const mode = (value: "all" | "default-all"): Access => ({ mode: value, networks: [] });
const board = { description: { software: "esp32-agent", checkTypes: [], capabilities: [] } };

describe("needsLanSetting", () => {
  it("concerns an agent nobody configured, or too old to say", () => {
    expect(needsLanSetting(agent(mode("default-all")))).toBe(true);
    expect(needsLanSetting(agent(null))).toBe(true);
    expect(needsLanSetting(agent(undefined))).toBe(true);
  });

  it("does not concern a configured or revoked agent, nor another program", () => {
    for (const access of [mode("all"), list("public"), list("10.0.0.0/8")]) {
      expect(needsLanSetting(agent(access))).toBe(false);
    }
    expect(needsLanSetting(agent(null, { status: "revoked" }))).toBe(false);
    expect(needsLanSetting(agent(null, board))).toBe(false);
  });
});

describe("the access of a location", () => {
  it("reads each agent as a value of the setting", () => {
    expect(lanSettingOf(agent(mode("default-all")))).toBe("all");
    expect(lanSettingOf(agent(null))).toBe("all");
    expect(lanSettingOf(agent(null, board))).toBeUndefined();
    expect(lanSettingOf(agent(list("192.168.1.0/24", "private", "10.0.0.0/8", "public")))).toBe(
      "public,private,10.0.0.0/8,192.168.1.0/24",
    );
  });

  it("proposes what its online agents reach", () => {
    const propose = (...agents: AgentInfo[]) => locationLanSetting(agents, "@dc1");
    expect(propose()).toBe("");
    expect(propose(agent(list("public")))).toBe("public");
    expect(propose(agent(mode("default-all")), agent(list("public")))).toBe("all");
    expect(propose(agent(list("192.168.1.0/24")), agent(list("10.0.0.0/8")), agent(list("public")))).toBe(
      "public,10.0.0.0/8,192.168.1.0/24",
    );
    expect(propose(agent(mode("all"), { region: "@dc2" }), agent(mode("all"), { online: false }))).toBe("");
  });

  it("differs only between active agents that reach other networks", () => {
    expect(hasLanMismatch([agent(mode("all")), agent(mode("default-all")), agent(null)])).toBe(false);
    expect(hasLanMismatch([agent(list("10.0.0.0/8", "fd00::/8")), agent(list("fd00::/8", "10.0.0.0/8"))])).toBe(false);
    expect(hasLanMismatch([agent(mode("all")), agent(list("public"))])).toBe(true);
    expect(hasLanMismatch([agent(mode("all")), agent(list("public"), { status: "revoked" })])).toBe(false);
  });
});

describe("normalizeLanSetting", () => {
  it.each([
    ["", "public"],
    ["  ", "public"],
    ["ALL", "all"],
    [" Private ", "private"],
    ["public, 192.168.1.0/24", "public,192.168.1.0/24"],
    ["192.168.1.0/24, 10.0.5.10/32,", "192.168.1.0/24,10.0.5.10/32"],
    ["fd00:1::/64,0.0.0.0/0", "fd00:1::/64,0.0.0.0/0"],
  ])("accepts %j", (input, expected) => {
    expect(normalizeLanSetting(input)).toBe(expected);
  });

  it.each([
    ",", "none", "all,10.0.0.0/8", "all,public",
    "192.168.1.5/24", "192.168.1.5", "10.0.0.0/33", "10.0.0/8", "300.0.0.0/8", "010.0.0.0/8",
    "::ffff:10.0.0.0/120", "fd00::/129", "fd0g::/8", "10.0.0.0/8/8", "$(id)", "10.0.0.0/8;id",
  ])("refuses %j", (input) => {
    expect(normalizeLanSetting(input)).toBeNull();
  });
});

describe("refusesPublic", () => {
  it("is true for a list without the internet", () => {
    for (const setting of ["private", "192.168.1.0/24"]) expect(refusesPublic(setting)).toBe(true);
    for (const setting of ["all", "public", "private,public"]) expect(refusesPublic(setting)).toBe(false);
  });
});
