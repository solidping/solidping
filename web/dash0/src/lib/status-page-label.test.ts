import { describe, expect, it } from "vitest";
import { statusPageLabel } from "./status-page-label";

describe("statusPageLabel", () => {
  it.each([
    ["Acme", "Acme"],
    ["⭐", "⭐"],
    ["", "acme-status"],
    ["  ", "acme-status"],
  ])("labels a page named %j", (name, expected) => {
    expect(statusPageLabel({ name, slug: "acme-status" })).toBe(expected);
  });
});
