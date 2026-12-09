import { createElement, type ReactNode } from "react";
import { act, renderHook } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import {
  HookRegistry,
  HookRegistryProvider,
  useFilteredValue,
  useHookRegistry,
} from "./index";

describe("HookRegistry", () => {
  it("executes filters in deterministic (priority ASC, namespace ASC, insertionSeq ASC) order", () => {
    const registry = new HookRegistry();
    const order: string[] = [];

    registry.addFilter(
      "mail.subject",
      "plugin:z",
      (v: string) => {
        order.push("p10-z-1");
        return `${v}|z1`;
      },
      10,
    );
    registry.addFilter(
      "mail.subject",
      "plugin:a",
      (v: string) => {
        order.push("p10-a");
        return `${v}|a`;
      },
      10,
    );
    registry.addFilter(
      "mail.subject",
      "plugin:z",
      (v: string) => {
        order.push("p10-z-2");
        return `${v}|z2`;
      },
      10,
    );
    registry.addFilter(
      "mail.subject",
      "plugin:early",
      (v: string) => {
        order.push("p5-early");
        return `${v}|early`;
      },
      5,
    );

    const result = registry.applyFilters("mail.subject", "base");
    expect(order).toEqual(["p5-early", "p10-a", "p10-z-1", "p10-z-2"]);
    expect(result).toBe("base|early|a|z1|z2");
  });

  it("isolates throwing filters, logs warning with namespace, and preserves last valid value", () => {
    const registry = new HookRegistry();
    const warnSpy = vi.spyOn(console, "warn").mockImplementation(() => {});

    registry.addFilter("nav.items", "plugin:ok1", (items: string[]) => [
      ...items,
      "ok1",
    ]);
    registry.addFilter("nav.items", "plugin:broken", () => {
      throw new Error("boom");
    });
    registry.addFilter("nav.items", "plugin:ok2", (items: string[]) => [
      ...items,
      "ok2",
    ]);

    const result = registry.applyFilters("nav.items", ["core"]);
    expect(result).toEqual(["core", "ok1", "ok2"]);
    expect(warnSpy).toHaveBeenCalledTimes(1);
    expect(String(warnSpy.mock.calls[0]?.[0])).toContain("plugin:broken");
    warnSpy.mockRestore();
  });

  it("supports async filters and async actions with fault isolation", async () => {
    const registry = new HookRegistry();
    const warnSpy = vi.spyOn(console, "warn").mockImplementation(() => {});
    const events: string[] = [];

    registry.addFilterAsync(
      "async.pipe",
      "plugin:first",
      async (v: number) => v + 1,
      5,
    );
    registry.addFilterAsync(
      "async.pipe",
      "plugin:err",
      async () => {
        throw new Error("async fail");
      },
      10,
    );
    registry.addFilterAsync(
      "async.pipe",
      "plugin:last",
      async (v: number) => v * 10,
      20,
    );

    const filtered = await registry.applyFiltersAsync("async.pipe", 2);
    expect(filtered).toBe(30);

    registry.addActionAsync(
      "mail.sent",
      "plugin:b",
      async (id) => {
        events.push(`b:${String(id)}`);
      },
      20,
    );
    registry.addActionAsync(
      "mail.sent",
      "plugin:a",
      async (id) => {
        events.push(`a:${String(id)}`);
      },
      10,
    );
    registry.addActionAsync(
      "mail.sent",
      "plugin:bad",
      async () => {
        throw new Error("action fail");
      },
      15,
    );

    await registry.doActionAsync("mail.sent", "msg-1");
    expect(events).toEqual(["a:msg-1", "b:msg-1"]);
    expect(warnSpy).toHaveBeenCalledTimes(2);
    warnSpy.mockRestore();
  });

  it("supports removeFilter, removeAction, and removeAllByNamespace", () => {
    const registry = new HookRegistry();
    const calls: string[] = [];

    registry.addFilter("f1", "plugin:alpha", (v: string) => `${v}:alpha`);
    registry.addFilter("f1", "plugin:beta", (v: string) => `${v}:beta`);
    registry.addFilter("f2", "plugin:alpha", (v: string) => `${v}:alpha`);
    registry.addAction("a1", "plugin:alpha", () => calls.push("alpha"));
    registry.addAction("a1", "plugin:beta", () => calls.push("beta"));

    expect(registry.removeFilter("f1", "plugin:beta")).toBe(1);
    expect(registry.applyFilters("f1", "x")).toBe("x:alpha");

    expect(registry.removeAction("a1", "plugin:beta")).toBe(1);
    registry.doAction("a1");
    expect(calls).toEqual(["alpha"]);

    const removed = registry.removeAllByNamespace("plugin:alpha");
    expect(removed).toBe(3);
    expect(registry.applyFilters("f1", "x")).toBe("x");
    expect(registry.applyFilters("f2", "x")).toBe("x");
    calls.length = 0;
    registry.doAction("a1");
    expect(calls).toEqual([]);
  });

  it("re-renders React components using useFilteredValue and useHookRegistry when registrations change", () => {
    const registry = new HookRegistry();
    const wrapper = ({ children }: { children: ReactNode }) =>
      createElement(HookRegistryProvider, { registry, children });

    const { result } = renderHook(
      () => ({
        registry: useHookRegistry(),
        label: useFilteredValue("greeting", "hello"),
      }),
      { wrapper },
    );

    expect(result.current.label).toBe("hello");

    act(() => {
      result.current.registry.addFilter(
        "greeting",
        "plugin:polite",
        (v: string) => `${v}, world`,
      );
    });

    expect(result.current.label).toBe("hello, world");

    act(() => {
      result.current.registry.removeAllByNamespace("plugin:polite");
    });

    expect(result.current.label).toBe("hello");
  });
});
