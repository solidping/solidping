import { describe, expect, it } from "vitest";
import { diffFields, type FieldState } from "./form-changes";

const field = (key: string, raw: unknown, text: string | null = String(raw)): FieldState => ({
  key,
  label: key,
  raw,
  text,
});

describe("diffFields", () => {
  it("lists only the fields that differ, with both values", () => {
    expect(diffFields([field("a", 1), field("b", 2)], [field("a", 1), field("b", 3)])).toEqual([
      { key: "b", label: "b", before: "2", after: "3" },
    ]);
  });

  it("shows no value when one side has none to show", () => {
    expect(diffFields([field("a", "x", null)], [field("a", "y", null)])).toEqual([
      { key: "a", label: "a", before: null, after: null },
    ]);
  });

  it("does not show the same text on both sides", () => {
    expect(diffFields([field("a", { n: 1 }, "5")], [field("a", { n: 2 }, "5")])[0]).toMatchObject({
      before: null,
      after: null,
    });
  });

  it("reports a field that only one side has", () => {
    expect(diffFields([field("gone", 1)], [field("new", 2)])).toEqual([
      { key: "new", label: "new", before: "", after: "2" },
      { key: "gone", label: "gone", before: "1", after: "" },
    ]);
  });
});
