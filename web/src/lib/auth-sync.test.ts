import { describe, expect, it, vi } from "vitest";
import { publishAuthSync, subscribeAuthSync } from "./auth-sync";

describe("auth-sync", () => {
  it("delivers cross-tab storage events and ignores self-echo", () => {
    const received: string[] = [];
    const unsub = subscribeAuthSync((type) => received.push(type));

    // Self-published events must not echo back to the same tab.
    publishAuthSync("admin:login");
    expect(received).toEqual([]);

    // Simulated event from another tab via storage event must be delivered and deduplicated.
    const msg = JSON.stringify({
      type: "admin:logout",
      tabId: "other-tab",
      ts: 12345,
      seq: 1,
    });
    window.dispatchEvent(
      new StorageEvent("storage", {
        key: "urmail.auth-sync-event",
        newValue: msg,
      }),
    );
    window.dispatchEvent(
      new StorageEvent("storage", {
        key: "urmail.auth-sync-event",
        newValue: msg,
      }),
    );

    expect(received).toEqual(["admin:logout"]);
    unsub();

    // Unsubscribed listener receives nothing further.
    const spy = vi.fn();
    const unsub2 = subscribeAuthSync(spy);
    unsub2();
    window.dispatchEvent(
      new StorageEvent("storage", {
        key: "urmail.auth-sync-event",
        newValue: JSON.stringify({
          type: "mailbox:login",
          tabId: "other-tab-2",
          ts: 999,
          seq: 2,
        }),
      }),
    );
    expect(spy).not.toHaveBeenCalled();
  });
});
