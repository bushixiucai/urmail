import { PluginVisibilityPanel } from "@/features/openplatform/plugin-visibility-panel";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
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
  Trash2,
  Upload,
} from "lucide-react";
import { useOptionalAuth } from "@/app/auth-context";
import { FilterBar, InlineAlert, PageHeader } from "@/components/console";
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
import {
  isStepUpCancelled,
  useStepUpRetry,
} from "@/features/openplatform/use-step-up-retry";
import { resolveLocalizedExtensionMeta } from "@/lib/extension-meta";
import { cn } from "@/lib/utils";
import {
  ackSafeMode,
  disablePlugin,
  enablePlugin,
  invalidateConsolePluginQueries,
  isPluginNeedsAttention,
  listCatalogUpdates,
  listPlugins,
  listSafeMode,
  restorePlugin,
  runPluginAction,
  setPluginAutoUpdate,
  uninstallPlugin,
  upgradePluginFromCatalog,
} from "./api";
import { ExtensionInstallDialog } from "./extension-install-dialog";
import { PluginsGovernanceTabs } from "./plugins-governance-tabs";
import {
  isReapprovalRequiredError,
  ReapprovalDialog,
  SuperAdminHint,
  usePluginLifecycleErrorMessage,
  usePluginSuperAdmin,
} from "./plugin-lifecycle";
import {
  getActionButtonVariant,
  getHighRiskScopes,
  getInstallSourceI18nKey,
  getPluginId,
  getPluginName,
  getPluginVersion,
  getRuntimeStatusVariant,
  type CatalogUpdateRecord,
  type ExtendedPluginRecord,
  type HookStageSafeMode,
  type PluginActionManifest,
} from "./types";

type StatusFilter =
  "all" | "running" | "disabled" | "update_available" | "attention";

type StepUpAction =
  | {
      kind: "approve";
      plugin: ExtendedPluginRecord;
      approvedScopes: string[];
      approvedHosts: string[];
    }
  | { kind: "enable"; plugin: ExtendedPluginRecord }
  | { kind: "uninstall"; plugin: ExtendedPluginRecord; purgeData: boolean }
  | { kind: "ack_safe_mode"; stage: string }
  | { kind: "upgrade"; plugin: ExtendedPluginRecord }
  | { kind: "batch_enable"; plugins: ExtendedPluginRecord[] }
  | { kind: "upgrade_all"; updates: CatalogUpdateRecord[] };

