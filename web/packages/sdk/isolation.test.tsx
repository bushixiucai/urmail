import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { HookRegistry, defaultHookRegistry } from "@urmail/hooks";
import {
  type ExtensionApiClient,
  RegionRegistry,
  acquireExtensionLease,
  assertExtensionApiPath,
  checkExtensionHookRegistration,
  createExtensionApiClient,
  createPluginContext,
  createThemeContext,
  guardExtensionApiClient,
  initRuntimeBridge,
  isDeniedExtensionApiPath,
  leaveWorkspace,
  revokeAllExtensionLeases,
} from "./index";
import { resetWorkspaceExtensionStateForTests } from "./esm-loader";

describe("extension namespace rules", () => {
  beforeEach(() => {
    vi.spyOn(console, "warn").mockImplementation(() => {});
  });
  afterEach(() => {
    revokeAllExtensionLeases();
    vi.restoreAllMocks();
  });

  it("rejects theme.template:* registrations from plugin namespaces and allows themes", () => {
    const hooks = new HookRegistry();
    const regions = new RegionRegistry();
    const plugin = createPluginContext("p", { hooks, regions });
    const theme = createThemeContext("t", { hooks, regions });
    const Tpl = () => null;

    plugin.hooks.addFilter("theme.template:workspace.shell", () => Tpl);
    expect(hooks.hasFilter("theme.template:workspace.shell")).toBe(false);
    expect(console.warn).toHaveBeenCalled();

    theme.hooks.addFilter("theme.template:workspace.shell", () => Tpl);
    expect(hooks.hasFilter("theme.template:workspace.shell")).toBe(true);
  });

  it("the public hooks facade is read-only: no add*/register capability at all", () => {
    const facade = initRuntimeBridge()["@urmail/hooks"] as unknown as Record<
      string,
      unknown
    >;
    for (const name of [
      "addFilter",
      "addFilterAsync",
      "addAction",
      "addActionAsync",
      "register",
      "registerFilter",
    ]) {
      expect(facade[name], name).toBeUndefined();
    }
    expect(Object.isFrozen(facade)).toBe(true);
    expect(() => {
      facade.addFilter = () => () => {};
    }).toThrow();
  });

  it("a plugin cannot borrow a loaded theme namespace to register template overrides", () => {
    const hooks = new HookRegistry();
    const regions = new RegionRegistry();
    // `theme:frost` is currently loaded (leased) ...
    const themeLease = acquireExtensionLease("theme:frost", 1);
    const pluginLease = acquireExtensionLease("plugin:evil", 1);
    const evil = createPluginContext("evil", {
      hooks,
      regions,
      lease: pluginLease,
    });
    const marker = vi.fn((v: unknown) => v);

    // ... but a plugin context can only ever register as `plugin:evil`.
    expect(evil.namespace).toBe("plugin:evil");
    evil.hooks.addFilter("theme.template:workspace.shell", marker);
    expect(hooks.hasFilter("theme.template:workspace.shell")).toBe(false);

    // The shared runtime facade cannot be used to name `theme:frost` either.
    const facade = initRuntimeBridge()["@urmail/hooks"] as unknown as Record<
      string,
      unknown
    >;
    expect(facade.addFilter).toBeUndefined();
    expect(defaultHookRegistry.hasFilter("theme.template:workspace.shell")).toBe(
      false,
    );

    // The lease-checked policy itself also refuses a mismatching namespace.
    const frostCtx = createThemeContext("frost", {
      hooks,
      regions,
      lease: themeLease,
    });
    frostCtx.hooks.addFilter("theme.template:workspace.shell", marker);
    expect(hooks.hasFilter("theme.template:workspace.shell")).toBe(true);
    expect(
      checkExtensionHookRegistration(
        "filter",
        "theme.template:workspace.shell",
        "theme:frost",
        pluginLease,
      ),
    ).toBe(false);
  });

  it("ignores registrations made through a context after its lease is revoked", () => {
    const hooks = new HookRegistry();
    const regions = new RegionRegistry();
    const lease = acquireExtensionLease("plugin:late", 7);
    const ctx = createPluginContext("late", { hooks, regions, lease });

    ctx.hooks.addFilter("late.filter", (v: string) => v);
    ctx.regions.register("late.region", { id: "a", render: () => null });
    expect(hooks.hasFilter("late.filter")).toBe(true);
    expect(regions.getItemsForRegion("late.region")).toHaveLength(1);

    lease.revoke();
    ctx.hooks.addFilter("late.filter2", (v: string) => v);
    ctx.regions.register("late.region2", { id: "b", render: () => null });
    expect(hooks.hasFilter("late.filter2")).toBe(false);
    expect(regions.getItemsForRegion("late.region2")).toHaveLength(0);
  });

  it("supersedes a previous lease for the same namespace", () => {
    const first = acquireExtensionLease("plugin:dup", 1);
    const second = acquireExtensionLease("plugin:dup", 2);
    expect(first.isActive()).toBe(false);
    expect(second.isActive()).toBe(true);
    expect(() => acquireExtensionLease("core", 3)).toThrow();
  });
});

