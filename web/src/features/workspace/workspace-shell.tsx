import {
  BuiltinAccessContext,
  canOpenBuiltin,
  useBuiltinAccess,
} from "./builtin-access";
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type MouseEvent as ReactMouseEvent,
} from "react";
import { useQuery } from "@tanstack/react-query";
import {
  Link,
  NavLink,
  Outlet,
  useLocation,
  useNavigate,
} from "react-router-dom";
import { useTranslation } from "react-i18next";
import {
  AlertTriangle,
  AppWindow,
  ArrowDown,
  ArrowUp,
  ArrowUpRight,
  Bell,
  Blocks,
  BookUser,
  Bot,
  Brain,
  Building2,
  Calendar,
  CheckSquare,
  ChevronsUpDown,
  FileText,
  Folder,
  Globe,
  HelpCircle,
  Home,
  Inbox,
  Layers,
  LogOut,
  Mail,
  MailPlus,
  Menu,
  MessageSquare,
  Monitor,
  Moon,
  MoreHorizontal,
  Pin,
  Puzzle,
  RefreshCw,
  Search,
  Send,
  Settings,
  Shield,
  SlidersHorizontal,
  Sparkles,
  Sun,
  Users,
  Wand2,
  Zap,
  type LucideIcon,
} from "lucide-react";
import { useOptionalAuth } from "@/app/auth-context";
import { request } from "@/lib/api/client";
import { useWorkspaceDocumentMarker } from "./use-workspace-document-marker";
import { prefetchConsoleShell } from "@/app/surface-prefetch";
import {
  scheduleWorkspaceIdlePrefetch,
  workspacePrefetchHandlers,
  workspaceRouteIdForPath,
} from "@/app/workspace-route-prefetch";
import { SidebarBrandHeader } from "@/components/sidebar-brand-header";
import { useI18nLocale } from "@/app/providers";
import { useOptionalThemeMode, type ThemeMode } from "@/app/theme-provider";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from "@/components/ui/tooltip";
import { useToast } from "@/components/ui/toast";
import {
  BrandAppearance,
  safeBrandURL,
  usePublicBrand,
} from "@/components/brand/public-brand";
import {
  clearMailboxSession,
  deleteMailboxSession,
  getMailboxAddress,
  hasMailboxSession,
  listFolders,
  mailboxRequest,
} from "@/features/webmail/mailbox-api";
import { purgeClientSessionCaches } from "@/lib/query-client";
import { workspaceKeys } from "@/lib/query/workspace-keys";
import {
  normalizeWorkspaceApps,
  type NormalizedWorkspaceAppItem,
  type WorkspaceAppsResponse,
} from "@/features/workspace/apps/workspace-apps-model";
import { isSafePluginIconUrl } from "@/features/workspace/components/plugin-icon";
import { WorkspaceCommandPalette } from "@/features/workspace/components/workspace-command-palette";
import { listTasks } from "@/features/workspace/tasks/api";
import {
  PINNED_APPS_STORAGE_KEY,
  SIDEBAR_MODE_STORAGE_KEY,
  persistAppearancePreference,
  readStoredPinnedApps,
  readStoredSidebarMode,
  writeStorageValue,
  type SidebarMode,
} from "./workspace-storage";
import { cn } from "@/lib/utils";
import {
  vellumCard,
  vellumNavItem,
  vellumNavItemActive,
} from "./components/vellum";
import { WorkspaceRuntimeProvider } from "./workspace-runtime";
import { useWorkspaceTheme } from "./workspace-theme-context";
import { NotificationBell } from "./notification-bell";

export {
  useWorkspaceTheme,
  type ThemeBootstrapPreview,
  type WorkspaceThemeContextValue,
} from "./workspace-theme-context";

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
    matchPrefixes: ["/workspace/apps", "/workspace/mcp-confirmations"],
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

const APP_ICON_MAP: Record<string, { key: string; Icon: LucideIcon }> = {
  mail: { key: "mail", Icon: Mail },
  email: { key: "mail", Icon: Mail },
  envelope: { key: "mail", Icon: Mail },
  "mail-plus": { key: "mail-plus", Icon: MailPlus },
  inbox: { key: "inbox", Icon: Inbox },
  send: { key: "send", Icon: Send },
  "paper-plane": { key: "send", Icon: Send },
  bot: { key: "bot", Icon: Bot },
  robot: { key: "bot", Icon: Bot },
  sparkles: { key: "sparkles", Icon: Sparkles },
  sparkle: { key: "sparkles", Icon: Sparkles },
  ai: { key: "sparkles", Icon: Sparkles },
  wand: { key: "wand", Icon: Wand2 },
  "wand-2": { key: "wand", Icon: Wand2 },
  wand2: { key: "wand", Icon: Wand2 },
  magic: { key: "wand", Icon: Wand2 },
  brain: { key: "brain", Icon: Brain },
  refresh: { key: "refresh", Icon: RefreshCw },
  "refresh-cw": { key: "refresh", Icon: RefreshCw },
  sync: { key: "refresh", Icon: RefreshCw },
  message: { key: "message", Icon: MessageSquare },
  "message-square": { key: "message", Icon: MessageSquare },
  chat: { key: "message", Icon: MessageSquare },
  bell: { key: "bell", Icon: Bell },
  notification: { key: "bell", Icon: Bell },
  notifications: { key: "bell", Icon: Bell },
  notify: { key: "bell", Icon: Bell },
  globe: { key: "globe", Icon: Globe },
  web: { key: "globe", Icon: Globe },
  calendar: { key: "calendar", Icon: Calendar },
  users: { key: "users", Icon: Users },
  contacts: { key: "users", Icon: Users },
  folder: { key: "folder", Icon: Folder },
  shield: { key: "shield", Icon: Shield },
  security: { key: "shield", Icon: Shield },
  zap: { key: "zap", Icon: Zap },
  automation: { key: "zap", Icon: Zap },
  layers: { key: "layers", Icon: Layers },
  "check-square": { key: "tasks", Icon: CheckSquare },
  tasks: { key: "tasks", Icon: CheckSquare },
  "file-text": { key: "notes", Icon: FileText },
  notes: { key: "notes", Icon: FileText },
  blocks: { key: "blocks", Icon: Blocks },
  search: { key: "search", Icon: Search },
  settings: { key: "settings", Icon: Settings },
  "app-window": { key: "app-window", Icon: AppWindow },
  puzzle: { key: "puzzle", Icon: Puzzle },
};

function normalizeIconToken(raw?: string | null): string {
  if (typeof raw !== "string") return "";
  return raw
    .trim()
    .toLowerCase()
    .replace(/[_\s]+/g, "-");
}

function resolveAppIconFromToken(
  raw?: string | null,
): { key: string; Icon: LucideIcon } | undefined {
  const token = normalizeIconToken(raw);
  if (!token) return undefined;
  return APP_ICON_MAP[token];
}

function resolveAppIconFromCapabilities(
  app: NormalizedWorkspaceAppItem,
): { key: string; Icon: LucideIcon } | undefined {
  const capabilities = [
    ...(Array.isArray(app.provides) ? app.provides : []),
    ...(Array.isArray(app.delegated_scopes) ? app.delegated_scopes : []),
    ...(Array.isArray(app.granted_scopes) ? app.granted_scopes : []),
  ].map((entry) => entry.trim().toLowerCase());

  if (
    capabilities.some(
      (cap) =>
        cap.startsWith("ai.") ||
        cap.startsWith("ai:") ||
        cap.startsWith("summary@") ||
        cap.includes("assistant"),
    ) ||
    (app.name ?? "").toLowerCase().includes("ai")
  ) {
    return { key: "sparkles", Icon: Sparkles };
  }
  if (
    capabilities.some(
      (cap) =>
        cap.startsWith("mail.source") ||
        cap.startsWith("source.mail") ||
        cap.includes("sync"),
    )
  ) {
    return { key: "refresh", Icon: RefreshCw };
  }
  if (
    capabilities.some(
      (cap) =>
        cap.startsWith("approval.channel") ||
        cap.startsWith("notify.") ||
        cap.startsWith("notification") ||
        cap.startsWith("messaging.") ||
        cap.startsWith("chat.") ||
        cap.startsWith("bot."),
    )
  ) {
    return { key: "send", Icon: Send };
  }
  if (
    capabilities.some(
      (cap) =>
        cap.startsWith("auth.") ||
        cap.startsWith("auth:") ||
        cap.startsWith("security."),
    )
  ) {
    return { key: "shield", Icon: Shield };
  }
  if (
    capabilities.some(
      (cap) => cap.startsWith("calendar.") || cap.startsWith("calendar:"),
    )
  ) {
    return { key: "calendar", Icon: Calendar };
  }
  if (
    capabilities.some(
      (cap) => cap.startsWith("mail.") || cap.startsWith("mail:"),
    )
  ) {
    return { key: "inbox", Icon: Inbox };
  }
  for (const cap of capabilities) {
    if (cap.startsWith("contacts.") || cap.startsWith("contacts:")) {
      return { key: "users", Icon: Users };
    }
    if (cap.startsWith("tasks.") || cap.startsWith("tasks:")) {
      return { key: "tasks", Icon: CheckSquare };
    }
    if (cap.startsWith("notes.") || cap.startsWith("notes:")) {
      return { key: "notes", Icon: FileText };
    }
    if (cap.startsWith("storage.") || cap.startsWith("files.")) {
      return { key: "folder", Icon: Folder };
    }
    if (cap.startsWith("webhook.") || cap.startsWith("workflow.")) {
      return { key: "zap", Icon: Zap };
    }
  }
  return undefined;
}

