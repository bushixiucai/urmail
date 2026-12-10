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
  AlertTriangle,
  ArrowDown,
  ArrowUp,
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
  Pin,
  Search,
  Settings,
  SlidersHorizontal,
  Sun,
} from "lucide-react";
import { useOptionalAuth } from "@/app/auth-context";
import { request } from "@/lib/api/client";
import { prefetchConsoleShell } from "@/app/surface-prefetch";
import { SidebarBrandHeader } from "@/components/sidebar-brand-header";
import { QuickThemeLocaleControls } from "@/components/quick-theme-locale-controls";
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
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from "@/components/ui/tooltip";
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
  isSettingsOnlyWorkspaceApp,
  normalizeWorkspaceApps,
  type NormalizedWorkspaceAppItem,
  type WorkspaceAppsResponse,
} from "@/features/workspace/apps/workspace-apps-page";
import { PluginIcon } from "@/features/workspace/components/plugin-icon";
import { WorkspaceCommandPalette } from "@/features/workspace/components/workspace-command-palette";
import { listTasks } from "@/features/workspace/tasks/api";
import {
  applyThemeBootstrapTokens,
  type ThemeBootstrapIdentity,
  type ThemeBootstrapOptions,
  type ThemeUserChoice,
} from "@/features/webmail-next/theme-tokens";
import type { UserAppearanceSyncPayload } from "@/features/webmail-next/use-webmail-preferences";
import type {
  WorkspaceCommandActionManifest,
  WorkspaceHomeWidgetManifest,
} from "@/features/workspace/apps/workspace-apps-page";
import { loadTextdomain } from "@urmail/i18n";
import {
  isWorkspaceRoute,
  loadWorkspaceExtensions,
  resolveTemplate,
  type ExtensionApiClient,
} from "@urmail/sdk";
import { Region } from "@urmail/ui";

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
  rpc_path?: string;
  blocks?: unknown[];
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
  stylesheets?: string[];
  options?: ThemeBootstrapOptions;
  identity?: ThemeBootstrapIdentity;
}

export interface ThemeBootstrapPreview {
  active?: boolean;
  theme_id?: string;
}

export interface WorkspaceHomeWidgetBootstrapItem extends WorkspaceHomeWidgetManifest {
  plugin_id: string;
  granted?: boolean;
  consent_required?: boolean;
}

export interface WorkspaceCommandActionBootstrapItem extends WorkspaceCommandActionManifest {
  plugin_id: string;
  granted?: boolean;
  consent_required?: boolean;
}

interface ThemeBootstrapResponse extends ThemeBootstrapRecord {
  theme?: ThemeBootstrapRecord;
  layout?: ThemeBootstrapOptions["layout"];
  user_choice?: ThemeUserChoice;
  user_preferences?: UserAppearanceSyncPayload;
  preview?: ThemeBootstrapPreview;
}

interface PluginRuntimeResponse {
  ui_slots?: WorkspaceThemeUISlot[];
  home_widgets?: WorkspaceHomeWidgetBootstrapItem[];
  command_actions?: WorkspaceCommandActionBootstrapItem[];
  capabilities?: Record<string, string[]>;
}

