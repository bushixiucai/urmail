import { FormEvent, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Link, useNavigate } from "react-router-dom";
import { useTranslation } from "react-i18next";
import {
  AlertTriangle,
  ArrowUpCircle,
  Blocks,
  Play,
  RefreshCw,
  RotateCcw,
  ShieldAlert,
  Store,
  Upload,
} from "lucide-react";
import { useOptionalAuth } from "@/app/auth-context";
import { FilterBar, InlineAlert, PageHeader } from "@/components/console";
import { ApiRequestError } from "@/lib/api/client";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { EmptyState } from "@/components/ui/empty-state";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { toast } from "@/components/ui/toast";
import { StepUpDialog } from "@/features/openplatform/step-up-dialog";
import { cn } from "@/lib/utils";
import {
  ackSafeMode,
  disablePlugin,
  enablePlugin,
  listCatalogUpdates,
  listPlugins,
  listSafeMode,
  restorePlugin,
  runPluginAction,
  setPluginAutoUpdate,
  uninstallPlugin,
  upgradePluginFromCatalog,
  uploadPluginPackage,
} from "./api";
import {
  encodeArrayBufferToBase64,
  getActionButtonVariant,
  getHighRiskScopes,
  getInstallSourceI18nKey,
  getPluginId,
  getPluginName,
  getPluginVersion,
  getRuntimeStatusVariant,
  type CatalogUpdateRecord,
  type ExtendedPluginRecord,
  type FailedContract,
  type HookStageSafeMode,
  type PluginActionManifest,
} from "./types";

type StatusFilter =
  | "all"
  | "running"
  | "disabled"
  | "update_available"
  | "attention";

type StepUpAction =
  | {
      kind: "approve";
      plugin: ExtendedPluginRecord;
      approvedScopes: string[];
      approvedHosts: string[];
    }
  | { kind: "enable"; plugin: ExtendedPluginRecord }
  | { kind: "uninstall"; plugin: ExtendedPluginRecord }
  | { kind: "upload"; file: File }
  | { kind: "ack_safe_mode"; stage: string }
  | { kind: "restore_reapproval"; plugin: ExtendedPluginRecord }
  | { kind: "upgrade"; plugin: ExtendedPluginRecord };

