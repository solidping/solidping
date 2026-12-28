import { API_BASE, expect, getAuthToken, test, uniqueStamp } from "./fixtures";

// Issue #1826: a check can alert without creating an incident. The form shows
// it as "Create incidents automatically", the incident list leaves the quiet
// incidents out unless asked, and the check's own page shows them.

test("turning automatic incidents off persists and keeps the outage out of the incident list", async ({
  authenticatedPage: page,
}) => {
  const token = await getAuthToken(page);
  const headers = { Authorization: `Bearer ${token}` };
  const name = `E2E Quiet ${uniqueStamp()}`;

  // A port nothing listens on: the first result is a failure.
  const created = await page.request.post(`${API_BASE}/api/v1/orgs/test/checks`, {
    headers,
    data: {
      name,
      type: "tcp",
      config: { host: "127.0.0.1", port: 9 },
      period: "00:00:10",
      confirmationPeriodSeconds: 0,
      enabled: false,
    },
  });
  expect(created.ok(), await created.text()).toBe(true);
  const { uid } = (await created.json()) as { uid: string };

  await page.goto(`orgs/test/checks/${uid}/edit?section=incident-tracking`);
  const autoIncidents = page.getByTestId("auto-incidents-switch");
  await expect(autoIncidents).toBeChecked();
  await autoIncidents.click();
  await expect(autoIncidents).not.toBeChecked();
  await expect(page.getByTestId("reminder-interval-select")).toBeDisabled();

  const patch = page.waitForRequest((req) => req.method() === "PATCH" && req.url().includes(`/checks/${uid}`));
  await page.getByTestId("check-submit-button").click();
  expect(((await patch).postDataJSON() as { quietIncidents?: boolean }).quietIncidents).toBe(true);

  const enabled = await page.request.patch(`${API_BASE}/api/v1/orgs/test/checks/${uid}`, {
    headers,
    data: { enabled: true },
  });
  expect(enabled.ok()).toBe(true);
  expect(((await enabled.json()) as { quietIncidents: boolean }).quietIncidents).toBe(true);

  const listed = async (query: string): Promise<number> => {
    const resp = await page.request.get(`${API_BASE}/api/v1/orgs/test/incidents?checkUid=${uid}${query}`, { headers });

    return ((await resp.json()) as { data: unknown[] }).data.length;
  };
  await expect.poll(() => listed("&quiet=include"), { timeout: 45_000 }).toBe(1);
  expect(await listed("")).toBe(0);

  // Left out of the list, shown on demand.
  await page.goto(`orgs/test/incidents?checkUid=${uid}`);
  await expect(page.getByTestId("incidents-show-quiet-toggle")).not.toBeChecked();
  await expect(page.getByTestId("incident-title")).toHaveCount(0);
  await page.getByTestId("incidents-show-quiet-toggle").click();
  await expect(page.getByTestId("incident-title")).toHaveCount(1);
  await expect(page.getByTestId("incident-quiet-badge")).toBeVisible();

  // On the check's own page, and on its detail page without an acknowledge button.
  await page.goto(`orgs/test/checks/${uid}`);
  await expect(page.getByTestId("recent-incidents-card").getByTestId("incident-quiet-badge")).toBeVisible();
  await page.getByTestId("recent-incidents-card").getByTestId("incident-number").click();
  await expect(page.getByTestId("incident-detail-header").getByTestId("incident-quiet-badge")).toBeVisible();
  await expect(page.getByTestId("incident-resolve-button")).toBeVisible();
  await expect(page.getByTestId("incident-acknowledge-button")).toHaveCount(0);

  await page.request.delete(`${API_BASE}/api/v1/orgs/test/checks/${uid}`, { headers });
});
