import { useId } from "react";
import { useTranslation } from "react-i18next";
import { useI18nLocale } from "@/app/providers";
import { useThemeMode, type ThemeMode } from "@/app/theme-provider";
import {
  getMailboxToken,
  hasMailboxSession,
} from "@/features/webmail/mailbox-api";
import { getCSRFToken } from "@/lib/api/client";
import { cn } from "@/lib/utils";

async function syncMailboxThemeMode(nextMode: ThemeMode): Promise<void> {
  if (typeof fetch !== "function") return;
  if (!hasMailboxSession()) return;
  const headers: Record<string, string> = {
    Accept: "application/json",
  };
  const token = getMailboxToken();
  if (token) {
    headers.Authorization = `Bearer ${token}`;
  }
  let existing: Record<string, unknown> = {};
  try {
    const res = await fetch("/api/v1/mailbox/preferences/appearance", {
      method: "GET",
      credentials: "include",
      headers,
    });
    if (res.ok) {
      const data = (await res.json()) as Record<string, unknown> | null;
      if (data && typeof data === "object") {
        existing = data;
      }
    }
  } catch {
    // Ignore read failure; fall back to defaults for required fields.
  }

  const putHeaders: Record<string, string> = {
    ...headers,
    "Content-Type": "application/json",
  };
  const csrf = getCSRFToken();
  if (csrf) putHeaders["X-CSRF-Token"] = csrf;

  await fetch("/api/v1/mailbox/preferences/appearance", {
    method: "PUT",
    credentials: "include",
    headers: putHeaders,
    body: JSON.stringify({
      theme_id: typeof existing.theme_id === "string" ? existing.theme_id : "",
      theme_mode: nextMode,
      density:
        typeof existing.density === "string" ? existing.density : "compact",
      split_mode:
        typeof existing.split_mode === "string"
          ? existing.split_mode
          : "vertical",
      mail_paper_light:
        typeof existing.mail_paper_light === "boolean"
          ? existing.mail_paper_light
          : true,
    }),
  }).catch(() => {
    // localStorage already persisted the choice.
  });
}

// Native labelled selects preserve keyboard, touch and screen reader behavior.
export function AppearanceControls({
  className,
  colorModeLocked = false,
  colorModeDefault,
  onModeChange,
  onSaveAppearance,
}: {
  className?: string;
  colorModeLocked?: boolean;
  colorModeDefault?: ThemeMode;
  onModeChange?: (mode: ThemeMode) => void;
  onSaveAppearance?: (mode: ThemeMode) => void;
}) {
  const { t } = useTranslation();
  const { locale, setLocale } = useI18nLocale();
  const { mode, setMode } = useThemeMode();
  const effectiveMode =
    colorModeLocked && colorModeDefault ? colorModeDefault : mode;
  const id = useId();
  const selectClass =
    "h-9 w-full min-w-0 rounded-md border border-input bg-background px-3 text-sm text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring";
  return (
    <div className={cn("grid gap-4", className)}>
      <label
        htmlFor={`${id}-language`}
        className="grid min-w-0 gap-1 text-xs text-muted-foreground"
      >
        {t("appearance.language")}
        <select
          id={`${id}-language`}
          className={selectClass}
          value={locale}
          onChange={(event) => setLocale(event.target.value)}
        >
          <option value="zh-CN" lang="zh-CN">
            简体中文
          </option>
          <option value="en" lang="en">
            English
          </option>
        </select>
      </label>
      <label
        htmlFor={`${id}-theme`}
        className="grid min-w-0 gap-1 text-xs text-muted-foreground"
      >
        {t("appearance.theme")}
        <select
          id={`${id}-theme`}
          className={selectClass}
          value={effectiveMode}
          disabled={colorModeLocked}
          onChange={(event) => {
            if (!colorModeLocked) {
              const nextMode = event.target.value as ThemeMode;
              setMode(nextMode);
              onModeChange?.(nextMode);
              if (onSaveAppearance) {
                onSaveAppearance(nextMode);
              } else if (!onModeChange) {
                void syncMailboxThemeMode(nextMode);
              }
            }
          }}
        >
          <option value="system">{t("appearance.system")}</option>
          <option value="light">{t("appearance.light")}</option>
          <option value="dark">{t("appearance.dark")}</option>
        </select>
      </label>
    </div>
  );
}
