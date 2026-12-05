import "@/features/webmail-next/theme-vellum.css";
import {
  BrandAppearance,
  usePublicBrand,
} from "@/components/brand/public-brand";
import { usePublicStatus } from "@/features/auth/public-status";
import { ReactNode, useEffect, useState } from "react";
import { Link, useLocation } from "react-router-dom";
import { useTranslation } from "react-i18next";
import {
  Activity,
  Archive,
  AtSign,
  Bell,
  Blocks,
  Globe,
  Inbox,
  LayoutDashboard,
  MailCheck,
  Megaphone,
  Menu,
  ScrollText,
  SendHorizontal,
  ServerCog,
  ShieldCheck,
  Sparkles,
  Users,
} from "lucide-react";
import { useAuth } from "@/app/auth-context";
import { request } from "@/lib/api/client";
import { BrandTheme, ThemeInjector } from "@/components/brand/theme-injector";
import { AccountMenu } from "@/components/account-menu";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Sheet,
  SheetContent,
  SheetHeader,
  SheetTitle,
} from "@/components/ui/sheet";
import { useMailboxNative } from "@/features/webmail/use-mailbox-native";

interface ConsoleLayoutProps {
  children: ReactNode;
}

interface NavItem {
  name: string;
  href: string;
  icon: React.ComponentType<{ className?: string }>;
  permissions?: string[];
  matchPrefix?: boolean;
}

interface NavGroup {
  title: string;
  items: NavItem[];
}