export interface WorkspaceThemeContextValue {
  themeOptions?: ThemeBootstrapOptions;
  themeIdentity?: ThemeBootstrapIdentity;
  themeStylesheets?: string[];
  themePreview?: ThemeBootstrapPreview;
  userChoice?: ThemeUserChoice;
  userPreferences?: UserAppearanceSyncPayload;
  uiSlots?: WorkspaceThemeUISlot[];
  homeWidgets?: WorkspaceHomeWidgetBootstrapItem[];
  commandActions?: WorkspaceCommandActionBootstrapItem[];
  capabilities?: Record<string, string[]>;
  hiddenCoreApps?: string[];
  toggleCoreAppPin?: (appId: string) => void;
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

type SidebarMode = "rail" | "expanded";

const SIDEBAR_MODE_STORAGE_KEY = "urmail.workspace.sidebar_mode";
const PINNED_APPS_STORAGE_KEY = "urmail.workspace.pinned_apps";
const HIDDEN_CORE_APPS_STORAGE_KEY = "urmail.workspace.hidden_core_apps";

function readStoredSidebarMode(): SidebarMode | null {
  if (typeof window === "undefined") return null;
  try {
    const val = window.localStorage.getItem(SIDEBAR_MODE_STORAGE_KEY);
    return val === "rail" || val === "expanded" ? val : null;
  } catch {
    return null;
  }
}

function readStoredPinnedApps(): string[] | null {
  if (typeof window === "undefined") return null;
  try {
    const raw = window.localStorage.getItem(PINNED_APPS_STORAGE_KEY);
    if (!raw) return null;
    const parsed: unknown = JSON.parse(raw);
    if (!Array.isArray(parsed)) return null;
    return parsed.filter(
      (id): id is string => typeof id === "string" && id.trim().length > 0,
    );
  } catch {
    return null;
  }
}

function readStoredHiddenCoreApps(): string[] {
  if (typeof window === "undefined") return [];
  try {
    const raw = window.localStorage.getItem(HIDDEN_CORE_APPS_STORAGE_KEY);
    if (!raw) return [];
    const parsed: unknown = JSON.parse(raw);
    if (!Array.isArray(parsed)) return [];
    return parsed.filter(
      (id): id is string => typeof id === "string" && id.trim().length > 0,
    );
  } catch {
    return [];
  }
}

function writeStorageValue(key: string, value: string): void {
  if (typeof window === "undefined") return;
  try {
    window.localStorage.setItem(key, value);
  } catch {
    // ignore storage quota errors
  }
}

function getAppIconName(app: NormalizedWorkspaceAppItem): string | undefined {
  const withIcon = app as NormalizedWorkspaceAppItem & { icon?: string };
  if (typeof withIcon.icon === "string" && withIcon.icon.trim()) {
    return withIcon.icon.trim();
  }
  const slots = [...(app.ui_slots ?? []), ...(app.slots ?? [])];
  for (const s of slots) {
    if (typeof s.icon === "string" && s.icon.trim()) {
      return s.icon.trim();
    }
  }
  return undefined;
}

function getAppLabel(
  app: NormalizedWorkspaceAppItem,
  t: (key: string, opts?: Record<string, unknown>) => string,
  i18n?: { exists?: (key: string) => boolean },
): string {
  const fallback = app.name?.trim() || app.plugin_id;
  const slots = [...(app.ui_slots ?? []), ...(app.slots ?? [])];
  const appSlot = slots.find((s) => s.slot === "workspace.app@1");
  const slotLabelKey =
    (appSlot as { label_key?: string; title_key?: string } | undefined)
      ?.label_key ?? appSlot?.title_key;
  const slug = app.plugin_id.replace(/^urmail-/, "");
  const underscoreId = app.plugin_id.replace(/-/g, "_");
  const underscoreSlug = slug.replace(/-/g, "_");
  const candidates = Array.from(
    new Set(
      [
        slotLabelKey,
        `plugin.${app.plugin_id}.slot.app`,
        `plugin.${underscoreId}.slot.app`,
        `plugin.${slug}.slot.app`,
        `plugin.${underscoreSlug}.slot.app`,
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

function WorkspaceShellDefault() {
  const { t, i18n } = useTranslation();
  const { locale, setLocale } = useI18nLocale();
  const auth = useOptionalAuth();
  const themeCtx = useOptionalThemeMode();
  const { toast, dismiss: dismissToasts } = useToast();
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
  const [themeStylesheets, setThemeStylesheets] = useState<string[]>([]);
  const [themePreview, setThemePreview] = useState<
    ThemeBootstrapPreview | undefined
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
  const [homeWidgets, setHomeWidgets] = useState<
    WorkspaceHomeWidgetBootstrapItem[] | undefined
  >(undefined);
  const [commandActions, setCommandActions] = useState<
    WorkspaceCommandActionBootstrapItem[] | undefined
  >(undefined);
  const [capabilities, setCapabilities] = useState<
    Record<string, string[]> | undefined
  >(undefined);
  const [bootstrapReloadNonce, setBootstrapReloadNonce] = useState(0);
  const [userMenuOpen, setUserMenuOpen] = useState(false);
  const [mobileMenuOpen, setMobileMenuOpen] = useState(false);
  const [commandOpen, setCommandOpen] = useState(false);
  const [managePinnedOpen, setManagePinnedOpen] = useState(false);
  const [sidebarMode, setSidebarMode] = useState<SidebarMode>(
    () => readStoredSidebarMode() ?? "rail",
  );
  const [pinnedAppIds, setPinnedAppIds] = useState<string[] | null>(() =>
    readStoredPinnedApps(),
  );
  const [hiddenCoreApps, setHiddenCoreApps] = useState<string[]>(() =>
    readStoredHiddenCoreApps(),
  );
  const userEditedHiddenCoreRef = useRef(false);
  const [loadedExtensionNamespaces, setLoadedExtensionNamespaces] = useState<
    string[]
  >([]);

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
  const managePinnedRef = useRef<HTMLDivElement>(null);
  const managePinnedBtnRef = useRef<HTMLButtonElement>(null);
  const userToggledSidebarRef = useRef(false);
  const userEditedPinnedRef = useRef(false);
  const handledOAuthCallbackRef = useRef<string | null>(null);

  useEffect(() => {
    const params = new URLSearchParams(location.search);
    const pluginId = params.get("plugin_oauth_id")?.trim() ?? "";
    const code = params.get("code")?.trim() ?? "";
    const state = params.get("state")?.trim() ?? "";
    if (!pluginId || !code || !state) return;

    const callbackKey = `${pluginId}:${code}:${state}`;
    if (handledOAuthCallbackRef.current === callbackKey) return;
    handledOAuthCallbackRef.current = callbackKey;

    let cancelled = false;
    void (async () => {
      try {
        await mailboxRequest(
          `/api/v1/mailbox/plugins/${encodeURIComponent(pluginId)}/rpc/oauth/callback`,
          {
            method: "POST",
            body: { code, state },
          },
        );
        if (!cancelled) {
          toast({
            variant: "success",
            title: t("workspace.apps.oauth_connected", {
              defaultValue: "授权连接成功",
            }),
          });
        }
      } catch (err) {
        if (!cancelled) {
          toast({
            variant: "destructive",
            title: t("workspace.apps.oauth_failed", {
              defaultValue: "授权连接失败",
            }),
            description: err instanceof Error ? err.message : undefined,
          });
        }
      } finally {
        if (!cancelled) {
          navigate(`/workspace/apps/${encodeURIComponent(pluginId)}`, {
            replace: true,
          });
        }
      }
    })();

    return () => {
      cancelled = true;
    };
  }, [location.search, navigate, t, toast]);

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
        document
          .querySelectorAll('link[data-urmail-theme-css="1"]')
          .forEach((el) => el.remove());
      }
    };
  }, []);

  useEffect(() => {
    if (typeof document === "undefined") return;
    const mountedLinks: HTMLLinkElement[] = [];
    document
      .querySelectorAll('link[data-urmail-theme-css="1"]')
      .forEach((el) => el.remove());

    for (const url of themeStylesheets) {
      const link = document.createElement("link");
      link.rel = "stylesheet";
      link.setAttribute("data-urmail-theme-css", "1");
      link.href = url;
      document.head.appendChild(link);
      mountedLinks.push(link);
    }

    return () => {
      for (const link of mountedLinks) {
        link.remove();
      }
    };
  }, [themeStylesheets]);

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
        const rawOptions = data.options ?? theme.options;
        const nextOptions =
          rawOptions || data.layout
            ? {
                ...rawOptions,
                layout: rawOptions?.layout ?? data.layout,
              }
            : undefined;
        const nextIdentity = data.identity ?? theme.identity;
        const rawStylesheets = Array.isArray(theme.stylesheets)
          ? theme.stylesheets
          : Array.isArray(data.stylesheets)
            ? data.stylesheets
            : [];
        const nextStylesheets = rawStylesheets.filter(
          (url): url is string =>
            typeof url === "string" && url.trim().length > 0,
        );
        setThemeStylesheets(nextStylesheets);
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
        setThemePreview(
          data.preview && typeof data.preview === "object"
            ? data.preview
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
        if (!userToggledSidebarRef.current) {
          const serverSidebarMode = data.user_preferences?.sidebar_mode;
          if (
            serverSidebarMode === "rail" ||
            serverSidebarMode === "expanded"
          ) {
            setSidebarMode(serverSidebarMode);
            writeStorageValue(SIDEBAR_MODE_STORAGE_KEY, serverSidebarMode);
          } else if (!readStoredSidebarMode()) {
            const themeDefault: SidebarMode =
              nextOptions?.layout?.sidebar === "full" ? "expanded" : "rail";
            setSidebarMode(themeDefault);
          }
        }
        if (
          !userEditedPinnedRef.current &&
          Array.isArray(data.user_preferences?.pinned_apps)
        ) {
          const serverPinned = data.user_preferences.pinned_apps.filter(
            (id): id is string =>
              typeof id === "string" && id.trim().length > 0,
          );
          setPinnedAppIds(serverPinned);
          writeStorageValue(
            PINNED_APPS_STORAGE_KEY,
            JSON.stringify(serverPinned),
          );
        }
        if (
          !userEditedHiddenCoreRef.current &&
          Array.isArray(data.user_preferences?.hidden_core_apps)
        ) {
          const serverHidden = data.user_preferences.hidden_core_apps.filter(
            (id): id is string =>
              typeof id === "string" && id.trim().length > 0,
          );
          setHiddenCoreApps(serverHidden);
          writeStorageValue(
            HIDDEN_CORE_APPS_STORAGE_KEY,
            JSON.stringify(serverHidden),
          );
        }
        applyThemeBootstrapTokens(theme.tokens ?? {}, nextIdentity);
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

    void fetch("/api/v1/mailbox/plugins/runtime", {
      method: "GET",
      credentials: "include",
      headers,
      signal: controller?.signal,
    })
      .then(async (res) => {
        if (!res || !res.ok || cancelled) return;
        const data = (await res.json()) as PluginRuntimeResponse | null;
        if (cancelled || !data || typeof data !== "object") return;
        setUiSlots(Array.isArray(data.ui_slots) ? data.ui_slots : undefined);
        setHomeWidgets(
          Array.isArray(data.home_widgets) ? data.home_widgets : undefined,
        );
        setCommandActions(
          Array.isArray(data.command_actions)
            ? data.command_actions
            : undefined,
        );
        setCapabilities(
          data.capabilities && typeof data.capabilities === "object"
            ? data.capabilities
            : undefined,
        );
      })
      .catch(() => {
        // Ignore network/abort errors gracefully so tests & fallback stay intact.
      });

    return () => {
      cancelled = true;
      controller?.abort();
    };
  }, [bootstrapReloadNonce]);

