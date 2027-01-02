import { test, expect, API_BASE, getAuthToken, uniqueStamp, type Page } from "./fixtures";

// What a webhook or Slack delivery of a status page follows (spec
// 2027-01-01-07): the list, the add form, the edit page, and no edit for an
// email subscription, which only its subscriber changes.

interface SeededPage {
  uid: string;
  subscribers: string;
  auth: { Authorization: string };
  components: Record<string, string>;
}

/** A page with one section that shows one component per name. */
async function seedPage(page: Page, names: string[]): Promise<SeededPage> {
  const auth = { Authorization: `Bearer ${await getAuthToken(page)}` };
  const org = `${API_BASE}/api/v1/orgs/test`;
  const stamp = uniqueStamp();
  const post = async (url: string, data: object) => {
    const resp = await page.request.post(url, { headers: auth, data });
    expect(resp.status(), await resp.text()).toBe(201);
    return (await resp.json()) as { uid: string };
  };

  const { uid } = await post(`${org}/status-pages`, {
    name: `Follow ${stamp}`,
    slug: `follow-${stamp}`,
  });
  // A new page may come with sections of its own.
  const section = await post(`${org}/status-pages/${uid}/sections`, {
    name: "Services",
    slug: `services-${stamp}`,
  });

  const components: Record<string, string> = {};
  for (const name of names) {
    const check = await post(`${org}/checks`, {
      name: `${name} ${stamp}`,
      type: "http",
      enabled: false,
      config: { url: "https://acme.example/" },
    });
    const resource = await post(
      `${org}/status-pages/${uid}/sections/${section.uid}/resources`,
      { checkUid: check.uid, publicName: name },
    );
    components[name] = resource.uid;
  }

  return {
    uid,
    subscribers: `${org}/status-pages/${uid}/subscribers`,
    auth,
    components,
  };
}

async function listed(page: Page, seeded: SeededPage) {
  const resp = await page.request.get(seeded.subscribers, {
    headers: seeded.auth,
  });
  return (
    (await resp.json()) as {
      data: { uid: string; channel: string; componentUids: string[] | null }[];
    }
  ).data;
}

