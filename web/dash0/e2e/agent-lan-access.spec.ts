import { test, expect, API_BASE, type Page } from "./fixtures";

// Which networks a private-location agent may reach (spec
// 2026-12-27-04). The agents are stubbed on the list endpoint, as in
// private-locations.spec.ts: a real one needs the WebSocket protocol.

const SLUG = "e2e-lan-dc";
const REGION = `@${SLUG}`;

type Access = { mode: string; networks: string[] } | null;

async function headers(page: Page): Promise<Record<string, string>> {
  const resp = await page.request.post(`${API_BASE}/api/v1/auth/login`, {
    data: { org: "test", email: "test@test.com", password: "test" },
  });
  return { Authorization: `Bearer ${(await resp.json()).accessToken}` };
}

function agent(name: string, lanAccess: Access) {
  return {
    uid: `00000000-0000-7000-8000-${name.padStart(12, "0")}`,
    name,
    region: REGION,
    fingerprint: `fp-${name}`,
    status: "active",
    enrolledAt: new Date().toISOString(),
    lastSeenAt: new Date().toISOString(),
    online: true,
    version: null,
    outdated: false,
    lanAccess,
  };
}

// Returns a function that changes the agents the next request answers.
async function stubAgents(page: Page, first: ReturnType<typeof agent>[]) {
  let agents = first;
  await page.route("**/api/v1/orgs/test/agents", (route) => route.fulfill({ json: { data: agents } }));
  return (next: ReturnType<typeof agent>[]) => {
    agents = next;
  };
}

