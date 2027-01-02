import { test, expect, getAuthToken, API_BASE, type Page } from "./fixtures";

// Spec 2026-12-01-03: a maintenance window is published on chosen status pages
// ("Publish on status pages" multi-select + "Notify subscribers" switch), and
// each page has two maintenance horizons (days ahead / days back).
//
// Runs against the test org (test@test.com / test) in SP_RUNMODE=test.

const token = (page: Page) => getAuthToken(page);

async function seedStatusPage(
  page: Page,
  suffix: string,
): Promise<{ uid: string; slug: string }> {
  const res = await page.request.post(`${API_BASE}/api/v1/orgs/test/status-pages`, {
    headers: { Authorization: `Bearer ${await token(page)}` },
    data: {
      name: `E2E publish ${suffix}`,
      slug: `e2e-publish-${suffix}`,
      visibility: "public",
      autoPublish: false,
    },
  });
  expect(res.ok(), await res.text()).toBeTruthy();
  const body = await res.json();
  return { uid: body.uid, slug: body.slug };
}

/** Picks a check in the window form, and closes the picker. */
async function pickCheck(page: Page, checkUid: string) {
  await page.getByTestId("mw-checks-select").getByRole("button").first().click();
  await page.getByTestId(`mw-checks-select-option-${checkUid}`).click();
  await page.keyboard.press("Escape");
}

