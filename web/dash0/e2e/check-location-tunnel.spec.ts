import { test, expect, API_BASE, type Page } from "./fixtures";
import { choosePinnedRegions } from "./placement-helpers";
import { expandSection } from "./section-helpers";

// A private location whose agents cannot run a check type, but open connections
// for it: picking the location makes the check run on SolidPing's servers,
// through the location. The location is a real one; what its agents report is
// mocked in the region list.

const EU_WEST = { slug: "eu-west", emoji: "🌍", name: "EU West" };

interface Location {
  slug: string;
  monitorUid: string;
}

// What a test made on the server, removed after it: a location left behind
// gives every later spec of this worker a second region.
const madeChecks: string[] = [];
const madeLocations: string[] = [];

async function authHeaders(page: Page): Promise<Record<string, string>> {
  const resp = await page.request.post(`${API_BASE}/api/v1/auth/login`, {
    data: { org: "test", email: "test@test.com", password: "test" },
  });
  return { Authorization: `Bearer ${(await resp.json()).accessToken}` };
}

async function createLocation(page: Page, headers: Record<string, string>, slug: string): Promise<Location> {
  await page.request.delete(`${API_BASE}/api/v1/orgs/test/private-regions/${slug}`, { headers });
  const resp = await page.request.post(`${API_BASE}/api/v1/orgs/test/private-regions`, {
    headers,
    data: { slug, name: "E2E Home" },
  });
  expect(resp.ok()).toBeTruthy();
  madeLocations.push(slug);
  return { slug: `@${slug}`, monitorUid: (await resp.json()).livenessMonitor.uid };
}

async function mockRegions(page: Page, location: Location, capabilities: Record<string, string>): Promise<void> {
  await page.route("**/api/v1/orgs/*/regions", (route) =>
    route.fulfill({
      json: {
        data: [EU_WEST, { slug: location.slug, private: true, emoji: "", name: "E2E Home", capabilities }],
        defaultRegions: ["eu-west"],
      },
    }),
  );
}

async function getCheck(page: Page, headers: Record<string, string>, uid: string) {
  const resp = await page.request.get(`${API_BASE}/api/v1/orgs/test/checks/${uid}`, { headers });
  expect(resp.status()).toBe(200);
  return await resp.json();
}

async function submitAndGetUid(page: Page): Promise<string> {
  await page.getByTestId("check-submit-button").click();
  await page.waitForURL(/\/checks\/[0-9a-f]{8}-/, { timeout: 10000 });
  const uid = page.url().match(/\/checks\/([0-9a-f-]{36})/)![1];
  madeChecks.push(uid);
  return uid;
}

