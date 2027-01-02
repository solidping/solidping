import type { StatusPageSection } from "@/api/hooks";

/** One component a visitor can follow. */
export interface FollowableComponent {
  uid: string;
  /** Empty when the component has no name. */
  name: string;
}

/** The components of one section. */
export interface FollowableSection {
  uid: string;
  name: string;
  components: FollowableComponent[];
}

/** What a visitor is choosing: the whole page, or the ticked components. */
export interface ComponentChoiceValue {
  wholePage: boolean;
  uids: string[];
}

export const WHOLE_PAGE: ComponentChoiceValue = { wholePage: true, uids: [] };

/** The sections of a page that show components, in the page's order. */
export function followableSections(
  sections: StatusPageSection[] | undefined,
): FollowableSection[] {
  return [...(sections ?? [])]
    .sort((a, b) => a.position - b.position)
    .map((section) => ({
      uid: section.uid,
      name: section.name,
      components: [...(section.resources ?? [])]
        .sort((a, b) => a.position - b.position)
        .map((resource) => ({
          uid: resource.uid,
          name: resource.publicName || resource.check?.name || "",
        })),
    }))
    .filter((section) => section.components.length > 0);
}

/** Ticks or unticks several components at once. */
export function withComponents(
  value: ComponentChoiceValue,
  uids: string[],
  ticked: boolean,
): ComponentChoiceValue {
  const others = value.uids.filter((uid) => !uids.includes(uid));
  return { ...value, uids: ticked ? [...others, ...uids] : others };
}

/**
 * The `componentUids` to send: null for the whole page, or the ticked
 * components the page shows. Undefined when nothing is ticked, which cannot be
 * sent.
 */
export function choiceToSend(
  value: ComponentChoiceValue,
  sections: FollowableSection[],
): string[] | null | undefined {
  if (value.wholePage) return null;

  const uids = sections
    .flatMap((section) => section.components)
    .map((component) => component.uid)
    .filter((uid) => value.uids.includes(uid));
  return uids.length > 0 ? uids : undefined;
}
