import { afterEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import { HookRegistry, defaultHookRegistry } from "@urmail/hooks";
import { Region } from "@urmail/ui";
import {
  RegionRegistry,
  createPluginContext,
  createThemeContext,
  defaultRegionRegistry,
  getUrmailRuntime,
  loadWorkspaceExtensions,
  resolveTemplate,
  setActiveTheme,
  unloadExtension,
} from "./index";
import { resetWorkspaceExtensionStateForTests } from "./esm-loader";

describe("@urmail/sdk", () => {
  afterEach(() => {
    resetWorkspaceExtensionStateForTests();
    setActiveTheme(null);
    defaultHookRegistry.removeAllByNamespace("plugin:test");
    defaultHookRegistry.removeAllByNamespace("theme:test");
    defaultRegionRegistry.removeItemsByNamespace("plugin:test");
    defaultRegionRegistry.removeItemsByNamespace("theme:test");
    vi.restoreAllMocks();
  });

  it("provides scoped hooks, regions, i18n, api, and router in UrMailPluginContext and UrMailThemeContext", () => {
    const hooks = new HookRegistry();
    const regions = new RegionRegistry();
    const navigate = vi.fn();

    const pluginCtx = createPluginContext("test", {
      hooks,
      regions,
      router: { navigate, getCurrentPath: () => "/workspace/mail" },
    });

    pluginCtx.hooks.addFilter("mail.badge", (v: string) => `${v}!`);
    expect(hooks.applyFilters("mail.badge", "new")).toBe("new!");

    pluginCtx.regions.register("mail.sidebar", {
      id: "ai-btn",
      render: () => "AI",
    });
    expect(regions.getItemsForRegion("mail.sidebar")).toHaveLength(1);

    pluginCtx.router.navigate("/workspace/ai");
    expect(navigate).toHaveBeenCalledWith("/workspace/ai");

    const themeCtx = createThemeContext("test", { hooks, regions });
    const CustomTpl = () => <div>Theme Template</div>;
    themeCtx.registerTemplate("mail.layout", CustomTpl);

    const Resolved = resolveTemplate(
      "mail.layout",
      () => <div>Core Default</div>,
      [],
      { hooks, regions },
    );
    render(<Resolved />);
    expect(screen.getByText("Theme Template")).toBeTruthy();
  });

  it("supports fallbackRegions and emits host diagnostics when neither primary nor fallback is mounted", async () => {
    const regions = new RegionRegistry();
    const hooks = new HookRegistry();
    const warnSpy = vi.spyOn(console, "warn").mockImplementation(() => {});

    // Mount only fallback region
    const unmountFallback = regions.mountRegion("workspace.header");

    regions.registerRegionItem("mail.toolbar.extra", {
      id: "quick-reply",
      namespace: "plugin:test",
      fallbackRegions: ["mail.toolbar", "workspace.header"],
      render: () => <span>Quick Reply</span>,
    });

    expect(
      regions.getItemsForRegion("workspace.header").map((i) => i.id),
    ).toEqual(["quick-reply"]);
    expect(regions.diagnoseUnmountedRegions()).toHaveLength(0);

    // Unmount fallback -> diagnostic is reported
    unmountFallback();
    expect(regions.diagnoseUnmountedRegions()).toEqual([
      {
        itemId: "quick-reply",
        namespace: "plugin:test",
        primaryRegion: "mail.toolbar.extra",
        fallbackRegions: ["mail.toolbar", "workspace.header"],
      },
    ]);

    // Register another item with no mounted primary or fallback -> microtask warning
    regions.registerRegionItem("unmounted.primary", {
      id: "orphan",
      namespace: "plugin:test",
      fallbackRegions: ["unmounted.fallback"],
      render: () => <span>Orphan</span>,
    });

    await waitFor(() => {
      expect(warnSpy).toHaveBeenCalled();
    });
    expect(String(warnSpy.mock.calls[0]?.[0])).toContain("plugin:test");
    expect(hooks).toBeTruthy();
  });

  it("ignores a theme.template filter that returns something that is not a component", () => {
    const hooks = new HookRegistry();
    const regions = new RegionRegistry();
    const warnSpy = vi.spyOn(console, "warn").mockImplementation(() => {});
    hooks.addFilter(
      "theme.template:mail.layout",
      "theme:test",
      () => "not a component",
    );
    const Resolved = resolveTemplate(
      "mail.layout",
      () => <div>Core Default</div>,
      [],
      { hooks, regions },
    );
    render(<Resolved />);
    expect(screen.getByText("Core Default")).toBeTruthy();
    expect(warnSpy).toHaveBeenCalledWith(
      expect.stringContaining("returned an invalid value"),
    );
    warnSpy.mockRestore();
  });

  it("falls back to coreDefault in resolveTemplate when theme template throws or omits required regions", async () => {
    const hooks = new HookRegistry();
    const regions = new RegionRegistry();
    const warnSpy = vi.spyOn(console, "warn").mockImplementation(() => {});

    const CoreDefault = () => <div>Core Layout</div>;

    // Case 1: Missing required region
    const IncompleteTheme = () => (
      <div>
        <span>Incomplete Theme</span>
        <Region name="mail.sidebar" regionRegistry={regions} />
      </div>
    );

    const ResolvedMissingRegion = resolveTemplate(
      "mail.shell",
      CoreDefault,
      ["mail.sidebar", "mail.list"],
      {
        hooks,
        regions,
        activeTheme: {
          id: "incomplete",
          templates: { "mail.shell": IncompleteTheme },
        },
      },
    );

    render(<ResolvedMissingRegion />);
    await waitFor(() => {
      expect(screen.getByText("Core Layout")).toBeTruthy();
    });

    // Case 2: Theme template throws during render
    const BrokenTheme = () => {
      throw new Error("theme crash");
    };

    const ResolvedBroken = resolveTemplate(
      "mail.shell.broken",
      CoreDefault,
      [],
      {
        hooks,
        regions,
        activeTheme: {
          id: "broken",
          templates: { "mail.shell.broken": BrokenTheme },
        },
      },
    );

    render(<ResolvedBroken />);
    expect(screen.getAllByText("Core Layout").length).toBeGreaterThanOrEqual(1);
    expect(warnSpy).toHaveBeenCalled();
  });

  it("loads ESM extensions only on /workspace/* routes, populates __URMAIL_RUNTIME__, and cleans up on unloadExtension", async () => {
    const skippedLogin = await loadWorkspaceExtensions({ pathname: "/login" });
    expect(skippedLogin.skipped).toBe(true);

    const skippedConsole = await loadWorkspaceExtensions({
      pathname: "/console/domains",
    });
    expect(skippedConsole.skipped).toBe(true);

    const deactivateSpy = vi.fn();
    const result = await loadWorkspaceExtensions({
      pathname: "/workspace/mail",
      extensions: [
        {
          id: "test",
          kind: "plugin",
          entryUrl: "/ext/plugin.js",
        },
      ],
      importer: async () => ({
        activate(ctx) {
          ctx.hooks.addFilter("workspace.title", (t: string) => `${t} + Ext`);
          ctx.regions.register("mail.toolbar", {
            id: "ext-tool",
            render: () => <span>Tool</span>,
          });
          return deactivateSpy;
        },
      }),
    });

    expect(result.skipped).toBe(false);
    expect(result.loaded).toEqual(["plugin:test"]);
    expect(result.failed).toEqual([]);

    const runtime = getUrmailRuntime();
    expect(runtime).toBeDefined();
    expect(runtime?.react).toBeDefined();
    expect(runtime?.["react-dom"]).toBeDefined();
    expect(runtime?.["react/jsx-runtime"]).toBeDefined();
    expect(runtime?.["@urmail/sdk"]).toBeDefined();
    expect(runtime?.["@urmail/hooks"]).toBeDefined();
    expect(runtime?.["@urmail/ui"]).toBeDefined();
    expect(runtime?.["@urmail/i18n"]).toBeDefined();

    expect(defaultHookRegistry.applyFilters("workspace.title", "UrMail")).toBe(
      "UrMail + Ext",
    );

    unloadExtension("plugin:test");
    expect(deactivateSpy).toHaveBeenCalledTimes(1);
    expect(defaultHookRegistry.applyFilters("workspace.title", "UrMail")).toBe(
      "UrMail",
    );
    expect(
      defaultRegionRegistry.getItemsForRegion("mail.toolbar"),
    ).toHaveLength(0);
  });
});
