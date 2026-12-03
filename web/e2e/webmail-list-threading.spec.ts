import { expect, test, type Page } from "@playwright/test";
import { readFile } from "node:fs/promises";
import { resolve } from "node:path";

test.skip(
  process.env.URMAIL_E2E_NATIVE_FIXTURE !== "1",
  "Requires the isolated local Vite fixture",
);

async function setupListFixture(page: Page, locale = "zh-CN") {
  const catalogue = JSON.parse(
    await readFile(
      resolve(process.cwd(), `../internal/i18n/locales/${locale}.json`),
      "utf8",
    ),
  ) as Record<string, string>;

  await page.addInitScript((locale) => {
    localStorage.setItem("urmail.locale", locale);
    sessionStorage.setItem("urmail.mailbox-token", "fixture-token");
    sessionStorage.setItem("urmail.mailbox-address", "reader@example.test");
    localStorage.setItem("urmail.webmail_version", "next");
  }, locale);

  await page.route("**/*", async (route) => {
    const url = new URL(route.request().url());
    const path = url.pathname;
    if (!path.startsWith("/api/")) return route.continue();

    let payload: unknown = {};
    if (path.startsWith("/api/v1/i18n/")) payload = catalogue;
    else if (path.endsWith("/branding"))
      payload = { brand: { name: "urMail Next", theme: {} } };
    else if (path.endsWith("/mailbox/status"))
      payload = { native: true, mail_host: "box.example.test" };
    else if (path.endsWith("/mailbox/folders"))
      payload = {
        folders: [
          { name: "INBOX", name_enc: "INBOX", delimiter: "/", flags: [] },
        ],
      };
    else if (path.endsWith("/messages"))
      payload = {
        messages: [
          {
            uid: 201,
            subject: "Project Status Update",
            from: [{ name: "Alice", email: "alice@example.test" }],
            date: "2026-11-06T09:00:00Z",
            flags: ["\\Seen"],
            size: 1024,
            thread_id: 10,
            thread_count: 2,
          },
          {
            uid: 202,
            subject: "Re: Project Status Update",
            from: [{ name: "Bob", email: "bob@example.test" }],
            date: "2026-11-06T10:00:00Z",
            flags: [],
            size: 2048,
            thread_id: 10,
            thread_count: 2,
          },
          {
            uid: 203,
            subject: "Standup Notes",
            from: [{ name: "Charlie", email: "charlie@example.test" }],
            date: "2026-11-05T14:00:00Z",
            flags: ["\\Flagged"],
            size: 512,
          },
        ],
        total: 3,
        uid_validity: 7,
      };
    else if (path.includes("/messages/202"))
      payload = {
        uid: 202,
        subject: "Re: Project Status Update",
        from: [{ name: "Bob", email: "bob@example.test" }],
        date: "2026-11-06T10:00:00Z",
        flags: [],
        size: 2048,
        text: "Updated project plan.",
        attachments: [],
      };
    else if (path.includes("/messages/201"))
      payload = {
        uid: 201,
        subject: "Project Status Update",
        from: [{ name: "Alice", email: "alice@example.test" }],
        date: "2026-11-06T09:00:00Z",
        flags: ["\\Seen"],
        size: 1024,
        text: "Kicking off the project plan.",
        attachments: [],
      };

    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify(payload),
    });
  });
}

