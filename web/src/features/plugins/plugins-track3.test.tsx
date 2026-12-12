import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ExtensionInstallDialog } from "./extension-install-dialog";
import { PluginsInstalledPage } from "./plugins-installed-page";
import { PluginsGovernanceTabs } from "./plugins-governance-tabs";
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
      typeof opts?.defaultValue === "string"
        ? opts.defaultValue.replace(/\{\{(\w+)\}\}/g, (_, k) =>
            String(opts[k] ?? ""),
          )
        : key,
  }),
}));

vi.mock("@/features/openplatform/step-up-dialog", () => ({
  StepUpDialog: ({
    open,
    onVerified,
  }: {
    open: boolean;
    onOpenChange: (open: boolean) => void;
    onVerified: (token: string) => void;
  }) =>
    open ? (
      <div data-testid="mock-step-up">
        <button type="button" onClick={() => onVerified("step-up-token-123")}>
          Verify Step-Up
        </button>
      </div>
    ) : null,
}));

vi.mock("./api", async (importOriginal) => {
  const actual = await importOriginal<typeof pluginsApi>();
  return {
    ...actual,
    listPlugins: vi.fn(),
    listSafeMode: vi.fn(),
    listCatalogUpdates: vi.fn(),
    installFromCatalog: vi.fn(),
    inspectPluginPackage: vi.fn(),
    uploadPluginPackage: vi.fn(),
    uninstallPlugin: vi.fn(),
    enablePlugin: vi.fn(),
    disablePlugin: vi.fn(),
    upgradePluginFromCatalog: vi.fn(),
  };
});

