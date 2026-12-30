import { createHash, generateKeyPairSync, randomUUID, sign } from "node:crypto";
import { test, expect, API_BASE, uniqueStamp, type Page } from "./fixtures";

// Spec 2026-12-28-01: a check of a private location runs on one chosen agent.
// The agents are enrolled for real, with the signed HTTP call a small board
// makes. Each test has its own organization.

const PASSWORD = "Agent-Choice-Pass-123!";

interface Session {
  accessToken: string;
  refreshToken?: string;
  expiresIn?: number;
}

interface World {
  slug: string;
  owner: Session;
  /** Calls the API as the owner, and returns the JSON body. */
  api: <T>(method: string, path: string, data?: unknown) => Promise<T>;
  /** Enrolls an agent that runs docker checks, and returns its uid. */
  enroll: (name: string) => Promise<string>;
  /** Creates a docker check any agent of the location may run. */
  dockerCheck: (slug: string) => Promise<string>;
}

async function seedUser(page: Page, email: string): Promise<Session> {
  const user = await page.request.post(`${API_BASE}/api/v1/test/users`, {
    data: { email, password: PASSWORD, name: email.split("@")[0] },
  });
  expect(user.status()).toBe(201);

  const login = await page.request.post(`${API_BASE}/api/v1/auth/login`, { data: { email, password: PASSWORD } });
  expect(login.status()).toBe(200);

  return (await login.json()) as Session;
}

async function signIn(page: Page, session: Session, slug: string): Promise<void> {
  await page.addInitScript(
    ({ session, slug }) => {
      localStorage.setItem("solidping_session_token", session.accessToken);
      if (session.refreshToken) localStorage.setItem("solidping_refresh_token", session.refreshToken);
      if (session.expiresIn) {
        localStorage.setItem("solidping_expires_at", String(Date.now() + session.expiresIn * 1000));
        localStorage.setItem("solidping_expires_in", String(session.expiresIn));
      }
      localStorage.setItem("solidping_org", slug);
    },
    { session, slug },
  );
}

async function newWorld(page: Page): Promise<World> {
  const stamp = uniqueStamp();
  const slug = `agent-${stamp}`;
  const first = await seedUser(page, `agent-owner-${stamp}@unknown.example`);
  const created = await page.request.post(`${API_BASE}/api/v1/orgs`, {
    headers: { Authorization: `Bearer ${first.accessToken}` },
    data: { name: `Agent choice ${stamp}`, slug },
  });
  expect(created.status()).toBe(201);
  const owner = (await created.json()) as Session;

  const api = async <T>(method: string, path: string, data?: unknown): Promise<T> => {
    const resp = await page.request.fetch(`${API_BASE}/api/v1/orgs/${slug}${path}`, {
      method,
      headers: { Authorization: `Bearer ${owner.accessToken}` },
      data,
    });
    expect(resp.ok(), `${method} ${path}: ${await resp.text()}`).toBeTruthy();

    return (await resp.json()) as T;
  };

  await api("POST", "/private-regions", { slug: "office", name: "Office" });

  const enroll = async (name: string): Promise<string> => {
    const { token } = await api<{ token: string }>("POST", "/agent-enrollment-tokens", { regionSlug: "office" });
    const { publicKey, privateKey } = generateKeyPairSync("ed25519");
    const path = "/api/v1/agent/enroll-device";
    const body = JSON.stringify({
      ed25519PublicKey: publicKey.export({ type: "spki", format: "der" }).subarray(-32).toString("base64"),
      name,
      enrollmentToken: token,
      version: "0.1.0",
      device: "Acme Board",
      software: "acme-agent",
      checkTypes: ["docker"],
      capabilities: ["ipv4"],
    });
    const timestamp = new Date().toISOString();
    const nonce = randomUUID();
    const hash = createHash("sha256").update(body).digest("hex");
    const signature = sign(null, Buffer.from(`v2|POST|${path}|${timestamp}|${nonce}|${hash}`), privateKey);
    const resp = await page.request.post(`${API_BASE}${path}`, {
      headers: {
        "Content-Type": "application/json",
        "X-Sp-Timestamp": timestamp,
        "X-Sp-Nonce": nonce,
        "X-Sp-Signature": signature.toString("base64"),
        "X-Sp-Signature-Version": "2",
      },
      data: Buffer.from(body),
    });
    expect(resp.status()).toBe(200);

    return ((await resp.json()) as { agentUid: string }).agentUid;
  };

  const dockerCheck = async (checkSlug: string): Promise<string> =>
    (
      await api<{ uid: string }>("POST", "/checks", {
        name: checkSlug,
        slug: checkSlug,
        type: "docker",
        config: { containerName: checkSlug },
        regions: ["@office"],
      })
    ).uid;

  return { slug, owner, api, enroll, dockerCheck };
}

