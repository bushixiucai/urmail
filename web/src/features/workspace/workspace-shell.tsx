import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { useQuery } from "@tanstack/react-query";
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
  Globe,
  HelpCircle,
  Home,
  LogOut,
  Mail,
  Monitor,
  Moon,
  MoreHorizontal,
  Search,
  Settings,
  Sun,
} from "lucide-react";
import { useOptionalAuth } from "@/app/auth-context";
import { useI18nLocale } from "@/app/providers";
import { useOptionalThemeMode, type ThemeMode } from "@/app/theme-provider";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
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
  hasMailboxSession,
  listFolders,
  mailboxRequest,
} from "@/features/webmail/mailbox-api";
import { purgeClientSessionCaches } from "@/lib/query-client";
import { workspaceKeys } from "@/lib/query/workspace-keys";
import {
  normalizeWorkspaceApps,
  type WorkspaceAppsResponse,
} from "@/features/workspace/apps/workspace-apps-page";
import { WorkspaceCommandPalette } from "@/features/workspace/components/workspace-command-palette";
import { listTasks } from "@/features/workspace/tasks/api";
import {
  applyThemeBootstrapTokens,
  type ThemeBootstrapIdentity,
  type ThemeBootstrapOptions,
  type ThemeUserChoice,
} from "@/features/webmail-next/theme-tokens";
import type { UserAppearanceSyncPayload } from "@/features/webmail-next/use-webmail-preferences";
import { PluginSlotHost } from "@/features/webmail-next/extensions/plugin-slot-host";

export interface WorkspaceThemeUISlotAction {
  type?: string;
  entry?: string;
  iframe_url?: string;
  title_key?: string;
  title?: string;
  method?: string;
  path?: string;
  body?: unknown;
  route?: string;
  [key: string]: unknown;
}

export interface WorkspaceThemeUISlot {
  plugin_id: string;
  id?: string;
  slot: string;
  kind?: string;
  label_key?: string;
  label?: string;
  title_key?: string;
  title?: string;
  icon?: string;
  entry?: string;
  path?: string;
  iframe_url?: string;
  sandbox?: string[];
  action?: WorkspaceThemeUISlotAction;
  visible_when?: Record<string, unknown>;
  granted?: boolean;
  consent_required?: boolean;
}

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
  ui_slots?: WorkspaceThemeUISlot[];
  capabilities?: Record<string, string[]>;
}

