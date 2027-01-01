import { test, expect } from "./fixtures";

// Spec 2026-12-21-03: Server -> Workers lists every live worker, the built-in
// workers of each server node included, with kind and version. Agent-only
// data stays on agent rows.

const base = {
  region: "eu-1",
  versionPinned: false,
  versionSupported: true,
  outdated: false,
  minVersion: "0.62.0",
  online: true,
  lastSeenAt: new Date().toISOString(),
};

test.describe("System workers", () => {
  test("lists a built-in worker with its kind and version, and an agent next to it", async ({
    authenticatedPage,
  }) => {
    const page = authenticatedPage;
    await page.route("**/api/v1/system/workers*", (route) =>
      route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({
          data: [
            { ...base, uid: "node1", kind: "builtin", name: "node-1", slug: "node-1", version: "0.41.0", versionSupported: false },
            {
              ...base,
              uid: "agent1",
              kind: "org-agent",
              org: "test",
              name: "paris-agent",
              slug: "agent-1",
              version: "0.70.0",
              agentUid: "agent1",
              system: { os: "linux", arch: "amd64" },
            },
          ],
        }),
      }),
    );

    await page.goto("orgs/test/server/workers");

    await expect(page.getByTestId("worker-row-node1")).toBeVisible();
    await expect(page.getByTestId("worker-kind-node1")).toHaveText("Built-in");
    await expect(page.getByTestId("worker-version-node1")).toContainText("0.41.0");
    await expect(page.getByTestId("worker-kind-agent1")).toHaveText("Org agent");
    await expect(page.getByTestId("worker-version-agent1")).toContainText("0.70.0");

    // Agent-only data is absent on the built-in row.
    await expect(page.getByTestId("worker-system-node1")).toHaveText("unknown");
    await expect(page.getByTestId("worker-system-agent1")).toHaveText("linux/amd64");
  });

  test("shows an agent as the private locations page does", async ({ authenticatedPage }) => {
    const page = authenticatedPage;
    const board = {
      ...base,
      uid: "board",
      name: "office-board",
      region: "@office",
      version: "0.4.0",
      description: { device: "Acme Board", software: "esp32-agent", checkTypes: ["http"], capabilities: [] },
      system: null,
    };
    await page.route("**/api/v1/system/workers*", (route) =>
      route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({ data: [{ ...board, kind: "org-agent", org: "test", slug: "board", agentUid: "board" }] }),
      }),
    );
    await page.route("**/api/v1/orgs/test/agents*", (route) =>
      route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({
          data: [{ ...board, fingerprint: "fp", status: "active", enrolledAt: new Date().toISOString() }],
        }),
      }),
    );

    for (const [path, prefix] of [
      ["orgs/test/server/workers", "worker"],
      ["orgs/test/organization/private-locations", "agent"],
    ]) {
      await page.goto(path);
      await expect(page.getByTestId(`${prefix}-device-board`)).toHaveText("Acme Board");
      await expect(page.getByTestId(`${prefix}-system-board`)).toHaveCount(0);
      await expect(page.getByTestId(`${prefix}-software-board`)).toHaveText("esp32-agent");
      // Its own version: not compared with the server's.
      await expect(page.getByTestId(`${prefix}-version-board`)).toHaveAttribute("data-agent-version", "match");
      await expect(page.getByTestId(`${prefix}-online-board`)).toHaveText("Online");
    }
  });
});