export function PluginsInstalledPage() {
  const { t, i18n } = useTranslation();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const errorMessage = useApiErrorMessage();
  const errorMessageRef = useRef(errorMessage);
  errorMessageRef.current = errorMessage;

  const auth = useOptionalAuth();
  const canWritePlugins = auth ? auth.hasPermission("plugins:write") : true;
  // enable / approve / uninstall / auto-update / restore are super-admin-only.
  const isSuperAdmin = usePluginSuperAdmin();
  const lifecycleErrorMessage = usePluginLifecycleErrorMessage();
  const { withStepUp, stepUpDialog } = useStepUpRetry();

  const [selectedBuiltin, setSelectedBuiltin] = useState<
    "tasks" | "notes" | null
  >(null);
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

  const [batchMode, setBatchMode] = useState(false);
  const [selectedIds, setSelectedIds] = useState<Set<string>>(() => new Set());
  const [batchOperating, setBatchOperating] = useState(false);

  const [uninstallTarget, setUninstallTarget] =
    useState<ExtendedPluginRecord | null>(null);
  const [purgeData, setPurgeData] = useState(false);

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
  const [reapprovalPlugin, setReapprovalPlugin] =
    useState<ExtendedPluginRecord | null>(null);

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

  const refreshAfterMutation = useCallback(async () => {
    await Promise.all([loadAll(), invalidateConsolePluginQueries(queryClient)]);
  }, [loadAll, queryClient]);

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
      if (isPluginNeedsAttention(p)) attention += 1;
    }
    return {
      all: plugins.length,
      running,
      disabled,
      updateAvailable,
      attention,
    };
  }, [plugins, updateMap]);

  const resolvePluginMeta = useCallback(
    (p: ExtendedPluginRecord) => {
      const pid = getPluginId(p);
      return resolveLocalizedExtensionMeta(
        {
          id: pid,
          kind: "plugin",
          name: p.manifest?.name ?? getPluginName(p),
          description: p.manifest?.description,
          readme: p.manifest?.readme,
          i18n: p.manifest?.i18n,
        },
        i18n?.language ?? "en",
        t,
      );
    },
    [i18n?.language, t],
  );

  const filteredPlugins = useMemo(() => {
    const q = search.trim().toLowerCase();
    return plugins.filter((p) => {
      const pid = getPluginId(p);
      if (q) {
        const meta = resolvePluginMeta(p);
        const haystack = [
          pid,
          meta.name,
          p.manifest?.name ?? "",
          p.publisher ?? p.manifest?.publisher ?? "",
          meta.description ?? "",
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
        return isPluginNeedsAttention(p);
      }
      return true;
    });
  }, [plugins, search, statusFilter, updateMap, resolvePluginMeta]);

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
        await refreshAfterMutation();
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
      await withStepUp((stepUpToken) =>
        setPluginAutoUpdate(pid, next, stepUpToken),
      );
      toast.success(t("page.open_platform.plugins.auto_update_saved"));
      await refreshAfterMutation();
    } catch (err: unknown) {
      // Dismissing the Step-Up dialog is "never mind": nothing was changed.
      if (!isStepUpCancelled(err)) toast.error(lifecycleErrorMessage(err));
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

  const runRestore = async (
    plugin: ExtendedPluginRecord,
    approveExpanded: boolean,
  ) => {
    const pid = getPluginId(plugin);
    setRestoringPluginId(pid);
    try {
      // Step-Up is only demanded for some plugins (re-approval, staged
      // upgrade, UI surface): let the backend decide and retry once.
      await withStepUp((stepUpToken) =>
        restorePlugin(pid, { approveExpanded, stepUpToken }),
      );
      toast.success(t("page.open_platform.plugins.restore_succeeded"));
      await refreshAfterMutation();
    } catch (err: unknown) {
      if (isStepUpCancelled(err)) return;
      if (!approveExpanded && isReapprovalRequiredError(err)) {
        // The plugin asks for expanded permissions: make the admin confirm.
        setReapprovalPlugin(plugin);
        return;
      }
      toast.error(lifecycleErrorMessage(err));
    } finally {
      setRestoringPluginId(null);
    }
  };

  const handleRestore = async (plugin: ExtendedPluginRecord) => {
    if (plugin.permission_diff || plugin.status === "pending_reapproval") {
      setReapprovalPlugin(plugin);
      return;
    }
    await runRestore(plugin, false);
  };

  const selectedPlugins = useMemo(
    () => plugins.filter((p) => selectedIds.has(getPluginId(p))),
    [plugins, selectedIds],
  );

  const allFilteredSelected =
    filteredPlugins.length > 0 &&
    filteredPlugins.every((p) => selectedIds.has(getPluginId(p)));
  const someFilteredSelected =
    filteredPlugins.some((p) => selectedIds.has(getPluginId(p))) &&
    !allFilteredSelected;

  const toggleSelectAll = () => {
    setSelectedIds((prev) => {
      const next = new Set(prev);
      if (allFilteredSelected) {
        for (const p of filteredPlugins) {
          next.delete(getPluginId(p));
        }
      } else {
        for (const p of filteredPlugins) {
          next.add(getPluginId(p));
        }
      }
      return next;
    });
  };

  const toggleSelectRow = (pid: string) => {
    setSelectedIds((prev) => {
      const next = new Set(prev);
      if (next.has(pid)) {
        next.delete(pid);
      } else {
        next.add(pid);
      }
      return next;
    });
  };

  const handleBatchDisable = async () => {
    const targets = selectedPlugins.filter((p) => p.enabled);
    if (targets.length === 0) {
      toast(
        t("page.plugins.batch_none_enabled", {
          defaultValue: "No enabled plugins in selection.",
        }),
      );
      return;
    }
    setBatchOperating(true);
    let succeeded = 0;
    let failed = 0;
    for (const p of targets) {
      try {
        await disablePlugin(getPluginId(p));
        succeeded++;
      } catch {
        failed++;
      }
    }
    setBatchOperating(false);
    setSelectedIds(new Set());
    setBatchMode(false);
    if (failed === 0) {
      toast.success(
        t("page.plugins.batch_disable_succeeded", {
          defaultValue: "Disabled {{count}} plugin(s)",
          count: succeeded,
        }),
      );
    } else {
      toast.warning(
        t("page.plugins.batch_partial", {
          defaultValue: "Completed: {{succeeded}} succeeded, {{failed}} failed",
          succeeded,
          failed,
        }),
      );
    }
    await refreshAfterMutation();
  };

  const handleStepUpVerified = async (stepUpToken: string) => {
    if (!stepUpAction) return;
    const action = stepUpAction;
    setStepUpAction(null);
    // A non-super admin gets 403 FORBIDDEN from every action here.
    const errorMessage = lifecycleErrorMessage;

    if (action.kind === "enable") {
      try {
        await enablePlugin(getPluginId(action.plugin), stepUpToken);
        await refreshAfterMutation();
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
        await refreshAfterMutation();
      } catch (err: unknown) {
        toast.error(errorMessage(err));
      }
    } else if (action.kind === "uninstall") {
      try {
        const pid = getPluginId(action.plugin);
        await uninstallPlugin(pid, stepUpToken, action.purgeData);
        setSelectedIds((prev) => {
          if (!prev.has(pid)) return prev;
          const next = new Set(prev);
          next.delete(pid);
          return next;
        });
        toast.success(
          action.purgeData
            ? t("page.plugins.uninstalled_purged_success", {
                defaultValue: "Plugin uninstalled and all data purged",
              })
            : t("page.plugins.uninstalled_success", {
                defaultValue: "Plugin deleted",
              }),
        );
        await refreshAfterMutation();
      } catch (err: unknown) {
        toast.error(errorMessage(err));
      }
    } else if (action.kind === "batch_enable") {
      setBatchOperating(true);
      let succeeded = 0;
      let failed = 0;
      for (const p of action.plugins) {
        const pid = getPluginId(p);
        try {
          if (p.approved_by_operator === false) {
            await enablePlugin(pid, stepUpToken, {
              approved_scopes: [
                ...(p.manifest?.scopes ?? []),
                ...(p.manifest?.delegated_scopes ?? []),
              ],
              approved_hosts: p.manifest?.allowed_hosts ?? [],
            });
          } else {
            await enablePlugin(pid, stepUpToken);
          }
          succeeded++;
        } catch {
          failed++;
        }
      }
      setBatchOperating(false);
      setSelectedIds(new Set());
      setBatchMode(false);
      if (failed === 0) {
        toast.success(
          t("page.plugins.batch_enable_succeeded", {
            defaultValue: "Enabled {{count}} plugin(s)",
            count: succeeded,
          }),
        );
      } else {
        toast.warning(
          t("page.plugins.batch_partial", {
            defaultValue:
              "Completed: {{succeeded}} succeeded, {{failed}} failed",
            succeeded,
            failed,
          }),
        );
      }
      await refreshAfterMutation();
    } else if (action.kind === "upgrade_all") {
      setBatchOperating(true);
      let succeeded = 0;
      let failed = 0;
      for (const upd of action.updates) {
        try {
          await upgradePluginFromCatalog(upd.id, stepUpToken);
          succeeded++;
        } catch {
          failed++;
        }
      }
      setBatchOperating(false);
      if (failed === 0) {
        toast.success(
          t("page.plugins.upgrade_all_succeeded", {
            defaultValue: "Upgraded {{count}} plugin(s)",
            count: succeeded,
          }),
        );
      } else {
        toast.warning(
          t("page.plugins.batch_partial", {
            defaultValue:
              "Completed: {{succeeded}} succeeded, {{failed}} failed",
            succeeded,
            failed,
          }),
        );
      }
      await refreshAfterMutation();
    } else if (action.kind === "ack_safe_mode") {
      try {
        await ackSafeMode(action.stage, stepUpToken);
        toast.success(
          t("page.open_platform.plugins.ack_safe_mode_succeeded", {
            stage: action.stage,
          }),
        );
        await refreshAfterMutation();
      } catch (err: unknown) {
        toast.error(errorMessage(err));
      }
    } else if (action.kind === "upgrade") {
      const pid = getPluginId(action.plugin);
      setUpgradingPluginId(pid);
      try {
        const { pendingReapproval } = await upgradePluginFromCatalog(
          pid,
          stepUpToken,
        );
        if (pendingReapproval) {
          toast.warning(t("page.open_platform.plugins.upgrade_staged"));
        } else {
          toast.success(t("page.open_platform.plugins.upgrade_succeeded"));
        }
        await refreshAfterMutation();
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
            {canWritePlugins && catalogUpdates.length > 0 && (
              <Button
                variant="outline"
                size="sm"
                disabled={batchOperating}
                onClick={() =>
                  setStepUpAction({
                    kind: "upgrade_all",
                    updates: catalogUpdates,
                  })
                }
              >
                <ArrowUpCircle className="h-4 w-4 mr-1.5" />
                {t("page.plugins.upgrade_all", {
                  defaultValue: "Upgrade All ({{count}})",
                  count: catalogUpdates.length,
                })}
              </Button>
            )}
            {canWritePlugins && (
              <Button
                variant="outline"
                size="sm"
                onClick={() => setUploadOpen(true)}
              >
                <Upload className="h-4 w-4 mr-1.5" />
                {t("page.plugins.upload_urplug", {
                  defaultValue: "Upload .urplug",
                })}
              </Button>
            )}
            <Button
              size="sm"
              onClick={() => navigate("/console/plugins/catalog")}
            >
              <Store className="h-4 w-4 mr-1.5" />
              {t("page.plugins.browse_catalog", {
                defaultValue: "Browse Catalog",
              })}
            </Button>
          </div>
        }
      />

      <PluginsGovernanceTabs active="installed" />

      <section className="space-y-3" aria-label={t("workspace.apps.builtins")}>
        <h2 className="text-base font-semibold">
          {t("workspace.apps.builtins")}
        </h2>
        <p className="text-sm text-muted-foreground">
          {t("workspace.apps.always_enabled")} ·{" "}
          {["mail", "contacts", "calendar"]
            .map((id) => t(`workspace.nav.${id}`))
            .join(" / ")}
        </p>
        <div className="flex flex-wrap items-center gap-2">
          <span className="text-sm text-muted-foreground">
            {t("workspace.apps.default_enabled")}
          </span>
          {(["tasks", "notes"] as const).map((id) => (
            <Button
              key={id}
              size="sm"
              variant="outline"
              aria-pressed={selectedBuiltin === id}
              onClick={() =>
                setSelectedBuiltin(selectedBuiltin === id ? null : id)
              }
            >
              {t(`workspace.nav.${id}`)}
            </Button>
          ))}
        </div>
        {selectedBuiltin && (
          <PluginVisibilityPanel
            key={selectedBuiltin}
            builtin
            pluginId={selectedBuiltin}
            pluginName={t(`workspace.nav.${selectedBuiltin}`)}
            canWrite={canWritePlugins}
          />
        )}
      </section>

      <h2 className="text-base font-semibold">
        {t("workspace.apps.optional")}
      </h2>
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
                      active
                        ? "text-primary-foreground/80"
                        : "text-muted-foreground",
                    )}
                  >
                    {pill.count}
                  </span>
                </button>
              );
            })}
          </div>
        }
        actions={
          canWritePlugins ? (
            <Button
              type="button"
              variant={batchMode ? "secondary" : "outline"}
              size="sm"
              className="h-8 shrink-0"
              onClick={() => {
                if (batchMode) {
                  setSelectedIds(new Set());
                  setBatchMode(false);
                } else {
                  setBatchMode(true);
                }
              }}
            >
              {batchMode
                ? t("console.batch.exit", { defaultValue: "退出批量" })
                : t("console.batch.enter", { defaultValue: "批量选择" })}
            </Button>
          ) : undefined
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
        <div className="space-y-3">
          {canWritePlugins && batchMode && selectedIds.size > 0 && (
            <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-primary/30 bg-primary/5 px-3.5 py-2 text-xs">
              <span className="font-medium text-foreground">
                {t("page.plugins.batch_selected_count", {
                  defaultValue: "{{count}} plugin(s) selected",
                  count: selectedIds.size,
                })}
              </span>
              <div className="flex flex-wrap items-center gap-2">
                <SuperAdminHint allowed={isSuperAdmin}>
                  <Button
                    type="button"
                    size="sm"
                    variant="default"
                    disabled={batchOperating || !isSuperAdmin}
                    onClick={() => {
                      const toEnable = selectedPlugins.filter(
                        (p) => !p.enabled,
                      );
                      if (toEnable.length === 0) {
                        toast(
                          t("page.plugins.batch_none_disabled", {
                            defaultValue:
                              "All selected plugins are already enabled.",
                          }),
                        );
                        return;
                      }
                      setStepUpAction({
                        kind: "batch_enable",
                        plugins: toEnable,
                      });
                    }}
                  >
                    {t("page.plugins.batch_enable", {
                      defaultValue: "Batch Enable",
                    })}
                  </Button>
                </SuperAdminHint>
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  disabled={batchOperating}
                  onClick={() => void handleBatchDisable()}
                >
                  {t("page.plugins.batch_disable", {
                    defaultValue: "Batch Disable",
                  })}
                </Button>
                <Button
                  type="button"
                  size="sm"
                  variant="ghost"
                  disabled={batchOperating}
                  onClick={() => setSelectedIds(new Set())}
                >
                  {t("page.plugins.batch_clear", {
                    defaultValue: "Clear",
                  })}
                </Button>
              </div>
            </div>
          )}

          <div className="rounded-lg border border-border bg-card overflow-hidden">
            <Table>
              <TableHeader>
                <TableRow>
                  {canWritePlugins && batchMode && (
                    <TableHead className="w-10">
                      <Checkbox
                        checked={
                          allFilteredSelected
                            ? true
                            : someFilteredSelected
                              ? "indeterminate"
                              : false
                        }
                        aria-label={t("page.plugins.select_all", {
                          defaultValue: "Select all plugins",
                        })}
                        onCheckedChange={toggleSelectAll}
                      />
                    </TableHead>
                  )}
                  <TableHead className="w-[44%]">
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
                  const meta = resolvePluginMeta(plugin);
                  const displayName = meta.name;
                  const version = getPluginVersion(plugin);
                  const publisher =
                    plugin.publisher ?? plugin.manifest?.publisher;
                  const sourceKey = getInstallSourceI18nKey(
                    plugin.install_source,
                  );
                  const updateInfo = updateMap.get(pid);
                  const primaryAction = plugin.manifest?.actions?.[0];
                  const isUpgrading = upgradingPluginId === pid;
                  const isRestoring = restoringPluginId === pid;
                  const runtimeStatus = plugin.incompatible_reason
                    ? "incompatible"
                    : (plugin.status ??
                      (plugin.enabled ? "running" : "stopped"));

                  return (
                    <TableRow key={pid} className="align-top">
                      {canWritePlugins && batchMode && (
                        <TableCell className="py-3.5">
                          <Checkbox
                            checked={selectedIds.has(pid)}
                            aria-label={t("page.plugins.select_plugin", {
                              defaultValue: "Select {{name}}",
                              name: displayName,
                            })}
                            onCheckedChange={() => toggleSelectRow(pid)}
                          />
                        </TableCell>
                      )}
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

                        {meta.description && (
                          <p className="text-xs text-muted-foreground line-clamp-2 max-w-2xl">
                            {meta.description}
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
                                <SuperAdminHint allowed={isSuperAdmin}>
                                  <button
                                    type="button"
                                    disabled={isRestoring || !isSuperAdmin}
                                    onClick={() => void handleRestore(plugin)}
                                    className="inline-flex items-center gap-1 font-medium underline cursor-pointer disabled:opacity-50"
                                  >
                                    <RotateCcw className="h-3 w-3" />
                                    {t("page.plugins.restore", {
                                      defaultValue: "Restore",
                                    })}
                                  </button>
                                </SuperAdminHint>
                              )}
                          </div>
                        )}

                        {canWritePlugins &&
                          plugin.status === "pending_reapproval" && (
                            // A staged upgrade keeps the old version running until a
                            // super admin approves the enlarged permissions here.
                            <div className="flex flex-wrap items-center gap-2 rounded-md border border-[var(--um-warning-border)] bg-[var(--um-warning-bg,transparent)] px-2.5 py-1.5 text-xs text-[var(--um-warning-text)]">
                              <ShieldAlert className="h-3.5 w-3.5 shrink-0" />
                              <span className="flex-1 min-w-0">
                                {t("page.plugins.permission_diff_title", {
                                  defaultValue:
                                    "Expanded permissions require re-approval",
                                })}
                              </span>
                              <SuperAdminHint allowed={isSuperAdmin}>
                                <button
                                  type="button"
                                  disabled={isRestoring || !isSuperAdmin}
                                  onClick={() => void handleRestore(plugin)}
                                  className="inline-flex items-center gap-1 font-medium underline cursor-pointer disabled:opacity-50"
                                >
                                  {t("page.plugins.reapprove_restore", {
                                    defaultValue: "Approve & Restore",
                                  })}
                                </button>
                              </SuperAdminHint>
                            </div>
                          )}

                        {canWritePlugins && (
                          <div className="flex flex-wrap items-center gap-2 pt-0.5 text-xs text-muted-foreground">
                            {/* Disabling stays a plain plugins:write action. */}
                            <SuperAdminHint
                              allowed={isSuperAdmin || Boolean(plugin.enabled)}
                            >
                              <button
                                type="button"
                                disabled={!isSuperAdmin && !plugin.enabled}
                                onClick={() => void handleToggleEnable(plugin)}
                                className="hover:text-foreground hover:underline cursor-pointer disabled:cursor-not-allowed disabled:opacity-50"
                              >
                                {plugin.enabled
                                  ? t("page.plugins.action_disable", {
                                      defaultValue: "Disable",
                                    })
                                  : t("page.plugins.action_enable", {
                                      defaultValue: "Enable",
                                    })}
                              </button>
                            </SuperAdminHint>
                            <span aria-hidden="true">|</span>
                            <SuperAdminHint allowed={isSuperAdmin}>
                              <button
                                type="button"
                                disabled={!isSuperAdmin}
                                onClick={() => {
                                  setPurgeData(false);
                                  setUninstallTarget(plugin);
                                }}
                                className="text-destructive hover:underline cursor-pointer disabled:cursor-not-allowed disabled:opacity-50"
                              >
                                {t("page.plugins.action_delete", {
                                  defaultValue: "Delete",
                                })}
                              </button>
                            </SuperAdminHint>
                          </div>
                        )}
                      </TableCell>

                      <TableCell className="py-3.5">
                        <Badge variant={getRuntimeStatusVariant(runtimeStatus)}>
                          {t(`page.plugins.status_${runtimeStatus}`, {
                            defaultValue: runtimeStatus,
                          })}
                        </Badge>
                      </TableCell>

                      <TableCell className="py-3.5">
                        <SuperAdminHint allowed={isSuperAdmin}>
                          <Switch
                            checked={Boolean(plugin.auto_update)}
                            disabled={
                              !canWritePlugins ||
                              !isSuperAdmin ||
                              togglingAutoUpdateId === pid
                            }
                            aria-label={t(
                              "page.open_platform.plugins.auto_update",
                            )}
                            onCheckedChange={(checked) =>
                              void handleToggleAutoUpdate(plugin, checked)
                            }
                          />
                        </SuperAdminHint>
                      </TableCell>

                      <TableCell className="py-3.5 text-right">
                        <div className="inline-flex flex-wrap items-center justify-end gap-2">
                          {primaryAction && canWritePlugins && (
                            <Button
                              size="sm"
                              variant={getActionButtonVariant(
                                primaryAction.kind,
                              )}
                              disabled={
                                !plugin.enabled ||
                                runningActionKey ===
                                  `${pid}:${primaryAction.id}`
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
        </div>
      )}

      <ExtensionInstallDialog
        open={uploadOpen}
        onOpenChange={setUploadOpen}
        mode="upload"
        onSuccess={() => refreshAfterMutation()}
      />

      {/* Safe Uninstall Confirmation Dialog */}
      <Dialog
        open={Boolean(uninstallTarget)}
        onOpenChange={(open) => {
          if (!open) {
            setUninstallTarget(null);
            setPurgeData(false);
          }
        }}
      >
        <DialogContent className="max-w-md">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              <Trash2 className="h-4 w-4 text-destructive" />
              {t("page.plugins.uninstall_dialog_title", {
                defaultValue: "Uninstall {{name}}",
                name: uninstallTarget
                  ? resolvePluginMeta(uninstallTarget).name
                  : "",
              })}
            </DialogTitle>
            <DialogDescription>
              {t("page.plugins.uninstall_preserve_notice", {
                defaultValue:
                  "Saved configuration, secrets, and user data are preserved by default (recoverable on reinstall).",
              })}
            </DialogDescription>
          </DialogHeader>
          <div className="space-y-3 text-xs">
            <label className="flex items-start gap-2.5 rounded-md border border-destructive/30 bg-destructive/5 p-3 cursor-pointer">
              <Checkbox
                checked={purgeData}
                onCheckedChange={(c) => setPurgeData(Boolean(c))}
              />
              <span className="text-destructive font-medium leading-relaxed">
                {t("page.plugins.uninstall_purge_data_label", {
                  defaultValue:
                    "Also permanently delete all configuration and user data (including secrets, bindings, and KV data; irreversible)",
                })}
              </span>
            </label>
          </div>
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              onClick={() => {
                setUninstallTarget(null);
                setPurgeData(false);
              }}
            >
              {t("action.cancel", { defaultValue: "Cancel" })}
            </Button>
            <Button
              type="button"
              variant="destructive"
              onClick={() => {
                if (!uninstallTarget) return;
                const target = uninstallTarget;
                const shouldPurge = purgeData;
                setUninstallTarget(null);
                setPurgeData(false);
                setStepUpAction({
                  kind: "uninstall",
                  plugin: target,
                  purgeData: shouldPurge,
                });
              }}
            >
              {t("page.plugins.uninstall_confirm_btn", {
                defaultValue: "Confirm Uninstall",
              })}
            </Button>
          </DialogFooter>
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
                name: approvalPlugin
                  ? resolvePluginMeta(approvalPlugin).name
                  : "",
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

      <ReapprovalDialog
        plugin={reapprovalPlugin}
        busy={restoringPluginId !== null}
        onCancel={() => setReapprovalPlugin(null)}
        onConfirm={(target) => {
          // Close first: the Step-Up dialog must not stack on this one.
          setReapprovalPlugin(null);
          void runRestore(target, true);
        }}
      />

      <StepUpDialog
        open={Boolean(stepUpAction)}
        onOpenChange={(open) => {
          if (!open) setStepUpAction(null);
        }}
        onVerified={(token) => {
          void handleStepUpVerified(token);
        }}
      />
      {stepUpDialog}
    </div>
  );
}
