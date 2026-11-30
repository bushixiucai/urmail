import { expect, test } from "@playwright/test";
import fs from "fs";

// BRAND-174 #174 O1 — fix-round browser matrix on the REAL urmaild binary
// (loopback 127.0.0.1:18211, embedded dist built from the O1 fix commit,
// SQLite slice-1 seeded via b174seed, synthetic IMAP upstream on 18143).
//
// Acceptance targets (whole chain keeps the SAME brand before and after
// login; no brand keeps the default; the REVIEW-FE-008 next whitelist is
// NOT relaxed; invalid input keeps the existing safe behaviour):
//   T1 logged-out brand link → real login → landing keeps ?brand= (default path)
//   T2 brand + legal in-app ?next= → landing keeps next's own params + brand
//   T3 no brand → landing stays the brandless default
//   T4 off-app ?next= still rejected; brand still applies via default path
//   T5 session-present redirect (/webmail/login?brand=…) keeps ?brand= with no re-login
//   T6 invalid credentials → stays on the branded login face with the error, no hop
test.skip(process.env.URMAIL_E2E_LIVE !== "1", "live round only");

const ALICE = {
  email: "alice@brand174.live",
  password: "slice1-mailbox-password",
};
const ORIGIN = "http://127.0.0.1:18211";

async function brandState(page: import("@playwright/test").Page) {
  return page.evaluate(() => ({
    title: document.title,
    url: window.location.href,
    primary: (
      getComputedStyle(document.documentElement).getPropertyValue(
        "--primary",
      ) || ""
    ).trim(),
    favicons: Array.from(document.querySelectorAll('link[rel="icon"]')).map(
      (l) => (l as HTMLLinkElement).href,
    ),
    imgSrcs: Array.from(document.images).map((i) => i.src),
  }));
}

async function noOutbound(page: import("@playwright/test").Page) {
  return page.evaluate(() =>
    performance
      .getEntriesByType("resource")
      .filter((r) => !r.name.startsWith(window.location.origin))
      .map((r) => r.name),
  );
}

function shotDir(): string {
  return process.env.URMAIL_E2E_SHOT_DIR!;
}

async function dump(
  page: import("@playwright/test").Page,
  tag: string,
  extra: unknown,
) {
  fs.writeFileSync(
    `${shotDir()}/o1fix-debug-${tag}.json`,
    JSON.stringify(extra, null, 1),
  );
}

// Poll the workbench-managed title until it settles (branding fetch + real
// is:unseen query — no fixed waits standing in for app state).
async function waitForTitle(
  page: import("@playwright/test").Page,
  match: (t: string) => boolean,
  timeoutMs = 20_000,
): Promise<string> {
  const deadline = Date.now() + timeoutMs;
  let title = "";
  for (;;) {
    title = (await brandState(page)).title;
    if (match(title)) return title;
    if (Date.now() > deadline) break;
    await page.waitForTimeout(500);
  }
  throw new Error(`title never settled: got "${title}"`);
}

async function assertPixelBrand(
  page: import("@playwright/test").Page,
  tag: string,
) {
  const settled = await waitForTitle(page, (t) =>
    /\(\d+\) Pixel174 Corp$/.test(t),
  );
  const s = await brandState(page);
  expect(s.url).toContain("brand=pixel174");
  expect(s.primary.toLowerCase()).toContain("#0af");
  expect(s.favicons.some((h) => h.includes("b174-logo-pixel"))).toBe(true);
  await page.screenshot({
    path: `${shotDir()}/o1fix-${tag}.png`,
    fullPage: false,
  });
  console.log(
    `O1FIX ${tag} title="${settled}" url="${s.url}" primary=${s.primary} favicon=pixel-bound`,
  );
  return s;
}

// Real login form submission (never API-forged sessions).
async function submitLogin(
  page: import("@playwright/test").Page,
  email: string,
  password: string,
) {
  const loginPromise = page.waitForResponse(
    (r) =>
      r.url().includes("/api/v1/mailbox/session") &&
      r.request().method() === "POST",
  );
  await page.locator("#mailbox-email").fill(email);
  await page.locator("#mailbox-password").fill(password);
  await page.locator('button[type="submit"]').click();
  return loginPromise;
}

test("T1 brand link default path: logged-out → branded login → landing keeps ?brand=", async ({
  page,
}) => {
  await page.goto("/webmail?brand=pixel174");
  await expect(page.locator("#mailbox-email")).toBeVisible({ timeout: 20_000 });
  const pre = await brandState(page);
  expect(pre.title).toContain("Pixel174");
  expect(pre.primary.toLowerCase()).toContain("#0af");
  expect(pre.favicons.some((h) => h.includes("b174-logo-pixel"))).toBe(true);
  await page.screenshot({
    path: `${shotDir()}/o1fix-t1-prelogin.png`,
    fullPage: false,
  });

  const loginResp = await submitLogin(page, ALICE.email, ALICE.password);
  expect(loginResp.status()).toBe(200);
  await page.waitForURL(`${ORIGIN}/webmail/inbox?brand=pixel174`, {
    timeout: 20_000,
  });
  const s = await assertPixelBrand(page, "t1-landed");
  const outbound = await noOutbound(page);
  await dump(page, "t1", { pre, landed: s, outbound });
  expect(outbound).toEqual([]);
});