function resolvePinnedAppIcon(app: NormalizedWorkspaceAppItem): {
  key: string;
  Icon: LucideIcon;
} {
  const withMeta = app as NormalizedWorkspaceAppItem & {
    icon?: string;
    category?: string;
    nav?: { icon?: string };
  };
  return (
    resolveAppIconFromToken(withMeta.icon) ??
    resolveAppIconFromToken(withMeta.nav?.icon) ??
    resolveAppIconFromToken(withMeta.category) ??
    resolveAppIconFromCapabilities(app) ?? {
      key: "app-window",
      Icon: AppWindow,
    }
  );
}

function PinnedAppIcon({
  app,
  className = "h-4 w-4 shrink-0",
}: {
  app: NormalizedWorkspaceAppItem;
  className?: string;
}) {
  const safeUrl = isSafePluginIconUrl(app.icon_url)
    ? app.icon_url.trim()
    : null;
  const [imgFailed, setImgFailed] = useState(false);

  useEffect(() => {
    setImgFailed(false);
  }, [safeUrl]);

  if (safeUrl && !imgFailed) {
    return (
      <img
        src={safeUrl}
        alt=""
        aria-hidden="true"
        data-icon="custom"
        className={[className, "object-contain"].filter(Boolean).join(" ")}
        onError={() => setImgFailed(true)}
      />
    );
  }

  const { key, Icon } = resolvePinnedAppIcon(app);
  return <Icon className={className} data-icon={key} aria-hidden="true" />;
}

function getAppLabel(
  app: NormalizedWorkspaceAppItem,
  t: (key: string, opts?: Record<string, unknown>) => string,
  i18n?: { exists?: (key: string) => boolean },
): string {
  const fallback = app.name?.trim() || app.plugin_id;
  const slug = app.plugin_id.replace(/^urmail-/, "");
  const underscoreId = app.plugin_id.replace(/-/g, "_");
  const underscoreSlug = slug.replace(/-/g, "_");
  const candidates = Array.from(
    new Set(
      [
        `plugin.${app.plugin_id}.name`,
        `plugin.${underscoreId}.name`,
        `plugin.${slug}.name`,
        `plugin.${underscoreSlug}.name`,
      ].filter((k): k is string => Boolean(k && k.trim())),
    ),
  );
  if (typeof i18n?.exists === "function") {
    for (const key of candidates) {
      if (i18n.exists(key)) {
        return String(t(key, { defaultValue: fallback }));
      }
    }
  }
  return fallback;
}

function userInitials(email: string, displayName?: string): string {
  const source = (displayName || email || "U").trim();
  const parts = source.split(/[\s@.]+/).filter(Boolean);
  if (parts.length >= 2) {
    return (parts[0].charAt(0) + parts[1].charAt(0)).toUpperCase();
  }
  return source.slice(0, 2).toUpperCase();
}

const EMPTY_HIDDEN_CORE_APPS: string[] = [];
const THEME_CYCLE: readonly ThemeMode[] = ["light", "dark", "system"];
const THEME_OPTIONS: ReadonlyArray<{
  mode: ThemeMode;
  iconName: "sun" | "moon" | "monitor";
  Icon: LucideIcon;
  defaultLabel: string;
}> = [
  { mode: "light", iconName: "sun", Icon: Sun, defaultLabel: "Light" },
  { mode: "dark", iconName: "moon", Icon: Moon, defaultLabel: "Dark" },
  {
    mode: "system",
    iconName: "monitor",
    Icon: Monitor,
    defaultLabel: "System",
  },
];
const noopPatchUserPreferences = () => {};

