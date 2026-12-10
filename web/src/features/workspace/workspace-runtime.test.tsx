import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import type { ReactElement } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { MemoryRouter, Outlet, Route, Routes } from "react-router-dom";
import { Region } from "@urmail/ui";
import {
  loadWorkspaceExtensions,
  setActiveTheme,
  unloadAllWorkspaceExtensions,
} from "@urmail/sdk";
import { resetWorkspaceExtensionStateForTests } from "../../../packages/sdk/esm-loader";
import { resetExtensionWatchdogForTests } from "../../../packages/sdk/extension-watchdog";
import * as mailboxApi from "@/features/webmail/mailbox-api";
import * as tasksApi from "@/features/workspace/tasks/api";
import { useWorkspaceTheme } from "./workspace-theme-context";
import { WorkspaceShell } from "./workspace-shell";

const authState = {
  isAuthenticated: true,
  isAdmin: true,
  admin: { is_super_admin: true } as null | { is_super_admin: boolean },
  user: {
    id: 1,
    email: "member@acme.test",
    display_name: "Member",
    locale: "en",
  },
  logout: vi.fn(),
};

const themeState = {
  mode: "light" as "light" | "dark" | "system",
  resolvedTheme: "light" as "light" | "dark",
  setMode: vi.fn(),
};

const localeState = {
  locale: "en",
  setLocale: vi.fn(),
};

vi.mock("@/app/auth-context", () => ({
  useOptionalAuth: () => authState,
}));

vi.mock("@/app/providers", () => ({
  useI18nLocale: () => localeState,
}));

vi.mock("@/app/theme-provider", () => ({
  useOptionalThemeMode: () => themeState,
}));

vi.mock("@/components/brand/public-brand", () => ({
  usePublicBrand: () => ({ name: "Acme Workspace", theme: {} }),
  BrandAppearance: () => null,
  safeBrandURL: () => undefined,
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({ t: (k: string) => k }),
}));

interface FetchOptions {
  manifest?: unknown;
  stylesheets?: string[];
}

function installFetch(options: FetchOptions = {}) {
  const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input);
    let body: unknown = {};
    if (url.includes("/theme/bootstrap")) {
      body = {
        theme: {
          tokens: { light: { "--um-surface": "#fafafa" } },
          stylesheets: options.stylesheets ?? [],
        },
      };
    } else if (url.includes("/workspace/extensions")) {
      body = options.manifest ?? { extensions: [] };
    }
    return new Response(JSON.stringify(body), { status: 200 });
  });
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

function urlsOf(fetchMock: ReturnType<typeof installFetch>): string[] {
  return fetchMock.mock.calls.map((c) => String(c[0]));
}

function renderShell(entry = "/workspace/mail", extra?: ReactElement) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={[entry]}>
        <Routes>
          <Route path="/workspace" element={<WorkspaceShell />}>
            <Route path="mail" element={<div>Mail App View</div>} />
            <Route path="apps/:id" element={<div>Plugin App View</div>} />
          </Route>
          <Route path="/login" element={<div data-testid="login-page" />} />
          <Route path="/console" element={<div data-testid="console-page" />} />
        </Routes>
        {extra}
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  window.localStorage.clear();
  window.sessionStorage.clear();
  resetExtensionWatchdogForTests();
  resetWorkspaceExtensionStateForTests();
  vi.spyOn(console, "warn").mockImplementation(() => {});
  vi.spyOn(mailboxApi, "listFolders").mockResolvedValue({ folders: [] });
  vi.spyOn(mailboxApi, "mailboxRequest").mockResolvedValue({ apps: [] });
  vi.spyOn(tasksApi, "listTasks").mockResolvedValue([]);
});

afterEach(() => {
  cleanup();
  setActiveTheme(null);
  unloadAllWorkspaceExtensions();
  resetWorkspaceExtensionStateForTests();
  resetExtensionWatchdogForTests();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  document.getElementById("urmail-theme-tokens")?.remove();
});

