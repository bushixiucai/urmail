import { createElement, type ReactNode } from "react";
import { act, renderHook } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import {
  HookRegistry,
  HookRegistryProvider,
  hasShape,
  isArray,
  isArrayOf,
  isNullable,
  isPlainObject,
  isString,
  useFilteredValue,
  useFilteredValueChecked,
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

  it("re-renders React components using useFilteredValue and useHookRegistry when registrations change", async () => {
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

    await act(async () => {
      result.current.registry.addFilter(
        "greeting",
        "plugin:polite",
        (v: string) => `${v}, world`,
      );
    });

    expect(result.current.label).toBe("hello, world");

    await act(async () => {
      result.current.registry.removeAllByNamespace("plugin:polite");
    });

    expect(result.current.label).toBe("hello");
  });
  it("coalesces subscriber notifications of one tick into a single microtask while the version stays current", async () => {
    const registry = new HookRegistry();
    const listener = vi.fn();
    registry.subscribe(listener);

    registry.addFilter("batch", "plugin:a", (v: number) => v + 1);
    registry.addFilter("batch", "plugin:b", (v: number) => v + 1);
    registry.addFilter("batch", "plugin:c", (v: number) => v);
    // The snapshot version is bumped synchronously...
    expect(registry.getVersion()).toBe(3);
    // ...but listeners are notified once, asynchronously.
    expect(listener).not.toHaveBeenCalled();
    await Promise.resolve();
    expect(listener).toHaveBeenCalledTimes(1);
  });

  it("limits re-entrant hook recursion instead of overflowing the stack", () => {
    const registry = new HookRegistry();
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    let calls = 0;
    registry.addFilter("loop", "plugin:loop", (v: number) => {
      calls += 1;
      return registry.applyFilters("loop", v + 1);
    });
    expect(() => registry.applyFilters("loop", 0)).not.toThrow();
    expect(calls).toBeGreaterThan(1);
    expect(calls).toBeLessThanOrEqual(25);
    expect(warn).toHaveBeenCalled();

    // The depth counter is restored: the registry keeps working afterwards.
    registry.removeAllByNamespace("plugin:loop");
    registry.addFilter("ok", "plugin:ok", (v: string) => `${v}!`);
    expect(registry.applyFilters("ok", "x")).toBe("x!");
    warn.mockRestore();
  });

  it("bounds a subscriber that re-registers hooks on every notification", async () => {
    const registry = new HookRegistry();
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    let notifications = 0;
    const unsubscribe = registry.subscribe(() => {
      notifications += 1;
      registry.addFilter("storm", "plugin:storm", (v: number) => v);
    });
    registry.addFilter("storm", "plugin:storm", (v: number) => v);

    // Without the storm guard this would starve the event loop forever.
    await new Promise((resolve) => setTimeout(resolve, 0));
    unsubscribe();
    expect(notifications).toBeLessThanOrEqual(110);
    expect(warn).toHaveBeenCalledWith(
      expect.stringContaining("registration storm"),
    );
    warn.mockRestore();
  });
});

describe("applyFiltersChecked", () => {
  const isStringArray = (v: unknown): v is string[] =>
    Array.isArray(v) && v.every((x) => typeof x === "string");

  it("returns the filtered value when it passes validation", () => {
    const registry = new HookRegistry();
    registry.addFilter("list", "plugin:a", (v: string[]) => [...v, "b"]);
    expect(registry.applyFiltersChecked("list", ["a"], isStringArray)).toEqual([
      "a",
      "b",
    ]);
  });

  it("falls back to the initial value and warns when a filter returns the wrong type", () => {
    const registry = new HookRegistry();
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    const initial = ["a"];
    registry.addFilter("list", "plugin:bad", () => null as unknown as string[]);
    expect(registry.applyFiltersChecked("list", initial, isStringArray)).toBe(
      initial,
    );
    expect(warn).toHaveBeenCalledWith(
      expect.stringContaining('filter "list" returned an invalid value'),
    );
    warn.mockRestore();
  });

  it("rejects wrong element types and treats a throwing validator as invalid", () => {
    const registry = new HookRegistry();
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    registry.addFilter("list", "plugin:bad", () => [1, 2] as unknown as string[]);
    expect(registry.applyFiltersChecked("list", ["x"], isStringArray)).toEqual([
      "x",
    ]);
    expect(
      registry.applyFiltersChecked("list", ["x"], ((): never => {
        throw new Error("boom");
      }) as unknown as (v: unknown) => v is string[]),
    ).toEqual(["x"]);
    warn.mockRestore();
  });

  it("passes extra args through and covers the async variant", async () => {
    const registry = new HookRegistry();
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    const seen: unknown[] = [];
    registry.addFilterAsync("fetch", "plugin:a", async (_v, ctx) => {
      seen.push(ctx);
      return { messages: [] } as unknown as null;
    });
    const isNullableList = (v: unknown): v is { messages: unknown[] } | null =>
      v === null || Array.isArray((v as { messages?: unknown }).messages);
    await expect(
      registry.applyFiltersAsyncChecked("fetch", null, isNullableList, {
        folder: "INBOX",
      }),
    ).resolves.toEqual({ messages: [] });
    expect(seen).toEqual([{ folder: "INBOX" }]);

    registry.addFilterAsync(
      "fetch",
      "plugin:b",
      async () => "nope" as unknown as null,
      30,
    );
    await expect(
      registry.applyFiltersAsyncChecked("fetch", null, isNullableList),
    ).resolves.toBeNull();
    warn.mockRestore();
  });

  it("useFilteredValueChecked recomputes on registration and validates", async () => {
    const registry = new HookRegistry();
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    const wrapper = ({ children }: { children: ReactNode }) =>
      createElement(HookRegistryProvider, { registry, children });
    const { result } = renderHook(
      () => useFilteredValueChecked("title", "base", isString),
      { wrapper },
    );
    expect(result.current).toBe("base");
    await act(async () => {
      registry.addFilter("title", "plugin:bad", () => 42 as unknown as string);
    });
    expect(result.current).toBe("base");
    await act(async () => {
      registry.removeAllByNamespace("plugin:bad");
      registry.addFilter("title", "plugin:ok", (v: string) => `${v}!`);
    });
    expect(result.current).toBe("base!");
    warn.mockRestore();
  });
});

describe("filter validators", () => {
  it("validate shapes", () => {
    expect(isString("a")).toBe(true);
    expect(isString(1)).toBe(false);
    expect(isArray([])).toBe(true);
    expect(isArray({})).toBe(false);
    expect(isPlainObject({})).toBe(true);
    expect(isPlainObject(null)).toBe(false);
    expect(isPlainObject([])).toBe(false);
    expect(isArrayOf<number>((x) => typeof x === "number")([1, "2"])).toBe(
      false,
    );
    expect(isNullable<string>(isString)(null)).toBe(true);
    expect(isNullable<string>(isString)(3)).toBe(false);
    const shape = hasShape<{ id: string }>({ id: isString });
    expect(shape({ id: "x" })).toBe(true);
    expect(shape({ id: 1 })).toBe(false);
    expect(shape(null)).toBe(false);
  });
});
