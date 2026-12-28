import { describe, expect, it } from "vitest";

import { offersExistingChecks } from "./existing-checks";

describe("offersExistingChecks", () => {
  it("is offered for an enabled integration that can notify", () => {
    expect(offersExistingChecks({ type: "email", enabled: true }, false)).toBe(true);
  });

  it.each([
    ["to a viewer", { type: "email", enabled: true }, true],
    ["when disabled", { type: "email", enabled: false }, false],
    ["for a data source", { type: "freebox", enabled: true }, false],
  ] as const)("is not offered %s", (_name, integration, isViewer) => {
    expect(offersExistingChecks(integration, isViewer)).toBe(false);
  });
});
