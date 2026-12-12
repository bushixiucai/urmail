import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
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

vi.mock("@/app/theme-provider", () => {
  const modeVal = {
    mode: "light" as const,
    setMode: vi.fn(),
    resolvedTheme: "light" as const,
  };
  return {
    useThemeMode: () => modeVal,
    useOptionalThemeMode: () => modeVal,
  };
});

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
    expect(screen.queryByText("通知与审计")).toBeNull();

    // Topbar warning role badge removed; role label lives in AccountMenu trigger
    const header = document.querySelector("header");
    expect(header).toBeTruthy();
    expect(header?.textContent).not.toContain("admins.preset_mail_admin");
  });

  it("renders 4 flat business domains with zero nested submenus for super_admin", () => {
    authState.admin = {
      role_preset: "super_admin",
      is_super_admin: true,
      permissions: [],
      domain_scope: "all",
      allowed_domain_ids: [],
    };

    renderConsole("/console");

    // Redundant "概览" group header removed; "总览" sits directly at top
    expect(screen.queryByText("概览")).toBeNull();
    expect(screen.getAllByText("总览").length).toBeGreaterThan(0);

    // 3 visible domain headers (+ Overview at top = 4 business domains)
    expect(screen.getByText("邮件与组织")).toBeTruthy();
    expect(screen.getByText("工作台与应用")).toBeTruthy();
    expect(screen.getByText("基础设施与安全")).toBeTruthy();
    expect(screen.queryByText("开发者与安全")).toBeNull();

    // Zero nested submenu toggles
    expect(document.querySelectorAll("aside nav [aria-expanded]").length).toBe(
      0,
    );

    // Flat items in 邮件与组织
    expect(
      screen.getByRole("link", { name: "域名" }).getAttribute("href"),
    ).toBe("/console/domains");
    expect(
      screen.getByRole("link", { name: "邮箱" }).getAttribute("href"),
    ).toBe("/console/mailboxes");
    expect(
      screen.getByRole("link", { name: "别名" }).getAttribute("href"),
    ).toBe("/console/aliases");
    expect(
      screen.getByRole("link", { name: "组织架构" }).getAttribute("href"),
    ).toBe("/console/organization");
    expect(
      screen.getByRole("link", { name: "投递与队列" }).getAttribute("href"),
    ).toBe("/console/delivery");

    // Flat items in 工作台与应用
    expect(
      screen.getByRole("link", { name: "应用中心" }).getAttribute("href"),
    ).toBe("/console/plugins");
    expect(
      screen.getByRole("link", { name: "外观与品牌" }).getAttribute("href"),
    ).toBe("/console/appearance");
    expect(
      screen.getByRole("link", { name: "开放平台" }).getAttribute("href"),
    ).toBe("/console/open-platform");
    expect(screen.queryByText("已安装插件")).toBeNull();
    expect(screen.queryByText("插件市场")).toBeNull();
    expect(screen.queryByText("目录源与治理")).toBeNull();

    // Flat items in 基础设施与安全
    expect(
      screen.getByRole("link", { name: "站点与证书" }).getAttribute("href"),
    ).toBe("/console/sites");
    expect(
      screen.getByRole("link", { name: "备份与恢复" }).getAttribute("href"),
    ).toBe("/console/backup");
    expect(
      screen.getByRole("link", { name: "身份与权限" }).getAttribute("href"),
    ).toBe("/console/admins");
    expect(
      screen.getByRole("link", { name: "通知与审计" }).getAttribute("href"),
    ).toBe("/console/notifications");
    expect(
      screen.getByRole("link", { name: "系统设置" }).getAttribute("href"),
    ).toBe("/console/system");
    expect(screen.queryByText("证书与 ACME")).toBeNull();
    expect(screen.queryByText("审计日志")).toBeNull();

    const workspaceLink = screen.getByRole("link", { name: "工作台" });
    expect(workspaceLink.getAttribute("href")).toBe("/workspace");
  });

  it("highlights flat parent nav items for plugin sub-routes, certificates, and audit routes", () => {
    authState.admin = {
      role_preset: "super_admin",
      is_super_admin: true,
      permissions: [],
      domain_scope: "all",
      allowed_domain_ids: [],
    };

    const { unmount } = renderConsole("/console/plugins/governance");
    const appsLink = screen.getByRole("link", { name: "应用中心" });
    expect(appsLink.getAttribute("href")).toBe("/console/plugins");
    expect(appsLink.className).toContain("bg-[var(--console-nav-active)]");
    unmount();

    const { unmount: unmountCerts } = renderConsole("/console/certificates");
    const sitesLink = screen.getByRole("link", { name: "站点与证书" });
    expect(sitesLink.getAttribute("href")).toBe("/console/sites");
    expect(sitesLink.className).toContain("bg-[var(--console-nav-active)]");
    unmountCerts();

    renderConsole("/console/audit");
    const notifyAuditLink = screen.getByRole("link", { name: "通知与审计" });
    expect(notifyAuditLink.className).toContain(
      "bg-[var(--console-nav-active)]",
    );
  });

  it("routes audit-only administrators to /console/audit on 通知与审计", () => {
    authState.admin = {
      role_preset: "security_auditor",
      is_super_admin: false,
      permissions: ["audit:read"],
      domain_scope: "all",
      allowed_domain_ids: [],
    };

    renderConsole("/console/audit");
    const notifyAuditLink = screen.getByRole("link", { name: "通知与审计" });
    expect(notifyAuditLink.getAttribute("href")).toBe("/console/audit");
    expect(notifyAuditLink.className).toContain(
      "bg-[var(--console-nav-active)]",
    );
  });

  it("populates domain selector from domains field and aggregates plugin attention badge onto flat 应用中心 item", async () => {
    authState.admin = {
      role_preset: "custom",
      is_super_admin: false,
      permissions: ["domains:read", "plugins:read", "ai:manage"],
      domain_scope: "all",
      allowed_domain_ids: [],
    };

    vi.mocked(request).mockImplementation(async (url: string) => {
      if (url.startsWith("/api/v1/domains")) {
        return {
          total: 1,
          domains: [{ id: 7, fqdn: "corp.example", status: "active" }],
        };
      }
      if (url === "/api/open/v1/plugins") {
        return {
          plugins: [
            {
              id: "urmail-ai",
              enabled: true,
              status: "running",
              manifest: {
                id: "urmail-ai",
                name: "urMail AI",
                console_menus: [
                  {
                    id: "ai-settings",
                    label_key: "plugins.urmail_ai.settings",
                    path: "/console/plugins/urmail-ai?tab=settings",
                    permission: "ai:manage",
                    order: 10,
                  },
                ],
              },
            },
            {
              id: "broken-plugin",
              enabled: false,
              status: "disabled_incompatible",
              manifest: { id: "broken-plugin", name: "Broken" },
            },
          ],
        };
      }
      if (url === "/api/open/v1/plugins/catalog-updates") {
        return {
          updates: [
            { id: "urmail-ai", kind: "plugin", release: { version: "1.2.0" } },
            { id: "frost", kind: "theme", release: { version: "2.0.0" } },
            {
              id: "uninstalled-plugin",
              kind: "plugin",
              release: { version: "1.0.0" },
            },
          ],
        };
      }
      return {};
    });

    renderConsole("/console/plugins");

    await waitFor(() => {
      expect(screen.getByRole("combobox", { name: "域名上下文" })).toBeTruthy();
      expect(screen.getByLabelText("2 项插件待处理")).toBeTruthy();
    });
    // Zero nested plugin submenus rendered in sidebar
    expect(document.querySelectorAll("aside nav [aria-expanded]").length).toBe(
      0,
    );
    expect(screen.queryByText("urMail AI")).toBeNull();
  });

  it("ignores theme and uninstalled updates in pluginAttentionCount and counts degraded/error/unapproved plugins", async () => {
    authState.admin = {
      role_preset: "super_admin",
      is_super_admin: true,
      permissions: [],
      domain_scope: "all",
      allowed_domain_ids: [],
    };

    vi.mocked(request).mockImplementation(async (url: string) => {
      if (url === "/api/open/v1/plugins") {
        return {
          plugins: [
            {
              id: "healthy-plugin",
              enabled: true,
              status: "running",
              approved_by_operator: true,
            },
            {
              id: "degraded-plugin",
              enabled: true,
              status: "degraded",
            },
            {
              id: "errored-plugin",
              enabled: true,
              status: "running",
              last_error: "hook timeout",
            },
            {
              id: "unapproved-plugin",
              enabled: false,
              status: "stopped",
              approved_by_operator: false,
            },
          ],
        };
      }
      if (url === "/api/open/v1/plugins/catalog-updates") {
        return {
          updates: [
            { id: "frost", kind: "theme", release: { version: "1.1.0" } },
            {
              id: "not-installed",
              kind: "plugin",
              release: { version: "1.0.0" },
            },
            // Already counted via degraded-plugin above; must not double-count
            {
              id: "degraded-plugin",
              kind: "plugin",
              release: { version: "2.0.0" },
            },
          ],
        };
      }
      return {};
    });

    renderConsole("/console/plugins");

    await waitFor(() => {
      expect(screen.getByLabelText("3 项插件待处理")).toBeTruthy();
    });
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

  it("uses max-w-[1320px] container on standard routes (including /console/appearance) and wide container on /console/sites/:id", () => {
    const { unmount } = renderConsole("/console/domains");
    const stdContainer = document.querySelector("main > div");
    expect(stdContainer?.className).toContain("max-w-[1320px]");
    unmount();

    const { unmount: unmountAppearance } = renderConsole("/console/appearance");
    const appearanceContainer = document.querySelector("main > div");
    expect(appearanceContainer?.className).toContain("max-w-[1320px]");
    unmountAppearance();

    renderConsole("/console/sites/42");
    const wideContainer = document.querySelector("main > div");
    expect(wideContainer?.className).not.toContain("max-w-[1320px]");
  });

  it("renders vellum brand header, CJK-friendly group headers, and governance/declarative command routes without topbar theme/locale switcher", async () => {
    authState.admin = {
      role_preset: "super_admin",
      is_super_admin: true,
      permissions: [],
      domain_scope: "all",
      allowed_domain_ids: [],
    };

    renderConsole("/console");

    expect(screen.getByTestId("sidebar-brand-mark")).toBeTruthy();

    const groupHeader = screen.getByText("邮件与组织");
    expect(groupHeader.className).toContain("text-xs");
    expect(groupHeader.className).toContain("tracking-normal");
    expect(groupHeader.className).not.toContain("uppercase");

    // Open CommandPalette and verify governance & declarative routes are searchable
    fireEvent.keyDown(window, { key: "k", metaKey: true });
    const input =
      await screen.findByPlaceholderText("输入页面名称、域名或邮箱地址...");

    fireEvent.change(input, { target: { value: "governance" } });
    expect(
      await screen.findByRole("option", { name: /能力与升级预检/ }),
    ).toBeTruthy();

    fireEvent.change(input, { target: { value: "declarative" } });
    expect(
      await screen.findByRole("option", { name: /自建应用/ }),
    ).toBeTruthy();
  });

  it("supports full-bleed workbench mode by hiding sidebar and header", () => {
    function FullBleedProbe() {
      useConsoleFullBleed(true);
      return <div>Workbench</div>;
    }

    renderConsole("/console/appearance/customize", <FullBleedProbe />);

    expect(document.querySelector("aside")).toBeNull();
    expect(document.querySelector("header")).toBeNull();
    const main = document.querySelector("main");
    expect(main?.className).toContain("overflow-hidden");
    expect(main?.className).toContain("h-screen");
  });

  it("collapses and hover-expands sidebar via unified top brand header", () => {
    window.localStorage.removeItem("urmail.console.sidebar_collapsed");
    renderConsole("/console");

    const collapseBtn = screen.getByTestId("console-sidebar-toggle");
    expect(collapseBtn.getAttribute("aria-label")).toBe("收起侧栏");

    fireEvent.click(collapseBtn);

    const expandBtn = screen.getByTestId("console-sidebar-toggle");
    expect(expandBtn.getAttribute("aria-label")).toBe("展开侧栏");
    expect(expandBtn.className).toContain("opacity-0");
    expect(expandBtn.className).toContain("group-hover:opacity-100");
    expect(expandBtn.className).toContain("group-focus-within:opacity-100");

    fireEvent.click(expandBtn);
    expect(
      screen.getByTestId("console-sidebar-toggle").getAttribute("aria-label"),
    ).toBe("收起侧栏");
  });
});
