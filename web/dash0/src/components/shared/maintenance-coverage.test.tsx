/**
 * @vitest-environment jsdom
 *
 * The coverage line of a maintenance window: a group counts with its
 * sub-groups, and a check picked along with its group counts once.
 */
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import "@/i18n";
import * as hooks from "@/api/hooks";
import { MaintenanceCoverage } from "./maintenance-coverage";

vi.mock("@/api/hooks", async () => {
  const actual = await vi.importActual<typeof import("@/api/hooks")>("@/api/hooks");
  return { ...actual, useCheckGroups: vi.fn(), useChecksByUids: vi.fn() };
});

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

const GROUPS = [
  { uid: "g-platform", name: "Platform", sortOrder: 0, checkCount: 0 },
  { uid: "g-api", name: "API", sortOrder: 0, checkCount: 4, parentUid: "g-platform" },
];

function setup(
  checkUids: string[],
  checkGroupUids: string[],
  picked: Array<{ data?: { checkGroupUid?: string }; isPending: boolean }> = [],
) {
  vi.mocked(hooks.useCheckGroups).mockReturnValue({ data: GROUPS } as never);
  vi.mocked(hooks.useChecksByUids).mockReturnValue(picked as never);
  render(
    <MaintenanceCoverage
      org="acme"
      checkUids={checkUids}
      checkGroupUids={checkGroupUids}
      data-testid="coverage"
    />,
  );
  return screen.queryByTestId("coverage")?.textContent;
}

describe("MaintenanceCoverage", () => {
  it("shows nothing for an empty selection", () => {
    expect(setup([], [])).toBeUndefined();
  });

  it("counts single checks without fetching them", () => {
    expect(setup(["c1"], [])).toBe("Total: 1 check");
    expect(hooks.useChecksByUids).toHaveBeenCalledWith("acme", []);
  });

  it("counts the checks of the sub-groups, and a check of a picked group once", () => {
    expect(
      setup(["c1", "c2"], ["g-platform"], [
        { data: { checkGroupUid: "g-api" }, isPending: false },
        { data: {}, isPending: false },
      ]),
    ).toBe("Total: 5 checks, sub-groups included");
  });

  it("waits for the picked checks rather than showing a wrong total", () => {
    expect(setup(["c1"], ["g-platform"], [{ isPending: true }])).toBeUndefined();
  });
});
