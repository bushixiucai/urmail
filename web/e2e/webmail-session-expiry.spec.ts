import { expect, test } from "@playwright/test";

// Run against the local Vite server. This fixture never calls a real backend.
test.skip(
  process.env.URMAIL_E2E_NATIVE_FIXTURE !== "1",
  "set URMAIL_E2E_NATIVE_FIXTURE=1 with a local Vite base URL",
);

const EXPIRED_SESSION = {
  token: "expired-session-fixture",
  address: "reader@example.test",
  expires_at: "2020-01-01T00:00:00Z",
};

test("an expired token lands on the login page without firing doomed requests", async ({
  page,
  baseURL,
}) => {
  if (
    !baseURL ||
    !["127.0.0.1", "localhost", "[::1]"].includes(new URL(baseURL).hostname)
  ) {
    throw new Error("Native webmail fixtures require a loopback Vite server");
  }
  const doomedCalls: string[] = [];
  await page.route("**/*", async (route) => {
    const url = new URL(route.request().url());
    if (!["127.0.0.1", "localhost", "[::1]"].includes(url.hostname))
      throw new Error("Fixture attempted non-loopback access");
    if (
      url.pathname.startsWith("/api/v1/mailbox/") &&
      !url.pathname.endsWith("/status")
    ) {
      doomedCalls.push(url.pathname);
      await route.fulfill({
        status: 401,
        contentType: "application/json",
        body: JSON.stringify({
          error: { code: "MAILBOX_UNAUTHORIZED", message: "unauthorized" },
        }),
      });
      return;
    }
    if (url.pathname.endsWith("/mailbox/status")) {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({ native: true }),
      });
      return;
    }
    await route.continue();
  });

  await page.addInitScript((session) => {
    sessionStorage.setItem("urmail.mailbox-token", session.token);
    sessionStorage.setItem("urmail.mailbox-address", session.address);
    sessionStorage.setItem("urmail.mailbox-expires", session.expires_at);
    localStorage.setItem("urmail.locale", "en");
  }, EXPIRED_SESSION);

  await page.goto("/webmail/inbox");

  // Route guard recognises the dead session before the inbox mounts.
  await expect(page).toHaveURL(/\/webmail\/login/);
  await expect
    .poll(() => doomedCalls.length, {
      message: "expired session must not fire authenticated requests",
    })
    .toBe(0);
  // The dead token was purged from storage.
  const stored = await page.evaluate(() =>
    sessionStorage.getItem("urmail.mailbox-token"),
  );
  expect(stored).toBeNull();
  // Login screen is rendered.
  await expect(page.locator("#mailbox-email")).toBeVisible();
});

test("a mid-session 401 preserves the workbench and offers one login recovery", async ({
  page,
  baseURL,
}) => {
  if (
    !baseURL ||
    !["127.0.0.1", "localhost", "[::1]"].includes(new URL(baseURL).hostname)
  ) {
    throw new Error("Native webmail fixtures require a loopback Vite server");
  }
  const loginLoads: string[] = [];
  await page.route("**/*", async (route) => {
    const url = new URL(route.request().url());
    if (!["127.0.0.1", "localhost", "[::1]"].includes(url.hostname))
      throw new Error("Fixture attempted non-loopback access");
    if (url.pathname === "/webmail/login") loginLoads.push(url.pathname);
    const path = url.pathname;
    if (!path.startsWith("/api/")) return route.continue();
    if (path.endsWith("/mailbox/status"))
      return route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({ native: true }),
      });
    if (path.endsWith("/mailbox/folders"))
      return route.fulfill({
        status: 401,
        contentType: "application/json",
        body: JSON.stringify({
          error: { code: "MAILBOX_UNAUTHORIZED", message: "unauthorized" },
        }),
      });
    // Remaining endpoints answer slowly so several requests race the redirect.
    await new Promise((resolve) => setTimeout(resolve, 400));
    return route.fulfill({
      status: 401,
      contentType: "application/json",
      body: JSON.stringify({
        error: { code: "MAILBOX_UNAUTHORIZED", message: "unauthorized" },
      }),
    });
  });

  await page.addInitScript(() => {
    if (sessionStorage.getItem("urmail.fixture-seeded")) return;
    sessionStorage.setItem("urmail.fixture-seeded", "1");
    sessionStorage.setItem("urmail.mailbox-token", "dies-mid-session");
    sessionStorage.setItem("urmail.mailbox-address", "reader@example.test");
    sessionStorage.setItem(
      "urmail.mailbox-expires",
      new Date(Date.now() + 3_600_000).toISOString(),
    );
    localStorage.setItem("urmail.locale", "en");
  });

  await page.goto("/webmail/inbox");
  await expect(page.getByTestId("webmail-reauth-modal")).toBeVisible();
  await expect(page.getByTestId("session-expired-banner")).toHaveCount(1);
  await expect(page).toHaveURL(/\/webmail\/inbox/);
  // The token is cleared so a refresh does not loop back into the inbox.
  const stored = await page.evaluate(() =>
    sessionStorage.getItem("urmail.mailbox-token"),
  );
  expect(stored).toBeNull();
  expect(loginLoads).toHaveLength(0);
});

