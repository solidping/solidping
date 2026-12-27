import {
  test,
  expect,
  mockSloCoverage,
  uniqueStamp,
  type Page,
} from "./fixtures";

// Coverage for spec 2026-09-22-03: the amber band the chart draws over a
// degraded episode. Spec 2026-09-24-08 removed the dry run, and with it the
// check-page banner and the checks list filter this file used to cover.
//
// Mocked at the API boundary like checks-index-status-type-filters.spec.ts: a
// real degraded episode needs 60 probes and a minute-resolution evaluator sweep,
// which is not something an e2e run can produce deterministically. What is under
// test here is the UI's reading of the API's answer.

interface MockCheck {
  uid: string;
  name: string;
  degradedEnabled: boolean;
}

const ORG = "test";

/**
 * The episode is anchored to NOW, not to a fixed calendar date: recharts draws a
 * ReferenceArea against the chart's live time domain (the default view is the
 * last 24 h), and a band outside that domain is legitimately not drawn. A fixed
 * 2026-09-22 window silently tested nothing the day after.
 */
const EPISODE_END_MS = Date.now() - 30 * 60_000;
const EPISODE_START_MS = EPISODE_END_MS - 53 * 60_000;
const EPISODE_START = new Date(EPISODE_START_MS).toISOString();
const EPISODE_END = new Date(EPISODE_END_MS).toISOString();

/**
 * The chart renders no plot at all — and therefore no band — until it has
 * results, so a spec that asserts on the band has to supply them. 24 h of
 * successful probes at 12-minute spacing, the same shape check-chart-zoom.spec.ts
 * uses.
 */
function buildResults() {
  const now = Date.now();
  const count = 120;
  const intervalMs = 12 * 60_000;

  return Array.from({ length: count }, (_, index) => ({
    uid: `degraded-raw-${index}`,
    durationMs: 40 + (index % 5) * 8,
    status: "up",
    periodStart: new Date(now - (count - index) * intervalMs).toISOString(),
    periodType: "raw",
  }));
}

/** Mocks the results endpoint the chart plots, plus the SLO coverage chip. */
async function mockChartData(page: Page): Promise<void> {
  await mockSloCoverage(page);

  const points = buildResults();

  await page.route("**/api/v1/orgs/*/results*", (route) =>
    route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        data: points,
        pagination: { total: points.length, size: points.length },
      }),
    }),
  );
}

async function mockChecksList(page: Page, checks: MockCheck[]): Promise<void> {
  await page.route("**/api/v1/orgs/*/check-groups*", (route) =>
    route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({ data: [] }),
    }),
  );

  await page.route("**/api/v1/orgs/*/check-types*", (route) =>
    route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        data: [
          { type: "http", description: "http", labels: [], enabled: true },
        ],
      }),
    }),
  );

  await page.route("**/api/v1/orgs/*/escalation-policies*", (route) =>
    route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({ data: [] }),
    }),
  );

  await page.route("**/api/v1/orgs/*/checks*", (route) => {
    const url = route.request().url();
    if (
      !url.includes("/checks") ||
      url.includes("/check-groups") ||
      url.includes("/check-types")
    ) {
      return route.continue();
    }

    return route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        data: checks.map((check) => ({
          uid: check.uid,
          name: check.name,
          slug: check.uid,
          type: "http",
          enabled: true,
          status: "up",
          period: "00:01:00",
          config: { url: `https://example.com/${check.uid}` },
          degradedFailures: 5,
          degradedFailuresWindow: 60,
          degradedSlow: 3,
          degradedSlowWindow: 6,
          slowThresholdMs: 0,
          degradedEnabled: check.degradedEnabled,
        })),
        pagination: { total: checks.length },
      }),
    });
  });
}

