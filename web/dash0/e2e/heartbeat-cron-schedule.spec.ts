import { API_BASE, expect, getAuthToken, test, uniqueStamp, type Page } from "./fixtures";

// Spec 2027-01-01-07: a heartbeat expects its job at the times of a cron
// expression. The form shows the next occurrences and the error of the server,
// and the check page what the heartbeat waits for, on a desktop and a phone.

const viewports = { desktop: { width: 1280, height: 900 }, phone: { width: 375, height: 812 } };

interface CreatedCheck {
  uid: string;
  config: { token: string };
}

async function api(page: Page) {
  const headers = { Authorization: `Bearer ${await getAuthToken(page)}` };
  return {
    create: async (data: Record<string, unknown>): Promise<CreatedCheck> => {
      const response = await page.request.post(`${API_BASE}/api/v1/orgs/test/checks`, {
        headers,
        data: { name: `E2E Heartbeat ${uniqueStamp()}`, type: "heartbeat", config: {}, ...data },
      });
      expect(response.ok(), await response.text()).toBe(true);
      return (await response.json()) as CreatedCheck;
    },
    read: async (uid: string) => {
      const response = await page.request.get(`${API_BASE}/api/v1/orgs/test/checks/${uid}`, { headers });
      return (await response.json()) as Record<string, unknown>;
    },
    signal: async (check: CreatedCheck, status = "up") => {
      const response = await page.request.post(
        `${API_BASE}/api/v1/heartbeat/test/${check.uid}?token=${check.config.token}&status=${status}`,
      );
      expect(response.ok(), await response.text()).toBe(true);
    },
  };
}

/** Nothing of the page is wider than the screen. */
async function expectNoSidewaysScroll(page: Page) {
  const overflow = await page.evaluate(
    () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
  );
  expect(overflow).toBeLessThanOrEqual(0);
}

