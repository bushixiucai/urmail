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
import { DashboardPage } from "./dashboard-page";

const authState = vi.hoisted(() => ({
  permissions: [] as string[],
  isSuperAdmin: true,
}));

const mockRequest = vi.hoisted(() => vi.fn());

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string, opts?: { defaultValue?: string; count?: number }) =>
      opts?.defaultValue ?? key,
    i18n: { language: "zh-CN" },
  }),
}));

vi.mock("@/app/auth-context", () => ({
  useOptionalAuth: () => ({
    hasPermission: (p: string) =>
      authState.isSuperAdmin || authState.permissions.includes(p),
    hasAnyPermission: (...perms: string[]) =>
      authState.isSuperAdmin ||
      perms.some((p) => authState.permissions.includes(p)),
  }),
}));

vi.mock("@/lib/api/client", () => ({
  request: mockRequest,
}));

vi.mock("@/lib/api/use-api-error-message", () => ({
  useApiErrorMessage: () => (err: unknown) =>
    err instanceof Error ? err.message : "REQUEST_FAILED",
}));

vi.mock("./deployment-setup-wizard", () => ({
  DeploymentSetupWizard: ({
    open,
    onOpenChange,
  }: {
    open: boolean;
    onOpenChange: (next: boolean) => void;
  }) =>
    open ? (
      <div role="dialog" aria-label="DeploymentSetupWizard">
        <span>部署预检向导已打开</span>
        <button type="button" onClick={() => onOpenChange(false)}>
          关闭向导
        </button>
      </div>
    ) : null,
}));

const baseOverview = {
  platform: {
    version: "1.2.0",
    mode: "production",
    quarantined: false,
    workers_held: false,
    db_ok: true,
    agent: {
      status: "synced" as const,
      desired_generation: "gen-abcdef1234",
      applied_generation: "gen-abcdef1234",
      ready: true,
      degraded: false,
    },
  },
  assets: {
    domains_total: 4,
    domains_active: 3,
    domains_pending: 1,
    domains_attention: 0,
    mailboxes_total: 18,
    mailboxes_active: 17,
    aliases_total: 6,
    admins_total: 2,
    storage_bytes_used: 2048,
    storage_measured_at: "2026-12-06T03:00:00Z",
  },
  health: {
    delivery_24h: {
      acceptance_rate: 0.985,
      terminal_recipients: 200,
      accepted_recipients: 197,
    },
    queue_depth: 3,
    certificates: {
      expiring_30d: 0,
      error_count: 0,
    },
    last_backup: {
      state: "succeeded",
    },
  },
  needs_setup: false,
  recent_audits: [
    {
      id: 101,
      action: "domain.create",
      target_type: "domain",
      target_id: "acme.example",
      created_at: "2026-12-06T02:00:00Z",
    },
  ],
};

function renderDashboard() {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>
        <DashboardPage />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe("DashboardPage", () => {
  beforeEach(() => {
    authState.isSuperAdmin = true;
    authState.permissions = [];
    window.localStorage.clear();
    mockRequest.mockReset();
  });

  afterEach(() => {
    cleanup();
  });

  it("renders Ops Command Center health strip, metrics, and recent audits for super_admin", async () => {
    mockRequest.mockResolvedValue(baseOverview);
    renderDashboard();

    expect(screen.getByRole("heading", { name: "运维态势中心" })).toBeTruthy();

    expect(await screen.findByText("v1.2.0")).toBeTruthy();
    expect(screen.getByText("gen-abcd")).toBeTruthy();
    expect(screen.getByText("98.5%")).toBeTruthy();
    expect(screen.getByText("succeeded")).toBeTruthy();
    expect(screen.getByText("domain.create")).toBeTruthy();
    expect(screen.getByText("管理员与权限")).toBeTruthy();
    expect(screen.getByText("系统设置与诊断")).toBeTruthy();
  });

  it("hides unauthorized sections based on RBAC permissions", async () => {
    authState.isSuperAdmin = false;
    authState.permissions = ["domains:read", "mailboxes:read", "aliases:read"];
    mockRequest.mockResolvedValue(baseOverview);

    renderDashboard();

    await screen.findByText("v1.2.0");

    // Authorized items visible
    expect(screen.getByText("绑定域名")).toBeTruthy();
    expect(screen.getByText("邮箱账号")).toBeTruthy();
    expect(screen.getByText("DNS 状态:")).toBeTruthy();

    // Unauthorized ops/admin/audit sections hidden
    expect(screen.queryByText("24h 投递接受率")).toBeNull();
    expect(screen.queryByText("管理员与权限")).toBeNull();
    expect(screen.queryByText("近期审计日志")).toBeNull();
    expect(screen.queryByText("TLS 证书:")).toBeNull();
    expect(screen.queryByText("投递队列:")).toBeNull();
    expect(screen.queryByText("最近备份:")).toBeNull();
    expect(screen.queryByText("系统设置与诊断")).toBeNull();
  });

  it("displays degraded agent status and domains attention warning alert", async () => {
    mockRequest.mockResolvedValue({
      ...baseOverview,
      platform: {
        ...baseOverview.platform,
        agent: {
          status: "degraded",
          ready: false,
          degraded: true,
        },
      },
      assets: {
        ...baseOverview.assets,
        domains_attention: 2,
      },
    });

    renderDashboard();

    expect(await screen.findByText("degraded")).toBeTruthy();
    expect(screen.getByText("2 项异常")).toBeTruthy();
    expect(screen.getByText("存在需要处理的域名 DNS 异常")).toBeTruthy();
    expect(screen.getByRole("link", { name: "前往核查" })).toBeTruthy();
  });

  it("toggles onboarding wizard and supports skipping setup banner", async () => {
    mockRequest.mockResolvedValue({
      ...baseOverview,
      assets: {
        ...baseOverview.assets,
        domains_total: 0,
        domains_active: 0,
        mailboxes_total: 0,
      },
      needs_setup: true,
    });

    renderDashboard();

    expect(await screen.findByText("新部署初始化向导")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "启动配置向导" }));
    expect(
      screen.getByRole("dialog", { name: "DeploymentSetupWizard" }),
    ).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "关闭向导" }));
    await waitFor(() => {
      expect(
        screen.queryByRole("dialog", { name: "DeploymentSetupWizard" }),
      ).toBeNull();
    });

    fireEvent.click(screen.getByRole("button", { name: "暂跳过" }));
    expect(screen.getByText("快速开始指南")).toBeTruthy();
    expect(window.localStorage.getItem("urmail_setup_wizard_skipped")).toBe(
      "1",
    );
  });
});