function WorkspaceShellDefault() {
  useWorkspaceDocumentMarker();
  const builtinAccess = useBuiltinAccess();
  const { t, i18n } = useTranslation();
  const { locale, setLocale } = useI18nLocale();
  const auth = useOptionalAuth();
  const themeCtx = useOptionalThemeMode();
  const { dismiss: dismissToasts } = useToast();
  const brand = usePublicBrand();
  const location = useLocation();
  const navigate = useNavigate();
  const workspace = useWorkspaceTheme();
  if (!workspace) {
    throw new Error("WorkspaceShellDefault requires WorkspaceRuntimeProvider");
  }
  const {
    themeOptions,
    themeIdentity,
    hiddenCoreApps = EMPTY_HIDDEN_CORE_APPS,
    bootstrapVersion = 0,
    userPreferences,
    patchUserPreferences = noopPatchUserPreferences,
  } = workspace;

  const [userMenuOpen, setUserMenuOpen] = useState(false);
  const [mobileMenuAnchor, setMobileMenuAnchor] = useState<
    "header" | "more" | null
  >(null);
  const mobileMenuOpen = mobileMenuAnchor !== null;
  const [commandOpen, setCommandOpen] = useState(false);
  const [managePinnedOpen, setManagePinnedOpen] = useState(false);
  const [sidebarMode, setSidebarMode] = useState<SidebarMode>(
    () =>
      readStoredSidebarMode() ??
      // Vellum Editorial: first visit shows the full stationery sidebar on
      // wide screens; stored / server preferences still win.
      (typeof window !== "undefined" && window.innerWidth >= 1280
        ? "expanded"
        : "rail"),
  );
  const [pinnedAppIds, setPinnedAppIds] = useState<string[] | null>(() =>
    readStoredPinnedApps(),
  );

  const mainRef = useRef<HTMLElement>(null);

  const { data: adminDomainsData } = useQuery({
    queryKey: ["workspace", "admin-domain-dns-check"],
    queryFn: ({ signal }) =>
      request<{
        domains?: Array<{
          id: number;
          fqdn: string;
          display_fqdn?: string;
          lifecycle_state?: string;
        }>;
      }>("/api/v1/domains?page_size=5", { signal }),
    enabled: Boolean(auth?.isAdmin && auth?.isAuthenticated),
    staleTime: 60_000,
    retry: false,
  });

  const pendingDnsDomain = useMemo(() => {
    const list = adminDomainsData?.domains;
    if (!Array.isArray(list)) return null;
    return (
      list.find((d) =>
        ["pending_dns", "configuring", "attention"].includes(
          d.lifecycle_state ?? "",
        ),
      ) ?? null
    );
  }, [adminDomainsData]);
  const mobileMenuRef = useRef<HTMLDivElement>(null);
  const mobileMenuBtnRef = useRef<HTMLButtonElement>(null);
  const mobileHeaderMenuBtnRef = useRef<HTMLButtonElement>(null);
  const managePinnedRef = useRef<HTMLDivElement>(null);
  const managePinnedBtnRef = useRef<HTMLButtonElement>(null);
  const userToggledSidebarRef = useRef(false);
  const userEditedPinnedRef = useRef(false);
  // The plugin OAuth callback (`?plugin_oauth_id=&code=&state=`) is handled by
  // WorkspaceRuntimeProvider so it keeps working when a theme replaces this shell.

  // Applies the server-side sidebar / pinned-app preferences once per theme
  // bootstrap response (the bootstrap itself lives in WorkspaceRuntimeProvider).
  useEffect(() => {
    if (bootstrapVersion === 0) return;
    if (!userToggledSidebarRef.current) {
      const serverSidebarMode = userPreferences?.sidebar_mode;
      if (serverSidebarMode === "rail" || serverSidebarMode === "expanded") {
        setSidebarMode(serverSidebarMode);
        writeStorageValue(SIDEBAR_MODE_STORAGE_KEY, serverSidebarMode);
      } else if (!readStoredSidebarMode()) {
        const themeDefault: SidebarMode =
          themeOptions?.layout?.sidebar === "full" ? "expanded" : "rail";
        setSidebarMode(themeDefault);
      }
    }
    if (
      !userEditedPinnedRef.current &&
      Array.isArray(userPreferences?.pinned_apps)
    ) {
      const serverPinned = userPreferences.pinned_apps.filter(
        (id): id is string => typeof id === "string" && id.trim().length > 0,
      );
      setPinnedAppIds(serverPinned);
      writeStorageValue(PINNED_APPS_STORAGE_KEY, JSON.stringify(serverPinned));
    }
  }, [bootstrapVersion, userPreferences, themeOptions?.layout?.sidebar]);

  useEffect(() => {
    dismissToasts();
    setMobileMenuAnchor(null);
    if (mainRef.current) {
      mainRef.current.scrollTop = 0;
    }
  }, [location.pathname, dismissToasts]);

  // Warm the other workspace route chunks during idle time so the first click
  // on mail/calendar/... does not pay the chunk download + parse waterfall.
  useEffect(() => {
    if (import.meta.env.MODE === "test") return;
    return scheduleWorkspaceIdlePrefetch(
      workspaceRouteIdForPath(window.location.pathname),
    );
  }, []);

  useEffect(() => {
    if (!mobileMenuAnchor) return;
    const handlePointerDown = (e: MouseEvent) => {
      const target = e.target as Node | null;
      if (
        target &&
        !mobileMenuRef.current?.contains(target) &&
        !mobileMenuBtnRef.current?.contains(target) &&
        !mobileHeaderMenuBtnRef.current?.contains(target)
      ) {
        setMobileMenuAnchor(null);
      }
    };
    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        const prevAnchor = mobileMenuAnchor;
        setMobileMenuAnchor(null);
        if (prevAnchor === "header") {
          mobileHeaderMenuBtnRef.current?.focus();
        } else {
          mobileMenuBtnRef.current?.focus();
        }
      }
    };
    document.addEventListener("mousedown", handlePointerDown);
    window.addEventListener("keydown", handleKeyDown);
    return () => {
      document.removeEventListener("mousedown", handlePointerDown);
      window.removeEventListener("keydown", handleKeyDown);
    };
  }, [mobileMenuAnchor]);

  useEffect(() => {
    if (!managePinnedOpen) return;
    const handlePointerDown = (e: MouseEvent) => {
      const target = e.target as Node | null;
      if (
        target &&
        !managePinnedRef.current?.contains(target) &&
        !managePinnedBtnRef.current?.contains(target)
      ) {
        setManagePinnedOpen(false);
      }
    };
    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        setManagePinnedOpen(false);
        managePinnedBtnRef.current?.focus();
      }
    };
    document.addEventListener("mousedown", handlePointerDown);
    window.addEventListener("keydown", handleKeyDown);
    return () => {
      document.removeEventListener("mousedown", handlePointerDown);
      window.removeEventListener("keydown", handleKeyDown);
    };
  }, [managePinnedOpen]);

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
  const userDisplayName = auth?.user?.display_name?.trim() || "";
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
    enabled: queriesEnabled && builtinAccess.tasks,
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
    enabled: queriesEnabled && !workspace?.safeMode?.active,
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

  const visibleApps = useMemo(
    () => (workspace?.safeMode?.active ? [] : (appsQuery.data ?? [])),
    [appsQuery.data, workspace?.safeMode?.active],
  );
  const pinnedApps = useMemo(() => {
    if (pinnedAppIds === null) {
      return [];
    }
    const byId = new Map(visibleApps.map((app) => [app.plugin_id, app]));
    return pinnedAppIds
      .map((id) => byId.get(id))
      .filter((app): app is NormalizedWorkspaceAppItem => Boolean(app));
  }, [visibleApps, pinnedAppIds]);

  const effectivePinnedIds = useMemo(
    () => pinnedApps.map((app) => app.plugin_id),
    [pinnedApps],
  );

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

  const handleConsoleLinkClick = useCallback(
    (e: ReactMouseEvent<HTMLAnchorElement>) => {
      if (
        e.defaultPrevented ||
        e.button !== 0 ||
        e.metaKey ||
        e.ctrlKey ||
        e.shiftKey ||
        e.altKey
      ) {
        return;
      }
      e.preventDefault();
      navigate("/console");
    },
    [navigate],
  );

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
    themeMode === "system" ? Monitor : resolvedTheme === "dark" ? Moon : Sun;
  const themeIconName =
    themeMode === "system"
      ? "monitor"
      : resolvedTheme === "dark"
        ? "moon"
        : "sun";
  const nextThemeMode =
    THEME_CYCLE[(THEME_CYCLE.indexOf(themeMode) + 1) % THEME_CYCLE.length];
  const currentThemeShortLabel = t(
    `appearance.customizer.color_mode_${themeMode}`,
    {
      defaultValue:
        themeMode === "light"
          ? "Light"
          : themeMode === "dark"
            ? "Dark"
            : "System",
    },
  );
  const nextThemeShortLabel = t(
    `appearance.customizer.color_mode_${nextThemeMode}`,
    {
      defaultValue:
        nextThemeMode === "light"
          ? "Light"
          : nextThemeMode === "dark"
            ? "Dark"
            : "System",
    },
  );
  const themeToggleAriaLabel = t("appearance.quick_theme_switch", {
    current: currentThemeShortLabel,
    next: nextThemeShortLabel,
    defaultValue: `Theme: ${currentThemeShortLabel} (switch to ${nextThemeShortLabel})`,
  });
  const nextLocale = locale === "en" ? "zh-CN" : "en";
  const nextLocaleLabel = nextLocale === "en" ? "English" : "简体中文";
  const localeToggleAriaLabel = t("appearance.quick_language_switch", {
    next: nextLocaleLabel,
    defaultValue: `Switch language to ${nextLocaleLabel}`,
  });

  const canPersistPreferences =
    hasMailboxSession() || Boolean(auth?.isAuthenticated);
  const patchAppearancePreference = useCallback(
    (payload: Record<string, unknown>) =>
      persistAppearancePreference(payload, canPersistPreferences),
    [canPersistPreferences],
  );

  const setThemeMode = themeCtx?.setMode;
  const applyAndPersistThemeMode = useCallback(
    (nextMode: ThemeMode) => {
      if (colorModeLocked || !setThemeMode) return;
      setThemeMode(nextMode);
      patchUserPreferences({ theme_mode: nextMode });
      patchAppearancePreference({ theme_mode: nextMode });
    },
    [
      colorModeLocked,
      setThemeMode,
      patchUserPreferences,
      patchAppearancePreference,
    ],
  );

  const handleToggleSidebarMode = useCallback(() => {
    const nextMode: SidebarMode =
      sidebarMode === "expanded" ? "rail" : "expanded";
    userToggledSidebarRef.current = true;
    setSidebarMode(nextMode);
    writeStorageValue(SIDEBAR_MODE_STORAGE_KEY, nextMode);
    patchUserPreferences({ sidebar_mode: nextMode });
    patchAppearancePreference({ sidebar_mode: nextMode });
  }, [sidebarMode, patchAppearancePreference, patchUserPreferences]);

  const updatePinnedApps = useCallback(
    (nextIds: string[]) => {
      const deduped = Array.from(new Set(nextIds));
      userEditedPinnedRef.current = true;
      setPinnedAppIds(deduped);
      writeStorageValue(PINNED_APPS_STORAGE_KEY, JSON.stringify(deduped));
      patchUserPreferences({ pinned_apps: deduped });
      patchAppearancePreference({ pinned_apps: deduped });
    },
    [patchAppearancePreference, patchUserPreferences],
  );

  const handleTogglePinApp = useCallback(
    (pluginId: string) => {
      if (effectivePinnedIds.includes(pluginId)) {
        updatePinnedApps(effectivePinnedIds.filter((id) => id !== pluginId));
      } else {
        updatePinnedApps([...effectivePinnedIds, pluginId]);
      }
    },
    [effectivePinnedIds, updatePinnedApps],
  );

  const handleMovePinnedApp = useCallback(
    (pluginId: string, direction: -1 | 1) => {
      const idx = effectivePinnedIds.indexOf(pluginId);
      if (idx === -1) return;
      const targetIdx = idx + direction;
      if (targetIdx < 0 || targetIdx >= effectivePinnedIds.length) return;
      const next = [...effectivePinnedIds];
      const [moved] = next.splice(idx, 1);
      next.splice(targetIdx, 0, moved);
      updatePinnedApps(next);
    },
    [effectivePinnedIds, updatePinnedApps],
  );

  const visibleNavItems = useMemo(
    () =>
      WORKSPACE_NAV_ITEMS.filter(
        (item) =>
          canOpenBuiltin(builtinAccess, item.to) &&
          (item.id === "home" ||
            item.id === "apps" ||
            !hiddenCoreApps.includes(item.id)),
      ),
    [builtinAccess, hiddenCoreApps],
  );

  const isExpanded = sidebarMode === "expanded";
  const isSettingsActive = location.pathname.startsWith("/workspace/settings");
  const isMobileMoreActive =
    location.pathname.startsWith("/workspace/contacts") ||
    location.pathname.startsWith("/workspace/directory") ||
    location.pathname.startsWith("/workspace/apps") ||
    location.pathname.startsWith("/workspace/mcp-confirmations") ||
    isSettingsActive;

  return (
    <>
      <TooltipProvider delayDuration={300}>
        <div
          data-radius={themeOptions?.radius ?? "standard"}
          data-font-stack={themeOptions?.font_stack ?? "system"}
          data-um-workspace=""
          className="um-shell flex h-dvh w-full flex-col md:flex-row overflow-hidden bg-background text-foreground"
        >
          <BrandAppearance brand={effectiveBrand} applyTitle={false} />

          <aside
            data-testid="workspace-app-rail"
            data-sidebar-mode={sidebarMode}
            className={[
              "hidden md:flex shrink-0 border-r border-[var(--um-border)] bg-[var(--um-sidebar)] flex-col justify-between pt-4 pb-3.5 overflow-y-auto overflow-x-hidden select-none z-40 transition-[width] duration-200 ease-out",
              isExpanded
                ? "w-[224px] items-stretch px-3"
                : "w-[68px] items-center px-1",
            ].join(" ")}
          >
            <div
              className={[
                "flex flex-col w-full",
                isExpanded ? "items-stretch gap-0.5" : "items-center gap-1",
              ].join(" ")}
            >
              <div className={isExpanded ? "mb-2.5 w-full" : "mb-1.5 w-full"}>
                <SidebarBrandHeader
                  variant="vellum"
                  to="/workspace"
                  brandName={brandName}
                  logoUrl={logoUrl}
                  collapsed={!isExpanded}
                  onToggleCollapse={handleToggleSidebarMode}
                  collapseLabel={t("workspace.nav.collapse_sidebar", {
                    defaultValue: "Collapse sidebar",
                  })}
                  expandLabel={t("workspace.nav.expand_sidebar", {
                    defaultValue: "Expand sidebar",
                  })}
                  toggleTestId="workspace-sidebar-toggle"
                />
              </div>

              {isExpanded ? (
                <div className="mb-3 flex items-center gap-1">
                  <button
                    type="button"
                    data-testid="workspace-command-trigger"
                    onClick={() => setCommandOpen(true)}
                    aria-label={t("workspace.command.trigger_label", {
                      defaultValue: "Search workspace (⌘K)",
                    })}
                    className="flex min-w-0 flex-1 items-center justify-between gap-2 rounded-lg border border-[var(--um-border)] bg-[var(--um-surface)] px-2.5 py-[7px] text-xs text-[var(--um-ink-muted)] transition-colors hover:border-[var(--um-border-strong)] hover:text-[var(--um-ink-secondary)]"
                  >
                    <span className="flex min-w-0 items-center gap-1.5">
                      <Search className="h-[13px] w-[13px] shrink-0" />
                      <span className="truncate">
                        {t("workspace.command.open", {
                          defaultValue: "Quick search",
                        })}
                      </span>
                    </span>
                    <kbd className="shrink-0 font-sans text-[11px] text-[var(--um-ink-muted)]">
                      ⌘K
                    </kbd>
                  </button>
                  <div
                    data-testid="workspace-sidebar-notifications"
                    className="shrink-0"
                  >
                    <NotificationBell
                      scope={mailboxScope}
                      enabled={queriesEnabled}
                    />
                  </div>
                </div>
              ) : (
                <>
                  <Tooltip>
                    <TooltipTrigger asChild>
                      <button
                        type="button"
                        data-testid="workspace-command-trigger"
                        onClick={() => setCommandOpen(true)}
                        aria-label={t("workspace.command.trigger_label", {
                          defaultValue: "Search workspace (⌘K)",
                        })}
                        className="mb-1 flex h-7 w-full items-center justify-center gap-1 rounded-lg border border-[var(--um-border)] bg-[var(--um-surface)] px-1 text-[10px] text-[var(--um-ink-muted)] transition-colors hover:border-[var(--um-border-strong)] hover:text-[var(--um-ink-secondary)]"
                      >
                        <Search className="h-3 w-3 shrink-0" />
                        <span>⌘K</span>
                      </button>
                    </TooltipTrigger>
                    <TooltipContent side="right">
                      {t("workspace.command.trigger_label", {
                        defaultValue: "Search workspace (⌘K)",
                      })}
                    </TooltipContent>
                  </Tooltip>
                  <div
                    data-testid="workspace-sidebar-notifications"
                    className="mb-1 flex justify-center"
                  >
                    <NotificationBell
                      scope={mailboxScope}
                      enabled={queriesEnabled}
                    />
                  </div>
                </>
              )}

              {visibleNavItems.map((item) => {
                const Icon = item.icon;
                const label = t(item.labelKey);
                const isItemActive = isNavItemActive(item, location.pathname);
                const showMailBadge = item.id === "mail" && unreadMailCount > 0;
                const showTasksBadge =
                  item.id === "tasks" && openTasksCount > 0;

                if (isExpanded) {
                  return (
                    <NavLink
                      key={item.id}
                      to={item.to}
                      {...workspacePrefetchHandlers(item.to)}
                      data-testid={`workspace-nav-${item.id}`}
                      aria-label={label}
                      className={() =>
                        cn(
                          vellumNavItem,
                          "gap-[9px] py-[7px]",
                          isItemActive && vellumNavItemActive,
                        )
                      }
                    >
                      <span className="flex min-w-0 flex-1 items-center gap-[9px]">
                        <Icon
                          className="h-[15px] w-[15px] shrink-0"
                          strokeWidth={1.9}
                        />
                        <span className="truncate">{label}</span>
                      </span>
                      {showMailBadge && (
                        <span
                          data-testid="workspace-nav-mail-badge"
                          className="text-[11px] font-medium leading-none text-[var(--um-ink-muted)] tabular-nums"
                        >
                          {formatBadgeCount(unreadMailCount)}
                        </span>
                      )}
                      {showTasksBadge && (
                        <span
                          data-testid="workspace-nav-tasks-badge"
                          className={cn(
                            "text-[11px] font-medium leading-none tabular-nums",
                            hasOverdueTasks
                              ? "rounded-full bg-[var(--um-warning-fill)] px-1.5 py-0.5 text-[var(--um-warning-text)]"
                              : "text-[var(--um-ink-muted)]",
                          )}
                        >
                          {formatBadgeCount(openTasksCount)}
                        </span>
                      )}
                    </NavLink>
                  );
                }

                return (
                  <Tooltip key={item.id}>
                    <TooltipTrigger asChild>
                      <NavLink
                        to={item.to}
                        {...workspacePrefetchHandlers(item.to)}
                        data-testid={`workspace-nav-${item.id}`}
                        aria-label={label}
                        className={[
                          "relative flex w-full flex-col items-center justify-center gap-0.5 rounded-lg px-1 py-1.5 text-[11px] leading-tight transition-colors",
                          isItemActive
                            ? vellumNavItemActive
                            : "font-medium text-[var(--um-ink-secondary)] hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)]",
                        ].join(" ")}
                      >
                        <Icon className="h-4 w-4 shrink-0" strokeWidth={1.9} />
                        <span className="max-w-full truncate text-center">
                          {label}
                        </span>
                        {showMailBadge && (
                          <span
                            data-testid="workspace-nav-mail-badge"
                            className="absolute right-1 top-0.5 inline-flex h-4 min-w-[16px] items-center justify-center rounded-full bg-[var(--um-ink)] px-1 text-[10px] font-semibold leading-none text-[var(--um-ground)] tabular-nums"
                          >
                            {formatBadgeCount(unreadMailCount)}
                          </span>
                        )}
                        {showTasksBadge && (
                          <span
                            data-testid="workspace-nav-tasks-badge"
                            className={[
                              "absolute right-1 top-0.5 inline-flex h-4 min-w-[16px] items-center justify-center rounded-full px-1 text-[10px] font-semibold leading-none tabular-nums",
                              hasOverdueTasks
                                ? "bg-[var(--um-warning-fill)] text-[var(--um-warning-text)]"
                                : "bg-[var(--um-surface-muted)] text-[var(--um-ink-secondary)]",
                            ].join(" ")}
                          >
                            {formatBadgeCount(openTasksCount)}
                          </span>
                        )}
                      </NavLink>
                    </TooltipTrigger>
                    <TooltipContent side="right">{label}</TooltipContent>
                  </Tooltip>
                );
              })}

              {isExpanded ? (
                <NavLink
                  to="/workspace/settings"
                  {...workspacePrefetchHandlers("/workspace/settings")}
                  data-testid="workspace-nav-settings"
                  aria-label={t("workspace.nav.settings")}
                  className={() =>
                    cn(
                      vellumNavItem,
                      "gap-[9px] py-[7px]",
                      isSettingsActive && vellumNavItemActive,
                    )
                  }
                >
                  <span className="flex min-w-0 flex-1 items-center gap-[9px]">
                    <Settings
                      className="h-[15px] w-[15px] shrink-0"
                      strokeWidth={1.9}
                    />
                    <span className="truncate">
                      {t("workspace.nav.settings")}
                    </span>
                  </span>
                </NavLink>
              ) : (
                <Tooltip>
                  <TooltipTrigger asChild>
                    <Link
                      to="/workspace/settings"
                      {...workspacePrefetchHandlers("/workspace/settings")}
                      data-testid="workspace-nav-settings"
                      aria-label={t("workspace.nav.settings")}
                      className={[
                        "relative flex w-full flex-col items-center justify-center gap-0.5 rounded-lg px-1 py-1.5 text-[11px] leading-tight transition-colors",
                        isSettingsActive
                          ? vellumNavItemActive
                          : "font-medium text-[var(--um-ink-secondary)] hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)]",
                      ].join(" ")}
                    >
                      <Settings
                        className="h-4 w-4 shrink-0"
                        strokeWidth={1.9}
                      />
                      <span className="max-w-full truncate text-center">
                        {t("workspace.nav.settings")}
                      </span>
                    </Link>
                  </TooltipTrigger>
                  <TooltipContent side="right">
                    {t("workspace.nav.settings")}
                  </TooltipContent>
                </Tooltip>
              )}

              {(pinnedApps.length > 0 ||
                (isExpanded && visibleApps.length > 0)) && (
                <>
                  {isExpanded ? (
                    <div className="relative mt-1">
                      <div className="flex items-center justify-between px-2.5 pb-1.5 pt-4">
                        <span className="text-[11px] tracking-[0.04em] text-[var(--um-ink-muted)]">
                          {t("workspace.nav.pinned_apps", {
                            defaultValue: "Pinned Apps",
                          })}
                        </span>
                        {visibleApps.length > 0 && (
                          <button
                            ref={managePinnedBtnRef}
                            type="button"
                            data-testid="workspace-manage-pinned-btn"
                            onClick={() => setManagePinnedOpen((prev) => !prev)}
                            aria-expanded={managePinnedOpen}
                            aria-label={t("workspace.nav.manage_pinned", {
                              defaultValue: "Manage Pinned",
                            })}
                            title={t("workspace.nav.manage_pinned", {
                              defaultValue: "Manage Pinned",
                            })}
                            className="flex h-5 w-5 items-center justify-center rounded text-[var(--um-ink-muted)] transition-colors hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)]"
                          >
                            <SlidersHorizontal className="h-3 w-3" />
                          </button>
                        )}
                      </div>

                      {managePinnedOpen && (
                        <div
                          ref={managePinnedRef}
                          role="dialog"
                          aria-label={t("workspace.nav.manage_pinned", {
                            defaultValue: "Manage Pinned",
                          })}
                          data-testid="workspace-manage-pinned-popover"
                          className={cn(
                            vellumCard,
                            "absolute left-0 right-0 top-full z-50 mt-1 p-2 text-[var(--um-ink)] shadow-lg",
                          )}
                        >
                          <div className="mb-1.5 flex items-center justify-between px-1">
                            <span className="text-[11px] font-semibold text-[var(--um-ink)]">
                              {t("workspace.nav.manage_pinned", {
                                defaultValue: "Manage Pinned",
                              })}
                            </span>
                            <Pin className="h-3 w-3 text-[var(--um-ink-muted)]" />
                          </div>
                          <div className="max-h-52 space-y-1 overflow-y-auto">
                            {[
                              ...pinnedApps,
                              ...visibleApps.filter(
                                (app) =>
                                  !effectivePinnedIds.includes(app.plugin_id),
                              ),
                            ].map((app) => {
                              const appLabel = getAppLabel(app, t, i18n);
                              const pinIdx = effectivePinnedIds.indexOf(
                                app.plugin_id,
                              );
                              const isPinned = pinIdx !== -1;
                              return (
                                <div
                                  key={app.plugin_id}
                                  className="flex items-center gap-1 rounded-md px-1 py-1 text-xs hover:bg-[var(--um-row-hover)]"
                                >
                                  <button
                                    type="button"
                                    data-testid={`workspace-pin-toggle-${app.plugin_id}`}
                                    aria-pressed={isPinned}
                                    onClick={() =>
                                      handleTogglePinApp(app.plugin_id)
                                    }
                                    className="flex min-w-0 flex-1 items-center gap-1.5 text-left"
                                  >
                                    <span
                                      className={[
                                        "flex h-3.5 w-3.5 shrink-0 items-center justify-center rounded border text-[9px]",
                                        isPinned
                                          ? "border-[var(--um-ink)] bg-[var(--um-ink)] text-[var(--um-ground)]"
                                          : "border-[var(--um-border-strong)] bg-[var(--um-surface)]",
                                      ].join(" ")}
                                    >
                                      {isPinned ? "✓" : ""}
                                    </span>
                                    <PinnedAppIcon
                                      app={app}
                                      className="h-3.5 w-3.5 shrink-0 text-[var(--um-ink-muted)]"
                                    />
                                    <span className="truncate text-[var(--um-ink)]">
                                      {appLabel}
                                    </span>
                                  </button>
                                  {isPinned && (
                                    <div className="flex shrink-0 items-center gap-0.5">
                                      <button
                                        type="button"
                                        data-testid={`workspace-pin-up-${app.plugin_id}`}
                                        disabled={pinIdx === 0}
                                        onClick={() =>
                                          handleMovePinnedApp(app.plugin_id, -1)
                                        }
                                        aria-label={t("common.move_up", {
                                          defaultValue: "Move up",
                                        })}
                                        className="rounded p-0.5 text-[var(--um-ink-muted)] hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)] disabled:opacity-30"
                                      >
                                        <ArrowUp className="h-3 w-3" />
                                      </button>
                                      <button
                                        type="button"
                                        data-testid={`workspace-pin-down-${app.plugin_id}`}
                                        disabled={
                                          pinIdx ===
                                          effectivePinnedIds.length - 1
                                        }
                                        onClick={() =>
                                          handleMovePinnedApp(app.plugin_id, 1)
                                        }
                                        aria-label={t("common.move_down", {
                                          defaultValue: "Move down",
                                        })}
                                        className="rounded p-0.5 text-[var(--um-ink-muted)] hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)] disabled:opacity-30"
                                      >
                                        <ArrowDown className="h-3 w-3" />
                                      </button>
                                    </div>
                                  )}
                                </div>
                              );
                            })}
                          </div>
                        </div>
                      )}
                    </div>
                  ) : (
                    <div
                      className="my-1 h-px w-8 bg-[var(--um-border)]"
                      aria-hidden="true"
                    />
                  )}

                  {pinnedApps.map((app) => {
                    const appLabel = getAppLabel(app, t, i18n);
                    const pinnedTo = `/workspace/apps/${encodeURIComponent(app.plugin_id)}`;
                    const isPinnedActive =
                      location.pathname === pinnedTo ||
                      location.pathname.startsWith(`${pinnedTo}/`);
                    const pinnedLink = (
                      <Link
                        key={app.plugin_id}
                        data-testid={`workspace-pinned-app-${app.plugin_id}`}
                        to={pinnedTo}
                        {...workspacePrefetchHandlers("/workspace/apps")}
                        aria-label={appLabel}
                        className={cn(
                          "flex items-center rounded-lg text-[13px] transition-colors",
                          isExpanded
                            ? "w-full gap-[9px] px-2.5 py-[7px]"
                            : "h-8 w-8 justify-center",
                          isPinnedActive
                            ? vellumNavItemActive
                            : "text-[var(--um-ink-secondary)] hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)]",
                        )}
                      >
                        <PinnedAppIcon
                          app={app}
                          className="h-3.5 w-3.5 shrink-0"
                        />
                        {isExpanded && (
                          <span className="flex-1 truncate">{appLabel}</span>
                        )}
                      </Link>
                    );

                    if (isExpanded) {
                      return pinnedLink;
                    }

                    return (
                      <Tooltip key={app.plugin_id}>
                        <TooltipTrigger asChild>{pinnedLink}</TooltipTrigger>
                        <TooltipContent side="right">{appLabel}</TooltipContent>
                      </Tooltip>
                    );
                  })}
                </>
              )}
            </div>

            <div
              data-testid="workspace-sidebar-footer"
              className={[
                "flex w-full flex-col border-t border-[var(--um-border)] pt-3 pb-1",
                isExpanded
                  ? "items-stretch gap-2.5"
                  : "items-center gap-1 px-0.5",
              ].join(" ")}
            >
              {isExpanded ? (
                <div
                  data-testid="workspace-footer-quick-controls"
                  className="flex w-full items-center justify-between gap-1.5"
                >
                  {!colorModeLocked && (
                    <div
                      role="radiogroup"
                      aria-label={t("appearance.theme", {
                        defaultValue: "Appearance",
                      })}
                      data-testid="workspace-theme-segmented"
                      className="inline-flex items-center gap-0.5 rounded-lg border border-[var(--um-border)] bg-[var(--um-surface-subtle)] p-0.5"
                    >
                      {THEME_OPTIONS.map((opt) => {
                        const ModeIcon = opt.Icon;
                        const active = themeMode === opt.mode;
                        const modeLabel = t(
                          `appearance.customizer.color_mode_${opt.mode}`,
                          { defaultValue: opt.defaultLabel },
                        );
                        return (
                          <button
                            key={opt.mode}
                            type="button"
                            role="radio"
                            aria-checked={active}
                            data-testid={`workspace-theme-${opt.mode}`}
                            onClick={() => applyAndPersistThemeMode(opt.mode)}
                            aria-label={modeLabel}
                            title={modeLabel}
                            className={[
                              "inline-flex h-6 w-[26px] items-center justify-center rounded-md transition-colors",
                              active
                                ? "bg-[var(--um-surface)] text-[var(--um-ink)] shadow-sm"
                                : "text-[var(--um-ink-muted)] hover:text-[var(--um-ink)]",
                            ].join(" ")}
                          >
                            <ModeIcon
                              className="h-[13px] w-[13px] shrink-0"
                              data-icon={opt.iconName}
                              aria-hidden="true"
                            />
                          </button>
                        );
                      })}
                    </div>
                  )}
                  <button
                    type="button"
                    data-testid="workspace-locale-toggle"
                    onClick={() => setLocale(nextLocale)}
                    aria-label={localeToggleAriaLabel}
                    title={localeToggleAriaLabel}
                    className={[
                      "inline-flex h-6 items-center whitespace-nowrap rounded-[7px] border border-[var(--um-border)] bg-[var(--um-surface)] px-2 text-[11px] text-[var(--um-ink-secondary)] transition-colors hover:border-[var(--um-border-strong)] hover:text-[var(--um-ink)]",
                      colorModeLocked ? "ml-auto" : "",
                    ].join(" ")}
                  >
                    <span>{locale === "en" ? "EN" : "中文"}</span>
                  </button>
                </div>
              ) : (
                <div
                  data-testid="workspace-footer-quick-controls"
                  className="flex flex-col items-center gap-1"
                >
                  {!colorModeLocked && (
                    <Tooltip>
                      <TooltipTrigger asChild>
                        <button
                          type="button"
                          data-testid="workspace-theme-toggle"
                          onClick={() =>
                            applyAndPersistThemeMode(nextThemeMode)
                          }
                          aria-label={themeToggleAriaLabel}
                          className="flex h-8 w-8 items-center justify-center rounded-lg text-[var(--um-ink-muted)] transition-colors hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)]"
                        >
                          <ThemeModeIcon
                            className="h-4 w-4 shrink-0"
                            data-icon={themeIconName}
                            aria-hidden="true"
                          />
                        </button>
                      </TooltipTrigger>
                      <TooltipContent side="right">
                        {themeToggleAriaLabel}
                      </TooltipContent>
                    </Tooltip>
                  )}
                  <Tooltip>
                    <TooltipTrigger asChild>
                      <button
                        type="button"
                        data-testid="workspace-locale-toggle"
                        onClick={() => setLocale(nextLocale)}
                        aria-label={localeToggleAriaLabel}
                        className="flex h-8 w-8 items-center justify-center rounded-lg text-[11px] font-semibold text-[var(--um-ink-muted)] transition-colors hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)]"
                      >
                        {locale === "en" ? "EN" : "中文"}
                      </button>
                    </TooltipTrigger>
                    <TooltipContent side="right">
                      {localeToggleAriaLabel}
                    </TooltipContent>
                  </Tooltip>
                </div>
              )}

              {isAdmin &&
                (isExpanded ? (
                  <Link
                    to="/console"
                    onClick={handleConsoleLinkClick}
                    data-testid="workspace-nav-console"
                    aria-label={t("workspace.nav.console")}
                    onMouseEnter={prefetchConsoleShell}
                    onFocus={prefetchConsoleShell}
                    className="flex w-full items-center justify-between rounded-lg border border-[var(--um-border)] bg-[var(--um-surface)] px-2.5 py-[7px] text-xs text-[var(--um-ink-secondary)] transition-colors hover:border-[var(--um-border-strong)] hover:text-[var(--um-ink)]"
                  >
                    <span className="truncate">
                      {t("workspace.nav.console")}
                    </span>
                    <ArrowUpRight
                      className="h-3 w-3 shrink-0"
                      aria-hidden="true"
                    />
                  </Link>
                ) : (
                  <Tooltip>
                    <TooltipTrigger asChild>
                      <Link
                        to="/console"
                        onClick={handleConsoleLinkClick}
                        data-testid="workspace-nav-console"
                        aria-label={t("workspace.nav.console")}
                        onMouseEnter={prefetchConsoleShell}
                        onFocus={prefetchConsoleShell}
                        className="flex h-8 w-8 items-center justify-center rounded-lg text-[var(--um-ink-muted)] transition-colors hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)]"
                      >
                        <Building2
                          className="h-4 w-4 shrink-0"
                          strokeWidth={1.9}
                        />
                      </Link>
                    </TooltipTrigger>
                    <TooltipContent side="right">
                      {t("workspace.nav.console")}
                    </TooltipContent>
                  </Tooltip>
                ))}

              <div className={isExpanded ? "w-full" : "flex justify-center"}>
                <DropdownMenu
                  open={userMenuOpen}
                  onOpenChange={setUserMenuOpen}
                >
                  {isExpanded ? (
                    <DropdownMenuTrigger asChild>
                      <button
                        type="button"
                        data-testid="workspace-user-menu-btn"
                        aria-label={
                          userEmail || t("workspace.nav.account_menu")
                        }
                        title={userEmail || t("workspace.nav.account_menu")}
                        className="flex w-full items-center gap-[9px] rounded-lg px-1 py-0.5 text-left transition-colors hover:bg-[var(--um-row-hover)]"
                      >
                        <span className="flex h-[30px] w-[30px] shrink-0 items-center justify-center rounded-full bg-[var(--um-ink)] text-xs font-semibold text-[var(--um-ground)]">
                          {userInitials(userEmail, userDisplayName)}
                        </span>
                        <span className="flex min-w-0 flex-1 flex-col">
                          <span className="truncate text-[13px] font-semibold leading-tight text-[var(--um-ink)]">
                            {userDisplayName ||
                              userEmail ||
                              t("workspace.nav.account_menu")}
                          </span>
                          {userDisplayName &&
                            userEmail &&
                            userDisplayName !== userEmail && (
                              <span
                                data-testid="workspace-user-subtitle"
                                className="truncate text-[11px] leading-tight text-[var(--um-ink-muted)]"
                              >
                                {userEmail}
                              </span>
                            )}
                        </span>
                        <ChevronsUpDown
                          className="h-3.5 w-3.5 shrink-0 text-[var(--um-ink-muted)]"
                          aria-hidden="true"
                        />
                      </button>
                    </DropdownMenuTrigger>
                  ) : (
                    <Tooltip>
                      <TooltipTrigger asChild>
                        <DropdownMenuTrigger asChild>
                          <button
                            type="button"
                            data-testid="workspace-user-menu-btn"
                            aria-label={
                              userEmail || t("workspace.nav.account_menu")
                            }
                            title={userEmail || t("workspace.nav.account_menu")}
                            className="flex h-9 w-9 items-center justify-center rounded-full bg-[var(--um-ink)] text-xs font-semibold text-[var(--um-ground)] transition-opacity hover:opacity-85"
                          >
                            {userInitials(userEmail, userDisplayName)}
                          </button>
                        </DropdownMenuTrigger>
                      </TooltipTrigger>
                      <TooltipContent side="right">
                        {userDisplayName ||
                          userEmail ||
                          t("workspace.nav.account_menu")}
                      </TooltipContent>
                    </Tooltip>
                  )}
                  <DropdownMenuContent
                    side="top"
                    align="start"
                    sideOffset={6}
                    data-testid="workspace-user-menu"
                    className="w-[220px]"
                  >
                    <DropdownMenuItem asChild>
                      <Link
                        to="/guides/clients"
                        data-testid="workspace-user-help"
                        className="flex w-full items-center gap-2 text-xs"
                      >
                        <HelpCircle className="h-3.5 w-3.5 text-muted-foreground" />
                        <span>{t("workspace.nav.help")}</span>
                      </Link>
                    </DropdownMenuItem>
                    <DropdownMenuSeparator />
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

          <header
            data-testid="workspace-mobile-header"
            className="md:hidden flex h-14 shrink-0 items-center justify-between gap-2 border-b border-[var(--um-border)] bg-[var(--um-sidebar)] px-2 select-none z-40"
          >
            <div className="flex min-w-0 items-center gap-1.5">
              <button
                ref={mobileHeaderMenuBtnRef}
                type="button"
                data-testid="workspace-mobile-header-menu-btn"
                onClick={() =>
                  setMobileMenuAnchor((prev) =>
                    prev === "header" ? null : "header",
                  )
                }
                aria-haspopup="dialog"
                aria-expanded={mobileMenuOpen}
                aria-label={t("workspace.nav.account_menu")}
                className="inline-flex h-10 w-10 shrink-0 items-center justify-center rounded-lg text-[var(--um-ink-muted)] hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)] transition-colors"
              >
                <Menu className="h-5 w-5" aria-hidden="true" />
              </button>
              <div className="flex min-w-0 items-center gap-2">
                {logoUrl ? (
                  <img
                    src={logoUrl}
                    alt={brandName}
                    className="h-6 max-w-[104px] shrink-0 object-contain"
                  />
                ) : (
                  <span
                    aria-hidden="true"
                    className="flex h-6 w-6 shrink-0 items-center justify-center rounded-md bg-[var(--um-ink)] text-[11px] font-bold text-[var(--um-ground)]"
                  >
                    {brandName.charAt(0).toUpperCase()}
                  </span>
                )}
                <span className="truncate text-[15px] font-semibold tracking-[-0.02em] text-[var(--um-ink)]">
                  {brandName}
                </span>
              </div>
            </div>
            <div
              data-testid="workspace-mobile-notifications"
              className="flex min-h-10 min-w-10 shrink-0 items-center justify-center"
            >
              <NotificationBell scope={mailboxScope} enabled={queriesEnabled} />
            </div>
          </header>

          <main
            ref={mainRef}
            className="flex min-w-0 min-h-0 flex-1 flex-col overflow-auto animate-in fade-in duration-150"
          >
            {pendingDnsDomain && (
              <div
                role="status"
                data-testid="workspace-dns-pending-banner"
                className="shrink-0 border-b border-[var(--um-warning-border)] bg-[var(--um-warning-fill-soft)] px-4 py-2 text-xs text-[var(--um-warning-text)] flex items-center justify-between gap-3"
              >
                <div className="flex items-center gap-2 min-w-0">
                  <AlertTriangle className="h-3.5 w-3.5 shrink-0 text-[var(--um-warning-text-strong)]" />
                  <span className="truncate">
                    {t("workspace.dns_pending_banner", {
                      domain:
                        pendingDnsDomain.display_fqdn || pendingDnsDomain.fqdn,
                      defaultValue:
                        "域名 {{domain}} 的 DNS 解析尚未完成，暂不可收发外部邮件。",
                    })}
                  </span>
                </div>
                <Link
                  to={`/console/domains/${pendingDnsDomain.id}`}
                  className="shrink-0 font-medium underline underline-offset-2 hover:opacity-80"
                >
                  {t("workspace.dns_pending_cta", {
                    defaultValue: "去完成 DNS 配置",
                  })}
                </Link>
              </div>
            )}
            {canOpenBuiltin(builtinAccess, location.pathname) ? (
              <Outlet />
            ) : (
              <p
                role="status"
                className="p-6 text-sm text-[var(--um-ink-muted)]"
              >
                {t("workspace.apps.access_unavailable")}
              </p>
            )}
          </main>

          {/* Mobile bottom navigation bar (< md) */}
          <nav
            data-testid="workspace-mobile-bar"
            aria-label={t("workspace.nav.mobile_nav", "Workspace navigation")}
            className="md:hidden relative shrink-0 border-t border-[var(--um-border)] bg-[var(--um-sidebar)] flex items-center justify-around px-1 pt-1 min-h-14 pb-[env(safe-area-inset-bottom)] select-none z-40"
          >
            {visibleNavItems.slice(0, 5).map((item) => {
              const Icon = item.icon;
              const label = t(item.labelKey);
              const isItemActive = isNavItemActive(item, location.pathname);
              const showMailBadge = item.id === "mail" && unreadMailCount > 0;
              const showTasksBadge = item.id === "tasks" && openTasksCount > 0;
              return (
                <NavLink
                  key={item.id}
                  to={item.to}
                  {...workspacePrefetchHandlers(item.to)}
                  data-testid={`workspace-mobile-nav-${item.id}`}
                  aria-label={label}
                  className={() =>
                    [
                      "relative flex min-h-11 min-w-0 flex-1 flex-col items-center justify-center gap-0.5 rounded-lg px-1 py-1 text-[10px] leading-tight transition-colors",
                      isItemActive
                        ? vellumNavItemActive
                        : "font-medium text-[var(--um-ink-muted)] hover:text-[var(--um-ink)]",
                    ].join(" ")
                  }
                >
                  <Icon className="h-4 w-4 shrink-0" strokeWidth={1.9} />
                  <span className="truncate max-w-full">{label}</span>
                  {showMailBadge && (
                    <span
                      data-testid="workspace-mobile-nav-mail-badge"
                      className="absolute right-1.5 top-0.5 inline-flex h-3.5 min-w-[14px] items-center justify-center rounded-full bg-[var(--um-ink)] px-1 text-[9px] font-semibold leading-none text-[var(--um-ground)] tabular-nums"
                    >
                      {formatBadgeCount(unreadMailCount)}
                    </span>
                  )}
                  {showTasksBadge && (
                    <span
                      data-testid="workspace-mobile-nav-tasks-badge"
                      className={[
                        "absolute right-1.5 top-0.5 inline-flex h-3.5 min-w-[14px] items-center justify-center rounded-full px-1 text-[9px] font-semibold leading-none tabular-nums",
                        hasOverdueTasks
                          ? "bg-[var(--um-warning-fill)] text-[var(--um-warning-text)]"
                          : "bg-[var(--um-surface-muted)] text-[var(--um-ink-secondary)]",
                      ].join(" ")}
                    >
                      {formatBadgeCount(openTasksCount)}
                    </span>
                  )}
                </NavLink>
              );
            })}

            <div className="flex flex-1 justify-center">
              <button
                ref={mobileMenuBtnRef}
                type="button"
                data-testid="workspace-mobile-more-btn"
                onClick={() =>
                  setMobileMenuAnchor((prev) =>
                    prev === "more" ? null : "more",
                  )
                }
                aria-haspopup="dialog"
                aria-expanded={mobileMenuOpen}
                aria-label={t("workspace.nav.account_menu")}
                className={[
                  "flex min-h-11 w-full flex-col items-center justify-center gap-0.5 rounded-lg px-2 py-1 text-[10px] leading-tight transition-colors",
                  isMobileMoreActive
                    ? vellumNavItemActive
                    : "font-medium text-[var(--um-ink-muted)] hover:text-[var(--um-ink)]",
                ].join(" ")}
              >
                <MoreHorizontal
                  className="h-4 w-4 shrink-0"
                  strokeWidth={1.9}
                />
                <span className="truncate">
                  {t("workspace.nav.more", "More")}
                </span>
              </button>
            </div>
          </nav>

          {mobileMenuOpen && (
            <>
              <div
                data-testid="workspace-mobile-sheet-backdrop"
                aria-hidden="true"
                onClick={() => setMobileMenuAnchor(null)}
                className="md:hidden fixed inset-0 z-40 bg-black/40 backdrop-blur-[1px]"
              />
              <div
                ref={mobileMenuRef}
                role="dialog"
                aria-modal="true"
                aria-label={t("workspace.nav.account_menu")}
                data-testid="workspace-mobile-menu"
                data-anchor={mobileMenuAnchor}
                className="md:hidden fixed inset-x-0 bottom-0 z-50 rounded-t-2xl border-t border-[var(--um-border)] bg-[var(--um-surface)] shadow-2xl max-h-[82dvh] overflow-y-auto pb-[max(1rem,env(safe-area-inset-bottom))]"
              >
                <div
                  className="mx-auto my-2 h-1 w-10 rounded-full bg-[var(--um-border-strong)]"
                  aria-hidden="true"
                />

                <div className="space-y-3 px-4 pt-1 pb-2">
                  {/* Compact user profile summary row */}
                  <div className="flex items-center justify-between gap-3 rounded-xl border border-[var(--um-border)] bg-[var(--um-surface-subtle)] px-3 py-2.5">
                    <div className="flex min-w-0 items-center gap-2.5">
                      <span className="flex h-9 w-9 shrink-0 items-center justify-center rounded-full bg-[var(--um-ink)] text-xs font-semibold text-[var(--um-ground)]">
                        {userInitials(userEmail, userDisplayName)}
                      </span>
                      <div className="min-w-0">
                        <div className="truncate text-sm font-semibold leading-tight text-[var(--um-ink)]">
                          {userDisplayName ||
                            userEmail ||
                            t("workspace.nav.account_menu")}
                        </div>
                        {userDisplayName &&
                          userEmail &&
                          userDisplayName !== userEmail && (
                            <div className="truncate text-xs leading-tight text-[var(--um-ink-muted)]">
                              {userEmail}
                            </div>
                          )}
                      </div>
                    </div>
                    <button
                      type="button"
                      data-testid="workspace-mobile-sign-out"
                      onClick={() => {
                        setMobileMenuAnchor(null);
                        void handleSignOut();
                      }}
                      className="inline-flex h-9 shrink-0 items-center gap-1.5 rounded-lg px-2.5 text-xs font-medium text-destructive hover:bg-destructive/10 transition-colors"
                    >
                      <LogOut className="h-3.5 w-3.5" aria-hidden="true" />
                      <span>{t("workspace.nav.sign_out")}</span>
                    </button>
                  </div>

                  {/* Quick search trigger */}
                  <button
                    type="button"
                    data-testid="workspace-mobile-command-trigger"
                    onClick={() => {
                      setMobileMenuAnchor(null);
                      setCommandOpen(true);
                    }}
                    className="flex h-10 w-full items-center justify-between gap-2 rounded-xl border border-[var(--um-border)] bg-[var(--um-surface)] px-3 text-xs text-[var(--um-ink-muted)] hover:border-[var(--um-border-strong)] hover:text-[var(--um-ink-secondary)] transition-colors"
                  >
                    <span className="flex items-center gap-2">
                      <Search className="h-4 w-4 shrink-0" aria-hidden="true" />
                      <span>
                        {t("workspace.command.open", {
                          defaultValue: "Quick search",
                        })}
                      </span>
                    </span>
                    <kbd className="font-sans text-[11px] text-[var(--um-ink-muted)]">
                      ⌘K
                    </kbd>
                  </button>

                  {/* Quick nav grid */}
                  <div
                    data-testid="workspace-mobile-nav-grid"
                    className="grid grid-cols-2 gap-2"
                  >
                    {visibleNavItems.slice(5).map((item) => {
                      const Icon = item.icon;
                      return (
                        <Link
                          key={item.id}
                          to={item.to}
                          {...workspacePrefetchHandlers(item.to)}
                          onClick={() => setMobileMenuAnchor(null)}
                          className="flex min-h-11 items-center gap-2.5 rounded-xl border border-[var(--um-border)] bg-[var(--um-surface)] px-3 py-2 text-xs font-medium text-[var(--um-ink)] hover:bg-[var(--um-row-hover)] transition-colors"
                        >
                          <Icon
                            className="h-4 w-4 shrink-0 text-[var(--um-ink-muted)]"
                            aria-hidden="true"
                          />
                          <span className="truncate">{t(item.labelKey)}</span>
                        </Link>
                      );
                    })}
                    {visibleNavItems.some((item) => item.id === "apps") &&
                      !visibleNavItems
                        .slice(5)
                        .some((item) => item.id === "apps") && (
                        <Link
                          to="/workspace/apps"
                          {...workspacePrefetchHandlers("/workspace/apps")}
                          onClick={() => setMobileMenuAnchor(null)}
                          className="flex min-h-11 items-center gap-2.5 rounded-xl border border-[var(--um-border)] bg-[var(--um-surface)] px-3 py-2 text-xs font-medium text-[var(--um-ink)] hover:bg-[var(--um-row-hover)] transition-colors"
                        >
                          <Blocks
                            className="h-4 w-4 shrink-0 text-[var(--um-ink-muted)]"
                            aria-hidden="true"
                          />
                          <span className="truncate">
                            {t("workspace.nav.apps")}
                          </span>
                        </Link>
                      )}
                    <Link
                      to="/workspace/settings"
                      {...workspacePrefetchHandlers("/workspace/settings")}
                      onClick={() => setMobileMenuAnchor(null)}
                      className="flex min-h-11 items-center gap-2.5 rounded-xl border border-[var(--um-border)] bg-[var(--um-surface)] px-3 py-2 text-xs font-medium text-[var(--um-ink)] hover:bg-[var(--um-row-hover)] transition-colors"
                    >
                      <Settings
                        className="h-4 w-4 shrink-0 text-[var(--um-ink-muted)]"
                        aria-hidden="true"
                      />
                      <span className="truncate">
                        {t("workspace.nav.settings")}
                      </span>
                    </Link>
                    {isAdmin && (
                      <Link
                        to="/console"
                        onClick={(e) => {
                          setMobileMenuAnchor(null);
                          handleConsoleLinkClick(e);
                        }}
                        onMouseEnter={prefetchConsoleShell}
                        onFocus={prefetchConsoleShell}
                        className="flex min-h-11 items-center gap-2.5 rounded-xl border border-[var(--um-border)] bg-[var(--um-surface)] px-3 py-2 text-xs font-medium text-[var(--um-ink)] hover:bg-[var(--um-row-hover)] transition-colors"
                      >
                        <Building2
                          className="h-4 w-4 shrink-0 text-[var(--um-ink-muted)]"
                          aria-hidden="true"
                        />
                        <span className="flex-1 truncate">
                          {t("workspace.nav.console")}
                        </span>
                        <ArrowUpRight
                          className="h-3.5 w-3.5 shrink-0 opacity-45"
                          aria-hidden="true"
                        />
                      </Link>
                    )}
                    <Link
                      to="/guides/clients"
                      data-testid="workspace-mobile-help"
                      onClick={() => setMobileMenuAnchor(null)}
                      className="flex min-h-11 items-center gap-2.5 rounded-xl border border-[var(--um-border)] bg-[var(--um-surface)] px-3 py-2 text-xs font-medium text-[var(--um-ink)] hover:bg-[var(--um-row-hover)] transition-colors"
                    >
                      <HelpCircle
                        className="h-4 w-4 shrink-0 text-[var(--um-ink-muted)]"
                        aria-hidden="true"
                      />
                      <span className="truncate">
                        {t("workspace.nav.help")}
                      </span>
                    </Link>
                  </div>

                  {/* Pinned Apps */}
                  {pinnedApps.length > 0 && (
                    <div
                      data-testid="workspace-mobile-apps-section"
                      className="space-y-2 pt-1 border-t border-[var(--um-border)]"
                    >
                      <div className="px-0.5 text-[11px] tracking-[0.04em] text-[var(--um-ink-muted)]">
                        {t("workspace.nav.pinned_apps", {
                          defaultValue: "Pinned Apps",
                        })}
                      </div>
                      <div className="grid grid-cols-2 gap-2">
                        {pinnedApps.map((app) => (
                          <Link
                            key={app.plugin_id}
                            data-testid={`workspace-mobile-pinned-app-${app.plugin_id}`}
                            to={`/workspace/apps/${encodeURIComponent(app.plugin_id)}`}
                            onClick={() => setMobileMenuAnchor(null)}
                            className="flex min-h-11 items-center gap-2.5 rounded-xl border border-[var(--um-border)] bg-[var(--um-surface)] px-3 py-2 text-xs font-medium text-[var(--um-ink)] hover:bg-[var(--um-row-hover)] transition-colors"
                          >
                            <PinnedAppIcon
                              app={app}
                              className="h-4 w-4 shrink-0 text-[var(--um-ink-muted)]"
                            />
                            <span className="truncate">
                              {getAppLabel(app, t, i18n)}
                            </span>
                          </Link>
                        ))}
                      </div>
                    </div>
                  )}

                  {/* Direction 02 Theme 3-state selector + Language pill on one horizontal row */}
                  <div
                    data-testid="workspace-mobile-quick-controls"
                    className="flex items-center justify-between gap-2 pt-2 border-t border-[var(--um-border)]"
                  >
                    {!colorModeLocked && (
                      <div
                        role="radiogroup"
                        aria-label={t("appearance.theme", {
                          defaultValue: "Appearance",
                        })}
                        data-testid="workspace-mobile-theme-segmented"
                        className="inline-flex items-center gap-0.5 rounded-lg border border-[var(--um-border)] bg-[var(--um-surface-subtle)] p-0.5"
                      >
                        {THEME_OPTIONS.map((opt) => {
                          const ModeIcon = opt.Icon;
                          const active = themeMode === opt.mode;
                          const modeLabel = t(
                            `appearance.customizer.color_mode_${opt.mode}`,
                            { defaultValue: opt.defaultLabel },
                          );
                          return (
                            <button
                              key={opt.mode}
                              type="button"
                              role="radio"
                              aria-checked={active}
                              data-testid={`workspace-mobile-theme-${opt.mode}`}
                              onClick={() => applyAndPersistThemeMode(opt.mode)}
                              aria-label={modeLabel}
                              title={modeLabel}
                              className={[
                                "inline-flex h-8 w-9 items-center justify-center rounded-md transition-colors",
                                active
                                  ? "bg-[var(--um-surface)] text-[var(--um-ink)] shadow-sm"
                                  : "text-[var(--um-ink-muted)] hover:text-[var(--um-ink)]",
                              ].join(" ")}
                            >
                              <ModeIcon
                                className="h-4 w-4 shrink-0"
                                data-icon={opt.iconName}
                                aria-hidden="true"
                              />
                            </button>
                          );
                        })}
                      </div>
                    )}
                    <button
                      type="button"
                      data-testid="workspace-mobile-locale-toggle"
                      onClick={() => setLocale(nextLocale)}
                      aria-label={localeToggleAriaLabel}
                      title={localeToggleAriaLabel}
                      className={[
                        "h-9 rounded-lg border border-[var(--um-border)] bg-[var(--um-surface)] hover:border-[var(--um-border-strong)] px-3 text-xs text-[var(--um-ink-secondary)] hover:text-[var(--um-ink)] inline-flex items-center gap-1.5 transition-colors whitespace-nowrap",
                        colorModeLocked ? "ml-auto" : "",
                      ].join(" ")}
                    >
                      <Globe
                        className="h-3.5 w-3.5 shrink-0"
                        aria-hidden="true"
                      />
                      <span>{locale === "en" ? "EN" : "中文"}</span>
                    </button>
                  </div>
                </div>
              </div>
            </>
          )}
        </div>

        <WorkspaceCommandPalette
          open={commandOpen}
          onOpenChange={setCommandOpen}
          apps={visibleApps}
          isAdmin={isAdmin}
        />
      </TooltipProvider>
    </>
  );
}

function WorkspaceShellAccess() {
  const auth = useOptionalAuth();
  const mailbox = (
    getMailboxAddress() ||
    auth?.user?.email ||
    ""
  ).toLowerCase();
  const builtinQuery = useQuery({
    queryKey: ["workspace", "builtin-apps", mailbox],
    queryFn: () =>
      mailboxRequest<{ apps: { id: string }[] }>(
        "/api/v1/mailbox/workspace/builtin-apps",
      ),
    enabled: Boolean(hasMailboxSession() || auth?.isAuthenticated),
    staleTime: 30_000,
    retry: 1,
  });
  const access = useMemo(() => {
    const apps = builtinQuery.isError ? [] : (builtinQuery.data?.apps ?? []);
    return {
      tasks: apps.some((app) => app.id === "tasks"),
      notes: apps.some((app) => app.id === "notes"),
    };
  }, [builtinQuery.data, builtinQuery.isError]);
  return (
    <BuiltinAccessContext.Provider value={access}>
      <WorkspaceShellDefault />
    </BuiltinAccessContext.Provider>
  );
}

export function WorkspaceShell() {
  return (
    <WorkspaceRuntimeProvider>
      <WorkspaceShellAccess />
    </WorkspaceRuntimeProvider>
  );
}
