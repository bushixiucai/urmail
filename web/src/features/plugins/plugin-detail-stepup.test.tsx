import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiRequestError } from "@/lib/api/client";
import { PluginDetailPage } from "./plugin-detail-page";
import * as pluginsApi from "./api";

const h = vi.hoisted(() => ({
  isSuperAdmin: true,
  toastError: vi.fn(),
  toastSuccess: vi.fn(),
}));

vi.mock("@/app/auth-context", () => ({
  useOptionalAuth: () => ({
    isAuthenticated: true,
    isAdmin: true,
    isSuperAdmin: h.isSuperAdmin,
    hasPermission: () => true,
  }),
}));

vi.mock("@/components/ui/toast", () => ({
  toast: Object.assign(vi.fn(), {
    success: h.toastSuccess,
    error: h.toastError,
    warning: vi.fn(),
  }),
}));

vi.mock("@/lib/api/use-api-error-message", () => ({
  useApiErrorMessage: () => (err: unknown) =>
    `generic:${(err as { code?: string }).code ?? "unknown"}`,
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string, opts?: Record<string, unknown>) =>
      typeof opts?.defaultValue === "string"
        ? opts.defaultValue.replace(/\{\{(\w+)\}\}/g, (_, k) =>
            String(opts[k] ?? ""),
          )
        : key,
    i18n: { language: "en" },
  }),
}));

vi.mock("@/features/openplatform/plugin-visibility-panel", () => ({
  PluginVisibilityPanel: () => null,
}));

// Mirrors the real dialog: close first, then report the token.
vi.mock("@/features/openplatform/step-up-dialog", () => ({
  StepUpDialog: ({
    open,
    onOpenChange,
    onVerified,
  }: {
    open: boolean;
    onOpenChange: (open: boolean) => void;
    onVerified: (token: string) => void;
  }) =>
    open ? (
      <div data-testid="mock-step-up">
        <button
          type="button"
          onClick={() => {
            onOpenChange(false);
            onVerified("tok-1");
          }}
        >
          Verify Step-Up
        </button>
        <button type="button" onClick={() => onOpenChange(false)}>
          Cancel Step-Up
        </button>
      </div>
    ) : null,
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
    setPluginAutoUpdate: vi.fn(),
    setPluginDomainScope: vi.fn(),
    rollbackPlugin: vi.fn(),
    restorePlugin: vi.fn(),
  };
});

const stepUpRequired = () =>
  new ApiRequestError(401, { error: { code: "STEP_UP_REQUIRED" } });
const forbidden = () =>
  new ApiRequestError(403, { error: { code: "FORBIDDEN" } });
const reapprovalRequired = () =>
  new ApiRequestError(400, { error: { code: "REAPPROVAL_REQUIRED" } });

function renderPage(tab: string) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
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

async function clickButton(name: string) {
  const button = await screen.findByRole("button", { name });
  await act(async () => fireEvent.click(button));
}

async function clickStepUp(name: "Verify Step-Up" | "Cancel Step-Up") {
  await act(async () =>
    fireEvent.click(await screen.findByRole("button", { name })),
  );
}

