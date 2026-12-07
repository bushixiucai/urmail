import { Link, NavLink, Outlet, useLocation, useNavigate } from "react-router-dom";
import { useTranslation } from "react-i18next";
import {
  Blocks,
  BookUser,
  Building2,
  Calendar,
  CheckSquare,
  FileText,
  LogOut,
  Mail,
} from "lucide-react";
import { useOptionalAuth } from "@/app/auth-context";
import {
  BrandAppearance,
  safeBrandURL,
  usePublicBrand,
} from "@/components/brand/public-brand";
import {
  clearMailboxSession,
  getMailboxAddress,
} from "@/features/webmail/mailbox-api";
import { Button } from "@/components/ui/button";

interface NavItem {
  id: string;
  to: string;
  labelKey: string;
  icon: typeof Mail;
}

const WORKSPACE_NAV_ITEMS: NavItem[] = [
  { id: "mail", to: "/workspace/mail", labelKey: "workspace.nav.mail", icon: Mail },
  {
    id: "calendar",
    to: "/workspace/calendar",
    labelKey: "workspace.nav.calendar",
    icon: Calendar,
  },
  {
    id: "contacts",
    to: "/workspace/contacts",
    labelKey: "workspace.nav.contacts",
    icon: BookUser,
  },
  {
    id: "tasks",
    to: "/workspace/tasks",
    labelKey: "workspace.nav.tasks",
    icon: CheckSquare,
  },
  {
    id: "notes",
    to: "/workspace/notes",
    labelKey: "workspace.nav.notes",
    icon: FileText,
  },
  {
    id: "apps",
    to: "/workspace/apps",
    labelKey: "workspace.nav.apps",
    icon: Blocks,
  },
];

export function WorkspaceShell() {
  const { t } = useTranslation();
  const auth = useOptionalAuth();
  const brand = usePublicBrand();
  const location = useLocation();
  const navigate = useNavigate();

  const isAdmin = Boolean(
    auth?.isAuthenticated && (auth.isAdmin || auth.admin),
  );
  const brandName =
    brand?.name?.trim() || t("workspace.context.brand_default");
  const logoUrl = safeBrandURL(brand?.logo_url);
  const userEmail = auth?.user?.email || getMailboxAddress() || "";

  const activeNav =
    WORKSPACE_NAV_ITEMS.find((item) =>
      location.pathname.startsWith(item.to),
    ) ?? WORKSPACE_NAV_ITEMS[0];

  const handleSignOut = async () => {
    clearMailboxSession();
    if (auth?.logout) {
      await auth.logout();
    }
    navigate("/login", { replace: true });
  };

  return (
    <div className="flex h-screen w-screen overflow-hidden bg-background text-foreground">
      <BrandAppearance brand={brand} applyTitle={false} />

      <aside
        data-testid="workspace-app-rail"
        className="w-16 shrink-0 border-r border-border bg-muted/30 flex flex-col items-center justify-between py-3 select-none"
      >
        <div className="flex flex-col items-center gap-1.5 w-full px-1.5">
          <Link
            to="/workspace/mail"
            className="mb-2 flex h-9 w-9 items-center justify-center rounded-lg bg-primary text-primary-foreground font-bold text-sm"
            title={brandName}
          >
            {logoUrl ? (
              <img
                src={logoUrl}
                alt={brandName}
                className="h-6 w-6 object-contain"
              />
            ) : (
              brandName.charAt(0)
            )}
          </Link>

          {WORKSPACE_NAV_ITEMS.map((item) => {
            const Icon = item.icon;
            const label = t(item.labelKey);
            return (
              <NavLink
                key={item.id}
                to={item.to}
                data-testid={`workspace-nav-${item.id}`}
                aria-label={label}
                className={({ isActive }) =>
                  [
                    "flex w-full flex-col items-center justify-center gap-0.5 rounded-md px-1 py-1.5 text-[11px] font-medium transition-colors",
                    isActive
                      ? "bg-accent text-accent-foreground shadow-sm"
                      : "text-muted-foreground hover:bg-muted hover:text-foreground",
                  ].join(" ")
                }
              >
                <Icon className="h-4 w-4 shrink-0" />
                <span className="truncate max-w-full">{label}</span>
              </NavLink>
            );
          })}
        </div>

        <div className="flex flex-col items-center gap-1.5 w-full px-1.5">
          {isAdmin && (
            <Link
              to="/console"
              data-testid="workspace-nav-console"
              aria-label={t("workspace.nav.console")}
              title={t("workspace.nav.console")}
              className="flex w-full flex-col items-center justify-center gap-0.5 rounded-md px-1 py-1.5 text-[11px] font-medium text-muted-foreground hover:bg-muted hover:text-foreground transition-colors"
            >
              <Building2 className="h-4 w-4 shrink-0" />
              <span className="truncate max-w-full">
                {t("workspace.nav.console")}
              </span>
            </Link>
          )}
          <button
            type="button"
            data-testid="workspace-sign-out"
            onClick={() => void handleSignOut()}
            aria-label={t("workspace.nav.sign_out")}
            title={t("workspace.nav.sign_out")}
            className="flex w-full flex-col items-center justify-center gap-0.5 rounded-md px-1 py-1.5 text-[11px] font-medium text-muted-foreground hover:bg-destructive/10 hover:text-destructive transition-colors"
          >
            <LogOut className="h-4 w-4 shrink-0" />
            <span className="truncate max-w-full">
              {t("workspace.nav.sign_out")}
            </span>
          </button>
        </div>
      </aside>

      <div className="flex min-w-0 flex-1 flex-col overflow-hidden">
        <header
          data-testid="workspace-context-bar"
          className="flex h-11 shrink-0 items-center justify-between border-b border-border bg-card px-4"
        >
          <div className="flex items-center gap-2 min-w-0">
            <span className="text-sm font-semibold truncate">{brandName}</span>
            <span className="text-muted-foreground text-xs">/</span>
            <span className="text-sm text-muted-foreground truncate">
              {t(activeNav.labelKey)}
            </span>
          </div>
          <div className="flex items-center gap-3">
            {userEmail && (
              <span
                data-testid="workspace-user-email"
                className="text-xs text-muted-foreground truncate max-w-[220px]"
              >
                {userEmail}
              </span>
            )}
            {isAdmin && (
              <Button asChild size="sm" variant="outline" className="h-7 text-xs">
                <Link to="/console">{t("workspace.context.admin_console")}</Link>
              </Button>
            )}
          </div>
        </header>

        <main className="flex min-h-0 flex-1 flex-col overflow-auto">
          <Outlet />
        </main>
      </div>
    </div>
  );
}
