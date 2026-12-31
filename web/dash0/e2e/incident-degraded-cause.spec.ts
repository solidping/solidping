import type { Page, Route } from "@playwright/test";

import { test, expect, DASH_BASE } from "./fixtures";

/**
 * An outage that follows a degraded incident of the same check carries that
 * incident in `causedByIncidentUid`, the field a dependency rollup uses. The
 * pages must not call it a rollup: the outage is a root one and paged.
 *
 * Fully mocked, so it does not depend on what the seeded org contains.
 */

const CHECK_UID = "99999999-0000-4000-8000-000000000001";
const PARENT_CHECK_UID = "99999999-0000-4000-8000-000000000002";

const DEGRADED_UID = "99999999-1111-4000-8000-000000000001";
const OUTAGE_UID = "99999999-1111-4000-8000-000000000002";
const PARENT_UID = "99999999-1111-4000-8000-000000000003";
const CHILD_UID = "99999999-1111-4000-8000-000000000004";

const minutesAgo = (m: number) => new Date(Date.now() - m * 60_000).toISOString();

const INCIDENTS = [
  {
    uid: DEGRADED_UID,
    number: 41,
    kind: "degraded",
    checkUid: CHECK_UID,
    checkSlug: "acme-api",
    checkName: "Acme API",
    state: "resolved",
    title: "Acme API is degraded: 5 failures in the last 60 probes",
    startedAt: minutesAgo(50),
    resolvedAt: minutesAgo(10),
    resolutionType: "escalated",
    failureCount: 5,
  },
  {
    uid: OUTAGE_UID,
    number: 42,
    kind: "check",
    checkUid: CHECK_UID,
    checkSlug: "acme-api",
    checkName: "Acme API",
    state: "active",
    title: "Acme API is down",
    startedAt: minutesAgo(10),
    failureCount: 4,
    causedByIncidentUid: DEGRADED_UID,
  },
  {
    uid: PARENT_UID,
    number: 43,
    kind: "check",
    checkUid: PARENT_CHECK_UID,
    checkSlug: "acme-database",
    checkName: "Acme database",
    state: "resolved",
    title: "Acme database is down",
    startedAt: minutesAgo(90),
    resolvedAt: minutesAgo(70),
    resolutionType: "auto",
    failureCount: 9,
  },
  {
    uid: CHILD_UID,
    number: 44,
    kind: "check",
    checkUid: CHECK_UID,
    checkSlug: "acme-api",
    checkName: "Acme API",
    state: "resolved",
    title: "Acme API is down",
    startedAt: minutesAgo(89),
    resolvedAt: minutesAgo(60),
    resolutionType: "auto",
    failureCount: 9,
    causedByIncidentUid: PARENT_UID,
  },
];

const json = (body: unknown) => ({
  status: 200,
  contentType: "application/json",
  body: JSON.stringify(body),
});

async function mockIncidents(page: Page): Promise<void> {
  await page.route("**/api/v1/orgs/*/incidents**", (route: Route) => {
    const url = new URL(route.request().url());
    const [uid, sub] = url.pathname.split("/incidents")[1].split("/").slice(1);

    if (!uid) {
      const cause = url.searchParams.get("causedByIncidentUid");
      const data = INCIDENTS.filter((i) => !cause || i.causedByIncidentUid === cause);
      return route.fulfill(json({ data, pagination: { total: data.length, size: 50 } }));
    }
    if (sub) return route.fulfill(json({ data: [] }));

    const incident = INCIDENTS.find((i) => i.uid === uid);
    return incident ? route.fulfill(json(incident)) : route.fallback();
  });
}

test.describe("Outage that follows a degraded incident", () => {
  test("the outage names and links the degraded incident, not a rollup", async ({
    authenticatedPage: page,
  }) => {
    await mockIncidents(page);
    await page.goto(`${DASH_BASE}/orgs/test/incidents/${OUTAGE_UID}`);

    const banner = page.getByTestId("incident-caused-by-degraded");
    await expect(banner).toHaveText(
      "This check was degraded before it went down. See the degraded incident.",
    );
    await expect(page.getByTestId("incident-caused-by-past")).toHaveCount(0);

    await banner.getByTestId("incident-caused-by-link").click();
    await expect(page).toHaveURL(new RegExp(`/incidents/${DEGRADED_UID}$`));
  });

  test("the degraded incident has no blast radius", async ({ authenticatedPage: page }) => {
    await mockIncidents(page);
    const children = page.waitForResponse((r) =>
      r.url().includes(`causedByIncidentUid=${DEGRADED_UID}`),
    );
    await page.goto(`${DASH_BASE}/orgs/test/incidents/${DEGRADED_UID}`);
    await children;

    await expect(page.getByRole("heading", { level: 1 })).toBeVisible();
    await page.waitForLoadState("networkidle");
    await expect(page.getByTestId("blast-radius-card")).toHaveCount(0);
  });

  test("a real past rollup keeps its banner, with a link, and its blast radius", async ({
    authenticatedPage: page,
  }) => {
    await mockIncidents(page);
    await page.goto(`${DASH_BASE}/orgs/test/incidents/${CHILD_UID}`);

    const banner = page.getByTestId("incident-caused-by-past");
    await expect(banner).toContainText("This incident was rolled up under Acme database until");
    await expect(page.getByTestId("incident-caused-by-degraded")).toHaveCount(0);

    const link = banner.getByTestId("incident-caused-by-link");
    await expect(link).toHaveText("Acme database");
    await link.click();
    await expect(page).toHaveURL(new RegExp(`/incidents/${PARENT_UID}$`));
    await expect(page.getByTestId("blast-radius-row")).toHaveCount(1);
  });
});
