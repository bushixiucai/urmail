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
    expect(screen.queryByText("审计日志")).toBeNull();

    // Topbar warning role badge removed; role label lives in AccountMenu trigger
    const header = document.querySelector("header");
    expect(header).toBeTruthy();
    expect(header?.textContent).not.toContain("admins.preset_mail_admin");
  });

  it("renders simplified navigation groups without overview header and accordion appearance/plugins menus for super_admin", () => {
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

    expect(screen.getByText("邮件服务")).toBeTruthy();
    expect(screen.getByText("外观与扩展")).toBeTruthy();
    expect(screen.getByText("基础设施")).toBeTruthy();
    expect(screen.getByText("开发者与安全")).toBeTruthy();

    const appearanceToggle = screen.getByRole("button", { name: "外观" });
    const pluginsToggle = screen.getByRole("button", { name: "插件" });
    expect(appearanceToggle.getAttribute("aria-expanded")).toBe("false");
    expect(pluginsToggle.getAttribute("aria-expanded")).toBe("false");

    // Neither is expanded on /console by default
    expect(screen.queryByText("主题库")).toBeNull();
    expect(screen.queryByText("已安装插件")).toBeNull();

    // Expand 外观
    fireEvent.click(appearanceToggle);
    expect(appearanceToggle.getAttribute("aria-expanded")).toBe("true");
    expect(pluginsToggle.getAttribute("aria-expanded")).toBe("false");
    expect(screen.getByText("主题库")).toBeTruthy();
    expect(screen.getByText("主题市场")).toBeTruthy();
    expect(screen.getByText("自定义外观")).toBeTruthy();
    expect(screen.queryByText("UI 插槽")).toBeNull();

    // Clicking 插件 collapses 外观 (accordion)
    fireEvent.click(pluginsToggle);
    expect(appearanceToggle.getAttribute("aria-expanded")).toBe("false");
    expect(pluginsToggle.getAttribute("aria-expanded")).toBe("true");
    expect(screen.queryByText("主题库")).toBeNull();
    expect(screen.getByText("已安装插件")).toBeTruthy();
    expect(screen.getByText("插件市场")).toBeTruthy();
    expect(screen.getByText("目录源与治理")).toBeTruthy();

    expect(screen.getByText("投递与队列")).toBeTruthy();
    expect(screen.getByText("站点与主机")).toBeTruthy();
    expect(screen.getByText("证书与 ACME")).toBeTruthy();
    expect(screen.getByText("备份与恢复")).toBeTruthy();
    expect(screen.getByText("系统设置")).toBeTruthy();
    expect(screen.getByText("开放平台")).toBeTruthy();
    expect(screen.getByText("管理员与权限")).toBeTruthy();
    expect(screen.getByText("通知")).toBeTruthy();
    expect(screen.getByText("审计日志")).toBeTruthy();

    const workspaceLink = screen.getByRole("link", { name: "工作台" });
    expect(workspaceLink.getAttribute("href")).toBe("/workspace");
  });

  it("auto-expands only active section and highlights 目录源与治理 on governance route", () => {
    authState.admin = {
      role_preset: "super_admin",
      is_super_admin: true,
      permissions: [],
      domain_scope: "all",
      allowed_domain_ids: [],
    };

    renderConsole("/console/plugins/governance");

    const appearanceToggle = screen.getByRole("button", { name: "外观" });
    const pluginsToggle = screen.getByRole("button", { name: "插件" });
    expect(appearanceToggle.getAttribute("aria-expanded")).toBe("false");
    expect(pluginsToggle.getAttribute("aria-expanded")).toBe("true");
    expect(screen.queryByText("主题库")).toBeNull();

    const governanceLink = screen.getByRole("link", { name: "目录源与治理" });
    expect(governanceLink.getAttribute("href")).toBe(
      "/console/plugins/sources",
    );
    expect(governanceLink.className).toContain("bg-accent");
  });

  it("populates domain selector from domains field and renders plugin attention badge and console menus", async () => {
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
                  {
                    id: "ai-secret",
                    label_key: "plugins.urmail_ai.secret",
                    path: "/console/plugins/urmail-ai?tab=secret",
                    permission: "system:manage",
                    order: 20,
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
      expect(screen.getByText("urMail AI")).toBeTruthy();
      expect(screen.getByLabelText("2 项插件待处理")).toBeTruthy();
    });
    expect(screen.queryByText("plugins.urmail_ai.secret")).toBeNull();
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
