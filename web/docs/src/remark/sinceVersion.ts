/**
 * Remark plugin: turns every "Since v0.78" of a docs page into a
 * <SinceVersion> badge that links to that version in the changelog.
 *
 * The pages keep the plain sentence, so nothing has to be learned to write or
 * translate one, and the Markdown copies of the pages (llms.txt) stay readable.
 */
import { readFileSync } from "node:fs";
import { basename } from "node:path";

import { changelogPath, changelogVersions, findSinceMentions } from "../lib/version.ts";

export interface MdNode {
  type: string;
  value?: string;
  children?: MdNode[];
  name?: string;
  attributes?: { type: "mdxJsxAttribute"; name: string; value: string }[];
}

// A link cannot hold another one, and a heading also feeds the table of
// contents and the page's anchors.
const SKIPPED = new Set(["link", "linkReference", "heading"]);

function badge(version: string, to: string, text: string): MdNode {
  return {
    type: "mdxJsxTextElement",
    name: "SinceVersion",
    attributes: [
      { type: "mdxJsxAttribute", name: "version", value: version },
      { type: "mdxJsxAttribute", name: "to", value: to },
    ],
    children: [{ type: "text", value: text }],
  };
}

function splitText(node: MdNode, released: string[]): MdNode[] {
  const text = node.value ?? "";
  const out: MdNode[] = [];
  let position = 0;

  for (const mention of findSinceMentions(text)) {
    const to = changelogPath(mention.version, released);
    if (!to) continue;
    if (mention.start > position) {
      out.push({ type: "text", value: text.slice(position, mention.start) });
    }
    out.push(badge(mention.version, to, mention.text));
    position = mention.end;
  }

  if (out.length === 0) return [node];
  if (position < text.length) out.push({ type: "text", value: text.slice(position) });
  return out;
}

/** The badge of a node that holds nothing else, bar a full stop. */
function onlyBadge(node: MdNode): MdNode | undefined {
  const [first, second, ...rest] = node.children ?? [];
  const alone = second === undefined || (second.type === "text" && second.value === ".");
  return isBadge(first) && alone && rest.length === 0 ? first : undefined;
}

const isBadge = (node?: MdNode): boolean => node?.name === "SinceVersion";

function alignRight(badge: MdNode, align: "text" | "line"): void {
  badge.attributes!.push({ type: "mdxJsxAttribute", name: "align", value: align });
}

/** What follows "Since v0.78", as a sentence of its own. */
function restartSentence(node: MdNode): void {
  const rest = node.value!.replace(/^\s*[.,:]?\s*/, "");
  node.value = rest.charAt(0).toUpperCase() + rest.slice(1);
}

/**
 * Moves the badges of a paragraph or a table cell to its right edge, when the
 * sentence reads the same without them: "Since v0.78, run X" is "Run X", and
 * "**X** (since v0.70)." is "**X**.". A badge that belongs to the words around
 * it ("ignored since v0.77.0", "Since v0.71 for Chrome") stays where it is.
 */
function alignBadges(children: MdNode[]): void {
  children.forEach((node, index) => {
    if (!isBadge(node)) return;
    const before = children[index - 1];
    const after = children[index + 1];
    const afterText = after?.type === "text" ? after.value! : undefined;

    const opensSentence = !before || (before.type === "text" && /(^|[.?!]\s+)$/.test(before.value!));
    if (opensSentence && (!after || (afterText !== undefined && /^\s*([.,:]|\p{Lu}|$)/u.test(afterText)))) {
      if (after) restartSentence(after);
      alignRight(node, "text");
    } else if (
      index === 2 &&
      children[0].type === "strong" &&
      before.value === " (" &&
      afterText?.startsWith(")")
    ) {
      before.value = "";
      after.value = afterText.slice(1);
      alignRight(node, "text");
    }
  });
}

/** A badge on a line of its own joins the paragraph it introduces. */
function joinNextParagraph(children: MdNode[]): MdNode[] {
  return children.filter((node, index) => {
    if (node.type !== "paragraph" || node.children?.length !== 1 || !isBadge(node.children[0])) return true;
    const next = children[index + 1];
    if (next?.type === "paragraph") {
      alignRight(node.children[0], "text");
      next.children = [node.children[0], ...(next.children ?? [])];
      return false;
    }
    // Before a list, a table or a code block, it keeps its line.
    alignRight(node.children[0], "line");
    return true;
  });
}

export function addSinceBadges(node: MdNode, released: string[]): void {
  if (!node.children || SKIPPED.has(node.type)) return;

  node.children = node.children.flatMap((child) => {
    if (child.type === "text") return splitText(child, released);
    addSinceBadges(child, released);
    // "*Since v0.78.*": the badge replaces the italics and the full stop.
    const alone = child.type === "emphasis" ? onlyBadge(child) : undefined;
    return [alone ?? child];
  });

  if (node.type === "paragraph" || node.type === "tableCell") {
    const alone = node.type === "paragraph" ? onlyBadge(node) : undefined;
    if (alone) node.children = [alone];
    else alignBadges(node.children);
  } else {
    node.children = joinNextParagraph(node.children);
  }
}

export default function sinceVersion({ changelog }: { changelog: string }) {
  const released = changelogVersions(readFileSync(changelog, "utf8"));

  return (tree: MdNode, file: { path?: string }) => {
    if (basename(file.path ?? "") === "changelog.md") return;
    addSinceBadges(tree, released);
  };
}
