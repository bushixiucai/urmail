import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { PluginDetailPage } from "./plugin-detail-page";
import * as pluginsApi from "./api";

vi.mock("@/app/auth-context", () => ({
  useOptionalAuth: () => ({
    isAuthenticated: true,
    isAdmin: true,
    hasPermission: () => true,
    isSuperAdmin: true,
  }),
}));

vi.mock("@/lib/api/use-api-error-message", () => ({
  useApiErrorMessage: () => (err: unknown) =>
    err instanceof Error ? err.message : "Error",
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string, opts?: Record<string, unknown>) =>
      typeof opts?.defaultValue === "string" ? opts.defaultValue : key,
  }),
}));

vi.mock("./api", async (importOriginal) => {
  const actual = await importOriginal<typeof pluginsApi>();
  return {
    ...actual,
    listPlugins: vi.fn(),
    listCatalogUpdates: vi.fn(),
    getPluginConfig: vi.fn(),
    listDomains: vi.fn(),
    listPluginPackages: vi.fn(),
  };
});

describe("PluginDetailPage", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(pluginsApi.listPlugins).mockResolvedValue({
      plugins: [
        {
          id: "external-mail",
          plugin_id: "external-mail",
          name: "External Mail",
          version: "1.2.0",
          enabled: true,
          status: "running",
          manifest: {
            id: "external-mail",
            name: "External Mail",
            version: "1.2.0",
            description: "Sync external IMAP accounts",
            config_schema: {
              type: "object",
              properties: {
                sync_interval: {
                  type: "string",
                  title: "Sync Interval",
                },
              },
            },
          },
        },
      ],
    } as never);
    vi.mocked(pluginsApi.listCatalogUpdates).mockResolvedValue([]);
    vi.mocked(pluginsApi.getPluginConfig).mockResolvedValue({
      config: { sync_interval: "5m" },
      configured_secrets: {},
    });
    vi.mocked(pluginsApi.listDomains).mockResolvedValue([]);
    vi.mocked(pluginsApi.listPluginPackages).mockResolvedValue([]);
  });

  afterEach(() => {
    cleanup();
  });

  it("renders plugin name, 5-tab navigation, and JsonSchemaForm for :pluginId route", async () => {
    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    const { container } = render(
      <QueryClientProvider client={qc}>
        <MemoryRouter
          initialEntries={["/console/plugins/external-mail?tab=settings"]}
        >
          <Routes>
            <Route
              path="/console/plugins/:pluginId"
              element={<PluginDetailPage />}
            />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>,
    );

    await waitFor(() => {
      expect(
        screen.getByRole("heading", { name: "External Mail" }),
      ).toBeTruthy();
    });

    expect(screen.getByRole("tab", { name: "Overview" })).toBeTruthy();
    const settingsTab = screen.getByRole("tab", { name: "Settings" });
    expect(settingsTab).toBeTruthy();
    expect(settingsTab.getAttribute("aria-selected")).toBe("true");
    expect(screen.getByRole("tab", { name: "Access & Domains" })).toBeTruthy();
    expect(
      screen.getByRole("tab", { name: "Permissions & Capabilities" }),
    ).toBeTruthy();
    expect(screen.getByRole("tab", { name: "Versions" })).toBeTruthy();

    await waitFor(() => {
      expect(screen.getByDisplayValue("5m")).toBeTruthy();
    });

    expect(container.querySelector('[data-slot="skeleton"]')).toBeNull();
  });
});
