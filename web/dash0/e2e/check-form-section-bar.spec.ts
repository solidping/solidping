import { test, expect, API_BASE, type Page } from "./fixtures";
import { expandSection } from "./section-helpers";

// The section bar of the check form (issue #1820): links to the groups of
// sections, the unsaved changes, Cancel and Save, at the top of the screen.

async function createCustomizedCheck(page: Page): Promise<string> {
  const login = await page.request.post(`${API_BASE}/api/v1/auth/login`, {
    data: { org: "test", email: "test@test.com", password: "test" },
  });
  const { accessToken } = (await login.json()) as { accessToken: string };
  const resp = await page.request.post(`${API_BASE}/api/v1/orgs/test/checks`, {
    headers: { Authorization: `Bearer ${accessToken}` },
    data: {
      name: `E2E Section bar ${Date.now()}-${Math.floor(Math.random() * 1e6)}`,
      type: "http",
      config: { url: "https://acme.com/health" },
      period: "00:10:00",
      confirmationPeriodSeconds: 300,
      flappingWindowSeconds: 7200,
    },
  });
  expect(resp.ok()).toBe(true);
  return ((await resp.json()) as { uid: string }).uid;
}

async function openEdit(page: Page): Promise<string> {
  const uid = await createCustomizedCheck(page);
  await page.goto(`orgs/test/checks/${uid}/edit`);
  await expect(page.getByTestId("form-no-changes")).toBeVisible();
  return uid;
}

/** Distance between the bottom of the bar and the top of a group. */
async function gapUnderBar(page: Page, id: string): Promise<number> {
  const bar = await page.getByTestId("form-section-bar").boundingBox();
  const group = await page.locator(`#${id}`).boundingBox();
  return (group?.y ?? 0) - ((bar?.y ?? 0) + (bar?.height ?? 0));
}

/** Goes to a group: a link of the bar, or an item of its menu on a phone. */
async function pickGroup(page: Page, name: string, id: string): Promise<void> {
  if (name === "phone") {
    await page.getByTestId("form-section-menu").click();
    await page.getByTestId(`form-section-menu-${id}`).click();
  } else {
    await page.getByTestId(`form-section-link-${id}`).click();
  }
}

async function expectCurrentGroup(page: Page, name: string, id: string, label: string): Promise<void> {
  if (name === "phone") {
    await expect(page.getByTestId("form-section-menu")).toContainText(label);
  } else {
    await expect(page.getByTestId(`form-section-link-${id}`)).toHaveAttribute("aria-current", "true");
  }
}

const viewports = [
  { name: "desktop", size: { width: 1280, height: 800 } },
  { name: "phone", size: { width: 360, height: 640 } },
];

for (const { name, size } of viewports) {
  test.describe(`Check form section bar, ${name}`, () => {
    test("scrolls to a group below the bar, and stays on screen", async ({ authenticatedPage: page }) => {
      // After the sign-in, which waits for the desktop sidebar.
      await page.setViewportSize(size);
      await openEdit(page);

      await pickGroup(page, name, "scheduling");
      await expectCurrentGroup(page, name, "scheduling", "Scheduling");
      await expect.poll(() => gapUnderBar(page, "scheduling")).toBeLessThan(20);
      expect(await gapUnderBar(page, "scheduling")).toBeGreaterThanOrEqual(0);

      // The last group is too short to reach the top: it is current all the same.
      await pickGroup(page, name, "advanced-settings");
      await expect(page.getByTestId("section-advanced-trigger")).toBeInViewport();
      await expectCurrentGroup(page, name, "advanced-settings", "Advanced");
      await expect(page.getByTestId("check-submit-button")).toBeInViewport();
      await expect(page.getByTestId("check-cancel-button")).toBeInViewport();

      // The page never scrolls sideways, whatever the width of the bar.
      expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBeLessThanOrEqual(0);
    });

    test("opens the section of the field to fix and focuses it", async ({ authenticatedPage: page }) => {
      // After the sign-in, which waits for the desktop sidebar.
      await page.setViewportSize(size);
      await openEdit(page);

      await expandSection(page, "section-organization-trigger");
      await page.getByTestId("check-slug-input").fill("ab");
      await page.getByTestId("section-organization-trigger").click();
      await expect(page.getByTestId("check-slug-input")).toBeHidden();
      await expect(
        page.getByTestId(name === "phone" ? "form-section-menu-current-error-basics" : "form-section-error-basics"),
      ).toBeVisible();

      await pickGroup(page, name, "advanced-settings");
      await page.getByTestId("form-problems-button").click();
      await expect(page.getByTestId("check-slug-input")).toBeFocused();
      await expect(page.getByTestId("check-slug-input")).toBeInViewport();
      await expectCurrentGroup(page, name, "basics", "Basics");
    });
  });
}

