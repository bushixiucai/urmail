import { useEffect, useMemo } from "react";
import { useLocation, useNavigate, useSearchParams } from "react-router-dom";
import { getMailboxToken } from "@/features/webmail/mailbox-session";
import { useWorkspaceTheme } from "@/features/workspace/workspace-shell";
import { WebmailCalendarWorkspace } from "./components/calendar/webmail-calendar-workspace";
import { WebmailErrorBoundary } from "./components/webmail-error-boundary";
import { WebmailSessionExpiredBanner } from "./components/webmail-session-expired-banner";
import {
  applyThemeBootstrapTokens,
  type ThemeBootstrapIdentity,
  type ThemeBootstrapOptions,
} from "./theme-tokens";

interface ThemeBootstrapRecord {
  theme_type?: string;
  tokens?: unknown;
  options?: ThemeBootstrapOptions;
  identity?: ThemeBootstrapIdentity;
}

interface ThemeBootstrapResponse extends ThemeBootstrapRecord {
  theme?: ThemeBootstrapRecord;
}

export function CalendarEntry() {
  const navigate = useNavigate();
  const location = useLocation();
  const [searchParams] = useSearchParams();
  const workspaceTheme = useWorkspaceTheme();
  const embeddedInWorkspace = location.pathname.startsWith("/workspace");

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
        const nextIdentity = data.identity ?? theme.identity;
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
  }, [workspaceTheme, themeBootstrapUrl]);

  return (
    <WebmailErrorBoundary>
      <WebmailSessionExpiredBanner />
      <WebmailCalendarWorkspace
        onBackToMail={() => navigate("/workspace/mail")}
        hideBackToMail={embeddedInWorkspace}
      />
    </WebmailErrorBoundary>
  );
}
