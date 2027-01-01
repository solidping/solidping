import { afterAll, beforeAll, describe, expect, it } from "vitest";
import type { TFunction } from "i18next";
import i18n, { loadLanguage } from "@/i18n";
import { ApiError, NetworkError } from "@/api/client";
import { isEmailNotConfirmed, isRateLimited, signInError } from "@/lib/sign-in-error";

const t = i18n.t as TFunction<"auth">;
const refusal = (code: string, status: number) => new ApiError("Server sentence", code, undefined, status);

describe("signInError", () => {
  beforeAll(async () => {
    await loadLanguage("fr");
    await i18n.changeLanguage("fr");
  });
  afterAll(() => i18n.changeLanguage("en"));

  it.each([
    ["INVALID_CREDENTIALS", 401, "Identifiant ou mot de passe incorrect."],
    ["EMAIL_NOT_CONFIRMED", 403, "Confirmez d'abord votre adresse e-mail."],
    [
      "LOCAL_LOGIN_DISABLED",
      403,
      "La connexion par mot de passe est désactivée sur ce serveur. Connectez-vous avec le SSO.",
    ],
    ["RATE_LIMITED", 429, "Trop de tentatives. Attendez une minute, puis réessayez."],
  ])("translates %s", (code, status, message) => {
    expect(signInError(t, refusal(code, status))).toBe(message);
  });

  it.each([
    [1, "Trop de tentatives. Réessayez dans 1 minute."],
    [60, "Trop de tentatives. Réessayez dans 1 minute."],
    [61, "Trop de tentatives. Réessayez dans 2 minutes."],
    [900, "Trop de tentatives. Réessayez dans 15 minutes."],
  ])("says how long to wait, rounded up (%i s)", (retryAfter, message) => {
    const err = new ApiError("Server sentence", "RATE_LIMITED", undefined, 429, retryAfter);
    expect(signInError(t, err)).toBe(message);
    expect(isRateLimited(err)).toBe(true);
    expect(isRateLimited(refusal("INVALID_CREDENTIALS", 401))).toBe(false);
  });

  it("shows what the server says for a code it does not know", () => {
    expect(signInError(t, refusal("SOMETHING_NEW", 403))).toBe("Server sentence");
  });

  it("says the connection failed when the request got no answer", () => {
    expect(signInError(t, new NetworkError())).toBe("La connexion réseau a échoué");
  });

  it("hides an error that is not the server's", () => {
    expect(signInError(t, new TypeError("Failed to fetch"))).toBe(i18n.t("auth:unexpectedError"));
  });

  it("recognizes a sign-up to confirm, and nothing else", () => {
    expect(isEmailNotConfirmed(refusal("EMAIL_NOT_CONFIRMED", 403))).toBe(true);
    expect(isEmailNotConfirmed(refusal("INVALID_CREDENTIALS", 401))).toBe(false);
    expect(isEmailNotConfirmed(new Error("EMAIL_NOT_CONFIRMED"))).toBe(false);
  });
});
