import { expect, test, type Locator, type Page } from "@playwright/test";
import { mkdir, readFile, writeFile } from "node:fs/promises";
import { resolve } from "node:path";

test.skip(
  process.env.URMAIL_E2E_NATIVE_FIXTURE !== "1",
  "Requires the isolated local Vite fixture",
);
const evidenceDirectory = resolve(
  process.cwd(),
  "../output/playwright/webmail-remediation",
);

async function bounded(locator: Locator, width: number) {
  await expect(locator).toBeVisible();
  const box = await locator.boundingBox();
  expect(box).not.toBeNull();
  expect(box!.x).toBeGreaterThanOrEqual(-1);
  expect(box!.x + box!.width).toBeLessThanOrEqual(width + 1);
  expect(box!.width).toBeGreaterThan(0);
  return box;
}

async function localFixture(page: Page, locale: string) {
  const catalogue = JSON.parse(
    await readFile(
      resolve(process.cwd(), `../internal/i18n/locales/${locale}.json`),
      "utf8",
    ),
  ) as Record<string, string>;
  const longHTML =
    "<html><body>" +
    Array.from(
      { length: 100 },
      (_, i) => `<p>Message paragraph ${i + 1}</p>`,
    ).join("") +
    "<p>FINAL MESSAGE LINE</p></body></html>";
  await page.addInitScript(
    ({ locale }) => {
      sessionStorage.setItem(
        "urmail.mailbox-token",
        "isolated-browser-fixture",
      );
      sessionStorage.setItem("urmail.mailbox-address", "reader@example.test");
      localStorage.setItem("urmail.locale", locale);
      // Exercise a persisted desktop size on narrow screens.
      localStorage.setItem("urmail.webmail.listWidth", "650");
    },
    { locale },
  );
  await page.route("**/*", async (route) => {
    const url = new URL(route.request().url());
    if (!["127.0.0.1", "localhost", "[::1]"].includes(url.hostname))
      throw new Error("Non-loopback request in isolated fixture");
    const path = url.pathname;
    if (!path.startsWith("/api/")) return route.continue();
    let payload: unknown;
    let status = 200;
    if (path.startsWith("/api/v1/i18n/")) payload = catalogue;
    else if (path.endsWith("/mailbox/status"))
      payload = { native: true, mail_host: "box.example.test" };
    else if (path.endsWith("/mailbox/settings"))
      payload = {
        address: "reader@example.test",
        display_name: "Reader",
        signature_text: "",
        signature_html: "",
        preferences: {},
        version: 1,
      };
    else if (path.endsWith("/mailbox/identities"))
      payload = {
        identities: [{ address: "reader@example.test", primary: true }],
      };
    else if (path.endsWith("/mailbox/folders"))
      payload = {
        folders: [
          { name: "INBOX", name_enc: "b64.SU5CT1g", delimiter: "/", flags: [] },
        ],
      };
    else if (/\/messages\/1$/.test(path))
      payload = {
        uid: 1,
        uid_validity: 9,
        subject: "Viewport fixture",
        from: [{ email: "sender@example.test" }],
        to: [{ email: "reader@example.test" }],
        date: "2026-10-30T08:00:00Z",
        flags: ["\\Seen"],
        size: 90000,
        has_attachments: false,
        html: longHTML,
        attachments: [],
        notes: [],
        authentication: { status: "unknown", reason: "receive_proof_missing" },
      };
    else if (path.endsWith("/messages"))
      payload = {
        messages: [
          {
            uid: 1,
            uid_validity: 9,
            folder_enc: "b64.SU5CT1g",
            subject: "Viewport fixture",
            from: [{ email: "sender@example.test" }],
            date: "2026-10-30T08:00:00Z",
            flags: ["\\Seen"],
            size: 90000,
            has_attachments: false,
          },
        ],
        uid_validity: 9,
        total: 1,
        limit: 50,
        offset: 0,
      };
    else if (path.endsWith("/calendars/invitations")) {
      status = 404;
      payload = { error: { code: "CALENDAR_INVITATION_NOT_FOUND" } };
    } else if (path.endsWith("/calendars/reminders"))
      payload = { reminders: [] };
    else if (path.endsWith("/calendars/events"))
      payload = { events: [], next_cursor: 0 };
    else if (path.endsWith("/contacts/groups")) payload = { groups: [] };
    else if (path.endsWith("/contacts"))
      payload = { contacts: [], next_cursor: 0 };
    else if (path.endsWith("/ai/target"))
      payload = {
        enabled: false,
        managed: false,
        provider: "",
        model: "",
        config_digest: "none",
      };
    else {
      status = 404;
      payload = { error: { code: "NOT_FOUND" } };
    }
    await route.fulfill({
      status,
      contentType: "application/json",
      body: JSON.stringify(payload),
    });
  });
  for (const key of [
    "page.webmail.app_mail",
    "page.webmail.message_actions",
    "page.webmail.ai_copilot",
  ])
    expect(catalogue[key], `Missing ${locale} translation ${key}`).toBeTruthy();
  return catalogue;
}

