import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { AdminsPage } from "./admins-page";

const mocks = vi.hoisted(() => ({
  request: vi.fn(),
  permissions: null as null | string[],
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
    hasPermission: (p: string) => {
      if (mocks.permissions !== null) {
        return mocks.permissions.includes(p);
      }
      return p === "admins:manage" ? mocks.canManage : true;
    },
  }),
}));

vi.mock("@/features/openplatform/sso-section", () => ({
  SsoSection: () => <div data-testid="sso-section">Mocked SsoSection</div>,
}));

vi.mock("@/lib/api/client", () => ({
  request: mocks.request,
}));

vi.mock("@/lib/api/use-api-error-message", () => ({
  useApiErrorMessage: () => (err: unknown) =>
    err instanceof Error ? err.message : "error",
}));

function renderAdmins(initialEntry = "/console/admins") {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={[initialEntry]}>
        <AdminsPage />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe("AdminsPage", () => {
  beforeEach(() => {
    mocks.canManage = true;
    mocks.permissions = null;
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
    renderAdmins();

    expect(screen.getByRole("heading", { name: "身份与权限" })).toBeTruthy();
    expect(
      screen.getByRole("tab", { name: "管理员与角色 (RBAC)" }),
    ).toBeTruthy();
    expect(screen.getByRole("tab", { name: "企业 SSO / LDAP" })).toBeTruthy();

    await waitFor(() => {
      expect(screen.getByText("super@example.test")).toBeTruthy();
    });
    expect(screen.getByText("ops@example.test")).toBeTruthy();
    expect(screen.getByText("限 1 个域名")).toBeTruthy();

    // Self (super admin, id=1) hides delete in action menu; ops admin (id=2) shows delete
    const actionMenuButtons = screen.getAllByRole("button", {
      name: "操作",
    });
    expect(actionMenuButtons).toHaveLength(2);

    // Open self (id=1) dropdown menu
    fireEvent.keyDown(actionMenuButtons[0], { key: "Enter" });
    await waitFor(() => {
      expect(screen.getByRole("menuitem", { name: "重置密码" })).toBeTruthy();
    });
    expect(screen.getByRole("menuitem", { name: "重置 MFA" })).toBeTruthy();
    expect(screen.getByRole("menuitem", { name: "吊销会话" })).toBeTruthy();
    expect(
      screen.queryByRole("menuitem", { name: "action.delete" }),
    ).toBeNull();

    // Close menu via Escape, then open ops admin (id=2) dropdown menu
    fireEvent.keyDown(document.activeElement ?? document, { key: "Escape" });
    await waitFor(() => {
      expect(screen.queryByRole("menuitem", { name: "重置密码" })).toBeNull();
    });

    fireEvent.keyDown(actionMenuButtons[1], { key: "Enter" });
    await waitFor(() => {
      expect(
        screen.getByRole("menuitem", { name: "action.delete" }),
      ).toBeTruthy();
    });
    expect(screen.queryByRole("menuitem", { name: "重置 MFA" })).toBeNull();
    fireEvent.keyDown(document.activeElement ?? document, { key: "Escape" });

    // Opening the editor drawer renders string-formatted permissions without crashing
    fireEvent.click(screen.getByRole("button", { name: "新增管理员" }));
    expect(screen.getByText("admins:manage")).toBeTruthy();
  });

  it("shows total admins from API and scopes page-computed stat cards when paginated", async () => {
    mocks.request.mockResolvedValueOnce({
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
          permissions: ["system:read"],
          domain_scope: "all",
          allowed_domain_ids: [],
          created_at: "2026-12-02T00:00:00Z",
        },
      ],
      total: 25,
      page: 1,
      page_size: 20,
      presets: [],
      permissions: [],
      domains: [],
    });

    renderAdmins();

    await waitFor(() => {
      expect(screen.getByText("25")).toBeTruthy();
    });
    expect(screen.getByText("2 / 2")).toBeTruthy();
    expect(screen.getAllByText("1 / 2")).toHaveLength(2);
    expect(screen.getAllByText("当前页统计")).toHaveLength(3);
    expect(screen.queryByText("至少保留 1 名活跃超管")).toBeNull();
  });

  it("includes appearance permissions in default permission groups", async () => {
    mocks.request.mockResolvedValueOnce({
      admins: [],
      presets: [],
      permissions: [],
      domains: [],
    });
    renderAdmins();

    await waitFor(() => {
      expect(screen.getByRole("button", { name: "新增管理员" })).toBeTruthy();
    });
    fireEvent.click(screen.getByRole("button", { name: "新增管理员" }));
    expect(screen.getByText("appearance:read")).toBeTruthy();
    expect(screen.getByText("appearance:write")).toBeTruthy();
  });

  it("switches to SSO / LDAP tab and defaults to sso when user only has sso permissions", async () => {
    renderAdmins();

    const ssoTab = screen.getByRole("tab", { name: "企业 SSO / LDAP" });
    fireEvent.click(ssoTab);

    expect(ssoTab.getAttribute("aria-selected")).toBe("true");
    expect(screen.getByTestId("sso-section")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "新增管理员" })).toBeNull();

    cleanup();
    mocks.request.mockClear();
    mocks.permissions = ["sso:read", "sso:write"];

    renderAdmins();

    expect(
      screen.queryByRole("tab", { name: "管理员与角色 (RBAC)" }),
    ).toBeNull();
    const ssoOnlyTab = screen.getByRole("tab", { name: "企业 SSO / LDAP" });
    expect(ssoOnlyTab.getAttribute("aria-selected")).toBe("true");
    expect(screen.getByTestId("sso-section")).toBeTruthy();
    expect(mocks.request).not.toHaveBeenCalled();
  });
});
