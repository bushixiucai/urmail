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

function indexedRow(uid: number, count = 1) {
  return {
    uid,
    uid_validity: 7,
    conversation_id: `conversation-${uid}`,
    conversation_count: count,
    conversation_unread: count > 1 ? 2 : 0,
    subject: uid === 701 ? "Indexed project" : "Independent alert",
    size: 1024,
    date: "2026-12-03T09:00:00Z",
    from: [{ name: "Agent", email: "agent@example.test" }],
    flags: ["\\Seen"],
  };
}

test("indexed rows freeze the filtered conversation scope and anchor each member to its own mailbox", async ({
  page,
}) => {
  await setupListFixture(page);
  const first = indexedRow(701, 3);
  const other = indexedRow(702);
  const requests: URL[] = [];
  const scopes: Record<string, unknown>[] = [];
  let acknowledgeScope = false;
  let disableIndex = false;
  let applies = 0;
  const folder = "b64.SU5CT1g";
  const sent = "b64.U2VudA";
  await page.route("**/api/v1/mailbox/**", async (route) => {
    const request = route.request();
    const url = new URL(request.url());
    const path = url.pathname;
    requests.push(url);
    if (path.endsWith("/folders"))
      return route.fulfill({
        json: {
          folders: [
            {
              name: "INBOX",
              name_enc: "INBOX",
              flags: [],
              delimiter: "/",
              unseen: applies ? 0 : 2,
            },
            {
              name: "Sent",
              name_enc: sent,
              flags: ["\\Sent"],
              delimiter: "/",
              unseen: 0,
            },
          ],
        },
      });
    if (disableIndex && path.endsWith("/messages"))
      return route.fulfill({
        json: {
          messages: [
            {
              uid: 701,
              subject: first.subject,
              size: 1024,
              from: first.from,
              flags: ["\\Seen"],
            },
          ],
          total: 1,
          uid_validity: 8,
          conversation_mode: "individual",
          cursor_reset: true,
        },
      });
    if (path.endsWith("/messages"))
      return route.fulfill({
        json: {
          conversation_mode: "indexed",
          conversation_revision: 32,
          messages: [{ ...first, conversation_unread: applies ? 0 : 2 }, other],
          total: 2,
          total_messages: 4,
          uid_validity: 7,
        },
      });
    if (path.endsWith("/thread")) {
      const member = (uid: number, source: string, sourceEnc: string) => ({
        ...first,
        uid,
        folder: source,
        folder_enc: sourceEnc,
        uid_validity: source === "Sent" ? 12 : 7,
      });
      const earlier = url.searchParams.has("before"),
        newer = url.searchParams.has("after");
      const members = earlier
        ? [member(699, "INBOX", folder)]
        : newer
          ? [member(703, "INBOX", folder)]
          : [member(701, "INBOX", folder), member(701, "Sent", sent)];
      return route.fulfill({
        json: {
          conversation_id: "resolved-project",
          thread_id: 701,
          scope: "indexed",
          total: 4,
          unread_count: applies ? 0 : 2,
          messages: members,
          has_more_older: !earlier,
          has_more_newer: !newer,
          newer_count: newer ? 0 : 1,
          oldest: "window-before",
          newest: "window-after",
        },
      });
    }
    if (path.endsWith("/messages/701"))
      return route.fulfill({
        json: {
          ...first,
          uid_validity: path.includes(sent) ? 12 : 7,
          text: path.includes(sent)
            ? "Sent physical copy"
            : "Inbox physical copy",
          attachments: [],
        },
      });
    if (path.endsWith("/selections")) {
      scopes.push(request.postDataJSON());
      return route.fulfill({
        json: {
          token: "selection-token",
          count: 3,
          contains_probe: false,
          trash_count: 0,
          conversation_scope: acknowledgeScope,
        },
      });
    }
    if (path.endsWith("/apply")) {
      applies++;
      return route.fulfill({
        json: {
          token: "done",
          applied: 3,
          failed: 0,
          remaining: 0,
          uncertain: 0,
          results: [],
        },
      });
    }
    return route.fallback();
  });
  await page.goto("/webmail/inbox");
  await expect(page.getByTestId("loaded-range")).toContainText(
    "2 / 2 行 · 共 4 封",
  );
  await expect(
    page.getByTestId("mail-row-701").getByLabel("2 封未读"),
  ).toBeVisible();
  expect(
    requests.filter((url) => /\/messages\/(?:701|702)/.test(url.pathname)),
  ).toEqual([]);
  await expect(page.getByTestId("inbox-unread-badge")).toHaveText("2");
  await page.getByTestId("list-filter-button").click();
  await page.getByTestId("search-undated").check();
  await page.getByTestId("btn-submit-advanced-search").click();
  await expect(page.getByTestId("filter-chip-undated")).toBeVisible();
  await expect
    .poll(() =>
      requests.some((url) => url.searchParams.get("q") === "is:undated"),
    )
    .toBe(true);
  await page.keyboard.press("j");
  await page.keyboard.press("s");
  await expect(
    page.getByText("会话范围已变更，请刷新列表并重新选择。"),
  ).toBeVisible();
  expect(scopes.at(-1)).toMatchObject({
    conversation_ids: ["conversation-701"],
    q: "is:undated",
  });
  await page.getByTestId("mail-check-701").click();
  await expect(page.getByTestId("bulk-selected-label")).toHaveText(
    "已选 1 行 · 共 3 封",
  );
  await page.getByTestId("bulk-read").click();
  await expect(
    page.getByText("会话范围已变更，请刷新列表并重新选择。"),
  ).toBeVisible();
  expect(applies).toBe(0);
  acknowledgeScope = true;
  await page.getByTestId("bulk-read").click();
  await expect(page.getByRole("dialog")).toContainText("3 封");
  await expect(page.getByRole("dialog")).toContainText("is:undated");
  expect(scopes.at(-1)).toEqual({
    folder: "INBOX",
    uid_validity: 7,
    conversation_revision: 32,
    q: "is:undated",
    conversation_ids: ["conversation-701"],
  });
  await page
    .getByRole("dialog")
    .getByRole("button", { name: "标为已读", exact: true })
    .focus();
  await page.keyboard.press("Enter");
  await expect.poll(() => applies).toBe(1);
  await expect(page.getByTestId("inbox-unread-badge")).toHaveCount(0);
  await expect(
    page.getByTestId("mail-row-701").getByLabel("2 封未读"),
  ).toHaveCount(0);
  await page.getByTestId("mail-row-701").click({ button: "right" });
  await page.getByRole("menuitem", { name: "打开会话" }).click();
  const stack = page.getByTestId("thread-stack");
  await expect(stack.getByText("Inbox physical copy")).toBeVisible();
  const initial = requests.find((u) => u.pathname.endsWith("/thread"))!;
  expect(initial.pathname).toContain("/701/thread");
  expect(Object.fromEntries(initial.searchParams)).toMatchObject({
    conversation_id: "conversation-701",
    uid_validity: "7",
    anchor_uid: "701",
    limit: "20",
  });
  await expect(stack.getByTestId("thread-card-701")).toHaveCount(2);
  await page.getByTestId("thread-load-earlier").click();
  await expect(stack.getByTestId("thread-card-699")).toBeVisible();
  await page.getByTestId("thread-load-newer").click();
  await expect(stack.getByTestId("thread-card-703")).toBeVisible();
  expect(
    requests
      .find((u) => u.searchParams.has("after"))
      ?.searchParams.get("conversation_id"),
  ).toBe("resolved-project");
  const sentHeader = stack
    .getByTestId("thread-card-header-701")
    .filter({ hasText: "已发送" });
  await sentHeader.click();
  await expect(stack.getByText("Sent physical copy")).toBeVisible();
  await sentHeader.focus();
  await page.keyboard.press("Shift+u");
  await expect
    .poll(() => scopes.at(-1))
    .toEqual({ refs: [{ folder_enc: sent, uid_validity: 12, uid: 701 }] });
  expect(
    requests.some(
      (u) =>
        u.pathname.endsWith(`/${sent}/messages/701`) &&
        u.searchParams.get("uid_validity") === "12",
    ),
  ).toBe(true);
  disableIndex = true;
  await page
    .getByTestId("webmail-message-list")
    .getByRole("button", { name: "刷新", exact: true })
    .click();
  await expect(stack).toHaveCount(0);
  await expect(page.getByText("Sent physical copy")).toBeVisible();
});