test.describe("Webmail List & Threading", () => {
  test("renders threads, expands/collapses threads, selects a sort field and direction, and toggles selection", async ({
    page,
  }) => {
    await setupListFixture(page);
    await page.goto("/webmail/inbox");

    // Wait for message list to load
    const listPane = page.getByTestId("webmail-message-list-pane");
    await expect(listPane).toBeVisible();

    // 1. Thread toggle & expand/collapse
    const threadToggle = page.getByTestId("thread-toggle-10");
    await expect(threadToggle).toBeVisible();

    // Top message 202 is visible
    const row202 = page.getByTestId("mail-row-202");
    await expect(row202).toBeVisible();

    // Initially child message 201 is collapsed
    const row201 = page.getByTestId("mail-row-201");
    await expect(row201).toHaveCount(0);

    // Expand thread
    await threadToggle.click();
    await expect(page.getByTestId("mail-row-201")).toBeVisible();

    // Collapse thread
    await threadToggle.click();
    await expect(page.getByTestId("mail-row-201")).toHaveCount(0);

    const sort = page.getByTestId("sort-toggle-button");
    await expect(sort).toHaveValue("date:desc");
    const sortedRequest = page.waitForRequest((req) => {
      const url = new URL(req.url());
      return (
        url.pathname.endsWith("/messages") &&
        url.searchParams.get("sort") === "subject" &&
        url.searchParams.get("order") === "asc"
      );
    });
    await sort.selectOption("subject:asc");
    await sortedRequest;
    await expect(sort).toHaveValue("subject:asc");

    // 3. Select all and range selection
    const selectAllBtn = page.getByTestId("select-all-button");
    await expect(selectAllBtn).toBeVisible();
    await selectAllBtn.click();
    await expect(row201).toHaveAttribute("data-selected", "true");

    await selectAllBtn.click();
    await expect(row201).toHaveAttribute("data-selected", "false");
  });

  for (const [locale, currentLabel, nextLabel] of [
    ["zh-CN", "发件日期 · 最新在前", "大小 · 从小到大"],
    ["en", "Sent date · Newest first", "Size · Smallest first"],
  ]) {
    test(`shows the full sort before opening the menu in a 320px ${locale} viewport`, async ({
      page,
    }) => {
      await page.setViewportSize({ width: 320, height: 800 });
      await setupListFixture(page, locale);
      await page.goto("/webmail/inbox");
      await expect(page.getByTestId("mail-row-202")).toBeVisible();
      const select = page.getByTestId("sort-toggle-button");
      const checkLabel = async (expected: string) => {
        await expect(select.locator("option:checked")).toHaveText(expected);
        const box = await select.evaluate((element) => {
          const el = element as HTMLSelectElement;
          const style = getComputedStyle(el);
          const ctx = document.createElement("canvas").getContext("2d")!;
          ctx.font = style.fontSize + " " + style.fontFamily;
          const { right, left, width } = el.getBoundingClientRect();
          return {
            left,
            right,
            width,
            content: ctx.measureText(el.selectedOptions[0].textContent || "")
              .width,
          };
        });
        expect(box.left).toBeGreaterThanOrEqual(0);
        expect(box.right).toBeLessThanOrEqual(320);
        expect(box.width).toBeGreaterThanOrEqual(box.content + 16);
      };
      await checkLabel(currentLabel);
      const requests: string[] = [];
      page.on("request", (request) => {
        const u = new URL(request.url());
        if (u.pathname.endsWith("/messages"))
          requests.push(
            u.searchParams.get("sort") + ":" + u.searchParams.get("order"),
          );
      });
      await select.click();
      await page.keyboard.press("Escape");
      await checkLabel(currentLabel);
      expect(requests).toEqual([]);
      await select.selectOption("size:asc");
      await expect.poll(() => requests).toEqual(["size:asc"]);
      await checkLabel(nextLabel);
    });
  }

  test("changing an all-folder search sort requests the new order", async ({
    page,
  }) => {
    await setupListFixture(page);
    const requested: string[] = [];
    await page.route("**/api/v1/mailbox/search?**", async (route) => {
      const q = new URL(route.request().url()).searchParams;
      const sort = (q.get("sort") || "date") + ":" + (q.get("order") || "desc");
      requested.push(sort);
      await route.fulfill({
        json: {
          messages: [
            {
              uid: 1,
              uid_validity: 7,
              folder: "INBOX",
              folder_enc: "INBOX",
              subject: sort,
              flags: [],
              from: [],
              size: 5,
            },
          ],
          total: 1,
          truncated: true,
          q: "search",
        },
      });
    });
    await page.goto("/webmail/inbox");
    const search = page.getByTestId("webmail-search-input");
    await search.fill("search");
    await search.press("Enter");
    const row = page.getByTestId("mail-row-1");
    await expect(row).toContainText("date:desc");
    await expect(page.getByTestId("webmail-search-capped")).toContainText(
      "仅显示部分搜索结果",
    );
    await expect(page.getByTestId("loaded-range")).not.toContainText("共 1");
    await expect(page.getByTestId("folder-name-header")).toHaveText(
      "所有文件夹",
    );
    await page.getByTestId("sort-toggle-button").selectOption("arrival:asc");
    await expect(row).toContainText("arrival:asc");
    expect(requested).toEqual(["date:desc", "arrival:asc"]);
  });

  for (const cause of ["the IMAP cursor disappears", "UIDVALIDITY changes"]) {
    test(`replaces loaded pages when ${cause}`, async ({ page }) => {
      await setupListFixture(page);
      const row = (uid: number) => ({
        uid,
        subject: `Subject ${uid}`,
        date: "2026-11-06T09:00:00Z",
        from: [],
        flags: [],
        size: 10,
      });
      let cursorRequested = false;
      let resyncReads = 0;
      const cursorReset = cause === "the IMAP cursor disappears";
      await page.route("**/folders/*/messages?**", async (route) => {
        const next = new URL(route.request().url()).searchParams.has("cursor");
        if (next) cursorRequested = true;
        else if (cursorRequested) resyncReads++;
        if (next && !cursorReset)
          return route.fulfill({
            json: {
              messages: [row(888)],
              total: 3,
              uid_validity: 8,
              next_cursor: 0,
            },
          });
        const restarted = cursorRequested;
        return route.fulfill({
          json: {
            messages: restarted
              ? [row(999)]
              : Array.from({ length: 50 }, (_, i) => row(i + 1)),
            total: restarted ? 1 : 150,
            uid_validity: cursorReset || !restarted ? 7 : 8,
            next_cursor: restarted ? 0 : 50,
            cursor_reset: next && cursorReset,
          },
        });
      });
      await page.goto("/webmail/inbox");
      await expect(page.getByTestId("mail-row-1")).toBeVisible();
      await page.getByTestId("message-rows-container").evaluate((el) => {
        el.scrollTop = el.scrollHeight;
        el.dispatchEvent(new Event("scroll"));
      });
      await expect(page.getByTestId("mail-row-999")).toBeVisible();
      await expect(page.getByTestId("mail-row-1")).toHaveCount(0);
      await expect(page.getByTestId("mail-row-888")).toHaveCount(0);
      await expect(page.getByTestId("loaded-range")).toContainText("1–1");
      expect(resyncReads).toBe(cursorReset ? 0 : 1);
    });
  }

  test("thread stack: opens with only the newest card expanded and navigates", async ({
    page,
  }) => {
    await setupListFixture(page);
    await page.goto("/webmail/inbox");

    // Opening a thread requires an explicit row action.
    await expect(page.getByTestId("mail-row-202")).toBeVisible();
    await expect(page.getByTestId("thread-stack")).toHaveCount(0);

    // Open the thread representative (newest = uid 202). Click the subject
    // area — the row's center sits on the thread badge, which only expands.
    await page.getByTestId("mail-row-202").click({
      position: { x: 200, y: 20 },
    });

    // Reading pane switches to the stacked cards view.
    const stack = page.getByTestId("thread-stack");
    await expect(stack).toBeVisible();
    await expect(page.getByTestId("thread-card-201")).toBeVisible();
    await expect(page.getByTestId("thread-card-202")).toBeVisible();

    // Default: only the newest (202) is expanded.
    await expect(page.getByTestId("thread-card-202")).toHaveAttribute(
      "data-expanded",
      "true",
    );
    await expect(page.getByTestId("thread-card-201")).toHaveAttribute(
      "data-expanded",
      "false",
    );

    // Thread bar shows member count and prev/next controls.
    await expect(page.getByTestId("thread-prev")).toBeVisible();
    await expect(page.getByTestId("thread-next")).toBeVisible();

    // Click the older card header: it expands, the other collapses.
    await page.getByTestId("thread-card-header-201").click();
    await expect(page.getByTestId("thread-card-201")).toHaveAttribute(
      "data-expanded",
      "true",
    );
    await expect(page.getByTestId("thread-card-202")).toHaveAttribute(
      "data-expanded",
      "false",
    );

    // Reply actions scope to the expanded card.
    await expect(page.getByTestId("thread-card-reply")).toBeVisible();

    // Prev at the oldest card is disabled; navigate next back to 202.
    await expect(page.getByTestId("thread-prev")).toBeDisabled();
    await page.getByTestId("thread-next").click();
    await expect(page.getByTestId("thread-card-202")).toHaveAttribute(
      "data-expanded",
      "true",
    );
    await expect(page.getByTestId("thread-card-201")).toHaveAttribute(
      "data-expanded",
      "false",
    );
  });
});

