import { describe, it, expect } from "vitest";
import { mergeMailFeeds, type Feed, type SourceMessage } from "./mail-sources";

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
});
