import { useTranslation } from "react-i18next";
import {
  Mail,
  Calendar,
  BookUser,
  Settings,
  HelpCircle,
  LogOut,
  Building2,
  Activity,
} from "lucide-react";
import { useOptionalAuth } from "@/app/auth-context";
import { AccountMenu } from "@/components/account-menu";

export type AppSuiteModule = "mail" | "calendar" | "contacts";

interface WebmailAppRailProps {
  activeModule: AppSuiteModule;
  onSelectModule: (mod: AppSuiteModule) => void;
  onOpenSettings: () => void;
  onOpenHelp?: () => void;
  onLogout: () => void;
}

export function WebmailAppRail({
  activeModule,
  onSelectModule,
  onOpenSettings,
  onOpenHelp,
  onLogout,
}: WebmailAppRailProps) {
  const { t } = useTranslation();
  const auth = useOptionalAuth();
  const canOpenConsole = Boolean(
    auth?.isAuthenticated && (auth.isAdmin || auth.admin),
  );
  const canOpenDashboard = Boolean(
    canOpenConsole && auth?.hasAnyPermission("monitoring:read"),
  );

  const items: Array<{
    id: AppSuiteModule;
    label: string;
    icon: typeof Mail;
  }> = [
    { id: "mail", label: t("webmail_next.app_mail", "Mail"), icon: Mail },
    {
      id: "calendar",
      label: t("webmail_next.app_calendar", "Calendar"),
      icon: Calendar,
    },
    {
      id: "contacts",
      label: t("contacts.title", "Contacts"),
      icon: BookUser,
    },
  ];

  return (
    <>
      <aside
        data-testid="webmail-app-rail"
        className="max-md:hidden w-12 shrink-0 border-r border-[var(--vellum-border)] bg-[var(--vellum-ground)] flex flex-col items-center justify-between py-2.5 select-none"
      >
        <div className="flex flex-col items-center gap-1.5">
          {items.map((item) => {
            const Icon = item.icon;
            const active = activeModule === item.id;
            return (
              <button
                key={item.id}
                data-testid={`app-rail-${item.id}`}
                type="button"
                onClick={() => onSelectModule(item.id)}
                title={item.label}
                aria-label={item.label}
                aria-current={active ? "page" : undefined}
                className={
                  active
                    ? "w-9 h-9 rounded-md flex items-center justify-center bg-[var(--vellum-surface)] border border-[var(--vellum-border-strong)] text-[var(--vellum-ink)] shadow-sm transition-colors"
                    : "w-9 h-9 rounded-md flex items-center justify-center text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-row-hover)] hover:text-[var(--vellum-ink)] transition-colors"
                }
              >
                <Icon className="w-[18px] h-[18px]" />
              </button>
            );
          })}
        </div>

        <div className="flex flex-col items-center gap-1.5">
          {canOpenConsole && (
            <button
              data-testid="app-rail-console"
              type="button"
              onClick={() => window.location.assign("/console/")}
              title={t("account_menu.admin_console", "Admin Console")}
              aria-label={t("account_menu.admin_console", "Admin Console")}
              className="w-9 h-9 rounded-md flex items-center justify-center text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-row-hover)] hover:text-[var(--vellum-ink)] transition-colors"
            >
              <Building2 className="w-[18px] h-[18px]" />
            </button>
          )}
          {canOpenDashboard && (
            <button
              data-testid="app-rail-dashboard"
              type="button"
              onClick={() =>
                window.location.assign("/dashboard/?__urmail_enter=1")
              }
              title={t("nav.monitoring", "System Monitoring")}
              aria-label={t("nav.monitoring", "System Monitoring")}
              className="w-9 h-9 rounded-md flex items-center justify-center text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-row-hover)] hover:text-[var(--vellum-ink)] transition-colors"
            >
              <Activity className="w-[18px] h-[18px]" />
            </button>
          )}
          {onOpenHelp && (
            <button
              data-testid="app-rail-help"
              type="button"
              onClick={onOpenHelp}
              title={t("webmail_next.client_guides", "Client Guides")}
              aria-label={t("webmail_next.client_guides", "Client Guides")}
              className="w-9 h-9 rounded-md flex items-center justify-center text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-row-hover)] hover:text-[var(--vellum-ink)] transition-colors"
            >
              <HelpCircle className="w-[18px] h-[18px]" />
            </button>
          )}
          <button
            data-testid="app-rail-settings"
            type="button"
            onClick={onOpenSettings}
            title={t("webmail_next.settings", "Settings")}
            aria-label={t("webmail_next.settings", "Settings")}
            className="w-9 h-9 rounded-md flex items-center justify-center text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-row-hover)] hover:text-[var(--vellum-ink)] transition-colors"
          >
            <Settings className="w-[18px] h-[18px]" />
          </button>
          <button
            data-testid="app-rail-logout"
            type="button"
            onClick={onLogout}
            title={t("webmail_next.logout", "Sign out")}
            aria-label={t("webmail_next.logout", "Sign out")}
            className="w-9 h-9 rounded-md flex items-center justify-center text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-danger-fill-soft)] hover:text-[var(--vellum-danger-text)] transition-colors"
          >
            <LogOut className="w-[18px] h-[18px]" />
          </button>
          <div className="pt-1 border-t border-[var(--vellum-border)]">
            <AccountMenu
              compact
              currentSurface="webmail"
              onSignOut={onLogout}
            />
          </div>
        </div>
      </aside>

      {/* Mobile bottom navigation bar (< 768px) */}
      <nav
        data-testid="webmail-mobile-bottom-nav"
        className="md:hidden fixed bottom-0 inset-x-0 z-30 h-12 border-t border-[var(--vellum-border)] bg-[var(--vellum-surface)] flex items-center justify-around px-2"
      >
        {items.map((item) => {
          const Icon = item.icon;
          const active = activeModule === item.id;
          return (
            <button
              key={item.id}
              type="button"
              onClick={() => onSelectModule(item.id)}
              className={
                active
                  ? "flex flex-col items-center justify-center gap-0.5 px-3 py-1 text-[11px] font-medium text-[var(--vellum-ink)]"
                  : "flex flex-col items-center justify-center gap-0.5 px-3 py-1 text-[11px] text-[var(--vellum-ink-secondary)]"
              }
            >
              <Icon className="w-4 h-4" />
              <span>{item.label}</span>
            </button>
          );
        })}
        <button
          type="button"
          onClick={onOpenSettings}
          className="flex flex-col items-center justify-center gap-0.5 px-3 py-1 text-[11px] text-[var(--vellum-ink-secondary)]"
        >
          <Settings className="w-4 h-4" />
          <span>{t("webmail_next.settings", "Settings")}</span>
        </button>
      </nav>
    </>
  );
}
