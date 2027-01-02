import { test, expect, API_BASE, type Page } from "./fixtures";

// Spec 2027-01-02-02: another tool posts its alert to an address of SolidPing.
// The alert opens an incident, and its end closes it.

async function adminToken(page: Page): Promise<string> {
  const resp = await page.request.post(`${API_BASE}/api/v1/auth/login`, {
    data: { org: "test", email: "test@test.com", password: "test" },
  });
  return (await resp.json()).accessToken;
}

async function deleteSource(page: Page, uid: string) {
  await page.request.delete(`${API_BASE}/api/v1/orgs/test/integrations/${uid}`, {
    headers: { Authorization: `Bearer ${await adminToken(page)}` },
  });
}

async function expectNoSidewaysScroll(page: Page) {
  const overflow = await page.evaluate(
    () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
  );
  expect(overflow).toBeLessThanOrEqual(0);
}

for (const viewport of [
  { name: "desktop", width: 1280, height: 900 },
  { name: "360 px", width: 360, height: 800 },
]) {
  test(`an alert opens an incident, then closes it (${viewport.name})`, async ({
    authenticatedPage,
  }) => {
    const page = authenticatedPage;
    await page.setViewportSize({ width: viewport.width, height: viewport.height });
    await page.context().grantPermissions(["clipboard-read", "clipboard-write"]);

    const unique = `${viewport.width}-${Date.now()}`;
    const sourceName = `E2E alerts ${unique}`;
    const title = `Disk full ${unique}`;

    // Create the source.
    await page.goto("orgs/test/integrations/new");
    await page.getByTestId("pick-alerts").click();
    await page.getByTestId("ch-name").fill(sourceName);
    await expect(page.getByTestId("ch-alert-policy")).toBeVisible();
    await page.getByTestId("integration-create").click();

    // Its page: the address and the token to copy, and no alert yet.
    await expect(page.getByTestId("alert-source-setup")).toBeVisible();
    const uid = new URL(page.url()).pathname.split("/").pop()!;
    await expect(page.getByTestId("alert-source-no-alert")).toBeVisible();
    await page.getByTestId("alert-source-address-copy").click();
    const address = await page.evaluate(() => navigator.clipboard.readText());
    expect(address).toMatch(/^https?:\/\/[^/]+\/api\/v1\/alerts\/test\/[a-z0-9-]+$/);
    await page.getByTestId("alert-source-token-copy").click();
    const token = await page.evaluate(() => navigator.clipboard.readText());
    expect(token).toMatch(/^spa_/);
    for (const tool of ["alertmanager", "grafana", "datadog", "openobserve", "other"]) {
      await page.getByTestId(`alert-tool-${tool}`).click();
      await expect(page.getByTestId(`alert-tool-note-${tool}`)).toBeVisible();
      await expectNoSidewaysScroll(page);
    }

    const send = (status: string) =>
      page.request.post(address, {
        headers: { Authorization: `Bearer ${token}` },
        data: {
          status,
          groupKey: unique,
          title,
          externalURL: "https://grafana.example.com/alerting",
          alerts: [
            {
              status,
              labels: { alertname: "DiskFull", instance: "db-1.example.com" },
              annotations: { summary: "The disk of db-1 is full" },
              startsAt: new Date().toISOString(),
            },
          ],
        },
      });

    // The tool sends the alert: the page of the source shows the incident.
    expect((await send("firing")).ok()).toBeTruthy();
    await page.reload();
    await expect(page.getByTestId("alert-source-last-link")).toHaveText(title);
    await page.getByTestId("alert-source-all-incidents").click();

    // The list: the source where the check usually is, and the blue chip.
    await expect(page).toHaveURL(new RegExp(`integrationUid=${uid}`));
    const row = page.getByTestId("incident-row");
    await expect(row).toHaveCount(1);
    await expect(row.getByTestId("incident-title")).toHaveText(title);
    await expect(row.getByTestId("incident-alert-source")).toHaveText(sourceName);
    await expect(row.locator('[data-kind="alert"]')).toBeVisible();
    await expectNoSidewaysScroll(page);
    await row.getByTestId("incident-title").click();

    // The incident.
    await expect(page.getByTestId("incident-detail-title")).toContainText(title);
    await expect(page.getByTestId("incident-alert-source")).toHaveText(sourceName);
    await expect(page.getByTestId("incident-declared-info")).toHaveCount(0);
    await expect(page.getByTestId("incident-alert")).toHaveAttribute("data-status", "firing");
    await expect(page.getByTestId("incident-alert-open-tool")).toHaveAttribute(
      "href",
      "https://grafana.example.com/alerting",
    );
    await expect(page.getByTestId("incident-acknowledge-button")).toBeVisible();
    await expect(page.getByTestId("incident-resolve-button")).toBeVisible();
    await expectNoSidewaysScroll(page);

    // The tool sends the end: the incident is closed.
    expect((await send("resolved")).ok()).toBeTruthy();
    await page.reload();
    await expect(page.getByTestId("incident-alert")).toHaveAttribute("data-status", "ended");
    await expect(page.getByTestId("incident-resolve-button")).toHaveCount(0);

    await deleteSource(page, uid);

    // The address refuses alerts, and the incident still names its source.
    expect((await send("firing")).status()).toBe(401);
    await page.reload();
    await expect(page.getByTestId("incident-alert-source")).toHaveText(sourceName);
  });
}
