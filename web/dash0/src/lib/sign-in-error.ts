import type { TFunction } from "i18next";

import { ApiError, NetworkError } from "@/api/client";

/** The sign-up of this address still waits for its email confirmation. */
export function isEmailNotConfirmed(err: unknown): boolean {
  return err instanceof ApiError && err.code === "EMAIL_NOT_CONFIRMED";
}

/** Too many wrong passwords: the right one is refused too, until the wait is over. */
export function isRateLimited(err: unknown): boolean {
  return err instanceof ApiError && err.code === "RATE_LIMITED";
}

/**
 * Turns a refusal of POST /auth/login or POST /auth/resend-confirmation into
 * the text to show. It goes by the error code, since the server's sentences are
 * English only (handleAuthError in server/internal/handlers/auth/handler.go).
 * Any other refusal shows the server's message. A request that got no answer
 * says so: it is the connection, not the password, and trying again is enough.
 */
export function signInError(t: TFunction<"auth">, err: unknown): string {
  if (err instanceof NetworkError) return err.message;
  if (!(err instanceof ApiError)) return t("auth:unexpectedError");

  switch (err.code) {
    case "INVALID_CREDENTIALS":
      return t("auth:signInErrors.invalidCredentials");
    case "EMAIL_NOT_CONFIRMED":
      return t("auth:signInErrors.emailNotConfirmed");
    case "LOCAL_LOGIN_DISABLED":
      return t("auth:accountRefusals.localLoginDisabled");
    case "RATE_LIMITED":
      // Rounded up, so that waiting that long is enough.
      return err.retryAfter
        ? t("auth:signInErrors.rateLimitedMinutes", { count: Math.ceil(err.retryAfter / 60) })
        : t("auth:signInErrors.rateLimited");
    default:
      return err.message;
  }
}
