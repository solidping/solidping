import { test, expect, API_BASE, uniqueStamp, type Page } from "./fixtures";

// GHSA-jccr-gw48-wq9m: creating, editing and deleting an integration is
// admin-only. A `user` member still sees the integrations and can send a test,
// but the dashboard hides every control that changes them, and the server
// refuses the raw writes.
test.describe("Integration writes are admin-only", () => {
  const password = "Strong-Pass-123!";

  interface Session {
    accessToken: string;
    refreshToken?: string;
    expiresIn?: number;
  }

  async function seedUser(page: Page, email: string): Promise<void> {
    const resp = await page.request.post(`${API_BASE}/api/v1/test/users`, {
      data: { email, password, name: email },
    });
    if (resp.status() !== 201) {
      test.skip(
        true,
        `test user-seed endpoint unavailable (server not in SP_RUNMODE=test?): ${resp.status()}`,
      );
    }
  }

  async function login(page: Page, email: string, org?: string): Promise<Session> {
    const resp = await page.request.post(`${API_BASE}/api/v1/auth/login`, {
      data: org ? { org, email, password } : { email, password },
    });
    expect(resp.status()).toBe(200);
    return (await resp.json()) as Session;
  }

  // seedOrg creates an owner, their org, one webhook integration in it and a
  // `user` member, and returns what the tests need.
  async function seedOrg(page: Page) {
    const stamp = uniqueStamp();
    const ownerEmail = `integ-gate-owner-${stamp}@unknown.example`;
    const memberEmail = `integ-gate-user-${stamp}@unknown.example`;
    await seedUser(page, ownerEmail);
    await seedUser(page, memberEmail);

    const ownerLogin = await login(page, ownerEmail);
    const orgSlug = `igate-${stamp}`;
    const orgResp = await page.request.post(`${API_BASE}/api/v1/orgs`, {
      headers: { Authorization: `Bearer ${ownerLogin.accessToken}` },
      data: { name: `Integ Gate ${stamp}`, slug: orgSlug },
    });
    expect(orgResp.status()).toBe(201);
    const ownerAuth = {
      Authorization: `Bearer ${((await orgResp.json()) as { accessToken: string }).accessToken}`,
    };

    const integrationResp = await page.request.post(
      `${API_BASE}/api/v1/orgs/${orgSlug}/integrations`,
      {
        headers: ownerAuth,
        data: {
          type: "webhook",
          name: `Gate Hook ${stamp}`,
          settings: { url: "https://acme.example/hook" },
        },
      },
    );
    expect(integrationResp.status()).toBe(201);
    const integrationUid = ((await integrationResp.json()) as { uid: string }).uid;

    const addResp = await page.request.post(`${API_BASE}/api/v1/orgs/${orgSlug}/members`, {
      headers: ownerAuth,
      data: { email: memberEmail, role: "user" },
    });
    expect(addResp.status()).toBe(201);

    return { orgSlug, integrationUid, ownerEmail, memberEmail };
  }

  async function useSession(page: Page, session: Session, slug: string) {
    await page.addInitScript(
      ({ accessToken, refreshToken, expiresIn, slug }) => {
        localStorage.setItem("solidping_session_token", accessToken as string);
        if (refreshToken) {
          localStorage.setItem("solidping_refresh_token", refreshToken as string);
        }
        if (expiresIn) {
          localStorage.setItem(
            "solidping_expires_at",
            String(Date.now() + Number(expiresIn) * 1000),
          );
          localStorage.setItem("solidping_expires_in", String(expiresIn));
        }
        localStorage.setItem("solidping_org", slug as string);
      },
      {
        accessToken: session.accessToken,
        refreshToken: session.refreshToken ?? "",
        expiresIn: session.expiresIn ?? 0,
        slug,
      },
    );
  }

  test("a user member sees the integrations but no create, edit or delete control", async ({
    page,
  }) => {
    const { orgSlug, integrationUid, memberEmail } = await seedOrg(page);
    const session = await login(page, memberEmail, orgSlug);

    // Server side first: the raw writes are refused.
    const auth = { Authorization: `Bearer ${session.accessToken}` };
    const item = `${API_BASE}/api/v1/orgs/${orgSlug}/integrations/${integrationUid}`;
    const patch = await page.request.patch(item, { headers: auth, data: { enabled: false } });
    expect(patch.status()).toBe(403);
    const del = await page.request.delete(item, { headers: auth });
    expect(del.status()).toBe(403);
    const read = await page.request.get(item, { headers: auth });
    expect(read.status()).toBe(200);

    await useSession(page, session, orgSlug);

    await page.goto(`orgs/${orgSlug}/integrations`);
    await expect(page.getByTestId(`integration-row-${integrationUid}`)).toBeVisible({
      timeout: 10000,
    });
    await expect(page.getByTestId("integrations-admin-only-note")).toBeVisible();
    await expect(page.getByTestId("integrations-new")).toHaveCount(0);
    await expect(page.getByTestId("integration-edit")).toHaveCount(0);
    await expect(page.getByTestId("integration-delete")).toHaveCount(0);

    await page.goto(`orgs/${orgSlug}/integrations/${integrationUid}`);
    await expect(page.getByTestId("integration-admin-only-note")).toBeVisible({
      timeout: 10000,
    });
    await expect(page.getByTestId("integration-delete")).toHaveCount(0);
    await expect(page.getByTestId("integration-save")).toHaveCount(0);
    await expect(page.getByTestId("webhook-rotate-secret")).toHaveCount(0);

    await page.goto(`orgs/${orgSlug}/integrations/new`);
    await expect(page.getByTestId("integrations-new-admin-only")).toBeVisible({
      timeout: 10000,
    });
    await expect(page.getByTestId("group-notify")).toHaveCount(0);
  });

  // Installing over an existing integration can move the org's alerts to another
  // workspace: the API and the dashboard keep it for admins.
  test("a user member cannot reconnect an existing integration", async ({ page }) => {
    const { orgSlug, ownerEmail, memberEmail } = await seedOrg(page);
    const owner = await login(page, ownerEmail, orgSlug);
    const member = await login(page, memberEmail, orgSlug);
    const orgApi = `${API_BASE}/api/v1/orgs/${orgSlug}`;

    const create = async (type: string) => {
      const resp = await page.request.post(`${orgApi}/integrations`, {
        headers: { Authorization: `Bearer ${owner.accessToken}` },
        data: { type, name: `Gate ${type}`, settings: {} },
      });
      expect(resp.status()).toBe(201);
      return ((await resp.json()) as { uid: string }).uid;
    };
    const slackUid = await create("slack");
    const teamsUid = await create("msteams-bot");

    const attempt = async (session: Session, path: string, data: Record<string, string>) => {
      const resp = await page.request.post(`${orgApi}/integrations/${path}`, {
        headers: { Authorization: `Bearer ${session.accessToken}` },
        data,
      });
      return resp.status();
    };
    expect(await attempt(member, "slack/install-url", { channelUid: slackUid })).toBe(403);
    expect(await attempt(owner, "slack/install-url", { channelUid: slackUid })).toBe(200);
    expect(await attempt(member, "slack/install-url", {})).toBe(200);
    expect(await attempt(member, "msteams/link-code", { connectionUid: teamsUid })).toBe(403);
    expect(await attempt(owner, "msteams/link-code", { connectionUid: teamsUid })).toBe(200);

    await useSession(page, member, orgSlug);
    await page.goto(`orgs/${orgSlug}/integrations/${slackUid}`);
    await expect(page.getByTestId("slack-not-connected")).toBeVisible({ timeout: 10000 });
    await expect(page.getByTestId("integration-admin-only-note")).toBeVisible();
    await expect(page.getByTestId("slack-install")).toHaveCount(0);

    await page.goto(`orgs/${orgSlug}/integrations/${teamsUid}`);
    await expect(page.getByTestId("msteams-bot-panel")).toBeVisible({ timeout: 10000 });
    await expect(page.getByTestId("msteams-bot-connect")).toHaveCount(0);
  });

  test("an admin reads the rule when a reconnect is refused", async ({ page }) => {
    const { orgSlug, ownerEmail } = await seedOrg(page);
    const session = await login(page, ownerEmail, orgSlug);
    const created = await page.request.post(`${API_BASE}/api/v1/orgs/${orgSlug}/integrations`, {
      headers: { Authorization: `Bearer ${session.accessToken}` },
      data: { type: "slack", name: "Gate Slack", settings: {} },
    });
    const { uid } = (await created.json()) as { uid: string };

    // The role was lowered while the page was open.
    await page.route("**/integrations/slack/install-url", (route) =>
      route.fulfill({
        status: 403,
        contentType: "application/json",
        body: JSON.stringify({ title: "Admin access required", code: "FORBIDDEN" }),
      }),
    );

    await useSession(page, session, orgSlug);
    await page.goto(`orgs/${orgSlug}/integrations/${uid}`);
    await page.getByTestId("slack-install").click({ timeout: 10000 });
    await expect(
      page.getByText("Only organization administrators can add, change or delete integrations."),
    ).toBeVisible();
  });

  test("an admin sees the create, edit and delete controls", async ({ page }) => {
    const { orgSlug, integrationUid, ownerEmail } = await seedOrg(page);
    const session = await login(page, ownerEmail, orgSlug);
    await useSession(page, session, orgSlug);

    await page.goto(`orgs/${orgSlug}/integrations`);
    const row = page.getByTestId(`integration-row-${integrationUid}`);
    await expect(row).toBeVisible({ timeout: 10000 });
    await expect(page.getByTestId("integrations-new")).toBeVisible();
    await expect(row.getByTestId("integration-edit")).toBeVisible();
    await expect(row.getByTestId("integration-delete")).toBeVisible();
    await expect(page.getByTestId("integrations-admin-only-note")).toHaveCount(0);

    await page.goto(`orgs/${orgSlug}/integrations/${integrationUid}`);
    await expect(page.getByTestId("integration-delete")).toBeVisible({ timeout: 10000 });
    await expect(page.getByTestId("integration-save")).toBeVisible();
    await expect(page.getByTestId("integration-admin-only-note")).toHaveCount(0);
  });
});