export interface WorkspaceThemeContextValue {
  themeOptions?: ThemeBootstrapOptions;
  themeIdentity?: ThemeBootstrapIdentity;
  userChoice?: ThemeUserChoice;
  userPreferences?: UserAppearanceSyncPayload;
  uiSlots?: WorkspaceThemeUISlot[];
  capabilities?: Record<string, string[]>;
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

function formatBadgeCount(count: number): string {
  return count > 99 ? "99+" : String(count);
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
  const { locale, setLocale } = useI18nLocale();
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
  const [uiSlots, setUiSlots] = useState<WorkspaceThemeUISlot[] | undefined>(
    undefined,
  );
  const [capabilities, setCapabilities] = useState<
    Record<string, string[]> | undefined
  >(undefined);
  const [bootstrapReloadNonce, setBootstrapReloadNonce] = useState(0);
  const [userMenuOpen, setUserMenuOpen] = useState(false);
  const [mobileMenuOpen, setMobileMenuOpen] = useState(false);
  const [commandOpen, setCommandOpen] = useState(false);

  const mainRef = useRef<HTMLElement>(null);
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
        setUiSlots(Array.isArray(data.ui_slots) ? data.ui_slots : undefined);
        setCapabilities(
          data.capabilities && typeof data.capabilities === "object"
            ? data.capabilities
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
    if (mainRef.current) {
      mainRef.current.scrollTop = 0;
    }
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
  const mailboxScope = userEmail.toLowerCase();
  const queriesEnabled = Boolean(hasMailboxSession() || auth?.isAuthenticated);

  const foldersQuery = useQuery({
    queryKey: workspaceKeys.folders(mailboxScope),
    queryFn: () => listFolders({ withCounts: true }),
    staleTime: 30_000,
    retry: 1,
    enabled: queriesEnabled,
  });

  const tasksQuery = useQuery({
    queryKey: workspaceKeys.tasks(mailboxScope),
    queryFn: () => listTasks(),
    staleTime: 30_000,
    retry: 1,
    enabled: queriesEnabled,
  });

  const appsQuery = useQuery({
    queryKey: workspaceKeys.apps(mailboxScope),
    queryFn: async () => {
      const res = await mailboxRequest<WorkspaceAppsResponse>(
        "/api/v1/mailbox/workspace/apps",
      );
      return normalizeWorkspaceApps(res);
    },
    staleTime: 30_000,
    retry: 1,
    enabled: queriesEnabled,
  });

  const unreadMailCount = useMemo(() => {
    const folders = foldersQuery.data?.folders ?? [];
    const inbox = folders.find((f) => f.name.toUpperCase() === "INBOX");
    return inbox?.unseen ?? 0;
  }, [foldersQuery.data]);

  const { openTasksCount, hasOverdueTasks } = useMemo(() => {
    const tasks = tasksQuery.data ?? [];
    const nowMs = Date.now();
    let open = 0;
    let overdue = false;
    for (const task of tasks) {
      if (task.status !== "done" && task.status !== "archived") {
        open += 1;
        if (task.due_at && new Date(task.due_at).getTime() < nowMs) {
          overdue = true;
        }
      }
    }
    return { openTasksCount: open, hasOverdueTasks: overdue };
  }, [tasksQuery.data]);

  const connectedApps = useMemo(
    () => (appsQuery.data ?? []).filter((app) => app.connected),
    [appsQuery.data],
  );
  const pinnedApps = useMemo(() => connectedApps.slice(0, 4), [connectedApps]);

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
  const themeMode = themeCtx?.mode ?? "system";
  const colorModeLocked = Boolean(themeOptions?.color_mode_locked);
  const ThemeModeIcon =
    themeMode === "system" ? Monitor : resolvedTheme === "dark" ? Sun : Moon;

  const applyAndPersistThemeMode = (nextMode: ThemeMode) => {
    if (colorModeLocked || !themeCtx) return;
    themeCtx.setMode(nextMode);
    setUserPreferences((prev) =>
      prev ? { ...prev, theme_mode: nextMode } : undefined,
    );
    if (
      typeof fetch === "function" &&
      userPreferences &&
      (hasMailboxSession() || Boolean(auth?.isAuthenticated))
    ) {
      const headers: Record<string, string> = {
        "Content-Type": "application/json",
        Accept: "application/json",
      };
      const token = getMailboxToken();
      if (token) {
        headers.Authorization = `Bearer ${token}`;
      }
      const csrf = getCSRFToken();
      if (csrf) headers["X-CSRF-Token"] = csrf;
      const payload: Record<string, unknown> = {
        theme_mode: nextMode,
      };
      if (userPreferences.theme_id !== undefined) {
        payload.theme_id = userPreferences.theme_id;
      }
      if (userPreferences.density !== undefined) {
        payload.density = userPreferences.density;
      }
      if (userPreferences.split_mode !== undefined) {
        payload.split_mode = userPreferences.split_mode;
      }
      if (userPreferences.mail_paper_light !== undefined) {
        payload.mail_paper_light = userPreferences.mail_paper_light;
      }
      void fetch("/api/v1/mailbox/preferences/appearance", {
        method: "PUT",
        credentials: "include",
        headers,
        body: JSON.stringify(payload),
      }).catch(() => {
        // localStorage already persisted the choice.
      });
    }
  };

  const handleToggleTheme = () => {
    const nextMode: ThemeMode = resolvedTheme === "dark" ? "light" : "dark";
    applyAndPersistThemeMode(nextMode);
  };

  const themeContextValue = useMemo<WorkspaceThemeContextValue>(
    () => ({
      themeOptions,
      themeIdentity,
      userChoice,
      userPreferences,
      uiSlots,
      capabilities,
      reloadThemeBootstrap,
    }),
    [
      themeOptions,
      themeIdentity,
      userChoice,
      userPreferences,
      uiSlots,
      capabilities,
      reloadThemeBootstrap,
    ],
  );

  const isSettingsActive = location.pathname.startsWith("/workspace/settings");
  const isMobileMoreActive =
    location.pathname.startsWith("/workspace/contacts") ||
    location.pathname.startsWith("/workspace/directory") ||
    location.pathname.startsWith("/workspace/apps") ||
    isSettingsActive;

  return (
    <WorkspaceThemeContext.Provider value={themeContextValue}>
      <div
        data-radius={themeOptions?.radius ?? "standard"}
        data-font-stack={themeOptions?.font_stack ?? "system"}
        className="vellum-shell flex h-dvh w-full flex-col md:flex-row overflow-hidden bg-background text-foreground"
      >
        <BrandAppearance brand={effectiveBrand} applyTitle={false} />

        <aside
          data-testid="workspace-app-rail"
          className="hidden md:flex w-[68px] shrink-0 border-r border-border bg-muted/30 flex-col items-center justify-between py-3 overflow-y-auto overflow-x-hidden select-none z-40"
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

            <button
              type="button"
              data-testid="workspace-command-trigger"
              onClick={() => setCommandOpen(true)}
              aria-label={t("workspace.command.trigger_label", {
                defaultValue: "Search workspace (⌘K)",
              })}
              title={t("workspace.command.trigger_label", {
                defaultValue: "Search workspace (⌘K)",
              })}
              className="mb-1 flex h-7 w-full items-center justify-center gap-1 rounded-md border border-border/70 bg-background/80 px-1 text-[10px] font-medium text-muted-foreground hover:bg-muted hover:text-foreground transition-colors"
            >
              <Search className="h-3 w-3 shrink-0" />
              <span className="font-mono">⌘K</span>
            </button>

            {WORKSPACE_NAV_ITEMS.map((item) => {
              const Icon = item.icon;
              const label = t(item.labelKey);
              const isItemActive = isNavItemActive(item, location.pathname);
              const showMailBadge = item.id === "mail" && unreadMailCount > 0;
              const showTasksBadge = item.id === "tasks" && openTasksCount > 0;
              return (
                <NavLink
                  key={item.id}
                  to={item.to}
                  data-testid={`workspace-nav-${item.id}`}
                  aria-label={label}
                  title={label}
                  className={() =>
                    [
                      "relative flex w-full flex-col items-center justify-center gap-0.5 rounded-md px-1 py-1.5 text-[11px] leading-tight font-medium transition-colors",
                      isItemActive
                        ? "bg-accent text-accent-foreground shadow-sm"
                        : "text-muted-foreground hover:bg-muted hover:text-foreground",
                    ].join(" ")
                  }
                >
                  <Icon className="h-4 w-4 shrink-0" />
                  <span className="whitespace-nowrap text-center">{label}</span>
                  {showMailBadge && (
                    <span
                      data-testid="workspace-nav-mail-badge"
                      className="absolute right-1 top-0.5 inline-flex h-4 min-w-[16px] items-center justify-center rounded-full bg-primary px-1 text-[10px] font-semibold leading-none text-primary-foreground"
                    >
                      {formatBadgeCount(unreadMailCount)}
                    </span>
                  )}
                  {showTasksBadge && (
                    <span
                      data-testid="workspace-nav-tasks-badge"
                      className={[
                        "absolute right-1 top-0.5 inline-flex h-4 min-w-[16px] items-center justify-center rounded-full px-1 text-[10px] font-semibold leading-none",
                        hasOverdueTasks
                          ? "bg-destructive text-destructive-foreground"
                          : "bg-muted-foreground/20 text-foreground",
                      ].join(" ")}
                    >
                      {formatBadgeCount(openTasksCount)}
                    </span>
                  )}
                </NavLink>
              );
            })}

            {pinnedApps.length > 0 && (
              <>
                <div className="my-1 h-px w-8 bg-border" aria-hidden="true" />
                {pinnedApps.map((app) => {
                  const appLabel = app.name?.trim() || app.plugin_id;
                  const appTo = `/workspace/apps/${encodeURIComponent(app.plugin_id)}`;
                  const isAppActive =
                    location.pathname === appTo ||
                    location.pathname.startsWith(`${appTo}/`);
                  return (
                    <NavLink
                      key={app.plugin_id}
                      to={appTo}
                      data-testid={`workspace-pinned-app-${app.plugin_id}`}
                      aria-label={appLabel}
                      title={appLabel}
                      className={() =>
                        [
                          "flex w-full flex-col items-center justify-center gap-0.5 rounded-md px-1 py-1.5 text-[10px] leading-tight font-medium transition-colors",
                          isAppActive
                            ? "bg-accent text-accent-foreground shadow-sm"
                            : "text-muted-foreground hover:bg-muted hover:text-foreground",
                        ].join(" ")
                      }
                    >
                      <span className="flex h-5 w-5 items-center justify-center rounded bg-primary/10 text-[10px] font-semibold text-primary">
                        {appLabel.charAt(0).toUpperCase()}
                      </span>
                      <span className="max-w-full truncate text-center">
                        {appLabel}
                      </span>
                    </NavLink>
                  );
                })}
              </>
            )}
            <PluginSlotHost
              slot="workspace.sidebar.nav@1"
              excludeCapabilities={["ai.assistant@1", "mail.source@1"]}
            />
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

            <div className="mt-1">
              <DropdownMenu open={userMenuOpen} onOpenChange={setUserMenuOpen}>
                <DropdownMenuTrigger asChild>
                  <button
                    type="button"
                    data-testid="workspace-user-menu-btn"
                    aria-label={userEmail || t("workspace.nav.account_menu")}
                    title={userEmail || t("workspace.nav.account_menu")}
                    className="flex h-9 w-9 items-center justify-center rounded-full bg-primary/15 text-primary text-xs font-semibold hover:bg-primary/25 transition-colors"
                  >
                    {userInitials(userEmail, auth?.user?.display_name)}
                  </button>
                </DropdownMenuTrigger>
                <DropdownMenuContent
                  side="right"
                  align="end"
                  sideOffset={8}
                  data-testid="workspace-user-menu"
                  className="w-56"
                >
                  {userEmail && (
                    <>
                      <DropdownMenuLabel className="font-normal">
                        <div
                          data-testid="workspace-user-email"
                          className="text-xs font-medium text-foreground truncate"
                        >
                          {userEmail}
                        </div>
                      </DropdownMenuLabel>
                      <DropdownMenuSeparator />
                    </>
                  )}
                  <DropdownMenuGroup>
                    <DropdownMenuSub>
                      <DropdownMenuSubTrigger>
                        <Globe className="h-3.5 w-3.5 text-muted-foreground" />
                        <span className="flex-1">
                          {t("appearance.language")}
                        </span>
                        <span className="text-[11px] text-muted-foreground">
                          {locale === "en" ? "EN" : "中文"}
                        </span>
                      </DropdownMenuSubTrigger>
                      <DropdownMenuSubContent>
                        <DropdownMenuRadioGroup
                          value={locale}
                          onValueChange={(value) => setLocale(value)}
                        >
                          <DropdownMenuRadioItem value="zh-CN">
                            简体中文
                          </DropdownMenuRadioItem>
                          <DropdownMenuRadioItem value="en">
                            English
                          </DropdownMenuRadioItem>
                        </DropdownMenuRadioGroup>
                      </DropdownMenuSubContent>
                    </DropdownMenuSub>

                    <DropdownMenuSub>
                      <DropdownMenuSubTrigger disabled={colorModeLocked}>
                        <ThemeModeIcon className="h-3.5 w-3.5 text-muted-foreground" />
                        <span className="flex-1">{t("appearance.theme")}</span>
                        <span className="text-[11px] text-muted-foreground">
                          {themeMode === "system"
                            ? t("appearance.system")
                            : themeMode === "dark"
                              ? t("appearance.dark")
                              : t("appearance.light")}
                        </span>
                      </DropdownMenuSubTrigger>
                      <DropdownMenuSubContent>
                        <DropdownMenuRadioGroup
                          value={themeMode}
                          onValueChange={(value) =>
                            applyAndPersistThemeMode(value as ThemeMode)
                          }
                        >
                          <DropdownMenuRadioItem value="light">
                            {t("appearance.light")}
                          </DropdownMenuRadioItem>
                          <DropdownMenuRadioItem value="dark">
                            {t("appearance.dark")}
                          </DropdownMenuRadioItem>
                          <DropdownMenuRadioItem value="system">
                            {t("appearance.system")}
                          </DropdownMenuRadioItem>
                        </DropdownMenuRadioGroup>
                      </DropdownMenuSubContent>
                    </DropdownMenuSub>
                  </DropdownMenuGroup>
                  <DropdownMenuSeparator />
                  <DropdownMenuItem asChild>
                    <Link
                      to="/workspace/mail?guides=1"
                      data-testid="workspace-user-help"
                      className="flex w-full items-center gap-2 text-xs"
                    >
                      <HelpCircle className="h-3.5 w-3.5 text-muted-foreground" />
                      <span>{t("workspace.nav.help")}</span>
                    </Link>
                  </DropdownMenuItem>
                  <DropdownMenuItem
                    data-testid="workspace-sign-out"
                    onSelect={() => void handleSignOut()}
                    className="flex w-full items-center gap-2 text-xs text-destructive focus:bg-destructive/10 focus:text-destructive"
                  >
                    <LogOut className="h-3.5 w-3.5" />
                    <span>{t("workspace.nav.sign_out")}</span>
                  </DropdownMenuItem>
                </DropdownMenuContent>
              </DropdownMenu>
            </div>
          </div>
        </aside>

        <main
          ref={mainRef}
          className="flex min-w-0 min-h-0 flex-1 flex-col overflow-auto"
        >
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
              className={[
                "flex flex-col items-center justify-center gap-0.5 rounded-md px-2 py-1 text-[10px] leading-tight font-medium transition-colors",
                isMobileMoreActive
                  ? "text-primary font-semibold"
                  : "text-muted-foreground hover:text-foreground",
              ].join(" ")}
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
                className="absolute bottom-full right-1 mb-2 z-50 w-60 max-h-[70dvh] overflow-y-auto rounded-lg border border-border bg-popover text-popover-foreground shadow-lg py-1.5"
              >
                {userEmail && (
                  <div className="px-3 py-2 border-b border-border">
                    <div className="text-xs font-medium text-foreground truncate">
                      {userEmail}
                    </div>
                  </div>
                )}
                <button
                  type="button"
                  role="menuitem"
                  data-testid="workspace-mobile-command-trigger"
                  onClick={() => {
                    setMobileMenuOpen(false);
                    setCommandOpen(true);
                  }}
                  className="flex w-full items-center justify-between gap-2 px-3 py-2 text-xs text-foreground hover:bg-muted transition-colors"
                >
                  <span className="flex items-center gap-2">
                    <Search className="h-3.5 w-3.5 text-muted-foreground" />
                    <span>
                      {t("workspace.command.open", {
                        defaultValue: "Quick search",
                      })}
                    </span>
                  </span>
                  <kbd className="rounded border border-border bg-muted px-1 py-0.5 text-[10px] font-mono text-muted-foreground">
                    ⌘K
                  </kbd>
                </button>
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
                <div className="my-1 border-t border-border px-3 py-1.5">
                  <div className="mb-1 flex items-center gap-1.5 text-[11px] font-medium text-muted-foreground">
                    <Globe className="h-3 w-3" />
                    <span>{t("appearance.language")}</span>
                  </div>
                  <div className="grid grid-cols-2 gap-1">
                    <button
                      type="button"
                      role="menuitemradio"
                      aria-checked={locale === "zh-CN"}
                      onClick={() => {
                        setLocale("zh-CN");
                        setMobileMenuOpen(false);
                      }}
                      className={[
                        "rounded px-2 py-1 text-xs transition-colors",
                        locale === "zh-CN"
                          ? "bg-accent text-accent-foreground font-medium"
                          : "text-foreground hover:bg-muted",
                      ].join(" ")}
                    >
                      简体中文
                    </button>
                    <button
                      type="button"
                      role="menuitemradio"
                      aria-checked={locale === "en"}
                      onClick={() => {
                        setLocale("en");
                        setMobileMenuOpen(false);
                      }}
                      className={[
                        "rounded px-2 py-1 text-xs transition-colors",
                        locale === "en"
                          ? "bg-accent text-accent-foreground font-medium"
                          : "text-foreground hover:bg-muted",
                      ].join(" ")}
                    >
                      English
                    </button>
                  </div>
                </div>
                <div className="my-1 border-t border-border px-3 py-1.5">
                  <div className="mb-1 flex items-center gap-1.5 text-[11px] font-medium text-muted-foreground">
                    <ThemeModeIcon className="h-3 w-3" />
                    <span>{t("appearance.theme")}</span>
                  </div>
                  <div className="grid grid-cols-3 gap-1">
                    {(["light", "dark", "system"] as const).map((m) => (
                      <button
                        key={m}
                        type="button"
                        role="menuitemradio"
                        aria-checked={themeMode === m}
                        disabled={colorModeLocked}
                        onClick={() => {
                          applyAndPersistThemeMode(m);
                          setMobileMenuOpen(false);
                        }}
                        className={[
                          "rounded px-1.5 py-1 text-[11px] transition-colors disabled:opacity-40",
                          themeMode === m
                            ? "bg-accent text-accent-foreground font-medium"
                            : "text-foreground hover:bg-muted",
                        ].join(" ")}
                      >
                        {t(`appearance.${m}`)}
                      </button>
                    ))}
                  </div>
                </div>
                <Link
                  to="/workspace/mail?guides=1"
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

      <WorkspaceCommandPalette
        open={commandOpen}
        onOpenChange={setCommandOpen}
        apps={connectedApps}
        isAdmin={isAdmin}
      />
    </WorkspaceThemeContext.Provider>
  );
}