interface RelayedCheck {
  agentUid?: string | null;
  placement: string;
  regions: string[];
  config: { tunnelCheckUid?: string };
}

/** Opens the form of an ssh check that runs on the given agent. The board cannot
 * run it but relays, and the nas runs it: the location does both. */
async function openSshCheckOn(
  agent: "board" | "nas",
  page: Page,
  world: World,
): Promise<{ uid: string; board: string }> {
  const agents = { board: await world.enroll("board"), nas: await world.enroll("nas") };
  const { uid } = await world.api<{ uid: string }>("POST", "/checks", {
    name: "Bastion",
    slug: "bastion",
    type: "ssh",
    config: { host: "192.168.1.5", port: 22 },
    regions: ["@office"],
    agentUid: agents[agent],
  });
  await signIn(page, world.owner, world.slug);
  await page.route("**/api/v1/orgs/*/regions", async (route) => {
    const response = await route.fetch();
    const body = (await response.json()) as { data: { slug: string; capabilities?: Record<string, string> }[] };
    for (const region of body.data) {
      if (region.slug === "@office") region.capabilities = { relay: "yes", "check-type-ssh": "yes" };
    }
    await route.fulfill({ response, json: body });
  });
  await page.goto(`orgs/${world.slug}/checks/${uid}/edit`);

  return { uid, board: agents.board };
}

/** The saved check runs on SolidPing's servers, through the location. */
async function expectRelayed(world: World, uid: string): Promise<void> {
  const moved = await world.api<RelayedCheck>("GET", `/checks/${uid}`);
  expect(moved.agentUid ?? null).toBeNull();
  expect(moved.placement).toBe("auto");
  expect(moved.regions).not.toContain("@office");
  const { data } = await world.api<{ data: { uid: string }[] }>("GET", "/checks?type=private-location");
  expect(data.map((check) => check.uid)).toContain(moved.config.tunnelCheckUid);
}

/** Picks an option of the "Run on" select. */
async function runOn(page: Page, option: string): Promise<void> {
  await page.getByTestId("check-agent-select").click();
  await page.getByTestId(`check-agent-option-${option}`).click();
}

async function expectNoHorizontalScroll(page: Page): Promise<void> {
  const overflow = await page.evaluate(
    () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
  );
  expect(overflow).toBeLessThanOrEqual(1);
}

