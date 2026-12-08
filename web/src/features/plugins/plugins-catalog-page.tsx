import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Link } from "react-router-dom";
import { useTranslation } from "react-i18next";
import {
  CheckCircle2,
  Download,
  RefreshCw,
  Settings2,
  ShieldCheck,
  Store,
} from "lucide-react";
import { useOptionalAuth } from "@/app/auth-context";
import {
  DetailDrawer,
  FilterBar,
  InlineAlert,
  PageHeader,
} from "@/components/console";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { EmptyState } from "@/components/ui/empty-state";
import { Skeleton } from "@/components/ui/skeleton";
import { toast } from "@/components/ui/toast";
import { StepUpDialog } from "@/features/openplatform/step-up-dialog";
import { cn } from "@/lib/utils";
import { compareSemver } from "@/lib/semver";
import { formatH23DateTime } from "@/lib/format-h23";
import {
  installFromCatalog,
  listCatalogEntriesWithMeta,
  listPlugins,
  syncAllCatalogSources,
} from "./api";
import {
  getCatalogPluginVersion,
  getPluginId,
  getPluginVersion,
  type CatalogPluginEntry,
  type ExtendedPluginRecord,
} from "./types";

export function PluginsCatalogPage() {
  const { t } = useTranslation();
  const errorMessage = useApiErrorMessage();
  const errorMessageRef = useRef(errorMessage);
  errorMessageRef.current = errorMessage;

  const auth = useOptionalAuth();
  const canWritePlugins = auth ? auth.hasPermission("plugins:write") : true;

  const [entries, setEntries] = useState<CatalogPluginEntry[]>([]);
  const [lastSyncedAt, setLastSyncedAt] = useState<string | undefined>(
    undefined,
  );
  const [installedPlugins, setInstalledPlugins] = useState<
    ExtendedPluginRecord[]
  >([]);
  const [loading, setLoading] = useState(true);
  const [syncing, setSyncing] = useState(false);
  const [loadError, setLoadError] = useState<string | null>(null);

  const [search, setSearch] = useState("");
  const [capabilityFilter, setCapabilityFilter] = useState<string>("all");
  const [previewEntry, setPreviewEntry] = useState<CatalogPluginEntry | null>(
    null,
  );
  const [pendingInstall, setPendingInstall] =
    useState<CatalogPluginEntry | null>(null);
  const [installingId, setInstallingId] = useState<string | null>(null);

  const loadAll = useCallback(async () => {
    setLoading(true);
    setLoadError(null);
    try {
      const [catRes, pluginRes] = await Promise.all([
        listCatalogEntriesWithMeta("plugin"),
        listPlugins().catch(() => ({
          plugins: [] as ExtendedPluginRecord[],
          devMode: false,
        })),
      ]);
      setEntries(catRes.entries);
      setLastSyncedAt(catRes.last_synced_at);
      setInstalledPlugins(pluginRes.plugins);
    } catch (err: unknown) {
      setLoadError(errorMessageRef.current(err));
    } finally {
      setLoading(false);
    }
  }, []);

  const handleSyncCatalog = async () => {
    setSyncing(true);
    try {
      const res = await syncAllCatalogSources();
      if (res.last_synced_at) {
        setLastSyncedAt(res.last_synced_at);
      }
      toast.success(
        t("page.plugins.sync_catalog_succeeded", {
          defaultValue: "目录已同步（成功 {{synced}}，失败 {{failed}}）",
          synced: res.synced,
          failed: res.failed,
        }),
      );
      await loadAll();
    } catch (err: unknown) {
      toast.error(errorMessage(err));
    } finally {
      setSyncing(false);
    }
  };

  useEffect(() => {
    void loadAll();
  }, [loadAll]);

  const installedById = useMemo(() => {
    const map = new Map<string, ExtendedPluginRecord>();
    for (const p of installedPlugins) {
      map.set(getPluginId(p), p);
    }
    return map;
  }, [installedPlugins]);

  const availableCapabilities = useMemo(() => {
    const caps = new Set<string>();
    for (const e of entries) {
      for (const c of e.provides_capabilities ?? []) {
        if (c) caps.add(c);
      }
      if (e.kind && e.kind !== "plugin") {
        caps.add(e.kind);
      }
    }
    return Array.from(caps).sort();
  }, [entries]);

  const filteredEntries = useMemo(() => {
    const q = search.trim().toLowerCase();
    return entries.filter((entry) => {
      if (q) {
        const hay = [
          entry.id,
          entry.name,
          entry.publisher ?? "",
          entry.description ?? "",
          entry.source_name ?? "",
        ]
          .join(" ")
          .toLowerCase();
        if (!hay.includes(q)) return false;
      }
      if (capabilityFilter !== "all") {
        const caps = entry.provides_capabilities ?? [];
        if (!caps.includes(capabilityFilter) && entry.kind !== capabilityFilter) {
          return false;
        }
      }
      return true;
    });
  }, [entries, search, capabilityFilter]);

  const getEntryStatus = (entry: CatalogPluginEntry) => {
    const installed = installedById.get(entry.id);
    const targetVersion = getCatalogPluginVersion(entry);
    const installedVer = installed
      ? getPluginVersion(installed)
      : entry.installed_version;
    const isInstalled = Boolean(installed || entry.installed);
    const isUpgrade =
      Boolean(entry.upgrade_available) ||
      Boolean(
        isInstalled &&
          targetVersion !== "-" &&
          installedVer &&
          compareSemver(targetVersion, installedVer) > 0,
      );
    const isNewerInstalled = Boolean(
      isInstalled &&
        !isUpgrade &&
        installedVer &&
        targetVersion !== "-" &&
        compareSemver(installedVer, targetVersion) > 0,
    );
    return {
      installed,
      isInstalled,
      isUpgrade,
      isNewerInstalled,
      targetVersion,
      installedVer,
    };
  };

  const handleConfirmInstall = async (stepUpToken: string) => {
    if (!pendingInstall) return;
    const entry = pendingInstall;
    setPendingInstall(null);

    const { isUpgrade, targetVersion } = getEntryStatus(entry);
    setInstallingId(entry.id);
    try {
      await installFromCatalog({
        id: entry.id,
        ...(targetVersion !== "-" ? { version: targetVersion } : {}),
        ...(entry.source_id !== undefined ? { source_id: entry.source_id } : {}),
        stepUpToken,
      });
      toast.success(
        isUpgrade
          ? t("page.open_platform.plugins.upgrade_succeeded")
          : t("page.open_platform.plugins.catalog_install_succeeded", {
              defaultValue: "Plugin {{name}} installed",
              name: entry.name || entry.id,
            }),
      );
      setPreviewEntry(null);
      await loadAll();
    } catch (err: unknown) {
      toast.error(errorMessage(err));
    } finally {
      setInstallingId(null);
    }
  };

  return (
    <div className="space-y-6">
      <PageHeader
        title={t("page.plugins.catalog_title", {
          defaultValue: "Plugin Catalog",
        })}
        description={t("page.plugins.catalog_desc", {
          defaultValue:
            "Discover and install signed plugins from trusted catalog sources.",
        })}
        actions={
          <div className="flex flex-wrap items-center gap-2">
            {lastSyncedAt && (
              <span className="text-xs text-muted-foreground">
                {t("page.plugins.last_synced_at", {
                  defaultValue: "上次同步：{{time}}",
                  time: formatH23DateTime(lastSyncedAt),
                })}
              </span>
            )}
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={syncing || loading}
              onClick={() => void handleSyncCatalog()}
            >
              <RefreshCw
                className={cn("h-4 w-4 mr-1.5", syncing && "animate-spin")}
              />
              {t("page.plugins.sync_catalog", {
                defaultValue: "同步目录",
              })}
            </Button>
            <Button variant="outline" size="sm" asChild>
              <Link to="/console/plugins/sources">
                <Settings2 className="h-4 w-4 mr-1.5" />
                {t("page.plugins.manage_sources", {
                  defaultValue: "Manage Sources",
                })}
              </Link>
            </Button>
          </div>
        }
      />

      {loadError && (
        <InlineAlert
          variant="destructive"
          title={t("common.load_failed", { defaultValue: "Failed to load" })}
          message={loadError}
          action={
            <Button size="sm" variant="outline" onClick={() => void loadAll()}>
              <RefreshCw className="h-3.5 w-3.5 mr-1" />
              {t("action.retry", { defaultValue: "Retry" })}
            </Button>
          }
        />
      )}

      <FilterBar
        search={search}
        onSearchChange={setSearch}
        searchPlaceholder={t("page.plugins.catalog_search_placeholder", {
          defaultValue: "Search catalog plugins…",
        })}
        filters={
          availableCapabilities.length > 0 ? (
            <div className="flex flex-wrap items-center gap-1.5">
              <button
                type="button"
                onClick={() => setCapabilityFilter("all")}
                className={cn(
                  "rounded-full border px-2.5 py-1 text-xs font-medium transition-colors cursor-pointer",
                  capabilityFilter === "all"
                    ? "border-primary bg-primary text-primary-foreground"
                    : "border-border bg-background text-muted-foreground hover:text-foreground",
                )}
              >
                {t("page.plugins.filter_all", { defaultValue: "All" })}
              </button>
              {availableCapabilities.map((cap) => (
                <button
                  key={cap}
                  type="button"
                  onClick={() => setCapabilityFilter(cap)}
                  className={cn(
                    "rounded-full border px-2.5 py-1 text-xs font-medium transition-colors cursor-pointer",
                    capabilityFilter === cap
                      ? "border-primary bg-primary text-primary-foreground"
                      : "border-border bg-background text-muted-foreground hover:text-foreground",
                  )}
                >
                  {cap}
                </button>
              ))}
            </div>
          ) : undefined
        }
        onRefresh={() => void loadAll()}
        refreshing={loading}
        hasActiveFilters={Boolean(search) || capabilityFilter !== "all"}
        onReset={() => {
          setSearch("");
          setCapabilityFilter("all");
        }}
      />

      {loading && entries.length === 0 ? (
        <div className="grid gap-4 md:grid-cols-2 lg:grid-cols-3">
          <Skeleton className="h-44 w-full" />
          <Skeleton className="h-44 w-full" />
          <Skeleton className="h-44 w-full" />
        </div>
      ) : filteredEntries.length === 0 ? (
        <EmptyState
          icon={<Store className="h-5 w-5" />}
          title={t("page.plugins.catalog_empty_title", {
            defaultValue: "No catalog plugins found",
          })}
          description={t("page.plugins.catalog_empty_desc", {
            defaultValue:
              "Try adjusting your search or sync a catalog source.",
          })}
          action={
            <Button variant="outline" size="sm" asChild>
              <Link to="/console/plugins/sources">
                {t("page.plugins.manage_sources", {
                  defaultValue: "Manage Sources",
                })}
              </Link>
            </Button>
          }
        />
      ) : (
        <div className="grid gap-4 md:grid-cols-2 lg:grid-cols-3">
          {filteredEntries.map((entry) => {
            const {
              isInstalled,
              isUpgrade,
              isNewerInstalled,
              targetVersion,
              installedVer,
            } = getEntryStatus(entry);
            const displayName = t(`plugin.${entry.id}.name`, {
              defaultValue: entry.name || entry.id,
            });
            const isInstalling = installingId === entry.id;

            return (
              <div
                key={`${entry.source_id ?? "default"}:${entry.id}`}
                className="flex flex-col justify-between rounded-lg border border-border bg-card p-4 space-y-3"
              >
                <div className="space-y-2">
                  <div className="flex items-start justify-between gap-2">
                    <div className="min-w-0">
                      <button
                        type="button"
                        onClick={() => setPreviewEntry(entry)}
                        className="text-left text-sm font-semibold text-foreground hover:underline cursor-pointer truncate block max-w-full"
                      >
                        {displayName}
                      </button>
                      <div className="flex flex-wrap items-center gap-1.5 text-xs text-muted-foreground mt-0.5">
                        <span className="font-mono">v{targetVersion}</span>
                        {entry.publisher && <span>· {entry.publisher}</span>}
                        {entry.source_name && (
                          <span>· {entry.source_name}</span>
                        )}
                      </div>
                    </div>
                    {isInstalled && !isUpgrade ? (
                      <Badge variant="success" className="shrink-0">
                        <CheckCircle2 className="h-3 w-3" />
                        {t("page.plugins.installed_badge", {
                          defaultValue: "Installed",
                        })}
                      </Badge>
                    ) : entry.compatible === false ? (
                      <Badge variant="destructive" className="shrink-0">
                        {t("page.plugins.incompatible_badge", {
                          defaultValue: "Incompatible",
                        })}
                      </Badge>
                    ) : null}
                  </div>

                  {entry.description && (
                    <p className="text-xs text-muted-foreground line-clamp-3">
                      {t(`plugin.${entry.id}.description`, {
                        defaultValue: entry.description,
                      })}
                    </p>
                  )}

                  {isUpgrade && installedVer && (
                    <p className="text-xs text-primary font-medium">
                      {t("page.plugins.upgrade_from_to", {
                        defaultValue: "Upgrade {{from}} → {{to}}",
                        from: installedVer,
                        to: targetVersion,
                      })}
                    </p>
                  )}
                </div>

                <div className="flex items-center justify-between gap-2 pt-2 border-t border-border">
                  <Button
                    type="button"
                    size="sm"
                    variant="ghost"
                    onClick={() => setPreviewEntry(entry)}
                  >
                    {t("page.plugins.view_details", {
                      defaultValue: "Details",
                    })}
                  </Button>
                  {canWritePlugins &&
                    (isNewerInstalled && installedVer ? (
                      <Badge variant="secondary" className="shrink-0">
                        {t("page.plugins.newer_version_installed", {
                          defaultValue: "Newer version installed (v{{version}})",
                          version: installedVer.replace(/^v/i, ""),
                        })}
                      </Badge>
                    ) : (
                      <Button
                        type="button"
                        size="sm"
                        variant={
                          isInstalled && !isUpgrade ? "outline" : "default"
                        }
                        disabled={
                          isInstalling ||
                          entry.compatible === false ||
                          (isInstalled && !isUpgrade)
                        }
                        onClick={() => setPendingInstall(entry)}
                      >
                        <Download className="h-3.5 w-3.5 mr-1.5" />
                        {isInstalling
                          ? t("page.plugins.installing", {
                              defaultValue: "Installing…",
                            })
                          : isUpgrade
                            ? t("page.plugins.upgrade", {
                                defaultValue: "Upgrade",
                              })
                            : isInstalled
                              ? t("page.open_platform.plugins.already_installed")
                              : t("page.plugins.install", {
                                  defaultValue: "Install",
                                })}
                      </Button>
                    ))}
                </div>
              </div>
            );
          })}
        </div>
      )}

      {/* Plugin Preview Drawer */}
      <DetailDrawer
        open={Boolean(previewEntry)}
        onOpenChange={(open) => {
          if (!open) setPreviewEntry(null);
        }}
        title={
          previewEntry
            ? t(`plugin.${previewEntry.id}.name`, {
                defaultValue: previewEntry.name || previewEntry.id,
              })
            : ""
        }
        description={
          previewEntry
            ? `${previewEntry.id} · v${getCatalogPluginVersion(previewEntry)}${previewEntry.publisher ? ` · ${previewEntry.publisher}` : ""}`
            : undefined
        }
        footer={
          previewEntry && canWritePlugins ? (
            <>
              <Button
                type="button"
                variant="outline"
                onClick={() => setPreviewEntry(null)}
              >
                {t("action.close", { defaultValue: "Close" })}
              </Button>
              {(() => {
                const {
                  isInstalled,
                  isUpgrade,
                  isNewerInstalled,
                  installedVer,
                } = getEntryStatus(previewEntry);
                if (isNewerInstalled && installedVer) {
                  return (
                    <Badge variant="secondary" className="shrink-0">
                      {t("page.plugins.newer_version_installed", {
                        defaultValue: "Newer version installed (v{{version}})",
                        version: installedVer.replace(/^v/i, ""),
                      })}
                    </Badge>
                  );
                }
                return (
                  <Button
                    type="button"
                    disabled={
                      installingId === previewEntry.id ||
                      previewEntry.compatible === false ||
                      (isInstalled && !isUpgrade)
                    }
                    onClick={() => setPendingInstall(previewEntry)}
                  >
                    <Download className="h-3.5 w-3.5 mr-1.5" />
                    {isUpgrade
                      ? t("page.plugins.upgrade", { defaultValue: "Upgrade" })
                      : isInstalled
                        ? t("page.open_platform.plugins.already_installed")
                        : t("page.plugins.install", {
                            defaultValue: "Install",
                          })}
                  </Button>
                );
              })()}
            </>
          ) : undefined
        }
      >
        {previewEntry && (
          <div className="space-y-5 text-xs">
            {previewEntry.description && (
              <p className="text-sm text-foreground leading-relaxed">
                {t(`plugin.${previewEntry.id}.description`, {
                  defaultValue: previewEntry.description,
                })}
              </p>
            )}

            <div className="rounded-lg border border-border p-3 space-y-2">
              <div className="flex items-center gap-2 font-medium text-foreground">
                <ShieldCheck className="h-4 w-4 text-primary" />
                {t("page.plugins.compatibility_status", {
                  defaultValue: "Compatibility & Source",
                })}
              </div>
              <div className="grid grid-cols-2 gap-2 text-muted-foreground">
                <div>
                  {t("page.plugins.col_status", { defaultValue: "Status" })}
                </div>
                <div className="text-foreground font-medium">
                  {previewEntry.compatible === false
                    ? previewEntry.compatibility_reason ||
                      t("page.plugins.incompatible_badge", {
                        defaultValue: "Incompatible",
                      })
                    : t("page.plugins.compatible_ok", {
                        defaultValue: "Compatible",
                      })}
                </div>
                {previewEntry.source_name && (
                  <>
                    <div>
                      {t("page.plugins.source", { defaultValue: "Source" })}
                    </div>
                    <div className="text-foreground">
                      {previewEntry.source_name}
                    </div>
                  </>
                )}
              </div>
            </div>

            {(() => {
              const scopes =
                previewEntry.scopes ?? previewEntry.release?.scopes ?? [];
              const delegated =
                previewEntry.delegated_scopes ??
                previewEntry.release?.delegated_scopes ??
                [];
              const hosts =
                previewEntry.allowed_hosts ??
                previewEntry.release?.allowed_hosts ??
                [];
              const hostCaps =
                previewEntry.host_capabilities ??
                previewEntry.release?.host_capabilities ??
                [];
              return (
                <>
                  {scopes.length > 0 && (
                    <div className="space-y-1.5">
                      <div className="font-medium text-foreground">
                        {t("page.plugins.platform_scopes", {
                          defaultValue: "Platform Scopes",
                        })}
                      </div>
                      <div className="flex flex-wrap gap-1.5">
                        {scopes.map((s) => (
                          <Badge
                            key={s}
                            variant="secondary"
                            className="font-mono"
                          >
                            {s}
                          </Badge>
                        ))}
                      </div>
                    </div>
                  )}
                  {delegated.length > 0 && (
                    <div className="space-y-1.5">
                      <div className="font-medium text-foreground">
                        {t("page.plugins.delegated_scopes", {
                          defaultValue: "Delegated Mailbox Scopes",
                        })}
                      </div>
                      <div className="flex flex-wrap gap-1.5">
                        {delegated.map((s) => (
                          <Badge
                            key={s}
                            variant="outline"
                            className="font-mono"
                          >
                            {s}
                          </Badge>
                        ))}
                      </div>
                    </div>
                  )}
                  {hostCaps.length > 0 && (
                    <div className="space-y-1.5">
                      <div className="font-medium text-foreground">
                        {t("page.plugins.host_capabilities", {
                          defaultValue: "Host Capabilities",
                        })}
                      </div>
                      <div className="flex flex-wrap gap-1.5">
                        {hostCaps.map((c) => (
                          <Badge
                            key={c}
                            variant="secondary"
                            className="font-mono"
                          >
                            {c}
                          </Badge>
                        ))}
                      </div>
                    </div>
                  )}
                  {hosts.length > 0 && (
                    <div className="space-y-1.5">
                      <div className="font-medium text-foreground">
                        {t("page.open_platform.plugins.allowed_hosts")}
                      </div>
                      <div className="flex flex-wrap gap-1.5">
                        {hosts.map((h) => (
                          <Badge
                            key={h}
                            variant="outline"
                            className="font-mono"
                          >
                            {h}
                          </Badge>
                        ))}
                      </div>
                    </div>
                  )}
                </>
              );
            })()}
          </div>
        )}
      </DetailDrawer>

      <StepUpDialog
        open={Boolean(pendingInstall)}
        onOpenChange={(open) => {
          if (!open) setPendingInstall(null);
        }}
        onVerified={(token) => {
          void handleConfirmInstall(token);
        }}
      />
    </div>
  );
}
