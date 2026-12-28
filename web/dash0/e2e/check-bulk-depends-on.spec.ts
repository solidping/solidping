import { test, expect, API_BASE, stubSavedPreferences, type Page } from "./fixtures";

// Spec 2026-12-28-04: give one parent check to several checks at once, from the
// selection bar.

async function getAuthToken(page: Page): Promise<string> {
  const resp = await page.request.post(`${API_BASE}/api/v1/auth/login`, {
    data: { org: "test", email: "test@test.com", password: "test" },
  });
  return (await resp.json()).accessToken;
}

const auth = (token: string) => ({ Authorization: `Bearer ${token}` });

async function createCheck(page: Page, token: string, name: string): Promise<string> {
  const resp = await page.request.post(`${API_BASE}/api/v1/orgs/test/checks`, {
    headers: auth(token),
    data: { name, type: "http", config: { url: "https://acme.com/bulk-depends-on" }, regions: ["default"] },
  });
  expect(resp.ok(), await resp.text()).toBeTruthy();
  return ((await resp.json()) as { uid: string }).uid;
}

interface Edge {
  parentCheck: { uid: string };
  kind: string;
  description?: string;
}

async function parentsOf(page: Page, token: string, checkUid: string): Promise<Edge[]> {
  const resp = await page.request.get(`${API_BASE}/api/v1/orgs/test/checks/${checkUid}/dependencies`, {
    headers: auth(token),
  });
  expect(resp.ok(), await resp.text()).toBeTruthy();
  return ((await resp.json()) as { data: { dependsOn: Edge[] } }).data.dependsOn;
}

async function selectAll(page: Page, count: number) {
  await expect(page.getByTestId("check-row")).toHaveCount(count);
  for (const checkbox of await page.getByTestId("check-row-checkbox").all()) await checkbox.click();
}

async function pickParent(page: Page, name: string) {
  await page.getByTestId("add-dependency-parent").click();
  await page.getByTestId("check-picker-search").fill(name);
  await page.locator(`[data-testid^="check-picker-option-"][data-check-name="${name}"]`).click();
}

test("one parent is given to several checks from the selection bar", async ({ authenticatedPage }) => {
  const page = authenticatedPage;
  const token = await getAuthToken(page);
  const marker = `BulkDependsOn${Date.now()}`;
  const parentName = `${marker} database`;
  const parent = await createCheck(page, token, parentName);
  const children: string[] = [];
  const others: string[] = [];

  try {
    for (const name of ["api", "web", "worker"]) children.push(await createCheck(page, token, `${marker} ${name}`));

    // Enough checks for the picker's list to scroll, outside the selection.
    const filler = `Filler${Date.now()}`;
    for (let i = 0; i < 12; i++) others.push(await createCheck(page, token, `${filler} ${i}`));

    await stubSavedPreferences(page, () => ({ locale: "en" }));
    await page.goto(`orgs/test/checks?q=${marker}`);
    await selectAll(page, 4);

    // The parent is one of the selected checks: it is skipped.
    await page.getByTestId("checks-bulk-depends-on-button").click();
    await expect(page.getByTestId("add-dependency-confirm")).toBeDisabled();

    // The list scrolls with the wheel, though the dialog locks the page.
    const options = page.locator('[data-testid^="check-picker-option-"]');
    await page.getByTestId("add-dependency-parent").click();
    await page.getByTestId("check-picker-search").fill(filler);
    await expect(options).toHaveCount(12);
    await options.first().hover();
    await page.mouse.wheel(0, 400);
    await expect(options.last()).toBeInViewport({ ratio: 1 });
    await page.keyboard.press("Escape");
    await expect(page.getByTestId("add-dependency-dialog")).toBeVisible();

    await pickParent(page, parentName);
    await expect(page.getByTestId("add-dependency-summary")).toHaveText(
      `3 checks will depend on ${parentName}. 1 is the parent itself.`,
    );
    await page.getByTestId("add-dependency-description").fill("needs the database");
    await page.getByTestId("add-dependency-confirm").click();
    await expect(page.getByTestId("add-dependency-dialog")).toBeHidden();
    await expect(page.getByTestId("checks-bulk-bar")).toBeHidden();

    for (const uid of children) {
      expect(await parentsOf(page, token, uid)).toMatchObject([
        { parentCheck: { uid: parent }, kind: "hard", description: "needs the database" },
      ]);
    }
    expect(await parentsOf(page, token, parent)).toEqual([]);

    // The other way round is a loop, on a phone: every button of the bar and
    // the dialog's stay reachable.
    await page.setViewportSize({ width: 375, height: 700 });
    await page.reload();
    await selectAll(page, 4);
    const bar = page.getByTestId("checks-bulk-bar");
    for (const button of await bar.getByRole("button").all()) {
      await expect(button).toBeInViewport({ ratio: 1 });
    }
    await page.getByTestId("checks-bulk-depends-on-button").click();
    await pickParent(page, `${marker} api`);
    await page.getByTestId("add-dependency-kind").click();
    await page.getByRole("option", { name: "Soft" }).click();
    await expect(page.getByTestId("add-dependency-summary")).toHaveText(
      `2 checks will depend on ${marker} api. 1 is the parent itself. 1 would create a loop.`,
    );
    await expect(page.getByTestId("add-dependency-loops")).toHaveText(parentName);
    await expect(page.getByTestId("add-dependency-confirm")).toBeInViewport({ ratio: 1 });
    await page.getByRole("button", { name: "Cancel" }).click();
    await expect(page.getByTestId("add-dependency-dialog")).toBeHidden();

    // The Dependencies card of a child.
    await page.setViewportSize({ width: 1280, height: 800 });
    await page.goto(`orgs/test/checks/${children[0]}`);
    await expect(page.getByTestId("depends-on-list")).toContainText(parentName);
  } finally {
    await page.request.delete(`${API_BASE}/api/v1/orgs/test/checks`, {
      headers: auth(token),
      data: { checkUids: [parent, ...children, ...others] },
    });
  }
});
