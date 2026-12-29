import { describe, expect, it } from "vitest";
import { isTunnelType, locationOf, needsRelay, relaysConnections, TUNNEL_CHECK_TYPES, withoutLocations } from "./tunnel";

const home = (capabilities?: Record<string, string>) => ({ private: true, capabilities });

describe("tunnel types", () => {
  it("lists what the server accepts as a tunnel", () => {
    expect(TUNNEL_CHECK_TYPES.split(",").every(isTunnelType)).toBe(true);
    expect(isTunnelType("http")).toBe(false);
    expect(isTunnelType(undefined)).toBe(false);
  });
});

describe("locationOf", () => {
  it("reads the location a monitor watches", () => {
    expect(locationOf({ type: "private-location", config: { region: "@home" } })).toBe("@home");
  });

  it("is undefined for any other check, and without a region", () => {
    expect(locationOf({ type: "ssh", config: { region: "@home" } })).toBeUndefined();
    expect(locationOf({ type: "private-location", config: {} })).toBeUndefined();
    expect(locationOf(undefined)).toBeUndefined();
  });
});

describe("needsRelay", () => {
  it("is for a location that relays and cannot run the type itself", () => {
    expect(needsRelay(home({ relay: "yes", "check-type-postgresql": "no" }), "postgresql")).toBe(true);
    expect(needsRelay(home({ relay: "yes", "check-type-freebox-line": "no" }), "freebox_line")).toBe(true);
  });

  it("is not for a type its agents run, or may run", () => {
    expect(needsRelay(home({ relay: "yes", "check-type-http": "yes" }), "http")).toBe(false);
    expect(needsRelay(home({ relay: "yes" }), "http")).toBe(false);
  });

  it("needs a live agent that relays", () => {
    for (const relay of ["no", "unknown"]) {
      expect(needsRelay(home({ relay, "check-type-postgresql": "no" }), "postgresql")).toBe(false);
    }
    expect(relaysConnections(home())).toBe(false);
    expect(relaysConnections({ private: false, capabilities: { relay: "yes" } })).toBe(false);
  });
});

describe("withoutLocations", () => {
  it("keeps the regions of the servers", () => {
    expect(withoutLocations(["@home", "paris", "@office"])).toEqual(["paris"]);
    expect(withoutLocations(["@home"])).toEqual([]);
  });
});