describe("__URMAIL_RUNTIME__ hardening", () => {
  it("is non-writable, non-configurable and frozen", () => {
    const runtime = initRuntimeBridge();
    const descriptor = Object.getOwnPropertyDescriptor(
      window,
      "__URMAIL_RUNTIME__",
    );
    expect(descriptor?.writable).toBe(false);
    expect(descriptor?.configurable).toBe(false);
    expect(window.__URMAIL_RUNTIME__).toBe(runtime);
    expect(Object.isFrozen(runtime)).toBe(true);

    expect(() => {
      (window as unknown as Record<string, unknown>).__URMAIL_RUNTIME__ = {};
    }).toThrow();
    expect(() =>
      Object.defineProperty(window, "__URMAIL_RUNTIME__", { value: {} }),
    ).toThrow();
    expect(() => {
      (runtime as unknown as Record<string, unknown>).react = {};
    }).toThrow();
  });

  it("only exposes the narrowed public hooks API", () => {
    const hooks = initRuntimeBridge()["@urmail/hooks"] as unknown as Record<
      string,
      unknown
    >;
    for (const forbidden of [
      "removeAllByNamespace",
      "removeFilter",
      "removeAction",
      "defaultHookRegistry",
      "HookRegistry",
      "HookRegistryProvider",
      "useHookRegistry",
    ]) {
      expect(hooks[forbidden]).toBeUndefined();
    }
    for (const required of [
      "applyFilters",
      "doAction",
      "useFilteredValue",
    ]) {
      expect(typeof hooks[required]).toBe("function");
    }
    const runtime = window.__URMAIL_RUNTIME__ as unknown as Record<
      string,
      unknown
    >;
    expect(runtime.unloadExtension).toBeUndefined();
    expect(
      (runtime["@urmail/sdk"] as Record<string, unknown>).unloadExtension,
    ).toBeUndefined();
  });
});

