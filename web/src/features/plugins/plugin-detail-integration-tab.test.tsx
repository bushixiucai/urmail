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
    isSuperAdmin: true,
    hasPermission: () => true,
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
    i18n: { language: "en" },
  }),
}));

vi.mock("./plugin-collections-panel", () => ({
  PluginCollectionsPanel: () => <div data-testid="panel-collections" />,
}));
vi.mock("./plugin-service-grant-panel", () => ({
  PluginServiceGrantPanel: () => <div data-testid="panel-service-grant" />,
}));
vi.mock("./plugin-capability-bindings-panel", () => ({
  PluginCapabilityBindingsPanel: () => <div data-testid="panel-bindings" />,
}));
vi.mock("./plugin-runtime-status-panel", () => ({
  PluginRuntimeStatusPanel: () => <div data-testid="panel-runtime" />,
}));

vi.mock("./api", async (importOriginal) => ({
  ...(await importOriginal<typeof pluginsApi>()),
  listPlugins: vi.fn(),
  listCatalogUpdates: vi.fn(),
  getPluginConfig: vi.fn(),
  listDomains: vi.fn(),
  listPluginPackages: vi.fn(),
}));

describe("PluginDetailPage integration tab", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(pluginsApi.listPlugins).mockResolvedValue({
      devMode: false,
      plugins: [
        {
          id: "demo",
          plugin_id: "demo",
          version: "1.0.0",
          enabled: true,
          status: "running",
          manifest: { id: "demo", name: "Demo", version: "1.0.0" },
        },
      ],
    } as never);
    vi.mocked(pluginsApi.listCatalogUpdates).mockResolvedValue([]);
    vi.mocked(pluginsApi.listDomains).mockResolvedValue([]);
    vi.mocked(pluginsApi.listPluginPackages).mockResolvedValue([]);
  });
  afterEach(cleanup);

  function renderTab(tab: string) {
    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    return render(
      <QueryClientProvider client={qc}>
        <MemoryRouter initialEntries={[`/console/plugins/demo?tab=${tab}`]}>
          <Routes>
            <Route
              path="/console/plugins/:pluginId"
              element={<PluginDetailPage />}
            />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>,
    );
  }

  it("shows collections, service grant, bindings and runtime panels on the new tab", async () => {
    renderTab("integration");
    const tab = await screen.findByRole("tab", { name: "Data & Integration" });
    expect(tab.getAttribute("aria-selected")).toBe("true");
    for (const id of [
      "panel-collections",
      "panel-service-grant",
      "panel-bindings",
      "panel-runtime",
    ]) {
      expect(screen.getByTestId(id)).toBeTruthy();
    }
  });

  it("does not mount the panels (or their requests) on other tabs", async () => {
    renderTab("overview");
    await waitFor(() =>
      expect(
        screen.getByRole("tab", { name: "Data & Integration" }),
      ).toBeTruthy(),
    );
    expect(screen.queryByTestId("plugin-integration-tab")).toBeNull();
    expect(screen.queryByTestId("panel-runtime")).toBeNull();
  });
});
