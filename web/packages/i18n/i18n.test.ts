import { createElement, type ReactNode } from "react";
import { act, renderHook, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { HookRegistry, HookRegistryProvider } from "@urmail/hooks";
import {
  clearTextdomainCache,
  loadTextdomain,
  resolveTextdomainUrl,
  useExtensionTranslation,
} from "./index";

describe("@urmail/i18n textdomain loader", () => {
  afterEach(() => {
    clearTextdomainCache();
    vi.restoreAllMocks();
  });

  it("resolves URLs for core, plugin:<id>, and theme:<id> textdomains", () => {
    expect(resolveTextdomainUrl("core", "zh-CN")).toBe(
      "/api/v1/i18n/core/zh-CN",
    );
    expect(resolveTextdomainUrl("plugin:urmail-ai", "en")).toBe(
      "/api/v1/i18n/plugins/urmail-ai/en",
    );
    expect(resolveTextdomainUrl("theme:nord-dark", "zh-CN")).toBe(
      "/api/v1/i18n/themes/nord-dark/zh-CN",
    );
    expect(() => resolveTextdomainUrl("invalid", "en")).toThrow();
  });

  it("deduplicates concurrent loads and supports ETag 304 revalidation", async () => {
    let resolveFetch!: (value: Response) => void;
    const pendingResponse = new Promise<Response>((resolve) => {
      resolveFetch = resolve;
    });

    const fetcher = vi.fn().mockReturnValueOnce(pendingResponse);

    const p1 = loadTextdomain("plugin:demo", "en", { fetcher });
    const p2 = loadTextdomain("plugin:demo", "en", { fetcher });
    expect(fetcher).toHaveBeenCalledTimes(1);

    resolveFetch(
      new Response(JSON.stringify({ hello: "Hello {name}" }), {
        status: 200,
        headers: { ETag: '"v1"' },
      }),
    );

    const [r1, r2] = await Promise.all([p1, p2]);
    expect(r1).toEqual({ hello: "Hello {{name}}" });
    expect(r2).toEqual({ hello: "Hello {{name}}" });

    // Cached hit does not call fetcher again
    const cached = await loadTextdomain("plugin:demo", "en", { fetcher });
    expect(cached).toEqual({ hello: "Hello {{name}}" });
    expect(fetcher).toHaveBeenCalledTimes(1);

    // Revalidate sends If-None-Match and preserves cache on 304
    fetcher.mockResolvedValueOnce(
      new Response(null, {
        status: 304,
      }),
    );
    const revalidated = await loadTextdomain("plugin:demo", "en", {
      fetcher,
      revalidate: true,
    });
    expect(fetcher).toHaveBeenCalledTimes(2);
    const secondCallInit = fetcher.mock.calls[1]?.[1] as RequestInit;
    expect(
      (secondCallInit.headers as Record<string, string>)["If-None-Match"],
    ).toBe('"v1"');
    expect(revalidated).toEqual({ hello: "Hello {{name}}" });
  });

  it("isolates textdomains and applies i18n.translate filter in useExtensionTranslation", async () => {
    const fetchMock = vi
      .spyOn(globalThis, "fetch")
      .mockImplementation(async (input) => {
        const url = String(input);
        if (url.includes("/plugins/alpha/")) {
          return new Response(JSON.stringify({ title: "Alpha {user}" }), {
            status: 200,
          });
        }
        if (url.includes("/plugins/beta/")) {
          return new Response(JSON.stringify({ title: "Beta" }), {
            status: 200,
          });
        }
        return new Response("{}", { status: 404 });
      });

    const registry = new HookRegistry();
    const wrapper = ({ children }: { children: ReactNode }) =>
      createElement(HookRegistryProvider, { registry, children });

    const { result: alpha } = renderHook(
      () => useExtensionTranslation("plugin:alpha", "en"),
      { wrapper },
    );
    const { result: beta } = renderHook(
      () => useExtensionTranslation("plugin:beta", "en"),
      { wrapper },
    );

    await waitFor(() => {
      expect(alpha.current.ready).toBe(true);
      expect(beta.current.ready).toBe(true);
    });

    expect(alpha.current.t("title", { user: "Alice" })).toBe("Alpha Alice");
    expect(beta.current.t("title")).toBe("Beta");

    act(() => {
      registry.addFilter(
        "i18n.translate",
        "theme:custom",
        (
          translated: string,
          key: unknown,
          _params: unknown,
          domain: unknown,
        ) => {
          if (domain === "plugin:alpha" && key === "title") {
            return `[Custom] ${translated}`;
          }
          return translated;
        },
      );
    });

    expect(alpha.current.t("title", { user: "Alice" })).toBe(
      "[Custom] Alpha Alice",
    );
    expect(beta.current.t("title")).toBe("Beta");
    expect(fetchMock).toHaveBeenCalledTimes(2);
  });
});
