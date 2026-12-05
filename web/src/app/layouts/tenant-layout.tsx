import "@/features/webmail-next/theme-vellum.css";
import {
  BrandAppearance,
  usePublicBrand,
} from "@/components/brand/public-brand";
import { usePublicStatus } from "@/features/auth/public-status";
import { ReactNode, useEffect, useState } from "react";
import { Link, useLocation, useNavigate } from "react-router-dom";
import { useTranslation } from "react-i18next";
import {
  Archive,
  AtSign,
  Bell,
  Blocks,
  Building2,
  Globe,
  Inbox,
  KeyRound,
  LayoutDashboard,
  LifeBuoy,
  MailCheck,
  Megaphone,
  Menu,
  ScrollText,
  SendHorizontal,
  Sparkles,
  ShieldCheck,
  AlertTriangle,
} from "lucide-react";
import { useAssumedTenant } from "@/lib/assumed-tenant";
import { useAuth } from "@/app/auth-context";
import { request } from "@/lib/api/client";
import { BrandTheme, ThemeInjector } from "@/components/brand/theme-injector";
import { AccountMenu } from "@/components/account-menu";
import { Button } from "@/components/ui/button";
import {
  Sheet,
  SheetContent,
  SheetHeader,
  SheetTitle,
} from "@/components/ui/sheet";
import { useMailboxNative } from "@/features/webmail/use-mailbox-native";

interface TenantLayoutProps {
  children: ReactNode;
}

export function TenantLayout({ children }: TenantLayoutProps) {
  const location = useLocation();
  const navigate = useNavigate();
  const publicStatus = usePublicStatus();
  const publicBrand = usePublicBrand();
  const { t } = useTranslation();
  const { tenants, currentTenant, switchTenant, isAdmin } = useAuth();
  const { assumedTenant, exitAssumeTenant } = useAssumedTenant();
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

  interface NavItem {
    name: string;
    href: string;
    icon: React.ComponentType<{ className?: string }>;
  }

  interface NavGroup {
    title: string;
    items: NavItem[];
  }

  const navGroups: NavGroup[] = [
    {
      title: t("nav.group_overview", { defaultValue: "业务总览" }),
      items: [
        {
          name: t("layout.dashboard"),
          href: "/console",
          icon: LayoutDashboard,
        },
        {
          name: t("nav.webmail"),
          href: webmailNative ? "/webmail/inbox" : "/webmail",
          icon: MailCheck,
        },
      ],
    },
    {
      title: t("nav.group_assets", { defaultValue: "邮件资产" }),
      items: [
        { name: t("layout.domains"), href: "/domains", icon: Globe },
        { name: t("layout.mailboxes"), href: "/mailboxes", icon: Inbox },
        { name: t("layout.aliases"), href: "/aliases", icon: AtSign },
      ],
    },
    {
      title: t("nav.group_compliance", { defaultValue: "合规与外发" }),
      items: [
        { name: t("archive.title"), href: "/archive", icon: Archive },
        { name: t("delivery.title"), href: "/delivery", icon: SendHorizontal },
        { name: t("nav.marketing"), href: "/marketing", icon: Megaphone },
        { name: t("nav.audit"), href: "/audit", icon: ScrollText },
      ],
    },
    {
      title: t("nav.group_capabilities", { defaultValue: "增值能力" }),
      items: [
        ...(currentTenant?.role === "owner" || currentTenant?.role === "admin"
          ? [
              { name: t("nav.ai"), href: "/ai", icon: Sparkles },
              {
                name: t("nav.open_platform", { defaultValue: "开放平台" }),
                href: "/open-api",
                icon: Blocks,
              },
            ]
          : []),
        { name: t("nav.notifications"), href: "/notifications", icon: Bell },
        { name: t("nav.support"), href: "/support", icon: LifeBuoy },
      ],
    },
    {
      title: t("nav.group_organization", { defaultValue: "组织" }),
      items: [
        { name: t("layout.settings"), href: "/settings/mfa", icon: KeyRound },
        ...(isAdmin
          ? [{ name: t("nav.platform"), href: "/platform", icon: Building2 }]
          : []),
      ],
    },
  ];

  const renderNavLinks = (onNavigate?: () => void) => (
    <nav className="flex-1 overflow-y-auto px-3 py-2 space-y-4">
      {navGroups.map((group) => {
        if (!group.items.length) return null;
        return (
          <div key={group.title} className="space-y-1">
            <div className="px-3 py-1 text-[11px] font-semibold text-muted-foreground/70 uppercase tracking-wider">
              {group.title}
            </div>
            {group.items.map((item) => {
              const Icon = item.icon;
              const isActive =
                location.pathname === item.href ||
                (item.href === "/platform" && location.pathname === "/admin");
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
        );
      })}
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
            <p className="text-xs text-muted-foreground truncate max-w-[130px]">
              {currentTenant ? currentTenant.name : t("layout.tenant_console")}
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
        {assumedTenant && (
          <div
            role="alert"
            className="bg-amber-500/15 border-b border-amber-500/30 text-amber-950 px-4 py-2.5 flex flex-wrap items-center justify-between gap-2 text-xs sm:text-sm font-medium sticky top-0 z-30 backdrop-blur-xs"
          >
            <div className="flex items-center gap-2 min-w-0">
              <AlertTriangle className="h-4 w-4 text-amber-600 shrink-0" />
              <span className="truncate">
                {t("page.platform.assume_banner", {
                  defaultValue: `当前处于代入租户视察模式：${assumedTenant.name} (${assumedTenant.slug})。所有操作将作用于该租户数据。`,
                  name: assumedTenant.name,
                  slug: assumedTenant.slug,
                })}
              </span>
            </div>
            <Button
              size="sm"
              variant="outline"
              className="border-amber-500/50 bg-amber-500/10 hover:bg-amber-500/20 text-amber-950 h-7 text-xs font-semibold shrink-0"
              onClick={() => {
                void exitAssumeTenant().then(() => {
                  navigate("/platform?tab=tenants");
                  window.location.reload();
                });
              }}
            >
              {t("page.platform.exit_assume", {
                defaultValue: "退出视察返回平台",
              })}
            </Button>
          </div>
        )}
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
            <Building2 className="h-4 w-4 shrink-0" />
            <span>{t("layout.tenant")}</span>
            {tenants.length > 1 ? (
              <select
                aria-label={t("layout.select_tenant")}
                className="h-8 rounded-md border border-input bg-background px-2.5 py-0.5 text-xs font-semibold text-foreground shadow-xs focus:ring-1 focus:ring-ring"
                value={currentTenant?.id ?? ""}
                onChange={(e) => {
                  const selected = tenants.find(
                    (tenant) => tenant.id === Number(e.target.value),
                  );
                  if (selected) {
                    switchTenant(selected);
                  }
                }}
              >
                {tenants.map((tenant) => (
                  <option key={tenant.id} value={tenant.id}>
                    {tenant.name} (
                    {t(`status.${tenant.role}`, { defaultValue: tenant.role })})
                  </option>
                ))}
              </select>
            ) : (
              <span className="font-semibold text-foreground">
                {currentTenant ? currentTenant.name : t("layout.no_tenant")}
              </span>
            )}
          </div>

          {isAdmin && (
            <div className="flex items-center gap-1.5 px-2.5 py-1 bg-amber-500/10 text-amber-600 rounded text-xs font-medium">
              <ShieldCheck className="h-3.5 w-3.5" />
              {t("layout.platform_admin")}
            </div>
          )}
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
