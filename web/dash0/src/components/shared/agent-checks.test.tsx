import { describe, expect, it } from "vitest";
import type { PrivateRegion } from "@/api/hooks";
import { offersToKeepChecks } from "./agent-checks";

const region = (agentCount: number, localChecks?: PrivateRegion["localChecks"]) =>
  ({ slug: "office", agentCount, localChecks }) as PrivateRegion;

describe("offersToKeepChecks", () => {
  it("asks before a second agent joins, when some checks look at the first one's machine", () => {
    expect(offersToKeepChecks(region(1, [{ uid: "c" }]))).toBe(true);
  });

  it("says nothing without such checks, a first agent, or once there are several", () => {
    expect(offersToKeepChecks(region(1, []))).toBe(false);
    expect(offersToKeepChecks(region(1))).toBe(false);
    expect(offersToKeepChecks(region(0, [{ uid: "c" }]))).toBe(false);
    expect(offersToKeepChecks(region(2, [{ uid: "c" }]))).toBe(false);
  });
});
