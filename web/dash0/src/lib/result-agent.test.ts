import { describe, expect, it } from "vitest";
import type { OrgResult, RegionDefinition } from "@/api/hooks";
import { resultAgentName, showResultAgent } from "./result-agent";

const location = (...uids: string[]): RegionDefinition[] => [
  {
    slug: "@home",
    name: "Home",
    emoji: "",
    agents: uids.map((uid) => ({ uid, name: `agent ${uid}`, online: true })),
  } as RegionDefinition,
];

const row = (uid: string, region = "@home"): OrgResult => ({
  region,
  agent: { uid, name: `agent ${uid}` },
});

describe("showResultAgent", () => {
  it("is hidden for a location with one agent", () => {
    expect(showResultAgent("@home", location("a"), [row("a"), row("a")])).toBe(false);
  });

  it("is shown for a location with two active agents", () => {
    expect(showResultAgent("@home", location("a", "b"), [row("a")])).toBe(true);
  });

  it("is shown when the rows come from an active and a revoked agent", () => {
    expect(showResultAgent("@home", location("a"), [row("a"), row("old")])).toBe(true);
  });

  it("does not count the agents of another location", () => {
    expect(showResultAgent("@home", location("a"), [row("a"), row("b", "@office")])).toBe(false);
  });

  it("is hidden for a cloud region and for a row without region", () => {
    expect(showResultAgent("eu", location("a", "b"), [row("a", "eu"), row("b", "eu")])).toBe(false);
    expect(showResultAgent(undefined, undefined, undefined)).toBe(false);
  });
});

describe("resultAgentName", () => {
  it("reads the rows, then the location, then the uid", () => {
    expect(resultAgentName("a", undefined, [row("a")])).toBe("agent a");
    expect(resultAgentName("b", location("b"), [])).toBe("agent b");
    expect(resultAgentName("0123456789", undefined, undefined)).toBe("01234567");
  });
});