for (const [device, viewport] of Object.entries(viewports)) {
  test.describe(`heartbeat schedule on a ${device}`, () => {
    test.beforeEach(({ authenticatedPage: page }) => page.setViewportSize(viewport));

    test("creates a heartbeat at the times of a cron, then goes back to an interval", async ({
      authenticatedPage: page,
    }) => {
      const { read } = await api(page);

      await page.goto("orgs/test/checks/new");
      await page.getByTestId("check-type-select").click();
      await page.getByRole("option", { name: /Heartbeat/i }).click();
      await page.getByTestId("check-name-input").fill(`E2E Cron ${uniqueStamp()}`);

      // At an interval, nothing is proposed.
      await expect(page.getByTestId("check-period-input")).toBeVisible();
      await expect(page.getByTestId("heartbeat-grace-input")).toHaveValue("");

      await page.getByTestId("heartbeat-mode-cron").click();
      await expect(page.getByTestId("check-period-input")).toBeHidden();
      const browserTimezone = await page.evaluate(() => Intl.DateTimeFormat().resolvedOptions().timeZone);
      await expect(page.getByTestId("heartbeat-timezone-select")).toContainText(browserTimezone);
      await expect(page.getByTestId("heartbeat-occurrence")).toHaveCount(5);
      await expect(page.getByTestId("heartbeat-grace-input")).toHaveValue("30");
      await expect(page.getByTestId("heartbeat-max-run-input")).toHaveValue("1");

      // Half the shortest time between two occurrences when that is less.
      await page.getByTestId("heartbeat-cron-input").fill("*/10 * * * *");
      await expect(page.getByTestId("heartbeat-grace-input")).toHaveValue("5");

      // The errors are under the fields, and the occurrences leave.
      await page.getByTestId("heartbeat-cron-input").fill("15 25 * * *");
      await expect(page.getByTestId("heartbeat-cron-error")).toContainText("hour");
      await expect(page.getByTestId("heartbeat-occurrence")).toHaveCount(0);

      await page.getByTestId("heartbeat-cron-preset-weekdays").click();
      await expect(page.getByTestId("heartbeat-cron-input")).toHaveValue("0 3 * * 1-5");
      await expect(page.getByTestId("heartbeat-cron-error")).toBeHidden();
      await page.getByTestId("heartbeat-grace-input").fill("3000");
      await expect(page.getByTestId("heartbeat-grace-error")).toBeVisible();
      await page.getByTestId("heartbeat-grace-input").fill("45");
      await expect(page.getByTestId("heartbeat-grace-error")).toBeHidden();
      await expect(page.getByTestId("heartbeat-occurrence").first()).toContainText("03:45");
      await expectNoSidewaysScroll(page);

      // No confirmation nor recovery period: one sentence instead.
      await page.getByTestId("section-incident-tracking-trigger").click();
      await expect(page.getByTestId("heartbeat-incident-note")).toBeVisible();
      await expect(page.getByTestId("confirmation-period-input")).toHaveCount(0);

      await page.getByTestId("check-submit-button").click();
      await page.waitForURL(/\/checks\/[0-9a-f]{8}-/);
      const uid = /\/checks\/([0-9a-f-]{36})/.exec(page.url())![1];
      expect(await read(uid)).toMatchObject({
        schedule: { cron: "0 3 * * 1-5", timezone: browserTimezone },
        graceSeconds: 2700,
        maxRunSeconds: 3600,
      });

      await expect(page.getByTestId("check-schedule").filter({ visible: true }).first()).toContainText("0 3 * * 1-5");
      await expect(page.getByTestId("heartbeat-status-card")).toHaveAttribute("data-phase", "waiting");
      await expect(page.getByTestId("heartbeat-expected-at")).toContainText("03:00");
      await expect(page.getByTestId("heartbeat-alert-at")).toContainText("03:45");
      await expect(page.getByTestId("summary-last-checked")).toBeVisible();
      await expectNoSidewaysScroll(page);

      // Back to an interval, with the periods of a new check.
      await page.goto(`orgs/test/checks/${uid}/edit`);
      await expect(page.getByTestId("heartbeat-cron-input")).toHaveValue("0 3 * * 1-5");
      await page.getByTestId("heartbeat-mode-interval").click();
      await page.getByTestId("heartbeat-grace-input").fill("");
      await page.getByTestId("heartbeat-max-run-input").fill("");
      await page.getByTestId("check-period-input").fill("2");
      const patch = page.waitForResponse((r) => r.request().method() === "PATCH" && r.url().includes(`/checks/${uid}`));
      await page.getByTestId("check-submit-button").click();
      expect((await patch).ok()).toBe(true);
      const plain = await read(uid);
      expect(plain.schedule).toBeUndefined();
      expect(plain.graceSeconds).toBeUndefined();
      expect(plain.confirmationPeriodSeconds).toBeGreaterThan(0);
    });

    test("shows the run in progress, the late signal and the missing one", async ({ authenticatedPage: page }) => {
      // Two intervals of 10 s have to pass.
      test.setTimeout(90_000);
      const { create, signal } = await api(page);
      const card = page.getByTestId("heartbeat-status-card");

      const running = await create({ schedule: { cron: "@daily", timezone: "UTC" }, maxRunSeconds: 3600 });
      await signal(running, "running");
      await page.goto(`orgs/test/checks/${running.uid}`);
      await expect(card).toHaveAttribute("data-phase", "running");
      await expect(page.getByTestId("heartbeat-running-since")).toBeVisible();
      await expect(page.getByTestId("heartbeat-running-until")).toBeVisible();
      await expectNoSidewaysScroll(page);

      const late = await create({ period: "00:00:10", graceSeconds: 3600 });
      await signal(late);
      await page.goto(`orgs/test/checks/${late.uid}`);
      await expect(page.getByTestId("heartbeat-late-badge")).toBeVisible({ timeout: 30_000 });
      await expect(page.getByTestId("summary-last-checked")).not.toContainText("Never");
      await expectNoSidewaysScroll(page);

      const missing = await create({ period: "00:00:10", graceSeconds: 1 });
      await signal(missing);
      await page.goto(`orgs/test/checks/${missing.uid}`);
      await expect(page.getByTestId("summary-status-label")).toContainText("down", { timeout: 60_000 });
      await expect(page.getByTestId("heartbeat-expected-at")).toBeVisible();

      // At a regular interval without a grace time, no time for the alert.
      const plain = await create({ period: "01:00:00" });
      await signal(plain);
      await page.goto(`orgs/test/checks/${plain.uid}`);
      await expect(page.getByTestId("heartbeat-expected-at")).toBeVisible();
      await expect(page.getByTestId("heartbeat-alert-at")).toHaveCount(0);
      await expect(page.getByTestId("results-expected-head")).toHaveCount(0);
    });
  });
}

test("the results of a cron say when each signal was expected", async ({ authenticatedPage: page }) => {
  const { create, signal } = await api(page);
  const check = await create({ schedule: { cron: "15 3 * * *", timezone: "Europe/Paris" } });
  await signal(check);

  // A new check expects its first signal an hour later at the soonest: the
  // occurrence this one answers is written into the response.
  await page.route("**/api/v1/orgs/test/results?*", async (route) => {
    const response = await route.fetch();
    const body = (await response.json()) as { data: { output?: Record<string, unknown> }[] };
    for (const row of body.data) row.output = { ...row.output, expectedAt: "2027-01-04T02:15:00Z" };
    await route.fulfill({ response, json: body });
  });

  await page.goto(`orgs/test/checks/${check.uid}`);
  await expect(page.getByTestId("results-expected-head")).toBeVisible();
  await expect(page.locator('[data-testid^="result-expected-"]').first()).toContainText("03:15");
});
