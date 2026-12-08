import {
  type ComponentType,
  type ReactNode,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { Link, Navigate, Outlet, useLocation } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  Activity,
  AtSign,
  Bell,
  Blocks,
  Building2,
  ChevronRight,
  ExternalLink,
  Globe,
  HardDriveDownload,
  Inbox,
  LayoutDashboard,
  MailCheck,
  Menu,
  Palette,
  PanelLeftClose,
  PanelLeftOpen,
  ScrollText,
  Search,
  SendHorizontal,
  Server,
  ServerCog,
  ShieldCheck,
  Users,
} from "lucide-react";
import { useAuth } from "@/app/auth-context";
import { ConsoleProvider, useConsoleContext } from "@/app/console-context";
import { ApiRequestError, request } from "@/lib/api/client";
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
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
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
  platform?: {
    quarantined?: boolean;
    workers_held?: boolean;
    db_ok?: boolean;
    agent?: {
      status?: "synced" | "pending" | "degraded" | "unknown";
      degraded?: boolean;
    };
  };
  assets?: {
    domains_attention?: number;
  };
  health?: {
    certificates?: {
      expiring_30d?: number;
      error_count?: number;
    };
  };
}

export function ConsoleLayout({ children }: ConsoleLayoutProps) {
  return (
    <ConsoleProvider>
      <ConsoleLayoutInner>{children}</ConsoleLayoutInner>
    </ConsoleProvider>
  );
}

