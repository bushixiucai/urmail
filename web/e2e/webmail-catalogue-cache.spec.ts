import { expect, test } from "@playwright/test";
import { createServer, get } from "node:http";
import { readFile } from "node:fs/promises";
import { resolve } from "node:path";

test.skip(
  process.env.URMAIL_E2E_NATIVE_FIXTURE !== "1",
  "Requires the local webmail UI",
);

const menuLabels = {
  "zh-CN": [
    "发件日期 · 最新在前",
    "发件日期 · 最早在前",
    "入箱时间 · 最新在前",
    "入箱时间 · 最早在前",
    "主题 · Z → A",
    "主题 · A → Z",
    "发件人 · Z → A",
    "发件人 · A → Z",
    "大小 · 从大到小",
    "大小 · 从小到大",
  ],
  en: [
    "Sent date · Newest first",
    "Sent date · Oldest first",
    "Arrival time · Newest first",
    "Arrival time · Oldest first",
    "Subject · Z → A",
    "Subject · A → Z",
    "From · Z → A",
    "From · A → Z",
    "Size · Largest first",
    "Size · Smallest first",
  ],
};

for (const locale of ["zh-CN", "en"] as const) {
  test(`new ${locale} sorting options with a still-fresh previous catalogue in Chromium's cache`, async ({
    page,
    baseURL,
  }) => {
    if (
      !baseURL ||
      !["localhost", "127.0.0.1"].includes(new URL(baseURL).hostname)
    )
      throw new Error("Loopback UI required");
    const current = JSON.parse(
      await readFile(
        resolve(process.cwd(), `../internal/i18n/locales/${locale}.json`),
        "utf8",
      ),
    );
    const legacy = { ...current };
    for (const key of Object.keys(legacy))
      if (/^webmail_next\.sort_(time|text|size)_(desc|asc)$/.test(key))
        delete legacy[key];
    const cataloguePath = "/api/v1/i18n/" + locale;
    const requests: Array<{ release: string; etag?: string }> = [];
    let upgraded = false;

    // A real HTTP origin keeps Chromium's disk and memory caches active.
    const server = createServer((req, res) => {
      const path = new URL(req.url || "/", "http://localhost").pathname;
      if (path === cataloguePath) {
        const release = upgraded ? "current" : "legacy";
        const etag = '"' + release + '"';
        requests.push({ release, etag: req.headers["if-none-match"] });
        res.setHeader("Cache-Control", "public, max-age=3600");
        res.setHeader("ETag", etag);
        if (req.headers["if-none-match"] === etag) {
          res.writeHead(304);
          res.end();
          return;
        }
        res.setHeader("Content-Type", "application/json");
        res.end(JSON.stringify(upgraded ? current : legacy));
        return;
      }
      if (path === "/away" || (path === "/webmail/inbox" && !upgraded)) {
        res.setHeader("Cache-Control", "no-store");
        res.setHeader("Content-Type", "text/html; charset=utf-8");
        res.end(
          path === "/away"
            ? '<a href="/webmail/inbox">Return to inbox</a>'
            : `<a href="/away">Leave inbox</a><script>fetch(${JSON.stringify(cataloguePath)}, { headers: { Accept: "application/json" } }).then(r => r.json()).then(dict => { document.body.dataset.missing = String(!dict["webmail_next.sort_time_desc"]); });</script>`,
        );
        return;
      }
      if (path.startsWith("/api/")) {
        res.setHeader("Content-Type", "application/json");
        if (path.endsWith("/mailbox/folders"))
          res.end(
            JSON.stringify({
              folders: [{ name: "INBOX", name_enc: "INBOX", delimiter: "/" }],
            }),
          );
        else if (path.endsWith("/messages"))
          res.end(JSON.stringify({ messages: [], total: 0, uid_validity: 9 }));
        else if (path.endsWith("/mailbox/status"))
          res.end(JSON.stringify({ native: true }));
        else if (path.endsWith("/mailbox/settings"))
          res.end(
            JSON.stringify({
              address: "reader@example.test",
              preferences: {},
              version: 1,
            }),
          );
        else res.end("{}");
        return;
      }
      const target = new URL(baseURL);
      target.pathname = path === "/webmail/inbox" ? "/" : path;
      target.search = new URL(req.url || "/", "http://localhost").search;
      const proxy = get(target, (upstream) => {
        res.writeHead(upstream.statusCode ?? 502, upstream.headers);
        upstream.pipe(res);
      });
      proxy.on("error", () => {
        res.writeHead(502);
        res.end();
      });
    });
    await new Promise<void>((resolve) =>
      server.listen(0, "127.0.0.1", resolve),
    );
    try {
      const address = server.address();
      if (!address || typeof address === "string")
        throw new Error("Missing fixture port");
      const inbox = `http://127.0.0.1:${address.port}/webmail/inbox`;
      await page.addInitScript((locale) => {
        localStorage.setItem("urmail.locale", locale);
        sessionStorage.setItem("urmail.mailbox-token", "fixture-session");
        sessionStorage.setItem("urmail.mailbox-address", "reader@example.test");
      }, locale);
      await page.goto(inbox);
      await expect(page.locator("body")).toHaveAttribute(
        "data-missing",
        "true",
      );
      await page.getByRole("link", { name: "Leave inbox" }).click();
      upgraded = true;
      const stillOld = await page.evaluate(async (path) => {
        const response = await fetch(path, {
          headers: { Accept: "application/json" },
        });
        const dict = await response.json();
        return (
          response.headers.get("ETag") === '"legacy"' &&
          !dict["webmail_next.sort_time_desc"]
        );
      }, cataloguePath);
      expect(stillOld).toBe(true);
      expect(requests.map((req) => req.release)).toEqual(["legacy"]);

      await page.getByRole("link", { name: "Return to inbox" }).click();
      await expect(page).toHaveURL(inbox);
      const sort = page.getByTestId("sort-toggle-button");
      await expect(sort.locator("option")).toHaveText(menuLabels[locale]);
      await expect(sort).toHaveAttribute("title", menuLabels[locale][0]);
      await sort.selectOption("arrival:asc");
      await expect(sort).toHaveAttribute("title", menuLabels[locale][3]);
      expect(requests).toContainEqual({ release: "current", etag: '"legacy"' });
      await page.goto(new URL("/away", inbox).href);
      await page.getByRole("link", { name: "Return to inbox" }).click();
      await expect(sort.locator("option")).toHaveText(menuLabels[locale]);
      expect(requests).toContainEqual({
        release: "current",
        etag: '"current"',
      });
    } finally {
      server.closeAllConnections();
      await new Promise<void>((resolve, reject) =>
        server.close((error) => (error ? reject(error) : resolve())),
      );
    }
  });
}