test.describe("a check through a private location", () => {
  test.afterEach(async ({ page }) => {
    if (madeLocations.length === 0) return;
    const headers = await authHeaders(page);
    // The checks first: a location cannot be deleted under them.
    for (const uid of madeChecks.splice(0)) {
      await page.request.delete(`${API_BASE}/api/v1/orgs/test/checks/${uid}`, { headers });
    }
    for (const slug of madeLocations.splice(0)) {
      const resp = await page.request.delete(`${API_BASE}/api/v1/orgs/test/private-regions/${slug}`, { headers });
      expect(resp.ok()).toBeTruthy();
    }
  });

  test("ticking a location that cannot run the type goes through it", async ({ authenticatedPage: page }) => {
    const headers = await authHeaders(page);
    const location = await createLocation(page, headers, "e2e-relay-form");
    // The monitor was turned off: going through the location turns it back on.
    await page.request.patch(`${API_BASE}/api/v1/orgs/test/checks/${location.monitorUid}`, {
      headers,
      data: { enabled: false },
    });
    await mockRegions(page, location, { relay: "yes", "check-type-postgresql": "no" });

    await page.goto("orgs/test/checks/new?checkType=postgresql");
    await page.getByTestId("check-name-input").fill(`E2E Relay ${Date.now()}`);
    await page.getByTestId("check-host-input").fill("192.168.1.20");
    await page.getByTestId("check-username-input").fill("probe");

    await choosePinnedRegions(page);
    await expect(page.getByTestId(`region-relay-hint-${location.slug}`)).toContainText(
      "Runs on SolidPing's servers, through E2E Home",
    );
    await page.getByTestId(`region-checkbox-${location.slug}`).click();

    const note = page.getByTestId("check-relay-location-note");
    await expect(note).toContainText("Runs on SolidPing's servers, through E2E Home");

    // It can be undone, then picked again.
    await page.getByTestId("check-relay-location-remove").click();
    await expect(note).toHaveCount(0);
    await choosePinnedRegions(page);
    await page.getByTestId(`region-checkbox-${location.slug}`).click();
    await expect(note).toBeVisible();

    const created = await getCheck(page, headers, await submitAndGetUid(page));
    expect(created.config.tunnelCheckUid).toBe(location.monitorUid);
    expect((created.regions ?? []).filter((region: string) => region.startsWith("@"))).toEqual([]);
    expect((await getCheck(page, headers, location.monitorUid)).enabled).toBe(true);

    // The location's monitor lists the check that depends on it, and the
    // location cannot be deleted under it.
    await page.goto(`orgs/test/checks/${location.monitorUid}`);
    await expect(page.getByTestId("check-tunnel-dependents")).toContainText(created.name);
    const refused = await page.request.delete(
      `${API_BASE}/api/v1/orgs/test/private-regions/${location.slug.slice(1)}`,
      { headers },
    );
    expect(refused.status()).toBe(409);
  });

  test("a check pinned to a location that cannot run it is moved to go through it", async ({
    authenticatedPage: page,
  }) => {
    const headers = await authHeaders(page);
    const location = await createLocation(page, headers, "e2e-relay-edit");
    const resp = await page.request.post(`${API_BASE}/api/v1/orgs/test/checks`, {
      headers,
      data: {
        name: `E2E Relay Edit ${Date.now()}`,
        type: "redis",
        config: { host: "192.168.1.20", port: 6379 },
        regions: [location.slug],
      },
    });
    expect(resp.status()).toBe(201);
    const { uid } = await resp.json();
    madeChecks.push(uid);
    expect((await getCheck(page, headers, uid)).regions).toEqual([location.slug]);
    await mockRegions(page, location, { relay: "yes", "check-type-redis": "no" });

    await page.goto(`orgs/test/checks/${uid}/edit`);
    await expect(page.getByTestId(`region-relay-hint-${location.slug}`)).toContainText("Its agents cannot run redis checks.");
    await page.getByTestId(`region-relay-use-${location.slug}`).click();
    await expect(page.getByTestId("check-relay-location-note")).toContainText(
      "Runs on SolidPing's servers, through E2E Home",
    );
    await page.getByTestId("check-submit-button").click();
    await page.waitForURL((url) => url.pathname.endsWith(`/checks/${uid}`), { timeout: 10000 });

    const moved = await getCheck(page, headers, uid);
    expect(moved.config.tunnelCheckUid).toBe(location.monitorUid);
    expect(moved.placement).toBe("auto");
    expect(moved.regions).not.toContain(location.slug);
  });

  test("the tunnel selector offers a location only when its agents relay", async ({ authenticatedPage: page }) => {
    const headers = await authHeaders(page);
    const location = await createLocation(page, headers, "e2e-relay-select");

    await mockRegions(page, location, { relay: "no" });
    await page.goto("orgs/test/checks/new?checkType=http");
    await expect(page.getByTestId("check-name-input")).toBeVisible();
    await expandSection(page, "section-advanced-trigger");
    // Other specs leave tunnel candidates behind, or none: both are fine here.
    const select = page.getByTestId("check-tunnel-select");
    if (await select.isVisible()) {
      await select.click();
      await expect(page.getByRole("option", { name: "E2E Home", exact: true })).toHaveCount(0);
    }

    await page.unroute("**/api/v1/orgs/*/regions");
    await mockRegions(page, location, { relay: "yes" });
    await page.goto("orgs/test/checks/new?checkType=http");
    await page.getByTestId("check-name-input").fill(`E2E Relay Http ${Date.now()}`);
    await page.getByTestId("check-url-input").fill("http://nas.acme.test/health");
    await expandSection(page, "section-advanced-trigger");
    await select.click();
    const option = page.getByRole("option", { name: "E2E Home", exact: true });
    await expect(option.getByTestId("check-tunnel-option-type")).toHaveText("Location");
    await option.click();
    await expect(page.getByTestId("check-relay-location-note")).toBeVisible();

    const uid = await submitAndGetUid(page);
    expect((await getCheck(page, headers, uid)).config.tunnelCheckUid).toBe(location.monitorUid);
    await expect(page.getByTestId("check-tunnel-via")).toContainText("E2E Home");
  });

  test("the agent page lists the addresses it relays to", async ({ authenticatedPage: page }) => {
    const agent = {
      uid: "relay-board",
      name: "Hall board",
      kind: "org",
      region: "@e2e-home",
      fingerprint: "fp",
      status: "active",
      enrolledAt: new Date().toISOString(),
      description: {
        device: "M5Stack NanoC6",
        software: "esp32-agent",
        checkTypes: ["tcp"],
        capabilities: ["ipv4", "relay"],
        relay: { allow: ["192.168.1.0/24:5432", "nas.lan:22"], maxStreams: 6 },
      },
    };
    await page.route("**/api/v1/orgs/test/agents", (route) => route.fulfill({ json: { data: [agent] } }));
    await page.goto(`orgs/test/organization/private-locations/agents/${agent.uid}`);

    const relay = page.getByTestId("agent-edit-relay");
    await expect(relay).toContainText("192.168.1.0/24:5432");
    await expect(relay).toContainText("nas.lan:22");
  });
});
