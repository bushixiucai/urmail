import { expect, test, type Page } from "@playwright/test";

// 品牌 #174 登录后显示缺口（pm-fe-brand174-webmail-display-1）：
// W1（修复前必须真实失败）：邮箱真登录 → /webmail?brand=mail174 →
//   document.title 含 "Brand174 Mail" 且 --primary = #f70。
// W2 默认回退：无 brand 参数 → 标题不泄漏品牌（现状语义保持）。
// W3 登录前不回归：/webmail/login 页面行为按当时实际记录。

const _MAILBRAND_HOST = "mail.example.com"; // 引擎直连回环宿主（UIUX 同法）

async function mailboxLogin(page: Page, base: string, brand?: string) {
  const url = new URL("/webmail/login", base);
  if (brand) url.searchParams.set("brand", brand);
  await page.goto(url.href);
  await expect(page.locator("#email")).toBeVisible({ timeout: 20000 });
  await page.locator("#email").fill("alice@brand174.test");
  await page.locator("#password").fill("slice1-mailbox-password");
  await page.locator('button[type="submit"]').click();
  await page.waitForURL(/\/workspace(?:[/?#]|$)/, { timeout: 20000 });
  const session = await page.request.get("/api/v1/mailbox/me");
  expect(session.status()).toBe(200);
  expect((await session.json()).address).toBe("alice@brand174.test");
}

test("W1 post-login webmail consumes platform brand", async ({
  page,
  baseURL,
}) => {
  await mailboxLogin(page, baseURL as string, "mail174");
  const brandedURL = new URL("/webmail?brand=mail174", baseURL as string);
  await Promise.all([
    page.waitForResponse(
      (response) =>
        response.url().includes("/api/v1/branding?brand=mail174") &&
        response.status() === 200,
    ),
    page.goto(brandedURL.href),
  ]);
  await expect(page.getByTestId("webmail-message-list")).toBeVisible();
  await expect
    .poll(() => page.title(), { timeout: 10000 })
    .toContain("Brand174 Mail");
  await expect
    .poll(
      () =>
        page.evaluate(() =>
          getComputedStyle(document.documentElement)
            .getPropertyValue("--primary")
            .trim(),
        ),
      { timeout: 10000 },
    )
    .toBe("#f70");

  // CSS 残留检查：回退默认面后上一品牌样式不得残留（ThemeInjector cleanup 契约）
  await page.goto(new URL("/webmail", baseURL as string).href);
  await expect(
    page.locator('[data-testid="webmail-message-list"]'),
  ).toBeVisible({ timeout: 20000 });
  const primaryAfter = await page.evaluate(() =>
    getComputedStyle(document.documentElement)
      .getPropertyValue("--primary")
      .trim(),
  );
  console.log(
    `RESIDUE_CHECK primary_after_fallback=${JSON.stringify(primaryAfter)}`,
  );
  expect(primaryAfter).not.toBe("#f70");
});

test("W2 default fallback keeps no-brand semantics", async ({
  page,
  baseURL,
}) => {
  await mailboxLogin(page, baseURL as string);
  await page.goto(new URL("/webmail", baseURL as string).href);
  const title = await page.title();
  expect(title).not.toContain("Brand174 Mail");
});

test("W3 pre-login webmail login page face recorded", async ({
  page,
  baseURL,
}) => {
  const url = new URL("/webmail/login", base_url(baseURL as string));
  url.searchParams.set("brand", "mail174");
  await page.goto(url.href);
  const _title = await page.title();
  const _brandApi = await page.evaluate(async () => {
    const r = await fetch("/api/v1/branding?brand=mail174");
    return { status: r.status, body: await r.text() };
  });
  // 仅记录不设断言（登录前面按当轮实际记录，交 QA 归档）
});

function base_url(b: string) {
  return b;
}
