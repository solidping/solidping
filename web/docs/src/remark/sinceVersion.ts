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
  return first?.name === "SinceVersion" && alone && rest.length === 0 ? first : undefined;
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

  const alone = node.type === "paragraph" ? onlyBadge(node) : undefined;
  if (alone) node.children = [alone];
}

export default function sinceVersion({ changelog }: { changelog: string }) {
  const released = changelogVersions(readFileSync(changelog, "utf8"));

  return (tree: MdNode, file: { path?: string }) => {
    if (basename(file.path ?? "") === "changelog.md") return;
    addSinceBadges(tree, released);
  };
}