test("indexed pagination keeps fifty rows on failure and replaces expired pages without opening mail", async ({
  page,
}) => {
  await setupListFixture(page);
  let phase: "failure" | "second" | "reset" = "failure";
  const pages: URL[] = [];
  await page.route("**/api/v1/mailbox/folders/*/messages?**", async (route) => {
    const url = new URL(route.request().url());
    pages.push(url);
    const cursor = url.searchParams.get("page_token");
    const common = {
      conversation_mode: "indexed",
      uid_validity: 7,
      conversation_revision: 22,
      total: 103,
      total_messages: 103,
    };
    if (cursor === "opaque-one" && phase === "failure")
      return route.fulfill({
        status: 503,
        json: { error: { code: "IMAP_UNAVAILABLE" } },
      });
    if (cursor === "opaque-two" && phase === "reset")
      return route.fulfill({
        json: {
          ...common,
          cursor_reset: true,
          conversation_revision: 23,
          total: 1,
          total_messages: 1,
          messages: [indexedRow(999)],
        },
      });
    const end = cursor === "opaque-one" ? 100 : 50;
    return route.fulfill({
      json: {
        ...common,
        messages: Array.from({ length: 50 }, (_, i) =>
          indexedRow(end - 49 + i),
        ),
        next_page_token: cursor === "opaque-one" ? "opaque-two" : "opaque-one",
      },
    });
  });
  await page.goto("/webmail/inbox");
  await expect(page.getByTestId("loaded-range")).toContainText(
    "50 / 103 行 · 共 103 封",
  );
  expect(Object.fromEntries(pages[0].searchParams)).toMatchObject({
    limit: "50",
    thread: "1",
    conversations: "1",
  });
  await page.getByTestId("select-all-button").click();
  await expect(page.getByTestId("bulk-selected-label")).toHaveText(
    "已选 50 行 · 共 50 封",
  );
  await expect(page.getByTestId("select-matching")).toContainText("103 封");
  await page.getByTestId("select-all-button").click();
  await page.getByTestId("list-load-more").click();
  await expect(page.getByText("下一页加载失败。")).toBeVisible({
    timeout: 15000,
  });
  await expect(page.getByTestId("loaded-range")).toContainText("50 / 103 行");
  phase = "second";
  await page.getByRole("button", { name: "重试", exact: true }).click();
  await expect(page.getByTestId("loaded-range")).toContainText("100 / 103 行");
  phase = "reset";
  await page.getByTestId("list-load-more").click();
  await expect(page.getByTestId("loaded-range")).toContainText(
    "1 / 1 行 · 共 1 封",
  );
  await expect(page.getByTestId("mail-row-999")).toHaveAttribute(
    "data-active",
    "false",
  );
  expect(pages.every((url) => !url.searchParams.has("cursor"))).toBe(true);
  await expect(page.getByTestId("list-load-more")).toHaveCount(0);
});

