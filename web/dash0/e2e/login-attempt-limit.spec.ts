import { test, expect, API_BASE, uniqueStamp } from "./fixtures";

// Spec 2027-01-01-03: 10 wrong passwords on an account block its password
// sign-in for 15 minutes. A throwaway user: the block must not reach the
// account the other specs sign in with.
const PASSWORD = "Attempt-Limit-123!";
const LIMIT = 10;

test("too many wrong passwords: the page says how long to wait and links to the reset", async ({ page }) => {
  const email = `attempt-limit-${uniqueStamp()}@acme.example`;
  const created = await page.request.post(`${API_BASE}/api/v1/test/users`, {
    data: { email, password: PASSWORD, name: "Alice" },
  });
  expect(created.status()).toBe(201);

  const signIn = (password: string) =>
    page.request.post(`${API_BASE}/api/v1/auth/login`, { data: { email, password } });

  // Control: the right password works, and costs nothing.
  expect((await signIn(PASSWORD)).status()).toBe(200);
  for (let i = 1; i < LIMIT; i++) {
    expect((await signIn("wrong-password")).status(), `attempt ${i}`).toBe(401);
  }

  await page.goto("orgs/test/login");
  await page.getByTestId("login-email").fill(email);
  await page.getByTestId("login-password").fill("wrong-password");
  await page.getByTestId("login-submit").click();

  // The last attempt is an ordinary refusal.
  const error = page.getByTestId("login-error");
  const resetLink = page.getByTestId("login-error-reset-password");
  await expect(error).toContainText("Wrong email, username or password.");
  await expect(resetLink).toHaveCount(0);

  // The right password comes too late.
  await page.getByTestId("login-password").fill(PASSWORD);
  await page.getByTestId("login-submit").click();
  await expect(error).toContainText("Too many attempts. Try again in 15 minutes.");
  await page.screenshot({ path: "test-results/screenshots/login-attempt-limit.png" });

  await resetLink.click();
  await expect(page).toHaveURL(/\/forgot-password\?/);
  expect(new URL(page.url()).searchParams.get("email")).toBe(email);
});
