import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import {
  Link,
  NavLink,
  Outlet,
  useLocation,
  useNavigate,
  useSearchParams,
} from "react-router-dom";
import { useTranslation } from "react-i18next";
import {
  Blocks,
  BookUser,
  Building2,
  Calendar,
  CheckSquare,
  FileText,
  HelpCircle,
  Home,
  LogOut,
  Mail,
  Moon,
  MoreHorizontal,
  Settings,
  Sun,
} from "lucide-react";
import { useOptionalAuth } from "@/app/auth-context";
import { useOptionalThemeMode } from "@/app/theme-provider";
import { useToast } from "@/components/ui/toast";
import { getCSRFToken } from "@/lib/api/client";
import {
  BrandAppearance,
  safeBrandURL,
  usePublicBrand,
} from "@/components/brand/public-brand";
import {
  clearMailboxSession,
  deleteMailboxSession,
  getMailboxAddress,
  getMailboxToken,
} from "@/features/webmail/mailbox-api";
import { purgeClientSessionCaches } from "@/lib/query-client";
import {
  applyThemeBootstrapTokens,
  type ThemeBootstrapIdentity,
  type ThemeBootstrapOptions,
  type ThemeUserChoice,
} from "@/features/webmail-next/theme-tokens";
import type { UserAppearanceSyncPayload } from "@/features/webmail-next/use-webmail-preferences";

interface ThemeBootstrapRecord {
  theme_type?: string;
  tokens?: unknown;
  options?: ThemeBootstrapOptions;
  identity?: ThemeBootstrapIdentity;
}

interface ThemeBootstrapResponse extends ThemeBootstrapRecord {
  theme?: ThemeBootstrapRecord;
  user_choice?: ThemeUserChoice;
  user_preferences?: UserAppearanceSyncPayload;
}

export interface WorkspaceThemeContextValue {
  themeOptions?: ThemeBootstrapOptions;
  themeIdentity?: ThemeBootstrapIdentity;
  userChoice?: ThemeUserChoice;
  userPreferences?: UserAppearanceSyncPayload;
  reloadThemeBootstrap: () => void;
}

const WorkspaceThemeContext = createContext<WorkspaceThemeContextValue | null>(
  null,
);

export function useWorkspaceTheme(): WorkspaceThemeContextValue | null {
  return useContext(WorkspaceThemeContext);
}

interface NavItem {
  id: string;
  to: string;
  labelKey: string;
  icon: typeof Mail;
  exact?: boolean;
  matchPrefixes?: string[];
}

const WORKSPACE_NAV_ITEMS: NavItem[] = [
  {
    id: "home",
    to: "/workspace",
    labelKey: "workspace.nav.home",
    icon: Home,
    exact: true,
  },
  {
    id: "mail",
    to: "/workspace/mail",
    labelKey: "workspace.nav.mail",
    icon: Mail,
  },
  {
    id: "calendar",
    to: "/workspace/calendar",
    labelKey: "workspace.nav.calendar",
    icon: Calendar,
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
    id: "contacts",
    to: "/workspace/contacts",
    labelKey: "workspace.nav.contacts",
    icon: BookUser,
    matchPrefixes: ["/workspace/contacts", "/workspace/directory"],
  },
  {
    id: "apps",
    to: "/workspace/apps",
    labelKey: "workspace.nav.apps",
    icon: Blocks,
  },
];

function isNavItemActive(item: NavItem, pathname: string): boolean {
  if (item.exact) {
    return pathname === item.to || pathname === `${item.to}/`;
  }
  return (item.matchPrefixes ?? [item.to]).some((prefix) =>
    pathname.startsWith(prefix),
  );
}

function userInitials(email: string, displayName?: string): string {
  const source = (displayName || email || "U").trim();
  const parts = source.split(/[\s@.]+/).filter(Boolean);
  if (parts.length >= 2) {
    return (parts[0].charAt(0) + parts[1].charAt(0)).toUpperCase();
  }
  return source.slice(0, 2).toUpperCase();
}

