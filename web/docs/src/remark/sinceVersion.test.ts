import { describe, expect, test } from "bun:test";

import { addSinceBadges, type MdNode } from "./sinceVersion";

const released = ["0.78.1", "0.78.0", "0.70.0"];
const text = (value: string): MdNode => ({ type: "text", value });
const node = (type: string, ...children: MdNode[]): MdNode => ({ type, children });

/** The tree as text, badges between brackets with their link, with "›" or "»" when on the right. */
function show(n: MdNode): string {
  const inner = (n.children ?? []).map(show).join("");
  if (n.name === "SinceVersion") {
    const attribute = (name: string) => n.attributes!.find((a) => a.name === name)?.value;
    const mark = { text: "›", line: "»" }[attribute("align") ?? ""] ?? "";
    return `${mark}[${inner}](${attribute("to")})`;
  }
  return n.type === "emphasis" ? `*${inner}*` : (n.value ?? inner);
}

function transformed(tree: MdNode): string {
  addSinceBadges(tree, released);
  return show(tree);
}

describe("addSinceBadges", () => {
  test("a line of its own joins the next paragraph, on the right", () => {
    for (const line of [node("emphasis", text("Since v0.70.")), text("Since v0.70.")]) {
      const tree = node("root", node("paragraph", line), node("paragraph", text("The card shows.")));
      expect(transformed(tree)).toBe("›[Since v0.70](/changelog#0700)The card shows.");
      expect(tree.children).toHaveLength(1);
    }
  });

  test("a line of its own stays one before anything but a paragraph", () => {
    expect(transformed(node("root", node("paragraph", text("Since v0.70.")), node("table", text("T"))))).toBe(
      "»[Since v0.70](/changelog#0700)T",
    );
  });

  test.each([
    ["Since v0.78, run it.", "›[Since v0.78](/changelog#0780)Run it."],
    ["Lost? Since v0.78, run it.", "Lost? ›[Since v0.78](/changelog#0780)Run it."],
    ["Since v0.78: when it ends", "›[Since v0.78](/changelog#0780)When it ends"],
    ["Depuis la v0.78 : quand", "›[Depuis la v0.78](/changelog#0780)Quand"],
    ["Names the job. Since v0.78.", "Names the job. ›[Since v0.78](/changelog#0780)"],
    // The words around these need them.
    ["Ignored since v0.78. Next", "Ignored [since v0.78](/changelog#0780). Next"],
    ["Zero. Since v0.78 a container", "Zero. [Since v0.78](/changelog#0780) a container"],
    ["The page (since v0.78).", "The page ([since v0.78](/changelog#0780))."],
  ])("%s", (before, after) => {
    expect(transformed(node("paragraph", text(before)))).toBe(after);
  });

  test("an opening in italics goes to the right, with or without its full stop", () => {
    const italic = (value: string) => node("emphasis", text(value));
    expect(transformed(node("paragraph", italic("Since v0.78."), text(" When it ends")))).toBe(
      "›[Since v0.78](/changelog#0780)When it ends",
    );
    expect(transformed(node("paragraph", italic("Since v0.78"), text(", an account")))).toBe(
      "›[Since v0.78](/changelog#0780)An account",
    );
    expect(transformed(node("paragraph", italic("Since v0.78."), text(" "), node("strong", text("Find"))))).toBe(
      "›[Since v0.78](/changelog#0780)Find",
    );
    expect(transformed(node("paragraph", italic("Since v0.78 for Chrome.")))).toBe(
      "*[Since v0.78](/changelog#0780) for Chrome.*",
    );
  });

  test("the version of a term goes to the right without its brackets", () => {
    expect(transformed(node("paragraph", node("strong", text("Streaming")), text(" (since v0.70). It sends")))).toBe(
      "Streaming›[since v0.70](/changelog#0700). It sends",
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
