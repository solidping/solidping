import { describe, expect, it } from "vitest";
import type { StatusPageSection } from "@/api/hooks";
import {
  WHOLE_PAGE,
  choiceToSend,
  componentsOf,
  withComponents,
} from "./status-page-components";

const sections: StatusPageSection[] = [
  {
    uid: "s2",
    name: "Internal",
    slug: "internal",
    position: 2,
    resources: [{ uid: "c3", position: 1 }],
  },
  { uid: "s3", name: "Empty", slug: "empty", position: 3 },
  {
    uid: "s1",
    name: "Services",
    slug: "services",
    position: 1,
    resources: [
      { uid: "c2", publicName: "Dashboard", position: 2 },
      { uid: "c1", position: 1, check: { name: "API", type: "http", status: "up" } },
    ],
  },
];

describe("status page components", () => {
  const components = componentsOf(sections);

  it("lists them in the page's order", () => {
    expect(components).toEqual([
      { uid: "c1", name: "API" },
      { uid: "c2", name: "Dashboard" },
      { uid: "c3", name: "" },
    ]);
    expect(componentsOf(undefined)).toEqual([]);
  });

  it("sends null for the whole page, and refuses an empty choice", () => {
    expect(choiceToSend(WHOLE_PAGE, components)).toBeNull();
    expect(choiceToSend({ wholePage: false, uids: [] }, components)).toBeUndefined();
    expect(choiceToSend({ wholePage: false, uids: ["gone"] }, components)).toBeUndefined();
  });

  it("ticks a whole section once, and unticks it", () => {
    const one = withComponents({ wholePage: false, uids: [] }, ["c2"], true);
    const all = withComponents(one, ["c1", "c2"], true);
    expect(choiceToSend(all, components)).toEqual(["c1", "c2"]);
    expect(withComponents(all, ["c1", "c2"], false).uids).toEqual([]);
  });
});
