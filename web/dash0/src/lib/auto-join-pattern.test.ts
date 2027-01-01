import { describe, expect, it } from "vitest";
import { autoJoinPatternMatches } from "./auto-join-pattern";

describe("autoJoinPatternMatches", () => {
  it.each([
    String.raw`.+@acme\.com`,
    String.raw`@acme\.com`,
    String.raw`@acme\.com|@acme\.org`,
    String.raw`@acme\.com$`,
    String.raw`^.+@acme\.com$`,
  ])("%s admits its domain and not a longer one", (pattern) => {
    expect(autoJoinPatternMatches(pattern, "alice@acme.com")).toBe(true);
    expect(autoJoinPatternMatches(pattern, "eve@acme.com.evilco.example")).toBe(
      false,
    );
  });

  it.each(["[broken", String.raw`@acme\.com)|(?:@acme\.org`])(
    "%s does not compile and admits nobody",
    (pattern) => {
      expect(autoJoinPatternMatches(pattern, "alice@acme.com")).toBe(false);
    },
  );
});
