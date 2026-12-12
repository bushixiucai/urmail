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
import { MemoryRouter, Route, Routes } from "react-router-dom";
import * as mailboxApi from "@/features/webmail/mailbox-api";
import * as tasksApi from "@/features/workspace/tasks/api";
import { WorkspaceShell, useWorkspaceTheme } from "./workspace-shell";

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
  safeMode?: boolean;
  stylesheets?: string[];
  userPreferences?: Record<string, unknown>;
}

function installFetch(options: FetchOptions = {}) {
  const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input);
    let body: unknown = {};
    if (url.includes("/theme/bootstrap")) {
      body = {
        safe_mode: options.safeMode,
        user_preferences: options.userPreferences,
        theme: {
          tokens: { light: { "--um-surface": "#fafafa" } },
          stylesheets: options.stylesheets ?? [],
        },
      };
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
  vi.spyOn(console, "warn").mockImplementation(() => {});
  vi.spyOn(mailboxApi, "listFolders").mockResolvedValue({ folders: [] });
  vi.spyOn(mailboxApi, "mailboxRequest").mockResolvedValue({ apps: [] });
  vi.spyOn(tasksApi, "listTasks").mockResolvedValue([]);
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  document.getElementById("urmail-theme-tokens")?.remove();
});

describe("WorkspaceRuntimeProvider (permanent shell)", () => {
  describe("plugin OAuth callback", () => {
    const callbackCalls = () =>
      vi
        .mocked(mailboxApi.mailboxRequest)
        .mock.calls.filter(([path]) =>
          String(path).includes("/oauth/callback"),
        );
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

  it("enters safe mode when the theme bootstrap reports safe_mode", async () => {
    installFetch({ safeMode: true });
    renderShell();
    await waitFor(() => {
      expect(
        screen.getByText("workspace.safe_mode.banner_server"),
      ).toBeTruthy();
    });
  });

  it("keeps dark theme in userPreferences when switching theme then navigating to mail", async () => {
    themeState.mode = "light";
    themeState.resolvedTheme = "light";
    themeState.setMode.mockReset();
    themeState.setMode.mockImplementation(
      (next: "light" | "dark" | "system") => {
        themeState.mode = next;
        themeState.resolvedTheme = next === "dark" ? "dark" : "light";
      },
    );
    installFetch({ userPreferences: { theme_mode: "light" } });

    function MailThemeProbe() {
      const ws = useWorkspaceTheme();
      return (
        <div data-testid="mail-theme-mode">
          {ws?.userPreferences?.theme_mode ?? "unset"}
        </div>
      );
    }

    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    render(
      <QueryClientProvider client={qc}>
        <MemoryRouter initialEntries={["/workspace"]}>
          <Routes>
            <Route path="/workspace" element={<WorkspaceShell />}>
              <Route index element={<div>Home View</div>} />
              <Route path="mail" element={<MailThemeProbe />} />
            </Route>
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId("workspace-theme-toggle")).toBeTruthy();
    });

    // Cycle theme from light -> dark via the workspace quick theme button.
    fireEvent.click(screen.getByTestId("workspace-theme-toggle"));
    expect(themeState.setMode).toHaveBeenCalledWith("dark");

    // Navigate to Mail and verify WorkspaceThemeContext carries "dark", not stale "light".
    fireEvent.click(screen.getByTestId("workspace-nav-mail"));
    await waitFor(() => {
      expect(screen.getByTestId("mail-theme-mode").textContent).toBe("dark");
    });
  });
});