test.describe("Status page subscribers: followed components", () => {
  test("add a filtered webhook, edit it, and leave email rows alone", async ({
    authenticatedPage: page,
  }) => {
    const seeded = await seedPage(page, ["API", "Dashboard", "Payments"]);
    const { API, Dashboard, Payments } = seeded.components;

    const subscribed = await page.request.post(seeded.subscribers, {
      data: { email: `follow-${uniqueStamp()}@acme.example`, componentUids: [API] },
    });
    expect(subscribed.status()).toBe(202);

    await page.goto(`orgs/test/status-pages/${seeded.uid}/edit`);
    const rows = page.getByTestId("subscriber-row");
    await expect(rows).toHaveCount(1);
    await expect(rows.getByTestId("subscriber-follows")).toHaveText("API");
    await expect(rows.getByTestId("subscriber-row-edit")).toHaveCount(0);

    // A webhook that follows the whole page, then one that follows a section.
    const add = page.getByTestId("subscriber-add-endpoint");
    const url = page.getByTestId("subscriber-url-input");
    await url.fill("https://example.com/hooks/all");
    await add.click();
    await expect(rows).toHaveCount(2);

    await url.fill("https://example.com/hooks/some");
    await page.getByTestId("component-picker-components").click();
    await expect(add).toBeDisabled();
    await expect(page.getByTestId("component-picker-required")).toHaveText(
      "Choose at least one component",
    );
    await page.getByTestId(/^component-picker-section-/).click();
    await expect(
      page.getByTestId(`component-picker-option-${Payments}`),
    ).toBeChecked();
    await page.getByTestId("status-page-subscribers").screenshot({
      path: "test-results/screenshots/subscriber-components-form.png",
    });
    await add.click();
    await expect(rows).toHaveCount(3);
    await expect(page.getByTestId("component-picker-page")).toHaveAttribute(
      "aria-pressed",
      "true",
    );

    // The table shows the rows in the order of the API.
    const rowWith = async (count: number | undefined) =>
      rows.nth(
        (await listed(page, seeded)).findIndex(
          (sub) =>
            sub.channel === "webhook" && sub.componentUids?.length === count,
        ),
      );
    await expect(
      (await rowWith(undefined)).getByTestId("subscriber-follows"),
    ).toHaveText("Whole page");
    const filtered = await rowWith(3);
    await expect(filtered.getByTestId("subscriber-follows")).toHaveText(
      /API\s*Dashboard\s*\+ 1/,
    );
    await page.getByTestId("status-page-subscribers").screenshot({
      path: "test-results/screenshots/subscriber-components-list.png",
    });

    // The pencil opens a page of its own.
    await filtered.getByTestId("subscriber-row-edit").click();
    await page.waitForURL(/\/subscribers\/[^/]+\/edit$/);
    const payments = page.getByTestId(`component-picker-option-${Payments}`);
    await expect(payments).toBeChecked();
    await payments.click();
    await page.getByTestId(`component-picker-option-${API}`).click();
    await page.screenshot({
      path: "test-results/screenshots/subscriber-components-edit.png",
    });
    await page.getByTestId("subscriber-components-save").click();

    await page.waitForURL(new RegExp(`/status-pages/${seeded.uid}/edit$`));
    await expect(
      (await rowWith(1)).getByTestId("subscriber-follows"),
    ).toHaveText("Dashboard");
    const saved = (await listed(page, seeded)).map((sub) => sub.componentUids);
    expect(saved).toHaveLength(3);
    expect(saved).toEqual(
      expect.arrayContaining([null, [API], [Dashboard]]),
    );
  });

  test("the edit page of an email subscription is not found, and works on a phone", async ({
    authenticatedPage: page,
  }) => {
    const seeded = await seedPage(page, ["API", "Dashboard"]);
    await page.request.post(seeded.subscribers, {
      data: { email: `follow-${uniqueStamp()}@acme.example` },
    });
    const hook = await page.request.post(`${seeded.subscribers}/endpoints`, {
      headers: seeded.auth,
      data: { channel: "webhook", url: "https://example.com/hooks/phone" },
    });
    expect(hook.status()).toBe(201);
    const subs = await listed(page, seeded);
    const uidOf = (channel: string) =>
      subs.find((sub) => sub.channel === channel)?.uid;
    const editUrl = (uid: string | undefined) =>
      `orgs/test/status-pages/${seeded.uid}/subscribers/${uid}/edit`;

    await page.goto(editUrl(uidOf("email")));
    await expect(page.getByTestId("not-found")).toBeVisible();

    await page.setViewportSize({ width: 375, height: 740 });
    await page.goto(editUrl(uidOf("webhook")));
    await expect(page.getByTestId("component-picker-page")).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    await page.getByTestId("component-picker-components").click();
    await expect(page.getByTestId("subscriber-components-save")).toBeDisabled();
    const overflow = await page.evaluate(
      () =>
        document.documentElement.scrollWidth -
        document.documentElement.clientWidth,
    );
    expect(overflow).toBeLessThanOrEqual(0);

    await page.getByTestId("subscriber-components-cancel").click();
    await page.waitForURL(new RegExp(`/status-pages/${seeded.uid}/edit$`));
    // An only component leaves nothing to choose, two do.
    await expect(
      page.getByTestId("status-page-component-picker"),
    ).toBeVisible();
  });

  test("a page with one component offers no choice, and the reference page shows the picker", async ({
    authenticatedPage: page,
  }) => {
    const seeded = await seedPage(page, ["API"]);
    await page.goto(`orgs/test/status-pages/${seeded.uid}/edit`);
    await expect(page.getByTestId("subscriber-add-endpoint")).toBeVisible();
    await expect(page.getByTestId("subscriber-url-input")).toBeVisible();
    await page.waitForLoadState("networkidle");
    await expect(page.getByTestId("status-page-component-picker")).toHaveCount(0);

    await page.goto("orgs/test/design-reference#status-page-component-picker");
    const picker = page.getByTestId("status-page-component-picker");
    await expect(picker).toBeVisible();
    await expect(
      picker.getByTestId("component-picker-section-demo-services"),
    ).toHaveAttribute("data-state", "indeterminate");
  });
});