/** Mocks one check's detail page, its incidents and its (empty) results. */
async function mockCheckDetail(
  page: Page,
  check: MockCheck,
  opts: { degradedIncident: boolean; startedAt?: string; resolvedAt?: string },
): Promise<void> {
  await page.route(`**/api/v1/orgs/*/checks/${check.uid}*`, (route) =>
    route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        uid: check.uid,
        name: check.name,
        slug: check.uid,
        type: "http",
        enabled: true,
        status: "up",
        period: "00:01:00",
        regions: [],
        config: { url: `https://example.com/${check.uid}` },
        degradedFailures: 5,
        degradedFailuresWindow: 60,
        degradedSlow: 3,
        degradedSlowWindow: 6,
        slowThresholdMs: 0,
        degradedEnabled: check.degradedEnabled,
      }),
    }),
  );

  await page.route("**/api/v1/orgs/*/incidents*", (route) =>
    route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        data: opts.degradedIncident
          ? [
              {
                uid: "e2e-degraded-incident",
                number: 41,
                checkUid: check.uid,
                kind: "degraded",
                state: "resolved",
                startedAt: opts.startedAt ?? EPISODE_START,
                resolvedAt: opts.resolvedAt ?? EPISODE_END,
                title: `${check.name} is degraded: 7 failures in the last 60 probes (93.8% available)`,
                failureCount: 7,
                relapseCount: 0,
              },
            ]
          : [],
        pagination: { total: opts.degradedIncident ? 1 : 0 },
      }),
    }),
  );
}

test.describe("Degraded detection — dashboard surfaces", () => {
  test("the chart shades a degraded episode", async ({ authenticatedPage }) => {
    const page = authenticatedPage;
    const check: MockCheck = {
      uid: "e2e-degraded-band",
      name: "Degraded Band Check",
      degradedEnabled: true,
    };

    await mockChecksList(page, [check]);
    await mockCheckDetail(page, check, { degradedIncident: true });
    await mockChartData(page);

    await page.goto(`orgs/${ORG}/checks/${check.uid}`);
    await page.waitForLoadState("networkidle");

    // A band, not dots: isolated red dots over an hour do not read as an event.
    await expect(
      page.locator('[data-testid="chart-degraded-span"]').first(),
    ).toBeAttached();
  });

  test("a check with no degraded episode gets no band", async ({
    authenticatedPage,
  }) => {
    const page = authenticatedPage;
    // Negative control for the band test above: same chart, same data, no
    // degraded incident — so a band that rendered unconditionally would fail
    // here instead of passing both ways.
    const check: MockCheck = {
      uid: "e2e-degraded-no-band",
      name: "Degraded No Band Check",
      degradedEnabled: true,
    };

    await mockChecksList(page, [check]);
    await mockCheckDetail(page, check, { degradedIncident: false });
    await mockChartData(page);

    await page.goto(`orgs/${ORG}/checks/${check.uid}`);
    await page.waitForLoadState("networkidle");

    await expect(
      page.locator('[data-testid="chart-degraded-span"]'),
    ).toHaveCount(0);
  });

  test("an episode that began before the visible window still shades its overlap", async ({
    authenticatedPage,
  }) => {
    const page = authenticatedPage;
    // recharts defaults a ReferenceArea to ifOverflow="discard", which drops the
    // element outright when one edge falls outside the domain. An hour-long
    // episode that started before a 24 h view is the COMMON case, and dropping
    // it means the operator sees isolated dots again — the exact failure this
    // feature exists to fix. The chart passes ifOverflow="hidden" so the overlap
    // is drawn, clipped to the plot area.
    const check: MockCheck = {
      uid: "e2e-degraded-overflow",
      name: "Degraded Overflow Check",
      degradedEnabled: true,
    };

    await mockChecksList(page, [check]);
    await mockCheckDetail(page, check, {
      degradedIncident: true,
      // Starts 36 h back — outside the default 24 h domain — and ends inside it.
      startedAt: new Date(Date.now() - 36 * 60 * 60_000).toISOString(),
      resolvedAt: new Date(Date.now() - 60 * 60_000).toISOString(),
    });
    await mockChartData(page);

    await page.goto(`orgs/${ORG}/checks/${check.uid}`);
    await page.waitForLoadState("networkidle");

    await expect(
      page.locator('[data-testid="chart-degraded-span"]').first(),
    ).toBeAttached();
  });
});

