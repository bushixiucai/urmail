import { useCallback, useEffect, useMemo, useState } from "react";
import { useLocation, useParams, useSearchParams } from "react-router-dom";
import { getMailboxToken } from "@/features/webmail/mailbox-session";
import { useWorkspaceTheme } from "@/features/workspace/workspace-shell";
import "./extensions/mail-source";
import { WebmailNextWorkbench } from "./webmail-next-workbench";
import { WebmailErrorBoundary } from "./components/webmail-error-boundary";
import { WebmailSessionExpiredBanner } from "./components/webmail-session-expired-banner";
import type { AppSuiteModule } from "./components/webmail-app-rail";
import type { SettingsTab } from "./components/settings/webmail-settings-drawer";
import type { UserAppearanceSyncPayload } from "./use-webmail-preferences";

import {
  applyThemeBootstrapTokens,
  type ThemeBootstrapIdentity,
  type ThemeBootstrapOptions,
  type ThemeUserChoice,
} from "./theme-tokens";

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

const VALID_SETTINGS_TABS = new Set<SettingsTab>([
  "account",
  "quota",
  "signatures",
  "snippets",
  "rules",
  "vacation",
  "forwarding",
  "privacy",
  "import",
  "ai",
  "appearance",
]);

export function WebmailNextEntry() {
  const params = useParams<{ folderEnc?: string }>();
  const [searchParams] = useSearchParams();
  const location = useLocation();
  const workspaceTheme = useWorkspaceTheme();
  const embeddedInWorkspace = location.pathname.startsWith("/workspace");

  const folder = params.folderEnc || searchParams.get("folder") || "INBOX";

  const moduleParam = searchParams.get("module");
  const initialModule: AppSuiteModule =
    location.pathname.endsWith("/calendar") || moduleParam === "calendar"
      ? "calendar"
      : location.pathname.endsWith("/contacts") || moduleParam === "contacts"
        ? "contacts"
        : "mail";

  const settingsParam = searchParams.get("settings") as SettingsTab | null;
  const initialSettingsTab =
    settingsParam && VALID_SETTINGS_TABS.has(settingsParam)
      ? settingsParam
      : undefined;

  const initialOpenGuides = searchParams.get("guides") === "1";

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

  const reloadThemeBootstrap = useCallback(() => {
    setBootstrapReloadNonce((n) => n + 1);
  }, []);

  // When rendered standalone (outside WorkspaceShell), manage theme bootstrap locally.
  useEffect(() => {
    if (workspaceTheme) return;
    return () => {
      if (typeof document !== "undefined") {
        document.getElementById("urmail-theme-tokens")?.remove();
        document.documentElement.removeAttribute("data-urmail-skin");
      }
    };
  }, [workspaceTheme]);

  useEffect(() => {
    if (
      workspaceTheme ||
      typeof fetch !== "function" ||
      typeof document === "undefined"
    ) {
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
        // Ignore 404 / network / abort errors gracefully so tests & fallback stay intact.
      });

    return () => {
      cancelled = true;
      controller?.abort();
    };
  }, [workspaceTheme, themeBootstrapUrl, bootstrapReloadNonce]);

  return (
    <WebmailErrorBoundary>
      {/* Session-expiry recovery surface: keeps the loaded UI usable and
          routes re-login back to the current position (REVIEW-UX-001). */}
      <WebmailSessionExpiredBanner />
      <WebmailNextWorkbench
        embeddedInWorkspace={embeddedInWorkspace}
        initialFolder={folder}
        initialModule={initialModule}
        initialSettingsTab={initialSettingsTab}
        initialOpenGuides={initialOpenGuides}
        themeOptions={
          workspaceTheme ? workspaceTheme.themeOptions : themeOptions
        }
        themeIdentity={
          workspaceTheme ? workspaceTheme.themeIdentity : themeIdentity
        }
        userChoice={workspaceTheme ? workspaceTheme.userChoice : userChoice}
        userPreferences={
          workspaceTheme ? workspaceTheme.userPreferences : userPreferences
        }
        reloadThemeBootstrap={
          workspaceTheme
            ? workspaceTheme.reloadThemeBootstrap
            : reloadThemeBootstrap
        }
      />
    </WebmailErrorBoundary>
  );
}
