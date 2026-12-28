import { snapshotsEqual } from "./form-snapshot";

/** One field of a form at a given moment. */
export interface FieldState {
  key: string;
  label: string;
  /** What is compared to know whether the field changed. */
  raw: unknown;
  /** What the user reads: "" when the field is not set, null when the value
   * must not or cannot be shown on a line (a secret, a list of assertions). */
  text: string | null;
}

/** One unsaved change. `before` and `after` are both null when only the fact
 * that the field was edited can be told. */
export interface FormChange {
  key: string;
  label: string;
  before: string | null;
  after: string | null;
}

/** The fields whose value differs, in the order of the form. */
export function diffFields(before: FieldState[], after: FieldState[]): FormChange[] {
  const old = new Map(before.map((field) => [field.key, field]));
  const current = new Map(after.map((field) => [field.key, field]));
  const all = [...after, ...before.filter((field) => !current.has(field.key))];

  return all.flatMap(({ key, label }) => {
    const from = old.get(key);
    const to = current.get(key);
    if (snapshotsEqual(from?.raw, to?.raw)) return [];

    const fromText = from ? from.text : "";
    const toText = to ? to.text : "";
    // Two values that read the same would show "5 → 5".
    const readable = fromText !== null && toText !== null && fromText !== toText;
    return [{ key, label, before: readable ? fromText : null, after: readable ? toText : null }];
  });
}