// The form of the slow rule (spec 2026-12-26-04), against the real server: what
// matters is that the mode survives the save, so nothing is mocked.
test.describe("Degraded detection — what counts as slow", () => {
  const editUrl = (url: string) =>
    `${url.replace(/\/edit.*$|\?.*$/, "")}/edit?section=degraded`;

  const pickMode = async (page: Page, mode: "auto" | "fixed" | "off") => {
    await page.getByTestId("slow-mode-select").click();
    await page.getByTestId(`slow-mode-${mode}`).click();
  };

  /** The section only shows its summary while it is closed. */
  const expectSummary = async (page: Page, text: string) => {
    const trigger = page.getByTestId("section-degraded-trigger");
    await trigger.click();
    await expect(trigger).toContainText(text);
    await trigger.click();
    await expect(page.getByTestId("slow-mode-select")).toBeVisible();
  };

  const saveAndReopen = async (page: Page) => {
    await page.getByTestId("check-submit-button").click();
    await page.waitForURL(/\/checks\/[0-9a-f]{8}-[0-9a-f-]+(\?.*)?$/, {
      timeout: 10000,
    });
    await page.goto(editUrl(page.url()));
    await expect(page.getByTestId("slow-mode-select")).toBeVisible();
  };

  const createCheck = async (page: Page) => {
    await page.goto("orgs/test/checks/new?checkType=http&section=degraded");
    await page.getByTestId("check-name-input").fill(`E2E Slow ${uniqueStamp()}`);
    await page.getByTestId("check-url-input").fill("https://example.com/slow");
  };

  test("a new check is automatic, and each mode is kept after a reload", async ({
    authenticatedPage,
  }) => {
    const page = authenticatedPage;

    await createCheck(page);
    await expect(page.getByTestId("slow-mode-select")).toHaveText(
      "Slower than usual",
    );
    await expectSummary(page, "3 of 6 probes slower than usual");
    await expect(page.getByTestId("slow-threshold-input")).toHaveCount(0);

    await saveAndReopen(page);
    await expect(page.getByTestId("slow-mode-select")).toHaveText(
      "Slower than usual",
    );
    await expect(page.getByTestId("slow-baseline-learning")).toContainText(
      "needs 20 successful probes",
    );

    await pickMode(page, "fixed");
    await page.getByTestId("slow-threshold-input").fill("900");
    await saveAndReopen(page);
    await expect(page.getByTestId("slow-mode-select")).toHaveText(
      "Fixed threshold",
    );
    await expect(page.getByTestId("slow-threshold-input")).toHaveValue("900");

    await pickMode(page, "off");
    await saveAndReopen(page);
    await expect(page.getByTestId("slow-mode-select")).toHaveText("Off");
    await expectSummary(page, "slow rule off");

    await pickMode(page, "auto");
    await saveAndReopen(page);
    await expect(page.getByTestId("slow-mode-select")).toHaveText(
      "Slower than usual",
    );
  });

  test("the form gives the usual time of each region, on a phone too", async ({
    authenticatedPage,
  }) => {
    const page = authenticatedPage;
    await page.setViewportSize({ width: 375, height: 812 });

    await createCheck(page);
    // The baseline needs hours of probes: only that part of the answer is fake.
    await page.route("**/api/v1/orgs/*/checks/*", async (route) => {
      if (route.request().method() !== "GET") return route.continue();
      const response = await route.fetch();
      const body = (await response.json()) as Record<string, unknown>;
      return route.fulfill({
        response,
        json: {
          ...body,
          slowBaseline: [
            { region: "eu-paris", usualMs: 320, limitMs: 1320, samples: 1440 },
          ],
        },
      });
    });
    await saveAndReopen(page);

    await expect(page.getByTestId("slow-baseline-region").first()).toHaveText(
      "eu-paris: usually 320 ms. A probe over 1320 ms counts as slow.",
    );

    const overflow = await page.evaluate(
      () =>
        document.documentElement.scrollWidth -
        document.documentElement.clientWidth,
    );
    expect(overflow).toBeLessThanOrEqual(0);

    await pickMode(page, "fixed");
    await expect(page.getByTestId("slow-threshold-input")).toBeVisible();
    await expect(page.getByTestId("slow-baseline")).toHaveCount(0);
  });

  test("a check that runs too rarely says it will never learn", async ({
    authenticatedPage,
  }) => {
    const page = authenticatedPage;
    await page.goto("orgs/test/checks/new?checkType=domain&section=degraded");
    await expect(page.getByTestId("slow-baseline-learning")).toContainText(
      "runs too rarely",
    );
  });
});
