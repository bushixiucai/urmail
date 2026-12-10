import { describe, expect, it } from "vitest";
import { HookRegistry } from "@urmail/hooks";
import {
  isCustomizerSectionList,
  isDraftObject,
  isFilteredString,
  isFolderTree,
  isListResponseOrNull,
  isMessageDetailOrNull,
  isNodeList,
  isQueryObject,
  isSourceList,
} from "./hook-validators";

describe("host filter validators", () => {
  it("source lists need string ids and names", () => {
    const v = isSourceList<{ id: string; name: string }>();
    expect(v([{ id: "a", name: "A" }])).toBe(true);
    expect(v([])).toBe(true);
    expect(v(null)).toBe(false);
    expect(v({ id: "a" })).toBe(false);
    expect(v([{ id: "", name: "A" }])).toBe(false);
    expect(v([{ id: "a" }])).toBe(false);
    expect(v([null])).toBe(false);
  });

  it("folder trees need name and name_enc", () => {
    const v = isFolderTree<{ name: string; name_enc: string }>();
    expect(v([{ name: "Inbox", name_enc: "INBOX" }])).toBe(true);
    expect(v([{ name: "Inbox" }])).toBe(false);
    expect(v("INBOX")).toBe(false);
  });

  it("strings, node lists, query and draft objects", () => {
    expect(isFilteredString("x")).toBe(true);
    expect(isFilteredString(undefined)).toBe(false);
    expect(isNodeList([1, "a", null])).toBe(true);
    expect(isNodeList(undefined)).toBe(false);
    expect(isQueryObject<{ q: string }>()({ q: "" })).toBe(true);
    expect(isQueryObject<{ q: string }>()([])).toBe(false);
    expect(isDraftObject<{ to: string[] }>()({ to: [] })).toBe(true);
    expect(isDraftObject<{ to: string[] }>()(null)).toBe(false);
    expect(isDraftObject<{ to: string[] }>()({ to: "a@b" })).toBe(false);
  });

  it("plugin answers accept null or a well-formed value", () => {
    const list = isListResponseOrNull<{ messages: unknown[] }>();
    expect(list(null)).toBe(true);
    expect(list({ messages: [] })).toBe(true);
    expect(list({ messages: "x" })).toBe(false);
    expect(list("x")).toBe(false);
    const detail = isMessageDetailOrNull<{ uid: number }>();
    expect(detail(null)).toBe(true);
    expect(detail({ uid: 1, attachments: [] })).toBe(true);
    expect(detail({ uid: "1" })).toBe(false);
    expect(detail({ uid: 1, attachments: {} })).toBe(false);
  });

  it("customizer sections need id/title and a function render", () => {
    const v = isCustomizerSectionList<{ id: string; title: string }>();
    expect(v([{ id: "a", title: "A", render: () => null }])).toBe(true);
    expect(v([{ id: "a", title: "A", render: "x" }])).toBe(false);
    expect(v([{ title: "A" }])).toBe(false);
  });

  it("integrates with the registry: a bad contacts.sources filter is ignored", () => {
    const registry = new HookRegistry();
    const warn = console.warn;
    console.warn = () => {};
    try {
      const base = [{ id: "org", name: "Org" }];
      registry.addFilter("contacts.sources", "plugin:bad", () => null);
      expect(
        registry.applyFiltersChecked(
          "contacts.sources",
          base,
          isSourceList<{ id: string; name: string }>(),
          {},
        ),
      ).toBe(base);
    } finally {
      console.warn = warn;
    }
  });
});
