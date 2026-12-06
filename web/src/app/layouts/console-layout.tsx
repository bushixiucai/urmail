import "@/features/webmail-next/theme-vellum.css";
import {
  type ComponentType,
  type ReactNode,
  useEffect,
  useMemo,
  useState,
} from "react";
import { Link, Outlet, useLocation } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  Activity,
  Archive,
  AtSign,
  Bell,
  Blocks,
  ChevronRight,
  ExternalLink,
  Globe,
  HardDriveDownload,
  Inbox,
  LayoutDashboard,
  MailCheck,
  Megaphone,
  Menu,
  PanelLeftClose,
  PanelLeftOpen,
  ScrollText,
  Search,
  SendHorizontal,
  Server,
  ServerCog,
  ShieldCheck,
  Sparkles,
  Users,
} from "lucide-react";
import { useAuth } from "@/app/auth-context";
import { request } from "@/lib/api/client";
import { consoleQueryKeys } from "@/lib/query/keys";
import { cn } from "@/lib/utils";
import {
  BrandAppearance,
  usePublicBrand,
} from "@/components/brand/public-brand";
import { BrandTheme, ThemeInjector } from "@/components/brand/theme-injector";
import { AccountMenu } from "@/components/account-menu";
import {
  CommandPalette,
  type CommandPaletteRouteItem,
  InlineAlert,
} from "@/components/console";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Sheet,
  SheetContent,
  SheetHeader,
  SheetTitle,
} from "@/components/ui/sheet";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip";
import { usePublicStatus } from "@/features/auth/public-status";
import { useMailboxNative } from "@/features/webmail/use-mailbox-native";

const SIDEBAR_COLLAPSED_KEY = "urmail.console.sidebar_collapsed";

interface ConsoleLayoutProps {
  children?: ReactNode;
}

interface NavItem {
  name: string;
  href: string;
  icon: ComponentType<{ className?: string }>;
  permissions?: string[];
  matchPrefix?: boolean;
}

interface NavGroup {
  title: string;
  items: NavItem[];
}

interface ConsoleThemeOverview {
  theme?: {
    theme?: BrandTheme;
    logo_url?: string | null;
    primary_color?: string | null;
  } | null;
}

