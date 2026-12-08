import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { MemoryRouter } from "react-router-dom";
import { TooltipProvider } from "@/components/ui/tooltip";
import {
  useConsoleBreadcrumb,
  useConsoleFullBleed,
} from "@/app/console-context";
import { request } from "@/lib/api/client";
import { ConsoleLayout } from "./console-layout";

const authState = vi.hoisted(() => ({
  admin: {
    role_preset: "mail_admin" as
      | "super_admin"
      | "mail_admin"
      | "ops_admin"
      | "security_auditor"
      | "custom",
    is_super_admin: false,
    permissions: ["domains:read", "mailboxes:read", "aliases:read"],
    domain_scope: "selected" as "all" | "selected",
    allowed_domain_ids: [1, 2],
  },
}));

const statusState = vi.hoisted(() => ({
  quarantined: false,
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string, opts?: { defaultValue?: string }) =>
      opts?.defaultValue ?? key,
    i18n: { language: "zh-CN" },
  }),
}));

vi.mock("@/app/auth-context", () => {
  const getValue = () => ({
    isAuthenticated: true,
    user: {
      id: 1,
      email: "mail@example.test",
      display_name: "Mail Admin",
      locale: "zh-CN",
    },
    isAdmin: true,
    admin: authState.admin,
    isSuperAdmin: authState.admin.is_super_admin,
    domainScope: authState.admin.domain_scope,
    allowedDomainIds: authState.admin.allowed_domain_ids,
    hasPermission: (p: string) =>
      authState.admin.is_super_admin || authState.admin.permissions.includes(p),
    hasAnyPermission: (...perms: string[]) =>
      authState.admin.is_super_admin ||
      perms.some((p) => authState.admin.permissions.includes(p)),
    logout: vi.fn(),
  });
  return {
    useAuth: () => getValue(),
    useOptionalAuth: () => getValue(),
  };
});

vi.mock("@/app/providers", () => ({
  useI18nLocale: () => ({ locale: "zh-CN", setLocale: vi.fn() }),
}));

vi.mock("@/app/theme-provider", () => ({
  useThemeMode: () => ({
    mode: "light",
    setMode: vi.fn(),
    resolvedTheme: "light",
  }),
}));

vi.mock("@/components/brand/public-brand", () => ({
  BrandAppearance: () => null,
  usePublicBrand: () => ({ name: "urMail" }),
}));

vi.mock("@/features/auth/public-status", () => ({
  usePublicStatus: () => ({ quarantined: statusState.quarantined }),
}));

vi.mock("@/lib/api/client", () => ({
  ApiRequestError: class ApiRequestError extends Error {
    status: number;
    code: string;
    constructor(
      status: number,
      body: { error: { code: string; message?: string } },
    ) {
      super(body.error.message || body.error.code);
      this.status = status;
      this.code = body.error.code;
    }
  },
  request: vi.fn().mockResolvedValue({}),
}));

function renderConsole(initialPath: string, child?: React.ReactNode) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <QueryClientProvider client={qc}>
      <TooltipProvider>
        <MemoryRouter initialEntries={[initialPath]}>
          <ConsoleLayout>{child ?? <div>Content</div>}</ConsoleLayout>
        </MemoryRouter>
      </TooltipProvider>
    </QueryClientProvider>,
  );
}

