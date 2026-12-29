import { test, expect, getAuthToken, mockSloCoverage } from "./fixtures";
import { expandSection } from "./section-helpers";

// Result script (spec 2026-12-29-01): JavaScript judging the result of a check
// of any type, edited in its own section of the check form.

// One line on purpose: the script goes into a CodeMirror editor, which indents
// what follows a line break by itself.
const SCRIPT = 'return { status: value.rows > 0 ? "up" : "down", output: { message: value.rows + " rows" } };';

test.beforeEach(async ({ authenticatedPage }) => {
  await mockSloCoverage(authenticatedPage);
});

test.describe("Result script", () => {
  test("judges the data of a heartbeat, and survives another edit", async ({ authenticatedPage }) => {
    const page = authenticatedPage;
    const auth = { Authorization: `Bearer ${await getAuthToken(page)}` };

    const created = await page.request.post("/api/v1/orgs/test/checks", {
      headers: auth,
      data: { name: `Result script ${Date.now()}`, type: "heartbeat", period: "00:10:00", config: {} },
    });
    expect(created.ok()).toBeTruthy();
    const { uid, config } = await created.json();

    try {
      await page.goto(`orgs/test/checks/${uid}/edit?section=result-script`);
      await expect(page.getByTestId("section-result-script-trigger")).toHaveAttribute("data-state", "open");

      const editor = page.getByTestId("check-result-script").locator(".cm-content");

      // A script that does not compile is refused, next to the editor.
      await editor.fill("return (;");
      await page.getByTestId("check-submit-button").click();
      await expect(page.locator("#check-result-script-error")).toContainText("syntax error");

      await editor.fill(SCRIPT);
      await page.getByTestId("check-submit-button").click();
      await page.waitForURL((url) => !url.pathname.endsWith("/edit"));

      const stored = await (await page.request.get(`/api/v1/orgs/test/checks/${uid}`, { headers: auth })).json();
      expect(stored.config.resultScript).toBe(SCRIPT);
      expect(stored.config.token).toBe(config.token);

      const beat = async (rows: number) =>
        page.request.post(`/api/v1/heartbeat/test/${uid}`, {
          headers: { Authorization: `Bearer ${config.token}` },
          data: { rows },
        });
      expect((await beat(0)).ok()).toBeTruthy();

      await page.goto(`orgs/test/checks/${uid}`);
      await expect(page.getByTestId("check-last-result")).toContainText("0 rows");
      await expect(page.getByTestId("check-config-resultScript")).toContainText("value.rows");

      // Emptying the editor removes the script.
      await page.goto(`orgs/test/checks/${uid}/edit?section=result-script`);
      await editor.fill("");
      await page.getByTestId("check-submit-button").click();
      await page.waitForURL((url) => !url.pathname.endsWith("/edit"));

      const cleared = await (await page.request.get(`/api/v1/orgs/test/checks/${uid}`, { headers: auth })).json();
      expect(cleared.config.resultScript).toBeUndefined();
      expect(cleared.config.token).toBe(config.token);
    } finally {
      await page.request.delete(`/api/v1/orgs/test/checks/${uid}`, { headers: auth });
    }
  });

  test("is refused beside JSON assertions", async ({ authenticatedPage }) => {
    const page = authenticatedPage;
    const headers = { Authorization: `Bearer ${await getAuthToken(page)}` };

    const created = await page.request.post("/api/v1/orgs/test/checks", {
      headers,
      data: {
        name: `Assertions ${Date.now()}`,
        type: "http",
        enabled: false,
        config: {
          url: "https://acme.com",
          jsonPathAssertions: { type: "assertion", path: "$.status", operator: "eq", value: "ok" },
        },
      },
    });
    expect(created.ok()).toBeTruthy();
    const { uid } = await created.json();

    try {
      await page.goto(`orgs/test/checks/${uid}/edit?section=result-script`);
      await page.getByTestId("check-result-script").locator(".cm-content").fill("return true;");
      await page.getByTestId("check-submit-button").click();
      await expect(page.locator("#check-result-script-error")).toContainText("not both");
    } finally {
      await page.request.delete(`/api/v1/orgs/test/checks/${uid}`, { headers });
    }
  });

  test("is offered on an active check, and not on a script check", async ({ authenticatedPage }) => {
    const page = authenticatedPage;

    await page.goto("orgs/test/checks/new?checkType=http");
    await expandSection(page, "section-result-script-trigger");
    await expect(page.getByTestId("check-result-script")).toBeVisible();

    await page.goto("orgs/test/checks/new?checkType=js");
    await expect(page.getByTestId("check-script")).toBeVisible();
    await expect(page.getByTestId("section-result-script-trigger")).toHaveCount(0);
  });
});
