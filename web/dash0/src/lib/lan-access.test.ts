import { describe, expect, it } from "vitest";

import type { AgentInfo } from "@/api/hooks";
import {
  hasLanMismatch, hasReportedLanAccess, lanMismatch, lanSettingOf, locationLanSetting, needsLanSetting, normalizeLanSetting, refusesPublic,
} from "./lan-access";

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

describe("lanMismatch", () => {
  const named = (name: string, access: Access, over: Partial<AgentInfo> = {}) =>
    agent(access, { uid: name, name, version: "0.80.0", ...over });
  const change = (...agents: AgentInfo[]) => {
    const mismatch = lanMismatch(agents);
    return mismatch && { setting: mismatch.setting, names: mismatch.agents.map((a) => a.name) };
  };

  it("names the agents that reach less, whichever came first", () => {
    const wide = named("wide", mode("all"));
    const narrow = named("narrow", list("public"));
    expect(change(wide, narrow)).toEqual({ setting: "all", names: ["narrow"] });
    expect(change(narrow, wide)).toEqual({ setting: "all", names: ["narrow"] });
  });

  it("says nothing for one agent, or the same access in another order", () => {
    expect(change()).toBeUndefined();
    expect(change(named("alone", list("public")))).toBeUndefined();
    expect(
      change(named("a", list("public", "10.0.0.0/8")), named("b", list("10.0.0.0/8", "public"))),
    ).toBeUndefined();
  });

  it("joins what three agents reach", () => {
    expect(
      change(
        named("a", list("public")),
        named("b", list("public", "10.0.0.0/8")),
        named("c", list("192.168.1.0/24", "public", "10.0.0.0/8")),
      ),
    ).toEqual({ setting: "public,10.0.0.0/8,192.168.1.0/24", names: ["a", "b"] });
  });

  it("leaves out a revoked agent and an ESP32 board", () => {
    const wide = named("wide", mode("all"));
    expect(change(wide, named("gone", list("public"), { status: "revoked" }))).toBeUndefined();
    expect(change(named("lan", list("private")), named("board", null, board))).toBeUndefined();
  });

  it("reads an older agent as one that reaches everything", () => {
    const older = named("older", null);
    expect(change(older, named("wide", mode("all")))).toBeUndefined();
    expect(change(older, named("narrow", list("public")))).toEqual({ setting: "all", names: ["narrow"] });
  });

  it("waits for the report of an agent that just enrolled", () => {
    const enrolled = named("new", null, { version: null });
    expect(hasReportedLanAccess(enrolled)).toBe(false);
    expect(hasReportedLanAccess(named("older", null))).toBe(true);
    expect(change(named("lan", list("public")), enrolled)).toBeUndefined();
  });

  it("builds the value from the online agents, or from all of them when none is", () => {
    const off = { online: false };
    expect(change(named("lan", list("private")), named("away", mode("all"), off))).toEqual({
      setting: "private", names: ["away"],
    });
    expect(change(named("lan", list("private"), off), named("away", mode("all"), off))).toEqual({
      setting: "all", names: ["lan"],
    });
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
