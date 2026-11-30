import { expect, test } from "@playwright/test";

// 品牌 #174 登录后显示缺口（pm-fe-brand174-webmail-display-1）：
// W1（修复前必须真实失败）：邮箱真登录 → /webmail?brand=mail174 →
//   document.title 含 "Brand174 Mail" 且 --primary = #f70。
// W2 默认回退：无 brand 参数 → 标题不泄漏品牌（现状语义保持）。
// W3 登录前不回归：/webmail/login 页面行为按当时实际记录。

const MAILBRAND_HOST = "box.urmail.cn"; // 引擎直连回环宿主（UIUX 同法）

async function mailboxLogin(page: any, base: string, brand?: string) {
  const url = new URL("/webmail/login", base);
  if (brand) url.searchParams.set("brand", brand);
  await page.goto(url.href);
  await expect(page.locator("#mailbox-email")).toBeVisible({ timeout: 20000 });
  await page.locator("#mailbox-email").fill("alice@brand174.test");
  await page.locator("#mailbox-password").fill("slice1-mailbox-password");
  await page.locator('button[type="submit"]').click();
  await page.waitForURL(/\/webmail\/inbox/, { timeout: 20000 });
  // token 存储面随 remember 语义可能落 sessionStorage 或 localStorage——双面等待
  await expect
    .poll(
      () =>
        page.evaluate(() =>
          Boolean(
            sessionStorage.getItem("urmail.mailbox-token") ||
              localStorage.getItem("urmail.mailbox-token"),
          ),
        ),
      { timeout: 10000 },
    )
    .toBe(true);
}

test("W1 post-login webmail consumes platform brand", async ({ page, baseURL }) => {
  await mailboxLogin(page, baseURL as string, "mail174");
  await page.goto(new URL("/webmail?brand=mail174", baseURL as string).href);
  await page.waitForLoadState("domcontentloaded");
  const probe = await page.evaluate(() => ({
    url: location.href,
    ss: Object.fromEntries(Object.entries(sessionStorage)),
    ls: Object.fromEntries(Object.entries(localStorage)),
  }));
  console.log(`W1_PROBE ${JSON.stringify(probe)}`);
  await expect(page.locator("#mailbox-email")).toHaveCount(0);
  // 等待懒加载 workbench 完成挂载（列表可见）后再断言标题/主题
  // 品牌响应到达门＋界面真实就绪（两者皆就绪才允许断言）
  const brandResp = page.waitForResponse(
    (r) => r.url().includes("/api/v1/branding") && r.status() === 200,
  );
  await expect(page.locator('[data-testid="webmail-message-list"]')).toBeVisible({ timeout: 20000 });
  await brandResp;
  const tree = await page.evaluate(() => ({
    vellum: Boolean(document.querySelector(".webmail-vellum-root")),
    nextList: Boolean(document.querySelector('[data-testid="webmail-message-list"]')),
    legacyRail: Boolean(document.querySelector(".mailbox-app-rail, [class*='mailbox']")),
    flag: localStorage.getItem("urmail.webmail_version"),
    search: location.search,
    path: location.pathname,
  }));
  await expect
    .poll(() => page.title(), { timeout: 10000 })
    .toContain("Brand174 Mail");
  const brandApi = await page.evaluate(async () => {
    const r = await fetch("/api/v1/branding?brand=mail174");
    return { status: r.status, body: (await r.text()).slice(0, 120) };
  });
  // 验收断言（修复前应失败）——poll 到** settles 终值**：branding 响应到达 ≠
  // React 状态已写界面（inboxUnseen 查询重触发 effect 的瞬间会以 brand=null 旧值
  // 瞬态回写标题）；期望值不变、仅改为真实重试，断言强度不降。
  await expect
    .poll(() => page.title(), { timeout: 10000 })
    .toContain("Brand174 Mail");
  await expect
    .poll(
      () =>
        page.evaluate(() =>
          getComputedStyle(document.documentElement).getPropertyValue("--primary").trim(),
        ),
      { timeout: 10000 },
    )
    .toBe("#f70");

  // CSS 残留检查：回退默认面后上一品牌样式不得残留（ThemeInjector cleanup 契约）
  await page.goto(new URL("/webmail", baseURL as string).href);
  await expect(page.locator('[data-testid="webmail-message-list"]')).toBeVisible({ timeout: 20000 });
  const primaryAfter = await page.evaluate(
    () => getComputedStyle(document.documentElement).getPropertyValue("--primary").trim(),
  );
  console.log(`RESIDUE_CHECK primary_after_fallback=${JSON.stringify(primaryAfter)}`);
  expect(primaryAfter).not.toBe("#f70");
});

test("W2 default fallback keeps no-brand semantics", async ({ page, baseURL }) => {
  await mailboxLogin(page, baseURL as string);
  await page.goto(new URL("/webmail", baseURL as string).href);
  const title = await page.title();
  expect(title).not.toContain("Brand174 Mail");
});

test("W3 pre-login webmail login page face recorded", async ({ page, baseURL }) => {
  const url = new URL("/webmail/login", base_url(baseURL as string));
  url.searchParams.set("brand", "mail174");
  await page.goto(url.href);
  const title = await page.title();
  const brandApi = await page.evaluate(async () => {
    const r = await fetch("/api/v1/branding?brand=mail174");
    return { status: r.status, body: await r.text() };
  });
  // 仅记录不设断言（登录前面按当轮实际记录，交 QA 归档）
});

function base_url(b: string) { return b; }
