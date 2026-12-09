import { useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  AlertTriangle,
  CheckCircle2,
  History,
  Palette,
  RotateCcw,
} from "lucide-react";
import { request } from "@/lib/api/client";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { formatH23DateTime } from "@/lib/format-h23";
import { useOptionalAuth } from "@/app/auth-context";
import { DetailDrawer } from "@/components/console";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import { toast } from "@/components/ui/toast";
import { StepUpDialog } from "@/features/openplatform/step-up-dialog";
import { authorizeThemeESM, listThemePackages, rollbackTheme } from "./api";
import type { AppearanceThemeSummary, ThemePackageVersion } from "./types";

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

function getThemeName(
  theme: AppearanceThemeSummary,
  t: (key: string, options?: { defaultValue?: string }) => string,
): string {
  const fallback = theme.manifest?.name?.trim() || theme.id;
  return t(`theme.${theme.id}.name`, { defaultValue: fallback });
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
      bg: "var(--um-ground)",
      sidebar: "var(--um-surface-muted)",
      accent: "var(--brand-primary)",
      ink: "var(--um-ink)",
    },
    {
      bg: "var(--background)",
      sidebar: "var(--secondary)",
      accent: "var(--primary)",
      ink: "var(--foreground)",
    },
    {
      bg: "var(--background)",
      sidebar: "var(--muted)",
      accent: "var(--foreground)",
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
  const auth = useOptionalAuth();
  const isSuperAdmin = auth ? Boolean(auth.isSuperAdmin) : false;

  const [imageError, setImageError] = useState(false);
  const [togglingAutoUpdate, setTogglingAutoUpdate] = useState(false);
  const [esmAuthTarget, setEsmAuthTarget] = useState<boolean | null>(null);
  const [esmAuthSaving, setEsmAuthSaving] = useState(false);
  const [packages, setPackages] = useState<ThemePackageVersion[]>([]);
  const [packagesLoading, setPackagesLoading] = useState(false);
  const [rollbackTargetVersion, setRollbackTargetVersion] = useState<
    string | null
  >(null);
  const [rollingBackVersion, setRollingBackVersion] = useState<string | null>(
    null,
  );

  const loadPackages = useCallback(async (themeId: string) => {
    setPackagesLoading(true);
    try {
      const list = await listThemePackages(themeId);
      setPackages(Array.isArray(list) ? list : []);
    } catch {
      setPackages([]);
    } finally {
      setPackagesLoading(false);
    }
  }, []);

  useEffect(() => {
    setImageError(false);
    setRollbackTargetVersion(null);
    setEsmAuthTarget(null);
    if (open && theme?.id) {
      void loadPackages(theme.id);
    } else {
      setPackages([]);
    }
  }, [theme?.id, open, loadPackages]);

  if (!theme) {
    return null;
  }

  const isBuiltin = Boolean(theme.is_builtin) || theme.id === "builtin-vellum";
  const publisher = theme.publisher;
  const license = theme.manifest?.license;
  const rawDescription = theme.manifest?.description?.trim() ?? "";
  const description = t(`theme.${theme.id}.description`, {
    defaultValue: rawDescription,
  });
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

  const handleRollbackVerified = async (stepUpToken: string) => {
    if (!rollbackTargetVersion) return;
    const targetVersion = rollbackTargetVersion;
    setRollbackTargetVersion(null);
    setRollingBackVersion(targetVersion);
    try {
      await rollbackTheme(theme.id, targetVersion, stepUpToken);
      toast.success(
        t("appearance.detail.rollback_succeeded", {
          defaultValue: "已回滚至版本 v{{version}}",
          version: targetVersion,
        }),
      );
      await loadPackages(theme.id);
      await onAutoUpdateChanged?.();
    } catch (err: unknown) {
      toast.error(errorMessage(err));
    } finally {
      setRollingBackVersion(null);
    }
  };

  const handleESMAuthVerified = async (stepUpToken: string) => {
    if (!theme || esmAuthTarget === null) return;
    const nextAuthorized = esmAuthTarget;
    setEsmAuthTarget(null);
    setEsmAuthSaving(true);
    try {
      await authorizeThemeESM(theme.id, nextAuthorized, stepUpToken);
      toast.success(
        nextAuthorized
          ? t("appearance.detail.esm_auth_granted", {
              defaultValue: "Theme ESM execution authorized",
            })
          : t("appearance.detail.esm_auth_revoked", {
              defaultValue: "Theme ESM execution revoked",
            }),
      );
      await onAutoUpdateChanged?.();
    } catch (err: unknown) {
      toast.error(errorMessage(err));
    } finally {
      setEsmAuthSaving(false);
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
          <span>{getThemeName(theme, t)}</span>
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
                name: getThemeName(theme, t),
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
                className="w-1/3 rounded-md p-2.5 flex flex-col gap-2 border border-border/50"
              >
                <div
                  style={{ backgroundColor: swatch.accent }}
                  className="h-6 rounded text-[10px] text-primary-foreground font-medium flex items-center justify-center"
                >
                  {t("appearance.detail.swatch_compose", {
                    defaultValue: "Compose",
                  })}
                </div>
                <div className="h-2.5 w-3/4 rounded bg-foreground/10" />
                <div className="h-2.5 w-1/2 rounded bg-foreground/10" />
                <div className="h-2.5 w-2/3 rounded bg-foreground/10" />
              </div>
              <div className="flex-1 rounded-md bg-card/90 border border-border/50 p-3 flex flex-col gap-2">
                <div className="flex items-center justify-between">
                  <span className="text-xs font-semibold">
                    {getThemeName(theme, t)}
                  </span>
                  <span
                    style={{ backgroundColor: swatch.accent }}
                    className="h-3 w-3 rounded-full"
                  />
                </div>
                <div className="h-2 w-full rounded bg-foreground/10" />
                <div className="h-2 w-5/6 rounded bg-foreground/10" />
                <div className="h-2 w-2/3 rounded bg-foreground/10" />
              </div>
            </div>
          )}
        </div>

        {/* Status Badges */}
        <div className="flex flex-wrap items-center gap-2">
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

        {/* Version History & Rollback */}
        <div
          className="space-y-2.5"
          data-testid={`theme-detail-versions-${theme.id}`}
        >
          <h4 className="text-xs font-semibold uppercase tracking-wider text-muted-foreground flex items-center gap-1.5">
            <History className="h-3.5 w-3.5" />
            {t("appearance.detail.version_history_title", {
              defaultValue: "版本历史与回滚",
            })}
          </h4>
          {packagesLoading ? (
            <div className="space-y-2">
              <Skeleton className="h-10 w-full" />
              <Skeleton className="h-10 w-full" />
            </div>
          ) : packages.length === 0 ? (
            <p className="text-xs text-muted-foreground">
              {t("appearance.detail.version_history_empty", {
                defaultValue: "暂无可回滚的历史版本记录。",
              })}
            </p>
          ) : (
            <div className="divide-y rounded-lg border">
              {packages.map((pkg) => {
                const isActiveVersion =
                  pkg.version === (theme.active_version || "1.0.0");
                return (
                  <div
                    key={`${pkg.version}-${pkg.digest}`}
                    className="flex items-center justify-between gap-2 px-3 py-2.5 text-xs"
                  >
                    <div className="min-w-0 space-y-0.5">
                      <div className="flex items-center gap-2">
                        <span className="font-mono font-medium">
                          v{pkg.version}
                        </span>
                        {isActiveVersion && (
                          <Badge variant="success" className="text-[10px]">
                            {t("appearance.detail.version_active", {
                              defaultValue: "当前版本",
                            })}
                          </Badge>
                        )}
                      </div>
                      <div className="text-[11px] text-muted-foreground font-mono truncate">
                        {pkg.installed_at
                          ? formatH23DateTime(pkg.installed_at)
                          : ""}
                        {pkg.digest ? ` · ${pkg.digest.slice(0, 12)}` : ""}
                      </div>
                    </div>
                    {!isActiveVersion && canWriteThemes && !isBuiltin && (
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        className="h-7 text-xs shrink-0 gap-1"
                        disabled={rollingBackVersion === pkg.version}
                        onClick={() => setRollbackTargetVersion(pkg.version)}
                        data-testid={`theme-rollback-btn-${pkg.version}`}
                      >
                        <RotateCcw className="h-3 w-3" />
                        {rollingBackVersion === pkg.version
                          ? t("appearance.detail.rolling_back", {
                              defaultValue: "回滚中…",
                            })
                          : t("appearance.detail.rollback_to_version", {
                              defaultValue: "回滚到此版本",
                            })}
                      </Button>
                    )}
                  </div>
                );
              })}
            </div>
          )}
        </div>

        {/* Auto-update & ESM Auth Switches (non-builtin themes only) */}
        {!isBuiltin && (
          <div className="space-y-3">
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

            <div className="flex items-center justify-between rounded-lg border p-3.5">
              <div className="space-y-0.5 pr-4">
                <div className="flex items-center gap-2 text-sm font-medium">
                  <span>
                    {t("appearance.detail.esm_auth_title", {
                      defaultValue: "ESM Runtime Authorization",
                    })}
                  </span>
                  <Badge
                    variant={theme.esm_authorized ? "success" : "secondary"}
                    className="text-[10px]"
                    data-testid={`theme-esm-auth-badge-${theme.id}`}
                  >
                    {theme.esm_authorized
                      ? t("appearance.detail.esm_auth_enabled", {
                          defaultValue: "Authorized",
                        })
                      : t("appearance.detail.esm_auth_disabled", {
                          defaultValue: "Not Authorized",
                        })}
                  </Badge>
                </div>
                <div className="text-xs text-muted-foreground">
                  {t("appearance.detail.esm_auth_desc", {
                    defaultValue:
                      "Allow this theme to execute ESM UI modules. Requires Super Admin Step-Up verification.",
                  })}
                </div>
              </div>
              <Switch
                checked={Boolean(theme.esm_authorized)}
                disabled={!isSuperAdmin || esmAuthSaving}
                onCheckedChange={(next) => setEsmAuthTarget(next)}
                aria-label={t("appearance.detail.esm_auth_aria", {
                  defaultValue: "Toggle ESM authorization for {{id}}",
                  id: theme.id,
                })}
                data-testid={`theme-esm-auth-switch-${theme.id}`}
              />
            </div>
          </div>
        )}
      </div>
      <StepUpDialog
        open={Boolean(rollbackTargetVersion)}
        onOpenChange={(nextOpen) => {
          if (!nextOpen) setRollbackTargetVersion(null);
        }}
        title={t("appearance.detail.rollback_step_up_title", {
          defaultValue: "确认回滚主题版本",
        })}
        description={t("appearance.detail.rollback_step_up_desc", {
          defaultValue:
            "即将将主题 {{name}} 回滚至版本 v{{version}}。请验证您的身份以继续。",
          name: getThemeName(theme, t),
          version: rollbackTargetVersion ?? "",
        })}
        onVerified={(tok) => void handleRollbackVerified(tok)}
      />
      <StepUpDialog
        open={esmAuthTarget !== null}
        onOpenChange={(nextOpen) => {
          if (!nextOpen) setEsmAuthTarget(null);
        }}
        title={t("appearance.detail.esm_auth_step_up_title", {
          defaultValue: "Confirm Theme ESM Authorization",
        })}
        description={t("appearance.detail.esm_auth_step_up_desc", {
          defaultValue:
            "Verify your identity to update ESM runtime authorization for {{name}}.",
          name: getThemeName(theme, t),
        })}
        onVerified={(tok) => void handleESMAuthVerified(tok)}
      />
    </DetailDrawer>
  );
}