test("Check form section bar, phone › fits on one row", async ({ authenticatedPage: page }) => {
  await page.setViewportSize({ width: 360, height: 640 });
  await openEdit(page);
  await page.getByTestId("check-url-input").fill("https://acme.com/ready");
  await expect(page.getByTestId("form-changes-button")).toBeVisible();
  expect((await page.getByTestId("form-section-bar").boundingBox())?.height).toBeLessThan(64);

  await page.getByTestId("form-section-menu").click();
  await expect(page.getByTestId("form-section-menu-customized-incidents")).toBeVisible();
  await page.keyboard.press("Escape");

  await page.getByTestId("form-changes-button").click();
  await expect(page.getByTestId("form-change-config.url")).toContainText("https://acme.com/ready");
});

test.describe("Check form section bar, content", () => {
  test("follows the reader", async ({ authenticatedPage: page }) => {
    await openEdit(page);
    await expect(page.getByTestId("form-section-link-basics")).toHaveAttribute("aria-current", "true");

    await page.mouse.move(700, 400);
    await page.mouse.wheel(0, 20000);
    await expect(page.getByTestId("form-section-link-advanced-settings")).toHaveAttribute("aria-current", "true");
    await expect(page.getByTestId("form-section-link-basics")).not.toHaveAttribute("aria-current", "true");
  });

  test("keeps the customized sections of an existing check closed", async ({ authenticatedPage: page }) => {
    await openEdit(page);

    for (const section of ["incident-tracking", "flapping"]) {
      const trigger = page.getByTestId(`section-${section}-trigger`);
      await expect(trigger).toHaveAttribute("data-state", "closed");
      await expect(trigger.getByTestId("section-customized-badge")).toBeVisible();
    }
    await expect(page.getByTestId("section-incident-tracking-trigger")).toContainText("300");
    await expect(page.getByTestId("form-section-customized-incidents")).toBeAttached();
    await expect(page.getByTestId("form-section-customized-advanced-settings")).toHaveCount(0);
  });

  test("lists the unsaved changes, without the secrets, and saves them", async ({ authenticatedPage: page }) => {
    const uid = await openEdit(page);

    await page.getByTestId("check-url-input").fill("https://acme.com/ready");
    await expect(page.getByTestId("form-changes-button")).toHaveText("1 change", { useInnerText: true });

    await expandSection(page, "section-incident-tracking-trigger");
    await page.getByTestId("confirmation-period-input").fill("120");
    await expect(page.getByTestId("form-changes-button")).toHaveText("2 changes", { useInnerText: true });

    await expandSection(page, "section-authentication-trigger");
    await page.locator('#authentication input[type="password"]').first().fill("not-to-be-shown");

    await page.getByTestId("form-changes-button").click();
    const list = page.getByTestId("form-changes-list");
    await expect(list.getByTestId("form-change-config.url")).toContainText("https://acme.com/health");
    await expect(list.getByTestId("form-change-config.url")).toContainText("https://acme.com/ready");
    await expect(list.getByTestId("form-change-confirmationPeriod")).toContainText("300 s");
    // Typed values stay out of the session replay.
    const blocked = list.getByTestId("form-change-config.url").locator(".ph-no-capture");
    await expect(blocked).toHaveText(["https://acme.com/health", /https:\/\/acme\.com\/ready/]);
    await expect(list.getByTestId("form-change-config.password")).toBeVisible();
    await expect(list).not.toContainText("not-to-be-shown");
    await page.keyboard.press("Escape");

    // Undoing the edits by hand empties the list.
    await page.locator('#authentication input[type="password"]').first().fill("");
    await page.getByTestId("confirmation-period-input").fill("300");
    await expect(page.getByTestId("form-change-confirmationPeriod")).toHaveCount(0);

    await page.getByTestId("check-submit-button").click();
    await page.waitForURL(new RegExp(`/checks/${uid}(\\?.*)?$`), { timeout: 10000 });
  });

  test("has no list of changes on a new check", async ({ authenticatedPage: page }) => {
    await page.goto("orgs/test/checks/new?checkType=http");
    await page.getByTestId("check-name-input").fill("New check");
    await expect(page.getByTestId("form-section-bar")).toBeVisible();
    await expect(page.getByTestId("form-no-changes")).toHaveCount(0);
    await expect(page.getByTestId("form-changes-button")).toHaveCount(0);
  });
});
