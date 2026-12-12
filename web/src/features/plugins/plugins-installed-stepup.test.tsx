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
import { PluginsInstalledPage } from "./plugins-installed-page";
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
    listSafeMode: vi.fn(),
    listCatalogUpdates: vi.fn(),
    setPluginAutoUpdate: vi.fn(),
    restorePlugin: vi.fn(),
  };
});

const stepUpRequired = () =>
  new ApiRequestError(401, { error: { code: "STEP_UP_REQUIRED" } });
const forbidden = () =>
  new ApiRequestError(403, { error: { code: "FORBIDDEN" } });
const reapprovalRequired = () =>
  new ApiRequestError(400, { error: { code: "REAPPROVAL_REQUIRED" } });

function renderPage() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={["/console/plugins"]}>
        <Routes>
          <Route path="/console/plugins" element={<PluginsInstalledPage />} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

const AUTO_UPDATE = "page.open_platform.plugins.auto_update";

describe("PluginsInstalledPage Step-Up for super-admin lifecycle operations", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    h.isSuperAdmin = true;
    vi.mocked(pluginsApi.listSafeMode).mockResolvedValue([]);
    vi.mocked(pluginsApi.listCatalogUpdates).mockResolvedValue([]);
    vi.mocked(pluginsApi.listPlugins).mockResolvedValue({
      devMode: false,
      plugins: [
        {
          id: "alpha",
          plugin_id: "alpha",
          name: "Alpha",
          version: "1.0.0",
          enabled: false,
          status: "disabled_incompatible",
          approved_by_operator: true,
          auto_update: false,
          last_error: "core too old",
          was_enabled_before_incompat: true,
          manifest: { id: "alpha", name: "Alpha", version: "1.0.0" },
        },
      ],
    } as never);
    vi.mocked(pluginsApi.setPluginAutoUpdate).mockResolvedValue();
    vi.mocked(pluginsApi.restorePlugin).mockResolvedValue();
  });

  afterEach(cleanup);

  async function toggleAutoUpdate() {
    renderPage();
    const sw = await screen.findByRole("switch", { name: AUTO_UPDATE });
    await act(async () => fireEvent.click(sw));
  }

  it("auto-update: prompts on 401 STEP_UP_REQUIRED and retries exactly once with the token", async () => {
    vi.mocked(pluginsApi.setPluginAutoUpdate)
      .mockRejectedValueOnce(stepUpRequired())
      .mockResolvedValueOnce();
    await toggleAutoUpdate();

    expect(screen.getByTestId("mock-step-up")).toBeTruthy();
    expect(pluginsApi.setPluginAutoUpdate).toHaveBeenCalledTimes(1);

    await act(async () =>
      fireEvent.click(screen.getByRole("button", { name: "Verify Step-Up" })),
    );

    await waitFor(() => {
      expect(pluginsApi.setPluginAutoUpdate).toHaveBeenCalledTimes(2);
    });
    expect(vi.mocked(pluginsApi.setPluginAutoUpdate).mock.calls).toEqual([
      ["alpha", true, undefined],
      ["alpha", true, "tok-1"],
    ]);
    expect(h.toastSuccess).toHaveBeenCalledTimes(1);
    expect(h.toastError).not.toHaveBeenCalled();
  });

  it("auto-update: cancelling the Step-Up dialog stops without retry or error", async () => {
    vi.mocked(pluginsApi.setPluginAutoUpdate).mockRejectedValue(
      stepUpRequired(),
    );
    await toggleAutoUpdate();

    await act(async () =>
      fireEvent.click(screen.getByRole("button", { name: "Cancel Step-Up" })),
    );

    expect(pluginsApi.setPluginAutoUpdate).toHaveBeenCalledTimes(1);
    expect(h.toastError).not.toHaveBeenCalled();
    expect(h.toastSuccess).not.toHaveBeenCalled();
    expect(screen.queryByTestId("mock-step-up")).toBeNull();
  });

  it("auto-update: a second STEP_UP_REQUIRED after the retry is reported, not retried again", async () => {
    vi.mocked(pluginsApi.setPluginAutoUpdate).mockRejectedValue(
      stepUpRequired(),
    );
    await toggleAutoUpdate();
    await act(async () =>
      fireEvent.click(screen.getByRole("button", { name: "Verify Step-Up" })),
    );

    await waitFor(() => expect(h.toastError).toHaveBeenCalledTimes(1));
    expect(pluginsApi.setPluginAutoUpdate).toHaveBeenCalledTimes(2);
    expect(screen.queryByTestId("mock-step-up")).toBeNull();
  });

  it("auto-update: 403 FORBIDDEN shows the super-admin message and never opens Step-Up", async () => {
    vi.mocked(pluginsApi.setPluginAutoUpdate).mockRejectedValue(forbidden());
    await toggleAutoUpdate();

    await waitFor(() => expect(h.toastError).toHaveBeenCalledTimes(1));
    expect(h.toastError).toHaveBeenCalledWith("error.SUPER_ADMIN_REQUIRED");
    expect(pluginsApi.setPluginAutoUpdate).toHaveBeenCalledTimes(1);
    expect(screen.queryByTestId("mock-step-up")).toBeNull();
  });

  it("restore: Step-Up is requested only when the backend asks, then retried once", async () => {
    vi.mocked(pluginsApi.restorePlugin)
      .mockRejectedValueOnce(stepUpRequired())
      .mockResolvedValueOnce();
    renderPage();
    const restore = await screen.findByRole("button", { name: "Restore" });
    await act(async () => fireEvent.click(restore));

    expect(screen.getByTestId("mock-step-up")).toBeTruthy();
    await act(async () =>
      fireEvent.click(screen.getByRole("button", { name: "Verify Step-Up" })),
    );

    await waitFor(() =>
      expect(pluginsApi.restorePlugin).toHaveBeenCalledTimes(2),
    );
    expect(vi.mocked(pluginsApi.restorePlugin).mock.calls).toEqual([
      ["alpha", { approveExpanded: false, stepUpToken: undefined }],
      ["alpha", { approveExpanded: false, stepUpToken: "tok-1" }],
    ]);
    expect(h.toastSuccess).toHaveBeenCalledTimes(1);
  });

  it("restore: cancelling Step-Up does not retry", async () => {
    vi.mocked(pluginsApi.restorePlugin).mockRejectedValue(stepUpRequired());
    renderPage();
    const restore = await screen.findByRole("button", { name: "Restore" });
    await act(async () => fireEvent.click(restore));
    await act(async () =>
      fireEvent.click(screen.getByRole("button", { name: "Cancel Step-Up" })),
    );

    expect(pluginsApi.restorePlugin).toHaveBeenCalledTimes(1);
    expect(h.toastError).not.toHaveBeenCalled();
  });

  it("restore: 403 FORBIDDEN shows the super-admin message without Step-Up", async () => {
    vi.mocked(pluginsApi.restorePlugin).mockRejectedValue(forbidden());
    renderPage();
    const restore = await screen.findByRole("button", { name: "Restore" });
    await act(async () => fireEvent.click(restore));

    await waitFor(() => expect(h.toastError).toHaveBeenCalledTimes(1));
    expect(h.toastError).toHaveBeenCalledWith("error.SUPER_ADMIN_REQUIRED");
    expect(screen.queryByTestId("mock-step-up")).toBeNull();
  });

  it("restore: REAPPROVAL_REQUIRED opens an explicit confirmation, then restores with approve_expanded + Step-Up", async () => {
    vi.mocked(pluginsApi.restorePlugin)
      .mockRejectedValueOnce(reapprovalRequired())
      .mockRejectedValueOnce(stepUpRequired())
      .mockResolvedValueOnce();
    renderPage();
    const restore = await screen.findByRole("button", { name: "Restore" });
    await act(async () => fireEvent.click(restore));

    // The 400 is not surfaced as an error: it asks for confirmation.
    expect(h.toastError).not.toHaveBeenCalled();
    const proceed = await screen.findByRole("button", {
      name: "page.open_platform.plugins.reapproval_proceed",
    });
    expect((proceed as HTMLButtonElement).disabled).toBe(true);
    expect(pluginsApi.restorePlugin).toHaveBeenCalledTimes(1);

    fireEvent.click(screen.getByRole("checkbox"));
    expect((proceed as HTMLButtonElement).disabled).toBe(false);
    await act(async () => fireEvent.click(proceed));

    // Step-Up dialog is asked for once the confirmed restore is rejected.
    await screen.findByTestId("mock-step-up");
    await act(async () =>
      fireEvent.click(screen.getByRole("button", { name: "Verify Step-Up" })),
    );

    await waitFor(() =>
      expect(pluginsApi.restorePlugin).toHaveBeenCalledTimes(3),
    );
    expect(vi.mocked(pluginsApi.restorePlugin).mock.calls).toEqual([
      ["alpha", { approveExpanded: false, stepUpToken: undefined }],
      ["alpha", { approveExpanded: true, stepUpToken: undefined }],
      ["alpha", { approveExpanded: true, stepUpToken: "tok-1" }],
    ]);
    expect(h.toastSuccess).toHaveBeenCalledTimes(1);
  });

  it("restore: a pending re-approval plugin never restores without the explicit confirmation", async () => {
    vi.mocked(pluginsApi.listPlugins).mockResolvedValue({
      devMode: false,
      plugins: [
        {
          id: "alpha",
          plugin_id: "alpha",
          version: "1.0.0",
          enabled: false,
          status: "pending_reapproval",
          approved_by_operator: true,
          last_error: "needs review",
          was_enabled_before_incompat: true,
          permission_diff: { added_scopes: ["mail:send"] },
          manifest: { id: "alpha", name: "Alpha", version: "1.0.0" },
        },
      ],
    } as never);
    renderPage();
    const restore = await screen.findByRole("button", { name: "Restore" });
    await act(async () => fireEvent.click(restore));

    expect(pluginsApi.restorePlugin).not.toHaveBeenCalled();
    expect(screen.getByText("mail:send")).toBeTruthy();
    expect(
      (
        screen.getByRole("button", {
          name: "page.open_platform.plugins.reapproval_proceed",
        }) as HTMLButtonElement
      ).disabled,
    ).toBe(true);
  });

  it("disables the super-admin-only controls with a hint for a non-super admin", async () => {
    h.isSuperAdmin = false;
    renderPage();
    const sw = await screen.findByRole("switch", { name: AUTO_UPDATE });
    expect((sw as HTMLButtonElement).disabled).toBe(true);
    expect(
      (screen.getByRole("button", { name: "Restore" }) as HTMLButtonElement)
        .disabled,
    ).toBe(true);

    fireEvent.keyDown(screen.getByTestId("plugin-actions-alpha"), {
      key: "Enter",
    });
    const enableItem = await screen.findByRole("menuitem", { name: "Enable" });
    const deleteItem = screen.getByRole("menuitem", { name: "Delete" });
    expect(enableItem.getAttribute("aria-disabled")).toBe("true");
    expect(deleteItem.getAttribute("aria-disabled")).toBe("true");
    expect(
      document.querySelector('span[title="error.SUPER_ADMIN_REQUIRED"]'),
    ).not.toBeNull();

    fireEvent.click(sw);
    expect(pluginsApi.setPluginAutoUpdate).not.toHaveBeenCalled();
  });
});