test.describe.serial("Allowed networks of the agents", () => {
  test.beforeEach(async ({ authenticatedPage: page }) => {
    const auth = await headers(page);
    await page.request.delete(`${API_BASE}/api/v1/orgs/test/private-regions/${SLUG}`, { headers: auth });
    const resp = await page.request.post(`${API_BASE}/api/v1/orgs/test/private-regions`, {
      headers: auth,
      data: { slug: SLUG, name: "E2E LAN DC" },
    });
    expect(resp.ok()).toBeTruthy();
  });

  test.afterEach(async ({ authenticatedPage: page }) => {
    await page.request.delete(`${API_BASE}/api/v1/orgs/test/private-regions/${SLUG}`, { headers: await headers(page) });
  });

  test("the warnings show for an agent nobody configured, and go away with the setting", async ({
    authenticatedPage: page,
  }) => {
    const open = agent("1", { mode: "default-all", networks: [] });
    const setAgents = await stubAgents(page, [open]);

    await page.goto("orgs/test/organization/private-locations");
    await expect(page.getByTestId("lan-access-banner")).toContainText("July 1, 2027");
    await expect(page.getByTestId("lan-access-banner-setting")).toContainText("SP_AGENT_ALLOWED_NETWORKS=all");

    await page.goto(`orgs/test/organization/private-locations/regions/${SLUG}`);
    await expect(page.getByTestId("lan-access-warning")).toBeVisible();
    await expect(page.getByTestId("lan-access-mismatch")).toHaveCount(0);

    await page.goto(`orgs/test/organization/private-locations/agents/${open.uid}`);
    await expect(page.getByTestId("lan-access-warning")).toBeVisible();
    await expect(page.getByTestId("agent-edit-lan-access")).toHaveAttribute("data-mode", "default-all");

    // An older agent does not report it: same warning.
    setAgents([agent("1", null)]);
    await page.reload();
    await expect(page.getByTestId("agent-edit-lan-access")).toHaveAttribute("data-mode", "not-reported");
    await expect(page.getByTestId("lan-access-warning")).toBeVisible();

    setAgents([agent("1", { mode: "list", networks: ["192.168.1.0/24"] })]);
    await page.reload();
    await expect(page.getByTestId("agent-edit-lan-access")).toContainText("192.168.1.0/24");
    await expect(page.getByTestId("lan-access-warning")).toHaveCount(0);

    await page.goto(`orgs/test/organization/private-locations/regions/${SLUG}`);
    await expect(page.getByTestId("region-edit-agents")).toContainText("192.168.1.0/24");
    await expect(page.getByTestId("lan-access-warning")).toHaveCount(0);

    await page.goto("orgs/test/organization/private-locations");
    await expect(page.getByTestId("agents-card")).toContainText(REGION);
    await expect(page.getByTestId("lan-access-banner")).toHaveCount(0);
  });

  test("a location warns when its agents have different access", async ({ authenticatedPage: page }) => {
    await stubAgents(page, [
      agent("1", { mode: "all", networks: [] }),
      agent("2", { mode: "list", networks: ["public"] }),
    ]);

    await page.goto(`orgs/test/organization/private-locations/regions/${SLUG}`);
    await expect(page.getByTestId("lan-access-mismatch")).toBeVisible();
    await expect(page.getByTestId("lan-access-warning")).toHaveCount(0);
  });

  test("the install commands carry the allowed networks", async ({ authenticatedPage: page }) => {
    const setAgents = await stubAgents(page, [agent("1", { mode: "list", networks: ["public", "192.168.1.0/24"] })]);
    const setting = "SP_AGENT_ALLOWED_NETWORKS";

    const runStep = async () => {
      await page.goto("orgs/test/organization/private-locations/register");
      await page.getByTestId(`wizard-region-${SLUG}`).click();
      await page.getByTestId("wizard-mint-token").click();
      await page.getByTestId("wizard-continue-to-run").click();
    };

    // An agent added to a location starts with the access of its agents.
    await runStep();
    const field = page.getByTestId("agent-local-networks");
    await expect(field).toHaveValue("public,192.168.1.0/24");
    await expect(page.getByTestId("agent-local-networks-prefilled")).toBeVisible();
    await expect(page.getByTestId("wizard-snippet-docker-run")).toContainText(`${setting}=public,192.168.1.0/24`);

    await field.fill("10.0.0.0/8, fd00:1::/64");
    const value = "10.0.0.0/8,fd00:1::/64";
    await expect(page.getByTestId("wizard-snippet-docker-run")).toContainText(`${setting}=${value}`);
    await page.getByTestId("wizard-tab-docker-compose").click();
    await expect(page.getByTestId("wizard-snippet-docker-compose")).toContainText(`${setting}: "${value}"`);
    await page.getByTestId("wizard-tab-kubernetes").click();
    await expect(page.getByTestId("wizard-snippet-kubernetes")).toContainText(`value: "${value}"`);
    await page.getByTestId("wizard-tab-linux").click();
    await expect(page.getByTestId("wizard-snippet-linux-networks")).toContainText(`${setting}=${value}`);

    await expect(page.getByTestId("agent-local-networks-no-public")).toBeVisible();

    await field.fill("192.168.1.5/24");
    await expect(page.getByTestId("agent-local-networks-error")).toBeVisible();
    await expect(page.getByTestId("wizard-snippet-linux-networks")).toContainText(`${setting}=public`);

    // The first agent of a location: the internet only until the operator says so.
    setAgents([]);
    await runStep();
    await expect(field).toHaveValue("");
    await expect(page.getByTestId("wizard-snippet-docker-run")).toContainText(`${setting}=public`);

    // One that was never configured reaches everything.
    setAgents([agent("1", { mode: "default-all", networks: [] })]);
    await runStep();
    await expect(field).toHaveValue("all");
  });

  test("the enrollment token dialog has the same field", async ({ authenticatedPage: page }) => {
    await stubAgents(page, [agent("1", { mode: "all", networks: [] })]);

    await page.goto("orgs/test/organization/private-locations");
    await page.getByTestId(`mint-token-${SLUG}`).click();
    await expect(page.getByTestId("agent-local-networks")).toHaveValue("all");
    await expect(page.getByTestId("wizard-snippet-docker-run")).toContainText("SP_AGENT_ALLOWED_NETWORKS=all");
  });
});
