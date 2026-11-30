import { expect, test } from "@playwright/test";
import fs from "fs";

// BRAND-174 #174 O1 — brand-link login closed loop (frontend whole-package,
// exclusive tree 74adbe1f / tree 0ddd1cab). Real browser chain against the
// REAL urmaild binary (loopback 127.0.0.1:18211, embedded same-version dist,
// SQLite slice-1 seeded via b174seed, synthetic IMAP upstream on 18143).
//
// O1 gap under test: from the logged-out state, opening the brand link
// /webmail?brand=pixel174 renders the branded login face; after a REAL
// credential submission the success hop (mailbox-login-page.tsx navigate(next))
// strips ?brand= and lands the user on the unbranded default face. The
// contract pin below is the reproducible red at the frozen base; the record
// test captures the actual landing for the evidence package.
test.skip(process.env.URMAIL_E2E_LIVE !== "1", "live round only");

const ALICE = {
  email: "alice@brand174.live",
  password: "slice1-mailbox-password",
};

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
    `${shotDir()}/o1-debug-${tag}.json`,
    JSON.stringify(extra, null, 1),
  );
}

// Real login: open the brand link from the logged-out state, wait for the
// branded login face, then submit REAL synthetic credentials.
async function brandLinkLogin(page: import("@playwright/test").Page) {
  await page.goto("/webmail?brand=pixel174");
  await expect(page.locator("#mailbox-email")).toBeVisible({ timeout: 20_000 });
  const preLogin = await brandState(page);
  await page.screenshot({
    path: `${shotDir()}/o1-prelogin.png`,
    fullPage: false,
  });
  const loginPromise = page.waitForResponse(
    (r) =>
      r.url().includes("/api/v1/mailbox/session") &&
      r.request().method() === "POST",
  );
  await page.locator("#mailbox-email").fill(ALICE.email);
  await page.locator("#mailbox-password").fill(ALICE.password);
  await page.locator('button[type="submit"]').click();
  const loginResp = await loginPromise;
  await page.waitForURL(/\/webmail\/inbox/, { timeout: 20_000 });
  // Let the landing face mount and its brand fetch settle before sampling.
  await page.waitForTimeout(1_500);
  const landed = await brandState(page);
  await page.screenshot({
    path: `${shotDir()}/o1-landed.png`,
    fullPage: false,
  });
  const outbound = await noOutbound(page);
  return { preLogin, loginStatus: loginResp.status(), landed, outbound };
}

test("O1 record: actual landing after brand-link login is captured as-is", async ({
  page,
}) => {
  const { preLogin, loginStatus, landed, outbound } =
    await brandLinkLogin(page);
  await dump(page, "record", { preLogin, loginStatus, landed, outbound });
  console.log(
    `O1-RECORD prelogin title="${preLogin.title}" url="${preLogin.url}" primary=${preLogin.primary} | ` +
      `login=${loginStatus} landed title="${landed.title}" url="${landed.url}" primary=${landed.primary} ` +
      `pixelFavicon=${landed.favicons.some((h) => h.includes("b174-logo-pixel"))} outbound=${outbound.length}`,
  );
  expect(loginStatus).toBe(200);
  expect(preLogin.url).toContain("brand=pixel174");
  expect(preLogin.title).toContain("Pixel174");
  expect(preLogin.primary.toLowerCase()).toContain("#0af");
});

test("O1 pin: brand-link login keeps the brand through the success hop", async ({
  page,
}) => {
  const { preLogin, landed } = await brandLinkLogin(page);
  // Pre-login face must carry the brand (link source).
  expect(preLogin.title).toContain("Pixel174");
  expect(preLogin.primary.toLowerCase()).toContain("#0af");
  // Product contract: the real landing after login must stay on the SAME
  // brand — the success hop must not strip ?brand=.
  expect(landed.url).toContain("brand=pixel174");
  expect(landed.title).toContain("Pixel174");
  expect(landed.primary.toLowerCase()).toContain("#0af");
  expect(landed.favicons.some((h) => h.includes("b174-logo-pixel"))).toBe(true);
});