describe("Track 3: Plugin Install Wizard, Batch Ops & Safe Uninstall", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(pluginsApi.listSafeMode).mockResolvedValue([]);
    vi.mocked(pluginsApi.listCatalogUpdates).mockResolvedValue([
      {
        id: "alpha-plugin",
        kind: "plugin",
        current_version: "1.0.0",
        source_name: "official",
        release: { version: "1.1.0", digest: "sha256:abc" },
      },
    ]);
    vi.mocked(pluginsApi.listPlugins).mockResolvedValue({
      devMode: false,
      plugins: [
        {
          id: "alpha-plugin",
          plugin_id: "alpha-plugin",
          name: "Alpha Plugin",
          version: "1.0.0",
          enabled: false,
          status: "stopped",
          approved_by_operator: true,
          manifest: {
            id: "alpha-plugin",
            name: "Alpha Plugin",
            version: "1.0.0",
            scopes: ["mail:read"],
          },
        },
        {
          id: "beta-plugin",
          plugin_id: "beta-plugin",
          name: "Beta Plugin",
          version: "2.0.0",
          enabled: true,
          status: "running",
          approved_by_operator: true,
          manifest: {
            id: "beta-plugin",
            name: "Beta Plugin",
            version: "2.0.0",
            scopes: [],
          },
        },
      ],
    } as never);
    vi.mocked(pluginsApi.installFromCatalog).mockResolvedValue({
      plugin: {
        id: "demo-plugin",
        plugin_id: "demo-plugin",
        enabled: true,
      } as never,
    });
    vi.mocked(pluginsApi.uninstallPlugin).mockResolvedValue();
    vi.mocked(pluginsApi.enablePlugin).mockResolvedValue();
    vi.mocked(pluginsApi.disablePlugin).mockResolvedValue();
    vi.mocked(pluginsApi.upgradePluginFromCatalog).mockResolvedValue({
      pendingReapproval: false,
    });
  });

  afterEach(() => {
    cleanup();
  });

  it("ExtensionInstallDialog completes 1-step catalog install + auto_enable and shows Go to Configure", async () => {
    const onSuccess = vi.fn();
    render(
      <MemoryRouter initialEntries={["/console/plugins/catalog"]}>
        <Routes>
          <Route
            path="/console/plugins/catalog"
            element={
              <ExtensionInstallDialog
                open={true}
                onOpenChange={vi.fn()}
                mode="catalog"
                catalogEntry={{
                  id: "demo-plugin",
                  name: "Demo Plugin",
                  publisher: "urmail",
                  version: "1.0.0",
                  compatible: true,
                  scopes: ["mail:read"],
                  allowed_hosts: ["api.example.com"],
                }}
                onSuccess={onSuccess}
              />
            }
          />
        </Routes>
      </MemoryRouter>,
    );

    expect(screen.getByText("Demo Plugin")).toBeTruthy();
    expect(screen.getByText("mail:read")).toBeTruthy();
    expect(screen.getByText("api.example.com")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Install & Enable" }));
    fireEvent.click(screen.getByText("Verify Step-Up"));

    await waitFor(() => {
      expect(pluginsApi.installFromCatalog).toHaveBeenCalledWith(
        expect.objectContaining({
          id: "demo-plugin",
          version: "1.0.0",
          auto_enable: true,
          stepUpToken: "step-up-token-123",
        }),
      );
    });

    await waitFor(() => {
      expect(screen.getByText("Installation Complete")).toBeTruthy();
    });
    expect(
      screen.getByRole("button", { name: "Go to Configure" }),
    ).toBeTruthy();
    expect(onSuccess).toHaveBeenCalledWith({
      pluginId: "demo-plugin",
      enabled: true,
    });
  });

  it("PluginsInstalledPage supports Upgrade All, batch enable/disable, and safe uninstall with purgeData", async () => {
    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    render(
      <QueryClientProvider client={qc}>
        <MemoryRouter initialEntries={["/console/plugins"]}>
          <Routes>
            <Route path="/console/plugins" element={<PluginsInstalledPage />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>,
    );

    await waitFor(() => {
      expect(screen.getByText("Alpha Plugin")).toBeTruthy();
    });

    // Upgrade All (1) button is shown
    const upgradeAllBtn = screen.getByRole("button", {
      name: /Upgrade All \(1\)/,
    });
    fireEvent.click(upgradeAllBtn);
    fireEvent.click(screen.getByRole("button", { name: "Verify Step-Up" }));

    await waitFor(() => {
      expect(pluginsApi.upgradePluginFromCatalog).toHaveBeenCalledWith(
        "alpha-plugin",
        "step-up-token-123",
      );
    });

    // Enter batch mode, select Alpha Plugin and Batch Enable
    fireEvent.click(
      screen.getByRole("button", {
        name: /Batch Select|批量选择|console\.batch\.enter/,
      }),
    );
    const rowCheckboxes = screen.getAllByRole("checkbox", {
      name: /选择行|Select row|console\.table\.select_row/,
    });
    fireEvent.click(rowCheckboxes[0]);
    expect(screen.getByText(/已选 1 项|1 selected/)).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Batch Enable" }));
    fireEvent.click(screen.getByRole("button", { name: "Verify Step-Up" }));

    await waitFor(() => {
      expect(pluginsApi.enablePlugin).toHaveBeenCalledWith(
        "alpha-plugin",
        "step-up-token-123",
      );
    });

    // Safe Uninstall with purgeData checked
    fireEvent.keyDown(screen.getByTestId("plugin-actions-alpha-plugin"), {
      key: "Enter",
    });
    const deleteItem = await screen.findByRole("menuitem", { name: "Delete" });
    fireEvent.click(deleteItem);

    expect(
      screen.getByText(
        "Saved configuration, secrets, and user data are preserved by default (recoverable on reinstall).",
      ),
    ).toBeTruthy();

    const purgeCheckbox = screen.getByRole("checkbox", {
      name: /Also permanently delete all configuration and user data/,
    });
    fireEvent.click(purgeCheckbox);
    fireEvent.click(screen.getByRole("button", { name: "Confirm Uninstall" }));
    fireEvent.click(screen.getByRole("button", { name: "Verify Step-Up" }));

    await waitFor(() => {
      expect(pluginsApi.uninstallPlugin).toHaveBeenCalledWith(
        "alpha-plugin",
        "step-up-token-123",
        true,
      );
    });
  });

  it("PluginsInstalledPage offers a re-approval entry for a staged upgrade (pending_reapproval)", async () => {
    vi.mocked(pluginsApi.listCatalogUpdates).mockResolvedValue([]);
    vi.mocked(pluginsApi.listPlugins).mockResolvedValue({
      devMode: false,
      plugins: [
        {
          id: "staged-plugin",
          plugin_id: "staged-plugin",
          name: "Staged Plugin",
          version: "2.0.0",
          active_version: "1.0.0",
          staged_version: "2.0.0",
          enabled: true,
          status: "pending_reapproval",
          approved_by_operator: true,
          permission_diff: { added_host_capabilities: ["net:http@1"] },
          manifest: {
            id: "staged-plugin",
            name: "Staged Plugin",
            version: "1.0.0",
            scopes: [],
          },
        },
      ],
    } as never);
    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    render(
      <QueryClientProvider client={qc}>
        <MemoryRouter initialEntries={["/console/plugins"]}>
          <Routes>
            <Route path="/console/plugins" element={<PluginsInstalledPage />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>,
    );

    await waitFor(() => {
      expect(screen.getByText("Staged Plugin")).toBeTruthy();
    });
    expect(
      screen.getByRole("button", { name: "Approve & Restore" }),
    ).toBeTruthy();
  });

  it("PluginsGovernanceTabs renders shared 2-tab navigation with active state", () => {
    render(
      <MemoryRouter initialEntries={["/console/plugins/sources"]}>
        <PluginsGovernanceTabs active="sources" />
      </MemoryRouter>,
    );

    const sourcesTab = screen.getByRole("tab", {
      name: "Catalog Sources & Publishers",
    });
    const govTab = screen.getByRole("tab", {
      name: "Capabilities & Upgrade Preflight",
    });
    expect(sourcesTab.getAttribute("aria-selected")).toBe("true");
    expect(govTab.getAttribute("aria-selected")).toBe("false");
  });
});