test("rows from different generations never share a write scope and an individual fallback ignores obsolete threading", async ({
  page,
}) => {
  await setupListFixture(page);
  let fallback = false;
  const scopes: Record<string, unknown>[] = [];
  const memberRequests: string[] = [];
  await page.route("**/api/v1/mailbox/**", async (route) => {
    const req = route.request(),
      url = new URL(req.url());
    if (url.pathname.endsWith("/messages")) {
      if (fallback)
        return route.fulfill({
          json: {
            conversation_mode: "individual",
            total: 2,
            total_messages: 2,
            uid_validity: 7,
            messages: [811, 812].map((uid) => ({
              uid,
              uid_validity: 7,
              subject: "Escalation",
              size: 10,
              flags: ["\\Seen"],
              thread_id: 811,
              thread_count: 2,
              from: [],
            })),
          },
        });
      const second = url.searchParams.has("page_token");
      return route.fulfill({
        json: {
          conversation_mode: "indexed",
          conversation_revision: second ? 8 : 7,
          snapshot_revision: 7,
          total: 2,
          total_messages: 2,
          uid_validity: 7,
          messages: [indexedRow(second ? 812 : 811)],
          next_page_token: second ? undefined : "second",
        },
      });
    }
    if (url.pathname.endsWith("/selections")) {
      scopes.push(req.postDataJSON());
      return route.fulfill({
        json: {
          token: "preview",
          count: 1,
          trash_count: 0,
          conversation_scope: true,
        },
      });
    }
    if (url.pathname.endsWith("/thread")) {
      memberRequests.push(url.href);
      return route.fulfill({ status: 404, json: {} });
    }
    if (url.pathname.endsWith("/messages/812"))
      return route.fulfill({
        json: {
          uid: 812,
          uid_validity: 7,
          subject: "Escalation",
          size: 10,
          flags: ["\\Seen"],
          from: [],
          text: "Individual physical copy",
          attachments: [],
        },
      });
    return route.fallback();
  });
  await page.goto("/webmail/inbox");
  await page.getByTestId("list-load-more").click();
  await page.getByTestId("mail-check-812").click();
  await page.getByTestId("bulk-read").click();
  await expect(page.getByRole("dialog")).toBeVisible();
  expect(scopes.at(-1)).toMatchObject({
    conversation_ids: ["conversation-812"],
    conversation_revision: 8,
  });
  await page
    .getByRole("dialog")
    .getByRole("button", { name: "取消", exact: true })
    .click();
  await page.getByTestId("mail-check-811").click();
  await page.getByTestId("bulk-read").click();
  await expect(
    page.getByText("会话范围已变更，请刷新列表并重新选择。"),
  ).toBeVisible();
  expect(scopes).toHaveLength(1);
  fallback = true;
  await page.getByTestId("select-all-button").click();
  await page
    .getByTestId("webmail-message-list")
    .getByRole("button", { name: "刷新", exact: true })
    .click();
  await expect(page.getByTestId("loaded-range")).not.toContainText(" 行");
  await expect(page.getByText("当前按单封邮件显示。")).toHaveCount(0);
  await expect(page.getByTestId("mail-row-811")).toBeVisible();
  await expect(page.getByTestId("mail-row-812")).toBeVisible();
  await page.getByTestId("mail-row-812").getByText("Escalation").click();
  await expect(page.getByText("Individual physical copy")).toBeVisible();
  expect(memberRequests).toEqual([]);
});

