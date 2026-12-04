import "@/features/webmail-next/theme-vellum.css";
import { ReactNode, useState } from "react";
import { Link, useLocation, useNavigate } from "react-router-dom";
import { useTranslation } from "react-i18next";
import {
  Activity,
  Archive,
  Blocks,
  LayoutDashboard,
  Building2,
  Globe,
  Cpu,
  Headphones,
  ShieldCheck,
  AlertTriangle,
  Menu,
} from "lucide-react";
import { useAssumedTenant } from "@/lib/assumed-tenant";
import { AccountMenu } from "@/components/account-menu";
import { Button } from "@/components/ui/button";
import {
  Sheet,
  SheetContent,
  SheetHeader,
  SheetTitle,
} from "@/components/ui/sheet";

interface PlatformAdminLayoutProps {
  children: ReactNode;
}

export function PlatformAdminLayout({ children }: PlatformAdminLayoutProps) {
  const location = useLocation();
  const navigate = useNavigate();
  const { t } = useTranslation();
  const { assumedTenant, exitAssumeTenant } = useAssumedTenant();
  const [mobileNavOpen, setMobileNavOpen] = useState(false);

  const currentTab =
    new URLSearchParams(location.search).get("tab") || "overview";
  const isSupportPage = location.pathname.startsWith("/platform/support");
  const isOpenPlatformPage =
    location.pathname.startsWith("/platform/open-api") ||
    location.pathname.startsWith("/open-platform");

  const navigation = [
    {
      id: "overview",
      name: t("page.platform.tab_overview", { defaultValue: "平台概览" }),
      href: "/platform?tab=overview",
      icon: LayoutDashboard,
      active: !isSupportPage && !isOpenPlatformPage && currentTab === "overview",
    },
    {
      id: "tenants",
      name: t("page.platform.tab_tenants", { defaultValue: "租户管理" }),
      href: "/platform?tab=tenants",
      icon: Building2,
      active: !isSupportPage && !isOpenPlatformPage && currentTab === "tenants",
    },
    {
      id: "brands",
      name: t("page.platform.tab_brands", { defaultValue: "品牌与主机" }),
      href: "/platform?tab=brands",
      icon: Globe,
      active: !isSupportPage && !isOpenPlatformPage && currentTab === "brands",
    },
    {
      id: "settings",
      name: t("page.platform.tab_settings", { defaultValue: "AI 与系统配置" }),
      href: "/platform?tab=settings",
      icon: Cpu,
      active: !isSupportPage && !isOpenPlatformPage && currentTab === "settings",
    },
    {
      id: "backup",
      name: t("page.platform.tab_backup", { defaultValue: "备份与恢复" }),
      href: "/platform?tab=backup",
      icon: Archive,
      active: !isSupportPage && !isOpenPlatformPage && currentTab === "backup",
    },
    {
      id: "open_platform",
      name: t("page.platform.tab_open_platform", {
        defaultValue: "开放平台与插件",
      }),
      href: "/platform/open-api",
      icon: Blocks,
      active: isOpenPlatformPage,
    },
    {
      id: "support",
      name: t("page.platform.tab_support", { defaultValue: "平台工单" }),
      href: "/platform/support",
      icon: Headphones,
      active: isSupportPage,
    },
    {
      id: "monitoring",
      name: t("page.platform.tab_monitoring", { defaultValue: "系统监控" }),
      href: "/dashboard/",
      icon: Activity,
      active: location.pathname.startsWith("/dashboard"),
    },
  ];

  const handleExitAssume = () => {
    void exitAssumeTenant().then(() => {
      navigate("/platform?tab=tenants");
    });
  };

  const renderNavLinks = (onNavigate?: () => void) => (
    <nav
      className="flex-1 p-3 space-y-1.5"
      aria-label="Platform Admin Navigation"
    >
      {navigation.map((item) => {
        const Icon = item.icon;
        return (
          <Link
            key={item.id}
            to={item.href}
            onClick={onNavigate}
            className={`flex items-center gap-3 px-3.5 py-2.5 text-sm font-medium rounded-lg transition-colors ${
              item.active
                ? "bg-primary text-primary-foreground shadow-xs"
                : "text-muted-foreground hover:bg-muted hover:text-foreground"
            }`}
          >
            <Icon className="h-4 w-4 shrink-0" />
            <span className="truncate">{item.name}</span>
          </Link>
        );
      })}
    </nav>
  );

  const renderSidebarBody = (onNavigate?: () => void) => (
    <>
      <div className="p-4 border-b flex items-center justify-between bg-card/60">
        <div className="flex items-center gap-2.5 min-w-0">
          <div className="h-9 w-9 rounded-lg bg-primary/10 text-primary flex items-center justify-center font-bold shrink-0 border border-primary/20">
            <ShieldCheck className="h-5 w-5" />
          </div>
          <div className="min-w-0">
            <h1 className="text-sm font-semibold leading-tight truncate">
              {t("layout.platform_admin", { defaultValue: "平台超管后台" })}
            </h1>
            <p className="text-[11px] text-muted-foreground font-mono truncate">
              urMail Admin Console
            </p>
          </div>
        </div>
      </div>

      {renderNavLinks(onNavigate)}

      <div className="p-3 border-t bg-card/40">
        <AccountMenu
          currentSurface="platform"
          className="w-full justify-between"
        />
      </div>
    </>
  );

  return (
    <div className="vellum-shell flex min-h-screen bg-background text-foreground">
      {/* Mobile drawer */}
      <Sheet open={mobileNavOpen} onOpenChange={setMobileNavOpen}>
        <SheetContent side="left" className="p-0 flex flex-col w-72">
          <SheetHeader className="sr-only">
            <SheetTitle>Platform Admin</SheetTitle>
          </SheetHeader>
          <div className="flex flex-col min-h-0 flex-1">
            {renderSidebarBody(() => setMobileNavOpen(false))}
          </div>
        </SheetContent>
      </Sheet>

      {/* Desktop Persistent Sidebar */}
      <aside className="hidden md:flex w-64 border-r bg-card flex-col shrink-0">
        {renderSidebarBody()}
      </aside>

      {/* Main Content Area */}
      <main className="flex-1 flex flex-col min-w-0 overflow-y-auto">
        {/* Assume Tenant Warning Banner */}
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
              onClick={handleExitAssume}
            >
              {t("page.platform.exit_assume", {
                defaultValue: "退出视察返回平台",
              })}
            </Button>
          </div>
        )}

        {/* Top Header */}
        <header className="min-h-14 border-b bg-card/60 backdrop-blur-xs flex flex-wrap gap-2 items-center justify-between px-3 md:px-6 py-2 shrink-0">
          <div className="flex items-center gap-2 text-sm min-w-0">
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
              {t("page.platform.title", { defaultValue: "平台超管工作台" })}
            </span>
            <span className="text-muted-foreground">/</span>
            <span className="text-xs text-muted-foreground truncate">
              {isSupportPage
                ? t("page.platform.tab_support", { defaultValue: "平台工单" })
                : isOpenPlatformPage
                  ? t("page.platform.tab_open_platform", {
                      defaultValue: "开放平台与插件",
                    })
                  : navigation.find((n) => n.id === currentTab)?.name}
            </span>
          </div>

          <div className="flex items-center gap-2">
            <div className="flex items-center gap-1.5 px-2.5 py-1 bg-amber-500/10 text-amber-700 border border-amber-500/20 rounded-md text-xs font-medium">
              <ShieldCheck className="h-3.5 w-3.5" />
              {t("layout.platform_admin", { defaultValue: "平台超级管理员" })}
            </div>
          </div>
        </header>

        {/* Content Container */}
        <div className="flex-1 p-3 sm:p-6 max-w-7xl w-full mx-auto">
          {children}
        </div>
      </main>
    </div>
  );
}
