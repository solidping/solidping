/**
 * The text that names a status page in the UI: its name, or its slug when the
 * name is blank. The API refuses blank names now, but pages created before that
 * can still have one, and showed as an empty row (issue #1877).
 */
export function statusPageLabel(page: { name: string; slug: string }): string {
  return page.name.trim() ? page.name : page.slug;
}
