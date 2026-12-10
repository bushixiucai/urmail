import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { AppearancePage } from "./appearance-page";
import { request } from "@/lib/api/client";

const authMock = vi.hoisted(() => ({
  value: {
    hasAnyPermission: () => true,
    hasPermission: () => true,
    isSuperAdmin: true,
  },
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (
      key: string,
      opts?: {
        defaultValue?: string;
        name?: string;
        version?: string;
        time?: string;
        synced?: number;
        failed?: number;
      },
    ) => {
      let text = opts?.defaultValue ?? key;
      if (opts?.name) text = text.replace("{{name}}", opts.name);
      if (opts?.version) text = text.replace("{{version}}", opts.version);
      if (opts?.time) text = text.replace("{{time}}", opts.time);
      if (opts?.synced !== undefined)
        text = text.replace("{{synced}}", String(opts.synced));
      if (opts?.failed !== undefined)
        text = text.replace("{{failed}}", String(opts.failed));
      return text;
    },
  }),
}));

vi.mock("@/app/auth-context", () => ({
  useOptionalAuth: () => authMock.value,
}));

vi.mock("@/lib/api/client", () => {
  class MockApiRequestError extends Error {
    status = 400;
    code = "ERR";
  }
  return {
    request: vi.fn(),
    ApiRequestError: MockApiRequestError,
  };
});

vi.mock("@/lib/api/use-api-error-message", () => ({
  useApiErrorMessage: () => (err: unknown) =>
    err instanceof Error ? err.message : "error",
}));

vi.mock("@/features/openplatform/step-up-dialog", () => ({
  StepUpDialog: ({
    open,
    onVerified,
  }: {
    open: boolean;
    onOpenChange: (open: boolean) => void;
    onVerified: (token: string, authMethod: string) => void;
  }) =>
    open ? (
      <div data-testid="step-up-dialog">
        <button
          type="button"
          onClick={() => onVerified("stepup-cat-123", "totp")}
        >
          Verify Step-Up
        </button>
      </div>
    ) : null,
}));

const mockedRequest = vi.mocked(request);