function ConsoleLayoutInner({ children }: ConsoleLayoutProps) {
  const location = useLocation();
  const publicStatus = usePublicStatus();
  const publicBrand = usePublicBrand();
  const { t } = useTranslation();
  const { hasAnyPermission, domainScope, allowedDomainIds } = useAuth();
  const {
    domains,
    selectedDomainId,
    setSelectedDomainId,
    entityLabel,
    fullBleed,
  } = useConsoleContext();

  const [mobileNavOpen, setMobileNavOpen] = useState(false);
  const [commandOpen, setCommandOpen] = useState(false);
  const mainRef = useRef<HTMLElement>(null);

  useEffect(() => {
    if (mainRef.current) {
      mainRef.current.scrollTop = 0;
    }
    window.scrollTo(0, 0);
  }, [location.pathname]);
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

  const { data: overviewData, error: overviewError } = useQuery({
    queryKey: consoleQueryKeys.overview,
    queryFn: ({ signal }) =>
      request<ConsoleThemeOverview>("/api/v1/console/overview", { signal }),
    staleTime: 60_000,
    retry: false,
  });

  const mfaRequiredForConsole =
    overviewError instanceof ApiRequestError &&
    overviewError.status === 403 &&
    overviewError.code === "MFA_REQUIRED_FOR_CONSOLE";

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

  const healthStatus = useMemo(() => {
    if (
      publicStatus.quarantined ||
      overviewData?.platform?.quarantined ||
      overviewData?.platform?.db_ok === false ||
      overviewData?.platform?.agent?.status === "degraded" ||
      overviewData?.platform?.agent?.degraded ||
      (overviewData?.health?.certificates?.error_count ?? 0) > 0
    ) {
      return "error" as const;
    }
    if (
      overviewData?.platform?.workers_held ||
      overviewData?.platform?.agent?.status === "pending" ||
      (overviewData?.health?.certificates?.expiring_30d ?? 0) > 0 ||
      (overviewData?.assets?.domains_attention ?? 0) > 0
    ) {
      return "degraded" as const;
    }
    return "healthy" as const;
  }, [overviewData, publicStatus.quarantined]);

  const healthConfig = useMemo(() => {
    if (healthStatus === "error") {
      return {
        dotClass: "bg-destructive",
        label: t("console.health.error", { defaultValue: "系统异常" }),
        href: "/console/system?tab=diagnostics",
      };
    }
    if (healthStatus === "degraded") {
      return {
        dotClass: "bg-amber-500",
        label: t("console.health.degraded", { defaultValue: "需关注" }),
        href: "/console/system?tab=diagnostics",
      };
    }
    return {
      dotClass: "bg-emerald-500",
      label: t("console.health.healthy", { defaultValue: "运行正常" }),
      href: "/console",
    };
  }, [healthStatus, t]);

  const rawGroups: NavGroup[] = useMemo(
    () => [
      {
        title: t("nav.group_overview", { defaultValue: "概览" }),
        items: [
          {
            name: t("layout.dashboard", { defaultValue: "总览" }),
            href: "/console",
            icon: LayoutDashboard,
          },
        ],
      },
      {
        title: t("nav.group_mail", { defaultValue: "邮件服务" }),
        items: [
          {
            name: t("layout.domains", { defaultValue: "域名" }),
            href: "/console/domains",
            icon: Globe,
            permissions: ["domains:read", "domains:write"],
            matchPrefix: true,
          },
          {
            name: t("layout.mailboxes", { defaultValue: "邮箱" }),
            href: "/console/mailboxes",
            icon: Inbox,
            permissions: ["mailboxes:read", "mailboxes:write"],
          },
          {
            name: t("nav.organization", { defaultValue: "组织架构" }),
            href: "/console/organization",
            icon: Building2,
            permissions: ["mailboxes:read", "mailboxes:write"],
          },
          {
            name: t("layout.aliases", { defaultValue: "别名" }),
            href: "/console/aliases",
            icon: AtSign,
            permissions: ["aliases:read", "aliases:write"],
          },
          {
            name: t("delivery.title", { defaultValue: "投递与队列" }),
            href: "/console/delivery",
            icon: SendHorizontal,
            permissions: ["delivery:read", "delivery:manage"],
          },
        ],
      },
      {
        title: t("nav.group_appearance", { defaultValue: "外观" }),
        items: [
          {
            name: t("nav.appearance", { defaultValue: "外观与主题" }),
            href: "/console/appearance",
            icon: Palette,
            permissions: ["appearance:read", "appearance:write"],
            matchPrefix: true,
          },
        ],
      },
      {
        title: t("nav.group_infra", { defaultValue: "基础设施" }),
        items: [
          {
            name: t("system.tab_sites", { defaultValue: "站点与主机" }),
            href: "/console/sites",
            icon: Server,
            permissions: ["system:read", "system:manage"],
            matchPrefix: true,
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
            name: t("nav.system", { defaultValue: "系统设置" }),
            href: "/console/system",
            icon: ServerCog,
            permissions: ["system:read", "system:manage"],
          },
        ],
      },
      {
        title: t("nav.group_capabilities", { defaultValue: "扩展与安全" }),
        items: [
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
            ],
          },
          {
            name: t("nav.admins", { defaultValue: "身份与权限" }),
            href: "/console/admins",
            icon: Users,
            permissions: [
              "admins:read",
              "admins:manage",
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
            name: t("nav.audit", { defaultValue: "审计日志" }),
            href: "/console/audit",
            icon: ScrollText,
            permissions: ["audit:read", "audit:export"],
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
        name: t("console.nav.workspace", { defaultValue: "工作台" }),
        href: "/workspace",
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
  }, [t, hasAnyPermission]);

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
      name: t("layout.dashboard", { defaultValue: "总览" }),
      href: "/console",
      isDetail: false,
    };
  }, [location.pathname, navGroups, t]);

  const isNavActive = (item: NavItem) =>
    item.matchPrefix
      ? location.pathname === item.href ||
        location.pathname.startsWith(`${item.href}/`)
      : location.pathname === item.href;

  const renderNavLinks = (isCollapsed: boolean, onNavigate?: () => void) => (
    <nav
      className="flex-1 min-h-0 overflow-y-auto px-2 py-2.5 space-y-3"
      aria-label={t("layout.admin_console", { defaultValue: "管理控制台" })}
    >
      {navGroups.map((group) => (
        <div key={group.title} className="space-y-0.5">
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
                  "relative flex h-8 items-center gap-2.5 rounded-md text-sm transition-colors",
                  isCollapsed ? "justify-center px-2" : "px-2.5",
                  active
                    ? "bg-accent text-foreground font-medium"
                    : "font-normal text-muted-foreground hover:bg-accent/60 hover:text-foreground",
                )}
              >
                {active && (
                  <span
                    aria-hidden="true"
                    className="absolute left-0 top-1.5 bottom-1.5 w-0.5 rounded-full"
                    style={{
                      backgroundColor:
                        "var(--console-brand-accent, var(--primary))",
                    }}
                  />
                )}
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

      <div className="pt-2 border-t border-[var(--console-sidebar-border,var(--border))] space-y-0.5">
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
                "flex h-8 items-center justify-between gap-2 rounded-md text-sm font-normal text-muted-foreground hover:bg-accent/60 hover:text-foreground transition-colors",
                isCollapsed ? "justify-center px-2" : "px-2.5",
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
          "h-12 border-b border-[var(--console-sidebar-border,var(--border))] flex items-center shrink-0",
          isCollapsed ? "justify-center px-2" : "justify-between px-3.5",
        )}
      >
        <Link
          to="/console"
          onClick={onNavigate}
          className="flex items-center gap-2 min-w-0"
        >
          {brandLogo ? (
            <img
              src={brandLogo}
              alt=""
              className="h-6 max-w-[104px] object-contain shrink-0"
            />
          ) : (
            <div
              className="h-6 w-6 rounded-md flex items-center justify-center font-bold text-xs shrink-0"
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

      <div className="p-2 border-t border-[var(--console-sidebar-border,var(--border))] space-y-1 shrink-0">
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

  if (mfaRequiredForConsole && location.pathname !== "/console/account") {
    return <Navigate to="/console/account?tab=mfa" replace />;
  }

  return (
    <div className="console-shell flex min-h-screen bg-[var(--console-canvas,var(--background))] text-foreground">
      <BrandAppearance brand={publicBrand} applyTheme={false} />
      <ThemeInjector theme={brandTheme} />

      <Sheet open={mobileNavOpen} onOpenChange={setMobileNavOpen}>
        <SheetContent
          side="left"
          className="p-0 flex flex-col w-64 bg-[var(--console-sidebar,var(--card))]"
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
          "hidden md:flex flex-col shrink-0 h-screen sticky top-0 border-r border-[var(--console-sidebar-border,var(--border))] bg-[var(--console-sidebar,var(--card))] transition-[width] duration-150",
          collapsed ? "w-14" : "w-56",
        )}
      >
        {renderSidebarBody(collapsed, undefined, true)}
      </aside>

      <div className="flex-1 flex flex-col min-w-0">
        <header className="h-12 border-b border-border bg-card/80 backdrop-blur-xs flex items-center justify-between gap-3 px-4 sm:px-6 shrink-0 sticky top-0 z-20">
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
              aria-label={t("console.breadcrumb.aria")}
              className="flex items-center gap-1.5 text-sm min-w-0"
            >
              <span className="hidden lg:inline text-muted-foreground whitespace-nowrap shrink-0">
                {activeBreadcrumb.group}
              </span>
              <ChevronRight className="hidden lg:inline h-3.5 w-3.5 text-muted-foreground/60 shrink-0" />
              {activeBreadcrumb.isDetail ? (
                <>
                  <Link
                    to={activeBreadcrumb.href}
                    className="text-muted-foreground hover:text-foreground whitespace-nowrap shrink-0"
                  >
                    {activeBreadcrumb.name}
                  </Link>
                  <ChevronRight className="h-3.5 w-3.5 text-muted-foreground/60 shrink-0" />
                  <span className="font-medium text-foreground truncate">
                    {entityLabel ||
                      t("console.breadcrumb.detail", { defaultValue: "详情" })}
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
            <Link
              to={healthConfig.href}
              aria-label={healthConfig.label}
              title={healthConfig.label}
              className="inline-flex h-8 items-center gap-1.5 rounded-md border border-border bg-background px-2.5 text-xs text-muted-foreground transition-colors hover:bg-accent hover:text-foreground"
            >
              <span
                aria-hidden="true"
                className={cn(
                  "h-2 w-2 rounded-full shrink-0",
                  healthConfig.dotClass,
                )}
              />
              <span className="hidden sm:inline">{healthConfig.label}</span>
            </Link>

            {domainScope === "selected" && (
              <Badge
                variant="outline"
                className="hidden sm:inline-flex h-7 text-xs font-medium"
              >
                {t("admins.domain_scope_limited", {
                  count: allowedDomainIds.length,
                  defaultValue: `限 ${allowedDomainIds.length} 个域名`,
                })}
              </Badge>
            )}

            {domains.length > 0 && (
              <Select
                value={
                  selectedDomainId != null ? String(selectedDomainId) : "all"
                }
                onValueChange={(value) =>
                  setSelectedDomainId(value === "all" ? null : Number(value))
                }
              >
                <SelectTrigger
                  aria-label={t("console.domain_context.label", {
                    defaultValue: "域名上下文",
                  })}
                  className="h-8 w-[116px] sm:w-[180px] text-xs"
                >
                  <SelectValue
                    placeholder={t("console.domain_context.all", {
                      defaultValue: "全部域名",
                    })}
                  />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="all">
                    {t("console.domain_context.all", {
                      defaultValue: "全部域名",
                    })}
                  </SelectItem>
                  {domains.map((domain) => (
                    <SelectItem key={domain.id} value={String(domain.id)}>
                      {domain.fqdn}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            )}

            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => setCommandOpen(true)}
              className="h-8 gap-2 px-2.5 text-xs text-muted-foreground shrink-0 whitespace-nowrap"
            >
              <Search className="h-3.5 w-3.5" />
              <span className="hidden sm:inline">
                {t("console.command.trigger", { defaultValue: "快捷跳转..." })}
              </span>
              <kbd className="hidden lg:inline-flex items-center rounded border border-border bg-muted px-1 py-0.5 text-[10px] font-mono">
                ⌘K
              </kbd>
            </Button>
          </div>
        </header>

        {fullBleed ? (
          <main
            ref={mainRef}
            className="flex-1 min-h-0 flex flex-col overflow-hidden h-[calc(100vh-3rem)]"
          >
            {(publicStatus.quarantined || mfaRequiredForConsole) && (
              <div className="shrink-0 px-5 sm:px-6 pt-4 space-y-3">
                {publicStatus.quarantined && (
                  <InlineAlert
                    variant="destructive"
                    message={t("restore.quarantine_banner")}
                  />
                )}
                {mfaRequiredForConsole && (
                  <InlineAlert
                    variant="warning"
                    message={t("console.mfa_required_banner", {
                      defaultValue:
                        "请先完成双因素认证 (MFA) 配置后，再访问管理控制台功能。",
                    })}
                  />
                )}
              </div>
            )}
            <div className="flex-1 min-h-0 flex flex-col overflow-hidden">
              {children ?? <Outlet />}
            </div>
          </main>
        ) : (
          <main ref={mainRef} className="flex-1 overflow-y-auto">
            <div className="max-w-[1400px] w-full mx-auto px-5 sm:px-6 py-5">
              {publicStatus.quarantined && (
                <InlineAlert
                  variant="destructive"
                  className="mb-5"
                  message={t("restore.quarantine_banner")}
                />
              )}
              {mfaRequiredForConsole && (
                <InlineAlert
                  variant="warning"
                  className="mb-5"
                  message={t("console.mfa_required_banner", {
                    defaultValue:
                      "请先完成双因素认证 (MFA) 配置后，再访问管理控制台功能。",
                  })}
                />
              )}
              {children ?? <Outlet />}
            </div>
          </main>
        )}
      </div>

      <CommandPalette
        open={commandOpen}
        onOpenChange={setCommandOpen}
        routes={commandRoutes}
      />
    </div>
  );
}
