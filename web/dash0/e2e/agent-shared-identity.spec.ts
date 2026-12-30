import { test, expect } from "./fixtures";

// Spec 2026-12-30-01: two live processes with one agent identity show a badge
// on the agent's row and an alert on its page. The agents list is stubbed: the
// server needs two processes side by side for two minutes to report it.

const AGENTS_URL = "**/api/v1/orgs/test/agents";
const SHARED = "11111111-1111-1111-1111-111111111111";
const ALONE = "22222222-2222-2222-2222-222222222222";

function agent(uid: string, name: string, identitySharedSince: string | null) {
  return {
    uid,
    name,
    region: "@paris",
    fingerprint: "fp",
    status: "active",
    online: true,
    version: null,
    lastSeenAt: new Date().toISOString(),
    enrolledAt: new Date().toISOString(),
    identitySharedSince,
  };
}

test.describe("Shared agent identity", () => {
  test.beforeEach(async ({ authenticatedPage: page }) => {
    await page.route(AGENTS_URL, (route) =>
      route.fulfill({
        json: { data: [agent(SHARED, "paris-dc1", new Date().toISOString()), agent(ALONE, "paris-dc2", null)] },
      }),
    );
  });

  test("shows a badge on the row of the shared agent only", async ({ authenticatedPage: page }) => {
    await page.goto("orgs/test/organization/private-locations");

    await expect(page.getByTestId(`agent-shared-identity-badge-${SHARED}`)).toBeVisible();
    await expect(page.getByTestId(`agent-row-${ALONE}`)).toBeVisible();
    await expect(page.getByTestId(`agent-shared-identity-badge-${ALONE}`)).toHaveCount(0);
  });

  test("shows an alert on the agent's page, usable on mobile", async ({ authenticatedPage: page }) => {
    await page.setViewportSize({ width: 375, height: 800 });
    await page.goto(`orgs/test/organization/private-locations/agents/${SHARED}`);

    const alert = page.getByTestId("agent-shared-identity-alert");
    await expect(alert).toBeVisible();
    await expect(page.getByTestId("agent-shared-identity-docs-link")).toBeVisible();

    const box = await alert.boundingBox();
    expect(box).not.toBeNull();
    expect(box!.x + box!.width).toBeLessThanOrEqual(375);

    await page.goto(`orgs/test/organization/private-locations/agents/${ALONE}`);
    await expect(page.getByTestId("agent-edit-form")).toBeVisible();
    await expect(alert).toHaveCount(0);
  });
});