describe("ConsoleLayout", () => {
  beforeEach(() => {
    window.sessionStorage.clear();
    statusState.quarantined = false;
    vi.mocked(request).mockResolvedValue({});
    authState.admin = {
      role_preset: "mail_admin",
      is_super_admin: false,
      permissions: ["domains:read", "mailboxes:read", "aliases:read"],
      domain_scope: "selected",
      allowed_domain_ids: [1, 2],
    };
  });

  afterEach(() => {
    cleanup();
  });

  it("hides unauthorized groups/items and displays domain scope badge without topbar warning role badge", () => {
    renderConsole("/console/domains");

    expect(screen.getAllByText("域名").length).toBeGreaterThan(0);
    expect(screen.getByText("邮箱")).toBeTruthy();
    expect(screen.getByText("别名")).toBeTruthy();
    expect(screen.getByText("限 2 个域名")).toBeTruthy();

    // Unauthorized items are hidden
    expect(screen.queryByText("身份与权限")).toBeNull();
    expect(screen.queryByText("系统设置")).toBeNull();
    expect(screen.queryByText("审计日志")).toBeNull();

    // Topbar warning role badge removed; role label lives in AccountMenu trigger
    const header = document.querySelector("header");
    expect(header).toBeTruthy();
    expect(header?.textContent).not.toContain("admins.preset_mail_admin");
  });

  it("renders all 5 navigation groups and items for super_admin", () => {
    authState.admin = {
      role_preset: "super_admin",
      is_super_admin: true,
      permissions: [],
      domain_scope: "all",
      allowed_domain_ids: [],
    };

    renderConsole("/console");

    expect(screen.getByText("邮件服务")).toBeTruthy();
    expect(screen.getAllByText("外观").length).toBeGreaterThan(0);
    expect(screen.getByText("基础设施")).toBeTruthy();
    expect(screen.getByText("扩展与安全")).toBeTruthy();

    expect(screen.getByText("投递与队列")).toBeTruthy();
    expect(screen.getByText("站点与主机")).toBeTruthy();
    expect(screen.getByText("证书与 ACME")).toBeTruthy();
    expect(screen.getByText("备份与恢复")).toBeTruthy();
    expect(screen.getByText("系统设置")).toBeTruthy();
    expect(screen.getByText("开放平台与插件")).toBeTruthy();
    expect(screen.getByText("身份与权限")).toBeTruthy();
    expect(screen.getByText("通知与告警")).toBeTruthy();
    expect(screen.getByText("审计日志")).toBeTruthy();

    const workspaceLink = screen.getByRole("link", { name: "工作台" });
    expect(workspaceLink.getAttribute("href")).toBe("/workspace");
  });

  it("renders system health indicator and global domain selector when domains load", async () => {
    vi.mocked(request).mockImplementation(async (url: string) => {
      if (url.startsWith("/api/v1/domains")) {
        return {
          total: 2,
          page: 1,
          page_size: 100,
          items: [
            { id: 1, fqdn: "example.com", status: "active" },
            { id: 2, fqdn: "mail.test", status: "active" },
          ],
        };
      }
      if (url === "/api/v1/console/overview") {
        return {
          platform: { db_ok: true, agent: { status: "synced" } },
        };
      }
      return {};
    });

    renderConsole("/console");

    expect(screen.getByRole("link", { name: "运行正常" })).toBeTruthy();
    await waitFor(() => {
      expect(screen.getByRole("combobox", { name: "域名上下文" })).toBeTruthy();
    });
  });

  it("shows entity breadcrumb label instead of generic detail on prefix routes", () => {
    function DetailProbe() {
      useConsoleBreadcrumb("example.com");
      return <div>Detail Body</div>;
    }

    renderConsole("/console/domains/1", <DetailProbe />);

    const breadcrumb = screen.getByRole("navigation", {
      name: /Breadcrumb|面包屑|console\.breadcrumb\.aria/,
    });
    expect(breadcrumb.textContent).toContain("example.com");
    expect(breadcrumb.textContent).not.toContain("详情");
  });

  it("supports full-bleed workbench mode", () => {
    function FullBleedProbe() {
      useConsoleFullBleed(true);
      return <div>Workbench</div>;
    }

    renderConsole("/console/appearance", <FullBleedProbe />);

    const main = document.querySelector("main");
    expect(main?.className).toContain("overflow-hidden");
    expect(main?.className).toContain("h-[calc(100vh-3rem)]");
  });
});
