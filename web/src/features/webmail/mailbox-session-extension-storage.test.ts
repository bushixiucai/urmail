import { afterEach, describe, expect, it } from "vitest";
import {
  clearMailboxSession,
  isExtensionScopedStorageKey,
} from "./mailbox-session";

afterEach(() => {
  window.localStorage.clear();
});

describe("extension-scoped storage purge", () => {
  it("recognises the generic extension namespaces", () => {
    expect(isExtensionScopedStorageKey("urmail.ext.sample.todo")).toBe(true);
    expect(isExtensionScopedStorageKey("plugin:sample:todo")).toBe(true);
    expect(isExtensionScopedStorageKey("urmail_ai_todo_1")).toBe(false);
    expect(isExtensionScopedStorageKey("urmail.workspace.sidebar_mode")).toBe(
      false,
    );
  });

  it("purges urmail.ext.* and plugin:* keys on sign-out but keeps unrelated keys", () => {
    window.localStorage.setItem("urmail.ext.sample.todo_1", "1");
    window.localStorage.setItem("plugin:sample:state", "1");
    window.localStorage.setItem("urmail.workspace.sidebar_mode", "rail");
    clearMailboxSession({ silent: true });
    expect(window.localStorage.getItem("urmail.ext.sample.todo_1")).toBeNull();
    expect(window.localStorage.getItem("plugin:sample:state")).toBeNull();
    expect(window.localStorage.getItem("urmail.workspace.sidebar_mode")).toBe(
      "rail",
    );
  });
});
