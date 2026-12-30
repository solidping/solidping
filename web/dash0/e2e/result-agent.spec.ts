import { createHash, generateKeyPairSync, randomUUID, sign } from "node:crypto";
import { test, expect, API_BASE, uniqueStamp, type Page } from "./fixtures";

// Spec 2026-12-30-05: a result of a private location says which agent ran it.
// Two agents of one location are enrolled for real over the agent WebSocket,
// and each runs the same check once: alpha succeeds, beta fails.

const PASSWORD = "Result-Agent-Pass-123!";
const UP = 3;
const DOWN = 4;

interface Session {
  accessToken: string;
  refreshToken?: string;
  expiresIn?: number;
}

interface Frame {
  type: string;
  id?: string;
  jobs?: { uid: string; leaseToken?: string }[];
}

interface Agent {
  uid: string;
  /** Claims the check's job and reports one result of it. */
  report: (status: number, output: Record<string, unknown>) => Promise<void>;
  close: () => void;
}

/**
 * Enrolls an agent with the signed HTTP call a small board makes, then opens
 * its WebSocket to run jobs.
 */
async function connectAgent(page: Page, token: string, name: string): Promise<Agent> {
  const { publicKey, privateKey } = generateKeyPairSync("ed25519");
  const signed = (method: string, path: string, body: string) => {
    const timestamp = new Date().toISOString();
    const nonce = randomUUID();
    const hash = createHash("sha256").update(body).digest("hex");
    const signature = sign(null, Buffer.from(`v2|${method}|${path}|${timestamp}|${nonce}|${hash}`), privateKey);

    return {
      "X-Sp-Timestamp": timestamp,
      "X-Sp-Nonce": nonce,
      "X-Sp-Signature": signature.toString("base64"),
      "X-Sp-Signature-Version": "2",
    };
  };

  const path = "/api/v1/agent/enroll-device";
  const body = JSON.stringify({
    ed25519PublicKey: publicKey.export({ type: "spki", format: "der" }).subarray(-32).toString("base64"),
    name,
    enrollmentToken: token,
    version: "0.80.0",
    device: "Acme Board",
    software: "acme-agent",
    checkTypes: ["http"],
    capabilities: ["ipv4"],
  });
  const enrolled = await page.request.post(`${API_BASE}${path}`, {
    headers: { "Content-Type": "application/json", ...signed("POST", path, body) },
    data: Buffer.from(body),
  });
  expect(enrolled.status(), await enrolled.text()).toBe(200);
  const { agentUid } = (await enrolled.json()) as { agentUid: string };

  const url = `${API_BASE.replace(/^http/, "ws")}/api/v1/agent/ws`;
  // Node's WebSocket (undici) takes headers; the DOM type does not know it.
  const socket = new (WebSocket as unknown as new (u: string, o: object) => WebSocket)(url, {
    headers: { "X-Sp-Agent-Uid": agentUid, ...signed("GET", "/api/v1/agent/ws", "") },
  });

  const frames: Frame[] = [];
  socket.addEventListener("message", (event) => frames.push(JSON.parse(String(event.data)) as Frame));

  const next = async (matches: (frame: Frame) => boolean): Promise<Frame> => {
    await expect.poll(() => frames.some(matches), { timeout: 15_000 }).toBeTruthy();

    return frames.splice(frames.findIndex(matches), 1)[0];
  };

  let sequence = 0;
  const request = async (frame: Record<string, unknown>): Promise<Frame> => {
    const id = `${name}-${++sequence}`;
    socket.send(JSON.stringify({ ...frame, id }));

    return next((reply) => reply.id === id);
  };

  await next((frame) => frame.type === "hello");

  return {
    uid: agentUid,
    report: async (status, output) => {
      const reply = await request({ type: "claim", maxJobs: 1 });
      expect(reply.jobs, `${name} claims the job`).toHaveLength(1);
      const job = reply.jobs![0];
      const ack = await request({
        type: "result",
        jobUid: job.uid,
        leaseToken: job.leaseToken,
        status,
        duration: 12,
        output,
      });
      expect(ack.type).toBe("ack");
    },
    close: () => socket.close(),
  };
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

/** An organization with a private location, two agents and one check that
 * alpha ran successfully and beta failed. */
async function seedWorld(page: Page) {
  const stamp = uniqueStamp();
  const slug = `ran-by-${stamp}`;
  const email = `result-agent-${stamp}@unknown.example`;

  const user = await page.request.post(`${API_BASE}/api/v1/test/users`, {
    data: { email, password: PASSWORD, name: "Result Agent" },
  });
  expect(user.status()).toBe(201);
  const login = await page.request.post(`${API_BASE}/api/v1/auth/login`, { data: { email, password: PASSWORD } });
  expect(login.status()).toBe(200);
  const first = (await login.json()) as Session;
  const created = await page.request.post(`${API_BASE}/api/v1/orgs`, {
    headers: { Authorization: `Bearer ${first.accessToken}` },
    data: { name: `Result agent ${stamp}`, slug },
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
  const agent = async (name: string) => {
    const { token } = await api<{ token: string }>("POST", "/agent-enrollment-tokens", { regionSlug: "office" });

    return connectAgent(page, token, name);
  };
  const alpha = await agent("alpha");
  const beta = await agent("beta");

  const check = await api<{ uid: string }>("POST", "/checks", {
    name: "Intranet",
    slug: "intranet",
    type: "http",
    config: { url: "https://intranet.acme.com" },
    regions: ["@office"],
    confirmationPeriodSeconds: 0,
  });

  await alpha.report(UP, {});
  await api("POST", `/checks/${check.uid}/run-now`);
  await beta.report(DOWN, { error: "no such host" });
  alpha.close();
  beta.close();

  await signIn(page, owner, slug);

  return { slug, checkUid: check.uid, alpha: alpha.uid, beta: beta.uid, api };
}

for (const viewport of [
  { name: "desktop", width: 1280, height: 900 },
  { name: "mobile", width: 375, height: 812 },
]) {
  test.describe(`The agent of a result (${viewport.name})`, () => {
    test.use({ viewport: { width: viewport.width, height: viewport.height } });

    test("names both agents, filters on one, and names the failing one", async ({ page }) => {
      const world = await seedWorld(page);
      await page.goto(`orgs/${world.slug}/checks/${world.checkUid}`);

      const names = page.locator('[data-testid^="result-agent-badge-"]');
      await expect(names).toHaveText(["beta", "alpha"]);

      const betaName = page.locator(`[data-testid^="result-agent-badge-"][data-agent="${world.beta}"]`);
      await betaName.click();
      await expect(page).toHaveURL(new RegExp(`agent=${world.beta}`));
      await expect(names).toHaveText(["beta"]);
      await expect(page.getByTestId("results-agent-chip")).toContainText("beta");

      // Kept in the URL: a reload keeps the filter.
      await page.reload();
      await expect(names).toHaveText(["beta"]);

      await page.getByTestId("results-agent-chip").click();
      await expect(names).toHaveText(["beta", "alpha"]);
      await expect(page).not.toHaveURL(/agent=/);

      await betaName.click();
      await expect(page.getByTestId("results-agent-chip")).toBeVisible();
      await page.locator('[data-testid^="result-row-"]').first().click();
      await expect(page.getByTestId("result-detail-agent")).toContainText("beta");

      const { data } = await world.api<{ data: { uid: string }[] }>("GET", "/incidents");
      expect(data).toHaveLength(1);
      await page.goto(`orgs/${world.slug}/incidents/${data[0].uid}`);
      await expect(page.getByTestId("failure-snapshot-agent").first()).toContainText("beta");
    });
  });
}
