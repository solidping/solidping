import type { Browser, Page } from "@playwright/test";
import { test, expect, registrationToken, uniqueStamp } from "./fixtures";

// Spec 2026-12-31-05: a confirmation link opened outside the browser that
// signed up creates the account only with the password chosen at sign-up, so
// somebody else's sign-up cannot set the password of the owner's account. Needs
// the server started with SP_AUTH_REGISTRATION_EMAIL_PATTERN=".*" (see
// confirm-registration-no-org.spec.ts).

const PASSWORD = "Strong-Pass-123!";
const PHONE = { width: 375, height: 667 };

async function signUp(page: Page, email: string) {
  await page.goto("orgs/test/register");
  await page.locator("#email").fill(email);
  await page.locator("#password").fill(PASSWORD);
  await page.getByRole("button", { name: "Create account" }).click();
  await expect(page.getByTestId("register-confirmation-message")).toContainText(email);
}

/** Opens the link of email's sign-up in a browser that knows nothing of it. */
async function openElsewhere(browser: Browser, page: Page, email: string) {
  const token = await registrationToken(page.request, email);
  const context = await browser.newContext({ viewport: PHONE });
  const other = await context.newPage();
  await other.goto(`confirm-registration/${token}`);
  await expect(other.getByTestId("confirm-password-form")).toBeVisible();
  return { context, other };
}

test.describe("Confirm a registration from another browser", () => {
  test("a wrong password creates nothing, the right one signs in", async ({ page, browser }) => {
    const email = `elsewhere-${uniqueStamp()}@unknown.example`;
    await signUp(page, email);

    const { context, other } = await openElsewhere(browser, page, email);
    const input = other.getByTestId("confirm-password-input");
    const submit = other.getByTestId("confirm-password-submit");
    const error = other.getByTestId("confirm-password-error");

    await expect(other.getByRole("heading", { level: 1 })).toHaveText("Enter your sign-up password");
    await expect(error).toHaveCount(0);
    await expect(other.getByTestId("confirm-not-yours")).toContainText(
      "do not enter a password you did not choose",
    );

    // Usable on a phone: no sideways scroll, nothing cut.
    const overflow = await other.evaluate(
      () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
    );
    expect(overflow).toBeLessThanOrEqual(0);

    await input.fill("not-the-password");
    await submit.click();
    await expect(error).toContainText("no account was created");
    await expect(input).toHaveValue("");

    await input.fill(PASSWORD);
    await submit.click();
    await other.waitForURL(/\/orgs\/(?!test\b)[^/]+(\/|\?|$)/, { timeout: 15000 });
    expect(other.url()).not.toContain("/login");

    await context.close();
  });

  test("after too many wrong passwords, only signing up again is offered", async ({
    page,
    browser,
  }) => {
    const email = `locked-${uniqueStamp()}@unknown.example`;
    await signUp(page, email);

    const { context, other } = await openElsewhere(browser, page, email);
    const error = other.getByTestId("confirm-password-error");

    for (let attempt = 0; attempt < 6; attempt++) {
      await other.getByTestId("confirm-password-input").fill(`wrong-password-${attempt}`);
      await Promise.all([
        other.waitForResponse((r) => r.url().endsWith("/api/v1/auth/confirm-registration")),
        other.getByTestId("confirm-password-submit").click(),
      ]);
      await expect(error).toBeVisible();
    }

    await expect(error).toContainText("Too many wrong passwords");
    await expect(other.getByTestId("confirm-password-form")).toHaveCount(0);

    await other.getByTestId("confirm-sign-up-again").click();
    await expect(other).toHaveURL(/\/orgs\/[^/]+\/register/);
    await expect(other.locator("#email")).toBeVisible();

    await context.close();
  });
});