for (const locale of ["zh-CN", "en"]) {
  test(`keeps the complete folder name, count and sort visible at desktop list widths in ${locale}`, async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await setupListFixture(page, locale);
    await page.route("**/folders/*/messages?*", async (route) => {
      const messages = Array.from({ length: 50 }, (_, i) => ({
        uid: 1000 + i,
        subject: "Layout sample " + i,
        date: "2026-12-03T02:00:00Z",
        flags: ["\\Seen"],
        size: 10,
        from: [],
      }));
      await route.fulfill({
        json: { messages, total: 37923, uid_validity: 7 },
      });
    });
    for (const width of [360, 280, 560]) {
      if (width !== 360)
        await page.evaluate(
          (w) => localStorage.setItem("urmail.webmail.list_width", String(w)),
          width,
        );
      await page.goto("/webmail/inbox");
      const pane = page.getByTestId("webmail-message-list-pane");
      const name = page.getByTestId("folder-name-header");
      const count = page.getByTestId("loaded-range");
      const sort = page.getByTestId("sort-toggle-button");
      await expect(count).toContainText("37923");
      await expect(name).toHaveText(locale === "zh-CN" ? "收件箱" : "Inbox");
      const bounds = await pane.boundingBox();
      expect(Math.round(bounds!.width)).toBe(width);
      for (const control of [name, count, sort]) {
        const box = await control.boundingBox();
        expect(box!.x).toBeGreaterThanOrEqual(bounds!.x);
        expect(box!.x + box!.width).toBeLessThanOrEqual(
          bounds!.x + bounds!.width + 1,
        );
        expect(
          await control.evaluate((el) => el.scrollWidth <= el.clientWidth + 1),
        ).toBe(true);
      }
    }
  });
}
