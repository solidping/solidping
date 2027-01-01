import { test, expect, API_BASE, uniqueStamp } from "./fixtures";

// Spec 2027-01-01-05: a viewer gets the number of recipients of a report
// schedule, never the addresses. The Organization section is for admins, so a
// viewer meets these pages when they are demoted while the dashboard is open:
// the API already answers them as a viewer, and the pages must show the count
// rather than a schedule without recipients.
test.describe("Uptime report schedules (viewer)", () => {
  test("a member demoted to viewer sees the count, not the addresses", async ({ page }) => {
    const stamp = uniqueStamp();
    const password = "Strong-Pass-123!";
    const ownerEmail = `report-owner-${stamp}@unknown.example`;
    const memberEmail = `report-member-${stamp}@unknown.example`;
    const recipients = [`first-${stamp}@acme.example`, `second-${stamp}@acme.example`];

    for (const email of [ownerEmail, memberEmail]) {
      const resp = await page.request.post(`${API_BASE}/api/v1/test/users`, {
        data: { email, password, name: "Report Test" },
      });
      expect(resp.status()).toBe(201);
    }

    const ownerLogin = await page.request.post(`${API_BASE}/api/v1/auth/login`, {
      data: { email: ownerEmail, password },
    });
    expect(ownerLogin.status()).toBe(200);
    const orgSlug = `report-${stamp}`;
    const orgResp = await page.request.post(`${API_BASE}/api/v1/orgs`, {
      headers: { Authorization: `Bearer ${(await ownerLogin.json()).accessToken}` },
      data: { name: `Report Co ${stamp}`, slug: orgSlug },
    });
    expect(orgResp.status()).toBe(201);
    const ownerAuth = { Authorization: `Bearer ${(await orgResp.json()).accessToken}` };
    const orgApi = `${API_BASE}/api/v1/orgs/${orgSlug}`;

    const name = `Acme digest ${stamp}`;
    const created = await page.request.post(`${orgApi}/report-schedules`, {
      headers: ownerAuth,
      data: { name, frequency: "monthly", recipients },
    });
    expect(created.status()).toBe(201);
    const { uid } = await created.json();

    const added = await page.request.post(`${orgApi}/members`, {
      headers: ownerAuth,
      data: { email: memberEmail, role: "admin" },
    });
    expect(added.status()).toBe(201);
    const member = await added.json();

    const login = await page.request.post(`${API_BASE}/api/v1/auth/login`, {
      data: { org: orgSlug, email: memberEmail, password },
    });
    expect(login.status()).toBe(200);
    const session = await login.json();
    await page.addInitScript(
      ({ accessToken, refreshToken, expiresIn, slug }) => {
        localStorage.setItem("solidping_session_token", accessToken);
        localStorage.setItem("solidping_refresh_token", refreshToken);
        localStorage.setItem("solidping_expires_at", String(Date.now() + expiresIn * 1000));
        localStorage.setItem("solidping_expires_in", String(expiresIn));
        localStorage.setItem("solidping_org", slug);
      },
      {
        accessToken: session.accessToken as string,
        refreshToken: session.refreshToken as string,
        expiresIn: session.expiresIn as number,
        slug: orgSlug,
      },
    );

    await page.goto(`orgs/${orgSlug}/organization/members`);
    const reportsTab = page.getByTestId("tab-nav").getByRole("link", { name: "Uptime reports" });
    await expect(reportsTab).toBeVisible();

    const demoted = await page.request.patch(`${orgApi}/members/${member.uid}`, {
      headers: ownerAuth,
      data: { role: "viewer" },
    });
    expect(demoted.status()).toBe(200);

    const listAnswer = page.waitForResponse((resp) => resp.url().endsWith("/report-schedules"));
    await reportsTab.click();
    const listBody = await (await listAnswer).text();
    for (const address of recipients) {
      expect(listBody).not.toContain(address);
    }

    const row = page.locator(`[data-testid="report-row"][data-report-name="${name}"]`);
    await expect(row).toContainText("2 recipients");

    const singleAnswer = page.waitForResponse((resp) => resp.url().endsWith(`/report-schedules/${uid}`));
    await row.getByRole("link", { name }).click();
    const singleBody = await (await singleAnswer).text();
    for (const address of recipients) {
      expect(singleBody).not.toContain(address);
    }

    await expect(page.getByTestId("report-recipient-count")).toHaveText("2 recipients");
    await expect(page.getByTestId("report-recipients")).toHaveCount(0);
    await expect(page.getByTestId("report-submit")).toBeDisabled();

    // Positive control: the owner still reads the addresses.
    const asOwner = await page.request.get(`${orgApi}/report-schedules/${uid}`, { headers: ownerAuth });
    expect(await asOwner.json()).toMatchObject({ recipients, recipientCount: 2 });
  });
});
