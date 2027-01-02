import type { StatusPageSection } from "@/api/hooks";

/** One component of a status page a subscription can follow. */
export interface PageComponent {
  uid: string;
  /** Empty when the component has no name. */
  name: string;
}

/** What is being chosen: the whole page, or the ticked components. */
export interface ComponentChoice {
  wholePage: boolean;
  uids: string[];
}

export const WHOLE_PAGE: ComponentChoice = { wholePage: true, uids: [] };

/** The components of a section, in the page's order. */
export function sectionComponents(section: StatusPageSection): PageComponent[] {
  return [...(section.resources ?? [])]
    .sort((a, b) => a.position - b.position)
    .map((resource) => ({
      uid: resource.uid,
      name: resource.publicName || resource.check?.name || "",
    }));
}

/** The sections that show components, in the page's order. */
export function sectionsWithComponents(
  sections: StatusPageSection[] | undefined,
): StatusPageSection[] {
  return [...(sections ?? [])]
    .filter((section) => (section.resources ?? []).length > 0)
    .sort((a, b) => a.position - b.position);
}

/** All the components of a page, in its order. */
export function componentsOf(
  sections: StatusPageSection[] | undefined,
): PageComponent[] {
  return sectionsWithComponents(sections).flatMap(sectionComponents);
}

/** Ticks or unticks several components at once. */
export function withComponents(
  choice: ComponentChoice,
  uids: string[],
  ticked: boolean,
): ComponentChoice {
  const others = choice.uids.filter((uid) => !uids.includes(uid));
  return { ...choice, uids: ticked ? [...others, ...uids] : others };
}

/**
 * The `componentUids` to send: null for the whole page, or the ticked
 * components the page still has. Undefined when nothing is ticked, which
 * cannot be sent.
 */
export function choiceToSend(
  choice: ComponentChoice,
  components: PageComponent[],
): string[] | null | undefined {
  if (choice.wholePage) return null;

  const uids = components
    .map((component) => component.uid)
    .filter((uid) => choice.uids.includes(uid));
  return uids.length > 0 ? uids : undefined;
}
