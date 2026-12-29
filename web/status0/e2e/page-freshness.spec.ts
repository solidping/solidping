import { test, expect, type Page } from "@playwright/test";
import { API_BASE as BASE, STATUS_BASE } from "./fixtures";

/**
 * The text to the right of the page title that says how old the data on screen
 * is, and when the page refreshes next. The API is mocked, so a refresh can be made to
 * fail, and the clock is Playwright's, so nothing waits for a real interval.
 */
const ORG = "e2e-page-freshness";
const SLUG = "page-freshness";
const T0 = new Date("2026-01-05T09:41:07Z");

function payload(refreshIntervalSeconds: number) {
  return {
    uid: "11111111-2222-3333-4444-555555555555",
    name: "Freshness Test",
    slug: SLUG,
    visibility: "public",
    isDefault: false,
    enabled: true,
    showAvailability: false,
    showResponseTime: false,
    historyDays: 0,
    historyPeriod: "24h",
    availabilityThresholds: { thresholdUp: 99.9, thresholdDegraded: 99 },
    overallStatus: "operational",
    refreshIntervalSeconds,
    sections: [],
  };
}

/** Serves the page; `server.up = false` makes every later read fail. */
async function openPage(page: Page, refreshIntervalSeconds: number) {
  const server = { up: true, reads: 0 };

  await page.route(`**/api/v1/status-pages/${ORG}/${SLUG}?*`, (route) => {
    server.reads += 1;
    return server.up
      ? route.fulfill({
          status: 200,
          contentType: "application/json",
          body: JSON.stringify(payload(refreshIntervalSeconds)),
        })
      : route.fulfill({ status: 503, body: "" });
  });

  await page.clock.install({ time: T0 });
  await page.goto(`${BASE}${STATUS_BASE}/${ORG}/${SLUG}?lang=en`);
  await expect(page.getByTestId("overall-status-badge")).toBeVisible();

  return server;
}

test.use({ timezoneId: "UTC", locale: "en-US" });

test.describe("Status page freshness", () => {
  test("shows the time of the last read and counts down to the next", async ({
    page,
  }) => {
    const server = await openPage(page, 60);
    const updated = page.getByTestId("page-last-updated");
    const next = page.getByTestId("page-next-refresh");

    await expect(updated).toContainText("Last updated: 9:41:");
    await expect(next).toHaveText(/^Next refresh in 0:[45]\d$/);

    await page.clock.runFor(20_000);
    await expect(next).toHaveText(/^Next refresh in 0:[23]\d$/);
    await expect(updated).toContainText("Last updated: 9:41:");

    // The interval passes: a new read, a new time, a full countdown again.
    const before = server.reads;
    await page.clock.runFor(45_000);
    await expect.poll(() => server.reads).toBeGreaterThan(before);
    await expect(updated).toContainText("Last updated: 9:42:");
    await expect(page.getByTestId("page-freshness")).toHaveAttribute(
      "data-refresh-failed",
      "false",
    );
  });

  test("says since when it has no answer, then recovers", async ({ page }) => {
    const server = await openPage(page, 15);
    const line = page.getByTestId("page-freshness");
    const updated = page.getByTestId("page-last-updated");
    await expect(updated).toContainText("Last updated: 9:41:");

    server.up = false;
    // One interval, plus the delay before the single retry.
    await page.clock.runFor(25_000);
    await expect(line).toHaveAttribute("data-refresh-failed", "true");
    await expect(updated).toContainText("No update received since 9:41:");
    // The last known status stays on screen, and the page keeps trying.
    await expect(page.getByTestId("overall-status-badge")).toBeVisible();
    await expect(page.getByTestId("page-next-refresh")).toBeVisible();

    server.up = true;
    await page.clock.runFor(20_000);
    await expect(line).toHaveAttribute("data-refresh-failed", "false");
    await expect(updated).toContainText("Last updated: 9:4");
  });

  test("no countdown when automatic refresh is off", async ({ page }) => {
    await openPage(page, 0);

    await expect(page.getByTestId("page-last-updated")).toContainText(
      "Last updated: 9:41:",
    );
    await expect(page.getByTestId("page-next-refresh")).toHaveCount(0);
  });

  for (const width of [390, 1280]) {
    test(`sits beside the title and takes no height at ${width}px`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 800 });
      await openPage(page, 60);

      const title = page.locator(".sp-page-title");
      const line = page.getByTestId("page-freshness");
      const banner = page.getByTestId("overall-status-banner");
      await expect(page.getByTestId("page-next-refresh")).toBeVisible();
      const [t, l, before] = await Promise.all([
        title.boundingBox(),
        line.boundingBox(),
        banner.boundingBox(),
      ]);
      expect(l!.x).toBeGreaterThanOrEqual(t!.x + t!.width);
      expect(l!.y).toBeGreaterThanOrEqual(t!.y);

      await page.addStyleTag({
        content: ".sp-last-updated { display: none; }",
      });
      await expect(line).toBeHidden();
      expect((await banner.boundingBox())!.y).toBe(before!.y);
    });
  }

  test("fits a phone screen", async ({ page }) => {
    await page.setViewportSize({ width: 320, height: 640 });
    await openPage(page, 300);

    await expect(page.getByTestId("page-next-refresh")).toHaveText(
      /^Next refresh in 4:5\d$/,
    );
    const overflow = await page.evaluate(
      () =>
        document.documentElement.scrollWidth -
        document.documentElement.clientWidth,
    );
    expect(overflow).toBeLessThanOrEqual(0);
  });
});