export function ConsoleLayout({ children }: ConsoleLayoutProps) {
  const location = useLocation();
  const publicStatus = usePublicStatus();
  const publicBrand = usePublicBrand();
  const { t } = useTranslation();
  const { admin, isSuperAdmin, hasAnyPermission, domainScope, allowedDomainIds } =
    useAuth();
  const [brand, setBrand] = useState<{
    theme?: BrandTheme;
    logo_url?: string | null;
    primary_color?: string | null;
  } | null>(null);

  useEffect(() => {
    request<{
      theme?: {
        theme?: BrandTheme;
        logo_url?: string | null;
        primary_color?: string | null;
      };
    }>("/api/v1/tenants/current")
      .then((res) => setBrand(res.theme ?? null))
      .catch(() => {});
  }, []);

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
  const [mobileNavOpen, setMobileNavOpen] = useState(false);
  const { native: webmailNative } = useMailboxNative();

  const rawGroups: NavGroup[] = [
    {
      title: t("nav.group_overview", { defaultValue: "业务总览" }),
      items: [
        {
          name: t("layout.dashboard", { defaultValue: "控制台概览" }),
          href: "/console",
          icon: LayoutDashboard,
        },
        {
          name: t("nav.webmail", { defaultValue: "Webmail" }),
          href: webmailNative ? "/webmail/inbox" : "/webmail",
          icon: MailCheck,
        },
      ],
    },
    {
      title: t("nav.group_assets", { defaultValue: "邮件资产" }),
      items: [
        {
          name: t("layout.domains", { defaultValue: "域名管理" }),
          href: "/domains",
          icon: Globe,
          permissions: ["domains:read", "domains:write"],
          matchPrefix: true,
        },
        {
          name: t("layout.mailboxes", { defaultValue: "邮箱管理" }),
          href: "/mailboxes",
          icon: Inbox,
          permissions: ["mailboxes:read", "mailboxes:write"],
        },
        {
          name: t("layout.aliases", { defaultValue: "邮件别名" }),
          href: "/aliases",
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
          href: "/delivery",
          icon: SendHorizontal,
          permissions: ["delivery:read", "delivery:manage"],
        },
        {
          name: t("archive.title", { defaultValue: "邮件归档与撤回" }),
          href: "/archive",
          icon: Archive,
          permissions: ["archive:read", "archive:content", "archive:manage"],
        },
        {
          name: t("nav.marketing", { defaultValue: "群发营销" }),
          href: "/marketing",
          icon: Megaphone,
          permissions: ["marketing:read", "marketing:write"],
        },
        {
          name: t("nav.audit", { defaultValue: "审计日志" }),
          href: "/audit",
          icon: ScrollText,
          permissions: ["audit:read", "audit:export"],
        },
      ],
    },
    {
      title: t("nav.group_capabilities", { defaultValue: "能力与扩展" }),
      items: [
        {
          name: t("nav.ai", { defaultValue: "AI 模型与预算" }),
          href: "/ai",
          icon: Sparkles,
          permissions: ["ai:read", "ai:manage"],
        },
        {
          name: t("nav.open_platform_plugins", {
            defaultValue: "开放平台与插件",
          }),
          href: "/open-api",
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
          href: "/notifications",
          icon: Bell,
          permissions: ["notifications:read", "notifications:manage"],
        },
      ],
    },
    {
      title: t("nav.group_system", { defaultValue: "系统与权限" }),
      items: [
        {
          name: t("nav.admins", { defaultValue: "管理员与权限" }),
          href: "/admins",
          icon: Users,
          permissions: ["admins:read", "admins:manage"],
        },
        {
          name: t("nav.system", { defaultValue: "系统与运维" }),
          href: "/system",
          icon: ServerCog,
          permissions: [
            "system:read",
            "system:manage",
            "backup:read",
            "backup:manage",
          ],
        },
        {
          name: t("nav.monitoring", { defaultValue: "系统监控" }),
          href: "/dashboard/",
          icon: Activity,
          permissions: ["monitoring:read"],
          matchPrefix: true,
        },
      ],
    },
  ];

  const navGroups = rawGroups
    .map((group) => ({
      ...group,
      items: group.items.filter(
        (item) => !item.permissions || hasAnyPermission(...item.permissions),
      ),
    }))
    .filter((group) => group.items.length > 0);

  const presetKey = admin?.role_preset
    ? `admins.preset_${admin.role_preset}`
    : isSuperAdmin
      ? "admins.preset_super_admin"
      : "layout.console_admin";
  const presetLabel = t(presetKey, {
    defaultValue: admin?.role_preset ?? "Admin",
  });

  const renderNavLinks = (onNavigate?: () => void) => (
    <nav className="flex-1 overflow-y-auto px-3 py-2 space-y-4">
      {navGroups.map((group) => (
        <div key={group.title} className="space-y-1">
          <div className="px-3 py-1 text-[11px] font-semibold text-muted-foreground/70 uppercase tracking-wider">
            {group.title}
          </div>
          {group.items.map((item) => {
            const Icon = item.icon;
            const isActive = item.matchPrefix
              ? location.pathname === item.href ||
                location.pathname.startsWith(
                  item.href.endsWith("/") ? item.href : `${item.href}/`,
                )
              : location.pathname === item.href;
            return (
              <Link
                key={item.href}
                to={item.href}
                onClick={onNavigate}
                className={`flex items-center gap-3 px-3 py-2 text-sm font-medium rounded-md transition-colors ${
                  isActive
                    ? "bg-primary text-primary-foreground shadow-xs"
                    : "text-muted-foreground hover:bg-muted hover:text-foreground"
                }`}
              >
                <Icon className="h-4 w-4 shrink-0" />
                <span className="truncate">{item.name}</span>
              </Link>
            );
          })}
        </div>
      ))}
    </nav>
  );

  const renderSidebarBody = (onNavigate?: () => void) => (
    <>
      <div className="p-5 border-b flex items-center justify-between">
        <div className="flex items-center gap-2">
          {brandLogo ? (
            <img
              src={brandLogo}
              alt=""
              className="h-8 max-w-[120px] object-contain"
            />
          ) : (
            <div className="h-8 w-8 rounded bg-primary flex items-center justify-center text-primary-foreground font-bold">
              U
            </div>
          )}
          <div>
            <h1 className="text-base font-semibold leading-tight">
              {publicBrand?.name ?? "urMail"}
            </h1>
            <p className="text-xs text-muted-foreground truncate max-w-[140px]">
              {t("layout.admin_console", { defaultValue: "管理控制台" })}
            </p>
          </div>
        </div>
      </div>

      {renderNavLinks(onNavigate)}

      <div className="p-3 border-t">
        <AccountMenu
          currentSurface="console"
          className="w-full justify-between"
        />
      </div>
    </>
  );

  return (
    <div className="vellum-shell flex min-h-screen bg-background text-foreground">
      <BrandAppearance brand={publicBrand} applyTheme={false} />
      <ThemeInjector theme={brandTheme} />
      {/* Mobile drawer */}
      <Sheet open={mobileNavOpen} onOpenChange={setMobileNavOpen}>
        <SheetContent side="left" className="p-0 flex flex-col w-72">
          <SheetHeader className="sr-only">
            <SheetTitle>{publicBrand?.name ?? "urMail"}</SheetTitle>
          </SheetHeader>
          <div className="flex flex-col min-h-0 flex-1">
            {renderSidebarBody(() => setMobileNavOpen(false))}
          </div>
        </SheetContent>
      </Sheet>

      {/* Sidebar (persistent from md up) */}
      <aside className="hidden md:flex w-64 border-r bg-card flex-col shrink-0">
        {renderSidebarBody()}
      </aside>

      {/* Main Content Area */}
      <main className="flex-1 flex flex-col min-w-0 overflow-y-auto">
        <header className="min-h-14 border-b bg-card flex flex-wrap gap-2 items-center justify-between px-3 md:px-6 py-2 shrink-0">
          <div className="flex items-center gap-2 text-sm text-muted-foreground min-w-0">
            <Button
              variant="ghost"
              size="icon"
              aria-label={t("layout.open_menu")}
              className="md:hidden h-9 w-9 shrink-0"
              onClick={() => setMobileNavOpen(true)}
            >
              <Menu className="h-5 w-5" />
            </Button>
            <span className="font-semibold text-foreground truncate">
              {publicBrand?.name ?? "urMail"} ·{" "}
              {t("layout.admin_console", { defaultValue: "管理控制台" })}
            </span>
          </div>

          <div className="flex items-center gap-2 flex-wrap">
            {domainScope === "selected" && (
              <Badge variant="outline" className="text-xs font-medium">
                {t("admins.domain_scope_limited", {
                  count: allowedDomainIds.length,
                  defaultValue: `限 ${allowedDomainIds.length} 个域名`,
                })}
              </Badge>
            )}
            <div className="flex items-center gap-1.5 px-2.5 py-1 bg-amber-500/10 text-amber-600 rounded text-xs font-medium">
              <ShieldCheck className="h-3.5 w-3.5" />
              <span>{presetLabel}</span>
            </div>
          </div>
        </header>

        <div className="flex-1 p-3 sm:p-6 max-w-6xl w-full mx-auto">
          {publicStatus.quarantined && (
            <p
              role="alert"
              className="mb-4 rounded-md border border-destructive p-3 text-sm"
            >
              {t("restore.quarantine_banner")}
            </p>
          )}
          {children}
        </div>
      </main>
    </div>
  );
}
