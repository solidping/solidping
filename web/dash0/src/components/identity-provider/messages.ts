import i18n from "@/i18n";
import { ApiError } from "@/api/client";

/** The translation of a code of the server, or its own words when it has none. */
function codeText(group: "reasons" | "errors", code: string, fallback: string): string {
  const key = `identityProvider:${group}.${code}`;
  return i18n.exists(key) ? i18n.t(key) : fallback;
}

/** Why a sign-in was refused. */
export const reasonText = (reason: string): string => codeText("reasons", reason, reason);

export interface FieldProblem {
  text: string;
  /** What the server found at the provider: technical, in English. */
  detail?: string;
}

/** The problem of each field of a refused form, by field name. */
export function fieldProblems(err: unknown): Record<string, FieldProblem> {
  const problems: Record<string, FieldProblem> = {};
  if (!(err instanceof ApiError)) return problems;

  for (const { name, code = "", message } of err.fields ?? []) {
    const reason = i18n.exists(`identityProvider:reasons.${code}`);
    problems[name] = reason
      ? { text: reasonText(code), detail: message }
      : { text: codeText("errors", code, message) };
  }

  return problems;
}

/** The text of an error that belongs to no field. */
export function errorText(err: unknown): string {
  if (!(err instanceof ApiError)) return i18n.t("identityProvider:failed");
  return codeText("errors", err.code, err.message);
}
