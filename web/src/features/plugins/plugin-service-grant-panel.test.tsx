import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiRequestError } from "@/lib/api/client";
import { PluginServiceGrantPanel } from "./plugin-service-grant-panel";
import * as platformApi from "./app-platform-api";
import type { ExtendedPluginRecord } from "./types";

const h = vi.hoisted(() => ({
  isSuperAdmin: true,
  toastError: vi.fn(),
  toastSuccess: vi.fn(),
  request: vi.fn(),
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
      opts && Object.keys(opts).length > 0
        ? `${key}|${JSON.stringify(opts)}`
        : key,
    i18n: { language: "en" },
  }),
}));

vi.mock("@/lib/api/client", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/api/client")>()),
  request: h.request,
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

vi.mock("./app-platform-api", async (importOriginal) => ({
  ...(await importOriginal<typeof platformApi>()),
  getServiceGrant: vi.fn(),
  putServiceGrant: vi.fn(),
  deleteServiceGrant: vi.fn(),
}));

const stepUpRequired = () =>
  new ApiRequestError(403, { error: { code: "STEP_UP_REQUIRED" } });
const forbidden = () =>
  new ApiRequestError(403, { error: { code: "FORBIDDEN" } });

const plugin = {
  id: "crm",
  plugin_id: "crm",
  enabled: true,
  approved_scopes: [
    "mail:read",
    "app:workspace.directory.read",
    "app:workspace.tasks.write",
  ],
  manifest: { id: "crm", name: "CRM", version: "1.0.0" },
} as unknown as ExtendedPluginRecord;

const existingGrant: platformApi.ServiceGrant = {
  range_kind: "domains",
  domain_ids: [7],
  department_ids: [],
  group_ids: [],
  allowed_scopes: ["app:workspace.tasks.write"],
  approved_by_user_id: 1,
  approved_at: "2026-12-11T08:00:00Z",
};

async function click(el: HTMLElement) {
  await act(async () => fireEvent.click(el));
}

describe("PluginServiceGrantPanel", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    h.isSuperAdmin = true;
    h.request.mockImplementation(async (path: string) => {
      if (path.startsWith("/api/v1/domains")) {
        return { domains: [{ id: 7, fqdn: "example.com" }] };
      }
      if (path.includes("departments")) {
        return { departments: [{ id: 3, name: "Sales" }] };
      }
      if (path.includes("groups")) return { groups: [] };
      return {};
    });
    vi.mocked(platformApi.getServiceGrant).mockResolvedValue(null);
    vi.mocked(platformApi.putServiceGrant).mockResolvedValue(existingGrant);
    vi.mocked(platformApi.deleteServiceGrant).mockResolvedValue();
  });

  afterEach(cleanup);

  it("shows the empty state and only approved organization scopes", async () => {
    render(<PluginServiceGrantPanel plugin={plugin} />);
    expect(await screen.findByTestId("service-grant-empty")).toBeTruthy();
    expect(platformApi.getServiceGrant).toHaveBeenCalledWith("crm");

    await click(screen.getByTestId("service-grant-edit-btn"));
    expect(screen.getByTestId("service-grant-editor")).toBeTruthy();
    // mail:read is not an organization scope; the other two are listed.
    expect(
      screen.getByTestId(
        "service-grant-scope-option-app:workspace.tasks.write",
      ),
    ).toBeTruthy();
    expect(
      screen.getByTestId(
        "service-grant-scope-option-app:workspace.directory.read",
      ),
    ).toBeTruthy();
    expect(screen.queryByText("mail:read")).toBeNull();
  });

  it("renders the current grant and highlights high-risk scopes", async () => {
    vi.mocked(platformApi.getServiceGrant).mockResolvedValue({
      ...existingGrant,
      allowed_scopes: [
        "app:workspace.tasks.write",
        "app:workspace.directory.read",
      ],
    });
    render(<PluginServiceGrantPanel plugin={plugin} />);
    const current = await screen.findByTestId("service-grant-current");
    expect(current.textContent).toContain(
      "page.plugins.service_grant.range_domains",
    );
    await waitFor(() => expect(current.textContent).toContain("example.com"));
    expect(current.textContent).toContain(
      "page.plugins.service_grant.high_risk_active",
    );
    // High-risk scope uses the warning badge; the read-only directory scope does not.
    expect(
      screen.getByTestId("service-grant-scope-app:workspace.tasks.write")
        .className,
    ).toContain("um-warning");
    expect(
      screen.getByTestId("service-grant-scope-app:workspace.directory.read")
        .className,
    ).not.toContain("um-warning");
  });

  it("creates a grant through Step-Up and warns about high-risk scopes", async () => {
    vi.mocked(platformApi.putServiceGrant)
      .mockRejectedValueOnce(stepUpRequired())
      .mockResolvedValueOnce(existingGrant);
    render(<PluginServiceGrantPanel plugin={plugin} />);
    await click(await screen.findByTestId("service-grant-edit-btn"));

    const save = screen.getByTestId(
      "service-grant-save-btn",
    ) as HTMLButtonElement;
    expect(save.disabled).toBe(true);

    await click(screen.getByTestId("service-grant-range-domains"));
    await click(await screen.findByTestId("service-grant-target-domains-7"));
    await click(
      screen.getByTestId(
        "service-grant-scope-option-app:workspace.tasks.write",
      ),
    );
    expect(
      screen.getByText(/page\.plugins\.service_grant\.high_risk_scoped/),
    ).toBeTruthy();
    expect(save.disabled).toBe(false);

    await click(save);
    await click(await screen.findByRole("button", { name: "Verify Step-Up" }));

    await waitFor(() =>
      expect(platformApi.putServiceGrant).toHaveBeenCalledTimes(2),
    );
    const body = {
      range_kind: "domains",
      domain_ids: [7],
      department_ids: [],
      group_ids: [],
      allowed_scopes: ["app:workspace.tasks.write"],
    };
    expect(vi.mocked(platformApi.putServiceGrant).mock.calls).toEqual([
      ["crm", body, undefined],
      ["crm", body, "tok-1"],
    ]);
    await waitFor(() => expect(h.toastSuccess).toHaveBeenCalledTimes(1));
    expect(await screen.findByTestId("service-grant-current")).toBeTruthy();
  });

  it("does not retry or report an error when Step-Up is cancelled", async () => {
    vi.mocked(platformApi.putServiceGrant).mockRejectedValue(stepUpRequired());
    render(<PluginServiceGrantPanel plugin={plugin} />);
    await click(await screen.findByTestId("service-grant-edit-btn"));
    await click(
      screen.getByTestId(
        "service-grant-scope-option-app:workspace.directory.read",
      ),
    );
    await click(screen.getByTestId("service-grant-save-btn"));
    await click(await screen.findByRole("button", { name: "Cancel Step-Up" }));

    expect(platformApi.putServiceGrant).toHaveBeenCalledTimes(1);
    expect(h.toastError).not.toHaveBeenCalled();
    expect(h.toastSuccess).not.toHaveBeenCalled();
    // The editor stays open so the admin can try again.
    expect(screen.getByTestId("service-grant-editor")).toBeTruthy();
  });

  it("reports the super-admin message on 403 FORBIDDEN without Step-Up", async () => {
    vi.mocked(platformApi.putServiceGrant).mockRejectedValue(forbidden());
    render(<PluginServiceGrantPanel plugin={plugin} />);
    await click(await screen.findByTestId("service-grant-edit-btn"));
    await click(
      screen.getByTestId(
        "service-grant-scope-option-app:workspace.directory.read",
      ),
    );
    await click(screen.getByTestId("service-grant-save-btn"));

    await waitFor(() => expect(h.toastError).toHaveBeenCalledTimes(1));
    expect(h.toastError).toHaveBeenCalledWith("error.SUPER_ADMIN_REQUIRED");
    expect(screen.queryByTestId("mock-step-up")).toBeNull();
  });

  it("revokes the grant after confirmation and Step-Up", async () => {
    vi.mocked(platformApi.getServiceGrant).mockResolvedValue(existingGrant);
    vi.mocked(platformApi.deleteServiceGrant)
      .mockRejectedValueOnce(stepUpRequired())
      .mockResolvedValueOnce();
    render(<PluginServiceGrantPanel plugin={plugin} />);
    await click(await screen.findByTestId("service-grant-revoke-btn"));
    await click(screen.getByTestId("service-grant-revoke-confirm"));
    await click(await screen.findByRole("button", { name: "Verify Step-Up" }));

    await waitFor(() =>
      expect(platformApi.deleteServiceGrant).toHaveBeenCalledTimes(2),
    );
    expect(vi.mocked(platformApi.deleteServiceGrant).mock.calls).toEqual([
      ["crm", undefined],
      ["crm", "tok-1"],
    ]);
    expect(await screen.findByTestId("service-grant-empty")).toBeTruthy();
    expect(h.toastSuccess).toHaveBeenCalledTimes(1);
  });

  it("is hidden and loads nothing for non-super admins", async () => {
    h.isSuperAdmin = false;
    const { container } = render(<PluginServiceGrantPanel plugin={plugin} />);
    expect(container.innerHTML).toBe("");
    expect(platformApi.getServiceGrant).not.toHaveBeenCalled();
    expect(h.request).not.toHaveBeenCalled();
  });

  it("shows an error state with retry when loading fails", async () => {
    vi.mocked(platformApi.getServiceGrant)
      .mockRejectedValueOnce(
        new ApiRequestError(500, { error: { code: "INTERNAL_ERROR" } }),
      )
      .mockResolvedValueOnce(null);
    render(<PluginServiceGrantPanel plugin={plugin} />);
    expect(await screen.findByRole("alert")).toBeTruthy();
    expect(screen.getByText("generic:INTERNAL_ERROR")).toBeTruthy();
    await click(screen.getByRole("button", { name: "action.retry" }));
    expect(await screen.findByTestId("service-grant-empty")).toBeTruthy();
    expect(platformApi.getServiceGrant).toHaveBeenCalledTimes(2);
  });

  it("explains when the app has no approved organization scopes", async () => {
    const bare = {
      ...plugin,
      approved_scopes: ["mail:read"],
    } as ExtendedPluginRecord;
    render(<PluginServiceGrantPanel plugin={bare} />);
    expect(
      await screen.findByText("page.plugins.service_grant.no_approved_scopes"),
    ).toBeTruthy();
    expect(
      (screen.getByTestId("service-grant-edit-btn") as HTMLButtonElement)
        .disabled,
    ).toBe(true);
  });
});
