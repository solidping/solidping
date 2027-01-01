import { test, expect, type Page, type Route } from "@playwright/test";
import { API_BASE as BASE, STATUS_BASE } from "./fixtures";

/**
 * Following chosen components of a status page (spec 2027-01-01-07).
 *
 * The API is mocked, as in password-unlock.spec.ts: a signed manage link only
 * leaves the server by email, and an expired one cannot be made on purpose.
 * The server's half (signature, 410, 404, which message reaches whom) is pinned
 * in Go by server/internal/handlers/statussubscribers/components_test.go.
 */
const ORG = "e2e-follow";
const SLUG = "follow";
const PAGE_UID = "33333333-3333-3333-3333-333333333333";
const API_UID = "44444444-4444-4444-4444-444444444441";
const DASHBOARD_UID = "44444444-4444-4444-4444-444444444442";
const PAYMENTS_UID = "44444444-4444-4444-4444-444444444443";

const component = (uid: string, name: string, position: number) => ({
  uid,
  publicName: name,
  position,
  check: { name, type: "http", status: "up" },
});

const SERVICES = {
  uid: "55555555-5555-5555-5555-555555555551",
  name: "Services",
  slug: "services",
  position: 1,
  resources: [
    component(API_UID, "API", 1),
    component(DASHBOARD_UID, "Dashboard", 2),
  ],
};
const PARTNERS = {
  uid: "55555555-5555-5555-5555-555555555552",
  name: "Partners",
  slug: "partners",
  position: 2,
  resources: [component(PAYMENTS_UID, "Payments", 1)],
};

const json = (route: Route, status: number, body: unknown) =>
  route.fulfill({
    status,
    contentType: "application/json",
    body: JSON.stringify(body),
  });

async function mockPage(
  page: Page,
  options: { sections?: object[]; language?: string; locked?: boolean } = {},
) {
  const state = { locked: options.locked ?? false };

  await page.route(
    `**/api/v1/status-pages/${ORG}/${SLUG}/unlock`,
    async (route) => {
      state.locked = false;
      await route.fulfill({ status: 204 });
    },
  );
  await page.route(`**/api/v1/status-pages/${ORG}/${SLUG}?*`, (route) =>
    state.locked
      ? json(route, 401, { title: "Locked", code: "STATUS_PAGE_LOCKED" })
      : json(route, 200, {
          uid: PAGE_UID,
          name: "Acme Status",
          slug: SLUG,
          visibility: "public",
          isDefault: false,
          enabled: true,
          showAvailability: false,
          showResponseTime: false,
          historyDays: 7,
          historyPeriod: "7d",
          language: options.language,
          overallStatus: "operational",
          sections: options.sections ?? [SERVICES, PARTNERS],
          availabilityThresholds: { thresholdUp: 99.9, thresholdDegraded: 99 },
        }),
  );
}

/** Records the subscriptions the form sends. */
async function mockSubscribe(page: Page): Promise<unknown[]> {
  const sent: unknown[] = [];
  await page.route(
    `**/api/v1/orgs/${ORG}/status-pages/${PAGE_UID}/subscribers`,
    (route) => {
      sent.push(route.request().postDataJSON());
      return json(route, 202, { data: { status: "pending_confirmation" } });
    },
  );
  return sent;
}

/** Serves one subscription to the manage link, and records what is saved. */
async function mockManage(
  page: Page,
  componentUids: string[] | null,
): Promise<unknown[]> {
  const saved: unknown[] = [];
  let current = componentUids;

  await page.route("**/api/v1/public/status-subscribers/manage?*", (route) => {
    expect(new URL(route.request().url()).searchParams.get("token")).toBe(
      "signed.token",
    );
    if (route.request().method() === "PATCH") {
      const body = route.request().postDataJSON();
      saved.push(body);
      current = body.componentUids;
    }
    return json(route, 200, {
      data: {
        email: "a***@acme.com",
        statusPageUid: PAGE_UID,
        componentUids: current,
      },
    });
  });
  return saved;
}

const pageUrl = `${BASE}${STATUS_BASE}/${ORG}/${SLUG}`;
const manageUrl = `${pageUrl}/subscription?token=signed.token`;

