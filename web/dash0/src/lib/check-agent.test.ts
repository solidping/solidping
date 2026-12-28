import { describe, expect, it } from "vitest";
import { agentLocation, agentPayload, agentWarningKey, isAgentFinding } from "./check-agent";

describe("agentLocation", () => {
  it("is the check's only region when it is a private location", () => {
    expect(agentLocation("pinned", ["@office"])).toBe("@office");
    expect(agentLocation(undefined, ["@office"])).toBe("@office");
  });

  it("is null with other regions", () => {
    expect(agentLocation("pinned", ["@office", "@paris"])).toBeNull();
    expect(agentLocation("pinned", ["@office", "eu-west"])).toBeNull();
    expect(agentLocation("pinned", ["eu-west"])).toBeNull();
    expect(agentLocation("pinned", [])).toBeNull();
    expect(agentLocation("auto", ["@office"])).toBeNull();
  });
});

describe("agentPayload", () => {
  it("is empty while the choice did not change", () => {
    expect(agentPayload(undefined, "")).toEqual({});
    expect(agentPayload("umbrel", "umbrel")).toEqual({});
  });

  it("sends the agent, or null for any", () => {
    expect(agentPayload(undefined, "nas")).toEqual({ agentUid: "nas" });
    expect(agentPayload("umbrel", "")).toEqual({ agentUid: null });
  });
});

describe("findings", () => {
  it("knows the codes of the server", () => {
    expect(agentWarningKey("AGENT_CHOICE_SUGGESTED")).toBe("suggested");
    expect(agentWarningKey("AGENT_NEW_RULE")).toBeUndefined();
    expect(agentWarningKey(undefined)).toBeUndefined();
    expect(isAgentFinding({ name: "agentUid" })).toBe(true);
    expect(isAgentFinding({ name: "regions" })).toBe(false);
  });
});
