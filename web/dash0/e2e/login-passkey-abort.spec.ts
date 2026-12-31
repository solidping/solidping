import { test, expect, type Page } from "@playwright/test";

// The login page runs a background passkey ceremony (email field autofill). The
// passkey button starts its own, which aborts the background one: that is a
// normal sign-in and must not log. A genuine failure still must.

const WARNING = "conditional UI failed";

/** Stubs the passkey API and the browser ceremonies, and collects warnings. */
async function openLogin(page: Page, background: "pending" | "aborted" | "broken") {
  const warnings: string[] = [];
  page.on("console", (message) => {
    if (message.text().includes(WARNING)) warnings.push(message.text());
  });

  await page.route("**/api/v1/auth/providers*", async (route) => {
    const response = await route.fetch();
    const body = (await response.json()) as Record<string, unknown>;
    await route.fulfill({ response, json: { ...body, passkeysEnabled: true } });
  });
  await page.route("**/api/v1/auth/passkeys/login/begin", (route) =>
    route.fulfill({
      json: {
        session: "acme-session",
        options: { publicKey: { challenge: "YWNtZQ", rpId: "localhost" } },
      },
    }),
  );
  await page.addInitScript((mode) => {
    const state = window as unknown as { ceremonies: string[] };
    state.ceremonies = [];
    PublicKeyCredential.isConditionalMediationAvailable = () => Promise.resolve(true);
    navigator.credentials.get = (options) =>
      new Promise((_, reject) => {
        // The button's ceremony: the user dismisses the prompt.
        if (options?.mediation !== "conditional") {
          state.ceremonies.push("explicit");
          reject(new DOMException("dismissed", "NotAllowedError"));
          return;
        }
        state.ceremonies.push("background");
        if (mode === "aborted") reject(new DOMException("aborted", "AbortError"));
        if (mode === "broken") reject(new DOMException("broken", "UnknownError"));
        options.signal?.addEventListener("abort", () => {
          state.ceremonies.push("background aborted");
          reject(options.signal?.reason);
        });
      });
  }, background);

  await page.goto("orgs/test/login");
  const ceremonies = () =>
    page.evaluate(() => (window as unknown as { ceremonies: string[] }).ceremonies);
  await expect.poll(ceremonies).toContain("background");

  return { warnings, ceremonies };
}

test.describe("Login: background passkey ceremony", () => {
  test("the passkey button aborts it without a console warning", async ({ page }) => {
    const { warnings, ceremonies } = await openLogin(page, "pending");

    const button = page.getByTestId("passkey-login-button");
    await button.click();
    await expect
      .poll(ceremonies)
      .toEqual(["background", "background aborted", "explicit"]);
    // The click's own ceremony is over, so the background one has settled too.
    await expect(button).toBeEnabled();

    expect(warnings).toEqual([]);
  });

  test("a genuine failure still logs", async ({ page }) => {
    const { warnings } = await openLogin(page, "broken");
    await expect.poll(() => warnings.length).toBe(1);
  });

  test("an abort the page did not cause still logs", async ({ page }) => {
    const { warnings } = await openLogin(page, "aborted");
    await expect.poll(() => warnings.length).toBe(1);
  });
});
