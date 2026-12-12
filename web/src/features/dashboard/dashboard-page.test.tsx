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
    expect(screen.getByText("核心运行")).toBeTruthy();
    expect(screen.getByText("邮件投递")).toBeTruthy();
    expect(screen.getByText("安全与解析")).toBeTruthy();
    expect(screen.getByText("容灾备份")).toBeTruthy();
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
    expect(screen.getByText("DNS 状态")).toBeTruthy();

    // Unauthorized ops/admin/audit sections hidden
    expect(screen.queryByText("24h 投递接受率")).toBeNull();
    expect(screen.queryByText("近期审计日志")).toBeNull();
    expect(screen.queryByText("TLS 证书")).toBeNull();
    expect(screen.queryByText("投递队列")).toBeNull();
    expect(screen.queryByText("最近备份")).toBeNull();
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

  it("renders out-of-box setup checklist and supports dismissing setup banner", async () => {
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

    expect(await screen.findByText("开箱配置检查清单")).toBeTruthy();
    expect(
      screen
        .getByRole("link", { name: "4. 配置备份与插件（可选）" })
        .getAttribute("href"),
    ).toBe("/console/backup");

    fireEvent.click(screen.getByRole("button", { name: "暂隐藏" }));
    await waitFor(() => {
      expect(
        screen.getByRole("button", { name: "开箱配置检查清单" }),
      ).toBeTruthy();
    });
    expect(window.localStorage.getItem("urmail_setup_wizard_skipped")).toBe(
      "1",
    );
  });

  it("renders system health strip, core assets 2x2 summary, and quick actions with links", async () => {
    mockRequest.mockResolvedValue(baseOverview);
    renderDashboard();

    await screen.findByText("v1.2.0");

    // Health strip items
    const healthStrip = screen.getByLabelText("系统健康状态栏");
    expect(healthStrip).toBeTruthy();
    expect(screen.getByText("数据库")).toBeTruthy();
    expect(screen.getByText("3")).toBeTruthy(); // queue_depth

    // Core Assets 2x2 Summary
    expect(screen.getByText("3 / 4")).toBeTruthy();
    expect(screen.getByText("17 / 18")).toBeTruthy();
    expect(screen.getByText("6")).toBeTruthy();

    // Quick Actions links (4 highest-frequency actions)
    expect(
      screen.getByRole("link", { name: "添加域名" }).getAttribute("href"),
    ).toBe("/console/domains");
    expect(
      screen.getByRole("link", { name: "创建邮箱" }).getAttribute("href"),
    ).toBe("/console/mailboxes");
    expect(
      screen.getByRole("link", { name: "投递队列" }).getAttribute("href"),
    ).toBe("/console/delivery");
    expect(
      screen.getByRole("link", { name: "系统设置与诊断" }).getAttribute("href"),
    ).toBe("/console/system?tab=diagnostics");
    expect(screen.queryByRole("link", { name: "自定义外观" })).toBeNull();
    expect(screen.queryByRole("link", { name: "管理员与权限" })).toBeNull();
  });

  it("shows calm all-clear summary when platform is completely healthy", async () => {
    mockRequest.mockResolvedValue({
      ...baseOverview,
      health: {
        ...baseOverview.health,
        queue_depth: 0,
      },
    });
    renderDashboard();

    expect(
      await screen.findByText(
        "系统运行正常，核心服务、证书与投递通道均处于健康状态。",
      ),
    ).toBeTruthy();
    expect(screen.getByText("当前无未处理的系统告警或异常事件")).toBeTruthy();
  });

  it("surfaces actionable warnings in Attention card for critical/warning states", async () => {
    mockRequest.mockResolvedValue({
      ...baseOverview,
      platform: {
        ...baseOverview.platform,
        db_ok: false,
        quarantined: true,
        workers_held: true,
      },
      assets: {
        ...baseOverview.assets,
        storage_error: "statfs permission denied",
      },
      health: {
        ...baseOverview.health,
        queue_depth: 25,
        certificates: {
          expiring_30d: 2,
          error_count: 1,
        },
      },
    });
    renderDashboard();

    expect(await screen.findByText("数据库连接异常")).toBeTruthy();
    expect(screen.getByText("平台处于隔离保护模式")).toBeTruthy();
    expect(screen.getByText("后台队列任务已暂停")).toBeTruthy();
    expect(screen.getByText("投递队列存在待处理邮件")).toBeTruthy();
    expect(screen.getByText("TLS 证书存在到期或签发预警")).toBeTruthy();
    expect(screen.getByText("存储用量统计异常")).toBeTruthy();
    expect(screen.getByText("statfs permission denied")).toBeTruthy();
    expect(screen.getByText("3 项预警")).toBeTruthy();
  });

  it("does not prepend v to raw git short-SHA platform version", async () => {
    mockRequest.mockResolvedValue({
      ...baseOverview,
      platform: {
        ...baseOverview.platform,
        version: "cc553615",
      },
    });
    renderDashboard();

    expect(await screen.findByText("cc553615")).toBeTruthy();
    expect(screen.queryByText("vcc553615")).toBeNull();
  });
});