test("an enabled index honors Retry-After on initial load, refresh and continuation without dropping loaded rows", async ({
  page,
}) => {
  await setupListFixture(page);
  const attempts = { first: [] as number[], next: 0 };
  let laggingFirst = false;
  await page.route("**/api/v1/mailbox/folders/*/messages?**", async (route) => {
    const url = new URL(route.request().url());
    const next = url.searchParams.has("page_token");
    if (next) attempts.next++;
    else attempts.first.push(Date.now());
    if (
      next
        ? attempts.next === 1
        : Date.now() - attempts.first[0] < 500 || laggingFirst
    ) {
      return route.fulfill({
        status: 409,
        headers: { "Retry-After": laggingFirst ? "0" : "1" },
        json: {
          error: { code: "FOLDER_CONFLICT", message: "error.FOLDER_CONFLICT" },
        },
      });
    }
    return route.fulfill({
      json: {
        conversation_mode: "indexed",
        uid_validity: 7,
        conversation_revision: 5,
        snapshot_revision: 5,
        total: 2,
        total_messages: 2,
        messages: [indexedRow(next ? 812 : 811)],
        next_page_token: next ? "" : "next",
      },
    });
  });
  await page.goto("/webmail/inbox");
  const first = page.getByTestId("mail-row-811");
  await expect(first).toBeVisible();
  const bootRequests = attempts.first.length;
  expect(attempts.first.at(-1)! - attempts.first[0]).toBeGreaterThanOrEqual(
    950,
  );
  laggingFirst = true;
  await page
    .getByTestId("webmail-message-list")
    .getByRole("button", { name: "刷新", exact: true })
    .click();
  const notice = page
    .getByRole("alert")
    .filter({ hasText: "会话列表仍在同步，请稍后重试。" });
  await expect(notice).toBeVisible();
  await expect(first).toBeVisible();
  expect(attempts.first).toHaveLength(bootRequests + 4);
  laggingFirst = false;
  await notice.getByRole("button", { name: "重试" }).click();
  await expect(notice).toHaveCount(0);
  await page.getByTestId("list-load-more").click();
  await expect(first).toBeVisible();
  await expect(page.getByTestId("mail-row-812")).toBeVisible();
  expect(attempts.next).toBe(2);
  await expect(page.getByTestId("mail-row-812")).toHaveAttribute(
    "data-active",
    "false",
  );
});