  const inWorkspace = isWorkspaceRoute(location.pathname);

  useEffect(() => {
    if (!inWorkspace) return;
    let cancelled = false;
    const token = getMailboxToken();
    const headers: Record<string, string> = {};
    if (token) {
      headers.Authorization = `Bearer ${token}`;
    }

    const extensionApi: ExtensionApiClient = {
      async request<T = unknown>(path: string, init?: RequestInit): Promise<T> {
        const method = (init?.method ?? "GET").toUpperCase();
        const reqHeaders = new Headers(init?.headers);
        const currentToken = getMailboxToken();
        if (currentToken && !reqHeaders.has("Authorization")) {
          reqHeaders.set("Authorization", `Bearer ${currentToken}`);
        }
        if (
          method !== "GET" &&
          method !== "HEAD" &&
          method !== "OPTIONS" &&
          !reqHeaders.has("X-CSRF-Token")
        ) {
          const csrf = getCSRFToken();
          if (csrf) {
            reqHeaders.set("X-CSRF-Token", csrf);
          }
        }
        const response = await globalThis.fetch(path, {
          credentials: "same-origin",
          ...init,
          headers: reqHeaders,
        });
        if (!response.ok) {
          throw new Error(`Request failed (${response.status}): ${path}`);
        }
        return (await response.json()) as T;
      },
      get<T = unknown>(path: string): Promise<T> {
        return extensionApi.request<T>(path, { method: "GET" });
      },
      post<T = unknown>(path: string, body?: unknown): Promise<T> {
        return extensionApi.request<T>(path, {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: body === undefined ? undefined : JSON.stringify(body),
        });
      },
    };

    void loadWorkspaceExtensions({
      pathname: location.pathname,
      contextOptions: { locale, api: extensionApi },
      headers,
    })
      .then((result) => {
        if (cancelled || result.skipped) return;
        setLoadedExtensionNamespaces(result.loaded);
      })
      .catch(() => {
        // Extension loader failures are isolated per-extension.
      });

    return () => {
      cancelled = true;
    };
  }, [inWorkspace, locale, bootstrapReloadNonce]);

