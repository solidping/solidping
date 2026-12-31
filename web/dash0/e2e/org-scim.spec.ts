import { test, expect, API_BASE, uniqueStamp } from "./fixtures";

// Spec 2026-12-30-03: an owner connects an identity provider, which then sends
// people and a group. Runs in a throwaway org.
test("an owner connects an identity provider over SCIM", async ({ page }) => {
  const password = "Org-Scim-Pass-123!";
  const stamp = uniqueStamp();
  const email = `scim-owner-${stamp}@unknown.example`;
  const slug = `oscim-${stamp}`;

  const seeded = await page.request.post(`${API_BASE}/api/v1/test/users`, {
    data: { email, password, name: "Alice" },
  });
  if (seeded.status() !== 201) {
    test.skip(true, `test user-seed endpoint unavailable: ${seeded.status()}`);
  }
  const login = await page.request.post(`${API_BASE}/api/v1/auth/login`, {
    data: { email, password },
  });
  const { accessToken } = (await login.json()) as { accessToken: string };
  const createOrg = await page.request.post(`${API_BASE}/api/v1/orgs`, {
    headers: { Authorization: `Bearer ${accessToken}` },
    data: { name: `Org SCIM ${stamp}`, slug },
  });
  expect(createOrg.status()).toBe(201);

  await page.goto(`orgs/${slug}/login`);
  await page.getByTestId("login-email").fill(email);
  await page.getByTestId("login-password").fill(password);
  await page.getByTestId("login-submit").click();
  await page.waitForURL((url) => url.pathname.includes(`/orgs/${slug}`) && !url.pathname.endsWith("/login"));

  await page.goto(`orgs/${slug}/organization/identity-provider`);
  const createToken = async (name: string) => {
    await page.getByTestId("scim-name-input").fill(name);
    await page.getByTestId("scim-create").click();
    await expect(page.getByTestId("scim-token-name").first()).toHaveText(name);
    const shown = await page.getByTestId("scim-token-value").innerText();
    const value = /scim_[0-9a-f]+/.exec(shown)?.[0];
    expect(value).toBeTruthy();
    return value as string;
  };
  await expect(page.getByTestId("scim-create")).toBeDisabled();
  const token = await createToken("Okta");
  await expect(page.getByTestId("scim-base-url")).toContainText(`/api/v1/orgs/${slug}/scim/v2`);

  // The identity provider sends one person and a group.
  const scim = async (path: string, data: object) =>
    page.request.post(`${API_BASE}/api/v1/orgs/${slug}/scim/v2${path}`, {
      headers: { Authorization: `Bearer ${token}`, "Content-Type": "application/scim+json" },
      data: JSON.stringify(data),
    });
  const user = await scim("/Users", { userName: `scim-bob-${stamp}@unknown.example`, displayName: "Bob" });
  expect(user.status()).toBe(201);
  const { id } = (await user.json()) as { id: string };
  const group = await scim("/Groups", { displayName: "Site reliability", members: [{ value: id }] });
  expect(group.status()).toBe(201);

  // The token is not shown again, and the card counts what came.
  await page.reload();
  await expect(page.getByTestId("scim-counts")).toContainText(/1.*1/);
  await expect(page.getByTestId("scim-token")).toHaveCount(0);

  // The next token, with an end date, replaces it without a cut.
  await page.getByTestId("scim-token-expiry-select").click();
  await page.getByRole("option", { name: "1 year", exact: true }).click();
  const next = await createToken("Okta 2027");
  const rows = page.getByTestId("scim-token-row");
  await expect(rows).toHaveCount(2);
  await expect(rows.first().getByTestId("scim-token-expiry")).toContainText("Expires");
  const list = async (bearer: string) =>
    (
      await page.request.get(`${API_BASE}/api/v1/orgs/${slug}/scim/v2/Users`, {
        headers: { Authorization: `Bearer ${bearer}` },
      })
    ).status();
  expect(await list(token)).toBe(200);
  expect(await list(next)).toBe(200);
  await rows.last().getByTestId("scim-token-revoke").click();
  await page.getByTestId("scim-confirm").click();
  await expect(rows).toHaveCount(1);
  expect(await list(token)).toBe(401);
  expect(await list(next)).toBe(200);

  // The audit log names the identity provider, and who came in the team.
  await page.goto(`orgs/${slug}/organization/audit`);
  const joined = page.getByRole("row").filter({ has: page.getByTestId("audit-target-team-member") });
  await expect(joined).toHaveCount(1);
  await expect(joined).toContainText("Site reliability");
  await expect(joined).toContainText(`Bob (scim-bob-${stamp}@unknown.example)`);
  await expect(joined).toContainText("Identity provider (SCIM)");

  // The team is read-only but for the role it gives.
  await page.goto(`orgs/${slug}/organization/teams`);
  await expect(page.getByTestId("team-row-scim")).toBeVisible();
  await expect(page.getByTestId("team-row-delete")).toHaveCount(0);
  await page.getByTestId("team-row-link").click();
  await expect(page.getByTestId("team-member-row")).toHaveCount(1);
  await expect(page.getByTestId("team-name-input")).toBeDisabled();
  await expect(page.getByTestId("team-member-add")).toHaveCount(0);
  await page.getByTestId("team-role").click();
  await page.getByRole("option", { name: "Admin", exact: true }).click();
  await page.getByTestId("team-save").click();
  await expect(page.getByTestId("team-save")).toBeDisabled();
  await page.reload();
  await expect(page.getByTestId("team-role")).toContainText("Admin");

  // Disconnecting ends the token and hands the team back.
  await page.goto(`orgs/${slug}/organization/identity-provider`);
  await page.getByTestId("scim-disconnect").click();
  await page.getByTestId("scim-confirm").click();
  await expect(page.getByTestId("scim-disconnect")).toHaveCount(0);
  expect(await list(next)).toBe(401);
  await page.goto(`orgs/${slug}/organization/teams`);
  await expect(page.getByTestId("team-row-delete")).toBeVisible();
});
