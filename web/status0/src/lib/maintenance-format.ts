// Pure Intl formatting for the public maintenance blocks (issue #1877), kept
// out of the component file so fast refresh only sees component exports and
// tests can import these without pulling in React.

// timeZoneName cannot be combined with dateStyle/timeStyle (Intl throws).
const RANGE_OPTS: Intl.DateTimeFormatOptions = {
  year: "numeric",
  month: "short",
  day: "numeric",
  hour: "2-digit",
  minute: "2-digit",
  timeZoneName: "short",
};

export function formatRange(
  startsAt: string,
  endsAt: string | null | undefined,
  lang: string,
): string {
  const start = new Date(startsAt);
  const end = endsAt == null ? null : new Date(endsAt);
  if (Number.isNaN(start.getTime())) {
    return end && !Number.isNaN(end.getTime())
      ? `${startsAt} - ${end.toLocaleString(lang, RANGE_OPTS)}`
      : `${startsAt}${endsAt == null ? "" : ` - ${endsAt}`}`;
  }
  // Open-ended (null/missing) or unparseable end: show the start only, never
  // "Invalid Date" — an open-ended window has no end to print.
  if (!end || Number.isNaN(end.getTime())) {
    return endsAt == null
      ? start.toLocaleString(lang, RANGE_OPTS)
      : `${start.toLocaleString(lang, RANGE_OPTS)} - ${endsAt}`;
  }
  // Page language + timezone abbreviation, matching the incident timestamps.
  return `${start.toLocaleString(lang, RANGE_OPTS)} - ${end.toLocaleString(lang, RANGE_OPTS)}`;
}

/** Empty string for an open-ended window — callers render their own copy
 * ("Until further notice") in that case. */
export function formatEnd(
  endsAt: string | null | undefined,
  lang: string,
): string {
  if (endsAt == null) return "";
  const end = new Date(endsAt);
  return Number.isNaN(end.getTime())
    ? endsAt
    : end.toLocaleString(lang, RANGE_OPTS);
}
