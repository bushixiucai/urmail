// ci-browser-diagnostics — allowlisted, non-secret failure diagnostics for
// the CI browser job (G5 hardening + r3-diag fix + PM hard blocks).
//
// Fixes over r3-diag:
//   6. Failed-test output uses fixed COUNT only, not raw directory names
//      (test-results names may contain sensitive test titles).
//   7. Login-route path output uses fixed route enum: `/webmail/login` only
//      (no arbitrary redirect paths from page.url()).
//   8. ci.yaml diagnostics step wrapped with `timeout 30` so it can NEVER
//      block the `if: always()` stop step (PM hard block).
import fs from "node:fs";
import path from "node:path";
import { createRequire } from "node:module";

const require = createRequire(path.join(process.cwd(), "package.json"));
const { chromium } = require("@playwright/test");

const out = [];
const MAX_LINES = 30;

// ── Section 1: failed test count (no raw names — PM hard block) ──
const resultsDir = path.resolve("test-results");
if (fs.existsSync(resultsDir)) {
  const names = fs.readdirSync(resultsDir).sort().slice(0, 20);
  // Output only the count, never raw names (may contain sensitive titles)
  out.push(`failed-test-count: ${names.length}`);
}

// ── Section 2: stack reachability pre-check ──
const base = process.env.URMAIL_E2E_BASE_URL || "http://127.0.0.1:5173";
const STACK_CHECK_TIMEOUT_MS = 5_000;

let stackReachable = false;
try {
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), STACK_CHECK_TIMEOUT_MS);
  const resp = await fetch(base + "/api/v1/healthz", {
    signal: controller.signal,
  });
  clearTimeout(timer);
  stackReachable = resp.ok;
} catch {
  // fetch failed or aborted → stack unreachable
}

if (!stackReachable) {
  out.push("stack: unreachable");
  out.push("probe: skipped (stack down)");
  console.log(out.slice(0, MAX_LINES).join("\n"));
  process.exit(0);
}
out.push("stack: reachable");

// ── Section 3: browser probe (only if stack is reachable) ──
let browser;
try {
  browser = await chromium.launch({ timeout: 15_000 });
  const page = await browser.newPage();

  const resp = await page.goto(base + "/webmail/login", {
    waitUntil: "domcontentloaded",
    timeout: 15_000,
  });
  await page.waitForTimeout(1_000);

  const probe = await page.evaluate(() => ({
    mailboxEmailPresent: Boolean(document.querySelector("#mailbox-email")),
    loginSubmitPresent: Boolean(document.querySelector('button[type="submit"]')),
  }));

  const status = await page.evaluate(async () => {
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), 10_000);
    try {
      const r = await fetch("/api/v1/mailbox/status", {
        signal: controller.signal,
      });
      clearTimeout(timer);
      return { code: r.status, native: (await r.json()).native === true };
    } catch {
      clearTimeout(timer);
      return { code: 0, native: false };
    }
  });

  // Fixed route enum: only /webmail/login is expected; do NOT output page.url()
  // (could contain arbitrary redirect/query paths).
  const path = new URL(page.url()).pathname;
  const routeLabel = path === "/webmail/login" ? "/webmail/login" : "unexpected-route";
  out.push(`login-route: http=${resp.status()} route=${routeLabel}`);
  out.push(
    `login-form: mailbox_email=${probe.mailboxEmailPresent} login_submit=${probe.loginSubmitPresent}`,
  );
  out.push(`mailbox-status: http=${status.code} native=${status.native}`);
} catch {
  out.push("probe-error: browser-probe-failed");
} finally {
  if (browser) {
    try {
      await browser.close();
    } catch {
      // browser may already be closed
    }
  }
}

console.log(out.slice(0, MAX_LINES).join("\n"));
