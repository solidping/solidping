import { test, expect, mockSloCoverage, type Page } from "./fixtures";

/**
 * Leaving a result for its check restores the view the check was left in: chart
 * period, zoom, region and filters live only in the check page's URL. A result
 * opened from anywhere else falls back to the check's default view.
 */

const FIRST = "aaaaaaaa-bbbb-cccc-dddd-000000000001";
const SECOND = "aaaaaaaa-bbbb-cccc-dddd-000000000002";
const REGION = "eu-west";

/** Stubs two results of one region, then opens a new check. Returns its path. */
async function openCheck(page: Page): Promise<string> {
  await mockSloCoverage(page);

  const result = (uid: string, minutesAgo: number) => ({
    uid,
    durationMs: 42,
    status: "up",
    region: REGION,
    periodType: "raw",
    periodStart: new Date(Date.now() - minutesAgo * 60_000).toISOString(),
  });

  await page.route("**/api/v1/orgs/*/results*", (route) =>
    route.fulfill({
      json: { data: [result(FIRST, 5), result(SECOND, 10)], pagination: { total: 2, size: 2 } },
    }),
  );
  await page.route(`**/api/v1/orgs/*/checks/*/results/${FIRST}*`, (route) =>
    route.fulfill({ json: { ...result(FIRST, 5), previousUid: SECOND } }),
  );
  await page.route(`**/api/v1/orgs/*/checks/*/results/${SECOND}*`, (route) =>
    route.fulfill({ json: { ...result(SECOND, 10), nextUid: FIRST } }),
  );

  await page.getByTestId("app-sidebar").getByRole("link", { name: "Checks" }).click();
  await page.getByTestId("new-check-button").click();
  await page.waitForURL(/\/checks\/new/);
  await page.getByTestId("check-name-input").fill(`E2E Result back ${Date.now()}`);
  await page.getByTestId("check-url-input").fill("https://example.com/result-back");
  await page.getByTestId("check-submit-button").click();
  await page.waitForURL(/\/checks\/[0-9a-f]{8}-/, { timeout: 10000 });

  return new URL(page.url()).pathname;
}

const openFirstResult = async (page: Page) => {
  await page.getByTestId(`result-row-${FIRST}`).click();
  await page.waitForURL(new RegExp(`/results/${FIRST}`));
};

const params = (page: Page) => Object.fromEntries(new URL(page.url()).searchParams);

const waitForCheck = (page: Page, path: string) =>
  page.waitForURL((url) => url.pathname === path);

test.describe("Result page: back to the check", () => {
  test("Back restores the period picked on the chart, also after previous/next and a reload", async ({
    authenticatedPage: page,
  }) => {
    const path = await openCheck(page);
    const hour = page.getByTestId("response-time-range-hour");
    await hour.click();
    await page.waitForURL(/graphPeriod=hour/);

    await openFirstResult(page);
    // The result's own URL stays free of the chart's view.
    expect(page.url()).not.toContain("graphPeriod");

    await page.getByTestId("result-nav-previous").click();
    await page.waitForURL(new RegExp(`/results/${SECOND}`));
    await page.reload();

    await page.getByTestId("result-back").click();
    await waitForCheck(page, path);
    expect(params(page)).toEqual({ graphPeriod: "hour" });
    await expect(hour).toHaveAttribute("aria-pressed", "true");

    // Back is a new entry, as before: the browser's Back returns to the result.
    await page.goBack();
    await page.waitForURL(new RegExp(`/results/${SECOND}`));
  });

  test("Back and the breadcrumb restore the zoom, region and filters, not the publish dialog", async ({
    authenticatedPage: page,
  }) => {
    const path = await openCheck(page);
    const to = Date.now();
    const view = {
      graphFrom: String(to - 1_800_000),
      graphTo: String(to),
      region: REGION,
      resultStatus: "down",
    };
    const url = `${path}?${new URLSearchParams(view).toString()}`;

    await page.goto(`${url}&created=true`);
    await openFirstResult(page);
    await page.getByTestId("result-back").click();
    await waitForCheck(page, path);
    expect(params(page)).toEqual(view);

    await openFirstResult(page);
    await page.locator(`header a[href^="${path}"]`).click();
    await waitForCheck(page, path);
    expect(params(page)).toEqual(view);
  });

  test("the chart's More details link carries the view too", async ({
    authenticatedPage: page,
  }) => {
    const path = await openCheck(page);
    await page.goto(`${path}?graphPeriod=hour&graphSelected=${FIRST}`);
    await page
      .getByTestId("pinned-result-box")
      .getByRole("link", { name: /more details/i })
      .click();
    await page.waitForURL(new RegExp(`/results/${FIRST}`));

    await page.getByTestId("result-back").click();
    await waitForCheck(page, path);
    expect(params(page)).toEqual({ graphPeriod: "hour", graphSelected: FIRST });
  });

  test("a result opened by its link goes back to the default view", async ({
    authenticatedPage: page,
  }) => {
    const path = await openCheck(page);
    await page.goto(`${path}/results/${FIRST}`);

    await page.getByTestId("result-back").click();
    await waitForCheck(page, path);
    expect(params(page)).toEqual({});
  });

  test("a result that no longer exists links back to the same view", async ({
    authenticatedPage: page,
  }) => {
    const path = await openCheck(page);
    await page.route(`**/api/v1/orgs/*/checks/*/results/${FIRST}*`, (route) =>
      route.fulfill({ status: 404, json: { title: "Not found", code: "NOT_FOUND" } }),
    );
    await page.goto(`${path}?graphPeriod=hour`);
    await openFirstResult(page);

    await page.getByTestId("not-found").getByRole("link").click();
    await waitForCheck(page, path);
    expect(params(page)).toEqual({ graphPeriod: "hour" });
  });
});
