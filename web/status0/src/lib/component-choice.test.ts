import { describe, expect, test } from "bun:test";
import type { StatusPageSection } from "@/api/hooks";
import {
  WHOLE_PAGE,
  choiceToSend,
  followableSections,
  withComponents,
} from "./component-choice";

const sections: StatusPageSection[] = [
  {
    uid: "s2",
    name: "Internal",
    slug: "internal",
    position: 2,
    resources: [{ uid: "c3", position: 1 }],
  },
  { uid: "s3", name: "Empty", slug: "empty", position: 3, resources: [] },
  {
    uid: "s1",
    name: "Services",
    slug: "services",
    position: 1,
    resources: [
      { uid: "c2", publicName: "Dashboard", position: 2 },
      {
        uid: "c1",
        position: 1,
        check: { name: "API", type: "http", status: "up" },
      },
    ],
  },
];

describe("component choice", () => {
  const shown = followableSections(sections);

  test("lists the components in the page's order, without empty sections", () => {
    expect(shown).toEqual([
      {
        uid: "s1",
        name: "Services",
        components: [
          { uid: "c1", name: "API" },
          { uid: "c2", name: "Dashboard" },
        ],
      },
      { uid: "s2", name: "Internal", components: [{ uid: "c3", name: "" }] },
    ]);
    expect(followableSections(undefined)).toEqual([]);
  });

  test("the whole page is null, nothing ticked cannot be sent", () => {
    expect(choiceToSend(WHOLE_PAGE, shown)).toBeNull();
    expect(
      choiceToSend({ wholePage: false, uids: [] }, shown),
    ).toBeUndefined();
  });

  test("a section ticks its current components, once each", () => {
    const one = withComponents({ wholePage: false, uids: [] }, ["c1"], true);
    const section = withComponents(one, ["c1", "c2"], true);
    expect(choiceToSend(section, shown)).toEqual(["c1", "c2"]);
    expect(withComponents(section, ["c1", "c2"], false).uids).toEqual([]);
  });

  test("a component the page does not show is not sent", () => {
    expect(
      choiceToSend({ wholePage: false, uids: ["gone", "c3"] }, shown),
    ).toEqual(["c3"]);
  });
});
