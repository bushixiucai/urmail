import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  AlertTriangle,
  CheckCircle2,
  Palette,
  Play,
  ShieldAlert,
  ShieldCheck,
} from "lucide-react";
import { request } from "@/lib/api/client";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { DetailDrawer } from "@/components/console";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Switch } from "@/components/ui/switch";
import { toast } from "@/components/ui/toast";
import type { AppearanceThemeSummary } from "./types";

interface FailedContract {
  kind: string;
  id: string;
  required: string;
  actual: string;
}

interface ThemeDetailDrawerProps {
  theme: AppearanceThemeSummary | null;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  canWriteThemes?: boolean;
  onAutoUpdateChanged?: () => void | Promise<void>;
  isActivePlatform?: boolean;
  assignedDomains?: string[];
}

function getThemeName(theme: AppearanceThemeSummary): string {
  return theme.manifest?.name?.trim() || theme.id;
}

function getSwatchPalette(themeId: string): {
  bg: string;
  sidebar: string;
  accent: string;
  ink: string;
} {
  let hash = 0;
  for (let i = 0; i < themeId.length; i++) {
    hash = (hash * 31 + themeId.charCodeAt(i)) >>> 0;
  }
  const palettes = [
    {
      bg: "var(--vellum-ground)",
      sidebar: "var(--vellum-surface-muted)",
      accent: "var(--brand-primary)",
      ink: "var(--vellum-ink)",
    },
    {
      bg: "var(--vellum-ground)",
      sidebar: "var(--vellum-surface-muted)",
      accent: "var(--brand-primary)",
      ink: "var(--vellum-ink)",
    },
    {
      bg: "var(--background)",
      sidebar: "var(--muted)",
      accent: "var(--primary)",
      ink: "var(--vellum-ink)",
    },
    {
      bg: "var(--background)",
      sidebar: "var(--muted)",
      accent: "var(--primary)",
      ink: "var(--foreground)",
    },
    {
      bg: "var(--background)",
      sidebar: "var(--muted)",
      accent: "var(--primary)",
      ink: "var(--foreground)",
    },
  ];
  return palettes[hash % palettes.length];
}

