import type { Browser, Page } from "@playwright/test";
import { test, expect, API_BASE, uniqueStamp } from "./fixtures";
import { startFakeOIDCProvider, type FakeIdentity, type FakeOIDCProvider } from "./fake-oidc";

// Spec 2026-12-31-01: the identity provider of an organization, from the proof
// of its domain to the sign-in of its people. Runs in a throwaway org, with a
// provider of its own.

const CLIENT_ID = "acme-solidping";
const PASSWORD = "Org-Sso-Pass-123!";

interface Acme {
  slug: string;
  domain: string;
  owner: string;
}

async function seedOrg(page: Page): Promise<Acme> {
  const stamp = uniqueStamp();
  const acme = { slug: `idp-${stamp}`, domain: `idp-${stamp}.example`, owner: `alice@idp-${stamp}.example` };

  const seeded = await page.request.post(`${API_BASE}/api/v1/test/users`, {
    data: { email: acme.owner, password: PASSWORD, name: "Alice" },
  });
  test.skip(seeded.status() !== 201, `test user-seed endpoint unavailable: ${seeded.status()}`);

  const login = await page.request.post(`${API_BASE}/api/v1/auth/login`, {
    data: { email: acme.owner, password: PASSWORD },
  });
  const { accessToken } = (await login.json()) as { accessToken: string };
  const created = await page.request.post(`${API_BASE}/api/v1/orgs`, {
    headers: { Authorization: `Bearer ${accessToken}` },
    data: { name: `Acme ${stamp}`, slug: acme.slug },
  });
  expect(created.status()).toBe(201);

  return acme;
}

async function passwordSignIn(page: Page, acme: Acme) {
  await page.goto(`orgs/${acme.slug}/login`);
  await page.getByTestId("login-email").fill(acme.owner);
  await page.getByTestId("login-password").fill(PASSWORD);
  await page.getByTestId("login-submit").click();
  await expect(page.getByTestId("app-sidebar")).toBeVisible({ timeout: 15000 });
}

/** Makes an existing account a member of the organization of the signed-in owner. */
async function invite(page: Page, acme: Acme, email: string) {
  const owner = await page.evaluate(() => localStorage.getItem("solidping_session_token"));
  const invited = await page.request.post(`${API_BASE}/api/v1/orgs/${acme.slug}/invitations`, {
    headers: { Authorization: `Bearer ${owner}` },
    data: { email, role: "user" },
  });
  expect(invited.status(), await invited.text()).toBe(201);
  const { inviteUrl } = (await invited.json()) as { inviteUrl: string };

  const login = await page.request.post(`${API_BASE}/api/v1/auth/login`, {
    data: { email, password: PASSWORD },
  });
  const { accessToken } = (await login.json()) as { accessToken: string };
  const accepted = await page.request.post(`${API_BASE}/api/v1/auth/accept-invite`, {
    headers: { Authorization: `Bearer ${accessToken}` },
    data: { token: inviteUrl.split("/").pop() },
  });
  expect(accepted.ok(), await accepted.text()).toBe(true);
}

/** Runs a visit in a browser where nobody is signed in. */
async function signedOut(browser: Browser, visit: (page: Page) => Promise<void>) {
  const context = await browser.newContext();
  try {
    await visit(await context.newPage());
  } finally {
    await context.close();
  }
}