for (const locale of ["en", "zh-CN"]) {
  test(`mailbox navigation and long HTML remain usable across viewports (${locale})`, async ({
    page,
    baseURL,
    browserName,
  }) => {
    test.setTimeout(120000);
    if (
      !baseURL ||
      !["127.0.0.1", "localhost", "[::1]"].includes(new URL(baseURL).hostname)
    )
      throw new Error("Loopback fixture required");
    const t = await localFixture(page, locale);
    const geometries: unknown[] = [];
    await mkdir(evidenceDirectory, { recursive: true });
    const views = [320, 375, 390, 430, 768, 1440].map((width) => ({
      width,
      height: 900,
      label: String(width),
    }));
    views.push(
      { width: 720, height: 450, label: "zoom200-equivalent" },
      { width: 390, height: 420, label: "short-viewport" },
    );
    for (const { width, height, label } of views) {
      await page.setViewportSize({ width, height });
      await page.goto("/webmail/inbox");
      await expect(
        page.getByText("Viewport fixture", { exact: true }),
      ).toBeVisible();
      const mobile = width < 768;
      const more = page.getByTestId(
        mobile ? "webmail-more-btn" : "webmail-settings-btn",
      );
      const compose = page.getByTestId(
        mobile ? "mobile-compose-fab" : "webmail-compose-button",
      );
      const list = page.getByTestId("webmail-message-list");
      const moreBox = await bounded(more, width);
      const composeBox = await bounded(compose, width);
      const listBox = await bounded(list, width);
      if (mobile) {
        expect(Math.abs(listBox!.width - width)).toBeLessThanOrEqual(2);
        const nav = page.getByTestId("webmail-mobile-bottom-nav");
        for (const [module, key] of [
          ["contacts", "contacts.title"],
          ["calendar", "webmail_next.app_calendar"],
        ] as const) {
          await nav.getByRole("button", { name: t[key], exact: true }).click();
          await expect(
            page.getByTestId(`webmail-${module}-workspace`),
          ).toBeVisible();
          await expect(page).toHaveURL(new RegExp("/webmail/" + module));
        }
        await nav
          .getByRole("button", {
            name: t["webmail_next.app_mail"],
            exact: true,
          })
          .click();
        await more.click();
        await bounded(page.getByTestId("webmail-more-settings"), width);
        await bounded(page.getByTestId("webmail-more-logout"), width);
        await page.getByTestId("webmail-more-commands").click();
        await bounded(page.getByTestId("command-palette-input"), width);
        await page.keyboard.press("Escape");
        await expect(page.getByTestId("command-palette-input")).toBeHidden();
      }
      await list.getByText("Viewport fixture", { exact: true }).click();
      const readingArea = page.getByTestId("webmail-reading-pane-wrapper");
      const readingBox = await readingArea.boundingBox();
      expect(readingBox!.height).toBeGreaterThanOrEqual(
        Math.min(180, height * 0.3),
      );
      const summary = page
        .locator("summary")
        .filter({ hasText: t["page.webmail.message_actions"] });
      await summary.click();
      for (const key of [
        "page.webmail.view_headers",
        "page.webmail.download_eml",
        "page.webmail.print_message",
      ]) {
        const action = page.getByRole("button", { name: t[key], exact: true });
        await action.scrollIntoViewIfNeeded();
        await bounded(action, width);
      }
      await summary.click();
      const frame = page.frameLocator("iframe");
      await expect(
        frame.getByText("FINAL MESSAGE LINE", { exact: true }),
      ).toBeAttached();
      const finalLine = frame.getByText("FINAL MESSAGE LINE", { exact: true });
      // Scroll the two independent viewports in sequence. A single recursive
      // scrollIntoView can oscillate between an opaque frame and its parent
      // on a short viewport; this also verifies both actual scroll containers.
      await finalLine.evaluate((element) => {
        const scroller = element.ownerDocument.scrollingElement;
        scroller?.scrollTo({ top: scroller.scrollHeight, behavior: "instant" });
      });
      await page
        .locator("iframe")
        .evaluate((element) =>
          element.scrollIntoView({ block: "end", behavior: "instant" }),
        );
      // Opaque iframe borders can clip half a CSS pixel of the line box.
      // Require the complete readable line, allowing only that rounding margin.
      await expect(finalLine).toBeInViewport({ ratio: 0.95 });
      expect(await page.locator("iframe").getAttribute("sandbox")).toBe(
        "allow-same-origin",
      );
      await page.screenshot({
        path: resolve(
          evidenceDirectory,
          `${browserName}-${locale}-${label}.png`,
        ),
        fullPage: true,
      });
      geometries.push({
        browserName,
        locale,
        height,
        label,
        reading: readingBox,
        width,
        more: moreBox,
        compose: composeBox,
        list: listBox,
      });
    }
    await writeFile(
      resolve(evidenceDirectory, `${browserName}-${locale}-geometry.json`),
      JSON.stringify(geometries, null, 2),
    );
  });
}

