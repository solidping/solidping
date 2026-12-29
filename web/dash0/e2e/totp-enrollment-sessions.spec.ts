import { test, expect, API_BASE, uniqueStamp } from "./fixtures";
import { generateTotp } from "./totp-utils";

// Spec 2026-12-29-05: turning TOTP on signs the user's other sessions out, and
// what is left of one (its access token) is asked for a code on an
// organization that requires two-factor authentication. Before, the enrollment
// opened the organization to every session of the member.
test.describe("Turning TOTP on and the other sessions of the user", () => {
  const PASSWORD = "Totp-Sessions-123!";

  type Page = import("@playwright/test").Page;
  type Session = { accessToken: string; refreshToken: string; expiresIn: number };

  async function login(page: Page, email: string): Promise<Session> {
    const resp = await page.request.post(`${API_BASE}/api/v1/auth/login`, {
      data: { email, password: PASSWORD },
    });
    expect(resp.status()).toBe(200);
    return (await resp.json()) as Session;
  }

  async function seedUser(page: Page, email: string): Promise<void> {
    const resp = await page.request.post(`${API_BASE}/api/v1/test/users`, {
      data: { email, password: PASSWORD, name: email.split("@")[0] },
    });
    if (resp.status() !== 201) {
      test.skip(true, `test user-seed endpoint unavailable: ${resp.status()}`);
    }
  }

  async function openAs(page: Page, session: Session, slug: string): Promise<void> {
    await page.addInitScript(
      ({ accessToken, refreshToken, expiresIn, slug }) => {
        // Runs on every load: the first one seeds, a later token stays.
        if (localStorage.getItem("solidping_session_token")) return;
        localStorage.setItem("solidping_session_token", accessToken);
        localStorage.setItem("solidping_refresh_token", refreshToken);
        localStorage.setItem("solidping_expires_at", String(Date.now() + expiresIn * 1000));
        localStorage.setItem("solidping_expires_in", String(expiresIn));
        localStorage.setItem("solidping_org", slug);
      },
      { ...session, slug },
    );
  }

  test("the other session is ended, and asked for a code before it reaches the org again", async ({
    page,
    browser,
  }) => {
    const stamp = uniqueStamp();
    const ownerEmail = `totpses-owner-${stamp}@unknown.example`;
    const memberEmail = `totpses-member-${stamp}@unknown.example`;
    const slug = `tses-${stamp}`;

    // An org that requires two-factor authentication, and a member without it.
    await seedUser(page, ownerEmail);
    const createOrg = await page.request.post(`${API_BASE}/api/v1/orgs`, {
      headers: { Authorization: `Bearer ${(await login(page, ownerEmail)).accessToken}` },
      data: { name: `Totp Sessions ${stamp}`, slug },
    });
    expect(createOrg.status()).toBe(201);
    const owner = {
      Authorization: `Bearer ${((await createOrg.json()) as Session).accessToken}`,
    };

    await seedUser(page, memberEmail);
    const addMember = await page.request.post(`${API_BASE}/api/v1/orgs/${slug}/members`, {
      headers: owner,
      data: { email: memberEmail, role: "user" },
    });
    expect(addMember.status()).toBe(201);

    const setup = await page.request.post(`${API_BASE}/api/v1/auth/2fa/setup`, {
      headers: owner,
      data: { currentPassword: PASSWORD },
    });
    const ownerSetup = (await setup.json()) as { secret: string; setupToken: string };
    const confirm = await page.request.post(`${API_BASE}/api/v1/auth/2fa/confirm`, {
      headers: owner,
      data: { code: generateTotp(ownerSetup.secret), setupToken: ownerSetup.setupToken },
    });
    expect(confirm.status()).toBe(200);
    const requireIt = await page.request.patch(`${API_BASE}/api/v1/orgs/${slug}/settings`, {
      headers: owner,
      data: { requireTwoFactor: true },
    });
    expect(requireIt.status()).toBe(200);

    // Two password sessions of the member: this browser and another one.
    const mine = await login(page, memberEmail);
    const other = await login(page, memberEmail);

    // This one turns TOTP on, and is told what happened to the others.
    await openAs(page, mine, slug);
    await page.goto(`orgs/${slug}/checks`);
    await page.waitForURL(new RegExp(`/orgs/${slug}/account/security\\?.*enroll=required`));
    await page.getByTestId("2fa-enable-button").click();
    await page.getByTestId("2fa-current-password").fill(PASSWORD);
    await page.getByTestId("2fa-reauth-continue").click();
    const secret = await page.getByTestId("2fa-manual-secret").inputValue();
    await page.getByTestId("2fa-setup-code").fill(generateTotp(secret, -1));
    await page.getByTestId("2fa-setup-confirm").click();
    await expect(page.getByTestId("2fa-other-sessions-ended")).toContainText(
      /other sessions were signed out/i,
    );
    await page.getByTestId("2fa-recovery-saved-checkbox").click();
    await page.getByTestId("2fa-recovery-done").click();

    // It goes on, straight to where it was headed, without a second code.
    await page.waitForURL(new RegExp(`/orgs/${slug}/checks`));
    await page.reload();
    await page.waitForLoadState("networkidle");
    await expect(page).toHaveURL(new RegExp(`/orgs/${slug}/checks`));

    // The other session cannot be refreshed, and the org refuses it.
    const refresh = await page.request.post(`${API_BASE}/api/v1/auth/refresh`, {
      data: { refreshToken: other.refreshToken },
    });
    expect(refresh.status()).toBe(401);
    const checks = await page.request.get(`${API_BASE}/api/v1/orgs/${slug}/checks`, {
      headers: { Authorization: `Bearer ${other.accessToken}` },
    });
    expect(checks.status()).toBe(403);
    expect(((await checks.json()) as { code: string }).code).toBe("TWO_FACTOR_STEP_UP_REQUIRED");

    // In its browser, the security page asks for a code.
    const context = await browser.newContext();
    const otherPage = await context.newPage();
    await openAs(otherPage, other, slug);
    await otherPage.goto(`orgs/${slug}/checks`);
    await otherPage.waitForURL(new RegExp(`/orgs/${slug}/account/security\\?.*enroll=step-up`));
    const banner = otherPage.getByTestId("two-factor-step-up-banner");
    await expect(banner).toContainText(/authenticator app/i);
    await expect(otherPage.getByTestId("two-factor-step-up-button")).toHaveCount(0);

    const submit = otherPage.getByTestId("two-factor-step-up-code-submit");
    await expect(submit).toBeDisabled();
    await otherPage
      .getByTestId("two-factor-step-up-code")
      .fill(generateTotp(secret) === "000000" ? "000001" : "000000");
    await submit.click();
    await expect(otherPage.getByTestId("two-factor-step-up-error")).toContainText(/not valid/i);

    await otherPage.getByTestId("two-factor-step-up-code").fill(generateTotp(secret));
    await submit.click();
    await otherPage.waitForURL(new RegExp(`/orgs/${slug}/checks`));
    await expect(otherPage.getByTestId("two-factor-step-up-banner")).toHaveCount(0);

    await context.close();
  });
});
