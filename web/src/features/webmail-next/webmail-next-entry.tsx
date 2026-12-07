import { useEffect, useMemo } from "react";
import { useLocation, useParams, useSearchParams } from "react-router-dom";
import { getMailboxToken } from "@/features/webmail/mailbox-api";
import "./extensions/mail-source";
import { WebmailNextWorkbench } from "./webmail-next-workbench";
import { WebmailErrorBoundary } from "./components/webmail-error-boundary";
import { WebmailSessionExpiredBanner } from "./components/webmail-session-expired-banner";
import type { AppSuiteModule } from "./components/webmail-app-rail";
import type { SettingsTab } from "./components/settings/webmail-settings-drawer";

const SAFE_CSS_TOKEN_NAME_RE = /^--[a-zA-Z0-9-]+$/;

interface ThemeBootstrapRecord {
  theme_type?: string;
  tokens?: Record<string, unknown>;
}

interface ThemeBootstrapResponse extends ThemeBootstrapRecord {
  theme?: ThemeBootstrapRecord;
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

  useEffect(() => {
    if (typeof fetch !== "function" || typeof document === "undefined") {
      return;
    }
    let cancelled = false;
    const controller =
      typeof AbortController === "function" ? new AbortController() : null;
    const previousValues = new Map<string, string>();
    const appliedKeys: string[] = [];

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
        if (theme.theme_type !== "skin") return;
        const tokens = theme.tokens;
        if (!tokens || typeof tokens !== "object" || Array.isArray(tokens)) {
          return;
        }
        const rootStyle = document.documentElement.style;
        for (const [key, rawValue] of Object.entries(tokens)) {
          if (!SAFE_CSS_TOKEN_NAME_RE.test(key)) continue;
          if (
            typeof rawValue !== "string" ||
            rawValue.trim().length === 0 ||
            rawValue.length > 512 ||
            /[{}]/.test(rawValue)
          ) {
            continue;
          }
          if (!previousValues.has(key)) {
            previousValues.set(key, rootStyle.getPropertyValue(key));
            appliedKeys.push(key);
          }
          rootStyle.setProperty(key, rawValue.trim());
        }
      })
      .catch(() => {
        // Ignore 404 / network / abort errors gracefully so tests & fallback stay intact.
      });

    return () => {
      cancelled = true;
      controller?.abort();
      if (typeof document !== "undefined") {
        const rootStyle = document.documentElement.style;
        for (const key of appliedKeys) {
          const prev = previousValues.get(key) ?? "";
          if (prev) {
            rootStyle.setProperty(key, prev);
          } else {
            rootStyle.removeProperty(key);
          }
        }
      }
    };
  }, [themeBootstrapUrl]);

  return (
    <WebmailErrorBoundary>
      {/* Session-expiry recovery surface: keeps the loaded UI usable and
          routes re-login back to the current position (REVIEW-UX-001). */}
      <WebmailSessionExpiredBanner />
      <WebmailNextWorkbench
        initialFolder={folder}
        initialModule={initialModule}
        initialSettingsTab={initialSettingsTab}
        initialOpenGuides={initialOpenGuides}
      />
    </WebmailErrorBoundary>
  );
}