// These loopback route fixtures exercise browser state and request contracts.
// Real SMTP, IMAP, PostgreSQL and RLS are verified by separate acceptance tests.
const crossFolderRows = [
  {
    uid: 1,
    uid_validity: 9,
    folder_enc: "b64.SU5CT1g",
    folder: "INBOX",
    subject: "Browser cross inbox",
    from: [{ email: "sender@example.test" }],
    date: "2026-10-30T08:00:00Z",
    flags: ["\\Seen"],
    size: 100,
    has_attachments: false,
  },
  {
    uid: 1,
    uid_validity: 11,
    folder_enc: "b64.QXJjaGl2ZQ",
    folder: "Archive",
    subject: "Browser cross archive",
    from: [{ email: "sender@example.test" }],
    date: "2026-10-30T08:00:00Z",
    flags: ["\\Seen"],
    size: 100,
    has_attachments: false,
  },
];

async function crossFolderFixture(page: Page) {
  const t = await localFixture(page, "en");
  const operations: string[] = [];
  let rows = [...crossFolderRows];
  const selectedRefs = crossFolderRows.map(
    ({ folder_enc, uid_validity, uid }) => ({ folder_enc, uid_validity, uid }),
  );
  await page.route("**/api/v1/mailbox/**", async (route) => {
    const url = new URL(route.request().url());
    let payload: unknown;
    if (url.pathname.endsWith("/folders")) {
      payload = {
        folders: crossFolderRows.map((row) => ({
          name: row.folder,
          name_enc: row.folder_enc,
          delimiter: "/",
          flags: [],
        })),
      };
    } else if (url.pathname.endsWith("/search")) {
      payload = { messages: rows, total: rows.length, limit: 50, offset: 0 };
    } else if (url.pathname.endsWith("/selections")) {
      const body = route.request().postDataJSON();
      expect(body.refs).toEqual(selectedRefs);
      payload = {
        token: "matching",
        count: 2,
        trash_count: 0,
        contains_probe: false,
      };
    } else if (
      url.pathname.includes("/selections/") &&
      url.pathname.endsWith("/apply")
    ) {
      expect(route.request().postDataJSON().action).toEqual("trash");
      const token = url.pathname.split("/").at(-2)!;
      operations.push(token);
      const index = token === "matching" ? 0 : 1;
      const status = token === "archive-first" ? "failed" : "success";
      const tokenAfter =
        token === "matching"
          ? "archive-first"
          : token === "archive-first"
            ? "archive-retry"
            : "done";
      if (status === "success")
        rows = rows.filter(
          (row) => row.folder_enc !== selectedRefs[index].folder_enc,
        );
      payload = {
        token: tokenAfter,
        applied: status === "success" ? 1 : 0,
        failed: status === "failed" ? 1 : 0,
        uncertain: 0,
        remaining: rows.length,
        results: [{ ...selectedRefs[index], status }],
      };
    } else if (/\/messages\/1$/.test(url.pathname)) {
      const row = crossFolderRows.find((item) =>
        url.pathname.includes(`/folders/${item.folder_enc}/`),
      );
      if (!row) throw new Error("Unexpected cross-folder detail source");
      payload = { ...row, text: `${row.subject} body`, attachments: [] };
    } else {
      return route.fallback();
    }
    await route.fulfill({ json: payload });
  });
  return { t, operations };
}