describe("PluginDetailPage Step-Up for super-admin lifecycle operations", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    h.isSuperAdmin = true;
    vi.mocked(pluginsApi.listPlugins).mockResolvedValue({
      devMode: false,
      plugins: [
        {
          id: "demo",
          plugin_id: "demo",
          version: "1.0.0",
          active_version: "1.0.0",
          enabled: true,
          status: "running",
          approved_by_operator: true,
          auto_update: false,
          domain_scope: "all",
          manifest: { id: "demo", name: "Demo", version: "1.0.0" },
        },
      ],
    } as never);
    vi.mocked(pluginsApi.listCatalogUpdates).mockResolvedValue([]);
    vi.mocked(pluginsApi.getPluginConfig).mockResolvedValue({
      config: {},
      configured_secrets: {},
    });
    vi.mocked(pluginsApi.listDomains).mockResolvedValue([]);
    vi.mocked(pluginsApi.listPluginPackages).mockResolvedValue([
      {
        plugin_id: "demo",
        version: "1.0.0",
        digest: "sha256:cur",
        installed_at: "2026-12-01T00:00:00Z",
      },
      {
        plugin_id: "demo",
        version: "0.9.0",
        digest: "sha256:old",
        installed_at: "2026-11-01T00:00:00Z",
      },
    ] as never);
    vi.mocked(pluginsApi.setPluginAutoUpdate).mockResolvedValue();
    vi.mocked(pluginsApi.setPluginDomainScope).mockResolvedValue();
    vi.mocked(pluginsApi.rollbackPlugin).mockResolvedValue();
    vi.mocked(pluginsApi.restorePlugin).mockResolvedValue();
  });

  afterEach(cleanup);

  describe("rollback", () => {
    it("retries exactly once with the Step-Up token", async () => {
      vi.mocked(pluginsApi.rollbackPlugin)
        .mockRejectedValueOnce(stepUpRequired())
        .mockResolvedValueOnce();
      renderPage("versions");
      await clickButton("Rollback");
      expect(screen.getByTestId("mock-step-up")).toBeTruthy();
      await clickStepUp("Verify Step-Up");

      await waitFor(() =>
        expect(pluginsApi.rollbackPlugin).toHaveBeenCalledTimes(2),
      );
      expect(vi.mocked(pluginsApi.rollbackPlugin).mock.calls).toEqual([
        ["demo", "0.9.0", undefined],
        ["demo", "0.9.0", "tok-1"],
      ]);
      expect(h.toastSuccess).toHaveBeenCalledTimes(1);
    });

    it("does not retry (or report an error) when Step-Up is cancelled", async () => {
      vi.mocked(pluginsApi.rollbackPlugin).mockRejectedValue(stepUpRequired());
      renderPage("versions");
      await clickButton("Rollback");
      await clickStepUp("Cancel Step-Up");

      expect(pluginsApi.rollbackPlugin).toHaveBeenCalledTimes(1);
      expect(h.toastError).not.toHaveBeenCalled();
      expect(h.toastSuccess).not.toHaveBeenCalled();
    });

    it("stops after one retry when Step-Up is demanded again", async () => {
      vi.mocked(pluginsApi.rollbackPlugin).mockRejectedValue(stepUpRequired());
      renderPage("versions");
      await clickButton("Rollback");
      await clickStepUp("Verify Step-Up");

      await waitFor(() => expect(h.toastError).toHaveBeenCalledTimes(1));
      expect(pluginsApi.rollbackPlugin).toHaveBeenCalledTimes(2);
      expect(screen.queryByTestId("mock-step-up")).toBeNull();
    });

    it("403 FORBIDDEN shows the super-admin message without Step-Up", async () => {
      vi.mocked(pluginsApi.rollbackPlugin).mockRejectedValue(forbidden());
      renderPage("versions");
      await clickButton("Rollback");

      await waitFor(() => expect(h.toastError).toHaveBeenCalledTimes(1));
      expect(h.toastError).toHaveBeenCalledWith("error.SUPER_ADMIN_REQUIRED");
      expect(screen.queryByTestId("mock-step-up")).toBeNull();
      expect(pluginsApi.rollbackPlugin).toHaveBeenCalledTimes(1);
    });
  });

  describe("domain scope", () => {
    it("retries once with the Step-Up token", async () => {
      vi.mocked(pluginsApi.setPluginDomainScope)
        .mockRejectedValueOnce(stepUpRequired())
        .mockResolvedValueOnce();
      renderPage("access");
      await clickButton("Save Domain Scope");
      await clickStepUp("Verify Step-Up");

      await waitFor(() =>
        expect(pluginsApi.setPluginDomainScope).toHaveBeenCalledTimes(2),
      );
      expect(vi.mocked(pluginsApi.setPluginDomainScope).mock.calls).toEqual([
        ["demo", "all", [], undefined],
        ["demo", "all", [], "tok-1"],
      ]);
      expect(h.toastSuccess).toHaveBeenCalledTimes(1);
    });

    it("cancelling Step-Up leaves the server untouched", async () => {
      vi.mocked(pluginsApi.setPluginDomainScope).mockRejectedValue(
        stepUpRequired(),
      );
      renderPage("access");
      await clickButton("Save Domain Scope");
      await clickStepUp("Cancel Step-Up");

      expect(pluginsApi.setPluginDomainScope).toHaveBeenCalledTimes(1);
      expect(h.toastError).not.toHaveBeenCalled();
    });

    it("403 FORBIDDEN shows the super-admin message without Step-Up", async () => {
      vi.mocked(pluginsApi.setPluginDomainScope).mockRejectedValue(forbidden());
      renderPage("access");
      await clickButton("Save Domain Scope");

      await waitFor(() => expect(h.toastError).toHaveBeenCalledTimes(1));
      expect(h.toastError).toHaveBeenCalledWith("error.SUPER_ADMIN_REQUIRED");
      expect(screen.queryByTestId("mock-step-up")).toBeNull();
    });
  });

  describe("auto-update", () => {
    async function toggle() {
      renderPage("overview");
      // [0] = enable plugin, [1] = auto-update
      const switches = await screen.findAllByRole("switch");
      await act(async () => fireEvent.click(switches[1]));
    }

    it("retries once with the Step-Up token", async () => {
      vi.mocked(pluginsApi.setPluginAutoUpdate)
        .mockRejectedValueOnce(stepUpRequired())
        .mockResolvedValueOnce();
      await toggle();
      await clickStepUp("Verify Step-Up");

      await waitFor(() =>
        expect(pluginsApi.setPluginAutoUpdate).toHaveBeenCalledTimes(2),
      );
      expect(vi.mocked(pluginsApi.setPluginAutoUpdate).mock.calls).toEqual([
        ["demo", true, undefined],
        ["demo", true, "tok-1"],
      ]);
    });

    it("cancelling Step-Up does not retry", async () => {
      vi.mocked(pluginsApi.setPluginAutoUpdate).mockRejectedValue(
        stepUpRequired(),
      );
      await toggle();
      await clickStepUp("Cancel Step-Up");

      expect(pluginsApi.setPluginAutoUpdate).toHaveBeenCalledTimes(1);
      expect(h.toastError).not.toHaveBeenCalled();
    });

    it("403 FORBIDDEN shows the super-admin message without Step-Up", async () => {
      vi.mocked(pluginsApi.setPluginAutoUpdate).mockRejectedValue(forbidden());
      await toggle();

      await waitFor(() => expect(h.toastError).toHaveBeenCalledTimes(1));
      expect(h.toastError).toHaveBeenCalledWith("error.SUPER_ADMIN_REQUIRED");
      expect(screen.queryByTestId("mock-step-up")).toBeNull();
    });
  });

  describe("restore / re-approval", () => {
    it("REAPPROVAL_REQUIRED on a plain restore asks for explicit confirmation, then sends approve_expanded with Step-Up", async () => {
      vi.mocked(pluginsApi.listPlugins).mockResolvedValue({
        devMode: false,
        plugins: [
          {
            id: "demo",
            plugin_id: "demo",
            version: "1.0.0",
            active_version: "1.0.0",
            enabled: false,
            status: "disabled_incompatible",
            approved_by_operator: true,
            incompatible_reason: { failed_contracts: [] },
            was_enabled_before_incompat: true,
            manifest: { id: "demo", name: "Demo", version: "1.0.0" },
          },
        ],
      } as never);
      vi.mocked(pluginsApi.restorePlugin)
        .mockRejectedValueOnce(reapprovalRequired())
        .mockRejectedValueOnce(stepUpRequired())
        .mockResolvedValueOnce();
      renderPage("overview");
      await clickButton("Restore");

      expect(h.toastError).not.toHaveBeenCalled();
      const proceed = await screen.findByRole("button", {
        name: "page.open_platform.plugins.reapproval_proceed",
      });
      expect((proceed as HTMLButtonElement).disabled).toBe(true);
      fireEvent.click(screen.getByRole("checkbox"));
      await act(async () => fireEvent.click(proceed));
      await clickStepUp("Verify Step-Up");

      await waitFor(() =>
        expect(pluginsApi.restorePlugin).toHaveBeenCalledTimes(3),
      );
      expect(vi.mocked(pluginsApi.restorePlugin).mock.calls).toEqual([
        ["demo", { approveExpanded: false, stepUpToken: undefined }],
        ["demo", { approveExpanded: true, stepUpToken: undefined }],
        ["demo", { approveExpanded: true, stepUpToken: "tok-1" }],
      ]);
    });

    it("a plugin with a permission diff is only restored after the explicit confirmation; cancelling Step-Up stops", async () => {
      vi.mocked(pluginsApi.listPlugins).mockResolvedValue({
        devMode: false,
        plugins: [
          {
            id: "demo",
            plugin_id: "demo",
            version: "1.0.0",
            enabled: false,
            status: "pending_reapproval",
            approved_by_operator: true,
            permission_diff: { added_scopes: ["mail:send"] },
            manifest: { id: "demo", name: "Demo", version: "1.0.0" },
          },
        ],
      } as never);
      vi.mocked(pluginsApi.restorePlugin).mockRejectedValue(stepUpRequired());
      renderPage("versions");
      await clickButton("Approve & Restore");

      expect(pluginsApi.restorePlugin).not.toHaveBeenCalled();
      expect(screen.getByText("mail:send", { selector: "div" })).toBeTruthy();
      fireEvent.click(screen.getByRole("checkbox"));
      await clickButton("page.open_platform.plugins.reapproval_proceed");
      await clickStepUp("Cancel Step-Up");

      expect(pluginsApi.restorePlugin).toHaveBeenCalledTimes(1);
      expect(pluginsApi.restorePlugin).toHaveBeenCalledWith("demo", {
        approveExpanded: true,
        stepUpToken: undefined,
      });
      expect(h.toastError).not.toHaveBeenCalled();
    });
  });

  it("disables the super-admin-only controls with a hint for a non-super admin", async () => {
    h.isSuperAdmin = false;
    renderPage("versions");
    const rollback = await screen.findByRole("button", { name: "Rollback" });
    expect((rollback as HTMLButtonElement).disabled).toBe(true);
    expect(
      document.querySelector('span[title="error.SUPER_ADMIN_REQUIRED"]'),
    ).not.toBeNull();
    fireEvent.click(rollback);
    expect(pluginsApi.rollbackPlugin).not.toHaveBeenCalled();
  });
});