  useEffect(() => {
    const textdomains = new Set<string>();
    for (const ns of loadedExtensionNamespaces) {
      if (ns) textdomains.add(ns);
    }
    if (capabilities) {
      for (const list of Object.values(capabilities)) {
        if (Array.isArray(list)) {
          for (const id of list) {
            if (typeof id === "string" && id.trim()) {
              textdomains.add(`plugin:${id.trim()}`);
            }
          }
        }
      }
    }
    if (textdomains.size === 0) return;
    let cancelled = false;
    for (const domain of textdomains) {
      void loadTextdomain(domain, locale).catch(() => {
        if (!cancelled) {
          // Non-fatal: extensions without locale bundles fall back to defaults.
        }
      });
    }
    return () => {
      cancelled = true;
    };
  }, [capabilities, locale, loadedExtensionNamespaces]);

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
  const pinnedApps = useMemo(() => {
    if (pinnedAppIds === null) {
      return connectedApps.slice(0, 4);
    }
    const byId = new Map(connectedApps.map((app) => [app.plugin_id, app]));
    return pinnedAppIds
      .map((id) => byId.get(id))
      .filter((app): app is NormalizedWorkspaceAppItem => Boolean(app));
  }, [connectedApps, pinnedAppIds]);

  const effectivePinnedIds = useMemo(
    () => pinnedApps.map((app) => app.plugin_id),
    [pinnedApps],
  );

  const dedupedSidebarSlots = useMemo(() => {
    if (!uiSlots) return [];
    const pinnedSet = new Set(effectivePinnedIds);
    return uiSlots.filter(
      (item) =>
        item.slot === "workspace.sidebar.nav@1" &&
        !pinnedSet.has(item.plugin_id),
    );
  }, [uiSlots, effectivePinnedIds]);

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

  const patchAppearancePreference = useCallback(
    (payload: Record<string, unknown>) => {
      if (
        typeof fetch === "function" &&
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
        void fetch("/api/v1/mailbox/preferences/appearance", {
          method: "PATCH",
          credentials: "include",
          headers,
          body: JSON.stringify(payload),
        }).catch(() => {
          // localStorage already persisted the choice.
        });
      }
    },
    [auth?.isAuthenticated],
  );

  const setThemeMode = themeCtx?.setMode;
  const applyAndPersistThemeMode = useCallback(
    (nextMode: ThemeMode) => {
      if (colorModeLocked || !setThemeMode) return;
      setThemeMode(nextMode);
      patchAppearancePreference({ theme_mode: nextMode });
    },
    [colorModeLocked, setThemeMode, patchAppearancePreference],
  );

  const handleToggleSidebarMode = useCallback(() => {
    const nextMode: SidebarMode =
      sidebarMode === "expanded" ? "rail" : "expanded";
    userToggledSidebarRef.current = true;
    setSidebarMode(nextMode);
    writeStorageValue(SIDEBAR_MODE_STORAGE_KEY, nextMode);
    setUserPreferences((prev) =>
      prev ? { ...prev, sidebar_mode: nextMode } : { sidebar_mode: nextMode },
    );
    patchAppearancePreference({ sidebar_mode: nextMode });
  }, [sidebarMode, patchAppearancePreference]);