export function ConsoleLayout({ children }: ConsoleLayoutProps) {
  const location = useLocation();
  const publicStatus = usePublicStatus();
  const publicBrand = usePublicBrand();
  const { t } = useTranslation();
  const {
    admin,
    isSuperAdmin,
    hasAnyPermission,
    domainScope,
    allowedDomainIds,
  } = useAuth();
  const { native: webmailNative } = useMailboxNative();

  const [mobileNavOpen, setMobileNavOpen] = useState(false);
  const [commandOpen, setCommandOpen] = useState(false);
  const [collapsed, setCollapsed] = useState<boolean>(() => {
    try {
      return window.localStorage.getItem(SIDEBAR_COLLAPSED_KEY) === "1";
    } catch {
      return false;
    }
  });

  const toggleCollapsed = () => {
    setCollapsed((prev) => {
      const next = !prev;
      try {
        window.localStorage.setItem(SIDEBAR_COLLAPSED_KEY, next ? "1" : "0");
      } catch {
        // ignore storage errors
      }
      return next;
    });
  };

  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === "k") {
        event.preventDefault();
        setCommandOpen((prev) => !prev);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, []);

  const { data: overviewData } = useQuery({
    queryKey: consoleQueryKeys.overview,
    queryFn: ({ signal }) =>
      request<ConsoleThemeOverview>("/api/v1/console/overview", { signal }),
    staleTime: 60_000,
    retry: false,
  });

  const brand = overviewData?.theme ?? null;
  const brandLogo =
    brand?.logo_url && /^https?:\/\//.test(brand.logo_url)
      ? brand.logo_url
      : null;
  const brandTheme: BrandTheme | undefined = brand
    ? {
        ...(brand.theme ?? {}),
        ...(brand.primary_color ? { primary: brand.primary_color } : {}),
      }
    : undefined;

  const rawGroups: NavGroup[] = useMemo(
    () => [
      {
        title: t("nav.group_overview", { defaultValue: "概览" }),
        items: [
          {
            name: t("layout.dashboard", { defaultValue: "控制台总览" }),
            href: "/console",
            icon: LayoutDashboard,
          },
        ],
      },
      {
        title: t("nav.group_assets", { defaultValue: "邮件资产" }),
        items: [
          {
            name: t("layout.domains", { defaultValue: "域名管理" }),
            href: "/console/domains",
            icon: Globe,
            permissions: ["domains:read", "domains:write"],
            matchPrefix: true,
          },
          {
            name: t("layout.mailboxes", { defaultValue: "邮箱管理" }),
            href: "/console/mailboxes",
            icon: Inbox,
            permissions: ["mailboxes:read", "mailboxes:write"],
          },
          {
            name: t("layout.aliases", { defaultValue: "邮件别名" }),
            href: "/console/aliases",
            icon: AtSign,
            permissions: ["aliases:read", "aliases:write"],
          },
        ],
      },
      {
        title: t("nav.group_compliance", { defaultValue: "投递与合规" }),
        items: [
          {
            name: t("delivery.title", { defaultValue: "投递与队列" }),
            href: "/console/delivery",
            icon: SendHorizontal,
            permissions: ["delivery:read", "delivery:manage"],
          },
          {
            name: t("archive.title", { defaultValue: "邮件归档与撤回" }),
            href: "/console/archive",
            icon: Archive,
            permissions: ["archive:read", "archive:content", "archive:manage"],
          },
          {
            name: t("nav.audit", { defaultValue: "审计日志" }),
            href: "/console/audit",
            icon: ScrollText,
            permissions: ["audit:read", "audit:export"],
          },
          {
            name: t("nav.marketing", { defaultValue: "群发营销" }),
            href: "/console/marketing",
            icon: Megaphone,
            permissions: ["marketing:read", "marketing:write"],
          },
        ],
      },
      {
        title: t("nav.group_infra", { defaultValue: "基础设施与运维" }),
        items: [
          {
            name: t("system.tab_sites", { defaultValue: "Web 站点 (Caddy)" }),
            href: "/console/sites",
            icon: Server,
            permissions: ["system:read", "system:manage"],
          },
          {
            name: t("system.tab_certificates", { defaultValue: "证书与 ACME" }),
            href: "/console/certificates",
            icon: ShieldCheck,
            permissions: ["system:read", "system:manage"],
          },
          {
            name: t("system.tab_backup", { defaultValue: "备份与恢复" }),
            href: "/console/backup",
            icon: HardDriveDownload,
            permissions: ["backup:read", "backup:manage"],
          },
          {
            name: t("nav.system", { defaultValue: "系统设置与诊断" }),
            href: "/console/system",
            icon: ServerCog,
            permissions: ["system:read", "system:manage"],
          },
        ],
      },
      {
        title: t("nav.group_capabilities", { defaultValue: "能力与权限" }),
        items: [
          {
            name: t("nav.ai", { defaultValue: "AI 模型与治理" }),
            href: "/console/ai",
            icon: Sparkles,
            permissions: ["ai:read", "ai:manage"],
          },
          {
            name: t("nav.open_platform_plugins", {
              defaultValue: "开放平台与插件",
            }),
            href: "/console/open-platform",
            icon: Blocks,
            permissions: [
              "open_api:read",
              "open_api:write",
              "plugins:read",
              "plugins:write",
              "sso:read",
              "sso:write",
            ],
          },
          {
            name: t("nav.notifications", { defaultValue: "通知与告警" }),
            href: "/console/notifications",
            icon: Bell,
            permissions: ["notifications:read", "notifications:manage"],
          },
          {
            name: t("nav.admins", { defaultValue: "管理员与权限" }),
            href: "/console/admins",
            icon: Users,
            permissions: ["admins:read", "admins:manage"],
          },
        ],
      },
    ],
    [t],
  );

  const navGroups = useMemo(
    () =>
      rawGroups
        .map((group) => ({
          ...group,
          items: group.items.filter(
            (item) =>
              !item.permissions || hasAnyPermission(...item.permissions),
          ),
        }))
        .filter((group) => group.items.length > 0),
    [rawGroups, hasAnyPermission],
  );

  const externalLinks = useMemo(() => {
    const items: Array<{
      name: string;
      href: string;
      icon: ComponentType<{ className?: string }>;
    }> = [
      {
        name: t("nav.webmail", { defaultValue: "Webmail" }),
        href: webmailNative ? "/webmail/inbox" : "/webmail",
        icon: MailCheck,
      },
    ];
    if (hasAnyPermission("monitoring:read")) {
      items.push({
        name: t("nav.monitoring", { defaultValue: "系统监控" }),
        href: "/dashboard/?__urmail_enter=1",
        icon: Activity,
      });
    }
    return items;
  }, [t, webmailNative, hasAnyPermission]);

  const commandRoutes = useMemo<CommandPaletteRouteItem[]>(() => {
    const list: CommandPaletteRouteItem[] = [];
    for (const group of navGroups) {
      for (const item of group.items) {
        list.push({
          name: item.name,
          href: item.href,
          group: group.title,
          icon: item.icon,
        });
      }
    }
    list.push({
      name: t("console.account.title", { defaultValue: "个人账号与安全" }),
      href: "/console/account",
      group: t("account_menu.label", { defaultValue: "账号" }),
      icon: ShieldCheck,
    });
    for (const ext of externalLinks) {
      list.push({
        name: ext.name,
        href: ext.href,
        group: t("nav.group_external", { defaultValue: "工作区与监控" }),
        icon: ext.icon,
        external: true,
      });
    }
    return list;
  }, [navGroups, externalLinks, t]);

  const activeBreadcrumb = useMemo(() => {
    const path = location.pathname;
    if (path === "/console/account") {
      return {
        group: t("account_menu.label", { defaultValue: "账号" }),
        name: t("console.account.title", { defaultValue: "个人账号与安全" }),
        href: "/console/account",
        isDetail: false,
      };
    }
    for (const group of navGroups) {
      for (const item of group.items) {
        if (path === item.href) {
          return {
            group: group.title,
            name: item.name,
            href: item.href,
            isDetail: false,
          };
        }
        if (item.matchPrefix && path.startsWith(`${item.href}/`)) {
          return {
            group: group.title,
            name: item.name,
            href: item.href,
            isDetail: true,
          };
        }
      }
    }
    return {
      group: t("nav.group_overview", { defaultValue: "概览" }),
      name: t("layout.dashboard", { defaultValue: "控制台总览" }),
      href: "/console",
      isDetail: false,
    };
  }, [location.pathname, navGroups, t]);

  const presetKey = admin?.role_preset
    ? `admins.preset_${admin.role_preset}`
    : isSuperAdmin
      ? "admins.preset_super_admin"
      : "layout.console_admin";
  const presetLabel = t(presetKey, {
    defaultValue: admin?.role_preset ?? "Admin",
  });

  const isNavActive = (item: NavItem) =>
    item.matchPrefix
      ? location.pathname === item.href ||
        location.pathname.startsWith(`${item.href}/`)
      : location.pathname === item.href;

  const renderNavLinks = (isCollapsed: boolean, onNavigate?: () => void) => (
    <nav
      className="flex-1 overflow-y-auto px-2.5 py-3 space-y-4"
      aria-label={t("layout.admin_console", { defaultValue: "管理控制台" })}
    >
      {navGroups.map((group) => (
        <div key={group.title} className="space-y-1">
          {!isCollapsed && (
            <div className="px-2.5 py-1 text-[11px] font-semibold text-muted-foreground/75 uppercase tracking-wider">
              {group.title}
            </div>
          )}
          {group.items.map((item) => {
            const Icon = item.icon;
            const active = isNavActive(item);
            const linkNode = (
              <Link
                key={item.href}
                to={item.href}
                onClick={onNavigate}
                className={cn(
                  "flex items-center gap-2.5 rounded-md text-sm font-medium transition-colors",
                  isCollapsed ? "justify-center px-2 py-2" : "px-2.5 py-1.5",
                  active
                    ? "bg-primary text-primary-foreground shadow-xs"
                    : "text-muted-foreground hover:bg-accent hover:text-foreground",
                )}
              >
                <Icon className="h-4 w-4 shrink-0" />
                {!isCollapsed && <span className="truncate">{item.name}</span>}
              </Link>
            );

            if (isCollapsed) {
              return (
                <Tooltip key={item.href}>
                  <TooltipTrigger asChild>{linkNode}</TooltipTrigger>
                  <TooltipContent side="right">{item.name}</TooltipContent>
                </Tooltip>
              );
            }
            return linkNode;
          })}
        </div>
      ))}

      <div className="pt-2 border-t border-[var(--console-sidebar-border,var(--border))] space-y-1">
        {!isCollapsed && (
          <div className="px-2.5 py-1 text-[11px] font-semibold text-muted-foreground/75 uppercase tracking-wider">
            {t("nav.group_external", { defaultValue: "工作区与监控" })}
          </div>
        )}
        {externalLinks.map((item) => {
          const Icon = item.icon;
          const linkNode = (
            <a
              key={item.href}
              href={item.href}
              onClick={onNavigate}
              className={cn(
                "flex items-center justify-between gap-2 rounded-md text-sm font-medium text-muted-foreground hover:bg-accent hover:text-foreground transition-colors",
                isCollapsed ? "justify-center px-2 py-2" : "px-2.5 py-1.5",
              )}
            >
              <span className="flex items-center gap-2.5 min-w-0">
                <Icon className="h-4 w-4 shrink-0" />
                {!isCollapsed && <span className="truncate">{item.name}</span>}
              </span>
              {!isCollapsed && (
                <ExternalLink className="h-3 w-3 shrink-0 opacity-60" />
              )}
            </a>
          );

          if (isCollapsed) {
            return (
              <Tooltip key={item.href}>
                <TooltipTrigger asChild>{linkNode}</TooltipTrigger>
                <TooltipContent side="right">{item.name}</TooltipContent>
              </Tooltip>
            );
          }
          return linkNode;
        })}
      </div>
    </nav>
  );

  const renderSidebarBody = (
    isCollapsed: boolean,
    onNavigate?: () => void,
    showCollapseButton = false,
  ) => (
    <>
      <div
        className={cn(
          "h-14 border-b border-[var(--console-sidebar-border,var(--border))] flex items-center shrink-0",
          isCollapsed ? "justify-center px-2" : "justify-between px-4",
        )}
      >
        <Link
          to="/console"
          onClick={onNavigate}
          className="flex items-center gap-2.5 min-w-0"
        >
          {brandLogo ? (
            <img
              src={brandLogo}
              alt=""
              className="h-7 max-w-[110px] object-contain shrink-0"
            />
          ) : (
            <div
              className="h-7 w-7 rounded-md flex items-center justify-center font-bold text-xs shrink-0"
              style={{
                backgroundColor: "var(--console-brand-accent, var(--primary))",
                color:
                  "var(--console-brand-accent-foreground, var(--primary-foreground))",
              }}
            >
              {(publicBrand?.name ?? "U").slice(0, 1).toUpperCase()}
            </div>
          )}
          {!isCollapsed && (
            <div className="min-w-0">
              <div className="text-sm font-semibold leading-tight truncate text-foreground">
                {publicBrand?.name ?? "urMail"}
              </div>
              <div className="text-[11px] text-muted-foreground truncate">
                {t("layout.admin_console", { defaultValue: "管理控制台" })}
              </div>
            </div>
          )}
        </Link>

        {showCollapseButton && !isCollapsed && (
          <Button
            type="button"
            variant="ghost"
            size="icon"
            className="h-7 w-7 text-muted-foreground"
            aria-label={t("console.sidebar.collapse", {
              defaultValue: "收起侧栏",
            })}
            onClick={toggleCollapsed}
          >
            <PanelLeftClose className="h-4 w-4" />
          </Button>
        )}
      </div>

      {renderNavLinks(isCollapsed, onNavigate)}

      <div className="p-2.5 border-t border-[var(--console-sidebar-border,var(--border))] space-y-1.5 shrink-0">
        {showCollapseButton && isCollapsed && (
          <Button
            type="button"
            variant="ghost"
            size="icon"
            className="w-full h-8 text-muted-foreground"
            aria-label={t("console.sidebar.expand", {
              defaultValue: "展开侧栏",
            })}
            onClick={toggleCollapsed}
          >
            <PanelLeftOpen className="h-4 w-4" />
          </Button>
        )}
        <AccountMenu
          compact={isCollapsed}
          currentSurface="console"
          className={cn(
            "w-full",
            isCollapsed ? "justify-center" : "justify-between",
          )}
        />
      </div>
    </>
  );

  return (
    <div className="vellum-shell flex min-h-screen bg-background text-foreground">
      <BrandAppearance brand={publicBrand} applyTheme={false} />
      <ThemeInjector theme={brandTheme} />

      <Sheet open={mobileNavOpen} onOpenChange={setMobileNavOpen}>
        <SheetContent
          side="left"
          className="p-0 flex flex-col w-72 bg-[var(--console-sidebar,var(--card))]"
        >
          <SheetHeader className="sr-only">
            <SheetTitle>{publicBrand?.name ?? "urMail"}</SheetTitle>
          </SheetHeader>
          <div className="flex flex-col min-h-0 flex-1">
            {renderSidebarBody(false, () => setMobileNavOpen(false), false)}
          </div>
        </SheetContent>
      </Sheet>

      <aside
        className={cn(
          "hidden md:flex flex-col shrink-0 border-r border-[var(--console-sidebar-border,var(--border))] bg-[var(--console-sidebar,var(--card))] transition-[width] duration-150",
          collapsed ? "w-16" : "w-60",
        )}
      >
        {renderSidebarBody(collapsed, undefined, true)}
      </aside>

      <div className="flex-1 flex flex-col min-w-0">
        <header className="h-14 border-b border-border bg-card/80 backdrop-blur-xs flex items-center justify-between gap-3 px-4 sm:px-6 shrink-0 sticky top-0 z-20">
          <div className="flex items-center gap-2 min-w-0">
            <Button
              variant="ghost"
              size="icon"
              aria-label={t("layout.open_menu")}
              className="md:hidden h-8 w-8 shrink-0"
              onClick={() => setMobileNavOpen(true)}
            >
              <Menu className="h-4 w-4" />
            </Button>

            <nav
              aria-label="Breadcrumb"
              className="flex items-center gap-1.5 text-sm min-w-0"
            >
              <span className="hidden sm:inline text-muted-foreground truncate">
                {activeBreadcrumb.group}
              </span>
              <ChevronRight className="hidden sm:inline h-3.5 w-3.5 text-muted-foreground/60 shrink-0" />
              {activeBreadcrumb.isDetail ? (
                <>
                  <Link
                    to={activeBreadcrumb.href}
                    className="text-muted-foreground hover:text-foreground truncate"
                  >
                    {activeBreadcrumb.name}
                  </Link>
                  <ChevronRight className="h-3.5 w-3.5 text-muted-foreground/60 shrink-0" />
                  <span className="font-medium text-foreground truncate">
                    {t("console.breadcrumb.detail", { defaultValue: "详情" })}
                  </span>
                </>
              ) : (
                <span className="font-medium text-foreground truncate">
                  {activeBreadcrumb.name}
                </span>
              )}
            </nav>
          </div>

          <div className="flex items-center gap-2 shrink-0">
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => setCommandOpen(true)}
              className="h-8 gap-2 px-2.5 text-xs text-muted-foreground"
            >
              <Search className="h-3.5 w-3.5" />
              <span className="hidden sm:inline">
                {t("console.command.trigger", { defaultValue: "快捷跳转..." })}
              </span>
              <kbd className="hidden lg:inline-flex items-center rounded border border-border bg-muted px-1 py-0.5 text-[10px] font-mono">
                ⌘K
              </kbd>
            </Button>

            {domainScope === "selected" && (
              <Badge variant="outline" className="text-xs font-medium">
                {t("admins.domain_scope_limited", {
                  count: allowedDomainIds.length,
                  defaultValue: `限 ${allowedDomainIds.length} 个域名`,
                })}
              </Badge>
            )}

            <Badge variant="warning" className="gap-1">
              <ShieldCheck className="h-3 w-3" />
              <span>{presetLabel}</span>
            </Badge>
          </div>
        </header>

        <main className="flex-1 overflow-y-auto">
          <div className="max-w-[1440px] w-full mx-auto px-4 sm:px-6 lg:px-8 py-6">
            {publicStatus.quarantined && (
              <InlineAlert
                variant="destructive"
                className="mb-5"
                message={t("restore.quarantine_banner")}
              />
            )}
            {children ?? <Outlet />}
          </div>
        </main>
      </div>

      <CommandPalette
        open={commandOpen}
        onOpenChange={setCommandOpen}
        routes={commandRoutes}
      />
    </div>
  );
}
