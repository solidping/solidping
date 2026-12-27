import { describe, expect, test } from "bun:test";

import { addSinceBadges, type MdNode } from "./sinceVersion";

const released = ["0.78.1", "0.78.0", "0.70.0"];
const text = (value: string): MdNode => ({ type: "text", value });
const node = (type: string, ...children: MdNode[]): MdNode => ({ type, children });

/** The tree as text, badges between brackets with their link. */
function show(n: MdNode): string {
  const inner = (n.children ?? []).map(show).join("");
  if (n.name === "SinceVersion") {
    return `[${inner}](${n.attributes!.find((a) => a.name === "to")!.value})`;
  }
  return n.type === "emphasis" ? `*${inner}*` : (n.value ?? inner);
}

function transformed(tree: MdNode): string {
  addSinceBadges(tree, released);
  return show(tree);
}

describe("addSinceBadges", () => {
  test("a line of its own becomes the badge alone", () => {
    expect(transformed(node("paragraph", node("emphasis", text("Since v0.70."))))).toBe(
      "[Since v0.70](/changelog#0700)",
    );
    expect(transformed(node("paragraph", text("Since v0.70.0.")))).toBe("[Since v0.70.0](/changelog#0700)");
  });

  test("keeps the sentence around the badge", () => {
    expect(
      transformed(node("paragraph", node("emphasis", text("Since v0.78")), text(", an account (since v0.70)."))),
    ).toBe("[Since v0.78](/changelog#0780), an account ([since v0.70](/changelog#0700)).");
    expect(transformed(node("paragraph", node("emphasis", text("Since v0.78 for Chrome."))))).toBe(
      "*[Since v0.78](/changelog#0780) for Chrome.*",
    );
  });

  test("leaves links, headings and other products alone", () => {
    for (const tree of [
      node("paragraph", node("link", text("since v0.70"))),
      node("heading", text("Since v0.70")),
      node("paragraph", text("since v0.3.0 of the provider")),
    ]) {
      const before = show(tree);
      expect(transformed(tree)).toBe(before);
    }
  });
});
