import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { AdminsPage } from "./admins-page";

const mocks = vi.hoisted(() => ({
  request: vi.fn(),
  canManage: true,
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string, opts?: { defaultValue?: string }) =>
      opts?.defaultValue ?? key,
  }),
}));

vi.mock("@/app/auth-context", () => ({
  useAuth: () => ({
    user: {
      id: 1,
      email: "super@example.test",
      display_name: "Super",
      locale: "zh-CN",
    },
    hasPermission: (p: string) =>
      p === "admins:manage" ? mocks.canManage : true,
  }),
}));

vi.mock("@/lib/api/client", () => ({
  request: mocks.request,
}));

vi.mock("@/lib/api/use-api-error-message", () => ({
  useApiErrorMessage: () => (err: unknown) =>
    err instanceof Error ? err.message : "error",
}));

describe("AdminsPage", () => {
  beforeEach(() => {
    mocks.canManage = true;
    mocks.request.mockResolvedValue({
      admins: [
        {
          id: 1,
          email: "super@example.test",
          display_name: "Super Admin",
          status: "active",
          mfa_enabled: true,
          role_preset: "super_admin",
          is_super_admin: true,
          permissions: [],
          domain_scope: "all",
          allowed_domain_ids: [],
          created_at: "2026-12-01T00:00:00Z",
        },
        {
          id: 2,
          email: "ops@example.test",
          display_name: "Ops Admin",
          status: "active",
          mfa_enabled: false,
          role_preset: "ops_admin",
          is_super_admin: false,
          permissions: ["system:read", "system:manage", "monitoring:read"],
          domain_scope: "selected",
          allowed_domain_ids: [10],
          created_at: "2026-12-02T00:00:00Z",
        },
      ],
      presets: [],
      permissions: [
        "domains:read",
        "domains:write",
        "admins:read",
        "admins:manage",
      ],
      domains: [{ id: 10, fqdn: "example.test", status: "active" }],
    });
  });

  afterEach(() => {
    cleanup();
    mocks.request.mockReset();
  });

  it("renders admin summary cards, list, and protects self/last super admin from deletion", async () => {
    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    render(
      <QueryClientProvider client={qc}>
        <AdminsPage />
      </QueryClientProvider>,
    );

    await waitFor(() => {
      expect(screen.getByText("super@example.test")).toBeTruthy();
    });
    expect(screen.getByText("ops@example.test")).toBeTruthy();
    expect(screen.getByText("限 1 个域名")).toBeTruthy();

    // Self (super admin, id=1) hides delete button; ops admin (id=2) shows delete button
    const deleteButtons = screen.getAllByRole("button", {
      name: "action.delete",
    });
    expect(deleteButtons).toHaveLength(1);
    expect((deleteButtons[0] as HTMLButtonElement).disabled).toBe(false);

    // Opening the editor drawer renders string-formatted permissions without crashing
    fireEvent.click(screen.getByRole("button", { name: "新增管理员" }));
    expect(screen.getByText("admins:manage")).toBeTruthy();
  });

  it("includes appearance permissions in default permission groups", async () => {
    mocks.request.mockResolvedValueOnce({
      admins: [],
      presets: [],
      permissions: [],
      domains: [],
    });
    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    render(
      <QueryClientProvider client={qc}>
        <AdminsPage />
      </QueryClientProvider>,
    );

    await waitFor(() => {
      expect(screen.getByRole("button", { name: "新增管理员" })).toBeTruthy();
    });
    fireEvent.click(screen.getByRole("button", { name: "新增管理员" }));
    expect(screen.getByText("appearance:read")).toBeTruthy();
    expect(screen.getByText("appearance:write")).toBeTruthy();
  });
});