test("T2 brand + legal in-app next: landing keeps next params and brand", async ({
  page,
}) => {
  const target = "/webmail/inbox?folder=b64.SU5CT1g&x=1";
  await page.goto(
    `/webmail/login?brand=pixel174&next=${encodeURIComponent(target)}`,
  );
  await expect(page.locator("#mailbox-email")).toBeVisible({ timeout: 20_000 });

  const loginResp = await submitLogin(page, ALICE.email, ALICE.password);
  expect(loginResp.status()).toBe(200);
  await page.waitForURL(/folder=b64\.SU5CT1g/, { timeout: 20_000 });
  const s = await assertPixelBrand(page, "t2-landed");

  const landed = new URL(s.url);
  const params = landed.searchParams;
  expect(landed.pathname).toBe("/webmail/inbox");
  expect(params.get("folder")).toBe("b64.SU5CT1g");
  expect(params.get("x")).toBe("1");
  expect(params.get("brand")).toBe("pixel174");
  const outbound = await noOutbound(page);
  await dump(page, "t2", { landedUrl: s.url, outbound });
  expect(outbound).toEqual([]);
});

test("T3 no brand: landing stays the brandless default", async ({ page }) => {
  await page.goto("/webmail/login");
  await expect(page.locator("#mailbox-email")).toBeVisible({ timeout: 20_000 });

  const loginResp = await submitLogin(page, ALICE.email, ALICE.password);
  expect(loginResp.status()).toBe(200);
  await page.waitForURL(`${ORIGIN}/webmail/inbox`, { timeout: 20_000 });
  await waitForTitle(page, (t) => /\(\d+\) Default174 Brand$/.test(t));
  const s = await brandState(page);
  expect(s.url).not.toContain("brand=");
  expect(s.primary.toLowerCase()).not.toContain("#0af");
  expect(s.favicons.some((h) => h.includes("b174-logo-pixel"))).toBe(false);
  await page.screenshot({
    path: `${shotDir()}/o1fix-t3-default.png`,
    fullPage: false,
  });
  const outbound = await noOutbound(page);
  await dump(page, "t3", { landed: s, outbound });
  console.log(`O1FIX t3 title="${s.title}" url="${s.url}" default-face-kept`);
});

test("T4 off-app next still rejected while brand applies via default path", async ({
  page,
}) => {
  await page.goto(
    `/webmail/login?brand=pixel174&next=${encodeURIComponent("https://evil.example.test/steal")}`,
  );
  await expect(page.locator("#mailbox-email")).toBeVisible({ timeout: 20_000 });

  const loginResp = await submitLogin(page, ALICE.email, ALICE.password);
  expect(loginResp.status()).toBe(200);
  await page.waitForURL(`${ORIGIN}/webmail/inbox?brand=pixel174`, {
    timeout: 20_000,
  });
  const s = await assertPixelBrand(page, "t4-landed");
  expect(new URL(s.url).origin).toBe(ORIGIN);
  expect(s.url).not.toContain("evil.example.test");
  await dump(page, "t4", { landed: s });
});

test("T5 session-present redirect: /webmail/login?brand= keeps ?brand= without re-login", async ({
  page,
}) => {
  let sessionPosts = 0;
  page.on("response", (r) => {
    if (
      r.url().includes("/api/v1/mailbox/session") &&
      r.request().method() === "POST"
    )
      sessionPosts += 1;
  });

  // Establish a real session first (plain login).
  await page.goto("/webmail/login");
  await expect(page.locator("#mailbox-email")).toBeVisible({ timeout: 20_000 });
  const first = await submitLogin(page, ALICE.email, ALICE.password);
  expect(first.status()).toBe(200);
  await page.waitForURL(`${ORIGIN}/webmail/inbox`, { timeout: 20_000 });

  // Now hit the brand link while the session is live: the redirect hop must
  // keep the brand and must NOT go through the login form again.
  await page.goto("/webmail/login?brand=pixel174");
  await page.waitForURL(`${ORIGIN}/webmail/inbox?brand=pixel174`, {
    timeout: 20_000,
  });
  const s = await assertPixelBrand(page, "t5-redirected");
  expect(sessionPosts).toBe(1);
  await dump(page, "t5", { landed: s, sessionPosts });
});

test("T6 invalid credentials: branded login face keeps the error, no hop", async ({
  page,
}) => {
  await page.goto("/webmail?brand=pixel174");
  await expect(page.locator("#mailbox-email")).toBeVisible({ timeout: 20_000 });

  const loginResp = await submitLogin(
    page,
    ALICE.email,
    "definitely-wrong-password",
  );
  expect(loginResp.status()).toBe(401);
  await expect(page.locator('[role="alert"]')).toBeVisible({ timeout: 10_000 });
  await page.waitForTimeout(800); // let any (wrong) navigation surface — there must be none
  const s = await brandState(page);
  expect(s.url).toContain("brand=pixel174");
  expect(s.url).not.toContain("/webmail/inbox");
  expect(s.title).toContain("Pixel174");
  expect(s.primary.toLowerCase()).toContain("#0af");
  await page.screenshot({
    path: `${shotDir()}/o1fix-t6-invalid.png`,
    fullPage: false,
  });
  await dump(page, "t6", { landed: s });
  console.log(`O1FIX t6 stayed="${s.url}" alert-visible title="${s.title}"`);
});