for (const [device, viewport] of Object.entries({
  phone: { width: 375, height: 740 },
  desktop: { width: 1280, height: 800 },
})) {
  test.describe(`on a ${device}`, () => {
    test.use({ viewport });

    test("subscribes to two components", async ({ page }) => {
      await mockPage(page);
      const sent = await mockSubscribe(page);
      await page.goto(pageUrl);

      const submit = page.getByTestId("subscribe-submit");
      await expect(page.getByTestId("component-choice-page")).toBeChecked();
      await page.getByTestId("subscribe-email").fill("alice@acme.com");

      await page.getByTestId("component-choice-components").check();
      await expect(submit).toBeDisabled();
      await expect(page.getByTestId("component-choice-required")).toHaveText(
        "Choose at least one component",
      );
      await expect(
        page.getByText("Components added later are not followed."),
      ).toBeVisible();

      // The section ticks its components; one is unticked, another ticked.
      const section = page.getByTestId(
        `component-choice-section-${SERVICES.uid}`,
      );
      await section.check();
      await expect(
        page.getByTestId(`component-choice-option-${DASHBOARD_UID}`),
      ).toBeChecked();
      await page
        .getByTestId(`component-choice-option-${DASHBOARD_UID}`)
        .uncheck();
      await expect(section).not.toBeChecked();
      await page.getByTestId(`component-choice-option-${PAYMENTS_UID}`).check();

      // Nothing overflows sideways.
      const overflow = await page.evaluate(
        () =>
          document.documentElement.scrollWidth -
          document.documentElement.clientWidth,
      );
      expect(overflow).toBeLessThanOrEqual(0);
      await page.getByTestId("component-choice").scrollIntoViewIfNeeded();
      await page.screenshot({
        path: `test-results/screenshots/subscribe-components-${device}.png`,
      });

      await submit.click();
      await expect(page.getByText(/Check your inbox/i)).toBeVisible();
      expect(sent).toEqual([
        { email: "alice@acme.com", componentUids: [API_UID, PAYMENTS_UID] },
      ]);
    });

    test("changes the choice from the link", async ({ page }) => {
      await mockPage(page);
      const saved = await mockManage(page, [API_UID]);
      await page.goto(manageUrl);

      await expect(page.getByTestId("subscription-email")).toHaveText(
        "a***@acme.com",
      );
      const api = page.getByTestId(`component-choice-option-${API_UID}`);
      await expect(api).toBeChecked();
      expect(saved, "opening the link changes nothing").toEqual([]);

      await page
        .getByTestId(`component-choice-option-${DASHBOARD_UID}`)
        .check();
      await api.uncheck();
      await page.screenshot({
        path: `test-results/screenshots/manage-subscription-${device}.png`,
      });
      await page.getByTestId("subscription-save").click();
      await expect(page.getByTestId("subscription-saved")).toHaveText("Saved");
      expect(saved).toEqual([{ componentUids: [DASHBOARD_UID] }]);

      await page.getByTestId("component-choice-page").check();
      await expect(page.getByTestId("subscription-saved")).toHaveText("");
      await page.getByTestId("subscription-save").click();
      await expect(page.getByTestId("subscription-saved")).toHaveText("Saved");
      expect(saved[1]).toEqual({ componentUids: null });

      await expect(
        page.getByTestId("subscription-unsubscribe"),
      ).toHaveAttribute(
        "href",
        "/api/v1/public/status-subscribers/unsubscribe?token=signed.token",
      );
    });
  });
}

test("the whole page needs no extra step", async ({ page }) => {
  await mockPage(page);
  const sent = await mockSubscribe(page);
  await page.goto(pageUrl);

  await page.getByTestId("subscribe-email").fill("bob@acme.com");
  await page.getByTestId("subscribe-submit").click();
  await expect(page.getByText(/Check your inbox/i)).toBeVisible();
  expect(sent).toEqual([{ email: "bob@acme.com", componentUids: null }]);
});

test("a page with one component offers no choice", async ({ page }) => {
  await mockPage(page, { sections: [PARTNERS] });
  const sent = await mockSubscribe(page);
  await page.goto(pageUrl);

  await expect(page.getByTestId("subscribe-email")).toBeVisible();
  await expect(page.getByTestId("component-choice")).toHaveCount(0);
  await page.getByTestId("subscribe-email").fill("carol@acme.com");
  await page.getByTestId("subscribe-submit").click();
  await expect(page.getByText(/Check your inbox/i)).toBeVisible();
  expect(sent).toEqual([{ email: "carol@acme.com", componentUids: null }]);
});

