import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { useLocation, useNavigate, useSearchParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { AlertTriangle, X } from "lucide-react";
import { useOptionalAuth } from "@/app/auth-context";
import { useI18nLocale } from "@/app/providers";
import { useOptionalThemeMode } from "@/app/theme-provider";
import { getCSRFToken } from "@/lib/api/client";
import { toast } from "@/components/ui/toast";
import {
  getMailboxToken,
  hasMailboxSession,
  mailboxRequest,
} from "@/features/webmail/mailbox-api";
import {
  applyThemeBootstrapTokens,
  type ThemeBootstrapIdentity,
  type ThemeBootstrapOptions,
  type ThemeUserChoice,
} from "@/features/webmail-next/theme-tokens";
import type { UserAppearanceSyncPayload } from "@/features/webmail-next/use-webmail-preferences";
import { loadTextdomain } from "@urmail/i18n";
import {
  completeExtensionBoot,
  createExtensionApiClient,
  exitSafeModeAndReload,
  initRuntimeBridge,
  isWorkspaceRoute,
  leaveWorkspace,
  loadWorkspaceExtensions,
  noteServerSafeMode,
  resolveExtensionBoot,
  unloadAllWorkspaceExtensions,
  type SafeModeReason,
} from "@urmail/sdk";
import {
  HIDDEN_CORE_APPS_STORAGE_KEY,
  persistAppearancePreference,
  readStoredHiddenCoreApps,
  writeStorageValue,
} from "./workspace-storage";
import {
  WorkspaceThemeContext,
  type PluginRuntimeResponse,
  type ThemeBootstrapPreview,
  type ThemeBootstrapResponse,
  type WorkspaceSafeModeState,
  type WorkspaceThemeContextValue,
} from "./workspace-theme-context";

function removeThemeArtifacts(): void {
  if (typeof document === "undefined") return;
  document.getElementById("urmail-theme-tokens")?.remove();
  document.documentElement.removeAttribute("data-urmail-skin");
  document
    .querySelectorAll('link[data-urmail-theme-css="1"]')
    .forEach((el) => el.remove());
}

function pathOf(to: string): string {
  return to.split(/[?#]/)[0] ?? to;
}

function SafeModeBanner({
  reason,
  onDismiss,
}: {
  reason?: SafeModeReason;
  onDismiss: () => void;
}) {
  const { t } = useTranslation();
  const messageKey =
    reason === "server"
      ? "workspace.safe_mode.banner_server"
      : reason === "watchdog"
        ? "workspace.safe_mode.banner_watchdog"
        : "workspace.safe_mode.banner_query";
  return (
    <div
      role="status"
      data-testid="workspace-safe-mode-banner"
      className="fixed inset-x-0 top-0 z-[90] flex items-center justify-between gap-3 border-b border-amber-500/30 bg-amber-500/10 px-4 py-2 text-xs text-amber-900 backdrop-blur dark:text-amber-200"
    >
      <div className="flex min-w-0 items-center gap-2">
        <AlertTriangle className="h-3.5 w-3.5 shrink-0 text-amber-600 dark:text-amber-400" />
        <span className="truncate">{t(messageKey)}</span>
      </div>
      <div className="flex shrink-0 items-center gap-3">
        <button
          type="button"
          data-testid="workspace-safe-mode-exit"
          onClick={() => exitSafeModeAndReload()}
          className="font-medium underline underline-offset-2 hover:opacity-80"
        >
          {t("workspace.safe_mode.exit")}
        </button>
        <button
          type="button"
          data-testid="workspace-safe-mode-dismiss"
          aria-label={t("workspace.safe_mode.dismiss")}
          onClick={onDismiss}
          className="rounded p-0.5 hover:bg-amber-500/20"
        >
          <X className="h-3.5 w-3.5" />
        </button>
      </div>
    </div>
  );
}

/**
 * Completes a plugin OAuth round trip (`?plugin_oauth_id=&code=&state=`).
 *
 * It lives in the permanent runtime (not in the replaceable shell template),
 * so the callback is handled even when a theme swaps `workspace.shell`. The
 * (id, code, state) triple is handled once per mount, then the URL is replaced
 * with the plugin's app page, which drops the one-time parameters.
 */
function PluginOAuthCallbackHandler() {
  const { t } = useTranslation();
  const location = useLocation();
  const navigate = useNavigate();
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
  }, [location.search, navigate, t]);

  return null;
}

/**
 * Permanent workspace runtime host.
 *
 * It owns everything that must keep working even when a theme replaces the
 * `workspace.shell` template (or the template crashes): the theme / plugin
 * bootstrap, extension loading with the boot watchdog and safe mode, textdomain
 * loading, `WorkspaceThemeContext`, and the cleanup that unloads extensions when
 * the workspace unmounts. The shell (default or themed) only renders UI and
 * reads its data from the context.
 */
export function WorkspaceRuntimeProvider({
  children,
}: {
  children: ReactNode;
}) {
  const { locale } = useI18nLocale();
  const auth = useOptionalAuth();
  const themeCtx = useOptionalThemeMode();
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
  const [capabilities, setCapabilities] = useState<
    Record<string, string[]> | undefined
  >(undefined);
  const [hiddenCoreApps, setHiddenCoreApps] = useState<string[]>(() =>
    readStoredHiddenCoreApps(),
  );
  const [bootstrapReloadNonce, setBootstrapReloadNonce] = useState(0);
  const [bootstrapVersion, setBootstrapVersion] = useState(0);
  const [loadedExtensionNamespaces, setLoadedExtensionNamespaces] = useState<
    string[]
  >([]);
  const [bannerDismissed, setBannerDismissed] = useState(false);

  // The watchdog decision is made once per document, before anything loads.
  const [safeMode, setSafeMode] = useState<WorkspaceSafeModeState>(() => {
    const decision = resolveExtensionBoot({ search: location.search });
    return { active: decision.safeMode, reason: decision.reason };
  });
  const safeModeRef = useRef(safeMode.active);
  safeModeRef.current = safeMode.active;

  const userEditedHiddenCoreRef = useRef(false);
  const hiddenCoreAppsRef = useRef(hiddenCoreApps);
  const canPersistRef = useRef(false);
  canPersistRef.current = hasMailboxSession() || Boolean(auth?.isAuthenticated);

  const reloadThemeBootstrap = useCallback(() => {
    setBootstrapReloadNonce((n) => n + 1);
  }, []);

  const patchUserPreferences = useCallback(
    (patch: Partial<UserAppearanceSyncPayload>) => {
      setUserPreferences((prev) => (prev ? { ...prev, ...patch } : patch));
    },
    [],
  );

  const fallbackThemeParam = searchParams.get("fallback_theme");
  const previewThemeParam = searchParams.get("preview_theme");
  const themeBootstrapUrl = useMemo(() => {
    const query = new URLSearchParams();
    // Safe mode: the server forces the built-in theme for `safe_mode=1` by
    // itself (and reports `safe_mode: true`), so no `fallback_theme` is added.
    if (safeMode.active) {
      query.set("safe_mode", "1");
    } else if (fallbackThemeParam === "1") {
      query.set("fallback_theme", "1");
    }
    if (previewThemeParam && !safeMode.active) {
      query.set("preview_theme", previewThemeParam);
    }
    const qs = query.toString();
    return qs
      ? `/api/v1/mailbox/theme/bootstrap?${qs}`
      : "/api/v1/mailbox/theme/bootstrap";
  }, [fallbackThemeParam, previewThemeParam, safeMode.active]);

  // Full teardown when the workspace unmounts: theme artifacts + extensions.
  useEffect(() => {
    return () => {
      removeThemeArtifacts();
      unloadAllWorkspaceExtensions();
    };
  }, []);

  // Safe mode: only the built-in theme tokens may stay applied.
  useEffect(() => {
    if (safeMode.active) {
      removeThemeArtifacts();
    }
  }, [safeMode.active]);

  useEffect(() => {
    if (typeof document === "undefined") return;
    if (safeMode.active) return;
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
  }, [themeStylesheets, safeMode.active]);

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
        const inSafeMode = safeModeRef.current;
        // Safe mode never mounts third-party theme CSS or tokens.
        setThemeStylesheets(inSafeMode ? [] : nextStylesheets);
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
        if (
          !userEditedHiddenCoreRef.current &&
          Array.isArray(data.user_preferences?.hidden_core_apps)
        ) {
          const serverHidden = data.user_preferences.hidden_core_apps.filter(
            (id): id is string =>
              typeof id === "string" && id.trim().length > 0,
          );
          hiddenCoreAppsRef.current = serverHidden;
          setHiddenCoreApps(serverHidden);
          writeStorageValue(
            HIDDEN_CORE_APPS_STORAGE_KEY,
            JSON.stringify(serverHidden),
          );
        }
        if (!inSafeMode) {
          applyThemeBootstrapTokens(theme.tokens ?? {}, nextIdentity);
        }
        setBootstrapVersion((v) => v + 1);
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
  const locationSearch = location.search;

  useEffect(() => {
    if (!inWorkspace) return;
    initRuntimeBridge();

    if (safeMode.active) {
      // Safe mode: no extension manifest, no plugin ESM, no theme ESM.
      unloadAllWorkspaceExtensions();
      setLoadedExtensionNamespaces([]);
      return;
    }

    let cancelled = false;
    // Re-arms the boot marker (the failure count is only advanced on the first
    // evaluation per document).
    resolveExtensionBoot({ search: locationSearch });

    const token = getMailboxToken();
    const headers: Record<string, string> = {};
    if (token) {
      headers.Authorization = `Bearer ${token}`;
    }
    const extensionApi = createExtensionApiClient({
      getAuthToken: () => getMailboxToken(),
      getCSRFToken: () => getCSRFToken(),
    });

    void loadWorkspaceExtensions({
      pathname: location.pathname,
      contextOptions: {
        locale,
        api: extensionApi,
        router: {
          navigate: (to: string) => {
            if (isWorkspaceRoute(pathOf(to))) {
              navigate(to);
            } else {
              leaveWorkspace(to, { navigate });
            }
          },
          getCurrentPath: () => window.location.pathname,
        },
      },
      headers,
    })
      .then((result) => {
        if (cancelled || result.skipped) return;
        if (result.safeMode) {
          // The server asked for recovery mode: nothing was loaded.
          noteServerSafeMode();
          setSafeMode({ active: true, reason: "server" });
          setLoadedExtensionNamespaces([]);
          return;
        }
        setLoadedExtensionNamespaces(result.loaded);
        completeExtensionBoot({
          timedOut: result.failed.some((f) => f.timedOut === true),
        });
      })
      .catch(() => {
        // Extension loader failures are isolated per-extension.
      });

    return () => {
      cancelled = true;
    };
    // `location.pathname` is intentionally read at load time only: the loader
    // re-runs on locale, safe-mode and bootstrap reload, not on every route change.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [inWorkspace, locale, bootstrapReloadNonce, safeMode.active]);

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
    for (const domain of textdomains) {
      void loadTextdomain(domain, locale).catch(() => {
        // Non-fatal: extensions without locale bundles fall back to defaults.
      });
    }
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

  const toggleCoreAppPin = useCallback((appId: string) => {
    if (appId === "home" || appId === "apps") return;
    userEditedHiddenCoreRef.current = true;
    const prev = hiddenCoreAppsRef.current;
    const next = prev.includes(appId)
      ? prev.filter((id) => id !== appId)
      : Array.from(new Set([...prev, appId]));
    hiddenCoreAppsRef.current = next;
    setHiddenCoreApps(next);
    writeStorageValue(HIDDEN_CORE_APPS_STORAGE_KEY, JSON.stringify(next));
    setUserPreferences((p) =>
      p ? { ...p, hidden_core_apps: next } : { hidden_core_apps: next },
    );
    persistAppearancePreference(
      { hidden_core_apps: next },
      canPersistRef.current,
    );
  }, []);

  const contextValue = useMemo<WorkspaceThemeContextValue>(
    () => ({
      themeOptions,
      themeIdentity,
      themeStylesheets,
      themePreview,
      userChoice,
      userPreferences,
      capabilities,
      hiddenCoreApps,
      toggleCoreAppPin,
      reloadThemeBootstrap,
      bootstrapVersion,
      patchUserPreferences,
      loadedExtensionNamespaces,
      safeMode,
    }),
    [
      themeOptions,
      themeIdentity,
      themeStylesheets,
      themePreview,
      userChoice,
      userPreferences,
      capabilities,
      hiddenCoreApps,
      toggleCoreAppPin,
      reloadThemeBootstrap,
      bootstrapVersion,
      patchUserPreferences,
      loadedExtensionNamespaces,
      safeMode,
    ],
  );

  return (
    <WorkspaceThemeContext.Provider value={contextValue}>
      {safeMode.active && !bannerDismissed && (
        <SafeModeBanner
          reason={safeMode.reason}
          onDismiss={() => setBannerDismissed(true)}
        />
      )}
      <PluginOAuthCallbackHandler />
      {children}
    </WorkspaceThemeContext.Provider>
  );
}