for (const remembered of [false, true]) {
  test(`unlock clears the banner without reloading ${remembered ? "in both remembered-session tabs" : "in the current private tab"}`, async ({
    page,
    context,
  }) => {
    const seeded = {
      token: "fixture-old-session",
      address: "reader@example.test",
      expires_at: "2099-01-01T00:00:00Z",
    };
    await page.addInitScript(
      ({ seeded, remembered }) => {
        const s = remembered ? localStorage : sessionStorage;
        s.setItem("urmail.mailbox-address", seeded.address);
        s.setItem("urmail.mailbox-expires", seeded.expires_at);
        s.setItem("urmail.mailbox-token", seeded.token);
      },
      { seeded, remembered },
    );
    let expire = false;
    let delayIdentity = false;
    let releaseLate!: () => void;
    let pendingLate = false;
    let lateResponded = false;
    const delayed = new Promise<void>((resolve) => {
      releaseLate = resolve;
    });
    const fresh = "fixture-fresh-session";
    const recoveries: boolean[] = [];
    await context.route("**/api/**", async (route) => {
      const request = route.request();
      const path = new URL(request.url()).pathname;
      if (!path.startsWith("/api/")) return route.continue();
      const token = request.headers().authorization;
      if (path.endsWith("/session") && request.method() === "POST") {
        recoveries.push(request.postDataJSON().remember);
        return route.fulfill({ json: { ...seeded, token: fresh } });
      }
      if (
        path.endsWith("/identities") &&
        delayIdentity &&
        token === "Bearer " + seeded.token
      ) {
        pendingLate = true;
        await delayed;
        await route.fulfill({
          status: 401,
          json: { error: { code: "MAILBOX_UNAUTHORIZED", message: "expired" } },
        });
        lateResponded = true;
        return;
      }
      if (
        path.endsWith("/folders") &&
        expire &&
        token === "Bearer " + seeded.token
      ) {
        return route.fulfill({
          status: 401,
          json: { error: { code: "MAILBOX_UNAUTHORIZED", message: "expired" } },
        });
      }
      if (path.endsWith("/messages"))
        return route.fulfill({
          json: {
            uid_validity: 7,
            total: 1,
            messages: [
              {
                uid: 9,
                subject:
                  token === "Bearer " + fresh
                    ? "Recovered inbox"
                    : "Before expiry",
                date: "2026-12-01T12:00:00Z",
                from: [],
                flags: [],
                size: 12,
              },
            ],
          },
        });
      if (path.endsWith("/folders"))
        return route.fulfill({
          json: {
            folders: [
              { name: "INBOX", name_enc: "INBOX", delimiter: "/", flags: [] },
            ],
          },
        });
      if (path.endsWith("/status"))
        return route.fulfill({ json: { native: true } });
      if (path.endsWith("/drafts"))
        return route.fulfill({
          json: { saved: true, uid: 8, uid_validity: 7, name_enc: "Drafts" },
        });
      return route.fulfill({ json: {} });
    });
    await page.goto("/webmail/inbox");
    await expect(
      page.getByText("Before expiry", { exact: true }),
    ).toBeVisible();
    const peer = remembered ? await context.newPage() : null;
    if (peer) {
      await peer.goto(new URL("/webmail/inbox", page.url()).href);
      await expect(
        peer.getByText("Before expiry", { exact: true }),
      ).toBeVisible();
    }
    const pages = peer ? [page, peer] : [page];
    const navCounts = pages.map(() => 0);
    pages.forEach((p, i) =>
      p.on("framenavigated", (frame) => {
        if (frame === p.mainFrame()) navCounts[i]++;
      }),
    );
    delayIdentity = true;
    await page.getByTestId("webmail-compose-button").click();
    await page
      .getByTestId("compose-subject-input")
      .fill("Keep this draft open");
    await expect.poll(() => pendingLate).toBe(true);
    expire = true;
    await page.getByTestId("webmail-refresh-btn").click();
    for (const p of pages) {
      await expect(p.getByTestId("session-expired-banner")).toBeVisible();
      await expect(p.getByTestId("webmail-reauth-modal")).toBeVisible();
    }
    const modal = (peer ?? page).getByTestId("webmail-reauth-modal");
    await modal.locator("input[type=password]").fill("fixture-pass");
    await modal.locator("button[type=submit]").click();
    for (const p of pages) {
      await expect(p.getByTestId("session-expired-banner")).toHaveCount(0);
      await expect(p.getByTestId("webmail-reauth-modal")).toHaveCount(0);
      await expect(
        p.getByText("Recovered inbox", { exact: true }),
      ).toBeVisible();
    }
    releaseLate();
    await expect.poll(() => lateResponded).toBe(true);
    await page.getByTestId("webmail-refresh-btn").click();
    for (const p of pages)
      await expect(p.getByTestId("session-expired-banner")).toHaveCount(0);
    await expect(page.getByTestId("compose-subject-input")).toHaveValue(
      "Keep this draft open",
    );
    expect(recoveries).toEqual([remembered]);
    expect(navCounts).toEqual(pages.map(() => 0));
  });
}