  const updatePinnedApps = useCallback(
    (nextIds: string[]) => {
      const deduped = Array.from(new Set(nextIds));
      userEditedPinnedRef.current = true;
      setPinnedAppIds(deduped);
      writeStorageValue(PINNED_APPS_STORAGE_KEY, JSON.stringify(deduped));
      setUserPreferences((prev) =>
        prev ? { ...prev, pinned_apps: deduped } : { pinned_apps: deduped },
      );
      patchAppearancePreference({ pinned_apps: deduped });
    },
    [patchAppearancePreference],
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

  const toggleCoreAppPin = useCallback(
    (appId: string) => {
      if (appId === "home" || appId === "apps") return;
      userEditedHiddenCoreRef.current = true;
      setHiddenCoreApps((prev) => {
        const isCurrentlyHidden = prev.includes(appId);
        const next = isCurrentlyHidden
          ? prev.filter((id) => id !== appId)
          : Array.from(new Set([...prev, appId]));
        writeStorageValue(HIDDEN_CORE_APPS_STORAGE_KEY, JSON.stringify(next));
        setUserPreferences((p) =>
          p ? { ...p, hidden_core_apps: next } : { hidden_core_apps: next },
        );
        patchAppearancePreference({ hidden_core_apps: next });
        return next;
      });
    },
    [patchAppearancePreference],
  );

  const visibleNavItems = useMemo(
    () =>
      WORKSPACE_NAV_ITEMS.filter(
        (item) =>
          item.id === "home" ||
          item.id === "apps" ||
          !hiddenCoreApps.includes(item.id),
      ),
    [hiddenCoreApps],
  );

  const themeContextValue = useMemo<WorkspaceThemeContextValue>(
    () => ({
      themeOptions,
      themeIdentity,
      themeStylesheets,
      themePreview,
      userChoice,
      userPreferences,
      uiSlots,
      homeWidgets,
      commandActions,
      capabilities,
      hiddenCoreApps,
      toggleCoreAppPin,
      reloadThemeBootstrap,
    }),
    [
      themeOptions,
      themeIdentity,
      themeStylesheets,
      themePreview,
      userChoice,
      userPreferences,
      uiSlots,
      homeWidgets,
      commandActions,
      capabilities,
      hiddenCoreApps,
      toggleCoreAppPin,
      reloadThemeBootstrap,
    ],
  );

  const isExpanded = sidebarMode === "expanded";
  const isSettingsActive = location.pathname.startsWith("/workspace/settings");
  const isMobileMoreActive =
    location.pathname.startsWith("/workspace/contacts") ||
    location.pathname.startsWith("/workspace/directory") ||
    location.pathname.startsWith("/workspace/apps") ||
    isSettingsActive;

  return (
    <WorkspaceThemeContext.Provider value={themeContextValue}>
      <TooltipProvider delayDuration={300}>
        <div
          data-radius={themeOptions?.radius ?? "standard"}
          data-font-stack={themeOptions?.font_stack ?? "system"}
          className="vellum-shell flex h-dvh w-full flex-col md:flex-row overflow-hidden bg-background text-foreground"
        >
          <BrandAppearance brand={effectiveBrand} applyTitle={false} />

          <aside
            data-testid="workspace-app-rail"
            data-sidebar-mode={sidebarMode}
            className={[
              "hidden md:flex shrink-0 border-r border-border bg-muted/30 flex-col justify-between py-3 overflow-y-auto overflow-x-hidden select-none z-40 transition-[width] duration-200 ease-out",
              isExpanded
                ? "w-[220px] items-stretch px-2"
                : "w-[68px] items-center px-1",
            ].join(" ")}
          >
            <div
              className={[
                "flex flex-col gap-1 w-full",
                isExpanded ? "items-stretch" : "items-center",
              ].join(" ")}
            >
              <div className="mb-1.5 w-full">
                <SidebarBrandHeader
                  to="/workspace"
                  brandName={brandName}
                  logoUrl={logoUrl}
                  brandBadgeContent={brandName.charAt(0)}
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
                <button
                  type="button"
                  data-testid="workspace-command-trigger"
                  onClick={() => setCommandOpen(true)}
                  aria-label={t("workspace.command.trigger_label", {
                    defaultValue: "Search workspace (⌘K)",
                  })}
                  className="mb-1.5 flex h-8 w-full items-center justify-between gap-2 rounded-md border border-border/70 bg-background/80 px-2.5 text-xs font-medium text-muted-foreground hover:bg-muted hover:text-foreground transition-colors"
                >
                  <span className="flex items-center gap-2 truncate">
                    <Search className="h-3.5 w-3.5 shrink-0" />
                    <span className="truncate">
                      {t("workspace.command.open", {
                        defaultValue: "Quick search",
                      })}
                    </span>
                  </span>
                  <kbd className="rounded border border-border bg-muted px-1 py-0.5 text-[10px] font-mono">
                    ⌘K
                  </kbd>
                </button>
              ) : (
                <Tooltip>
                  <TooltipTrigger asChild>
                    <button
                      type="button"
                      data-testid="workspace-command-trigger"
                      onClick={() => setCommandOpen(true)}
                      aria-label={t("workspace.command.trigger_label", {
                        defaultValue: "Search workspace (⌘K)",
                      })}
                      className="mb-1 flex h-7 w-full items-center justify-center gap-1 rounded-md border border-border/70 bg-background/80 px-1 text-[10px] font-medium text-muted-foreground hover:bg-muted hover:text-foreground transition-colors"
                    >
                      <Search className="h-3 w-3 shrink-0" />
                      <span className="font-mono">⌘K</span>
                    </button>
                  </TooltipTrigger>
                  <TooltipContent side="right">
                    {t("workspace.command.trigger_label", {
                      defaultValue: "Search workspace (⌘K)",
                    })}
                  </TooltipContent>
                </Tooltip>
              )}

