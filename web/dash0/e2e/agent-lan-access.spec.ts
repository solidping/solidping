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

function agent(name: string, lanAccess: Access, version: string | null = null) {
  return {
    uid: `00000000-0000-7000-8000-${name.padStart(12, "0")}`,
    name,
    region: REGION,
    fingerprint: `fp-${name}`,
    status: "active",
    enrolledAt: new Date().toISOString(),
    lastSeenAt: new Date().toISOString(),
    online: true,
    version,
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
    await expect(page.getByTestId("lan-access-mismatch-agents")).toHaveText("Agents to change: 2");
    await expect(page.getByTestId("lan-access-mismatch-setting").locator("code")).toHaveText(
      "SP_AGENT_ALLOWED_NETWORKS=all",
    );
    await expect(page.getByTestId("lan-access-warning")).toHaveCount(0);
  });

  const ALL: Access = { mode: "all", networks: [] };
  const PUBLIC: Access = { mode: "list", networks: ["public"] };

  for (const [name, viewport] of [
    ["desktop", { width: 1280, height: 800 }],
    ["mobile", { width: 390, height: 844 }],
  ] as const) {
    test.describe(name, () => {
      // After the sign-in of the fixture, which waits for the desktop sidebar.
      test.beforeEach(({ authenticatedPage: page }) => page.setViewportSize(viewport));

      const noSidewaysScroll = async (page: Page) => {
        const overflow = await page.evaluate(
          () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
        );
        expect(overflow).toBeLessThanOrEqual(0);
      };

      // Goes to the last step of the wizard, with these agents already there.
      const waitStep = async (page: Page, agents: ReturnType<typeof agent>[]) => {
        const setAgents = await stubAgents(page, agents);
        await page.goto("orgs/test/organization/private-locations/register");
        await page.getByTestId(`wizard-region-${SLUG}`).click();
        await page.getByTestId("wizard-mint-token").click();
        await page.getByTestId("wizard-continue-to-run").click();
        await page.getByTestId("wizard-continue-to-wait").click();
        await expect(page.getByTestId("wizard-step-waiting")).toBeVisible();
        return setAgents;
      };

      test("the wizard warns about a second agent with less access, until it is fixed", async ({
        authenticatedPage: page,
      }) => {
        const first = agent("1", ALL, "0.80.0");
        const setAgents = await waitStep(page, [first]);
        const card = page.getByTestId("wizard-step-success");

        // Listed as soon as it enrolls, before it says what it reaches.
        setAgents([first, agent("2", null)]);
        await expect(card).toHaveAttribute("data-access", "checking", { timeout: 15_000 });
        await expect(page.getByTestId("wizard-checking-networks")).toBeVisible();
        await expect(page.getByTestId("lan-access-mismatch")).toHaveCount(0);

        setAgents([first, agent("2", PUBLIC, "0.80.0")]);
        await expect(card).toHaveAttribute("data-access", "different", { timeout: 15_000 });
        await expect(card).toContainText("Agent connected!");
        await expect(page.getByTestId("lan-access-mismatch-agents")).toHaveText("Agents to change: 2");
        await expect(page.getByTestId("lan-access-mismatch-setting").locator("code")).toHaveText(
          "SP_AGENT_ALLOWED_NETWORKS=all",
        );
        await expect(page.getByTestId("wizard-create-check")).toBeVisible();
        await noSidewaysScroll(page);

        setAgents([first, agent("2", ALL, "0.80.0")]);
        await expect(card).toHaveAttribute("data-access", "same", { timeout: 15_000 });
        await expect(page.getByTestId("lan-access-mismatch")).toHaveCount(0);
      });

      test("the wizard says nothing more for an older agent next to one that reaches everything", async ({ authenticatedPage: page }) => {
        const first = agent("1", ALL, "0.80.0");
        const setAgents = await waitStep(page, [first]);
        const card = page.getByTestId("wizard-step-success");

        // An older agent does not report it: it reaches everything.
        setAgents([first, agent("2", null, "0.70.0")]);
        await expect(card).toHaveAttribute("data-access", "same", { timeout: 15_000 });
        await expect(page.getByTestId("wizard-checking-networks")).toHaveCount(0);
        await expect(page.getByTestId("lan-access-mismatch")).toHaveCount(0);
      });

      test("a second agent that reports the same access from the start gets the plain success", async ({
        authenticatedPage: page,
      }) => {
        const first = agent("1", PUBLIC, "0.80.0");
        const setAgents = await waitStep(page, [first]);
        const card = page.getByTestId("wizard-step-success");

        setAgents([first, agent("2", PUBLIC, "0.80.0")]);
        await expect(card).toBeVisible({ timeout: 15_000 });
        await expect(card).toHaveAttribute("data-access", "same");
        await expect(card).toContainText("Agent connected!");
        await expect(page.getByTestId("wizard-create-check")).toBeVisible();
        await expect(page.getByTestId("wizard-checking-networks")).toHaveCount(0);
        await expect(page.getByTestId("lan-access-mismatch")).toHaveCount(0);
        await noSidewaysScroll(page);
      });

      test("an agent that never reports is not waited for", async ({ authenticatedPage: page }) => {
        await page.clock.install();
        const first = agent("1", PUBLIC, "0.80.0");
        const setAgents = await waitStep(page, [first]);
        const card = page.getByTestId("wizard-step-success");

        setAgents([first, agent("2", null)]);
        await expect(card).toHaveAttribute("data-access", "checking", { timeout: 15_000 });
        await page.clock.fastForward(31_000);
        await expect(card).toHaveAttribute("data-access", "same");
        await expect(page.getByTestId("lan-access-mismatch")).toHaveCount(0);
      });

      test("the first agent of a location has nothing to be compared with", async ({ authenticatedPage: page }) => {
        const setAgents = await waitStep(page, []);

        setAgents([agent("1", null)]);
        await expect(page.getByTestId("wizard-step-success")).toHaveAttribute("data-access", "same", {
          timeout: 15_000,
        });
      });

      test("the list marks the location whose agents differ, and no other one", async ({
        authenticatedPage: page,
      }) => {
        const auth = await headers(page);
        const other = `${SLUG}-two`;
        await page.request.delete(`${API_BASE}/api/v1/orgs/test/private-regions/${other}`, { headers: auth });
        const created = await page.request.post(`${API_BASE}/api/v1/orgs/test/private-regions`, {
          headers: auth,
          data: { slug: other, name: "E2E LAN DC two" },
        });
        expect(created.ok()).toBeTruthy();

        try {
          await stubAgents(page, [
            agent("1", ALL, "0.80.0"),
            agent("2", PUBLIC, "0.80.0"),
            { ...agent("3", PUBLIC, "0.80.0"), region: `@${other}` },
            { ...agent("4", PUBLIC, "0.80.0"), region: `@${other}` },
          ]);

          await page.goto("orgs/test/organization/private-locations");
          const badge = page.getByTestId(`lan-access-mismatch-badge-${SLUG}`);
          await expect(badge).toHaveText("Different network access");
          await expect(page.getByTestId(`private-region-${other}`)).toBeVisible();
          await expect(page.getByTestId(`lan-access-mismatch-badge-${other}`)).toHaveCount(0);

          await badge.click();
          await expect(page).toHaveURL(new RegExp(`/private-locations/regions/${SLUG}$`));
          await expect(page.getByTestId("lan-access-mismatch-setting")).toBeVisible();
          await noSidewaysScroll(page);
        } finally {
          await page.request.delete(`${API_BASE}/api/v1/orgs/test/private-regions/${other}`, { headers: auth });
        }
      });
    });
  }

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