async function searchEveryFolder(page: Page, query: string) {
  const input = page.getByTestId("webmail-search-input");
  await input.fill(query);
  await input.press("Enter");
}

test("cross-folder equal UIDs keep separate actions and retry only failed selections", async ({
  page,
}) => {
  const { t, operations } = await crossFolderFixture(page);
  await page.setViewportSize({ width: 1440, height: 1000 });
  await page.goto("/webmail/inbox");
  await expect(
    page.getByText("Viewport fixture", { exact: true }),
  ).toBeVisible();
  await searchEveryFolder(page, "cross");
  for (const row of crossFolderRows) {
    await page.getByText(row.subject, { exact: true }).click();
    await expect(
      page.getByRole("heading", { name: row.subject }),
    ).toBeVisible();
  }
  const listRow = (subject: string) =>
    page.getByTestId("mail-row-1").filter({ hasText: subject });
  for (const row of crossFolderRows)
    await listRow(row.subject).getByTestId("mail-check-1").click();
  await page.getByTestId("bulk-trash").click();
  const confirm = () =>
    page
      .getByRole("dialog")
      .getByRole("button", {
        name: t["webmail_next.move_to_trash"],
        exact: true,
      })
      .click();
  await confirm();
  await expect(listRow(crossFolderRows[0].subject)).toHaveCount(0);
  await expect(listRow(crossFolderRows[1].subject)).toHaveAttribute(
    "data-selected",
    "true",
  );
  await page
    .getByRole("status")
    .getByRole("button", { name: t["action.retry"] })
    .click();
  await confirm();
  await expect(listRow(crossFolderRows[1].subject)).toHaveCount(0);
  expect(operations).toEqual(["matching", "archive-first", "archive-retry"]);
});

test("a delayed cross-folder search cannot replace a newer folder search", async ({
  page,
}) => {
  await crossFolderFixture(page);
  let releaseOld!: () => void;
  const oldGate = new Promise<void>((resolve) => {
    releaseOld = resolve;
  });
  let oldRequested = false;
  let oldReleased = false;
  await page.route("**/api/v1/mailbox/**", async (route) => {
    const url = new URL(route.request().url());
    if (
      url.pathname.endsWith("/search") &&
      url.searchParams.get("q") === "delayed"
    ) {
      oldRequested = true;
      await oldGate;
      await route.fulfill({
        json: {
          messages: [
            { ...crossFolderRows[0], subject: "Obsolete browser search" },
          ],
          total: 1,
        },
      });
      oldReleased = true;
    } else if (
      url.pathname.endsWith("/messages") &&
      url.pathname.includes("b64.QXJjaGl2ZQ")
    ) {
      await route.fulfill({
        json: {
          messages: [
            {
              ...crossFolderRows[1],
              subject: url.searchParams.get("q")
                ? "Newest browser search"
                : "Current archive message",
            },
          ],
          uid_validity: 11,
          total: 1,
          limit: 50,
          offset: 0,
        },
      });
    } else return route.fallback();
  });
  await page.goto("/webmail/inbox");
  await expect(
    page.getByText("Viewport fixture", { exact: true }),
  ).toBeVisible();
  await searchEveryFolder(page, "delayed");
  await expect.poll(() => oldRequested).toBe(true);
  await page.getByRole("button", { name: "Archive", exact: true }).click();
  await expect(
    page.getByText("Current archive message", { exact: true }),
  ).toBeVisible();
  const input = page.getByTestId("webmail-search-input");
  await input.fill("latest");
  await page.getByTestId("btn-open-advanced-search").click();
  await page.getByTestId("search-select-folder").selectOption("b64.QXJjaGl2ZQ");
  await page.getByTestId("btn-submit-advanced-search").click();
  await input.press("Enter");
  await expect(
    page.getByText("Newest browser search", { exact: true }),
  ).toBeVisible();
  releaseOld();
  await expect.poll(() => oldReleased).toBe(true);
  await page.evaluate(
    () =>
      new Promise<void>((resolve) =>
        requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
      ),
  );
  await expect(input).toBeEnabled();
  await expect(input).toHaveValue("latest");
  await expect(
    page.getByText("Newest browser search", { exact: true }),
  ).toBeVisible();
  await expect(
    page.getByText("Obsolete browser search", { exact: true }),
  ).toHaveCount(0);
  await mkdir(evidenceDirectory, { recursive: true });
  await writeFile(
    resolve(evidenceDirectory, "search-lifecycle.json"),
    JSON.stringify(
      {
        oldRequested,
        oldReleased,
        latestQuery: await input.inputValue(),
        currentResult: await page
          .getByText("Newest browser search", { exact: true })
          .innerText(),
        obsoleteResultCount: await page
          .getByText("Obsolete browser search", { exact: true })
          .count(),
      },
      null,
      2,
    ),
  );
});

