// ci-browser-diagnostics — allowlisted, non-secret failure diagnostics for
// the CI browser job (G5 hardening). Prints ONLY fixed-typed, sanitized
// facts: the failed-test titles (playwright test-results directory names),
// and a live probe of the dev entry's login route (sanitized path without
// query, login-form element presence booleans, mailbox status endpoint HTTP
// code and native boolean). Never prints DOM snapshots, headers, URL query
// parameters, storage values, or repository file contents. Output is hard-
// capped; every probe failure degrades to a short one-line error.
import fs from "node:fs";
import path from "node:path";
import { createRequire } from "node:module";

// The step runs with working-directory: web — resolve @playwright/test from
// the web checkout's node_modules (the script itself lives in scripts/).
const require = createRequire(path.join(process.cwd(), "package.json"));
const { chromium } = require("@playwright/test");

const out = [];
const MAX_LINES = 30;

const resultsDir = path.resolve("test-results");
if (fs.existsSync(resultsDir)) {
  for (const name of fs.readdirSync(resultsDir).sort().slice(0, 20)) {
    out.push(`failed-test: ${name}`);
  }
}

try {
  const base = process.env.URMAIL_E2E_BASE_URL || "http://127.0.0.1:5173";
  const browser = await chromium.launch();
  const page = await browser.newPage();
  const resp = await page.goto(base + "/webmail/login", {
    waitUntil: "domcontentloaded",
    timeout: 20_000,
  });
  await page.waitForTimeout(1_000);
  const probe = await page.evaluate(() => ({
    mailboxEmailPresent: Boolean(document.querySelector("#mailbox-email")),
    loginSubmitPresent: Boolean(document.querySelector('button[type="submit"]')),
  }));
  const status = await page.evaluate(async () => {
    const r = await fetch("/api/v1/mailbox/status");
    return { code: r.status, native: (await r.json()).native === true };
  });
  out.push(
    `login-route: http=${resp.status()} path=${new URL(page.url()).pathname}`,
  );
  out.push(
    `login-form: mailbox_email=${probe.mailboxEmailPresent} login_submit=${probe.loginSubmitPresent}`,
  );
  out.push(`mailbox-status: http=${status.code} native=${status.native}`);
  await browser.close();
} catch (err) {
  const message = String(err && err.message ? err.message : err).split("\n")[0];
  out.push(`probe-error: ${message.slice(0, 160)}`);
}

console.log(out.slice(0, MAX_LINES).join("\n"));