export function PluginsInstalledPage() {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const errorMessage = useApiErrorMessage();
  const errorMessageRef = useRef(errorMessage);
  errorMessageRef.current = errorMessage;

  const auth = useOptionalAuth();
  const canWritePlugins = auth ? auth.hasPermission("plugins:write") : true;

  const [plugins, setPlugins] = useState<ExtendedPluginRecord[]>([]);
  const [devMode, setDevMode] = useState(false);
  const [safeModes, setSafeModes] = useState<HookStageSafeMode[]>([]);
  const [catalogUpdates, setCatalogUpdates] = useState<CatalogUpdateRecord[]>(
    [],
  );
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string | null>(null);

  const [search, setSearch] = useState("");
  const [statusFilter, setStatusFilter] = useState<StatusFilter>("all");

  const [uploadOpen, setUploadOpen] = useState(false);
  const [uploadFile, setUploadFile] = useState<File | null>(null);
  const [uploadingPackage, setUploadingPackage] = useState(false);
  const [uploadIncompatible, setUploadIncompatible] = useState<{
    message: string;
    failedContracts: FailedContract[];
  } | null>(null);

  const [approvalPlugin, setApprovalPlugin] =
    useState<ExtendedPluginRecord | null>(null);
  const [approvalConfirmed, setApprovalConfirmed] = useState(false);

  const [stepUpAction, setStepUpAction] = useState<StepUpAction | null>(null);
  const [runningActionKey, setRunningActionKey] = useState<string | null>(null);
  const [togglingAutoUpdateId, setTogglingAutoUpdateId] = useState<
    string | null
  >(null);
  const [upgradingPluginId, setUpgradingPluginId] = useState<string | null>(
    null,
  );
  const [restoringPluginId, setRestoringPluginId] = useState<string | null>(
    null,
  );

  const loadAll = useCallback(async () => {
    setLoading(true);
    setLoadError(null);
    try {
      const [pluginRes, safeModeRes, updatesRes] = await Promise.all([
        listPlugins(),
        listSafeMode().catch(() => [] as HookStageSafeMode[]),
        listCatalogUpdates().catch(() => [] as CatalogUpdateRecord[]),
      ]);
      setPlugins(pluginRes.plugins);
      setDevMode(pluginRes.devMode);
      setSafeModes(safeModeRes);
      setCatalogUpdates(updatesRes);
    } catch (err: unknown) {
      setLoadError(errorMessageRef.current(err));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadAll();
  }, [loadAll]);

  const updateMap = useMemo(() => {
    const map = new Map<string, CatalogUpdateRecord>();
    for (const u of catalogUpdates) {
      if (u.kind === "plugin" || !u.kind) {
        map.set(u.id, u);
      }
    }
    return map;
  }, [catalogUpdates]);

  const needsAttention = useCallback((p: ExtendedPluginRecord) => {
    return Boolean(
      p.last_error ||
        p.incompatible_reason ||
        p.permission_diff ||
        p.status === "degraded" ||
        p.approved_by_operator === false,
    );
  }, []);

  const counts = useMemo(() => {
    let running = 0;
    let disabled = 0;
    let updateAvailable = 0;
    let attention = 0;
    for (const p of plugins) {
      const pid = getPluginId(p);
      if (p.enabled && p.status === "running") running += 1;
      if (!p.enabled) disabled += 1;
      if (updateMap.has(pid)) updateAvailable += 1;
      if (needsAttention(p)) attention += 1;
    }
    return {
      all: plugins.length,
      running,
      disabled,
      updateAvailable,
      attention,
    };
  }, [plugins, updateMap, needsAttention]);

  const filteredPlugins = useMemo(() => {
    const q = search.trim().toLowerCase();
    return plugins.filter((p) => {
      const pid = getPluginId(p);
      const localizedName = t(`plugin.${pid}.name`, {
        defaultValue: getPluginName(p),
      });
      if (q) {
        const haystack = [
          pid,
          localizedName,
          p.manifest?.name ?? "",
          p.publisher ?? p.manifest?.publisher ?? "",
          p.manifest?.description ?? "",
        ]
          .join(" ")
          .toLowerCase();
        if (!haystack.includes(q)) return false;
      }
      if (statusFilter === "running") {
        return p.enabled && p.status === "running";
      }
      if (statusFilter === "disabled") {
        return !p.enabled;
      }
      if (statusFilter === "update_available") {
        return updateMap.has(pid);
      }
      if (statusFilter === "attention") {
        return needsAttention(p);
      }
      return true;
    });
  }, [plugins, search, statusFilter, updateMap, needsAttention, t]);

  const handleToggleEnable = async (plugin: ExtendedPluginRecord) => {
    const pid = getPluginId(plugin);
    if (plugin.enabled) {
      try {
        await disablePlugin(pid);
        toast.success(
          t("page.plugins.disabled_success", {
            defaultValue: "Plugin disabled",
          }),
        );
        await loadAll();
      } catch (err: unknown) {
        toast.error(errorMessage(err));
      }
      return;
    }
    if (plugin.approved_by_operator === false) {
      setApprovalPlugin(plugin);
      setApprovalConfirmed(false);
      return;
    }
    setStepUpAction({ kind: "enable", plugin });
  };

  const handleConfirmApproval = () => {
    if (!approvalPlugin || !approvalConfirmed) return;
    const plugin = approvalPlugin;
    setApprovalPlugin(null);
    setApprovalConfirmed(false);
    const scopes = [
      ...(plugin.manifest?.scopes ?? []),
      ...(plugin.manifest?.delegated_scopes ?? []),
    ];
    const hosts = plugin.manifest?.allowed_hosts ?? [];
    setStepUpAction({
      kind: "approve",
      plugin,
      approvedScopes: scopes,
      approvedHosts: hosts,
    });
  };

  const handleToggleAutoUpdate = async (
    plugin: ExtendedPluginRecord,
    next: boolean,
  ) => {
    const pid = getPluginId(plugin);
    setTogglingAutoUpdateId(pid);
    try {
      await setPluginAutoUpdate(pid, next);
      toast.success(t("page.open_platform.plugins.auto_update_saved"));
      await loadAll();
    } catch (err: unknown) {
      toast.error(errorMessage(err));
    } finally {
      setTogglingAutoUpdateId(null);
    }
  };

  const handleRunAction = async (
    plugin: ExtendedPluginRecord,
    action: PluginActionManifest,
  ) => {
    const pid = getPluginId(plugin);
    const key = `${pid}:${action.id}`;
    setRunningActionKey(key);
    try {
      const res = await runPluginAction(pid, action.id);
      const isOk = Boolean(res.ok) && !res.error;
      const baseMsg = res.message_key
        ? t(res.message_key, res.data ?? {})
        : res.message;
      const msg =
        !isOk && res.error
          ? baseMsg
            ? `${baseMsg}: ${res.error}`
            : res.error
          : (baseMsg ??
            (isOk
              ? t("page.open_platform.plugins.action_succeeded")
              : t("page.open_platform.plugins.action_failed")));
      if (isOk) {
        toast.success(msg);
      } else {
        toast.error(msg);
      }
    } catch (err: unknown) {
      toast.error(errorMessage(err));
    } finally {
      setRunningActionKey(null);
    }
  };

  const handleUpgrade = (plugin: ExtendedPluginRecord) => {
    setStepUpAction({ kind: "upgrade", plugin });
  };

  const handleRestore = async (plugin: ExtendedPluginRecord) => {
    if (plugin.permission_diff) {
      setStepUpAction({ kind: "restore_reapproval", plugin });
      return;
    }
    const pid = getPluginId(plugin);
    setRestoringPluginId(pid);
    try {
      await restorePlugin(pid);
      toast.success(t("page.open_platform.plugins.restore_succeeded"));
      await loadAll();
    } catch (err: unknown) {
      toast.error(errorMessage(err));
    } finally {
      setRestoringPluginId(null);
    }
  };

  const handleUploadSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!uploadFile) return;
    setStepUpAction({ kind: "upload", file: uploadFile });
  };

  const handleStepUpVerified = async (stepUpToken: string) => {
    if (!stepUpAction) return;
    const action = stepUpAction;
    setStepUpAction(null);

    if (action.kind === "enable") {
      try {
        await enablePlugin(getPluginId(action.plugin), stepUpToken);
        await loadAll();
      } catch (err: unknown) {
        toast.error(errorMessage(err));
      }
    } else if (action.kind === "approve") {
      try {
        await enablePlugin(getPluginId(action.plugin), stepUpToken, {
          approved_scopes: action.approvedScopes,
          approved_hosts: action.approvedHosts,
        });
        toast.success(t("page.open_platform.plugins.approve_succeeded"));
        await loadAll();
      } catch (err: unknown) {
        toast.error(errorMessage(err));
      }
    } else if (action.kind === "uninstall") {
      try {
        await uninstallPlugin(getPluginId(action.plugin), stepUpToken);
        toast.success(
          t("page.plugins.uninstalled_success", {
            defaultValue: "Plugin deleted",
          }),
        );
        await loadAll();
      } catch (err: unknown) {
        toast.error(errorMessage(err));
      }
    } else if (action.kind === "upload") {
      setUploadingPackage(true);
      setUploadIncompatible(null);
      try {
        const b64 = encodeArrayBufferToBase64(await action.file.arrayBuffer());
        await uploadPluginPackage(b64, stepUpToken);
        toast.success(t("page.open_platform.plugins.upload_succeeded"));
        setUploadOpen(false);
        setUploadFile(null);
        await loadAll();
      } catch (err: unknown) {
        if (
          err instanceof ApiRequestError &&
          (err.status === 422 || err.code === "PLUGIN_INCOMPATIBLE")
        ) {
          const paramsObj = err.params as
            | {
                failed_contracts?: FailedContract[];
                report?: { failed_contracts?: FailedContract[] };
              }
            | undefined;
          const failedContracts = Array.isArray(paramsObj?.failed_contracts)
            ? paramsObj.failed_contracts
            : Array.isArray(paramsObj?.report?.failed_contracts)
              ? paramsObj.report.failed_contracts
              : [];
          const msg = errorMessage(err);
          setUploadIncompatible({ message: msg, failedContracts });
          toast.error(msg);
        } else {
          toast.error(errorMessage(err));
        }
      } finally {
        setUploadingPackage(false);
      }
    } else if (action.kind === "ack_safe_mode") {
      try {
        await ackSafeMode(action.stage, stepUpToken);
        toast.success(
          t("page.open_platform.plugins.ack_safe_mode_succeeded", {
            stage: action.stage,
          }),
        );
        await loadAll();
      } catch (err: unknown) {
        toast.error(errorMessage(err));
      }
    } else if (action.kind === "restore_reapproval") {
      const pid = getPluginId(action.plugin);
      setRestoringPluginId(pid);
      try {
        await restorePlugin(pid, { approveExpanded: true, stepUpToken });
        toast.success(t("page.open_platform.plugins.restore_succeeded"));
        await loadAll();
      } catch (err: unknown) {
        toast.error(errorMessage(err));
      } finally {
        setRestoringPluginId(null);
      }
    } else if (action.kind === "upgrade") {
      const pid = getPluginId(action.plugin);
      setUpgradingPluginId(pid);
      try {
        await upgradePluginFromCatalog(pid, stepUpToken);
        toast.success(t("page.open_platform.plugins.upgrade_succeeded"));
        await loadAll();
      } catch (err: unknown) {
        toast.error(errorMessage(err));
      } finally {
        setUpgradingPluginId(null);
      }
    }
  };

  const filterPills: Array<{
    id: StatusFilter;
    label: string;
    count: number;
  }> = [
    {
      id: "all",
      label: t("page.plugins.filter_all", { defaultValue: "All" }),
      count: counts.all,
    },
    {
      id: "running",
      label: t("page.plugins.filter_running", { defaultValue: "Running" }),
      count: counts.running,
    },
    {
      id: "disabled",
      label: t("page.plugins.filter_disabled", { defaultValue: "Disabled" }),
      count: counts.disabled,
    },
    {
      id: "update_available",
      label: t("page.plugins.filter_update_available", {
        defaultValue: "Update Available",
      }),
      count: counts.updateAvailable,
    },
    {
      id: "attention",
      label: t("page.plugins.filter_attention", {
        defaultValue: "Attention Needed",
      }),
      count: counts.attention,
    },
  ];

  const unackedSafeModes = safeModes.filter((s) => !s.acked_at);

  return (
    <div className="space-y-6">
      <PageHeader
        title={t("page.plugins.installed_title", {
          defaultValue: "Installed Plugins",
        })}
        description={t("page.plugins.installed_desc", {
          defaultValue:
            "Manage installed WASM plugins, configure settings, and monitor updates.",
        })}
        badge={
          devMode ? (
            <Badge variant="warning">
              {t("page.plugins.dev_mode_badge", { defaultValue: "Dev Mode" })}
            </Badge>
          ) : undefined
        }
        actions={
          <div className="flex flex-wrap items-center gap-2">
            {canWritePlugins && (
              <Button
                variant="outline"
                size="sm"
                onClick={() => {
                  setUploadIncompatible(null);
                  setUploadFile(null);
                  setUploadOpen(true);
                }}
              >
                <Upload className="h-4 w-4 mr-1.5" />
                {t("page.plugins.upload_urplug", {
                  defaultValue: "Upload .urplug",
                })}
              </Button>
            )}
            <Button size="sm" onClick={() => navigate("/console/plugins/catalog")}>
              <Store className="h-4 w-4 mr-1.5" />
              {t("page.plugins.browse_catalog", {
                defaultValue: "Browse Catalog",
              })}
            </Button>
          </div>
        }
      />

      {unackedSafeModes.length > 0 && (
        <div className="space-y-2">
          {unackedSafeModes.map((sm) => (
            <InlineAlert
              key={sm.stage}
              variant="warning"
              title={t("page.open_platform.plugins.safe_mode_title", {
                stage: sm.stage,
              })}
              message={
                typeof sm.reason === "string"
                  ? sm.reason
                  : JSON.stringify(sm.reason)
              }
              action={
                canWritePlugins ? (
                  <Button
                    size="sm"
                    variant="outline"
                    onClick={() =>
                      setStepUpAction({
                        kind: "ack_safe_mode",
                        stage: sm.stage,
                      })
                    }
                  >
                    {t("page.open_platform.plugins.ack_safe_mode")}
                  </Button>
                ) : undefined
              }
            />
          ))}
        </div>
      )}

      {loadError && (
        <InlineAlert
          variant="destructive"
          title={t("common.load_failed", { defaultValue: "Failed to load" })}
          message={loadError}
          action={
            <Button
              size="sm"
              variant="outline"
              onClick={() => void loadAll()}
            >
              <RefreshCw className="h-3.5 w-3.5 mr-1" />
              {t("action.retry", { defaultValue: "Retry" })}
            </Button>
          }
        />
      )}

      <FilterBar
        search={search}
        onSearchChange={setSearch}
        searchPlaceholder={t("page.plugins.search_placeholder", {
          defaultValue: "Search plugins by name, ID, or publisher…",
        })}
        filters={
          <div className="flex flex-wrap items-center gap-1.5">
            {filterPills.map((pill) => {
              const active = statusFilter === pill.id;
              return (
                <button
                  key={pill.id}
                  type="button"
                  onClick={() => setStatusFilter(pill.id)}
                  className={cn(
                    "inline-flex items-center gap-1.5 rounded-full border px-2.5 py-1 text-xs font-medium transition-colors cursor-pointer",
                    active
                      ? "border-primary bg-primary text-primary-foreground"
                      : "border-border bg-background text-muted-foreground hover:text-foreground hover:bg-accent/50",
                  )}
                >
                  <span>{pill.label}</span>
                  <span
                    className={cn(
                      "tabular-nums text-[11px]",
                      active ? "text-primary-foreground/80" : "text-muted-foreground",
                    )}
                  >
                    {pill.count}
                  </span>
                </button>
              );
            })}
          </div>
        }
        onRefresh={() => void loadAll()}
        refreshing={loading}
        hasActiveFilters={Boolean(search) || statusFilter !== "all"}
        onReset={() => {
          setSearch("");
          setStatusFilter("all");
        }}
      />

      {loading && plugins.length === 0 ? (
        <div className="rounded-lg border border-border bg-card p-4 space-y-3">
          <Skeleton className="h-10 w-full" />
          <Skeleton className="h-16 w-full" />
          <Skeleton className="h-16 w-full" />
        </div>
      ) : filteredPlugins.length === 0 ? (
        <EmptyState
          icon={<Blocks className="h-5 w-5" />}
          title={t("page.plugins.empty_title", {
            defaultValue: "No matching plugins",
          })}
          description={t("page.plugins.empty_desc", {
            defaultValue:
              "Install plugins from the catalog or upload a signed .urplug package.",
          })}
          action={
            <Button
              size="sm"
              onClick={() => navigate("/console/plugins/catalog")}
            >
              <Store className="h-4 w-4 mr-1.5" />
              {t("page.plugins.browse_catalog", {
                defaultValue: "Browse Catalog",
              })}
            </Button>
          }
        />
      ) : (
        <div className="rounded-lg border border-border bg-card overflow-hidden">
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead className="w-[48%]">
                  {t("page.plugins.col_plugin", { defaultValue: "Plugin" })}
                </TableHead>
                <TableHead className="w-[14%]">
                  {t("page.plugins.col_status", { defaultValue: "Status" })}
                </TableHead>
                <TableHead className="w-[14%]">
                  {t("page.open_platform.plugins.auto_update")}
                </TableHead>
                <TableHead className="w-[24%] text-right">
                  {t("page.open_platform.plugins.actions")}
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {filteredPlugins.map((plugin) => {
                const pid = getPluginId(plugin);
                const displayName = t(`plugin.${pid}.name`, {
                  defaultValue: getPluginName(plugin),
                });
                const version = getPluginVersion(plugin);
                const publisher =
                  plugin.publisher ?? plugin.manifest?.publisher;
                const sourceKey = getInstallSourceI18nKey(plugin.install_source);
                const updateInfo = updateMap.get(pid);
                const primaryAction = plugin.manifest?.actions?.[0];
                const isUpgrading = upgradingPluginId === pid;
                const isRestoring = restoringPluginId === pid;
                const runtimeStatus = plugin.incompatible_reason
                  ? "incompatible"
                  : (plugin.status ?? (plugin.enabled ? "running" : "stopped"));

                return (
                  <TableRow key={pid} className="align-top">
                    <TableCell className="space-y-1.5 py-3.5">
                      <div className="flex flex-wrap items-center gap-2">
                        <Link
                          to={`/console/plugins/${encodeURIComponent(pid)}`}
                          className="font-semibold text-sm text-foreground hover:underline"
                        >
                          {displayName}
                        </Link>
                        <span className="font-mono text-xs text-muted-foreground">
                          v{version}
                        </span>
                        {publisher && (
                          <span className="text-xs text-muted-foreground">
                            · {publisher}
                          </span>
                        )}
                        {sourceKey && (
                          <Badge
                            variant="outline"
                            className="text-[11px] font-normal text-muted-foreground"
                          >
                            {t(sourceKey)}
                          </Badge>
                        )}
                        {plugin.warning_untested && (
                          <Badge variant="warning" className="text-[11px]">
                            {t("page.plugins.untested", {
                              defaultValue: "Untested",
                            })}
                          </Badge>
                        )}
                      </div>

                      {plugin.manifest?.description && (
                        <p className="text-xs text-muted-foreground line-clamp-2 max-w-2xl">
                          {t(`plugin.${pid}.description`, {
                            defaultValue: plugin.manifest.description,
                          })}
                        </p>
                      )}

                      {updateInfo && (
                        <div className="flex flex-wrap items-center gap-2 rounded-md border border-border bg-muted/40 px-2.5 py-1.5 text-xs">
                          <ArrowUpCircle className="h-3.5 w-3.5 text-primary shrink-0" />
                          <span>
                            {t("page.plugins.update_available_inline", {
                              defaultValue:
                                "Version {{version}} is available.",
                              version: updateInfo.release.version,
                            })}
                          </span>
                          {canWritePlugins && (
                            <button
                              type="button"
                              disabled={isUpgrading}
                              onClick={() => void handleUpgrade(plugin)}
                              className="font-medium text-primary hover:underline cursor-pointer disabled:opacity-50"
                            >
                              {isUpgrading
                                ? t("page.plugins.updating", {
                                    defaultValue: "Updating…",
                                  })
                                : t("page.plugins.update_now", {
                                    defaultValue: "Update now",
                                  })}
                            </button>
                          )}
                        </div>
                      )}

                      {(plugin.last_error || plugin.incompatible_reason) && (
                        <div className="flex flex-wrap items-center gap-2 rounded-md border border-destructive/30 bg-destructive/5 px-2.5 py-1.5 text-xs text-destructive">
                          <AlertTriangle className="h-3.5 w-3.5 shrink-0" />
                          <span className="flex-1 min-w-0 truncate">
                            {plugin.last_error ||
                              t("page.plugins.incompatible_inline", {
                                defaultValue:
                                  "Incompatible with current core version.",
                              })}
                          </span>
                          {plugin.was_enabled_before_incompat &&
                            canWritePlugins && (
                              <button
                                type="button"
                                disabled={isRestoring}
                                onClick={() => void handleRestore(plugin)}
                                className="inline-flex items-center gap-1 font-medium underline cursor-pointer disabled:opacity-50"
                              >
                                <RotateCcw className="h-3 w-3" />
                                {t("page.plugins.restore", {
                                  defaultValue: "Restore",
                                })}
                              </button>
                            )}
                        </div>
                      )}

                      <div className="flex flex-wrap items-center gap-2 pt-0.5 text-xs text-muted-foreground">
                        <Link
                          to={`/console/plugins/${encodeURIComponent(pid)}?tab=settings`}
                          className="hover:text-foreground hover:underline"
                        >
                          {t("page.plugins.link_settings", {
                            defaultValue: "Settings",
                          })}
                        </Link>
                        {canWritePlugins && (
                          <>
                            <span aria-hidden="true">|</span>
                            <button
                              type="button"
                              onClick={() => void handleToggleEnable(plugin)}
                              className="hover:text-foreground hover:underline cursor-pointer"
                            >
                              {plugin.enabled
                                ? t("page.plugins.action_disable", {
                                    defaultValue: "Disable",
                                  })
                                : t("page.plugins.action_enable", {
                                    defaultValue: "Enable",
                                  })}
                            </button>
                            <span aria-hidden="true">|</span>
                            <button
                              type="button"
                              onClick={() =>
                                setStepUpAction({ kind: "uninstall", plugin })
                              }
                              className="text-destructive hover:underline cursor-pointer"
                            >
                              {t("page.plugins.action_delete", {
                                defaultValue: "Delete",
                              })}
                            </button>
                          </>
                        )}
                      </div>
                    </TableCell>

                    <TableCell className="py-3.5">
                      <Badge variant={getRuntimeStatusVariant(runtimeStatus)}>
                        {t(`page.plugins.status_${runtimeStatus}`, {
                          defaultValue: runtimeStatus,
                        })}
                      </Badge>
                    </TableCell>

                    <TableCell className="py-3.5">
                      <Switch
                        checked={Boolean(plugin.auto_update)}
                        disabled={!canWritePlugins || togglingAutoUpdateId === pid}
                        aria-label={t("page.open_platform.plugins.auto_update")}
                        onCheckedChange={(checked) =>
                          void handleToggleAutoUpdate(plugin, checked)
                        }
                      />
                    </TableCell>

                    <TableCell className="py-3.5 text-right">
                      <div className="inline-flex flex-wrap items-center justify-end gap-2">
                        {primaryAction && canWritePlugins && (
                          <Button
                            size="sm"
                            variant={getActionButtonVariant(primaryAction.kind)}
                            disabled={
                              !plugin.enabled ||
                              runningActionKey === `${pid}:${primaryAction.id}`
                            }
                            onClick={() =>
                              void handleRunAction(plugin, primaryAction)
                            }
                          >
                            <Play className="h-3.5 w-3.5 mr-1" />
                            {t(primaryAction.label_key, {
                              defaultValue: primaryAction.id,
                            })}
                          </Button>
                        )}
                        <Button size="sm" variant="outline" asChild>
                          <Link
                            to={`/console/plugins/${encodeURIComponent(pid)}`}
                          >
                            {t("page.plugins.configure", {
                              defaultValue: "Configure",
                            })}
                          </Link>
                        </Button>
                      </div>
                    </TableCell>
                  </TableRow>
                );
              })}
            </TableBody>
          </Table>
        </div>
      )}

      {/* Upload .urplug dialog */}
      <Dialog open={uploadOpen} onOpenChange={setUploadOpen}>
        <DialogContent className="max-w-md">
          <DialogHeader>
            <DialogTitle>
              {t("page.plugins.upload_dialog_title", {
                defaultValue: "Upload .urplug Package",
              })}
            </DialogTitle>
            <DialogDescription>
              {t("page.plugins.upload_dialog_desc", {
                defaultValue:
                  "Select a signed .urplug WASM archive to install or upgrade.",
              })}
            </DialogDescription>
          </DialogHeader>
          <form onSubmit={handleUploadSubmit} className="space-y-4">
            <Input
              type="file"
              accept=".urplug,application/octet-stream,application/zip"
              onChange={(e) => {
                setUploadIncompatible(null);
                setUploadFile(e.target.files?.[0] ?? null);
              }}
              required
            />
            {uploadIncompatible && (
              <InlineAlert
                variant="destructive"
                title={uploadIncompatible.message}
                message={
                  uploadIncompatible.failedContracts.length > 0
                    ? uploadIncompatible.failedContracts
                        .map(
                          (fc) =>
                            `${fc.kind} ${fc.id}: required ${fc.required}, actual ${fc.actual}`,
                        )
                        .join("; ")
                    : ""
                }
              />
            )}
            <DialogFooter>
              <Button
                type="button"
                variant="outline"
                onClick={() => setUploadOpen(false)}
              >
                {t("action.cancel", { defaultValue: "Cancel" })}
              </Button>
              <Button
                type="submit"
                disabled={!uploadFile || uploadingPackage}
              >
                {uploadingPackage
                  ? t("page.plugins.uploading", { defaultValue: "Uploading…" })
                  : t("page.plugins.upload_submit", {
                      defaultValue: "Verify & Upload",
                    })}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* Scope & Host Approval Dialog */}
      <Dialog
        open={Boolean(approvalPlugin)}
        onOpenChange={(open) => {
          if (!open) {
            setApprovalPlugin(null);
            setApprovalConfirmed(false);
          }
        }}
      >
        <DialogContent className="max-w-lg">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              <ShieldAlert className="h-4 w-4 text-primary" />
              {t("page.open_platform.plugins.approval_title", {
                name: approvalPlugin ? getPluginName(approvalPlugin) : "",
              })}
            </DialogTitle>
            <DialogDescription>
              {t("page.open_platform.plugins.approval_desc")}
            </DialogDescription>
          </DialogHeader>
          {approvalPlugin && (
            <div className="space-y-3 text-xs">
              <div className="rounded-md border bg-muted/30 p-2.5 font-mono">
                {getPluginId(approvalPlugin)} · v
                {getPluginVersion(approvalPlugin)}
                {approvalPlugin.manifest?.publisher
                  ? ` · ${approvalPlugin.manifest.publisher}`
                  : ""}
              </div>
              {getHighRiskScopes(
                approvalPlugin.manifest?.scopes,
                approvalPlugin.manifest?.delegated_scopes,
                approvalPlugin.high_risk_scopes,
              ).length > 0 && (
                <InlineAlert
                  variant="warning"
                  title={t("page.plugins.high_risk_scopes", {
                    defaultValue: "High-risk scopes requested",
                  })}
                  message={getHighRiskScopes(
                    approvalPlugin.manifest?.scopes,
                    approvalPlugin.manifest?.delegated_scopes,
                    approvalPlugin.high_risk_scopes,
                  ).join(", ")}
                />
              )}
              {(approvalPlugin.manifest?.scopes?.length ?? 0) > 0 && (
                <div>
                  <div className="font-medium mb-1">
                    {t("page.plugins.platform_scopes", {
                      defaultValue: "Platform Scopes",
                    })}
                  </div>
                  <div className="flex flex-wrap gap-1">
                    {approvalPlugin.manifest?.scopes?.map((s) => (
                      <Badge key={s} variant="secondary" className="font-mono">
                        {s}
                      </Badge>
                    ))}
                  </div>
                </div>
              )}
              {(approvalPlugin.manifest?.allowed_hosts?.length ?? 0) > 0 && (
                <div>
                  <div className="font-medium mb-1">
                    {t("page.open_platform.plugins.allowed_hosts")}
                  </div>
                  <div className="flex flex-wrap gap-1">
                    {approvalPlugin.manifest?.allowed_hosts?.map((h) => (
                      <Badge key={h} variant="outline" className="font-mono">
                        {h}
                      </Badge>
                    ))}
                  </div>
                </div>
              )}
              <label className="flex items-start gap-2 pt-2 cursor-pointer">
                <Checkbox
                  checked={approvalConfirmed}
                  onCheckedChange={(c) => setApprovalConfirmed(Boolean(c))}
                />
                <span>{t("page.open_platform.plugins.approval_confirm")}</span>
              </label>
            </div>
          )}
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              onClick={() => setApprovalPlugin(null)}
            >
              {t("action.cancel", { defaultValue: "Cancel" })}
            </Button>
            <Button
              type="button"
              disabled={!approvalConfirmed}
              onClick={handleConfirmApproval}
            >
              {t("page.open_platform.plugins.approval_proceed")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <StepUpDialog
        open={Boolean(stepUpAction)}
        onOpenChange={(open) => {
          if (!open) setStepUpAction(null);
        }}
        onVerified={(token) => {
          void handleStepUpVerified(token);
        }}
      />
    </div>
  );
}