test("sender dates sort ahead of undated imported alerts and filtering stays in the selected mailbox", async ({
  page,
}) => {
  const t = await localFixture(page, "zh-CN");
  const inbox = "b64.SU5CT1g",
    spam = "b64.U3BhbQ",
    archive = "b64.QXJjaGl2ZQ";
  const folders = [
    { name: "INBOX", name_enc: inbox, delimiter: "/", flags: [] },
    { name: "Spam", name_enc: spam, delimiter: "/", flags: ["\\Junk"] },
    {
      name: "Archive",
      name_enc: archive,
      delimiter: "/",
      flags: ["\\Archive"],
    },
  ];
  const base = {
    from: [{ email: "monitor@example.test" }],
    flags: ["\\Seen"],
    size: 128,
  };
  const recent = {
    ...base,
    uid: 38500,
    subject: "Current service report",
    date: "2026-12-02T09:01:00Z",
    internal_date: "2026-12-02T09:02:00Z",
  };
  const historic = {
    ...base,
    uid: 38590,
    subject: "Historical service report",
    date: "2017-06-04T09:01:00Z",
    internal_date: "2026-12-03T07:00:00Z",
  };
  const alert = {
    ...base,
    uid: 38711,
    subject: "Imported storage alert",
    received_date: "2018-05-04T10:12:00Z",
    internal_date: "2026-12-03T08:15:00Z",
  };
  const junk = {
    ...alert,
    subject: "Spam decoy with the same UID",
    received_date: "2010-02-07T11:22:00Z",
  };
  const listRequests: Array<{
    folder: string;
    sort: string | null;
    order: string | null;
    query: string | null;
  }> = [];
  const detailRequests: string[] = [];
  const globalSearches: URLSearchParams[] = [];
  await page.route("**/api/v1/mailbox/**", async (route) => {
    const { pathname, searchParams } = new URL(route.request().url());
    if (pathname.endsWith("/folders"))
      return route.fulfill({ json: { folders } });
    if (pathname.endsWith("/search")) {
      globalSearches.push(searchParams);
      const messages =
        searchParams.get("q") === "is:undated"
          ? [{ ...alert, folder_enc: inbox, folder: "INBOX", uid_validity: 9 }]
          : [];
      return route.fulfill({ json: { messages, total: messages.length } });
    }
    const match = pathname.match(/\/folders\/([^/]+)\/messages(?:\/(\d+))?$/);
    if (!match) return route.fallback();
    const folder = match[1] === "INBOX" ? inbox : match[1];
    const validity = folder === inbox ? 9 : folder === spam ? 91 : 28;
    if (match[2]) {
      detailRequests.push(folder);
      const row = folder === inbox ? alert : junk;
      if (Number(match[2]) !== row.uid || folder === archive)
        return route.fulfill({ status: 404, json: {} });
      return route.fulfill({
        json: {
          ...row,
          uid_validity: validity,
          text: row.subject + " details",
          attachments: [],
        },
      });
    }
    const sort = searchParams.get("sort"),
      order = searchParams.get("order"),
      query = searchParams.get("q");
    listRequests.push({ folder, sort, order, query });
    let messages;
    if (query === "is:undated")
      messages = folder === inbox ? [alert] : folder === spam ? [junk] : [];
    else if (folder === inbox) {
      if (sort === "arrival")
        messages =
          order === "asc"
            ? [recent, historic, alert]
            : [alert, historic, recent];
      else
        messages =
          order === "asc"
            ? [historic, recent, alert]
            : [recent, historic, alert];
    } else messages = folder === spam ? [junk] : [historic];
    return route.fulfill({
      json: {
        messages,
        total: messages.length,
        uid_validity: validity,
        limit: 50,
        offset: 0,
      },
    });
  });
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto("/webmail/inbox");
  const list = page.getByTestId("webmail-message-list");
  const rows = list.locator('[data-testid^="mail-row-"]');
  const pane = page.getByTestId("webmail-reading-pane");
  const sort = page.getByTestId("sort-toggle-button");
  const filter = async (folder: string) => {
    await page.getByTestId("list-filter-button").click();
    await expect(page.getByTestId("search-select-folder")).toHaveValue(folder);
    await page.getByTestId("search-undated").check();
    await page.getByTestId("btn-submit-advanced-search").click();
    await expect(page.getByTestId("filter-chip-undated")).toHaveText(
      t["webmail_next.date_missing"],
    );
    await expect
      .poll(() =>
        listRequests.some(
          (request) =>
            request.folder === folder && request.query === "is:undated",
        ),
      )
      .toBe(true);
  };
  await expect(sort).toHaveValue("date:desc");
  await expect(rows).toContainText([
    recent.subject,
    historic.subject,
    alert.subject,
  ]);
  await expect(rows.last()).toContainText(t["webmail_next.date_missing"]);
  await expect(pane).toContainText(t["webmail_next.empty_reading_title"]);
  expect(listRequests).toContainEqual({
    folder: inbox,
    sort: "date",
    order: "desc",
    query: null,
  });
  await sort.selectOption("date:asc");
  await expect(rows).toContainText([
    historic.subject,
    recent.subject,
    alert.subject,
  ]);
  expect(listRequests).toContainEqual({
    folder: inbox,
    sort: "date",
    order: "asc",
    query: null,
  });
  await sort.selectOption("arrival:desc");
  await expect(rows).toContainText([
    alert.subject,
    historic.subject,
    recent.subject,
  ]);
  await expect(rows.first()).toContainText(t["webmail_next.date_missing"]);
  await sort.selectOption("date:desc");
  await filter(inbox);
  await expect(rows).toHaveCount(1);
  await expect(rows).toContainText([alert.subject]);
  expect(detailRequests).toEqual([]);
  await rows.getByText(alert.subject, { exact: true }).click();
  await expect(pane).toContainText(t["webmail_next.date_missing"]);
  await expect(pane.getByText(/^原始投递于 /)).toContainText("2018年5月4日");
  await expect(pane.getByText(/^入箱于 /)).toContainText("2026年12月3日");
  expect(detailRequests).toEqual([inbox]);
  await page.getByTestId("btn-clear-all-chips").click();
  await expect(page.getByTestId("filter-chip-undated")).toHaveCount(0);
  await expect(rows).toContainText([
    recent.subject,
    historic.subject,
    alert.subject,
  ]);
  await page.getByTestId("nav-folder-junk").click();
  await expect(pane).toContainText(t["webmail_next.empty_reading_title"]);
  await filter(spam);
  await expect(rows).toHaveCount(1);
  await rows.getByText(junk.subject, { exact: true }).click();
  await expect(pane.getByText(/^原始投递于 /)).toContainText("2010年2月7日");
  expect(detailRequests.at(-1)).toBe(spam);
  await page.getByTestId("nav-folder-archive").click();
  await expect(page.getByTestId("filter-chip-undated")).toHaveCount(0);
  await expect(rows).toContainText([historic.subject]);
  await filter(archive);
  await expect(rows).toHaveCount(0);
  await expect(page.getByTestId("empty-search")).toContainText(
    t["webmail_next.empty_search_title"],
  );
  await expect(pane).toContainText(t["webmail_next.empty_reading_title"]);
  await page.getByTestId("btn-clear-all-chips").click();
  await expect(rows).toContainText([historic.subject]);
  expect(globalSearches).toHaveLength(0);

  await page.getByTestId("list-filter-button").click();
  await page.getByTestId("search-select-folder").selectOption("");
  await page.getByTestId("search-undated").check();
  await page.getByTestId("btn-submit-advanced-search").click();
  await expect(rows).toHaveCount(1);
  await expect(rows).toContainText([alert.subject]);
  expect(globalSearches.at(-1)?.get("q")).toBe("is:undated");
  expect(globalSearches.at(-1)?.get("include_subfolders")).toBe("1");
  await page.getByTestId("btn-clear-all-chips").click();
  await expect(rows).toContainText([historic.subject]);
});
