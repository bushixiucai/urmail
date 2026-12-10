import { Globe, Monitor, Moon, Sun } from "lucide-react";
import { useTranslation } from "react-i18next";
import { useI18nLocale } from "@/app/providers";
import { useOptionalThemeMode, type ThemeMode } from "@/app/theme-provider";
import { cn } from "@/lib/utils";

const THEME_CYCLE: readonly ThemeMode[] = ["light", "dark", "system"];

export interface QuickThemeLocaleControlsProps {
  layout?: "horizontal" | "vertical" | "compact";
  colorModeLocked?: boolean;
  onThemeModeChange?: (nextMode: ThemeMode) => void;
  onAction?: () => void;
  className?: string;
}

export function QuickThemeLocaleControls({
  layout = "horizontal",
  colorModeLocked = false,
  onThemeModeChange,
  onAction,
  className,
}: QuickThemeLocaleControlsProps) {
  const { t } = useTranslation();
  const { locale, setLocale } = useI18nLocale();
  const themeCtx = useOptionalThemeMode();

  const currentMode: ThemeMode = themeCtx?.mode ?? "system";
  const resolvedTheme = themeCtx?.resolvedTheme ?? "light";
  const nextMode =
    THEME_CYCLE[(THEME_CYCLE.indexOf(currentMode) + 1) % THEME_CYCLE.length];
  const nextLocale = locale === "en" ? "zh-CN" : "en";

  const ThemeIcon =
    currentMode === "system" ? Monitor : resolvedTheme === "dark" ? Moon : Sun;

  const currentModeLabel = t(`appearance.${currentMode}`);
  const nextModeLabel = t(`appearance.${nextMode}`);
  const themeAriaLabel = t("appearance.quick_theme_switch", {
    current: currentModeLabel,
    next: nextModeLabel,
    defaultValue: `Theme: ${currentModeLabel} (switch to ${nextModeLabel})`,
  });

  const nextLocaleLabel = nextLocale === "en" ? "English" : "简体中文";
  const localeAriaLabel = t("appearance.quick_language_switch", {
    next: nextLocaleLabel,
    defaultValue: `Switch language to ${nextLocaleLabel}`,
  });

  const handleThemeCycle = () => {
    if (colorModeLocked) return;
    if (onThemeModeChange) {
      onThemeModeChange(nextMode);
    } else {
      themeCtx?.setMode(nextMode);
    }
    onAction?.();
  };

  const handleLocaleToggle = () => {
    setLocale(nextLocale);
    onAction?.();
  };

  const baseBtnClass =
    "inline-flex items-center justify-center rounded-md text-xs font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:pointer-events-none disabled:opacity-40";

  if (layout === "compact") {
    return (
      <div
        data-testid="quick-theme-locale-controls"
        className={cn("flex flex-col items-center gap-1", className)}
      >
        {!colorModeLocked && (
          <button
            type="button"
            data-testid="quick-theme-toggle"
            onClick={handleThemeCycle}
            aria-label={themeAriaLabel}
            title={themeAriaLabel}
            className={cn(
              baseBtnClass,
              "h-8 w-9 text-foreground/80 hover:bg-muted hover:text-foreground",
            )}
          >
            <ThemeIcon className="h-4 w-4 shrink-0" />
          </button>
        )}
        <button
          type="button"
          data-testid="quick-locale-toggle"
          onClick={handleLocaleToggle}
          aria-label={localeAriaLabel}
          title={localeAriaLabel}
          className={cn(
            baseBtnClass,
            "h-8 w-9 text-[11px] font-semibold text-muted-foreground hover:bg-muted hover:text-foreground",
          )}
        >
          {locale === "en" ? "EN" : "中"}
        </button>
      </div>
    );
  }

  if (layout === "vertical") {
    return (
      <div
        data-testid="quick-theme-locale-controls"
        className={cn(
          "flex items-center gap-1 rounded-lg border border-border/60 bg-muted/40 p-0.5 w-full",
          className,
        )}
      >
        {!colorModeLocked && (
          <>
            <button
              type="button"
              data-testid="quick-theme-toggle"
              onClick={handleThemeCycle}
              aria-label={themeAriaLabel}
              title={themeAriaLabel}
              className={cn(
                baseBtnClass,
                "flex-1 min-w-0 h-7 justify-start gap-2 rounded-md px-2 text-xs font-medium text-foreground/80 hover:bg-background hover:text-foreground hover:shadow-2xs",
              )}
            >
              <ThemeIcon className="h-3.5 w-3.5 shrink-0" />
              <span className="truncate">{currentModeLabel}</span>
            </button>
            <span
              aria-hidden="true"
              className="h-4 w-px shrink-0 bg-border/70"
            />
          </>
        )}
        <button
          type="button"
          data-testid="quick-locale-toggle"
          onClick={handleLocaleToggle}
          aria-label={localeAriaLabel}
          title={localeAriaLabel}
          className={cn(
            baseBtnClass,
            colorModeLocked
              ? "flex-1 h-7 justify-center gap-1.5 rounded-md px-2 text-xs font-medium text-foreground/80 hover:bg-background hover:text-foreground hover:shadow-2xs whitespace-nowrap"
              : "shrink-0 h-7 gap-1 rounded-md px-2 text-xs font-medium text-foreground/80 hover:bg-background hover:text-foreground hover:shadow-2xs whitespace-nowrap",
          )}
        >
          <Globe className="h-3.5 w-3.5 shrink-0" />
          <span>{locale === "en" ? "EN" : "中文"}</span>
        </button>
      </div>
    );
  }

  return (
    <div
      data-testid="quick-theme-locale-controls"
      className={cn(
        "inline-flex items-center gap-0.5 rounded-lg border border-border/60 bg-muted/40 p-0.5 shrink-0",
        className,
      )}
    >
      {!colorModeLocked && (
        <>
          <button
            type="button"
            data-testid="quick-theme-toggle"
            onClick={handleThemeCycle}
            aria-label={themeAriaLabel}
            title={themeAriaLabel}
            className={cn(
              baseBtnClass,
              "h-7 w-7 rounded-md text-foreground/80 hover:bg-background hover:text-foreground hover:shadow-2xs",
            )}
          >
            <ThemeIcon className="h-3.5 w-3.5 shrink-0" />
          </button>
          <span aria-hidden="true" className="h-4 w-px shrink-0 bg-border/70" />
        </>
      )}
      <button
        type="button"
        data-testid="quick-locale-toggle"
        onClick={handleLocaleToggle}
        aria-label={localeAriaLabel}
        title={localeAriaLabel}
        className={cn(
          baseBtnClass,
          "h-7 gap-1 rounded-md px-2 text-xs font-medium text-muted-foreground hover:bg-background hover:text-foreground hover:shadow-2xs whitespace-nowrap",
        )}
      >
        <Globe className="h-3.5 w-3.5 shrink-0" />
        <span>{locale === "en" ? "EN" : "中文"}</span>
      </button>
    </div>
  );
}