test.describe("Identity provider of an organization", () => {
  let idp: FakeOIDCProvider;
  let person: FakeIdentity;

  test.beforeAll(async () => {
    idp = await startFakeOIDCProvider({ clientId: CLIENT_ID, identity: () => person });
  });

  test.afterAll(async () => {
    await idp.close();
  });

  /** Verifies the domain and connects the provider: over the API, the pages are covered first. */
  async function connect(page: Page, acme: Acme) {
    const token = await page.evaluate(() => localStorage.getItem("solidping_session_token"));
    const call = async (method: string, path: string, data?: object) => {
      const answer = await page.request.fetch(`${API_BASE}/api/v1/orgs/${acme.slug}${path}`, {
        method,
        headers: { Authorization: `Bearer ${token}` },
        ...(data && { data }),
      });
      expect(answer.ok(), `${method} ${path}: ${await answer.text()}`).toBe(true);
      return answer.status() === 204 ? undefined : await answer.json();
    };
    const domain = await call("POST", "/domains", { domain: acme.domain });
    await page.request.put(`${API_BASE}/api/v1/test/dns-txt`, {
      data: { name: domain.record.name, values: [domain.record.value] },
    });
    await call("POST", `/domains/${domain.uid}/check`);
    await call("POST", "/identity-provider", { name: "Acme SSO" });
    await call("PUT", "/identity-provider/draft", {
      settings: { issuer: idp.issuer, clientId: CLIENT_ID, preset: "other" },
      clientSecret: "acme-secret",
    });

    person = { sub: "alice", email: acme.owner, name: "Alice" };
    await page.goto(`orgs/${acme.slug}/organization/identity-provider`);
    await page.getByTestId("connection-test").click();
    await expect(page.getByTestId("test-result")).toHaveAttribute("data-status", "passed", {
      timeout: 20000,
    });
    await page.getByTestId("connection-activate").click();
    await expect(page.getByTestId("connection-status")).toHaveText("In use");
  }

  test("an owner proves the domain, connects the provider, and the team signs in", async ({
    page,
    browser,
  }) => {
    const acme = await seedOrg(page);
    await passwordSignIn(page, acme);
    await page.goto(`orgs/${acme.slug}/organization/identity-provider`);

    // The domain: refused without its DNS record, verified with it.
    await page.getByTestId("domain-input").fill(acme.domain);
    await page.getByTestId("domain-add").click();
    const domain = page.getByTestId(`domain-row-${acme.domain}`);
    await expect(domain.getByTestId("domain-status")).toHaveText("Waiting for the DNS record");
    await domain.getByTestId("domain-check").click();
    await expect(domain.getByTestId("domain-check-result")).toContainText("No record found");

    const text = await domain.innerText();
    const name = text.split(/\s+/).find((word) => word.endsWith(`.${acme.domain}`));
    const value = /solidping-\S+=\S+/.exec(text)?.[0];
    const published = await page.request.put(`${API_BASE}/api/v1/test/dns-txt`, {
      data: { name, values: [value] },
    });
    expect(published.status()).toBe(204);
    await domain.getByTestId("domain-check").click();
    await expect(domain.getByTestId("domain-status")).toHaveText("Verified");

    // The connection: the addresses for the provider come first.
    await page.getByTestId("connection-name").fill("Acme SSO");
    await page.getByTestId("connection-set-up").click();
    await expect(page.getByTestId("redirect-uri")).toContainText("/api/v1/auth/sso/");
    await page.getByTestId("connection-provider").click();
    await page.getByTestId("connection-provider-other").click();

    // A mistake is said on its field.
    await page.getByTestId("connection-address").fill(`${idp.issuer}/nowhere`);
    await page.getByTestId("connection-client-id").fill(CLIENT_ID);
    await page.getByTestId("connection-client-secret").fill("acme-secret");
    await page.getByTestId("connection-save").click();
    await expect(page.getByTestId("connection-issuer-error")).toBeVisible();

    // Saving goes to the provider and comes back with what a sign-in would do.
    person = { sub: "alice", email: acme.owner, name: "Alice" };
    await page.getByTestId("connection-address").fill(idp.issuer);
    await page.getByTestId("connection-save").click();
    const result = page.getByTestId("test-result");
    await expect(result).toHaveAttribute("data-status", "passed", { timeout: 20000 });
    await expect(result).toContainText(`existing account of ${acme.owner}`);
    await expect(page.getByTestId("connection-status")).toHaveText("Not in use yet");
    await page.getByTestId("connection-activate").click();
    await expect(page.getByTestId("connection-status")).toHaveText("In use");

    // A colleague without an account: the button of the organization's sign-in page.
    person = { sub: "bob", email: `bob@${acme.domain}`, name: "Bob" };
    await signedOut(browser, async (visitor) => {
      await visitor.goto(`orgs/${acme.slug}/login`);
      await expect(visitor.getByTestId("login-oauth-org")).toContainText("Acme SSO");
      await visitor.getByTestId("login-oauth-org").click();
      await expect(visitor.getByTestId("app-sidebar")).toBeVisible({ timeout: 20000 });
      await expect(visitor).toHaveURL(new RegExp(`/orgs/${acme.slug}`));
    });

    // Without knowing the organization: the domain of the address finds it.
    await signedOut(browser, async (visitor) => {
      await visitor.goto("orgs/test/login");
      await visitor.getByTestId("sso-lookup-open").click();
      await visitor.getByTestId("sso-lookup-email").fill("bob@nobody-verified.example");
      await visitor.getByTestId("sso-lookup-submit").click();
      await expect(visitor.getByTestId("sso-lookup-error")).toBeVisible();
      await visitor.getByTestId("sso-lookup-email").fill(person.email);
      await visitor.getByTestId("sso-lookup-submit").click();
      await expect(visitor.getByTestId("app-sidebar")).toBeVisible({ timeout: 20000 });
      await expect(visitor).toHaveURL(new RegExp(`/orgs/${acme.slug}`));
    });

    // Another domain is refused, with a reference that the owner finds.
    person = { sub: "eve", email: "eve@elsewhere.example", name: "Eve" };
    let reference = "";
    await signedOut(browser, async (visitor) => {
      await visitor.goto(`orgs/${acme.slug}/login`);
      await visitor.getByTestId("login-oauth-org").click();
      await visitor.waitForURL(/error=SSO_REFUSED/, { timeout: 20000 });
      reference = new URL(visitor.url()).searchParams.get("error_description") ?? "";
      expect(reference).not.toBe("");
      await expect(visitor.getByTestId("login-form")).toBeVisible();
      await expect(visitor.locator("body")).toContainText(reference);
    });
    await page.reload();
    const refusal = page.getByTestId("refusal-row").first();
    await expect(refusal).toContainText(reference);
    await expect(refusal).toContainText("eve@elsewhere.example");
    await expect(refusal.getByTestId("refusal-reason")).toContainText("not on a verified domain");
    await expect(page.getByTestId("linked-accounts")).toContainText("1");
  });

  test("a sign-in only finishes in the browser that started it", async ({ page, browser }) => {
    const acme = await seedOrg(page);
    await passwordSignIn(page, acme);
    await connect(page, acme);
    person = { sub: "alice", email: acme.owner, name: "Alice" };

    await signedOut(browser, async (starter) => {
      // The requests share the cookies of the browser, and stop before the callback.
      const providers = await starter.request.get(`${API_BASE}/api/v1/auth/providers?org=${acme.slug}`);
      const { data } = (await providers.json()) as { data: { type: string; loginUrl?: string }[] };
      const loginUrl = data.find(({ type }) => type === "org")?.loginUrl;
      expect(loginUrl).toBeTruthy();
      const login = await starter.request.get(`${API_BASE}${loginUrl}`, { maxRedirects: 0 });
      const consent = await starter.request.get(login.headers().location, { maxRedirects: 0 });
      const callback = consent.headers().location;
      expect(callback).toContain("/callback?");

      await signedOut(browser, async (other) => {
        await other.goto(callback);
        await expect(other.getByTestId("login-email")).toBeVisible({ timeout: 20000 });
        await expect(other).toHaveURL(/error=INVALID_STATE/);
      });

      await starter.goto(callback);
      await expect(starter.getByTestId("app-sidebar")).toBeVisible({ timeout: 20000 });
    });
  });

  test("an address given to another person waits for a decision of the owner", async ({
    page,
    browser,
  }) => {
    const acme = await seedOrg(page);
    await passwordSignIn(page, acme);

    await connect(page, acme);

    const visit = (landed: (visitor: Page) => Promise<void>) =>
      signedOut(browser, async (visitor) => {
        await visitor.goto(`orgs/${acme.slug}/login`);
        await visitor.getByTestId("login-oauth-org").click();
        await landed(visitor);
      });
    const letIn = async (visitor: Page) => {
      await expect(visitor.getByTestId("app-sidebar")).toBeVisible({ timeout: 20000 });
    };

    person = { sub: "bob-1", email: `bob@${acme.domain}`, name: "Bob" };
    await visit(letIn);

    // The provider gives the address to another account.
    person = { sub: "bob-2", email: `bob@${acme.domain}`, name: "Bob" };
    await visit((visitor) => visitor.waitForURL(/error=SSO_REFUSED/, { timeout: 20000 }));

    await page.reload();
    await page.getByTestId("refusal-decide").click();
    await expect(page.getByTestId("refusal-dialog")).toContainText(`bob@${acme.domain}`);
    await page.getByTestId("refusal-same_person").click();
    await expect(page.getByTestId("refusal-dialog")).toHaveCount(0);
    await visit(letIn);
  });

  test("an owner manages the accounts of the domain: only the provider opens them", async ({
    page,
    browser,
  }) => {
    const acme = await seedOrg(page);
    const bob = { sub: "bob", email: `bob@${acme.domain}`, name: "Bob" };
    const seeded = await page.request.post(`${API_BASE}/api/v1/test/users`, {
      data: { email: bob.email, password: PASSWORD, name: "Bob" },
    });
    expect(seeded.status()).toBe(201);
    await passwordSignIn(page, acme);
    await connect(page, acme);

    // The switch says who it concerns, and refuses to lock its owner out.
    const domain = page.getByTestId(`domain-row-${acme.domain}`);
    await domain.getByTestId("domain-managed").click();
    const dialog = page.getByTestId("domain-manage-dialog");
    await expect(dialog.getByTestId("domain-manage-members")).toContainText(acme.owner);
    await expect(dialog.getByTestId("domain-manage-never")).toHaveCount(1);
    await expect(dialog.getByTestId("domain-manage-others")).toContainText("1");
    await expect(dialog.getByTestId("domain-manage-warning")).toHaveCount(2);
    await dialog.getByTestId("domain-manage-dialog-confirm").click();
    await expect(dialog.getByTestId("domain-manage-problem")).toContainText("Sign in with your identity provider");
    await dialog.getByTestId("domain-manage-dialog-cancel").click();
    await expect(domain.getByTestId("domain-managed")).not.toBeChecked();

    // Bob has a session of their own, opened with a password.
    const bobs = await browser.newContext();
    const visitor = await bobs.newPage();
    const typePassword = async () => {
      await visitor.getByTestId("login-email").fill(bob.email);
      await visitor.getByTestId("login-password").fill(PASSWORD);
      await visitor.getByTestId("login-submit").click();
    };
    await visitor.goto("orgs/test/login");
    await typePassword();
    await visitor.waitForURL(/\/no-org/, { timeout: 15000 });

    // Alice signs in with the provider, then turns it on.
    await signedOut(browser, async (owner) => {
      person = { sub: "alice", email: acme.owner, name: "Alice" };
      await owner.goto(`orgs/${acme.slug}/login`);
      await owner.getByTestId("login-oauth-org").click();
      await expect(owner.getByTestId("app-sidebar")).toBeVisible({ timeout: 20000 });
      await owner.goto(`orgs/${acme.slug}/organization/identity-provider`);
      const row = owner.getByTestId(`domain-row-${acme.domain}`);
      await row.getByTestId("domain-managed").click();
      await expect(owner.getByTestId("domain-manage-never")).toHaveCount(0);
      await owner.getByTestId("domain-manage-dialog-confirm").click();
      await expect(owner.getByTestId("domain-manage-dialog")).toHaveCount(0);
      await expect(row.getByTestId("domain-managed")).toBeChecked();

      // Managed, it cannot be removed.
      await row.getByTestId("domain-remove").click();
      await owner.getByTestId("domain-remove-dialog-confirm").click();
      await expect(owner.locator("[data-sonner-toast]")).toContainText("Stop managing them first");
    });

    // The session of Bob stops at once, and says where to go.
    await visitor.reload();
    await visitor.waitForURL(/\/sso-required/, { timeout: 15000 });
    await expect(visitor.getByTestId("sso-required-subtitle")).toContainText(acme.domain);
    await expect(visitor.getByTestId("sso-required-org")).toBeVisible();

    // The password is refused, and the way in offered.
    await visitor.getByTestId("sso-required-other-way").click();
    await visitor.waitForURL(/\/login/, { timeout: 15000 });
    await typePassword();
    await expect(visitor.getByTestId("provider-sign-in")).toContainText("Acme SSO");
    await expect(visitor.getByTestId("login-error")).toHaveCount(0);
    person = bob;
    await visitor.getByTestId("provider-sign-in-continue").click();
    await expect(visitor.getByTestId("app-sidebar")).toBeVisible({ timeout: 20000 });

    // The account says who manages it, and can do less.
    await visitor.goto(`orgs/${acme.slug}/account/profile`);
    await expect(visitor.getByTestId("profile-email-managed")).toContainText("Acme SSO");
    await expect(visitor.getByTestId("profile-new-email")).toHaveCount(0);
    await visitor.goto(`orgs/${acme.slug}/account/organizations`);
    await expect(visitor.getByTestId(`organization-row-${acme.slug}`)).toBeVisible();
    await expect(visitor.getByTestId("new-organization-button")).toHaveCount(0);
    await bobs.close();
  });

  test("a contractor links their own account, which the provider then opens for this organization only", async ({
    page,
    browser,
  }) => {
    const acme = await seedOrg(page);
    // Dana has an account and an organization of their own, and is invited.
    const home = await seedOrg(page);
    const dana = { sub: "dana", email: home.owner, name: "Dana" };
    await passwordSignIn(page, acme);
    await connect(page, acme);
    await invite(page, acme, dana.email);

    const throughProvider = async (visitor: Page) => {
      person = dana;
      await visitor.goto(`orgs/${acme.slug}/login`);
      await visitor.getByTestId("login-oauth-org").click();
    };

    await signedOut(browser, async (visitor) => {
      await throughProvider(visitor);

      // The provider's word is not enough: the account is not Acme's.
      await expect(visitor.getByTestId("sso-link-description")).toContainText(dana.email, {
        timeout: 20000,
      });
      await expect(visitor.getByTestId("sso-link-confirm")).toHaveCount(0);
      await visitor.getByTestId("sso-link-sign-in").click();
      await visitor.getByTestId("login-email").fill(dana.email);
      await visitor.getByTestId("login-password").fill(PASSWORD);
      await visitor.getByTestId("login-submit").click();
      await expect(visitor.getByTestId("sso-link-effect")).toContainText("Acme SSO");
      await visitor.getByTestId("sso-link-confirm").click();
      await expect(visitor.getByTestId("app-sidebar")).toBeVisible({ timeout: 20000 });
      await expect(visitor).toHaveURL(new RegExp(`/orgs/${acme.slug}`));
    });

    // The next time goes straight in, to this organization and nothing else.
    await signedOut(browser, async (visitor) => {
      await throughProvider(visitor);
      await expect(visitor.getByTestId("app-sidebar")).toBeVisible({ timeout: 20000 });

      await visitor.goto(`orgs/${acme.slug}/account/organizations`);
      await expect(visitor.getByTestId(`organization-row-${acme.slug}`)).toBeVisible();
      await expect(visitor.getByTestId(`organization-row-${home.slug}`)).toHaveCount(0);
      await expect(visitor.getByTestId("new-organization-button")).toHaveCount(0);
      await visitor.goto(`orgs/${acme.slug}/account/security`);
      await expect(visitor.getByTestId("limited-session")).toContainText("Acme SSO");
      await expect(visitor.getByTestId("password-submit-button")).toHaveCount(0);

      // Their own organization is one sign-in away.
      await visitor.goto(`orgs/${home.slug}/checks`);
      await visitor.getByTestId("limited-session-other-way").click({ timeout: 20000 });
      await visitor.waitForURL(new RegExp(`/orgs/${home.slug}/login`), { timeout: 15000 });
      await visitor.getByTestId("login-email").fill(dana.email);
      await visitor.getByTestId("login-password").fill(PASSWORD);
      await visitor.getByTestId("login-submit").click();
      await visitor.waitForURL(new RegExp(`/orgs/${home.slug}/checks`), { timeout: 20000 });
      await visitor.goto(`orgs/${home.slug}/account/security`);
      await expect(visitor.getByTestId("password-submit-button")).toBeVisible();
      await expect(visitor.getByTestId("limited-session")).toHaveCount(0);
    });
  });
});
