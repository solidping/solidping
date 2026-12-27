import { describe, expect, test } from "bun:test";

import { transformChangelog } from "./changelog";
import { changelogPath, changelogVersions, findSinceMentions, parseVersion, supportFor } from "./version";

const CHANGELOG = [
  "## [0.78.1](https://example.com/a) (2026-12-26)",
  "## [0.78.0](https://example.com/b) (2026-12-25)",
  "## [0.9.1](https://example.com/c) (2026-05-02)",
].join("\n\n");
const released = changelogVersions(CHANGELOG);

describe("parseVersion", () => {
  test.each([
    ["0.78", [0, 78]],
    ["v0.78.1", [0, 78, 1]],
    ["0.78.1-5-gabc1234", [0, 78, 1]],
    ["dev", undefined],
    ["", undefined],
    ["0.78.1.2", undefined],
    [null, undefined],
  ])("%p", (text, expected) => {
    expect(parseVersion(text)).toEqual(expected as never);
  });
});

describe("supportFor", () => {
  test.each([
    ["0.78", "", "unknown"],
    ["0.78", "?version=latest", "unknown"],
    ["0.78", "?version=0.78.0", "supported"],
    ["0.78", "?version=v0.79.0", "supported"],
    ["0.78", "?version=1.0.0", "supported"],
    ["0.78", "?version=0.77.9", "unsupported"],
    // By number, not by text.
    ["0.78", "?version=0.9.0", "unsupported"],
    ["0.78.1", "?version=0.78.0", "unsupported"],
    ["0.78.1", "?version=0.78", "supported"],
  ])("since %s, opened with %p: %s", (since, search, expected) => {
    expect(supportFor(since, search)).toBe(expected as never);
  });
});

describe("changelogPath", () => {
  test.each([
    ["0.78", "/changelog#0780"],
    ["0.78.1", "/changelog#0781"],
    ["0.9", "/changelog#091"],
    // The next release, not in the changelog yet.
    ["0.79", "/changelog"],
    // Not versions of SolidPing.
    ["0.3.0", undefined],
    ["2.4", undefined],
  ])("%s", (version, expected) => {
    expect(changelogPath(version, released)).toBe(expected as never);
  });

  test("points at the anchors of the changelog page", () => {
    const page = transformChangelog(CHANGELOG);
    for (const version of released) {
      expect(page).toContain(`{${changelogPath(version, released)!.replace("/changelog", "")}}`);
    }
  });
});

describe("findSinceMentions", () => {
  test.each([
    ["Since v0.78.", "Since v0.78", "0.78"],
    ["ignored since v0.77.0. The", "since v0.77.0", "0.77.0"],
    ["Available from v0.73.0.", "Available from v0.73.0", "0.73.0"],
    ["Depuis la v0.70.", "Depuis la v0.70", "0.70"],
    ["est ignoré depuis\nv0.77.0 :", "depuis v0.77.0", "0.77.0"],
    ["Disponible à partir de v0.73.0.", "Disponible à partir de v0.73.0", "0.73.0"],
    ["Disponible depuis la v0.73.0.", "Disponible depuis la v0.73.0", "0.73.0"],
  ])("%p", (text, badge, version) => {
    expect(findSinceMentions(text).map((m) => [m.text, m.version])).toEqual([[badge, version]]);
  });

  test.each([
    "Before v0.73, scans",
    "from v0.73.0 to v0.76.x",
    "Since the release after v0.71",
    "Since version 0.3.0 of the provider",
    "Since v0.76.x",
  ])("leaves %p alone", (text) => {
    expect(findSinceMentions(text)).toEqual([]);
  });
});