              {isExpanded && (
                <div className="px-2 pt-1 pb-0.5 text-[11px] font-medium text-muted-foreground">
                  {t("workspace.nav.section_workspace", {
                    defaultValue: "Workspace",
                  })}
                </div>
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
                      data-testid={`workspace-nav-${item.id}`}
                      aria-label={label}
                      className={() =>
                        [
                          "flex w-full items-center gap-2.5 rounded-md px-2.5 py-1.5 text-xs font-medium transition-colors",
                          isItemActive
                            ? "bg-accent text-accent-foreground shadow-sm"
                            : "text-muted-foreground hover:bg-muted hover:text-foreground",
                        ].join(" ")
                      }
                    >
                      <Icon className="h-4 w-4 shrink-0" />
                      <span className="flex-1 truncate">{label}</span>
                      {showMailBadge && (
                        <span
                          data-testid="workspace-nav-mail-badge"
                          className="inline-flex h-4 min-w-[18px] items-center justify-center rounded-full bg-primary px-1.5 text-[10px] font-semibold leading-none text-primary-foreground tabular-nums"
                        >
                          {formatBadgeCount(unreadMailCount)}
                        </span>
                      )}
                      {showTasksBadge && (
                        <span
                          data-testid="workspace-nav-tasks-badge"
                          className={[
                            "inline-flex h-4 min-w-[18px] items-center justify-center rounded-full px-1.5 text-[10px] font-semibold leading-none tabular-nums",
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
                }

                return (
                  <Tooltip key={item.id}>
                    <TooltipTrigger asChild>
                      <NavLink
                        to={item.to}
                        data-testid={`workspace-nav-${item.id}`}
                        aria-label={label}
                        className={[
                          "relative flex w-full flex-col items-center justify-center gap-0.5 rounded-md px-1 py-1.5 text-[11px] leading-tight font-medium transition-colors",
                          isItemActive
                            ? "bg-accent text-accent-foreground shadow-sm"
                            : "text-muted-foreground hover:bg-muted hover:text-foreground",
                        ].join(" ")}
                      >
                        <Icon className="h-4 w-4 shrink-0" />
                        <span className="max-w-full truncate text-center">
                          {label}
                        </span>
                        {showMailBadge && (
                          <span
                            data-testid="workspace-nav-mail-badge"
                            className="absolute right-1 top-0.5 inline-flex h-4 min-w-[16px] items-center justify-center rounded-full bg-primary px-1 text-[10px] font-semibold leading-none text-primary-foreground tabular-nums"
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
                                ? "bg-destructive text-destructive-foreground"
                                : "bg-muted-foreground/20 text-foreground",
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

              {(pinnedApps.length > 0 ||
                (isExpanded && connectedApps.length > 0) ||
                dedupedSidebarSlots.length > 0) && (
                <>
                  {isExpanded ? (
                    <div className="relative mt-2 pt-2 border-t border-border">
                      <div className="flex items-center justify-between px-2 pb-1">
                        <span className="text-[11px] font-medium text-muted-foreground">
                          {t("workspace.nav.pinned_apps", {
                            defaultValue: "Pinned Apps",
                          })}
                        </span>
                        {connectedApps.length > 0 && (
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
                            className="flex h-5 w-5 items-center justify-center rounded text-muted-foreground hover:bg-muted hover:text-foreground transition-colors"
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
                          className="absolute left-0 right-0 top-full z-50 mt-1 rounded-lg border border-border bg-popover p-2 text-popover-foreground shadow-lg"
                        >
                          <div className="mb-1.5 flex items-center justify-between px-1">
                            <span className="text-[11px] font-semibold text-foreground">
                              {t("workspace.nav.manage_pinned", {
                                defaultValue: "Manage Pinned",
                              })}
                            </span>
                            <Pin className="h-3 w-3 text-muted-foreground" />
                          </div>
                          <div className="max-h-52 space-y-1 overflow-y-auto">
                            {[
                              ...pinnedApps,
                              ...connectedApps.filter(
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
                                  className="flex items-center gap-1 rounded px-1 py-1 text-xs hover:bg-muted/60"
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
                                          ? "border-primary bg-primary text-primary-foreground"
                                          : "border-border bg-background",
                                      ].join(" ")}
                                    >
                                      {isPinned ? "✓" : ""}
                                    </span>
                                    <PluginIcon
                                      name={getAppIconName(app)}
                                      className="h-3.5 w-3.5 shrink-0 text-muted-foreground"
                                    />
                                    <span className="truncate text-foreground">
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
                                        className="rounded p-0.5 text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-30"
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
                                        className="rounded p-0.5 text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-30"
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
                      className="my-1 h-px w-8 bg-border"
                      aria-hidden="true"
                    />
                  )}

                  {pinnedApps.map((app) => {
                    const appLabel = getAppLabel(app, t, i18n);
                    const appIcon = getAppIconName(app);
                    const isSettingsOnly = isSettingsOnlyWorkspaceApp(
                      app,
                      capabilities,
                    );
                    const appTo = isSettingsOnly
                      ? `/workspace/settings?tab=${encodeURIComponent(`plugin:${app.plugin_id}`)}`
                      : `/workspace/apps/${encodeURIComponent(app.plugin_id)}`;
                    const isAppActive = isSettingsOnly
                      ? location.pathname === "/workspace/settings" &&
                        searchParams.get("tab") === `plugin:${app.plugin_id}`
                      : location.pathname === appTo ||
                        location.pathname.startsWith(`${appTo}/`);

                    if (isExpanded) {
                      return (
                        <NavLink
                          key={app.plugin_id}
                          to={appTo}
                          data-testid={`workspace-pinned-app-${app.plugin_id}`}
                          aria-label={appLabel}
                          className={() =>
                            [
                              "flex w-full items-center gap-2.5 rounded-md px-2.5 py-1.5 text-xs font-medium transition-colors",
                              isAppActive
                                ? "bg-accent text-accent-foreground shadow-sm"
                                : "text-muted-foreground hover:bg-muted hover:text-foreground",
                            ].join(" ")
                          }
                        >
                          <PluginIcon
                            name={appIcon}
                            className="h-4 w-4 shrink-0"
                          />
                          <span className="flex-1 truncate">{appLabel}</span>
                        </NavLink>
                      );
                    }

                    return (
                      <Tooltip key={app.plugin_id}>
                        <TooltipTrigger asChild>
                          <NavLink
                            to={appTo}
                            data-testid={`workspace-pinned-app-${app.plugin_id}`}
                            aria-label={appLabel}
                            className={[
                              "flex w-full flex-col items-center justify-center gap-0.5 rounded-md px-1 py-1.5 text-[10px] leading-tight font-medium transition-colors",
                              isAppActive
                                ? "bg-accent text-accent-foreground shadow-sm"
                                : "text-muted-foreground hover:bg-muted hover:text-foreground",
                            ].join(" ")}
                          >
                            <PluginIcon
                              name={appIcon}
                              className="h-4 w-4 shrink-0"
                            />
                            <span className="max-w-full truncate text-center">
                              {appLabel}
                            </span>
                          </NavLink>
                        </TooltipTrigger>
                        <TooltipContent side="right">{appLabel}</TooltipContent>
                      </Tooltip>
                    );
                  })}
                </>
              )}

              <Region
                name="workspace.shell.nav"
                layout="vertical"
                context={{
                  sidebarMode,
                  isExpanded,
                  pathname: location.pathname,
                }}
              />
            </div>

            <div
              className={[
                "flex flex-col gap-1 w-full pt-2 border-t border-border/60",
                isExpanded ? "items-stretch" : "items-center px-0.5",
              ].join(" ")}
            >
              <Region
                name="workspace.shell.sidebar.footer"
                layout="vertical"
                context={{
                  sidebarMode,
                  isExpanded,
                  pathname: location.pathname,
                }}
              />
              {isExpanded ? (
                <Link
                  to="/workspace/settings"
                  data-testid="workspace-nav-settings"
                  aria-label={t("workspace.nav.settings")}
                  className={[
                    "flex w-full items-center gap-2.5 rounded-md px-2.5 py-1.5 text-xs font-medium transition-colors",
                    isSettingsActive
                      ? "bg-accent text-accent-foreground shadow-sm"
                      : "text-muted-foreground hover:bg-muted hover:text-foreground",
                  ].join(" ")}
                >
                  <Settings className="h-4 w-4 shrink-0" />
                  <span className="truncate">
                    {t("workspace.nav.settings")}
                  </span>
                </Link>
              ) : (
                <Tooltip>
                  <TooltipTrigger asChild>
                    <Link
                      to="/workspace/settings"
                      data-testid="workspace-nav-settings"
                      aria-label={t("workspace.nav.settings")}
                      className={[
                        "flex h-9 w-9 items-center justify-center rounded-md transition-colors",
                        isSettingsActive
                          ? "bg-accent text-accent-foreground shadow-sm"
                          : "text-muted-foreground hover:bg-muted hover:text-foreground",
                      ].join(" ")}
                    >
                      <Settings className="h-4 w-4 shrink-0" />
                    </Link>
                  </TooltipTrigger>
                  <TooltipContent side="right">
                    {t("workspace.nav.settings")}
                  </TooltipContent>
                </Tooltip>
              )}

              {isAdmin &&
                (isExpanded ? (
                  <Link
                    to="/console"
                    data-testid="workspace-nav-console"
                    aria-label={t("workspace.nav.console")}
                    onMouseEnter={prefetchConsoleShell}
                    onFocus={prefetchConsoleShell}
                    className="flex w-full items-center gap-2.5 rounded-md px-2.5 py-1.5 text-xs font-medium text-muted-foreground hover:bg-muted hover:text-foreground transition-colors"
                  >
                    <Building2 className="h-4 w-4 shrink-0" />
                    <span className="truncate">
                      {t("workspace.nav.console")}
                    </span>
                  </Link>
                ) : (
                  <Tooltip>
                    <TooltipTrigger asChild>
                      <Link
                        to="/console"
                        data-testid="workspace-nav-console"
                        aria-label={t("workspace.nav.console")}
                        onMouseEnter={prefetchConsoleShell}
                        onFocus={prefetchConsoleShell}
                        className="flex h-9 w-9 items-center justify-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground transition-colors"
                      >
                        <Building2 className="h-4 w-4 shrink-0" />
                      </Link>
                    </TooltipTrigger>
                    <TooltipContent side="right">
                      {t("workspace.nav.console")}
                    </TooltipContent>
                  </Tooltip>
                ))}

              <div className={isExpanded ? "pt-1" : "flex justify-center pt-1"}>
                <QuickThemeLocaleControls
                  layout={isExpanded ? "vertical" : "compact"}
                  colorModeLocked={colorModeLocked}
                  onThemeModeChange={applyAndPersistThemeMode}
                />
              </div>

              <div className={isExpanded ? "mt-1" : "mt-1 flex justify-center"}>
                <DropdownMenu
                  open={userMenuOpen}
                  onOpenChange={setUserMenuOpen}
                >
                  <DropdownMenuTrigger asChild>
                    <button
                      type="button"
                      data-testid="workspace-user-menu-btn"
                      aria-label={userEmail || t("workspace.nav.account_menu")}
                      title={userEmail || t("workspace.nav.account_menu")}
                      className={
                        isExpanded
                          ? "flex w-full items-center gap-2.5 rounded-md px-2 py-1.5 text-left hover:bg-muted transition-colors"
                          : "flex h-9 w-9 items-center justify-center rounded-full bg-primary/15 text-primary text-xs font-semibold hover:bg-primary/25 transition-colors"
                      }
                    >
                      <span
                        className={
                          isExpanded
                            ? "flex h-7 w-7 shrink-0 items-center justify-center rounded-full bg-primary/15 text-primary text-xs font-semibold"
                            : ""
                        }
                      >
                        {userInitials(userEmail, auth?.user?.display_name)}
                      </span>
                      {isExpanded && (
                        <span className="min-w-0 flex-1 truncate text-xs font-medium text-foreground">
                          {auth?.user?.display_name ||
                            userEmail ||
                            t("workspace.nav.account_menu")}
                        </span>
                      )}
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
                          <span className="flex-1">
                            {t("appearance.theme")}
                          </span>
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
            className="flex min-w-0 min-h-0 flex-1 flex-col overflow-auto animate-in fade-in duration-150"
          >
            <Region
              name="workspace.shell.header.actions"
              layout="horizontal"
              context={{ pathname: location.pathname }}
              className="shrink-0 justify-end px-4 py-1.5 border-b border-border/60"
            />
            {pendingDnsDomain && (
              <div
                role="status"
                data-testid="workspace-dns-pending-banner"
                className="shrink-0 border-b border-amber-500/30 bg-amber-500/10 px-4 py-2 text-xs text-amber-900 dark:text-amber-200 flex items-center justify-between gap-3"
              >
                <div className="flex items-center gap-2 min-w-0">
                  <AlertTriangle className="h-3.5 w-3.5 shrink-0 text-amber-600 dark:text-amber-400" />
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
            <Outlet />
          </main>

          {/* Mobile bottom navigation bar (< md) */}
          <nav
            data-testid="workspace-mobile-bar"
            aria-label={t("workspace.nav.mobile_nav", "Workspace navigation")}
            className="md:hidden relative shrink-0 border-t border-border bg-muted/30 flex items-center justify-around px-1 h-14 select-none z-40"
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
                  data-testid={`workspace-mobile-nav-${item.id}`}
                  aria-label={label}
                  className={() =>
                    [
                      "relative flex min-w-0 flex-1 flex-col items-center justify-center gap-0.5 rounded-md px-1 py-1 text-[10px] leading-tight font-medium transition-colors",
                      isItemActive
                        ? "text-primary font-semibold"
                        : "text-muted-foreground hover:text-foreground",
                    ].join(" ")
                  }
                >
                  <Icon className="h-4 w-4 shrink-0" />
                  <span className="truncate max-w-full">{label}</span>
                  {showMailBadge && (
                    <span
                      data-testid="workspace-mobile-nav-mail-badge"
                      className="absolute right-1.5 top-0.5 inline-flex h-3.5 min-w-[14px] items-center justify-center rounded-full bg-primary px-1 text-[9px] font-semibold leading-none text-primary-foreground tabular-nums"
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
                  <div className="px-3 py-1.5 border-b border-border">
                    <QuickThemeLocaleControls
                      layout="vertical"
                      colorModeLocked={colorModeLocked}
                      onThemeModeChange={applyAndPersistThemeMode}
                      onAction={() => setMobileMenuOpen(false)}
                    />
                  </div>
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
                  {visibleNavItems.slice(5).map((item) => {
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
                  {(pinnedApps.length > 0 ||
                    dedupedSidebarSlots.length > 0) && (
                    <div
                      data-testid="workspace-mobile-apps-section"
                      className="my-1 border-t border-border pt-1"
                    >
                      <div className="px-3 py-1 text-[11px] font-medium text-muted-foreground">
                        {t("workspace.nav.pinned_apps", {
                          defaultValue: "Pinned Apps",
                        })}
                      </div>
                      {pinnedApps.map((app) => {
                        const appLabel = getAppLabel(app, t, i18n);
                        const isSettingsOnly = isSettingsOnlyWorkspaceApp(
                          app,
                          capabilities,
                        );
                        const appTo = isSettingsOnly
                          ? `/workspace/settings?tab=${encodeURIComponent(`plugin:${app.plugin_id}`)}`
                          : `/workspace/apps/${encodeURIComponent(app.plugin_id)}`;
                        return (
                          <Link
                            key={app.plugin_id}
                            to={appTo}
                            role="menuitem"
                            data-testid={`workspace-mobile-pinned-app-${app.plugin_id}`}
                            onClick={() => setMobileMenuOpen(false)}
                            className="flex w-full items-center gap-2 px-3 py-2 text-xs text-foreground hover:bg-muted transition-colors"
                          >
                            <PluginIcon
                              name={getAppIconName(app)}
                              className="h-3.5 w-3.5 shrink-0 text-muted-foreground"
                            />
                            <span className="truncate">{appLabel}</span>
                          </Link>
                        );
                      })}
                      <Region
                        name="workspace.shell.nav"
                        layout="vertical"
                        context={{
                          sidebarMode: "expanded",
                          isExpanded: true,
                          pathname: location.pathname,
                          onNavigate: () => setMobileMenuOpen(false),
                        }}
                      />
                    </div>
                  )}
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
                      onMouseEnter={prefetchConsoleShell}
                      onFocus={prefetchConsoleShell}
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
          commandActions={commandActions}
          isAdmin={isAdmin}
        />
      </TooltipProvider>
    </WorkspaceThemeContext.Provider>
  );
}

export function WorkspaceShell() {
  const ShellTemplate = resolveTemplate(
    "workspace.shell",
    WorkspaceShellDefault,
    ["workspace.shell.nav"],
  );
  return <ShellTemplate />;
}
