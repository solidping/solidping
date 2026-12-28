import { test, expect, API_BASE, stubSavedPreferences, type Page } from "./fixtures";

// Spec 2026-12-28-03: add and remove integrations on several existing checks,
// from the selection bar and from the integration's page.

async function getAuthToken(page: Page): Promise<string> {
  const resp = await page.request.post(`${API_BASE}/api/v1/auth/login`, {
    data: { org: "test", email: "test@test.com", password: "test" },
  });
  return (await resp.json()).accessToken;
}

const english = (page: Page) => stubSavedPreferences(page, () => ({ locale: "en" }));

const auth = (token: string) => ({ Authorization: `Bearer ${token}` });

async function createIntegration(page: Page, token: string, name: string): Promise<string> {
  const resp = await page.request.post(`${API_BASE}/api/v1/orgs/test/integrations`, {
    headers: auth(token),
    data: { type: "webhook", name, enabled: true, isDefault: false, settings: { url: "https://acme.com/hook" } },
  });
  expect(resp.ok(), await resp.text()).toBeTruthy();
  return ((await resp.json()) as { uid: string }).uid;
}

async function createChecks(page: Page, token: string, marker: string, count: number): Promise<string[]> {
  const uids: string[] = [];
  for (let i = 0; i < count; i++) {
    const resp = await page.request.post(`${API_BASE}/api/v1/orgs/test/checks`, {
      headers: auth(token),
      data: {
        name: `${marker} ${i}`,
        type: "http",
        config: { url: "https://example.com/bulk-integrations" },
        regions: ["default"],
      },
    });
    expect(resp.ok()).toBeTruthy();
    uids.push(((await resp.json()) as { uid: string }).uid);
  }
  return uids;
}

async function bound(page: Page, token: string, checkUid: string): Promise<string[]> {
  const resp = await page.request.get(`${API_BASE}/api/v1/orgs/test/checks/${checkUid}/integrations`, {
    headers: auth(token),
  });
  expect(resp.ok()).toBeTruthy();
  return (((await resp.json()) as { data?: { uid: string }[] }).data ?? []).map((item) => item.uid);
}

test("integrations are added to and removed from existing checks", async ({ authenticatedPage }) => {
  const page = authenticatedPage;
  const token = await getAuthToken(page);
  const marker = `BulkIntegrations${Date.now()}`;
  const integration = await createIntegration(page, token, `${marker} hook`);
  const uids = await createChecks(page, token, marker, 3);

  try {
    const put = await page.request.put(`${API_BASE}/api/v1/orgs/test/checks/${uids[0]}/integrations`, {
      headers: auth(token),
      data: { connectionUids: [integration] },
    });
    expect(put.ok(), await put.text()).toBeTruthy();

    await english(page);
    await page.goto(`orgs/test/checks?q=${marker}`);
    await expect(page.getByTestId("check-row")).toHaveCount(3);
    for (const checkbox of await page.getByTestId("check-row-checkbox").all()) await checkbox.click();

    // Add: one already has it.
    await page.getByTestId("checks-bulk-integrations-button").click();
    await page.getByTestId(`set-integrations-option-${integration}`).click();
    await expect(page.getByTestId("set-integrations-preview")).toHaveText(
      "2 checks will be updated. 1 already has it.",
    );
    await page.getByTestId("set-integrations-confirm").click();
    await expect(page.getByTestId("set-integrations-dialog")).toBeHidden();
    await expect(page.getByTestId("checks-bulk-bar")).toBeHidden();
    for (const uid of uids) expect(await bound(page, token, uid)).toContain(integration);

    // Remove, on a phone: every button of the bar stays reachable and the last
    // row stays readable above it.
    await page.setViewportSize({ width: 375, height: 700 });
    await page.reload();
    await expect(page.getByTestId("check-row")).toHaveCount(3);
    for (const checkbox of await page.getByTestId("check-row-checkbox").all()) await checkbox.click();
    const bar = page.getByTestId("checks-bulk-bar");
    for (const button of await bar.getByRole("button").all()) {
      await expect(button).toBeInViewport({ ratio: 1 });
    }
    await page.getByTestId("check-row").last().scrollIntoViewIfNeeded();
    await page.mouse.wheel(0, 4000);
    await expect
      .poll(async () => {
        const row = await page.getByTestId("check-row").last().boundingBox();
        const top = (await bar.boundingBox())?.y ?? 0;
        return (row?.y ?? Infinity) + (row?.height ?? 0) <= top;
      })
      .toBe(true);

    await page.getByTestId("checks-bulk-integrations-button").click();
    await page.getByTestId("set-integrations-mode-remove").click();
    await page.getByTestId(`set-integrations-option-${integration}`).click();
    await expect(page.getByTestId("set-integrations-preview")).toHaveText("3 checks will be updated.");
    await page.getByTestId("set-integrations-confirm").click();
    await expect(page.getByTestId("set-integrations-dialog")).toBeHidden();
    for (const uid of uids) expect(await bound(page, token, uid)).not.toContain(integration);

    // The integration's page: from the count to "every check".
    await page.setViewportSize({ width: 1280, height: 800 });
    await page.goto(`orgs/test/integrations/${integration}`);
    const summary = page.getByTestId("integration-existing-checks-summary");
    await expect(summary).toHaveText(/^(\d+) of \1 checks do not notify this integration\.$/);
    await page.getByTestId("integration-add-to-checks-button").click();
    await page.getByTestId("add-to-checks-confirm").click();
    await expect(summary).toHaveText("Every check notifies this integration.");
    await expect(page.getByTestId("integration-add-to-checks-button")).toBeHidden();
    for (const uid of uids) expect(await bound(page, token, uid)).toContain(integration);
  } finally {
    await page.request.delete(`${API_BASE}/api/v1/orgs/test/checks`, {
      headers: auth(token),
      data: { checkUids: uids },
    });
    // Also removes the bindings the page added to the other checks.
    await page.request.delete(`${API_BASE}/api/v1/orgs/test/integrations/${integration}`, {
      headers: auth(token),
    });
  }
});