describe("extension API guard", () => {
  beforeEach(() => {
    vi.spyOn(console, "warn").mockImplementation(() => {});
  });
  afterEach(() => {
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it("denies credential, session, console and admin prefixes", () => {
    for (const path of [
      "/api/v1/auth/login",
      "/api/v1/auth",
      "/api/v1/console/themes",
      "/api/v1/admin/users",
      "/api/v1/admins",
      "/api/v1/system/settings",
      "/api/v1/mailbox/password",
      "/api/v1/mailbox/session",
      "/api/v1/mailbox/app-passwords/1",
      "/api/v1/AUTH/login",
      "/api/v1/%61uth/login",
      "/api/v1//auth/login",
      "/api/open/v1/messages",
    ]) {
      expect(isDeniedExtensionApiPath(path), path).toBe(true);
    }
    for (const path of [
      "/api/v1/mailbox/preferences/appearance",
      "/api/v1/mailbox/plugins/telegram-bot/rpc/status",
      "/api/v1/mailbox/connected-apps/x/bind-token",
      "/api/v1/mailbox/tasks",
      "/api/v1/i18n/plugins/telegram-bot/zh-CN",
    ]) {
      expect(isDeniedExtensionApiPath(path), path).toBe(false);
    }
  });

  it("denies the console-level and protocol surfaces registered in the router", () => {
    for (const path of [
      "/api/v1/audit",
      "/api/v1/audit/export",
      "/api/v1/notifications",
      "/api/v1/notifications/alerts",
      "/api/v1/support/diagnostics",
      "/api/v1/themes/public/login-skin",
      "/api/v1/themes/frost/assets/a.css",
      "/api/v1/appearance/assets/abc",
      "/api/v1/onboarding/tasks",
      "/api/v1/tls-reports/example.org",
      "/api/v1/roundcube/bridge",
      "/api/v1/eas",
      "/api/v1/branding",
      "/api/v1/carddav/x",
      "/api/v1/caldav/x",
      "/api/v1/mailbox/forwarding-targets",
      "/api/v1/mailbox/forwarding-targets/verify",
      "/api/v1/mailbox/rules/takeover",
      "/api/v1/mailbox/sieve/exchange",
      "/api/v1/mailbox/eas",
      "/api/v1/mailbox/data/import/x",
      "/api/v1/mailbox/identities",
      "/api/v1/mailbox/carddav/addressbook",
      "/api/v1/mailbox/caldav/calendar",
    ]) {
      expect(isDeniedExtensionApiPath(path), path).toBe(true);
    }
  });

  it("keeps the deny list aligned against case, encoding, slash and dot-segment bypasses", () => {
    for (const path of [
      "/api/v1/Mailbox/Forwarding-Targets",
      "/api/v1/mailbox/%72ules",
      "/api/v1/mailbox/%2572ules",
      "/api/v1/mailbox//rules",
      "/api/v1/mailbox/./rules/",
      "/api/v1/mailbox/tasks/../rules",
      "/api/v1/mailbox/tasks/%2e%2e/identities",
      "/api/v1/AUDIT/",
      "/api/v1/%61udit",
    ]) {
      expect(isDeniedExtensionApiPath(path), path).toBe(true);
    }
    // Segment alignment: look-alike names are not denied.
    for (const path of [
      "/api/v1/mailbox/rules-engine",
      "/api/v1/mailbox/identitiesx",
      "/api/v1/auditing",
      "/api/v1/mailbox/tasks",
    ]) {
      expect(isDeniedExtensionApiPath(path), path).toBe(false);
    }
  });

  it("only lets a plugin call its own plugin RPC (no cross-plugin RPC)", () => {
    const own = "plugin:telegram-bot";
    expect(
      isDeniedExtensionApiPath(
        "/api/v1/mailbox/plugins/telegram-bot/rpc/status",
        own,
      ),
    ).toBe(false);
    expect(
      isDeniedExtensionApiPath("/api/v1/mailbox/plugins/telegram-bot/rpc", own),
    ).toBe(false);
    for (const path of [
      "/api/v1/mailbox/plugins/urmail-ai/rpc/assist",
      "/api/v1/mailbox/plugins/URMAIL-AI/rpc/assist",
      "/api/v1/mailbox/plugins/urmail-ai/rpc",
      "/api/v1/mailbox/plugins/%75rmail-ai/rpc/assist",
      "/api/v1/mailbox/plugins//urmail-ai/rpc/assist",
      "/api/v1/mailbox/plugins/telegram-bot/../urmail-ai/rpc/assist",
      "/api/v1/mailbox/plugins/telegram-bot/%2e%2e/urmail-ai/rpc/x",
      "/api/v1/mailbox/plugins/telegram-bot2/rpc/status",
    ]) {
      expect(isDeniedExtensionApiPath(path, own), path).toBe(true);
    }
    // Not RPC: public plugin metadata stays reachable.
    expect(
      isDeniedExtensionApiPath("/api/v1/mailbox/plugins/runtime", own),
    ).toBe(false);
    expect(
      isDeniedExtensionApiPath(
        "/api/v1/mailbox/plugins/urmail-ai/i18n/zh-CN",
        own,
      ),
    ).toBe(false);
    // Themes (and unbound owners) own no plugin id.
    const rpc = "/api/v1/mailbox/plugins/telegram-bot/rpc/status";
    expect(isDeniedExtensionApiPath(rpc, "theme:telegram-bot")).toBe(true);
    expect(isDeniedExtensionApiPath(rpc, null)).toBe(true);
  });

  it("only allows the caller's own connected-app bind-token", () => {
    const own = "plugin:telegram-bot";
    expect(
      isDeniedExtensionApiPath(
        "/api/v1/mailbox/connected-apps/telegram-bot/bind-token",
        own,
      ),
    ).toBe(false);
    for (const path of [
      "/api/v1/mailbox/connected-apps",
      "/api/v1/mailbox/connected-apps/links/1",
      "/api/v1/mailbox/connected-apps/urmail-ai/bind-token",
      "/api/v1/mailbox/connected-apps/telegram-bot/bind-token/x",
      "/api/v1/mailbox/connected-apps/telegram-bot",
    ]) {
      expect(isDeniedExtensionApiPath(path, own), path).toBe(true);
    }
  });

  it("derives the owner from ctx so cross-plugin RPC is rejected before fetching", async () => {
    const fetchMock = vi.fn(
      async () => new Response(JSON.stringify({ ok: true }), { status: 200 }),
    );
    vi.stubGlobal("fetch", fetchMock);
    const hooks = new HookRegistry();
    const regions = new RegionRegistry();
    const lease = acquireExtensionLease("plugin:ai", 1);
    const ctx = createPluginContext("ai", { hooks, regions, lease });

    await expect(
      ctx.api.post("/api/v1/mailbox/plugins/other/rpc/assist", {}),
    ).rejects.toThrow(/Disallowed/);
    expect(fetchMock).not.toHaveBeenCalled();
    await expect(
      ctx.api.post("/api/v1/mailbox/plugins/ai/rpc/assist", {}),
    ).resolves.toEqual({ ok: true });
    expect(fetchMock).toHaveBeenCalledTimes(1);

    // A theme context can never reach any plugin RPC.
    const themeLease = acquireExtensionLease("theme:ai", 1);
    const themeCtx = createThemeContext("ai", {
      hooks,
      regions,
      lease: themeLease,
    });
    await expect(
      themeCtx.api.get("/api/v1/mailbox/plugins/ai/rpc/status"),
    ).rejects.toThrow(/Disallowed/);
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it("does not call .json() on empty responses (204, Content-Length: 0, empty body)", async () => {
    const responses = [
      new Response(null, { status: 204 }),
      new Response("", { status: 200, headers: { "Content-Length": "0" } }),
      new Response("", { status: 200 }),
    ];
    const fetchMock = vi.fn(async () => responses.shift() as Response);
    vi.stubGlobal("fetch", fetchMock);
    const api = createExtensionApiClient();
    await expect(
      api.request("/api/v1/mailbox/tasks/1", { method: "DELETE" }),
    ).resolves.toBeUndefined();
    await expect(api.post("/api/v1/mailbox/tasks", {})).resolves.toBeUndefined();
    await expect(api.get("/api/v1/mailbox/tasks")).resolves.toBeUndefined();
    expect(fetchMock).toHaveBeenCalledTimes(3);
  });

  it("still parses JSON bodies and rejects on non-2xx", async () => {
    const responses = [
      new Response(JSON.stringify({ a: 1 }), { status: 200 }),
      new Response("nope", { status: 500 }),
    ];
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => responses.shift() as Response),
    );
    const api = createExtensionApiClient();
    await expect(api.get("/api/v1/mailbox/tasks")).resolves.toEqual({ a: 1 });
    await expect(api.get("/api/v1/mailbox/tasks")).rejects.toThrow(/500/);
  });

  it("refuses cross-origin and non-api URLs and blocks denied paths before fetching", async () => {
    expect(() =>
      assertExtensionApiPath("https://evil.test/api/v1/x"),
    ).toThrow();
    expect(() => assertExtensionApiPath("//evil.test/api/v1/x")).toThrow();
    expect(() => assertExtensionApiPath("/workspace")).toThrow();
    expect(() =>
      assertExtensionApiPath("/api/v1/mailbox/%2e%2e/auth/login"),
    ).toThrow();

    const fetchMock = vi.fn(
      async () => new Response(JSON.stringify({ ok: true }), { status: 200 }),
    );
    vi.stubGlobal("fetch", fetchMock);
    const api = createExtensionApiClient();
    await expect(api.get("/api/v1/auth/session")).rejects.toThrow();
    expect(fetchMock).not.toHaveBeenCalled();
    await expect(api.get("/api/v1/mailbox/tasks")).resolves.toEqual({
      ok: true,
    });
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it("stops serving requests after the lease is revoked", async () => {
    const lease = acquireExtensionLease("plugin:api", 1);
    const inner: ExtensionApiClient = {
      request: vi.fn(async () => ({})) as ExtensionApiClient["request"],
      get: vi.fn(async () => ({})) as ExtensionApiClient["get"],
      post: vi.fn(async () => ({})) as ExtensionApiClient["post"],
    };
    const api = guardExtensionApiClient(inner, lease);
    await expect(api.get("/api/v1/mailbox/tasks")).resolves.toEqual({});
    lease.revoke();
    await expect(api.get("/api/v1/mailbox/tasks")).rejects.toThrow(
      /no longer active/,
    );
  });
});

describe("leaveWorkspace", () => {
  afterEach(() => {
    resetWorkspaceExtensionStateForTests();
    vi.unstubAllGlobals();
  });

  it("uses SPA navigation when no extension code was loaded", () => {
    const navigate = vi.fn();
    const assign = vi.fn();
    vi.stubGlobal("location", { ...window.location, assign });
    leaveWorkspace("/login", { navigate, replace: true });
    expect(navigate).toHaveBeenCalledWith("/login", { replace: true });
    expect(assign).not.toHaveBeenCalled();
  });
});
