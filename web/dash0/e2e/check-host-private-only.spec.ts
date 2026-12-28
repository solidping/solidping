import { test, expect, type Page } from "./fixtures";
import { choosePinnedRegions } from "./placement-helpers";

// A host check measures the machine that runs it, so a SaaS deployment only
// runs it from the org's private locations. The form says so as soon as the
// type is picked. The E2E server is self-hosted: the `advisory` that carries
// the restriction and the region list are mocked.

const SHARED = [
  { slug: "eu-west", emoji: "🌍", name: "EU West" },
  { slug: "us-east", emoji: "🌎", name: "US East" },
];
const OFFICE = { slug: "@office", private: true, emoji: "🏢", name: "Office" };

async function mockServer(page: Page, regions: object[], restricted = true): Promise<void> {
  await page.route("**/api/v1/orgs/*/regions", (route) =>
    route.fulfill({ json: { data: regions, defaultRegions: ["eu-west"] } }),
  );
  await page.route("**/api/v1/orgs/*/check-types", async (route) => {
    const response = await route.fetch();
    const body = (await response.json()) as { data: { type: string; advisory?: string }[] };
    for (const info of body.data) {
      if (info.type === "host") info.advisory = restricted ? "private locations only" : undefined;
    }
    await route.fulfill({ response, json: body });
  });
}

test.describe("host check where only private locations may run it", () => {
  test("asks for a private location until only private ones are selected", async ({
    authenticatedPage: page,
  }) => {
    await mockServer(page, [...SHARED, OFFICE]);
    await page.goto("orgs/test/checks/new?checkType=host");

    const hint = page.getByTestId("check-host-placement-hint");
    await expect(hint).toContainText("select one of your private locations");
    await expect(page.getByTestId("check-host-private-locations-link")).toHaveCount(0);

    await choosePinnedRegions(page);
    await page.getByTestId("region-checkbox-@office").click();
    await expect(page.getByTestId("region-checkbox-@office")).toBeChecked();
    await expect(hint).toBeVisible(); // eu-west, the default, is still selected
    await page.getByTestId("region-checkbox-eu-west").click();
    await expect(hint).toHaveCount(0);
  });

  test("links to the private locations page when the organization has none", async ({
    authenticatedPage: page,
  }) => {
    await mockServer(page, SHARED);
    await page.goto("orgs/test/checks/new?checkType=host");

    await expect(page.getByTestId("check-host-placement-hint")).toContainText("has none yet");
    await page.getByTestId("check-host-private-locations-link").click();
    await expect(page).toHaveURL(/\/organization\/private-locations$/);
  });

  test("says nothing on a server that does not restrict the type", async ({
    authenticatedPage: page,
  }) => {
    await mockServer(page, SHARED, false);
    // Nothing to wait for on screen: without the check-types answer the form
    // shows no hint either, and ending the test while the mock is still
    // fetching it disposes its response.
    const checkTypes = page.waitForResponse("**/api/v1/orgs/*/check-types");
    await page.goto("orgs/test/checks/new?checkType=host");
    await (await checkTypes).finished();

    await expect(page.getByTestId("check-host-disk-path-input")).toBeVisible();
    await expect(page.getByTestId("check-regions-picker")).toBeVisible();
    await expect(page.getByTestId("check-host-placement-hint")).toHaveCount(0);
  });
});
