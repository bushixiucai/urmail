import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Link } from "react-router-dom";
import { useTranslation } from "react-i18next";
import {
  AlertTriangle,
  ArrowUpCircle,
  CheckCircle2,
  Download,
  ExternalLink,
  Palette,
  RefreshCw,
  ShieldAlert,
  Store,
} from "lucide-react";
import { useOptionalAuth } from "@/app/auth-context";
import { request } from "@/lib/api/client";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { EmptyState } from "@/components/ui/empty-state";
import { Skeleton } from "@/components/ui/skeleton";
import { toast } from "@/components/ui/toast";
import { StepUpDialog } from "@/features/openplatform/step-up-dialog";
import {
  installThemeFromCatalog,
  listAppearanceThemes,
  listCatalogThemes,
  upgradeThemeFromCatalog,
} from "./api";
import type { AppearanceThemeSummary, CatalogEntryRecord } from "./types";

interface ThemesCatalogTabProps {
  onInstalled?: () => void;
}

interface CatalogSourceItem {
  id: number | string;
  enabled?: boolean;
}

function extractEntries(
  res:
    | CatalogEntryRecord[]
    | { entries?: CatalogEntryRecord[]; items?: CatalogEntryRecord[] }
    | null
    | undefined,
): CatalogEntryRecord[] {
  if (Array.isArray(res)) return res;
  if (Array.isArray(res?.entries)) return res.entries;
  if (Array.isArray(res?.items)) return res.items;
  return [];
}

function getCatalogVersion(entry: CatalogEntryRecord): string {
  return (
    entry.latest_version ??
    entry.version ??
    entry.release?.version ??
    entry.releases?.[0]?.version ??
    "-"
  );
}