for (const status of [403, 404]) {
  test(`a folder returning ${status} during pagination drops cached rows and the opened body but keeps other folders accessible`, async ({
    page,
  }) => {
    await setupListFixture(page);
    let revoked = false,
      navigationReads = 0;
    const message = indexedRow(801);
    await page.route("**/api/v1/mailbox/**", async (route) => {
      const url = new URL(route.request().url());
      if (url.pathname.endsWith("/folders")) {
        navigationReads++;
        return route.fulfill({
          json: {
            folders: [
              ...(revoked
                ? []
                : [
                    {
                      name: "INBOX",
                      name_enc: "INBOX",
                      flags: [],
                      delimiter: "/",
                    },
                  ]),
              {
                name: "Archive",
                name_enc: "Archive",
                flags: ["\\Archive"],
                delimiter: "/",
              },
            ],
          },
        });
      }
      if (url.pathname.endsWith("/Archive/messages")) {
        return route.fulfill({
          json: {
            messages: [{ ...message, subject: "Accessible archive message" }],
            total: 1,
            uid_validity: 7,
            conversation_mode: "individual",
          },
        });
      }
      if (url.pathname.endsWith("/messages")) {
        if (url.searchParams.has("page_token")) revoked = true;
        if (revoked)
          return route.fulfill({
            status,
            json: {
              error: {
                code: status === 404 ? "MESSAGE_NOT_FOUND" : "FORBIDDEN",
              },
            },
          });
        return route.fulfill({
          json: {
            messages: [message],
            conversation_mode: "indexed",
            uid_validity: 7,
            conversation_revision: 1,
            total: 2,
            total_messages: 2,
            next_page_token: "second",
          },
        });
      }
      if (url.pathname.endsWith("/thread"))
        return route.fulfill({
          json: {
            messages: [{ ...message, folder_enc: "INBOX", folder: "INBOX" }],
            conversation_id: message.conversation_id,
            scope: "indexed",
            total: 1,
            unread_count: 0,
          },
        });
      if (url.pathname.endsWith("/messages/801"))
        return route.fulfill({
          json: {
            ...message,
            text: "Previously accessible body",
            attachments: [],
          },
        });
      return route.fallback();
    });
    await page.goto("/webmail/inbox");
    await page
      .getByTestId("mail-row-801")
      .getByText("Independent alert")
      .click();
    await expect(page.getByText("Previously accessible body")).toBeVisible();
    const readsBefore = navigationReads;
    await page.getByTestId("list-load-more").click();
    await expect(
      page.getByText("此文件夹已无法访问，请选择其他文件夹或重试。"),
    ).toBeVisible();
    await expect(page.getByTestId("mail-row-801")).toHaveCount(0);
    await expect(page.getByText("Previously accessible body")).toHaveCount(0);
    await expect.poll(() => navigationReads).toBeGreaterThan(readsBefore);
    await page.getByTestId("nav-folder-archive").click();
    await expect(page.getByText("Accessible archive message")).toBeVisible();
    await expect(page.getByText("Previously accessible body")).toHaveCount(0);
  });
}