test("a subscription that follows nothing says so", async ({ page }) => {
  await mockPage(page);
  await mockManage(page, []);
  await page.goto(manageUrl);

  await expect(page.getByTestId("subscription-follows-nothing")).toContainText(
    "only get general announcements",
  );
  await expect(page.getByTestId("subscription-save")).toBeDisabled();

  await page.getByTestId(`component-choice-option-${API_UID}`).check();
  await page.getByTestId("subscription-save").click();
  await expect(page.getByTestId("subscription-follows-nothing")).toHaveCount(0);
});

test("a choice that cannot be saved stays on screen", async ({ page }) => {
  await mockPage(page);
  await page.route("**/api/v1/public/status-subscribers/manage?*", (route) =>
    route.request().method() === "PATCH"
      ? json(route, 422, { title: "Invalid", code: "VALIDATION_ERROR" })
      : json(route, 200, {
          data: {
            email: "a***@acme.com",
            statusPageUid: PAGE_UID,
            componentUids: null,
          },
        }),
  );
  await page.goto(manageUrl);

  await page.getByTestId("component-choice-components").check();
  await page.getByTestId(`component-choice-option-${API_UID}`).check();
  await page.getByTestId("subscription-save").click();
  await expect(page.getByTestId("subscription-save-error")).toBeVisible();
  await expect(
    page.getByTestId(`component-choice-option-${API_UID}`),
  ).toBeChecked();
});

test("an expired link offers a fresh one", async ({ page }) => {
  await mockPage(page, { language: "fr" });
  await page.route("**/api/v1/public/status-subscribers/manage?*", (route) =>
    json(route, 410, { title: "Gone", code: "SUBSCRIPTION_LINK_EXPIRED" }),
  );
  const forms: (string | null)[] = [];
  await page.route(
    "**/api/v1/public/status-subscribers/unsubscribe/fresh-link",
    (route) => {
      forms.push(route.request().postData());
      // The first one fails: the offer stays.
      return route.fulfill({
        status: forms.length === 1 ? 503 : 200,
        contentType: "text/html",
        body: "<p>ok</p>",
      });
    },
  );
  await page.goto(manageUrl);

  // In the language of the page.
  const expired = page.getByTestId("subscription-expired");
  await expect(expired).toContainText("Ce lien a expiré");
  await page.getByTestId("subscription-send-fresh-link").click();
  await expect(expired.getByRole("alert")).toBeVisible();

  await page.getByTestId("subscription-send-fresh-link").click();
  await expect(page.getByTestId("subscription-fresh-link-sent")).toBeVisible();
  expect(forms).toEqual(["token=signed.token", "token=signed.token"]);
});

test("a link that is not valid says so", async ({ page }) => {
  await mockPage(page);
  await page.route("**/api/v1/public/status-subscribers/manage?*", (route) =>
    json(route, 404, { title: "Not found", code: "NOT_FOUND" }),
  );
  await page.goto(manageUrl);
  await expect(page.getByTestId("subscription-invalid")).toBeVisible();

  await page.goto(`${pageUrl}/subscription`);
  await expect(page.getByTestId("subscription-invalid")).toBeVisible();
});

test("a locked page is unlocked before the choice, not to unsubscribe", async ({
  page,
}) => {
  await mockPage(page, { locked: true });
  await mockManage(page, [API_UID]);
  await page.goto(manageUrl);

  await expect(page.getByTestId("status-page-password-input")).toBeVisible();
  await expect(page.getByTestId("subscription-unsubscribe")).toBeVisible();
  await expect(page.locator("body")).not.toContainText("API");

  await page.getByTestId("status-page-password-input").fill("sesame");
  await page.getByTestId("status-page-unlock-submit").click();
  await expect(
    page.getByTestId(`component-choice-option-${API_UID}`),
  ).toBeChecked();
});

test("a custom domain serves the same page, never indexed", async ({
  page,
  request,
}) => {
  await mockPage(page);
  await mockManage(page, [API_UID]);

  // The server stamps the page of the host into the shell. Its own host has no
  // /subscription, so the shell comes from the status base path.
  const shell = await request.get(manageUrl);
  expect(shell.headers()["x-robots-tag"]).toBe("noindex");
  const html = (await shell.text()).replace(
    "<head>",
    `<head><meta name="sp-page" content="${ORG}/${SLUG}">`,
  );
  const url = `${BASE}/subscription?token=signed.token`;
  await page.route(url, (route) =>
    route.fulfill({ contentType: "text/html", body: html }),
  );
  await page.goto(url);
  await expect(page.getByTestId("subscription-form")).toBeVisible();
});