for (const viewport of [
  { name: "desktop", width: 1280, height: 900 },
  { name: "mobile", width: 375, height: 812 },
]) {
  test.describe(`The agent a check runs on (${viewport.name})`, () => {
    test.use({ viewport: { width: viewport.width, height: viewport.height } });

    test("offers to keep the checks before a second agent joins, then to move them at revocation", async ({
      page,
    }) => {
      const world = await newWorld(page);
      const umbrel = await world.enroll("umbrel");
      const web = await world.dockerCheck("web");
      await world.dockerCheck("cache");
      await signIn(page, world.owner, world.slug);

      // Nothing shows on the page itself while there is one agent.
      await page.goto(`orgs/${world.slug}/organization/private-locations`);
      await expect(page.getByTestId("private-region-office")).toBeVisible();
      await expect(page.getByTestId("keep-checks-offer-office")).toHaveCount(0);

      await page.getByTestId("mint-token-office").click();
      const dialog = page.getByTestId("keep-checks-dialog");
      await expect(dialog.getByTestId("keep-checks-list")).toContainText("web");
      await expect(dialog.getByTestId("keep-checks-list")).toContainText("cache");
      await expect(page.getByTestId("minted-token")).toHaveCount(0);

      await dialog.getByTestId("keep-checks-button").click();
      await expect(dialog.getByTestId("keep-checks-offer-office")).toHaveCount(0);
      await dialog.getByTestId("keep-checks-continue").click();
      await expect(page.getByTestId("minted-token")).toBeVisible();

      // The second agent joins: the checks stay on the first one.
      const nas = await world.enroll("nas");
      expect((await world.api<{ agentUid?: string }>("GET", `/checks/${web}`)).agentUid).toBe(umbrel);

      await page.reload();
      await expect(page.getByTestId(`agent-dedicated-checks-${umbrel}`)).toContainText("2 checks");

      // Revoking says what depends on the agent, and moves it.
      await page.getByTestId(`revoke-agent-${umbrel}`).click();
      await expect(page.getByTestId("revoke-agent-dedicated-checks")).toContainText("2 checks only run on umbrel");
      await page.getByTestId("move-agent-checks-target").click();
      await page.getByTestId(`move-agent-checks-target-option-${nas}`).click();
      await page.getByTestId("move-agent-checks-button").click();
      await expect(page.getByTestId("revoke-agent-dedicated-checks")).toHaveCount(0);
      await page.getByTestId("confirm-revoke-agent").click();
      await expect(page.getByTestId(`agent-dedicated-checks-${nas}`)).toContainText("2 checks");
      expect((await world.api<{ agentUid?: string }>("GET", `/checks/${web}`)).agentUid).toBe(nas);

      // Revoked without a move: the check page says so and links to the agent,
      // whose page moves the checks.
      await world.api("DELETE", `/agents/${nas}`);
      await page.goto(`orgs/${world.slug}/checks/${web}`);
      await expect(page.getByTestId("check-runs-on")).toContainText("Runs on nas");
      await expect(page.getByTestId("check-runs-on-status")).toHaveAttribute("data-status", "revoked");
      await expectNoHorizontalScroll(page);
      await page.getByTestId("check-agent-link").click();

      await expect(page.getByTestId("agent-checks-list")).toContainText("web");
      await expectNoHorizontalScroll(page);
      await page.getByTestId("move-agent-checks-target").click();
      await page.getByTestId("move-agent-checks-target-option-any").click();
      await page.getByTestId("move-agent-checks-button").click();
      await expect(page.getByTestId("agent-checks-count")).toContainText("No check");
      expect((await world.api<{ agentUid?: string }>("GET", `/checks/${web}`)).agentUid).toBeUndefined();
    });

    test("offers to keep the checks on one of the agents of a location", async ({ page }) => {
      const world = await newWorld(page);
      const umbrel = await world.enroll("umbrel");
      const nas = await world.enroll("nas");
      const checks = [await world.dockerCheck("web"), await world.dockerCheck("cache")];
      await signIn(page, world.owner, world.slug);

      await page.goto(`orgs/${world.slug}/organization/private-locations`);
      const offer = page.getByTestId("keep-checks-offer-office");
      await expect(offer.getByTestId("keep-checks-list")).toContainText("web");
      await expect(offer.getByTestId("keep-checks-list")).toContainText("cache");
      await expect(offer.getByTestId("keep-checks-button")).toBeDisabled();
      await expectNoHorizontalScroll(page);

      await offer.getByTestId("keep-checks-agent").click();
      await expect(page.getByTestId(`keep-checks-agent-option-${umbrel}`)).toBeVisible();
      await page.getByTestId(`keep-checks-agent-option-${nas}`).click();
      await expect(offer.getByTestId("keep-checks-button")).toContainText("Keep these 2 checks on nas");
      await offer.getByTestId("keep-checks-button").click();

      await expect(offer).toHaveCount(0);
      await expect(page.getByTestId(`agent-dedicated-checks-${nas}`)).toContainText("2 checks");
      for (const uid of checks) {
        expect((await world.api<{ agentUid?: string }>("GET", `/checks/${uid}`)).agentUid).toBe(nas);
      }
    });

    test("a member who is not an admin chooses the agent of a check", async ({ page }) => {
      const world = await newWorld(page);
      const umbrel = await world.enroll("umbrel");
      const nas = await world.enroll("nas");
      const web = await world.dockerCheck("web");

      const email = `agent-member-${uniqueStamp()}@unknown.example`;
      await seedUser(page, email);
      await world.api("POST", "/members", { email, role: "user" });
      const login = await page.request.post(`${API_BASE}/api/v1/auth/login`, {
        data: { org: world.slug, email, password: PASSWORD },
      });
      expect(login.status()).toBe(200);
      await signIn(page, (await login.json()) as Session, world.slug);

      // The saved check may run on either: the form suggests to choose.
      await page.goto(`orgs/${world.slug}/checks/${web}/edit`);
      await expect(page.getByTestId("check-agent-warning-suggested")).toBeVisible();
      await expectNoHorizontalScroll(page);
      await runOn(page, umbrel);
      await expect(page.getByTestId("check-agent-warning-suggested")).toHaveCount(0);
      await page.getByTestId("check-submit-button").click();

      await expect(page.getByTestId("check-runs-on")).toContainText("Runs on umbrel");
      await expect(page.getByTestId("check-agent-link")).toHaveCount(0);

      // And back to any agent.
      await page.goto(`orgs/${world.slug}/checks/${web}/edit`);
      await expect(page.getByTestId("check-agent-select")).toContainText("umbrel");
      await runOn(page, nas);
      await runOn(page, "any");
      await page.getByTestId("check-submit-button").click();
      await expect(page).toHaveURL(new RegExp(`/checks/${web}`));
      await expect
        .poll(async () => (await world.api<{ agentUid?: string }>("GET", `/checks/${web}`)).agentUid ?? null)
        .toBeNull();
    });

    test("a check on an agent that cannot run it is moved to go through its location", async ({ page }) => {
      const world = await newWorld(page);
      const { uid } = await openSshCheckOn("board", page, world);

      await expect(page.getByTestId("check-agent-warning-cannotRun")).toContainText("board cannot run this type of check itself");
      await expectNoHorizontalScroll(page);
      await page.getByTestId("check-agent-use-relay").click();
      await expect(page.getByTestId("check-relay-location-note")).toContainText(/through .*Office/);
      await expect(page.getByTestId("check-agent-cleared")).toHaveCount(0);
      await page.getByTestId("check-submit-button").click();
      await expect(page).toHaveURL(new RegExp(`/checks/${uid}$`));
      await expectRelayed(world, uid);
    });

    test("the page of a check whose agent cannot run it leads to the form and its relay", async ({ page }) => {
      const world = await newWorld(page);
      const { uid } = await openSshCheckOn("board", page, world);

      await page.goto(`orgs/${world.slug}/checks/${uid}`);
      await expect(page.getByTestId("check-agent-warning-cannotRun")).toContainText("board");
      await expectNoHorizontalScroll(page);
      await page.getByTestId("check-agent-change-cannotRun").click();

      await expect(page).toHaveURL(new RegExp(`/checks/${uid}/edit$`));
      await expect(page.getByTestId("check-agent-use-relay")).toBeVisible();
      await expectNoHorizontalScroll(page);
    });

    test("choosing an agent that cannot run the check goes through its location", async ({ page }) => {
      const world = await newWorld(page);
      const { uid, board } = await openSshCheckOn("nas", page, world);

      await runOn(page, board);
      await expect(page.getByTestId("check-relay-location-note")).toContainText(/through .*Office/);
      await expect(page.getByTestId("check-agent-warning-cannotRun")).toHaveCount(0);
      await expectNoHorizontalScroll(page);
      await page.getByTestId("check-submit-button").click();
      await expect(page).toHaveURL(new RegExp(`/checks/${uid}$`));
      await expectRelayed(world, uid);
    });

    test("choosing the regions of a check that goes through its location leaves the location out", async ({ page }) => {
      const world = await newWorld(page);
      const { uid } = await openSshCheckOn("board", page, world);

      await page.getByTestId("check-agent-use-relay").click();
      await page.getByTestId("check-placement-choose").click();
      const office = page.getByTestId("region-checkbox-@office");
      await expect(office).not.toBeChecked();
      await expect(page.getByTestId("check-relay-location-note")).toContainText(/through .*Office/);
      await expect(page.getByTestId("check-agent-select")).toHaveCount(0);

      const shared = page.locator('[data-testid^="region-checkbox-"]:not([data-testid*="@"])').first();
      const region = (await shared.getAttribute("data-testid"))!.replace("region-checkbox-", "");
      if (!(await shared.isChecked())) await shared.click();
      await page.getByTestId("check-submit-button").click();
      await expect(page).toHaveURL(new RegExp(`/checks/${uid}$`));

      const moved = await world.api<RelayedCheck>("GET", `/checks/${uid}`);
      expect(moved.placement).toBe("pinned");
      expect(moved.regions).toEqual([region]);
      expect(moved.config.tunnelCheckUid).toBeTruthy();
    });

    test("a new check starts on the chosen agent, dropped with a second region", async ({ page }) => {
      const world = await newWorld(page);
      await world.api("POST", "/private-regions", { slug: "paris", name: "Paris" });
      await world.enroll("umbrel");
      const nas = await world.enroll("nas");
      await signIn(page, world.owner, world.slug);

      await page.goto(`orgs/${world.slug}/checks/new?checkType=docker&region=@office&checkName=Web&checkSlug=web`);
      await page.getByTestId("check-container-name-input").fill("web");
      await expect(page.getByTestId("check-agent-warning-suggested")).toBeVisible();
      await runOn(page, nas);
      await expect(page.getByTestId("check-agent-select")).toContainText("nas");

      await page.getByTestId("region-checkbox-@paris").click();
      await expect(page.getByTestId("check-agent-select")).toHaveCount(0);
      await expect(page.getByTestId("check-agent-cleared")).toContainText("nas");
      await page.getByTestId("region-checkbox-@paris").click();
      await expect(page.getByTestId("check-agent-select")).toContainText("nas");

      await page.getByTestId("check-submit-button").click();
      await expect(page.getByTestId("check-runs-on")).toContainText("Runs on nas");
    });
  });
}
