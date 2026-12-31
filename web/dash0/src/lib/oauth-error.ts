import type { TFunction } from "i18next";

/**
 * The text for a provider sign-in that came back with an error
 * (`?error=<code>&error_description=<English text>`).
 *
 * The server's codes a visitor can cause or act on are translated here
 * (server/internal/handlers/auth/unusable_callback.go). Any other code falls
 * back to the server's description, then to the code itself.
 */
export function oauthErrorMessage(
  t: TFunction<"auth">,
  code: string | undefined,
  description: string | undefined,
): string | undefined {
  switch (code) {
    case "access_denied":
      return t("auth:oauthErrors.cancelled");
    case "PROVIDER_ERROR":
      return t("auth:oauthErrors.providerError");
    case "INVALID_STATE":
      return t("auth:oauthErrors.expired");
    case "INVALID_REQUEST":
      return t("auth:oauthErrors.incomplete");
    // The description is the reference of the refused sign-in, for the owners.
    case "SSO_REFUSED":
      return t("auth:oauthErrors.ssoRefused", { reference: description ?? "" });
    case "SSO_NOT_AVAILABLE":
      return t("auth:oauthErrors.ssoNotAvailable");
    default:
      return description || code;
  }
}
