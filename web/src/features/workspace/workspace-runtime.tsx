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
import { useOptionalThemeMode } from "@/app/theme-provider";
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
import {
  HIDDEN_CORE_APPS_STORAGE_KEY,
  persistAppearancePreference,
  readStoredHiddenCoreApps,
  writeStorageValue,
} from "./workspace-storage";
import {
  WorkspaceThemeContext,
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

function exitSafeModeAndReload(): void {
  const url = new URL(window.location.href);
  url.searchParams.delete("safe_mode");
  window.location.replace(url);
}

function SafeModeBanner({
  reason,
  onDismiss,
}: {
  reason?: WorkspaceSafeModeState["reason"];
  onDismiss: () => void;
}) {
  const { t } = useTranslation();
  const messageKey =
    reason === "server"
      ? "workspace.safe_mode.banner_server"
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
 * The permanent runtime handles the callback during shell navigation,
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

/** Loads core workspace preferences, scoped theme assets and application metadata. */
export function WorkspaceRuntimeProvider({
  children,
}: {
  children: ReactNode;
}) {
  const auth = useOptionalAuth();
  const themeCtx = useOptionalThemeMode();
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
  const [hiddenCoreApps, setHiddenCoreApps] = useState<string[]>(() =>
    readStoredHiddenCoreApps(),
  );
  const [bootstrapReloadNonce, setBootstrapReloadNonce] = useState(0);
  const [bootstrapVersion, setBootstrapVersion] = useState(0);
  const [bannerDismissed, setBannerDismissed] = useState(false);
  const [serverSafeMode, setServerSafeMode] = useState(false);
  const querySafeMode = searchParams.get("safe_mode") === "1";
  const safeMode = useMemo<WorkspaceSafeModeState>(
    () => ({
      active: serverSafeMode || querySafeMode,
      reason: querySafeMode ? "query" : serverSafeMode ? "server" : undefined,
    }),
    [serverSafeMode, querySafeMode],
  );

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
    if (querySafeMode) {
      query.set("safe_mode", "1");
    } else if (fallbackThemeParam === "1") {
      query.set("fallback_theme", "1");
    }
    if (previewThemeParam && !querySafeMode) {
      query.set("preview_theme", previewThemeParam);
    }
    const qs = query.toString();
    return qs
      ? `/api/v1/mailbox/theme/bootstrap?${qs}`
      : "/api/v1/mailbox/theme/bootstrap";
  }, [fallbackThemeParam, previewThemeParam, querySafeMode]);

  useEffect(() => removeThemeArtifacts, []);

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
        const inSafeMode = data.safe_mode === true || querySafeMode;
        setServerSafeMode(!querySafeMode && data.safe_mode === true);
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
  }, [themeBootstrapUrl, bootstrapReloadNonce, querySafeMode]);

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
      hiddenCoreApps,
      toggleCoreAppPin,
      reloadThemeBootstrap,
      bootstrapVersion,
      patchUserPreferences,
      safeMode,
    }),
    [
      themeOptions,
      themeIdentity,
      themeStylesheets,
      themePreview,
      userChoice,
      userPreferences,
      hiddenCoreApps,
      toggleCoreAppPin,
      reloadThemeBootstrap,
      bootstrapVersion,
      patchUserPreferences,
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
