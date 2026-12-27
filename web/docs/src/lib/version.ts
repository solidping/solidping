/**
 * Pure helpers behind the "Since v0.78" badges of the docs: reading a version,
 * comparing it with the reader's (`?version=0.78.1`), and finding the badge
 * text in a sentence. The remark plugin (src/remark/sinceVersion.ts) and the
 * badge (src/theme/SinceVersion) share them.
 */

/** Major, minor and, when it is written, patch. */
export type Version = readonly number[];

/**
 * Reads "0.78", "v0.78.1" or what a server reports ("0.78.1-5-gabc1234"): the
 * suffix is ignored. Anything else, such as "dev" or "latest", is undefined.
 */
export function parseVersion(text: string | null | undefined): Version | undefined {
  const match = /^v?(\d+)\.(\d+)(?:\.(\d+))?(?=$|[-+ ])/.exec(text?.trim() ?? "");
  if (!match) return undefined;
  return match.slice(1).filter((part) => part !== undefined).map(Number);
}

/**
 * Compares the components both versions have: "0.78" follows the latest patch
 * of 0.78, like the image tag, so it is not older than 0.78.1.
 */
export function compareVersions(a: Version, b: Version): number {
  for (let i = 0; i < Math.min(a.length, b.length); i += 1) {
    if (a[i] !== b[i]) return a[i] - b[i];
  }
  return 0;
}

export type Support = "unknown" | "supported" | "unsupported";

/** Whether the version in a page's query string has what `since` introduced. */
export function supportFor(since: string, search: string): Support {
  const introduced = parseVersion(since);
  const reader = parseVersion(new URLSearchParams(search).get("version"));
  if (!introduced || !reader) return "unknown";
  return compareVersions(reader, introduced) >= 0 ? "supported" : "unsupported";
}

/** Versions of the release-please CHANGELOG.md, newest first. */
export function changelogVersions(changelog: string): string[] {
  return Array.from(changelog.matchAll(/^## \[(\d+\.\d+\.\d+)]/gm), (match) => match[1]);
}

/**
 * Where the changelog page describes `version`, or undefined when it is not a
 * SolidPing version. The next release has no entry before it is out, so it
 * links to the top of the page. The anchors come from transformHeading
 * (changelog.ts).
 */
export function changelogPath(version: string, released: string[]): string | undefined {
  const wanted = parseVersion(version);
  const latest = parseVersion(released[0]);
  if (!wanted || !latest) return undefined;

  // "0.78" is its first patch, listed last.
  const entry = released
    .filter((candidate) => compareVersions(parseVersion(candidate)!, wanted) === 0)
    .at(-1);
  if (entry) return `/changelog#${entry.replace(/\./g, "")}`;

  return wanted[0] === latest[0] && compareVersions(wanted, latest) > 0 ? "/changelog" : undefined;
}

// The wording of every published locale. A bare number ("since version 0.3.0")
// is left alone: it is the version of something else, such as the Terraform
// provider.
const SINCE =
  /(?<![\p{L}\p{N}])(?:(?:available\s+)?since|available\s+from|disponible\s+à\s+partir\s+de(?:\s+la)?|(?:disponible\s+)?depuis(?:\s+la)?)\s+v(\d+\.\d+(?:\.\d+)?)(?![\p{L}\p{N}]|\.[\dx])/giu;

export interface SinceMention {
  start: number;
  end: number;
  text: string;
  version: string;
}

/** Every "Since v0.78" of a text, in order. */
export function findSinceMentions(text: string): SinceMention[] {
  return Array.from(text.matchAll(SINCE), (match) => ({
    start: match.index,
    end: match.index + match[0].length,
    text: match[0].replace(/\s+/g, " "),
    version: match[1],
  }));
}
