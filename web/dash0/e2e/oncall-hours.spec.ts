import { test, expect, API_BASE, type Page } from "./fixtures";

// On-call hours (spec 2027-01-01-08): create hours, chain two schedules, add an
// override, and read the calendar, on a desktop and on a phone.

async function getAuthToken(page: Page): Promise<string> {
  const resp = await page.request.post(`${API_BASE}/api/v1/auth/login`, {
    data: { org: "test", email: "test@test.com", password: "test" },
  });
  const body = await resp.json();
  return body.accessToken;
}

const schedulesUrl = `${API_BASE}/api/v1/orgs/test/on-call-schedules`;

// A week ahead, so that the week of the form starts on a known Monday.
function mondayAhead(): string {
  const d = new Date();
  d.setUTCDate(d.getUTCDate() + ((8 - d.getUTCDay()) % 7 || 7));
  d.setUTCHours(0, 0, 0, 0);
  return d.toISOString();
}

const viewports = [
  { name: "desktop", size: { width: 1280, height: 900 } },
  { name: "phone", size: { width: 390, height: 844 } },
];

for (const { name, size } of viewports) {
  test.describe(`On-call hours, ${name}`, () => {
    // The form starts in the timezone of the browser.
    test.use({ timezoneId: "UTC" });

    test("hours, a next schedule, an override and the calendar", async ({
      authenticatedPage,
    }) => {
      const page = authenticatedPage;
      // After the sign-in of the fixture, which waits for the desktop sidebar.
      await page.setViewportSize(size);
      const token = await getAuthToken(page);
      const headers = { Authorization: `Bearer ${token}` };
      const stamp = `${name} ${Date.now()}`;
      const office = `E2E Bureau ${stamp}`;
      const nights = `E2E Nights ${stamp}`;
      const created: string[] = [];

      const members = await (
        await page.request.get(`${API_BASE}/api/v1/orgs/test/members`, { headers })
      ).json();
      const me = members.data.find((m: { email: string }) => m.email === "test@test.com");

      try {
        const nightsResp = await page.request.post(schedulesUrl, {
          headers,
          data: {
            name: nights,
            timezone: "UTC",
            rotationType: "daily",
            handoffTime: "09:00",
            startAt: "2026-01-01T00:00:00Z",
            userUids: [me.userUid],
          },
        });
        expect(nightsResp.status()).toBe(201);
        const nightsUid = (await nightsResp.json()).uid;
        created.push(nightsUid);

        // The form: weekdays from 09:00 to 18:00, nobody outside.
        await page.goto("orgs/test/on-call/new");
        await page.getByTestId("oncall-name-input").fill(office);
        await page.locator("#oncall-start").fill(mondayAhead());
        await expect(page.getByTestId("oncall-week-preview")).toContainText(
          "Add members to see the week.",
        );
        await page
          .locator('[data-testid="oncall-member-option"][data-member-email="test@test.com"]')
          .getByRole("checkbox")
          .check();
        await expect(page.getByTestId("oncall-week-summary")).toHaveText(
          "Somebody is on call all week.",
        );

        await page.getByTestId("oncall-hours-certain").click();
        await expect(page.getByTestId("oncall-hours-range")).toHaveCount(1);
        await expect(page.getByTestId("oncall-hours-0-day-0")).toHaveAttribute(
          "aria-pressed",
          "true",
        );
        await expect(page.getByTestId("oncall-hours-0-day-5")).toHaveAttribute(
          "aria-pressed",
          "false",
        );
        // 168 h a week, 45 of them in the office.
        await expect(page.getByTestId("oncall-week-summary")).toContainText(": 123.");
        const week = page.getByTestId("oncall-week-preview");
        await expect(week.getByTestId("oncall-calendar-day")).toHaveCount(7);
        await expect(
          week.getByTestId("oncall-calendar-day").first().getByTestId("oncall-calendar-segment"),
        ).toHaveCount(3);

        // Every control stays inside the screen.
        for (const day of [0, 6]) {
          const box = await page.getByTestId(`oncall-hours-0-day-${day}`).boundingBox();
          expect(box!.x).toBeGreaterThanOrEqual(0);
          expect(box!.x + box!.width).toBeLessThanOrEqual(size.width);
        }

        await page.getByTestId("oncall-form-submit").click();
        await expect(page.getByTestId("oncall-detail-title")).toHaveText(office);
        const officeUid = new URL(page.url()).pathname.split("/").pop()!;
        created.unshift(officeUid);
        await expect(page.getByTestId("oncall-detail-hours")).toContainText(
          "Mon, Tue, Wed, Thu, Fri 09:00 - 18:00",
        );

        // Started now rather than next Monday, and followed by the nights.
        const patched = await page.request.patch(`${schedulesUrl}/${officeUid}`, {
          headers,
          data: { startAt: "2026-01-01T00:00:00Z" },
        });
        expect(patched.ok()).toBeTruthy();
        await page.reload();

        await page.getByTestId("oncall-edit-button").click();
        await page.getByTestId("oncall-off-hours").click();
        // A schedule cannot follow itself.
        await expect(
          page.locator(`[data-testid="oncall-off-hours-option"][data-uid="${officeUid}"]`),
        ).toHaveCount(0);
        await page
          .locator(`[data-testid="oncall-off-hours-option"][data-uid="${nightsUid}"]`)
          .click();
        await expect(page.getByTestId("oncall-week-summary")).toHaveText(
          "Somebody is on call all week.",
        );
        await page.getByTestId("oncall-form-submit").click();
        await expect(page.getByTestId("oncall-detail-next-schedule")).toContainText(nights);
        await expect(
          page.getByTestId("oncall-calendar").getByTestId("oncall-calendar-day").first(),
        ).toBeVisible();

        // An override, read back in the calendar.
        await page.getByTestId("oncall-add-override").click();
        await page.getByTestId("oncall-override-member").click();
        await page.getByRole("option").first().click();
        // During the office hours of next Monday.
        const day = mondayAhead().slice(0, 10);
        const start = `${day}T10:00`;
        const end = `${day}T14:00`;
        await page.getByTestId("oncall-override-start").fill(start);
        await page.getByTestId("oncall-override-end").fill(end);
        await page.getByTestId("oncall-override-submit").click();
        await expect(page.getByTestId("oncall-override-row")).toHaveCount(1);
        const segment = page
          .locator(`[data-testid="oncall-calendar-day"][data-date="${day}"]`)
          .locator('[data-testid="oncall-calendar-segment"][data-start="10:00"]');
        await expect(segment).toHaveAttribute("data-end", "14:00");
        await expect(segment).toHaveAttribute("title", /\(override\)$/);

        // The page never scrolls sideways.
        const overflow = await page.evaluate(
          () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
        );
        expect(overflow).toBeLessThanOrEqual(0);

        // The next schedule says whom it takes over from, and cannot be deleted.
        await page.getByTestId("oncall-detail-next-schedule").click();
        await expect(page.getByTestId("oncall-detail-title")).toHaveText(nights);
        await expect(page.getByTestId("oncall-takes-over-from")).toHaveText(
          `Takes over from ${office}`,
        );
        await expect(page.getByTestId("oncall-takes-over-hint")).toBeVisible();
        await page.getByRole("button", { name: "Delete", exact: true }).click();
        await page
          .getByRole("alertdialog")
          .getByRole("button", { name: "Delete", exact: true })
          .click();
        await expect(page.locator("[data-sonner-toast]").first()).toContainText(office);

        // Back to nobody outside hours that are closed now: the list says until when.
        const closedDay = (new Date().getUTCDay() + 6 + 3) % 7;
        await page.request.patch(`${schedulesUrl}/${officeUid}`, {
          headers,
          data: {
            activeHours: [{ days: [closedDay], from: "09:00", to: "18:00" }],
            offHoursScheduleUid: null,
          },
        });
        await page.goto("orgs/test/on-call");
        const row = page.locator(`[data-testid="oncall-row"][data-uid="${officeUid}"]`);
        await expect(row.getByTestId("oncall-row-now")).toContainText("Nobody, resumes");
        await page.goto(`orgs/test/on-call/${officeUid}`);
        await expect(page.getByTestId("oncall-detail-now")).toContainText("Nobody, resumes");
        await expect(page.getByTestId("oncall-detail-next")).toContainText("then ");
        await expect(page.getByTestId("oncall-calendar-legend")).toContainText("Nobody");
      } finally {
        for (const uid of created) {
          await page.request.delete(`${schedulesUrl}/${uid}`, { headers });
        }
      }
    });
  });
}