export function WorkspaceShell() {
  const { t } = useTranslation();
  const auth = useOptionalAuth();
  const themeCtx = useOptionalThemeMode();
  const { dismiss: dismissToasts } = useToast();
  const brand = usePublicBrand();
  const location = useLocation();
  const navigate = useNavigate();
  const [searchParams] = useSearchParams();

  const [themeOptions, setThemeOptions] = useState<
    ThemeBootstrapOptions | undefined
  >(undefined);
  const [themeIdentity, setThemeIdentity] = useState<
    ThemeBootstrapIdentity | undefined
  >(undefined);
  const [userChoice, setUserChoice] = useState<ThemeUserChoice | undefined>(
    undefined,
  );
  const [userPreferences, setUserPreferences] = useState<
    UserAppearanceSyncPayload | undefined
  >(undefined);
  const [bootstrapReloadNonce, setBootstrapReloadNonce] = useState(0);
  const [userMenuOpen, setUserMenuOpen] = useState(false);
  const [mobileMenuOpen, setMobileMenuOpen] = useState(false);

  const userMenuRef = useRef<HTMLDivElement>(null);
  const userMenuBtnRef = useRef<HTMLButtonElement>(null);
  const mobileMenuRef = useRef<HTMLDivElement>(null);
  const mobileMenuBtnRef = useRef<HTMLButtonElement>(null);

  const reloadThemeBootstrap = useCallback(() => {
    setBootstrapReloadNonce((n) => n + 1);
  }, []);

  const fallbackThemeParam = searchParams.get("fallback_theme");
  const previewThemeParam = searchParams.get("preview_theme");
  const themeBootstrapUrl = useMemo(() => {
    const query = new URLSearchParams();
    if (fallbackThemeParam === "1") {
      query.set("fallback_theme", "1");
    }
    if (previewThemeParam) {
      query.set("preview_theme", previewThemeParam);
    }
    const qs = query.toString();
    return qs
      ? `/api/v1/mailbox/theme/bootstrap?${qs}`
      : "/api/v1/mailbox/theme/bootstrap";
  }, [fallbackThemeParam, previewThemeParam]);

  useEffect(() => {
    return () => {
      if (typeof document !== "undefined") {
        document.getElementById("urmail-theme-tokens")?.remove();
        document.documentElement.removeAttribute("data-urmail-skin");
      }
    };
  }, []);

  useEffect(() => {
    if (typeof fetch !== "function" || typeof document === "undefined") {
      return;
    }
    let cancelled = false;
    const controller =
      typeof AbortController === "function" ? new AbortController() : null;

    const headers: Record<string, string> = {
      Accept: "application/json",
    };
    const token = getMailboxToken();
    if (token) {
      headers.Authorization = `Bearer ${token}`;
    }

    void fetch(themeBootstrapUrl, {
      method: "GET",
      credentials: "include",
      headers,
      signal: controller?.signal,
    })
      .then(async (res) => {
        if (!res || !res.ok || cancelled) return;
        const data = (await res.json()) as ThemeBootstrapResponse | null;
        if (cancelled || !data || typeof data !== "object") return;
        const theme =
          data.theme && typeof data.theme === "object" ? data.theme : data;
        const nextOptions = data.options ?? theme.options;
        const nextIdentity = data.identity ?? theme.identity;
        setThemeOptions(
          nextOptions && typeof nextOptions === "object"
            ? nextOptions
            : undefined,
        );
        setThemeIdentity(
          nextIdentity && typeof nextIdentity === "object"
            ? nextIdentity
            : undefined,
        );
        setUserChoice(
          data.user_choice && typeof data.user_choice === "object"
            ? data.user_choice
            : undefined,
        );
        setUserPreferences(
          data.user_preferences && typeof data.user_preferences === "object"
            ? data.user_preferences
            : undefined,
        );
        const skinTokens = theme.theme_type === "skin" ? theme.tokens : {};
        applyThemeBootstrapTokens(skinTokens, nextIdentity);
      })
      .catch(() => {
        // Ignore network/abort errors gracefully so tests & fallback stay intact.
      });

    return () => {
      cancelled = true;
      controller?.abort();
    };
  }, [themeBootstrapUrl, bootstrapReloadNonce]);

  useEffect(() => {
    if (!themeCtx) return;
    if (
      themeOptions?.color_mode_locked &&
      (themeOptions.color_mode_default === "light" ||
        themeOptions.color_mode_default === "dark") &&
      themeCtx.mode !== themeOptions.color_mode_default
    ) {
      themeCtx.setMode(themeOptions.color_mode_default);
    }
  }, [
    themeCtx,
    themeOptions?.color_mode_locked,
    themeOptions?.color_mode_default,
  ]);

  useEffect(() => {
    dismissToasts();
    setMobileMenuOpen(false);
  }, [location.pathname, dismissToasts]);

  useEffect(() => {
    if (!mobileMenuOpen) return;
    const handlePointerDown = (e: MouseEvent) => {
      const target = e.target as Node | null;
      if (
        target &&
        !mobileMenuRef.current?.contains(target) &&
        !mobileMenuBtnRef.current?.contains(target)
      ) {
        setMobileMenuOpen(false);
      }
    };
    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        setMobileMenuOpen(false);
        mobileMenuBtnRef.current?.focus();
      }
    };
    document.addEventListener("mousedown", handlePointerDown);
    window.addEventListener("keydown", handleKeyDown);
    return () => {
      document.removeEventListener("mousedown", handlePointerDown);
      window.removeEventListener("keydown", handleKeyDown);
    };
  }, [mobileMenuOpen]);

  useEffect(() => {
    if (!userMenuOpen) return;
    const handlePointerDown = (e: MouseEvent) => {
      const target = e.target as Node | null;
      if (
        target &&
        !userMenuRef.current?.contains(target) &&
        !userMenuBtnRef.current?.contains(target)
      ) {
        setUserMenuOpen(false);
      }
    };
    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        setUserMenuOpen(false);
        userMenuBtnRef.current?.focus();
      }
    };
    document.addEventListener("mousedown", handlePointerDown);
    window.addEventListener("keydown", handleKeyDown);
    return () => {
      document.removeEventListener("mousedown", handlePointerDown);
      window.removeEventListener("keydown", handleKeyDown);
    };
  }, [userMenuOpen]);

  const effectiveBrand = useMemo(() => {
    if (!brand || (!themeIdentity?.site_name && !themeIdentity?.logo_url)) {
      return brand;
    }
    return {
      ...brand,
      ...(themeIdentity.site_name ? { name: themeIdentity.site_name } : {}),
      ...(themeIdentity.logo_url ? { logo_url: themeIdentity.logo_url } : {}),
    };
  }, [brand, themeIdentity]);

  const isAdmin = Boolean(
    auth?.isAuthenticated && (auth.isAdmin || auth.admin),
  );
  const brandName =
    effectiveBrand?.name?.trim() ||
    themeIdentity?.site_name?.trim() ||
    t("workspace.context.brand_default");
  const logoUrl = safeBrandURL(effectiveBrand?.logo_url);
  const userEmail = auth?.user?.email || getMailboxAddress() || "";

  const activeNav = WORKSPACE_NAV_ITEMS.find((item) =>
    isNavItemActive(item, location.pathname),
  );

  const activeSectionLabel = location.pathname.startsWith("/workspace/settings")
    ? t("workspace.nav.settings")
    : t((activeNav ?? WORKSPACE_NAV_ITEMS[0]).labelKey);

  useEffect(() => {
    if (typeof document !== "undefined") {
      document.title = `${activeSectionLabel} · ${brandName}`;
    }
  }, [activeSectionLabel, brandName]);

  const handleSignOut = async () => {
    setUserMenuOpen(false);
    try {
      await Promise.allSettled([deleteMailboxSession(), auth?.logout()]);
    } finally {
      clearMailboxSession();
      purgeClientSessionCaches();
      navigate("/login", { replace: true });
    }
  };

  const resolvedTheme = themeCtx?.resolvedTheme ?? "light";
  const colorModeLocked = Boolean(themeOptions?.color_mode_locked);
  const handleToggleTheme = () => {
    if (colorModeLocked || !themeCtx) return;
    const nextMode = resolvedTheme === "dark" ? "light" : "dark";
    themeCtx.setMode(nextMode);
    setUserPreferences((prev) =>
      prev ? { ...prev, theme_mode: nextMode } : { theme_mode: nextMode },
    );
    const token = getMailboxToken();
    if (typeof fetch === "function" && token) {
      const headers: Record<string, string> = {
        "Content-Type": "application/json",
        Accept: "application/json",
        Authorization: `Bearer ${token}`,
      };
      const csrf = getCSRFToken();
      if (csrf) headers["X-CSRF-Token"] = csrf;
      void fetch("/api/v1/mailbox/preferences/appearance", {
        method: "PUT",
        credentials: "include",
        headers,
        body: JSON.stringify({
          theme_id: userPreferences?.theme_id ?? "",
          theme_mode: nextMode,
          density: userPreferences?.density ?? "compact",
          split_mode: userPreferences?.split_mode ?? "vertical",
          mail_paper_light: userPreferences?.mail_paper_light ?? true,
        }),
      }).catch(() => {
        // localStorage already persisted the choice.
      });
    }
  };

  const themeContextValue = useMemo<WorkspaceThemeContextValue>(
    () => ({
      themeOptions,
      themeIdentity,
      userChoice,
      userPreferences,
      reloadThemeBootstrap,
    }),
    [
      themeOptions,
      themeIdentity,
      userChoice,
      userPreferences,
      reloadThemeBootstrap,
    ],
  );

  const isSettingsActive = location.pathname.startsWith("/workspace/settings");

  return (
    <WorkspaceThemeContext.Provider value={themeContextValue}>
      <div className="flex h-screen w-screen flex-col md:flex-row overflow-hidden bg-background text-foreground">
        <BrandAppearance brand={effectiveBrand} applyTitle={false} />

        <aside
          data-testid="workspace-app-rail"
          className="hidden md:flex w-[68px] shrink-0 border-r border-border bg-muted/30 flex-col items-center justify-between py-3 select-none z-40"
        >
          <div className="flex flex-col items-center gap-1.5 w-full px-1">
            <Link
              to="/workspace"
              className="mb-2 flex h-9 w-9 items-center justify-center rounded-lg bg-primary text-primary-foreground font-bold text-sm"
              title={brandName}
              aria-label={brandName}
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
              const isItemActive = isNavItemActive(item, location.pathname);
              return (
                <NavLink
                  key={item.id}
                  to={item.to}
                  data-testid={`workspace-nav-${item.id}`}
                  aria-label={label}
                  title={label}
                  className={() =>
                    [
                      "flex w-full flex-col items-center justify-center gap-0.5 rounded-md px-1 py-1.5 text-[11px] leading-tight font-medium transition-colors",
                      isItemActive
                        ? "bg-accent text-accent-foreground shadow-sm"
                        : "text-muted-foreground hover:bg-muted hover:text-foreground",
                    ].join(" ")
                  }
                >
                  <Icon className="h-4 w-4 shrink-0" />
                  <span className="whitespace-nowrap text-center">{label}</span>
                </NavLink>
              );
            })}
          </div>

          <div className="flex flex-col items-center gap-1.5 w-full px-1.5">
            <Link
              to="/workspace/settings"
              data-testid="workspace-nav-settings"
              aria-label={t("workspace.nav.settings")}
              title={t("workspace.nav.settings")}
              className={[
                "flex h-9 w-9 items-center justify-center rounded-md transition-colors",
                isSettingsActive
                  ? "bg-accent text-accent-foreground shadow-sm"
                  : "text-muted-foreground hover:bg-muted hover:text-foreground",
              ].join(" ")}
            >
              <Settings className="h-4 w-4 shrink-0" />
            </Link>

            {isAdmin && (
              <Link
                to="/console"
                data-testid="workspace-nav-console"
                aria-label={t("workspace.nav.console")}
                title={t("workspace.nav.console")}
                className="flex h-9 w-9 items-center justify-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground transition-colors"
              >
                <Building2 className="h-4 w-4 shrink-0" />
              </Link>
            )}

            <button
              type="button"
              data-testid="workspace-theme-toggle"
              onClick={handleToggleTheme}
              disabled={colorModeLocked}
              aria-label={t("workspace.nav.toggle_theme")}
              title={t("workspace.nav.toggle_theme")}
              className="flex h-9 w-9 items-center justify-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-40 disabled:pointer-events-none transition-colors"
            >
              {resolvedTheme === "dark" ? (
                <Sun className="h-4 w-4 shrink-0" />
              ) : (
                <Moon className="h-4 w-4 shrink-0" />
              )}
            </button>

            <div className="relative mt-1">
              <button
                ref={userMenuBtnRef}
                type="button"
                data-testid="workspace-user-menu-btn"
                onClick={() => setUserMenuOpen((prev) => !prev)}
                aria-haspopup="menu"
                aria-expanded={userMenuOpen}
                aria-label={userEmail || t("workspace.nav.account_menu")}
                title={userEmail || t("workspace.nav.account_menu")}
                className="flex h-9 w-9 items-center justify-center rounded-full bg-primary/15 text-primary text-xs font-semibold hover:bg-primary/25 transition-colors"
              >
                {userInitials(userEmail, auth?.user?.display_name)}
              </button>

              {userMenuOpen && (
                <div
                  ref={userMenuRef}
                  role="menu"
                  data-testid="workspace-user-menu"
                  className="absolute bottom-0 left-full ml-2 z-50 w-56 rounded-lg border border-border bg-popover text-popover-foreground shadow-lg py-1.5"
                >
                  {userEmail && (
                    <div className="px-3 py-2 border-b border-border">
                      <div
                        data-testid="workspace-user-email"
                        className="text-xs font-medium text-foreground truncate"
                      >
                        {userEmail}
                      </div>
                    </div>
                  )}
                  <Link
                    to="/webmail/help"
                    role="menuitem"
                    data-testid="workspace-user-help"
                    onClick={() => setUserMenuOpen(false)}
                    className="flex w-full items-center gap-2 px-3 py-2 text-xs text-foreground hover:bg-muted transition-colors"
                  >
                    <HelpCircle className="h-3.5 w-3.5 text-muted-foreground" />
                    <span>{t("workspace.nav.help")}</span>
                  </Link>
                  <button
                    type="button"
                    role="menuitem"
                    data-testid="workspace-sign-out"
                    onClick={() => void handleSignOut()}
                    className="flex w-full items-center gap-2 px-3 py-2 text-xs text-destructive hover:bg-destructive/10 transition-colors"
                  >
                    <LogOut className="h-3.5 w-3.5" />
                    <span>{t("workspace.nav.sign_out")}</span>
                  </button>
                </div>
              )}
            </div>
          </div>
        </aside>

        <main className="flex min-w-0 min-h-0 flex-1 flex-col overflow-auto">
          <Outlet />
        </main>

        {/* Mobile bottom navigation bar (< md) */}
        <nav
          data-testid="workspace-mobile-bar"
          aria-label={t("workspace.nav.mobile_nav", "Workspace navigation")}
          className="md:hidden relative shrink-0 border-t border-border bg-muted/30 flex items-center justify-around px-1 h-14 select-none z-40"
        >
          {WORKSPACE_NAV_ITEMS.slice(0, 5).map((item) => {
            const Icon = item.icon;
            const label = t(item.labelKey);
            const isItemActive = isNavItemActive(item, location.pathname);
            return (
              <NavLink
                key={item.id}
                to={item.to}
                data-testid={`workspace-mobile-nav-${item.id}`}
                aria-label={label}
                className={() =>
                  [
                    "flex min-w-0 flex-1 flex-col items-center justify-center gap-0.5 rounded-md px-1 py-1 text-[10px] leading-tight font-medium transition-colors",
                    isItemActive
                      ? "text-primary font-semibold"
                      : "text-muted-foreground hover:text-foreground",
                  ].join(" ")
                }
              >
                <Icon className="h-4 w-4 shrink-0" />
                <span className="truncate max-w-full">{label}</span>
              </NavLink>
            );
          })}

          <div className="relative flex flex-1 justify-center">
            <button
              ref={mobileMenuBtnRef}
              type="button"
              data-testid="workspace-mobile-more-btn"
              onClick={() => setMobileMenuOpen((prev) => !prev)}
              aria-haspopup="menu"
              aria-expanded={mobileMenuOpen}
              aria-label={t("workspace.nav.account_menu")}
              className="flex flex-col items-center justify-center gap-0.5 rounded-md px-2 py-1 text-[10px] leading-tight font-medium text-muted-foreground hover:text-foreground transition-colors"
            >
              <MoreHorizontal className="h-4 w-4 shrink-0" />
              <span className="truncate">
                {t("workspace.nav.more", "More")}
              </span>
            </button>

            {mobileMenuOpen && (
              <div
                ref={mobileMenuRef}
                role="menu"
                data-testid="workspace-mobile-menu"
                className="absolute bottom-full right-1 mb-2 z-50 w-56 rounded-lg border border-border bg-popover text-popover-foreground shadow-lg py-1.5"
              >
                {userEmail && (
                  <div className="px-3 py-2 border-b border-border">
                    <div className="text-xs font-medium text-foreground truncate">
                      {userEmail}
                    </div>
                  </div>
                )}
                {WORKSPACE_NAV_ITEMS.slice(5).map((item) => {
                  const Icon = item.icon;
                  return (
                    <Link
                      key={item.id}
                      to={item.to}
                      role="menuitem"
                      onClick={() => setMobileMenuOpen(false)}
                      className="flex w-full items-center gap-2 px-3 py-2 text-xs text-foreground hover:bg-muted transition-colors"
                    >
                      <Icon className="h-3.5 w-3.5 text-muted-foreground" />
                      <span>{t(item.labelKey)}</span>
                    </Link>
                  );
                })}
                <Link
                  to="/workspace/settings"
                  role="menuitem"
                  onClick={() => setMobileMenuOpen(false)}
                  className="flex w-full items-center gap-2 px-3 py-2 text-xs text-foreground hover:bg-muted transition-colors"
                >
                  <Settings className="h-3.5 w-3.5 text-muted-foreground" />
                  <span>{t("workspace.nav.settings")}</span>
                </Link>
                {isAdmin && (
                  <Link
                    to="/console"
                    role="menuitem"
                    onClick={() => setMobileMenuOpen(false)}
                    className="flex w-full items-center gap-2 px-3 py-2 text-xs text-foreground hover:bg-muted transition-colors"
                  >
                    <Building2 className="h-3.5 w-3.5 text-muted-foreground" />
                    <span>{t("workspace.nav.console")}</span>
                  </Link>
                )}
                <button
                  type="button"
                  role="menuitem"
                  disabled={colorModeLocked}
                  onClick={() => {
                    handleToggleTheme();
                    setMobileMenuOpen(false);
                  }}
                  className="flex w-full items-center gap-2 px-3 py-2 text-xs text-foreground hover:bg-muted disabled:opacity-40 transition-colors"
                >
                  {resolvedTheme === "dark" ? (
                    <Sun className="h-3.5 w-3.5 text-muted-foreground" />
                  ) : (
                    <Moon className="h-3.5 w-3.5 text-muted-foreground" />
                  )}
                  <span>{t("workspace.nav.toggle_theme")}</span>
                </button>
                <Link
                  to="/webmail/help"
                  role="menuitem"
                  onClick={() => setMobileMenuOpen(false)}
                  className="flex w-full items-center gap-2 px-3 py-2 text-xs text-foreground hover:bg-muted transition-colors"
                >
                  <HelpCircle className="h-3.5 w-3.5 text-muted-foreground" />
                  <span>{t("workspace.nav.help")}</span>
                </Link>
                <button
                  type="button"
                  role="menuitem"
                  onClick={() => {
                    setMobileMenuOpen(false);
                    void handleSignOut();
                  }}
                  className="flex w-full items-center gap-2 px-3 py-2 text-xs text-destructive hover:bg-destructive/10 transition-colors"
                >
                  <LogOut className="h-3.5 w-3.5" />
                  <span>{t("workspace.nav.sign_out")}</span>
                </button>
              </div>
            )}
          </div>
        </nav>
      </div>
    </WorkspaceThemeContext.Provider>
  );
}
