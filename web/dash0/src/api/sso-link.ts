import { apiFetch } from "@/api/client";
import type { HandoffExchangeResponse } from "@/lib/auth-handoff";

const PATH = "/api/v1/auth/sso/link";

/** A sign-in that waits for the holder of the account (spec 2026-12-31-01). */
export interface SSOLink {
  organization: { slug: string; name: string };
  /** The name of the identity provider. */
  provider: string;
  /** The address of the account to link. */
  email: string;
}

/** The session of the identity provider, or where to go on with the sign-in of a mobile app. */
export type SSOLinkConfirmation = HandoffExchangeResponse & { continueUrl?: string };

/** The link this browser has to confirm. A cookie names it; a 404 means that there is none. */
export function getSSOLink(): Promise<SSOLink> {
  return apiFetch<SSOLink>(PATH, { skipAuth: true });
}

/** Links the account of the session. The link can be confirmed once. */
export function confirmSSOLink(): Promise<SSOLinkConfirmation> {
  return apiFetch<SSOLinkConfirmation>(PATH, { method: "POST" });
}