export function ThemeDetailDrawer({
  theme,
  open,
  onOpenChange,
  canWriteThemes = true,
  onAutoUpdateChanged,
  isActivePlatform = false,
  assignedDomains = [],
}: ThemeDetailDrawerProps) {
  const { t } = useTranslation();
  const errorMessage = useApiErrorMessage();

  const [imageError, setImageError] = useState(false);
  const [togglingAutoUpdate, setTogglingAutoUpdate] = useState(false);
  const [startingSandbox, setStartingSandbox] = useState(false);

  useEffect(() => {
    setImageError(false);
    setStartingSandbox(false);
  }, [theme?.id, open]);

  if (!theme) {
    return null;
  }

  const isBuiltin = Boolean(theme.is_builtin) || theme.id === "builtin-vellum";
  const isApp = theme.theme_type === "app";
  const publisher = theme.publisher;
  const license = theme.manifest?.license;
  const description = theme.manifest?.description;
  const supportedSlots = theme.manifest?.supported_ui_slots ?? [];
  const supportedCapabilities = theme.manifest?.supported_capabilities ?? [];
  const compat = theme.manifest?.compatibility;
  const incompatibleReasons = theme.incompatible_reason?.reasons ?? [];
  const failedContracts =
    (
      theme.incompatible_reason as
        { failed_contracts?: FailedContract[] } | undefined
    )?.failed_contracts ?? [];
  const swatch = getSwatchPalette(theme.id);

  const handleToggleAutoUpdate = async (next: boolean) => {
    setTogglingAutoUpdate(true);
    try {
      await request(
        `/api/open/v1/themes/${encodeURIComponent(theme.id)}/auto-update`,
        {
          method: "POST",
          body: { auto_update: next },
        },
      );
      toast.success(
        t("appearance.detail.auto_update_saved", {
          defaultValue: "Auto-update preference saved",
        }),
      );
      await onAutoUpdateChanged?.();
    } catch (err: unknown) {
      toast.error(errorMessage(err));
    } finally {
      setTogglingAutoUpdate(false);
    }
  };

  const handleTrySandbox = async () => {
    setStartingSandbox(true);
    try {
      await request(
        `/api/v1/console/themes/${encodeURIComponent(theme.id)}/preview-session`,
        { method: "POST" },
      );
      window.open("/webmail/", "_blank", "noopener");
    } catch (err: unknown) {
      toast.error(errorMessage(err));
    } finally {
      setStartingSandbox(false);
    }
  };

  return (
    <DetailDrawer
      open={open}
      onOpenChange={onOpenChange}
      width="lg"
      title={
        <span className="flex items-center gap-2">
          <Palette className="h-4 w-4 text-primary" />
          <span>{getThemeName(theme)}</span>
          {isBuiltin && (
            <Badge variant="outline" className="text-[10px]">
              {t("appearance.badge.builtin", { defaultValue: "Built-in" })}
            </Badge>
          )}
        </span>
      }
      description={
        <span className="font-mono text-xs">
          {theme.id} · v{theme.active_version || "1.0.0"}
        </span>
      }
      footer={
        <Button
          type="button"
          variant="outline"
          onClick={() => onOpenChange(false)}
        >
          {t("action.close", { defaultValue: "Close" })}
        </Button>
      }
    >
      <div
        className="space-y-6"
        data-testid={`theme-detail-drawer-${theme.id}`}
      >
        {/* Preview Image / CSS Swatch Fallback */}
        <div className="space-y-2">
          {!imageError ? (
            <img
              src={`/api/v1/console/themes/${encodeURIComponent(theme.id)}/preview.png`}
              alt={t("appearance.detail.preview_alt", {
                defaultValue: "{{name}} preview",
                name: getThemeName(theme),
              })}
              onError={() => setImageError(true)}
              data-testid={`theme-detail-preview-img-${theme.id}`}
              className="w-full h-48 object-cover rounded-lg border bg-muted/20"
            />
          ) : (
            <div
              data-testid={`theme-detail-preview-fallback-${theme.id}`}
              style={{ backgroundColor: swatch.bg, color: swatch.ink }}
              className="w-full h-48 rounded-lg border p-4 flex gap-3 overflow-hidden"
            >
              <div
                style={{ backgroundColor: swatch.sidebar }}
                className="w-1/3 rounded-md p-2.5 flex flex-col gap-2 border border-black/5"
              >
                <div
                  style={{ backgroundColor: swatch.accent }}
                  className="h-6 rounded text-[10px] text-white font-medium flex items-center justify-center"
                >
                  {t("appearance.detail.swatch_compose", {
                    defaultValue: "Compose",
                  })}
                </div>
                <div className="h-2.5 w-3/4 rounded bg-black/10" />
                <div className="h-2.5 w-1/2 rounded bg-black/10" />
                <div className="h-2.5 w-2/3 rounded bg-black/10" />
              </div>
              <div className="flex-1 rounded-md bg-white/85 border border-black/5 p-3 flex flex-col gap-2">
                <div className="flex items-center justify-between">
                  <span className="text-xs font-semibold">
                    {getThemeName(theme)}
                  </span>
                  <span
                    style={{ backgroundColor: swatch.accent }}
                    className="h-3 w-3 rounded-full"
                  />
                </div>
                <div className="h-2 w-full rounded bg-black/10" />
                <div className="h-2 w-5/6 rounded bg-black/10" />
                <div className="h-2 w-2/3 rounded bg-black/10" />
              </div>
            </div>
          )}
        </div>

        {/* Status & Risk Badges */}
        <div className="flex flex-wrap items-center gap-2">
          <Badge variant={isApp ? "outline" : "secondary"}>
            {isApp
              ? t("appearance.badge.type_app", { defaultValue: "App SPA" })
              : t("appearance.badge.type_skin", { defaultValue: "CSS Skin" })}
          </Badge>
          <Badge variant={isApp ? "destructive" : "success"}>
            {isApp ? (
              <ShieldAlert className="h-3 w-3" />
            ) : (
              <ShieldCheck className="h-3 w-3" />
            )}
            {isApp
              ? t("appearance.badge.risk_high", { defaultValue: "High Risk" })
              : t("appearance.badge.risk_low", { defaultValue: "Low Risk" })}
          </Badge>
          {isActivePlatform && (
            <Badge variant="default">
              <CheckCircle2 className="h-3 w-3" />
              {t("appearance.badge.active_platform", {
                defaultValue: "Active (Platform)",
              })}
            </Badge>
          )}
          {assignedDomains.map((domainName) => (
            <Badge key={domainName} variant="secondary">
              {domainName}
            </Badge>
          ))}
          {theme.warning_untested && (
            <Badge variant="warning">
              {t("appearance.badge.untested", { defaultValue: "Untested" })}
            </Badge>
          )}
        </div>

        {description && (
          <p className="text-sm text-muted-foreground leading-relaxed">
            {description}
          </p>
        )}

        {/* Metadata Grid */}
        <div className="grid grid-cols-2 gap-3 rounded-lg border bg-muted/20 p-3.5 text-xs">
          <div>
            <div className="text-muted-foreground">
              {t("appearance.detail.theme_id", { defaultValue: "Theme ID" })}
            </div>
            <div className="font-mono font-medium mt-0.5">{theme.id}</div>
          </div>
          <div>
            <div className="text-muted-foreground">
              {t("appearance.detail.version", { defaultValue: "Version" })}
            </div>
            <div className="font-mono font-medium mt-0.5">
              {theme.active_version || "1.0.0"}
            </div>
          </div>
          <div>
            <div className="text-muted-foreground">
              {t("appearance.detail.publisher", { defaultValue: "Publisher" })}
            </div>
            <div className="font-medium mt-0.5">{publisher || "—"}</div>
          </div>
          <div>
            <div className="text-muted-foreground">
              {t("appearance.detail.license", { defaultValue: "License" })}
            </div>
            <div className="font-medium mt-0.5">{license || "—"}</div>
          </div>
        </div>

        {/* Compatibility Report */}
        {(theme.status === "disabled_incompatible" ||
          incompatibleReasons.length > 0 ||
          failedContracts.length > 0 ||
          compat) && (
          <div className="space-y-2">
            <h4 className="text-xs font-semibold uppercase tracking-wider text-muted-foreground">
              {t("appearance.detail.compatibility_title", {
                defaultValue: "Compatibility",
              })}
            </h4>
            {(theme.status === "disabled_incompatible" ||
              incompatibleReasons.length > 0 ||
              failedContracts.length > 0) && (
              <div
                className="rounded-md border border-destructive/40 bg-destructive/10 p-3 text-xs text-destructive space-y-1.5"
                data-testid="theme-detail-incompatible-report"
              >
                <div className="flex items-center gap-1.5 font-semibold">
                  <AlertTriangle className="h-4 w-4 shrink-0" />
                  <span>
                    {t("appearance.detail.incompatible_heading", {
                      defaultValue: "Incompatible with current host version",
                    })}
                  </span>
                </div>
                {incompatibleReasons.map((reason, idx) => (
                  <div key={idx} className="font-mono text-[11px]">
                    {reason}
                  </div>
                ))}
                {failedContracts.map((fc, idx) => (
                  <div
                    key={`${fc.kind}-${fc.id}-${idx}`}
                    className="font-mono text-[11px]"
                  >
                    {fc.kind} · {fc.id}: {fc.required} ({fc.actual})
                  </div>
                ))}
              </div>
            )}
            {compat && (
              <div className="grid grid-cols-2 gap-2 rounded-md border p-3 text-xs">
                {compat.webmail_api && (
                  <div>
                    <span className="text-muted-foreground">webmail_api: </span>
                    <span className="font-mono">{compat.webmail_api}</span>
                  </div>
                )}
                {compat.theme_sdk && (
                  <div>
                    <span className="text-muted-foreground">theme_sdk: </span>
                    <span className="font-mono">{compat.theme_sdk}</span>
                  </div>
                )}
                {compat.urmail_version && (
                  <div>
                    <span className="text-muted-foreground">
                      urmail_version:{" "}
                    </span>
                    <span className="font-mono">{compat.urmail_version}</span>
                  </div>
                )}
                {compat.tested_up_to && (
                  <div>
                    <span className="text-muted-foreground">
                      tested_up_to:{" "}
                    </span>
                    <span className="font-mono">{compat.tested_up_to}</span>
                  </div>
                )}
              </div>
            )}
          </div>
        )}

        {/* Supported UI Slots */}
        <div className="space-y-2">
          <h4 className="text-xs font-semibold uppercase tracking-wider text-muted-foreground">
            {t("appearance.detail.supported_ui_slots", {
              defaultValue: "Supported UI Slots",
            })}
          </h4>
          {supportedSlots.length === 0 ? (
            <p className="text-xs text-muted-foreground">
              {t("appearance.detail.none_declared", {
                defaultValue: "None declared",
              })}
            </p>
          ) : (
            <div className="flex flex-wrap gap-1.5">
              {supportedSlots.map((slot) => (
                <Badge
                  key={slot}
                  variant="secondary"
                  className="font-mono text-[11px]"
                >
                  {slot}
                </Badge>
              ))}
            </div>
          )}
        </div>

        {/* Supported Capabilities */}
        <div className="space-y-2">
          <h4 className="text-xs font-semibold uppercase tracking-wider text-muted-foreground">
            {t("appearance.detail.supported_capabilities", {
              defaultValue: "Supported Capabilities",
            })}
          </h4>
          {supportedCapabilities.length === 0 ? (
            <p className="text-xs text-muted-foreground">
              {t("appearance.detail.none_declared", {
                defaultValue: "None declared",
              })}
            </p>
          ) : (
            <div className="flex flex-wrap gap-1.5">
              {supportedCapabilities.map((cap) => (
                <Badge
                  key={cap}
                  variant="outline"
                  className="font-mono text-[11px]"
                >
                  {cap}
                </Badge>
              ))}
            </div>
          )}
        </div>

        {/* Auto-update Switch (non-builtin themes only) */}
        {!isBuiltin && (
          <div className="flex items-center justify-between rounded-lg border p-3.5">
            <div className="space-y-0.5 pr-4">
              <div className="text-sm font-medium">
                {t("appearance.detail.auto_update", {
                  defaultValue: "Auto-update",
                })}
              </div>
              <div className="text-xs text-muted-foreground">
                {t("appearance.detail.auto_update_desc", {
                  defaultValue:
                    "Automatically apply compatible patch updates from subscribed catalogs",
                })}
              </div>
            </div>
            <Switch
              checked={Boolean(theme.auto_update)}
              disabled={!canWriteThemes || togglingAutoUpdate}
              onCheckedChange={(next) => void handleToggleAutoUpdate(next)}
              aria-label={t("appearance.detail.auto_update_aria", {
                defaultValue: "Toggle auto-update for {{id}}",
                id: theme.id,
              })}
              data-testid={`theme-detail-auto-update-${theme.id}`}
            />
          </div>
        )}

        {/* Sandbox Preview Session for App Themes */}
        {isApp && (
          <div className="rounded-lg border border-amber-500/30 bg-amber-500/5 p-3.5 space-y-2.5">
            <div className="text-xs font-medium">
              {t("appearance.detail.sandbox_title", {
                defaultValue: "Sandbox Preview Session",
              })}
            </div>
            <p className="text-xs text-muted-foreground">
              {t("appearance.detail.sandbox_desc", {
                defaultValue:
                  "Test this App SPA theme in an isolated preview session on Webmail before activating it for users.",
              })}
            </p>
            <Button
              type="button"
              size="sm"
              className="gap-1.5"
              disabled={startingSandbox}
              onClick={() => void handleTrySandbox()}
              data-testid={`theme-detail-sandbox-btn-${theme.id}`}
            >
              <Play className="h-3.5 w-3.5" />
              {startingSandbox
                ? t("appearance.detail.sandbox_starting", {
                    defaultValue: "Starting Sandbox...",
                  })
                : t("appearance.detail.sandbox_button", {
                    defaultValue: "Try in Sandbox Session",
                  })}
            </Button>
          </div>
        )}
      </div>
    </DetailDrawer>
  );
}