describe("AppearancePage & ThemesCatalogTab", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  afterEach(() => {
    cleanup();
  });

  it("renders 3 tabs, fetches catalog themes, and installs a theme from catalog", async () => {
    let installedThemes = [
      {
        id: "builtin-vellum",
        theme_type: "skin",
        active_version: "1.0.0",
        publisher: "urmail-official",
        is_builtin: true,
        auto_update: false,
        status: "running",
        manifest: { name: "Vellum" },
      },
      {
        id: "nord-skin",
        theme_type: "skin",
        active_version: "1.0.0",
        publisher: "urmail-official",
        is_builtin: false,
        auto_update: false,
        status: "running",
        manifest: { name: "Nord Skin" },
      },
      {
        id: "frost",
        theme_type: "skin",
        active_version: "1.3.0",
        publisher: "urmail-official",
        is_builtin: false,
        auto_update: false,
        status: "running",
        manifest: { name: "Frost" },
      },
    ];

    mockedRequest.mockImplementation(
      async (url: string, init?: { method?: string }) => {
        if (url === "/api/v1/console/appearance/themes") {
          return {
            themes: installedThemes,
            assignments: [{ scope: "platform", theme_id: "builtin-vellum" }],
          };
        }
        if (url === "/api/v1/console/appearance/migration-reports") {
          return { reports: [] };
        }
        if (url === "/api/open/v1/catalog/entries?kind=theme") {
          return {
            last_synced_at: "2026-12-08T08:00:00Z",
            entries: [
              {
                id: "tokyo-night",
                name: "Tokyo Night",
                kind: "theme",
                theme_type: "skin",
                publisher: "urmail-official",
                version: "1.2.0",
                description: "Dark coding palette",
                compatible: true,
              },
              {
                id: "nord-skin",
                name: "Nord Skin",
                kind: "theme",
                theme_type: "skin",
                publisher: "urmail-official",
                version: "1.3.0",
                description: "Arctic theme",
                compatible: true,
              },
              {
                id: "frost",
                name: "Frost",
                kind: "theme",
                theme_type: "skin",
                publisher: "urmail-official",
                version: "1.1.1",
                description: "Crisp light theme",
                compatible: true,
              },
              {
                id: "legacy-skin",
                name: "Legacy Skin",
                kind: "theme",
                theme_type: "skin",
                publisher: "community",
                version: "0.9.0",
                compatible: false,
                compatibility_reason: "Requires theme_sdk >= 2.0",
              },
            ],
          };
        }
        if (
          url === "/api/open/v1/themes/install-from-catalog" &&
          init?.method === "POST"
        ) {
          installedThemes = [
            ...installedThemes,
            {
              id: "tokyo-night",
              theme_type: "skin",
              active_version: "1.2.0",
              publisher: "urmail-official",
              is_builtin: false,
              auto_update: false,
              status: "running",
              manifest: { name: "Tokyo Night" },
            },
          ];
          return { ok: true };
        }
        if (
          url === "/api/open/v1/catalog/sync-all" &&
          init?.method === "POST"
        ) {
          return {
            synced: 1,
            failed: 0,
            last_synced_at: "2026-12-08T08:30:00Z",
          };
        }
        return {};
      },
    );

    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    render(
      <QueryClientProvider client={qc}>
        <MemoryRouter>
          <AppearancePage />
        </MemoryRouter>
      </QueryClientProvider>,
    );

    expect(screen.getByRole("tab", { name: "主题" })).toBeTruthy();
    expect(screen.getByRole("tab", { name: "主题目录" })).toBeTruthy();
    expect(screen.getByRole("link", { name: "自定义" })).toBeTruthy();

    fireEvent.click(screen.getByRole("tab", { name: "主题目录" }));

    expect(await screen.findByText("Tokyo Night")).toBeTruthy();
    const sourcesLink = screen.getByRole("link", { name: "目录源与发布者" });
    expect(sourcesLink.getAttribute("href")).toBe("/console/plugins/sources");
    expect(screen.getByText("v1.2.0")).toBeTruthy();
    expect(screen.getAllByText("urmail-official").length).toBeGreaterThan(0);
    expect(screen.getAllByText("兼容").length).toBeGreaterThan(0);
    expect(screen.getByText("不兼容")).toBeTruthy();
    expect(screen.getByText("Requires theme_sdk >= 2.0")).toBeTruthy();

    // Nord Skin is installed at 1.0.0 while catalog has 1.3.0 -> shows 升级
    expect(screen.getByRole("button", { name: "升级" })).toBeTruthy();

    // Frost is installed at 1.3.0 while catalog has 1.1.1 -> shows 已安装更高版本 (v1.3.0)
    expect(
      screen.getByRole("button", { name: "已安装更高版本 (v1.3.0)" }),
    ).toBeTruthy();

    // Last synced timestamp is rendered
    expect(screen.getByText(/上次同步：/)).toBeTruthy();

    // Install Tokyo Night (triggers StepUpDialog)
    const installBtns = screen.getAllByRole("button", { name: "安装主题" });
    fireEvent.click(installBtns[0]);

    expect(await screen.findByTestId("step-up-dialog")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Verify Step-Up" }));

    await waitFor(() => {
      expect(mockedRequest).toHaveBeenCalledWith(
        "/api/open/v1/themes/install-from-catalog",
        expect.objectContaining({
          method: "POST",
          headers: { "X-UrMail-Step-Up": "stepup-cat-123" },
          body: { id: "tokyo-night", version: "1.2.0" },
        }),
      );
    });

    // Installed themes list refreshed -> Tokyo Night now shows 已安装最新版
    expect(
      await screen.findByRole("button", { name: "已安装最新版" }),
    ).toBeTruthy();

    // Sync catalog button
    fireEvent.click(screen.getByRole("button", { name: "同步目录" }));
    await waitFor(() => {
      expect(mockedRequest).toHaveBeenCalledWith(
        "/api/open/v1/catalog/sync-all",
        expect.objectContaining({ method: "POST" }),
      );
    });
  });

  it("redirects /console/appearance/themes?tab=catalog to /console/appearance/catalog", async () => {
    mockedRequest.mockImplementation(async (url: string) => {
      if (url === "/api/open/v1/catalog/entries?kind=theme") {
        return { entries: [] };
      }
      if (url === "/api/v1/console/appearance/themes") {
        return { themes: [], assignments: [] };
      }
      return {};
    });

    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    render(
      <QueryClientProvider client={qc}>
        <MemoryRouter initialEntries={["/console/appearance/themes?tab=catalog"]}>
          <Routes>
            <Route
              path="/console/appearance/themes"
              element={<AppearancePage />}
            />
            <Route
              path="/console/appearance/catalog"
              element={<AppearancePage />}
            />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>,
    );

    expect(await screen.findByText("官方与订阅主题目录")).toBeTruthy();
  });
});
