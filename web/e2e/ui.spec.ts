import { test, expect } from "@playwright/test";
import { readFile } from "node:fs/promises";
import { resolve } from "node:path";

const email = process.env.URMAIL_E2E_EMAIL || "admin@urmail.test";
const password = process.env.URMAIL_E2E_PASSWORD;

test.setTimeout(60_000);

test("console restores the same session after a temporary failure", async ({
  page,
}) => {
  test.skip(
    process.env.URMAIL_E2E_NATIVE_FIXTURE !== "1",
    "Local fixture only",
  );
  const catalogue = JSON.parse(
    await readFile(
      resolve(process.cwd(), "../internal/i18n/locales/en.json"),
      "utf8",
    ),
  );
  let unavailable = true;
  await page.route("**/api/v1/**", (route) => {
    const { pathname } = new URL(route.request().url());
    if (pathname.includes("/i18n/")) return route.fulfill({ json: catalogue });
    if (pathname.endsWith("/auth/me")) {
      expect(route.request().headers().authorization).toBe(
        "Bearer local-fixture",
      );
      return unavailable
        ? route.fulfill({ status: 503, json: { error: { code: "DB_ERROR" } } })
        : route.fulfill({
            json: {
              user: {
                id: 1,
                display_name: "Demo",
                email: "demo@example.test",
                locale: "en",
              },
              is_admin: false,
              tenants: [],
              current_tenant_id: null,
            },
          });
    }
    return route.fulfill({ status: 404, json: {} });
  });
  await page.goto("/login");
  await page.evaluate(() => {
    sessionStorage.setItem("urmail.session-token", "local-fixture");
    localStorage.setItem("urmail.locale", "en");
  });
  await page.goto("/console");
  await expect(page.getByRole("alert")).toHaveText(catalogue["error.DB_ERROR"]);
  await expect(page).toHaveURL(/\/console$/);
  unavailable = false;
  await page.getByRole("button", { name: catalogue["action.retry"] }).click();
  await expect(
    page.getByRole("heading", {
      name: catalogue["page.dashboard.title"],
      exact: true,
    }),
  ).toBeVisible();
  await expect(page).toHaveURL(/\/console$/);
});

test("login and navigate the management pages", async ({ page }) => {
  test.skip(!password, "set URMAIL_E2E_PASSWORD to run the browser e2e suite");
  const errors: string[] = [];
  page.on("pageerror", (err) => errors.push(err.message));
  page.on("console", (msg) => {
    if (msg.type() === "error") errors.push(msg.text());
  });

  await page.goto("/login");
  const emailInput = page.locator('input[type="email"]').first();
  const passwordInput = page.locator('input[type="password"]').first();
  await emailInput.waitFor();
  await passwordInput.waitFor();
  await emailInput.fill(email);
  await passwordInput.fill(password);
  await page.locator('button[type="submit"]').click();
  await page.waitForURL((url) => !url.pathname.startsWith("/login"), {
    timeout: 20_000,
  });
  await expect(page.locator("h2").first()).toBeVisible();

  for (const path of ["/audit", "/domains", "/mailboxes"]) {
    await page.goto(path);
    await expect(page.locator("h2").first()).toBeVisible();
  }

  await page.goto("/console/system");
  await expect(page.locator("h2").first()).toBeVisible();

  expect(errors).toEqual([]);
});