test.describe("Maintenance windows published on status pages", () => {
  test("picks a page and the detail page lists it", async ({
    authenticatedPage,
  }) => {
    const page = authenticatedPage;
    const suffix = Date.now().toString().slice(-9);
    await page.goto("orgs/test/maintenance-windows");
    await page.waitForLoadState("networkidle");
    const statusPage = await seedStatusPage(page, suffix);

    await page.goto("orgs/test/maintenance-windows/new");
    await page.waitForLoadState("networkidle");

    // Notify is disabled until a page is picked.
    const notify = page.getByTestId("maintenance-notify-subscribers");
    await expect(notify).toBeDisabled();

    const title = `e2e published ${suffix}`;
    await page.getByTestId("mw-title-input").fill(title);
    await page.getByTestId("mw-start-input").fill("2030-01-01T02:00");
    await page.getByTestId("mw-end-input").fill("2030-01-01T04:00");

    await expect(page.getByTestId("maintenance-status-pages")).toBeVisible();
    await page
      .getByTestId(`maintenance-status-page-${statusPage.slug}`)
      .click();
    await expect(notify).toBeEnabled();

    await page.getByTestId("mw-submit-button").click();
    await page.waitForURL(/\/maintenance-windows\/[^/]+$/, { timeout: 10000 });

    const published = page.getByTestId("mw-detail-published-pages");
    await expect(published).toBeVisible();
    await expect(
      page.getByTestId(`mw-detail-page-${statusPage.slug}`),
    ).toContainText(`E2E publish ${suffix}`);

    // The public payload now carries the window in its "upcoming" block's
    // sibling data only when inside the horizon; here we only assert the link
    // round-trips through the API.
    const uid = page.url().split("/").pop()!;
    const res = await page.request.get(
      `${API_BASE}/api/v1/orgs/test/maintenance-windows/${uid}`,
      { headers: { Authorization: `Bearer ${await token(page)}` } },
    );
    const body = await res.json();
    expect(body.statusPageUids).toEqual([statusPage.uid]);
  });

  // The window is created, then gets its checks, then is announced. A later step
  // that fails leaves a window behind: submitting again would make a second one.
  for (const { step, notify, toast } of [
    { step: "PUT", notify: true, toast: /announcement was not confirmed/ },
    { step: "PATCH", notify: true, toast: /announcement was not confirmed/ },
    { step: "PUT", notify: false, toast: /checks were not confirmed/ },
  ]) {
    test(`a failed ${step} (notify: ${notify}) leads to the edit page of the one window`, async ({
      authenticatedPage,
    }) => {
      const page = authenticatedPage;
      const suffix = `${Date.now().toString().slice(-9)}${step.toLowerCase()}`;
      await page.goto("orgs/test/maintenance-windows");
      await page.waitForLoadState("networkidle");
      const statusPage = await seedStatusPage(page, suffix);
      const headers = { Authorization: `Bearer ${await token(page)}` };
      const check = await page.request.post(
        `${API_BASE}/api/v1/orgs/test/checks`,
        {
          headers,
          data: {
            name: `E2E announce ${suffix}`,
            slug: `e2e-announce-${suffix}`,
            type: "http",
            config: { url: "https://example.com" },
          },
        },
      );
      expect(check.ok(), await check.text()).toBeTruthy();
      const { uid: checkUid } = await check.json();

      let posts = 0;
      let failing = true;
      await page.route(/\/api\/v1\/orgs\/test\/maintenance-windows/, (route) => {
        const method = route.request().method();
        if (method === "POST") posts++;
        if (method === step && failing) {
          failing = false;
          return route.fulfill({
            status: 503,
            contentType: "application/json",
            body: JSON.stringify({ title: "Try later", code: "UNAVAILABLE" }),
          });
        }
        return route.continue();
      });

      await page.goto("orgs/test/maintenance-windows/new");
      const title = `e2e announce ${suffix}`;
      await page.getByTestId("mw-title-input").fill(title);
      await page.getByTestId("mw-start-input").fill("2030-01-01T02:00");
      await page.getByTestId("mw-end-input").fill("2030-01-01T04:00");
      await page.getByTestId(`maintenance-status-page-${statusPage.slug}`).click();
      if (notify) await page.getByTestId("maintenance-notify-subscribers").click();
      await pickCheck(page, checkUid);
      await page.getByTestId("mw-submit-button").click();

      await page.waitForURL(/\/maintenance-windows\/[^/]+\/edit$/);
      await expect(page.locator("[data-sonner-toaster]")).toContainText(toast);
      await expect(page.getByTestId("mw-title-input")).toHaveValue(title);

      // Saving there finishes the same window.
      if (step === "PUT") await pickCheck(page, checkUid);
      if (notify) await page.getByTestId("maintenance-notify-subscribers").click();
      await page.getByTestId("mw-submit-button").click();
      await page.waitForURL(/\/maintenance-windows\/[^/]+(?<!new)$/);
      expect(posts).toBe(1);

      const list = await page.request.get(
        `${API_BASE}/api/v1/orgs/test/maintenance-windows?limit=100`,
        { headers },
      );
      const windows = (await list.json()).data.filter(
        (w: { title: string }) => w.title === title,
      );
      expect(windows).toHaveLength(1);
      expect(windows[0].notifySubscribers).toBe(notify);
      const checks = await page.request.get(
        `${API_BASE}/api/v1/orgs/test/maintenance-windows/${windows[0].uid}/checks`,
        { headers },
      );
      expect(
        (await checks.json()).data.map((c: { checkUid: string }) => c.checkUid),
      ).toEqual([checkUid]);
    });
  }

  // Issue #1877: a page with a blank name was an empty row, next to which the
  // default-page icon of the list read as a star emoji name. The API refuses
  // blank names now, so the old row is faked on the way to the browser.
  test("shows the slug of a page whose name is blank", async ({
    authenticatedPage,
  }) => {
    const page = authenticatedPage;
    const suffix = Date.now().toString().slice(-9);
    const statusPage = await seedStatusPage(page, suffix);
    const headers = { Authorization: `Bearer ${await token(page)}` };
    const pageUrl = `${API_BASE}/api/v1/orgs/test/status-pages/${statusPage.uid}`;

    const refused = await page.request.patch(pageUrl, {
      headers,
      data: { name: " " },
    });
    expect(refused.status()).toBe(422);

    await page.route(/\/api\/v1\/orgs\/test\/status-pages(\?.*)?$/, async (route) => {
      const response = await route.fetch();
      const body = await response.json();
      for (const row of body.data) {
        if (row.uid === statusPage.uid) row.name = "";
      }
      await route.fulfill({ response, json: body });
    });

    await page.goto("orgs/test/maintenance-windows/new");
    await expect(
      page.locator(`label[for="mw-page-${statusPage.uid}"]`),
    ).toHaveText(statusPage.slug);

    await page.goto("orgs/test/status-pages");
    await expect(
      page.getByRole("link", { name: statusPage.slug, exact: true }),
    ).toBeVisible();

    await page.request.delete(pageUrl, { headers });
  });

  test("sets the page's maintenance horizons", async ({ authenticatedPage }) => {
    const page = authenticatedPage;
    const suffix = Date.now().toString().slice(-9);
    await page.goto("orgs/test/maintenance-windows");
    await page.waitForLoadState("networkidle");
    const statusPage = await seedStatusPage(page, `h${suffix}`);

    await page.goto(`orgs/test/status-pages/${statusPage.uid}/edit`);
    await page.waitForLoadState("networkidle");

    const upcoming = page.getByTestId("status-page-maintenance-upcoming-days");
    const past = page.getByTestId("status-page-maintenance-past-days");
    await expect(upcoming).toHaveValue("7");
    await expect(past).toHaveValue("7");

    await upcoming.fill("0");
    await past.fill("30");
    await page.getByTestId("status-page-form-submit").click();
    await page.waitForURL(/\/status-pages\/[^/]+$/, { timeout: 10000 });

    const res = await page.request.get(
      `${API_BASE}/api/v1/orgs/test/status-pages/${statusPage.uid}`,
      { headers: { Authorization: `Bearer ${await token(page)}` } },
    );
    const body = await res.json();
    expect(body.maintenanceUpcomingDays).toBe(0);
    expect(body.maintenancePastDays).toBe(30);
  });
});
