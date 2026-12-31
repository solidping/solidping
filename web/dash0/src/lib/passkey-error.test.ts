import { describe, expect, it } from "vitest";
import { WebAuthnError } from "@simplewebauthn/browser";

import { classifyPasskeyError, isPasskeyAbort } from "@/lib/passkey-error";

describe("classifyPasskeyError", () => {
  it("maps an invalid RP ID to domain-mismatch copy rather than the fallback", () => {
    const error = new WebAuthnError({
      code: "ERROR_INVALID_RP_ID",
      message: "The RP ID is not valid for this origin",
      cause: new Error("SecurityError"),
    });

    expect(classifyPasskeyError(error)).toBe("domainMismatch");
    expect(classifyPasskeyError(error)).not.toBe("failed");
  });
});

describe("isPasskeyAbort", () => {
  it("is true only for a ceremony ended by its abort signal", () => {
    const abort = new Error("Cancelling existing WebAuthn API call for new one");
    abort.name = "AbortError";
    const wrap = (code: "ERROR_CEREMONY_ABORTED" | "ERROR_AUTHENTICATOR_GENERAL_ERROR") =>
      new WebAuthnError({ code, message: "ceremony ended", cause: abort });

    expect(isPasskeyAbort(wrap("ERROR_CEREMONY_ABORTED"))).toBe(true);
    expect(isPasskeyAbort(wrap("ERROR_AUTHENTICATOR_GENERAL_ERROR"))).toBe(false);
    // Not from the ceremony: an aborted request of ours.
    expect(isPasskeyAbort(abort)).toBe(false);
    expect(isPasskeyAbort(new Error("network"))).toBe(false);
  });
});
