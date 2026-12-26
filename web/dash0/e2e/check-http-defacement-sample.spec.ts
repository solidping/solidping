import { test, expect, API_BASE, uniqueStamp } from "./fixtures";
import { expandSection } from "./section-helpers";

// Spec 2026-12-26-02: the "Website defacement" sample of the HTTP check. It
// has no code of its own in the dashboard, so what can break is the form
// dropping or rewriting the phrases between the picker and the saved check.

const PHRASES = [
  "hacked by",
  "h4cked by",
  "hack3d by",
  "h4ck3d by",
  "defaced by",
  "pwned by",
  "0wned by",
  "own3d by",
  "greetz to",
  "you have been hacked",
  "site has been hacked",
  "hackeado por",
  "piraté par",
  "diretas oleh",
  "сайт взломан",
];

test("the website defacement sample loads its phrases and saves them", async ({
  authenticatedPage: page,
}) => {
  const login = await page.request.post(`${API_BASE}/api/v1/auth/login`, {
    data: { org: "test", email: "test@test.com", password: "test" },
  });
  const headers = {
    Authorization: `Bearer ${(await login.json()).accessToken}`,
  };

  await page.goto("orgs/test/checks/new?checkType=http");
  await expect(page.getByTestId("check-name-input")).toBeVisible();

  await page.getByTestId("check-load-template-button").click();
  await page.getByTestId("check-sample-http-website-defacement").click();

  await expect(page.getByTestId("check-name-input")).toHaveValue(
    "Website defacement",
  );
  await expect(page.getByTestId("check-url-input")).toHaveValue(
    "https://www.acme.com",
  );

  await expandSection(page, "section-advanced-trigger");
  await expect(page.getByTestId("body-assertion-editor")).toBeVisible();

  const values = page.getByTestId("body-assertion-value");
  await expect(values).toHaveCount(PHRASES.length);
  for (const [i, phrase] of PHRASES.entries()) {
    await expect(values.nth(i)).toHaveValue(phrase);
  }
  await expect(
    page.getByTestId("check-capture-failure-response-switch"),
  ).toBeChecked();

  // The slug is unique per organization: a retry needs its own.
  const stamp = uniqueStamp();
  await page.getByTestId("check-name-input").fill(`E2E Defacement ${stamp}`);
  await expandSection(page, "section-organization-trigger");
  await page.getByTestId("check-slug-input").fill(`e2e-defacement-${stamp}`);

  await page.getByTestId("check-submit-button").click();
  await page.waitForURL(/\/checks\/[0-9a-f]{8}-/, { timeout: 10000 });
  const uid = page.url().match(/\/checks\/([0-9a-f-]{36})/)![1];
  const checkUrl = `${API_BASE}/api/v1/orgs/test/checks/${uid}`;

  const resp = await page.request.get(checkUrl, { headers });
  expect(resp.status()).toBe(200);
  const { config } = await resp.json();
  expect(config.bodyAssertions).toEqual({
    type: "and",
    children: PHRASES.map((value) => ({
      type: "assertion",
      operator: "not_contains",
      value,
      ignoreCase: true,
    })),
  });
  expect(config.capture_failure_response).toBe(true);
  expect(config.url).toBe("https://www.acme.com");

  await page.request.delete(checkUrl, { headers });
});
