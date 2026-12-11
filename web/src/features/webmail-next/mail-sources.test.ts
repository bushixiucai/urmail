import { describe, it, expect, vi } from "vitest";
import * as mailboxApi from "@/features/webmail/mailbox-api";
import {
  getAccountColorClass,
  mergeMailFeeds,
  parseSourceFolder,
  sendSourceMail,
  sourceFolderKey,
  type Feed,
  type SourceAccount,
  type SourceMessage,
} from "./mail-sources";

describe("source mailbox pagination", () => {
  it("retains the independent continuations and rows tied at a page boundary", async () => {
    const account = {
      source: { plugin_id: "sample", id: "provider", name: "Sample" },
      id: "one",
      email: "one@example.test",
    };
    const initial: Feed[] = [
      { account: null, folder: "INBOX", buffer: [] },
      { account, folder: "INBOX", buffer: [] },
    ];
    const calls: string[] = [];
    const load = async (feed: Feed) => {
      const local = !feed.account;
      calls.push(JSON.stringify([local, feed.cursor]));
      const ids = local
        ? feed.cursor
          ? ["L3"]
          : ["L1", "L2"]
        : feed.cursor
          ? ["R3"]
          : ["R1", "R2"];
      const messages: SourceMessage[] = ids.map((id) => ({
        folder: "INBOX",
        account: feed.account,
        id,
        subject: id,
        date: "2025-03-01T00:00:00Z",
        read: false,
        starred: false,
        from: [],
      }));
      return {
        messages,
        cursor: feed.cursor ? undefined : local ? 88 : "upstream-token",
      };
    };
    const one = await mergeMailFeeds(initial, "", undefined, 2, load);
    const two = await mergeMailFeeds(one.next!, "", undefined, 2, load);
    const three = await mergeMailFeeds(two.next!, "", undefined, 2, load);
    expect(
      [...one.messages, ...two.messages, ...three.messages].map(
        (item) => item.id,
      ),
    ).toEqual(["L1", "L2", "L3", "R1", "R2", "R3"]);
    expect(three.next).toBeUndefined();
    expect(calls).toHaveLength(4);
    expect(calls).toContain(JSON.stringify([true, 88]));
    expect(calls).toContain(JSON.stringify([false, "upstream-token"]));
    expect(
      initial.every(
        (feed) => feed.buffer.length === 0 && feed.cursor === undefined,
      ),
    ).toBe(true);
  });

  it("parses single-account source folder keys and rejects legacy unified keys", () => {
    const account: SourceAccount = {
      source: { plugin_id: "sample", id: "mail", name: "Sample" },
      id: "acc-1",
      email: "ext@example.test",
    };
    const key = sourceFolderKey(account, "Sent Items");
    expect(parseSourceFolder(key, [account])).toEqual({
      account,
      folder: "Sent Items",
    });
    expect(parseSourceFolder("source:inbox", [account])).toBeNull();
    expect(parseSourceFolder("INBOX", [account])).toBeNull();
  });

  it("assigns deterministic distinct semantic color classes per account", () => {
    const accounts: SourceAccount[] = [1, 2, 3, 4].map((n) => ({
      source: { plugin_id: "sample", id: "mail", name: "Sample" },
      id: `acc-${n}`,
      email: `acc${n}@example.test`,
    }));
    const primary = getAccountColorClass(null, accounts);
    const externals = accounts.map((a) => getAccountColorClass(a, accounts));
    expect(primary).toBe("um-label-dot-3");
    expect(new Set([primary, ...externals]).size).toBe(1 + accounts.length);
    // Deterministic across repeated calls.
    expect(accounts.map((a) => getAccountColorClass(a, accounts))).toEqual(
      externals,
    );
  });

  it("preserves full source.mail@1 metadata in fetchPage and sends via sendSourceMail", async () => {
    const account: SourceAccount = {
      source: { plugin_id: "sample", id: "mail", name: "Sample" },
      id: "acc-meta",
      email: "ext@example.test",
    };
    const spy = vi.spyOn(mailboxApi, "mailboxRequest").mockResolvedValueOnce({
      messages: [
        {
          provider_native_id: "msg-1",
          subject: "Hello",
          from: [{ name: "Alice", email: "alice@example.test" }],
          to: "ext@example.test",
          internal_date: "2026-12-10T09:00:00Z",
          read: false,
          starred: true,
          snippet: "Quick preview line",
          has_attachments: true,
          thread_id: "thr-1",
          size_bytes: 2048,
          flags: ["\\Flagged"],
        },
      ],
    });
    const result = await mergeMailFeeds(
      [{ account, folder: "INBOX", buffer: [] }],
      "",
    );
    expect(result.messages[0]).toMatchObject({
      id: "msg-1",
      snippet: "Quick preview line",
      has_attachments: true,
      to: "ext@example.test",
      thread_id: "thr-1",
      size_bytes: 2048,
      flags: ["\\Flagged"],
    });

    spy.mockResolvedValueOnce({ sent: true });
    await sendSourceMail(account, {
      to: ["bob@example.test"],
      subject: "Hi Bob",
      text_body: "Body text",
      html_body: "<p>Body text</p>",
    });
    expect(spy).toHaveBeenLastCalledWith(
      "/api/v1/mailbox/sources/mail/sample/mail/send",
      expect.objectContaining({
        method: "POST",
        body: expect.objectContaining({
          account_id: "acc-meta",
          from: "ext@example.test",
          to: ["bob@example.test"],
          subject: "Hi Bob",
          text_body: "Body text",
          html_body: "<p>Body text</p>",
        }),
      }),
    );
    spy.mockRestore();
  });
});
