import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { defaultHookRegistry } from "@urmail/hooks";
import {
  defaultRegionRegistry,
  hasLoadedWorkspaceExtensions,
  leaveWorkspace,
  loadWorkspaceExtensions,
  unloadAllWorkspaceExtensions,
  type LoadedExtensionModule,
} from "./index";
import { resetWorkspaceExtensionStateForTests } from "./esm-loader";

const plugin = (id: string) => ({
  id,
  kind: "plugin" as const,
  entryUrl: `/ext/${id}.js`,
});

function manifestResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), { status });
}

describe("loadWorkspaceExtensions isolation", () => {
  beforeEach(() => {
    vi.spyOn(console, "warn").mockImplementation(() => {});
  });
  afterEach(() => {
    unloadAllWorkspaceExtensions();
    resetWorkspaceExtensionStateForTests();
    vi.unstubAllGlobals();
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it("does not let a hanging or failing extension block the others", async () => {
    const result = await loadWorkspaceExtensions({
      pathname: "/workspace",
      importTimeoutMs: 30,
      activateTimeoutMs: 30,
      extensions: [plugin("hang"), plugin("boom"), plugin("ok")],
      importer: async (url) => {
        if (url.endsWith("hang.js")) {
          return new Promise<LoadedExtensionModule>(() => {});
        }
        if (url.endsWith("boom.js")) {
          throw new Error("import failed");
        }
        return {
          activate(ctx) {
            ctx.hooks.addFilter("loader.ok", (v: string) => `${v}+ok`);
          },
        };
      },
    });

    expect(result.loaded).toEqual(["plugin:ok"]);
    expect(result.failed.map((f) => f.id).sort()).toEqual([
      "plugin:boom",
      "plugin:hang",
    ]);
    expect(result.failed.find((f) => f.id === "plugin:hang")?.timedOut).toBe(
      true,
    );
    expect(result.failed.find((f) => f.id === "plugin:boom")?.timedOut).toBe(
      false,
    );
    expect(defaultHookRegistry.applyFilters("loader.ok", "x")).toBe("x+ok");
  });

  it("ignores registrations from a module whose import finished after the timeout", async () => {
    let finishImport: (mod: LoadedExtensionModule) => void = () => {};
    const lateActivate = vi.fn();
    const result = await loadWorkspaceExtensions({
      pathname: "/workspace",
      importTimeoutMs: 20,
      extensions: [plugin("slow")],
      importer: () =>
        new Promise<LoadedExtensionModule>((resolve) => {
          finishImport = resolve;
        }),
    });
    expect(result.failed[0]?.timedOut).toBe(true);

    // The imported module executes late: its activate() must never run, and
    // the shared runtime facade offers no way to register under the revoked
    // namespace (registration only exists on the lease-bound `ctx.hooks`).
    finishImport({ activate: lateActivate });
    const facade = window.__URMAIL_RUNTIME__?.["@urmail/hooks"] as unknown as
      | Record<string, unknown>
      | undefined;
    expect(facade?.addFilter).toBeUndefined();
    await Promise.resolve();
    expect(defaultHookRegistry.hasFilter("loader.late")).toBe(false);
    expect(lateActivate).not.toHaveBeenCalled();
  });

  it("times out activate() and cleans up what it registered", async () => {
    const result = await loadWorkspaceExtensions({
      pathname: "/workspace",
      activateTimeoutMs: 20,
      extensions: [plugin("stuck")],
      importer: async () => ({
        activate(ctx) {
          ctx.hooks.addFilter("loader.stuck", (v: string) => v);
          ctx.regions.register("loader.region", {
            id: "stuck",
            render: () => null,
          });
          return new Promise<void>(() => {});
        },
      }),
    });
    expect(result.loaded).toEqual([]);
    expect(result.failed[0]?.timedOut).toBe(true);
    expect(defaultHookRegistry.hasFilter("loader.stuck")).toBe(false);
    expect(defaultRegionRegistry.getItemsForRegion("loader.region")).toEqual(
      [],
    );
  });

  it("returns a timed-out manifest failure and aborts the request", async () => {
    let aborted = false;
    const fetcher = vi.fn(
      (_url: RequestInfo | URL, init?: RequestInit) =>
        new Promise<Response>((_resolve, reject) => {
          init?.signal?.addEventListener("abort", () => {
            aborted = true;
            reject(new DOMException("aborted", "AbortError"));
          });
        }),
    );
    const result = await loadWorkspaceExtensions({
      pathname: "/workspace",
      manifestTimeoutMs: 20,
      fetcher: fetcher as unknown as typeof fetch,
    });
    expect(aborted).toBe(true);
    expect(result.loaded).toEqual([]);
    expect(result.failed[0]).toMatchObject({
      id: "__manifest__",
      timedOut: true,
    });
  });

  it("loads nothing and reports safeMode when the server asks for it", async () => {
    const importer = vi.fn();
    const fetcher = vi.fn(async () =>
      manifestResponse({ safe_mode: true, extensions: [plugin("x")] }),
    );
    const result = await loadWorkspaceExtensions({
      pathname: "/workspace",
      fetcher: fetcher as unknown as typeof fetch,
      importer,
    });
    expect(result).toMatchObject({
      skipped: false,
      safeMode: true,
      loaded: [],
    });
    expect(importer).not.toHaveBeenCalled();
  });

  it("rejects cross-origin entry URLs and malformed ids without importing", async () => {
    const importer = vi.fn();
    const result = await loadWorkspaceExtensions({
      pathname: "/workspace",
      importer,
      extensions: [
        { id: "evil", kind: "plugin", entryUrl: "https://evil.test/x.js" },
        { id: "../core", kind: "plugin", entryUrl: "/ext/core.js" },
        { id: "urmail", kind: "plugin", entryUrl: "data:text/javascript,1" },
      ],
    });
    expect(importer).not.toHaveBeenCalled();
    expect(result.loaded).toEqual([]);
    expect(result.failed).toHaveLength(3);
    expect(hasLoadedWorkspaceExtensions()).toBe(false);
  });

  it("only lets theme namespaces register theme.template filters", async () => {
    await loadWorkspaceExtensions({
      pathname: "/workspace",
      extensions: [
        plugin("sneaky"),
        { id: "skin", kind: "theme", entryUrl: "/ext/skin.js" },
      ],
      importer: async (url) => ({
        activate(ctx) {
          ctx.hooks.addFilter("theme.template:loader.shell", () => url);
        },
      }),
    });
    const resolved = defaultHookRegistry.applyFilters<unknown>(
      "theme.template:loader.shell",
      null,
    );
    expect(String(resolved)).toContain("skin.js");
    defaultHookRegistry.removeAllByNamespace("theme:skin");
  });

  it("marks the document dirty so leaving the workspace uses a full navigation", async () => {
    await loadWorkspaceExtensions({
      pathname: "/workspace",
      extensions: [plugin("dirty")],
      importer: async () => ({ activate: () => {} }),
    });
    expect(hasLoadedWorkspaceExtensions()).toBe(true);

    const assign = vi.fn();
    const navigate = vi.fn();
    vi.stubGlobal("location", { ...window.location, assign });
    leaveWorkspace("/console", { navigate });
    expect(assign).toHaveBeenCalledWith("/console");
    expect(navigate).not.toHaveBeenCalled();
    // Unload keeps the "dirty" flag: only a real reload resets the realm.
    expect(hasLoadedWorkspaceExtensions()).toBe(true);
  });
});
