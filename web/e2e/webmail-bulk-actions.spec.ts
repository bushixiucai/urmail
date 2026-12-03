import { expect, test, type Page } from "@playwright/test";
import { readFile } from "node:fs/promises";
import { resolve } from "node:path";

test.skip(
  process.env.URMAIL_E2E_NATIVE_FIXTURE !== "1",
  "Requires the isolated local Vite fixture",
);

async function setupBulkFixture(page: Page) {
  const catalogue = JSON.parse(
    await readFile(
      resolve(process.cwd(), "../internal/i18n/locales/zh-CN.json"),
      "utf8",
    ),
  ) as Record<string, string>;
  const moves: Array<{ to?: string; uids?: number[] }> = [];
  let remaining = [21, 22, 23];
  let selection: Array<{
    folder_enc: string;
    uid_validity: number;
    uid: number;
  }> = [];
  const details: number[] = [];

  await page.addInitScript(() => {
    sessionStorage.setItem("urmail.mailbox-token", "fixture-token");
    sessionStorage.setItem("urmail.mailbox-address", "reader@example.test");
    localStorage.setItem("urmail.webmail_version", "next");
    localStorage.setItem("urmail.locale", "zh-CN");
  });

  await page.route("**/*", async (route) => {
    const url = new URL(route.request().url());
    const path = url.pathname;
    if (!path.startsWith("/api/")) return route.continue();
    let payload: unknown = {};
    if (path.startsWith("/api/v1/i18n/")) payload = catalogue;
    else if (path.endsWith("/branding"))
      payload = { brand: { name: "urMail Next", theme: {} } };
    else if (path.endsWith("/mailbox/status")) payload = { native: true };
    else if (path.endsWith("/mailbox/settings"))
      payload = {
        display_name: "Reader",
        preferences: {},
        version: 1,
        updated_at: "2026-11-06T12:00:00Z",
        address: "reader@example.test",
      };
    else if (path.endsWith("/mailbox/rules"))
      payload = { version: "v1", state: "active", rules: { rules: [] } };
    else if (path.endsWith("/mailbox/quota")) {
      await route.fulfill({ status: 404, body: "{}" });
      return;
    } else if (
      path.endsWith("/mailbox/folders") &&
      route.request().method() === "POST"
    ) {
      const body = JSON.parse(route.request().postData() || "{}") as {
        name?: string;
      };
      payload = {
        folder: {
          name: body.name,
          name_enc: body.name,
          delimiter: "/",
          flags: body.name === "Archive" ? ["\\Archive"] : [],
        },
      };
    } else if (path.endsWith("/mailbox/folders"))
      payload = {
        folders: [
          {
            name: "Archive",
            name_enc: "Archive",
            flags: ["\\Archive"],
            delimiter: "/",
          },
          {
            name: "INBOX",
            name_enc: "INBOX",
            delimiter: "/",
            flags: ["\\Inbox"],
          },
        ],
      };
    else if (path.endsWith("/mailbox/selections")) {
      selection = route.request().postDataJSON().refs;
      expect(
        selection.every(
          (ref) => ref.uid_validity === 9 && ref.folder_enc === "INBOX",
        ),
      ).toBeTruthy();
      payload = {
        token: "bulk-preview",
        count: selection.length,
        trash_count: 0,
        contains_probe: false,
      };
    } else if (path.endsWith("/selections/bulk-preview/apply")) {
      const { action, to } = route.request().postDataJSON();
      expect(action).toBe("move");
      const uids = selection.map((ref) => ref.uid);
      moves.push({ uids, to });
      remaining = remaining.filter((uid) => !uids.includes(uid));
      payload = {
        token: "done",
        applied: uids.length,
        failed: 0,
        uncertain: 0,
        remaining: 0,
        destination_enc: "Archive",
        destination_uid_validity: 12,
        results: selection.map((ref, i) => ({
          ...ref,
          status: "success",
          destination_uid: 70 + i,
        })),
      };
    } else if (path.endsWith("/messages"))
      payload = {
        uid_validity: 9,
        total: remaining.length,
        limit: 50,
        offset: 0,
        messages: remaining.map((uid) => ({
          uid,
          subject: `Loaded ${uid}`,
          from: [{ name: "Ann", email: "ann@example.test" }],
          date: "2026-11-06T10:00:00Z",
          flags: ["\\Seen"],
          size: 80,
        })),
      };
    else if (path.includes("/messages/")) {
      const uid = Number(path.split("/").at(-1));
      details.push(uid);
      payload = {
        uid,
        uid_validity: 9,
        subject: `Loaded ${uid}`,
        from: [{ name: "Ann", email: "ann@example.test" }],
        to: [{ email: "reader@example.test" }],
        date: "2026-11-06T10:00:00Z",
        flags: ["\\Seen"],
        size: 80,
        html: "<p>Stay</p>",
        attachments: [],
      };
    }
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify(payload),
    });
  });
  return { moves, details };
}

test("checkbox selection archives loaded rows without changing the open message", async ({
  page,
}) => {
  const fixture = await setupBulkFixture(page);
  await page.goto("/webmail/inbox");
  await expect(page.getByTestId("mail-row-21")).toBeVisible();
  expect(fixture.details).toEqual([]);
  await page.getByTestId("mail-row-23").click();
  await expect(page.getByRole("heading", { name: "Loaded 23" })).toBeVisible();
  await page.getByTestId("mail-check-21").click();
  await page.getByTestId("mail-check-22").click();
  await expect(page.getByTestId("bulk-selected-label")).toContainText("2 封");
  await page.getByTestId("bulk-archive").click();
  await expect(page.getByRole("dialog")).toContainText("2 封");
  expect(fixture.moves).toEqual([]);
  await page
    .getByRole("dialog")
    .getByRole("button", { name: "归档", exact: true })
    .click();
  await expect
    .poll(() => fixture.moves)
    .toEqual([{ to: "Archive", uids: [21, 22] }]);
  await expect(page.getByTestId("mail-row-21")).toHaveCount(0);
  await expect(page.getByTestId("mail-row-22")).toHaveCount(0);
  await expect(page.getByTestId("mail-row-23")).toHaveAttribute(
    "data-active",
    "true",
  );
  await expect(
    page.getByRole("button", { name: "撤销", exact: true }),
  ).toBeVisible();
});
