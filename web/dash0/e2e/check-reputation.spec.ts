import { test, expect, API_BASE, type Page } from "./fixtures";

// Site reputation check: the API key is a secret. It is never echoed back, the
// edit form only shows that one is stored, and saving keeps it. The server of
// this suite is self-hosted, so the VirusTotal choice is offered.

const apiKey = "e2e-not-a-real-key";

async function getAuthToken(page: Page): Promise<string> {
  const resp = await page.request.post(`${API_BASE}/api/v1/auth/login`, {
    data: { org: "test", email: "test@test.com", password: "test" },
  });
  return (await resp.json()).accessToken;
}

async function getCheck(page: Page, token: string, uid: string) {
  const resp = await page.request.get(`${API_BASE}/api/v1/orgs/test/checks/${uid}`, {
    headers: { Authorization: `Bearer ${token}` },
  });
  expect(resp.status()).toBe(200);
  return await resp.json();
}

test.describe("Site reputation check", () => {
  test("creates, reopens without echoing the key, and keeps it on save", async ({
    authenticatedPage,
  }) => {
    const page = authenticatedPage;
    const token = await getAuthToken(page);

    await page.goto("orgs/test/checks/new?checkType=reputation");
    await expect(page.getByTestId("check-name-input")).toBeVisible();
    await expect(page.getByTestId("reputation-google-notice")).toBeVisible();

    await page.getByTestId("check-name-input").fill(`E2E reputation ${Date.now()}`);
    await page.getByTestId("reputation-url-input").fill("example.com");
    await page.getByTestId("reputation-api-key-input").fill(apiKey);
    await page.getByTestId("check-submit-button").click();
    await page.waitForURL(/\/checks\/[0-9a-f]{8}-/, { timeout: 10000 });
    const uid = page.url().match(/\/checks\/([0-9a-f-]{36})/)![1];

    const created = await getCheck(page, token, uid);
    expect(created.config.url).toBe("https://example.com/");
    expect(created.config).not.toHaveProperty("apiKey");
    expect(created.configPrivateKeys).toContain("apiKey");
    expect(created.confirmationPeriodSeconds).toBe(0);

    await page.goto(`orgs/test/checks/${uid}/edit`);
    const keyInput = page.getByTestId("reputation-api-key-input");
    await expect(keyInput).toHaveValue("");
    await expect(keyInput).toHaveAttribute("placeholder", "••••••••");

    // VirusTotal warns about its terms, and needs a key of its own.
    await page.getByTestId("reputation-provider-select").click();
    await page.getByRole("option", { name: "VirusTotal" }).click();
    await expect(page.getByTestId("reputation-virustotal-notice")).toBeVisible();
    await expect(keyInput).toHaveAttribute("placeholder", "");
    await page.getByTestId("reputation-provider-select").click();
    await page.getByRole("option", { name: "Google Web Risk" }).click();

    await page.getByTestId("reputation-url-input").fill("https://example.com/blog");
    await page.getByTestId("check-submit-button").click();
    await page.waitForURL(/\/checks\/[0-9a-f-]{36}(\?.*)?$/, { timeout: 10000 });
    await page.waitForLoadState("networkidle");

    const edited = await getCheck(page, token, uid);
    expect(edited.config.url).toBe("https://example.com/blog");
    expect(edited.config).not.toHaveProperty("apiKey");
    expect(edited.configPrivateKeys).toContain("apiKey");

    await page.request.delete(`${API_BASE}/api/v1/orgs/test/checks/${uid}`, {
      headers: { Authorization: `Bearer ${token}` },
    });
  });
});