export function ThemesCatalogTab({ onInstalled }: ThemesCatalogTabProps) {
  const { t } = useTranslation();
  const errorMessage = useApiErrorMessage();
  const errorMessageRef = useRef(errorMessage);
  errorMessageRef.current = errorMessage;

  const auth = useOptionalAuth();
  const canWriteThemes = auth
    ? auth.hasPermission("appearance:write") ||
      auth.hasPermission("plugins:write")
    : true;

  const [entries, setEntries] = useState<CatalogEntryRecord[]>([]);
  const [installedThemes, setInstalledThemes] = useState<
    AppearanceThemeSummary[]
  >([]);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [syncing, setSyncing] = useState(false);
  const [installingId, setInstallingId] = useState<string | null>(null);
  const [stepUpAction, setStepUpAction] = useState<{
    entry: CatalogEntryRecord;
    isUpgrade: boolean;
  } | null>(null);

  const loadCatalog = useCallback(async () => {
    setLoading(true);
    setLoadError(null);
    try {
      const [catalogRes, installedRes] = await Promise.all([
        listCatalogThemes(),
        listAppearanceThemes().catch(() => ({ themes: [], assignments: [] })),
      ]);
      setEntries(extractEntries(catalogRes));
      setInstalledThemes(
        Array.isArray(installedRes?.themes) ? installedRes.themes : [],
      );
    } catch (err: unknown) {
      setLoadError(errorMessageRef.current(err));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadCatalog();
  }, [loadCatalog]);

  const installedById = useMemo(() => {
    const map = new Map<string, AppearanceThemeSummary>();
    for (const item of installedThemes) {
      map.set(item.id, item);
    }
    return map;
  }, [installedThemes]);

  const handleSyncCatalog = async () => {
    setSyncing(true);
    try {
      const sourcesRes = await request<
        | CatalogSourceItem[]
        | { items?: CatalogSourceItem[]; sources?: CatalogSourceItem[] }
      >("/api/open/v1/plugins/catalog-sources", { cache: "no-store" }).catch(
        () => [],
      );
      const sourcesList = Array.isArray(sourcesRes)
        ? sourcesRes
        : Array.isArray(sourcesRes?.sources)
          ? sourcesRes.sources
          : Array.isArray(sourcesRes?.items)
            ? sourcesRes.items
            : [];
      const enabledSources = sourcesList.filter((s) => s.enabled !== false);
      await Promise.all(
        enabledSources.map((src) =>
          request(
            `/api/open/v1/plugins/catalog-sources/${encodeURIComponent(String(src.id))}/sync`,
            { method: "POST", body: {} },
          ),
        ),
      );
      toast.success(
        t("appearance.catalog.sync_succeeded", {
          defaultValue: "主题目录已同步",
        }),
      );
      await loadCatalog();
    } catch (err: unknown) {
      toast.error(errorMessage(err));
    } finally {
      setSyncing(false);
    }
  };

  const handleInstallOrUpgradeClick = (entry: CatalogEntryRecord) => {
    const targetVersion = getCatalogVersion(entry);
    const isUpgrade =
      Boolean(entry.upgrade_available) ||
      Boolean(
        installedById.get(entry.id) &&
        targetVersion !== "-" &&
        installedById.get(entry.id)?.active_version !== targetVersion,
      );
    setStepUpAction({ entry, isUpgrade });
  };

  const executeInstallOrUpgrade = async (
    entry: CatalogEntryRecord,
    isUpgrade: boolean,
    stepUpToken: string,
  ) => {
    const targetVersion = getCatalogVersion(entry);
    setInstallingId(entry.id);
    try {
      const payload = {
        id: entry.id,
        ...(targetVersion !== "-" ? { version: targetVersion } : {}),
        ...(entry.source_id !== undefined
          ? { source_id: entry.source_id }
          : {}),
      };
      if (isUpgrade) {
        await upgradeThemeFromCatalog(payload, stepUpToken);
      } else {
        await installThemeFromCatalog(payload, stepUpToken);
      }
      toast.success(
        isUpgrade
          ? t("appearance.catalog.upgrade_succeeded", {
              defaultValue: "主题 {{name}} 已升级",
              name: entry.name || entry.id,
            })
          : t("appearance.catalog.install_succeeded", {
              defaultValue: "主题 {{name}} 已安装",
              name: entry.name || entry.id,
            }),
      );
      await loadCatalog();
      onInstalled?.();
    } catch (err: unknown) {
      toast.error(errorMessage(err));
    } finally {
      setInstallingId(null);
    }
  };

  return (
    <div className="space-y-4">
      <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
        <div>
          <h2 className="text-base font-semibold">
            {t("appearance.catalog.heading", {
              defaultValue: "官方与订阅主题目录",
            })}
          </h2>
          <p className="text-xs text-muted-foreground">
            {t("appearance.catalog.subheading", {
              defaultValue:
                "浏览已签名目录中的主题包，查看版本兼容性并一键安装或升级。",
            })}
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={() => void handleSyncCatalog()}
            disabled={syncing || loading}
          >
            <RefreshCw
              className={`h-4 w-4 mr-1.5 ${syncing ? "animate-spin" : ""}`}
            />
            {t("appearance.catalog.sync", { defaultValue: "同步目录" })}
          </Button>
          <Button variant="ghost" size="sm" asChild>
            <Link to="/console/plugins/sources">
              <ExternalLink className="h-3.5 w-3.5 mr-1.5" />
              {t("appearance.catalog.manage_sources", {
                defaultValue: "管理目录源",
              })}
            </Link>
          </Button>
        </div>
      </div>

      {loading ? (
        <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
          <Skeleton className="h-48 w-full" />
          <Skeleton className="h-48 w-full" />
          <Skeleton className="h-48 w-full" />
        </div>
      ) : loadError ? (
        <div className="rounded-md border border-destructive/30 bg-destructive/10 p-4 text-sm text-destructive flex items-center justify-between gap-2">
          <span>{loadError}</span>
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={() => void loadCatalog()}
          >
            {t("action.retry", { defaultValue: "重试" })}
          </Button>
        </div>
      ) : entries.length === 0 ? (
        <EmptyState
          icon={<Store className="h-6 w-6" />}
          title={t("appearance.catalog.empty_title", {
            defaultValue: "暂无可用目录主题",
          })}
          description={t("appearance.catalog.empty_desc", {
            defaultValue:
              "请点击「同步目录」拉取最新主题索引，或检查目录源配置。",
          })}
        />
      ) : (
        <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
          {entries.map((entry) => {
            const installed = installedById.get(entry.id);
            const catalogVersion = getCatalogVersion(entry);
            const installedVersion =
              installed?.active_version ?? entry.installed_version;
            const isInstalled = Boolean(installed || entry.installed);
            const hasUpgrade =
              Boolean(entry.upgrade_available) ||
              (isInstalled &&
                Boolean(installedVersion) &&
                catalogVersion !== "-" &&
                installedVersion !== catalogVersion);
            const isCompatible = entry.compatible !== false;
            const isBusy = installingId === entry.id;

            return (
              <Card
                key={`${entry.source_id ?? "default"}-${entry.id}`}
                className="flex flex-col"
              >
                <CardHeader className="space-y-1.5 pb-3">
                  <div className="flex items-start justify-between gap-2">
                    <div className="min-w-0">
                      <CardTitle className="text-sm font-semibold truncate flex items-center gap-1.5">
                        <Palette className="h-4 w-4 text-primary shrink-0" />
                        <span className="truncate">
                          {entry.name || entry.id}
                        </span>
                      </CardTitle>
                      <CardDescription className="text-xs font-mono truncate">
                        {entry.id}
                      </CardDescription>
                    </div>
                    {catalogVersion !== "-" && (
                      <Badge
                        variant="outline"
                        className="font-mono text-[11px] shrink-0"
                      >
                        v{catalogVersion}
                      </Badge>
                    )}
                  </div>
                  <div className="flex flex-wrap items-center gap-1.5 pt-1">
                    {entry.theme_type && (
                      <Badge variant="secondary" className="text-[11px]">
                        {entry.theme_type === "app" ? "App SPA" : "Skin"}
                      </Badge>
                    )}
                    {isCompatible ? (
                      entry.warning_untested ? (
                        <Badge variant="warning" className="text-[11px] gap-1">
                          <AlertTriangle className="h-3 w-3" />
                          {t("appearance.catalog.compat_untested", {
                            defaultValue: "未完整验证",
                          })}
                        </Badge>
                      ) : (
                        <Badge variant="success" className="text-[11px] gap-1">
                          <CheckCircle2 className="h-3 w-3" />
                          {t("appearance.catalog.compat_ok", {
                            defaultValue: "兼容",
                          })}
                        </Badge>
                      )
                    ) : (
                      <Badge
                        variant="destructive"
                        className="text-[11px] gap-1"
                      >
                        <ShieldAlert className="h-3 w-3" />
                        {t("appearance.catalog.compat_incompatible", {
                          defaultValue: "不兼容",
                        })}
                      </Badge>
                    )}
                    {isInstalled && (
                      <Badge variant="outline" className="text-[11px]">
                        {t("appearance.catalog.installed_badge", {
                          defaultValue: "已安装",
                        })}
                        {installedVersion ? ` v${installedVersion}` : ""}
                      </Badge>
                    )}
                  </div>
                </CardHeader>
                <CardContent className="flex-1 space-y-2 text-xs text-muted-foreground pb-3">
                  {entry.description && (
                    <p className="line-clamp-2">{entry.description}</p>
                  )}
                  <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-[11px]">
                    {entry.publisher && (
                      <span>
                        {t("appearance.catalog.publisher", {
                          defaultValue: "发布者",
                        })}
                        :{" "}
                        <span className="font-medium text-foreground">
                          {entry.publisher}
                        </span>
                      </span>
                    )}
                    {entry.source_name && (
                      <span>
                        {t("appearance.catalog.source", {
                          defaultValue: "来源",
                        })}
                        : {entry.source_name}
                      </span>
                    )}
                  </div>
                  {!isCompatible && entry.compatibility_reason && (
                    <p className="text-[11px] text-destructive">
                      {entry.compatibility_reason}
                    </p>
                  )}
                </CardContent>
                <CardFooter className="pt-0">
                  {canWriteThemes &&
                    (hasUpgrade ? (
                      <Button
                        type="button"
                        size="sm"
                        className="w-full"
                        disabled={!isCompatible || isBusy}
                        onClick={() => handleInstallOrUpgradeClick(entry)}
                      >
                        <ArrowUpCircle className="h-4 w-4 mr-1.5" />
                        {isBusy
                          ? t("appearance.catalog.upgrading", {
                              defaultValue: "升级中…",
                            })
                          : t("appearance.catalog.upgrade", {
                              defaultValue: "升级",
                            })}
                      </Button>
                    ) : isInstalled ? (
                      <Button
                        type="button"
                        variant="outline"
                        size="sm"
                        className="w-full"
                        disabled
                      >
                        <CheckCircle2 className="h-4 w-4 mr-1.5" />
                        {t("appearance.catalog.already_installed", {
                          defaultValue: "已安装最新版",
                        })}
                      </Button>
                    ) : (
                      <Button
                        type="button"
                        size="sm"
                        className="w-full"
                        disabled={!isCompatible || isBusy}
                        onClick={() => handleInstallOrUpgradeClick(entry)}
                      >
                        <Download className="h-4 w-4 mr-1.5" />
                        {isBusy
                          ? t("appearance.catalog.installing", {
                              defaultValue: "安装中…",
                            })
                          : t("appearance.catalog.install", {
                              defaultValue: "安装主题",
                            })}
                      </Button>
                    ))}
                </CardFooter>
              </Card>
            );
          })}
        </div>
      )}

      <StepUpDialog
        open={Boolean(stepUpAction)}
        onOpenChange={(open) => {
          if (!open) setStepUpAction(null);
        }}
        onVerified={(stepUpToken) => {
          const action = stepUpAction;
          setStepUpAction(null);
          if (action) {
            void executeInstallOrUpgrade(
              action.entry,
              action.isUpgrade,
              stepUpToken,
            );
          }
        }}
      />
    </div>
  );
}