test("creating an integration offers to add it to the existing checks", async ({ authenticatedPage }) => {
  const page = authenticatedPage;
  const token = await getAuthToken(page);
  const marker = `ToastIntegration${Date.now()}`;
  const uids = await createChecks(page, token, marker, 1);
  let integration = "";

  try {
    await english(page);
    await page.goto("orgs/test/integrations/new?type=webhook");
    await page.getByTestId("ch-name").fill(marker);
    await page.getByTestId("ch-url").fill("https://acme.com/hook");
    await page.getByTestId("integration-create").click();
    await page.waitForURL(/integrations\/[0-9a-f-]{36}/);
    integration = page.url().match(/integrations\/([0-9a-f-]{36})/)![1];

    // The fixtures make toasts click-through: press the action from the keyboard.
    await page.getByTestId("toast-add-to-checks").press("Enter");
    await expect(page.getByTestId("add-to-checks-dialog")).toBeVisible();
    await page.getByTestId("add-to-checks-confirm").click();
    await expect(page.getByTestId("add-to-checks-dialog")).toBeHidden();
    await expect(page).not.toHaveURL(/addToChecks/);
    expect(await bound(page, token, uids[0])).toContain(integration);

    // A save that turns "Default for new checks" on offers it again.
    await page.getByRole("switch", { name: "Default for new checks" }).click();
    await page.getByTestId("integration-save").click();
    await expect(page.getByTestId("integration-save")).toBeDisabled();
    uids.push(...(await createChecks(page, token, `${marker} later`, 1)));
    await page.reload();
    await page.getByRole("switch", { name: "Default for new checks" }).click();
    await page.getByTestId("integration-save").click();
    await page.getByTestId("toast-add-to-checks").press("Enter");
    await page.getByTestId("add-to-checks-confirm").click();
    await expect(page.getByTestId("add-to-checks-dialog")).toBeHidden();
    expect(await bound(page, token, uids[1])).toContain(integration);
  } finally {
    await page.request.delete(`${API_BASE}/api/v1/orgs/test/checks`, {
      headers: auth(token),
      data: { checkUids: uids },
    });
    if (integration) {
      await page.request.delete(`${API_BASE}/api/v1/orgs/test/integrations/${integration}`, {
        headers: auth(token),
      });
    }
  }
});