describe("WorkspaceRuntimeProvider (permanent shell)", () => {
  it("keeps bootstrap and extension loading alive when a theme replaces the shell template", async () => {
    function ThemedShell() {
      const ws = useWorkspaceTheme();
      return (
        <div data-testid="themed-shell">
          <span data-testid="bootstrap-version">
            {String(ws?.bootstrapVersion ?? 0)}
          </span>
          <Region name="workspace.shell.nav" layout="vertical" />
        </div>
      );
    }
    setActiveTheme({
      id: "skin",
      templates: { "workspace.shell": ThemedShell },
    });
    const fetchMock = installFetch();

    const { unmount } = renderShell();

    await waitFor(() => {
      expect(screen.getByTestId("themed-shell")).toBeTruthy();
    });
    // Replaceable shell: the default UI is gone, the runtime is not.
    expect(screen.queryByTestId("workspace-nav-home")).toBeNull();
    await waitFor(() => {
      expect(
        urlsOf(fetchMock).some((u) => u.includes("/theme/bootstrap")),
      ).toBe(true);
      expect(
        urlsOf(fetchMock).some((u) => u.includes("/workspace/extensions")),
      ).toBe(true);
      expect(document.getElementById("urmail-theme-tokens")).toBeTruthy();
      expect(
        Number(screen.getByTestId("bootstrap-version").textContent),
      ).toBeGreaterThan(0);
    });

    unmount();
    expect(document.getElementById("urmail-theme-tokens")).toBeNull();
  });

  describe("plugin OAuth callback", () => {
    const callbackCalls = () =>
      vi
        .mocked(mailboxApi.mailboxRequest)
        .mock.calls.filter(([path]) => String(path).includes("/oauth/callback"));
    const oauthEntry =
      "/workspace/mail?plugin_oauth_id=ext-mail&code=abc&state=xyz";

    it("is completed with the default shell and the URL is cleaned up", async () => {
      installFetch();
      renderShell(oauthEntry);

      await waitFor(() => {
        expect(callbackCalls()).toHaveLength(1);
      });
      expect(callbackCalls()[0]).toEqual([
        "/api/v1/mailbox/plugins/ext-mail/rpc/oauth/callback",
        { method: "POST", body: { code: "abc", state: "xyz" } },
      ]);
      await waitFor(() => {
        expect(screen.getByText("Plugin App View")).toBeTruthy();
      });
      expect(callbackCalls()).toHaveLength(1);
    });

    it("is still completed when a theme replaces the workspace.shell template", async () => {
      function ThemedShell() {
        return (
          <div data-testid="themed-shell">
            <Region name="workspace.shell.nav" layout="vertical" />
            <Outlet />
          </div>
        );
      }
      setActiveTheme({
        id: "skin",
        templates: { "workspace.shell": ThemedShell },
      });
      installFetch();
      renderShell(oauthEntry);

      await waitFor(() => {
        expect(screen.getByTestId("themed-shell")).toBeTruthy();
      });
      // The default shell (which used to own the handler) is not mounted.
      expect(screen.queryByTestId("workspace-nav-home")).toBeNull();
      await waitFor(() => {
        expect(callbackCalls()).toHaveLength(1);
      });
      expect(callbackCalls()[0]?.[0]).toBe(
        "/api/v1/mailbox/plugins/ext-mail/rpc/oauth/callback",
      );
      await waitFor(() => {
        expect(screen.getByText("Plugin App View")).toBeTruthy();
      });
    });

    it("navigates to the plugin app even when the callback fails", async () => {
      vi.mocked(mailboxApi.mailboxRequest).mockImplementation(
        async (path: string) => {
          if (String(path).includes("/oauth/callback")) {
            throw new Error("invalid state");
          }
          return { apps: [] };
        },
      );
      installFetch();
      renderShell(oauthEntry);

      await waitFor(() => {
        expect(screen.getByText("Plugin App View")).toBeTruthy();
      });
      expect(callbackCalls()).toHaveLength(1);
    });
  });

  it("falls back to the default shell and keeps the runtime working when the template throws", async () => {
    vi.spyOn(console, "error").mockImplementation(() => {});
    function BrokenShell(): never {
      throw new Error("template crash");
    }
    setActiveTheme({
      id: "broken",
      templates: { "workspace.shell": BrokenShell },
    });
    const fetchMock = installFetch();

    const { unmount } = renderShell();

    await waitFor(() => {
      expect(screen.getByTestId("workspace-nav-home")).toBeTruthy();
    });
    await waitFor(() => {
      expect(document.getElementById("urmail-theme-tokens")).toBeTruthy();
      expect(
        urlsOf(fetchMock).some((u) => u.includes("/workspace/extensions")),
      ).toBe(true);
    });
    unmount();
    expect(document.getElementById("urmail-theme-tokens")).toBeNull();
  });

  it("enters safe mode for ?safe_mode=1: banner, no extensions, no third-party theme CSS", async () => {
    const fetchMock = installFetch({ stylesheets: ["/themes/x/theme.css"] });

    renderShell("/workspace/mail?safe_mode=1");

    expect(screen.getByTestId("workspace-safe-mode-banner")).toBeTruthy();
    expect(screen.getByText("workspace.safe_mode.banner_query")).toBeTruthy();
    await waitFor(() => {
      expect(urlsOf(fetchMock).some((u) => u.includes("safe_mode=1"))).toBe(
        true,
      );
    });
    expect(
      urlsOf(fetchMock).some((u) => u.includes("/workspace/extensions")),
    ).toBe(false);
    // The backend forces the built-in theme for safe_mode=1 by itself.
    const bootstrapUrls = urlsOf(fetchMock).filter((u) =>
      u.includes("/theme/bootstrap"),
    );
    expect(bootstrapUrls.length).toBeGreaterThan(0);
    expect(bootstrapUrls.every((u) => u.includes("safe_mode=1"))).toBe(true);
    expect(bootstrapUrls.some((u) => u.includes("fallback_theme"))).toBe(false);
    expect(
      document.querySelectorAll('link[data-urmail-theme-css="1"]').length,
    ).toBe(0);
    expect(document.getElementById("urmail-theme-tokens")).toBeNull();
    // The workspace itself still renders.
    expect(screen.getByTestId("workspace-nav-home")).toBeTruthy();
  });

  it("enters safe mode when the server manifest reports safe_mode", async () => {
    installFetch({ manifest: { safe_mode: true, extensions: [] } });
    renderShell();
    await waitFor(() => {
      expect(
        screen.getByText("workspace.safe_mode.banner_server"),
      ).toBeTruthy();
    });
  });

  it("enters safe mode automatically after repeated incomplete boots", async () => {
    window.sessionStorage.setItem(
      "urmail.ext.boot",
      JSON.stringify({ ts: Date.now() - 60_000, failures: 1 }),
    );
    const fetchMock = installFetch();
    renderShell();
    expect(
      screen.getByText("workspace.safe_mode.banner_watchdog"),
    ).toBeTruthy();
    await waitFor(() => {
      expect(
        urlsOf(fetchMock).some((u) => u.includes("/theme/bootstrap")),
      ).toBe(true);
    });
    expect(
      urlsOf(fetchMock).some((u) => u.includes("/workspace/extensions")),
    ).toBe(false);
  });

  it("lets the user dismiss the banner and exit safe mode with a clean reload", () => {
    installFetch();
    const assign = vi.fn();
    vi.stubGlobal("location", {
      ...window.location,
      href: "http://localhost/workspace/mail?safe_mode=1",
      assign,
    });
    window.sessionStorage.setItem(
      "urmail.ext.boot",
      JSON.stringify({ ts: Date.now(), failures: 3 }),
    );
    renderShell("/workspace/mail?safe_mode=1");

    fireEvent.click(screen.getByTestId("workspace-safe-mode-exit"));
    expect(window.sessionStorage.getItem("urmail.ext.boot")).toBeNull();
    expect(assign).toHaveBeenCalledWith("/workspace/mail");

    fireEvent.click(screen.getByTestId("workspace-safe-mode-dismiss"));
    expect(screen.queryByTestId("workspace-safe-mode-banner")).toBeNull();
  });

  it("uses full-page navigation on sign-out and for /console when extension code was loaded", async () => {
    installFetch();
    await loadWorkspaceExtensions({
      pathname: "/workspace",
      extensions: [{ id: "dirty", kind: "plugin", entryUrl: "/ext/dirty.js" }],
      importer: async () => ({ activate: () => {} }),
    });
    const assign = vi.fn();
    vi.stubGlobal("location", { ...window.location, assign });

    renderShell();
    fireEvent.click(screen.getByTestId("workspace-nav-console"));
    expect(assign).toHaveBeenCalledWith("/console");
    expect(screen.queryByTestId("console-page")).toBeNull();

    fireEvent.keyDown(screen.getByTestId("workspace-user-menu-btn"), {
      key: "Enter",
    });
    await waitFor(() => {
      expect(screen.getByTestId("workspace-sign-out")).toBeTruthy();
    });
    fireEvent.click(screen.getByTestId("workspace-sign-out"));
    await waitFor(() => {
      expect(assign).toHaveBeenCalledWith("/login");
    });
  });

  it("uses SPA navigation for /console when no extension code was loaded", () => {
    installFetch();
    renderShell();
    fireEvent.click(screen.getByTestId("workspace-nav-console"));
    expect(screen.getByTestId("console-page")).toBeTruthy();
  });
});
