import { describe, expect, it } from "vitest";
import { checkFormProblems, isValidTimeout } from "./check-form-problems";

describe("checkFormProblems", () => {
  it("counts a field once, however it is spelled", () => {
    expect(checkFormProblems(["expectedFinalUrl", "expected_final_url"], true)).toHaveLength(1);
  });

  it("locates each field in its section and group", () => {
    expect(checkFormProblems(["slug", "failQuorum", "regionSpread", "timeout", "resultScript", "password", "url"], true)).toEqual([
      { field: "slug", section: "organization", group: "basics" },
      { field: "failquorum", section: "incident-tracking", group: "incidents" },
      { field: "regionspread", section: null, group: "scheduling" },
      { field: "timeout", section: "advanced", group: "advanced-settings" },
      { field: "resultscript", section: "result-script", group: "advanced-settings" },
      { field: "password", section: "authentication", group: "basics" },
      { field: "url", section: null, group: "basics" },
    ]);
  });

  it("keeps the credentials next to the target for a type without an authentication section", () => {
    expect(checkFormProblems(["password"], false)[0].section).toBeNull();
  });
});

describe("isValidTimeout", () => {
  it.each([["", true], ["1", true], ["30", true], ["0", false], ["31", false], ["abc", false]])("%j → %s", (value, ok) => {
    expect(isValidTimeout(value)).toBe(ok);
  });
});
