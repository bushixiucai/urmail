import {
  FormEvent,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { useQueryClient } from "@tanstack/react-query";
import { Link, useParams, useSearchParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import {
  AlertTriangle,
  ArrowUpCircle,
  ChevronRight,
  Eye,
  History,
  Info,
  Play,
  RefreshCw,
  RotateCcw,
  Save,
  Settings2,
  ShieldCheck,
} from "lucide-react";
import { useOptionalAuth } from "@/app/auth-context";
import {
  InlineAlert,
  PageHeader,
  SettingsShell,
  type SettingsShellItem,
} from "@/components/console";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { resolveLocalizedExtensionMeta } from "@/lib/extension-meta";
import { formatH23DateTime } from "@/lib/format-h23";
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
import { JsonSchemaForm } from "@/features/openplatform/json-schema-form";
import { PluginVisibilityPanel } from "@/features/openplatform/plugin-visibility-panel";
import { StepUpDialog } from "@/features/openplatform/step-up-dialog";
import {
  isStepUpCancelled,
  useStepUpRetry,
} from "@/features/openplatform/use-step-up-retry";
import {
  authorizePluginESM,
  disablePlugin,
  enablePlugin,
  getPluginConfig,
  invalidateConsolePluginQueries,
  listCatalogUpdates,
  listDomains,
  listPluginPackages,
  listPlugins,
  restorePlugin,
  rollbackPlugin,
  runPluginAction,
  savePluginConfig,
  setPluginAutoUpdate,
  setPluginDomainScope,
  upgradePluginFromCatalog,
} from "./api";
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
  type DomainItem,
  type ExtendedPluginRecord,
  type PluginActionManifest,
  type PluginPackageVersion,
} from "./types";

type DetailTab =
  "overview" | "settings" | "access" | "permissions" | "versions";

type StepUpAction =
  | {
      kind: "approve";
      approvedScopes: string[];
      approvedHosts: string[];
    }
  | { kind: "enable" }
  | { kind: "upgrade" }
  | { kind: "esm_auth"; authorized: boolean };

export function PluginDetailPage() {
  const { pluginId, id } = useParams<{ pluginId?: string; id?: string }>();
  const rawId = pluginId ?? id;
  const pluginIdParam = rawId ? decodeURIComponent(rawId) : "";
  const [searchParams, setSearchParams] = useSearchParams();
  const { t, i18n } = useTranslation();
  const queryClient = useQueryClient();
  const errorMessage = useApiErrorMessage();
  const errorMessageRef = useRef(errorMessage);
  errorMessageRef.current = errorMessage;

  const auth = useOptionalAuth();
  const canWritePlugins = auth ? auth.hasPermission("plugins:write") : true;
  const isSuperAdmin = auth ? Boolean(auth.isSuperAdmin) : false;
  // enable / approve / auto-update / domain-scope / rollback / restore are
  // super-admin-only on the backend (403 FORBIDDEN for other admins).
  const canManageLifecycle = usePluginSuperAdmin();
  const lifecycleErrorMessage = usePluginLifecycleErrorMessage();
  const { withStepUp, stepUpDialog } = useStepUpRetry();

  const [plugin, setPlugin] = useState<ExtendedPluginRecord | null>(null);
  const [catalogUpdate, setCatalogUpdate] =
    useState<CatalogUpdateRecord | null>(null);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string | null>(null);

  // Settings tab state
  const [configDraft, setConfigDraft] = useState<Record<string, unknown>>({});
  const [configSecrets, setConfigSecrets] = useState<Record<string, boolean>>(
    {},
  );
  const [configDecryptionReset, setConfigDecryptionReset] = useState(false);
  const [configLoadError, setConfigLoadError] = useState<string | null>(null);
  const [savingConfig, setSavingConfig] = useState(false);
  const [runningActionId, setRunningActionId] = useState<string | null>(null);

  // Access / domain scope state
  const [domains, setDomains] = useState<DomainItem[]>([]);
  const [domainScope, setDomainScope] = useState<"all" | "selected">("all");
  const [selectedDomainIds, setSelectedDomainIds] = useState<number[]>([]);
  const [savingDomainScope, setSavingDomainScope] = useState(false);

  // Versions tab state
  const [packages, setPackages] = useState<PluginPackageVersion[]>([]);
  const [loadingPackages, setLoadingPackages] = useState(false);
  const [rollingBackVersion, setRollingBackVersion] = useState<string | null>(
    null,
  );
  const [upgrading, setUpgrading] = useState(false);
  const [restoring, setRestoring] = useState(false);
  const [esmAuthSaving, setEsmAuthSaving] = useState(false);

  // Approval & Step-Up
  const [approvalOpen, setApprovalOpen] = useState(false);
  const [approvalConfirmed, setApprovalConfirmed] = useState(false);
  const [stepUpAction, setStepUpAction] = useState<StepUpAction | null>(null);
  const [reapprovalOpen, setReapprovalOpen] = useState(false);

  const rawTab = searchParams.get("tab") as DetailTab | null;
  const activeTab: DetailTab =
    rawTab === "overview" ||
    rawTab === "settings" ||
    rawTab === "access" ||
    rawTab === "permissions" ||
    rawTab === "versions"
      ? rawTab
      : "overview";

  const handleTabChange = (next: DetailTab) => {
    setSearchParams(
      (prev) => {
        const p = new URLSearchParams(prev);
        p.set("tab", next);
        return p;
      },
      { replace: false },
    );
  };

  const loadPlugin = useCallback(async () => {
    if (!pluginIdParam) {
      setLoading(false);
      return;
    }
    setLoading(true);
    setLoadError(null);
    try {
      const [{ plugins }, updates] = await Promise.all([
        listPlugins(),
        listCatalogUpdates().catch(() => [] as CatalogUpdateRecord[]),
      ]);
      const found =
        plugins.find((p) => getPluginId(p) === pluginIdParam) ?? null;
      setPlugin(found);
      if (found) {
        setDomainScope(found.domain_scope === "selected" ? "selected" : "all");
        setSelectedDomainIds(found.domain_ids ?? []);
      }
      setCatalogUpdate(updates.find((u) => u.id === pluginIdParam) ?? null);
    } catch (err: unknown) {
      setLoadError(errorMessageRef.current(err));
    } finally {
      setLoading(false);
    }
  }, [pluginIdParam]);

  useEffect(() => {
    void loadPlugin();
  }, [loadPlugin]);

  useEffect(() => {
    if (!pluginIdParam || activeTab !== "settings") return;
    let cancelled = false;
    setConfigLoadError(null);
    setConfigDecryptionReset(false);
    getPluginConfig(pluginIdParam)
      .then((res) => {
        if (cancelled) return;
        setConfigDraft(res.config ?? plugin?.config ?? {});
        setConfigSecrets(res.configured_secrets ?? {});
        if (res.decryption_reset_required) {
          setConfigDecryptionReset(true);
        }
      })
      .catch((err: unknown) => {
        if (cancelled) return;
        setConfigLoadError(errorMessageRef.current(err));
      });
    return () => {
      cancelled = true;
    };
  }, [pluginIdParam, activeTab, plugin?.config]);

  useEffect(() => {
    if (activeTab !== "access") return;
    let cancelled = false;
    listDomains()
      .then((items) => {
        if (!cancelled) setDomains(items);
      })
      .catch(() => {
        if (!cancelled) setDomains([]);
      });
    return () => {
      cancelled = true;
    };
  }, [activeTab]);

  const loadPackages = useCallback(async () => {
    if (!pluginIdParam) return;
    setLoadingPackages(true);
    try {
      const list = await listPluginPackages(pluginIdParam);
      setPackages(list);
    } catch (err: unknown) {
      setPackages([]);
      toast.error(errorMessageRef.current(err));
    } finally {
      setLoadingPackages(false);
    }
  }, [pluginIdParam]);

  useEffect(() => {
    if (activeTab === "versions") {
      void loadPackages();
    }
  }, [activeTab, loadPackages]);

  const pluginMeta = useMemo(() => {
    if (!plugin) return null;
    const pid = getPluginId(plugin);
    return resolveLocalizedExtensionMeta(
      {
        id: pid,
        kind: "plugin",
        name: plugin.manifest?.name ?? getPluginName(plugin),
        description: plugin.manifest?.description,
        readme: plugin.manifest?.readme,
        i18n: plugin.manifest?.i18n,
      },
      i18n?.language ?? "en",
      t,
    );
  }, [plugin, i18n?.language, t]);

  const displayName = pluginMeta?.name ?? pluginIdParam;

  const refreshAfterMutation = useCallback(
    async (includePackages = false) => {
      await Promise.all([
        loadPlugin(),
        ...(includePackages ? [loadPackages()] : []),
        invalidateConsolePluginQueries(queryClient),
      ]);
    },
    [loadPlugin, loadPackages, queryClient],
  );

  const handleToggleEnable = async () => {
    if (!plugin) return;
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
      setApprovalConfirmed(false);
      setApprovalOpen(true);
      return;
    }
    setStepUpAction({ kind: "enable" });
  };

  const handleConfirmApproval = () => {
    if (!plugin || !approvalConfirmed) return;
    setApprovalOpen(false);
    setApprovalConfirmed(false);
    setStepUpAction({
      kind: "approve",
      approvedScopes: [
        ...(plugin.manifest?.scopes ?? []),
        ...(plugin.manifest?.delegated_scopes ?? []),
      ],
      approvedHosts: plugin.manifest?.allowed_hosts ?? [],
    });
  };

  const handleStepUpVerified = async (stepUpToken: string) => {
    if (!plugin || !stepUpAction) return;
    const action = stepUpAction;
    setStepUpAction(null);
    const pid = getPluginId(plugin);
    // A non-super admin gets 403 FORBIDDEN from every action here.
    const errorMessage = lifecycleErrorMessage;

    if (action.kind === "enable") {
      try {
        await enablePlugin(pid, stepUpToken);
        await refreshAfterMutation();
      } catch (err: unknown) {
        toast.error(errorMessage(err));
      }
    } else if (action.kind === "approve") {
      try {
        await enablePlugin(pid, stepUpToken, {
          approved_scopes: action.approvedScopes,
          approved_hosts: action.approvedHosts,
        });
        toast.success(t("page.open_platform.plugins.approve_succeeded"));
        await refreshAfterMutation();
      } catch (err: unknown) {
        toast.error(errorMessage(err));
      }
    } else if (action.kind === "upgrade") {
      setUpgrading(true);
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
        await refreshAfterMutation(true);
      } catch (err: unknown) {
        toast.error(errorMessage(err));
      } finally {
        setUpgrading(false);
      }
    } else if (action.kind === "esm_auth") {
      setEsmAuthSaving(true);
      try {
        await authorizePluginESM(pid, action.authorized, stepUpToken);
        toast.success(
          action.authorized
            ? t("page.plugins.esm_auth_granted", {
                defaultValue: "ESM extension execution authorized",
              })
            : t("page.plugins.esm_auth_revoked", {
                defaultValue: "ESM extension execution revoked",
              }),
        );
        await refreshAfterMutation();
      } catch (err: unknown) {
        toast.error(errorMessage(err));
      } finally {
        setEsmAuthSaving(false);
      }
    }
  };

  const handleToggleAutoUpdate = async (next: boolean) => {
    if (!plugin) return;
    const pid = getPluginId(plugin);
    try {
      await withStepUp((stepUpToken) =>
        setPluginAutoUpdate(pid, next, stepUpToken),
      );
      toast.success(t("page.open_platform.plugins.auto_update_saved"));
      await refreshAfterMutation();
    } catch (err: unknown) {
      if (!isStepUpCancelled(err)) toast.error(lifecycleErrorMessage(err));
    }
  };

  const handleRunAction = async (actionId: string) => {
    if (!plugin) return;
    const pid = getPluginId(plugin);
    setRunningActionId(actionId);
    try {
      const res = await runPluginAction(pid, actionId);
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
      if (isOk) toast.success(msg);
      else toast.error(msg);
    } catch (err: unknown) {
      toast.error(errorMessage(err));
    } finally {
      setRunningActionId(null);
    }
  };

  const handleSaveConfig = async (e: FormEvent) => {
    e.preventDefault();
    if (!plugin) return;
    setSavingConfig(true);
    try {
      await savePluginConfig(getPluginId(plugin), configDraft);
      toast.success(t("page.open_platform.plugins.config_saved"));
      await refreshAfterMutation();
    } catch (err: unknown) {
      toast.error(errorMessage(err));
    } finally {
      setSavingConfig(false);
    }
  };

  const handleSaveDomainScope = async () => {
    if (!plugin) return;
    setSavingDomainScope(true);
    try {
      await withStepUp((stepUpToken) =>
        setPluginDomainScope(
          getPluginId(plugin),
          domainScope,
          domainScope === "selected" ? selectedDomainIds : [],
          stepUpToken,
        ),
      );
      toast.success(t("page.open_platform.plugins.domain_scope_saved"));
      await refreshAfterMutation();
    } catch (err: unknown) {
      if (!isStepUpCancelled(err)) toast.error(lifecycleErrorMessage(err));
    } finally {
      setSavingDomainScope(false);
    }
  };

  const handleUpgrade = () => {
    if (!plugin) return;
    setStepUpAction({ kind: "upgrade" });
  };

  const handleRollback = async (version: string) => {
    if (!plugin) return;
    setRollingBackVersion(version);
    try {
      await withStepUp((stepUpToken) =>
        rollbackPlugin(getPluginId(plugin), version, stepUpToken),
      );
      toast.success(
        t("page.open_platform.plugins.rollback_succeeded", { version }),
      );
      await refreshAfterMutation(true);
    } catch (err: unknown) {
      if (!isStepUpCancelled(err)) toast.error(lifecycleErrorMessage(err));
    } finally {
      setRollingBackVersion(null);
    }
  };

  const runRestore = async (approveExpanded: boolean) => {
    if (!plugin) return;
    setRestoring(true);
    try {
      // Step-Up is only demanded for some plugins (re-approval, staged
      // upgrade, UI surface): let the backend decide and retry once.
      await withStepUp((stepUpToken) =>
        restorePlugin(getPluginId(plugin), { approveExpanded, stepUpToken }),
      );
      toast.success(t("page.open_platform.plugins.restore_succeeded"));
      await refreshAfterMutation();
    } catch (err: unknown) {
      if (isStepUpCancelled(err)) return;
      if (!approveExpanded && isReapprovalRequiredError(err)) {
        // The plugin asks for expanded permissions: make the admin confirm.
        setReapprovalOpen(true);
        return;
      }
      toast.error(lifecycleErrorMessage(err));
    } finally {
      setRestoring(false);
    }
  };

  const handleRestore = async () => {
    if (!plugin) return;
    if (plugin.permission_diff || plugin.status === "pending_reapproval") {
      setReapprovalOpen(true);
      return;
    }
    await runRestore(false);
  };

  const navItems: Array<SettingsShellItem<DetailTab>> = [
    {
      id: "overview",
      label: t("page.plugins.tab_overview", { defaultValue: "Overview" }),
      icon: Info,
    },
    {
      id: "settings",
      label: t("page.plugins.tab_settings", { defaultValue: "Settings" }),
      icon: Settings2,
    },
    {
      id: "access",
      label: t("page.plugins.tab_access", { defaultValue: "Access & Domains" }),
      icon: Eye,
    },
    {
      id: "permissions",
      label: t("page.plugins.tab_permissions", {
        defaultValue: "Permissions & Capabilities",
      }),
      icon: ShieldCheck,
    },
    {
      id: "versions",
      label: t("page.plugins.tab_versions", { defaultValue: "Versions" }),
      icon: History,
      badge: catalogUpdate ? (
        <Badge variant="default" className="text-[10px] px-1.5 py-0">
          1
        </Badge>
      ) : undefined,
    },
  ];

  if (loading && !plugin) {
    return (
      <div className="space-y-6">
        <Skeleton className="h-12 w-64" />
        <Skeleton className="h-72 w-full" />
      </div>
    );
  }

  if (loadError || !plugin) {
    return (
      <div className="space-y-4">
        <PageHeader
          title={displayName}
          backTo="/console/plugins"
          backLabel={t("nav.plugins", { defaultValue: "Plugins" })}
        />
        <InlineAlert
          variant="destructive"
          title={t("common.load_failed", { defaultValue: "Failed to load" })}
          message={
            loadError ??
            t("page.plugins.not_found", { defaultValue: "Plugin not found." })
          }
          action={
            <Button
              size="sm"
              variant="outline"
              onClick={() => void loadPlugin()}
            >
              <RefreshCw className="h-3.5 w-3.5 mr-1" />
              {t("action.retry", { defaultValue: "Retry" })}
            </Button>
          }
        />
      </div>
    );
  }

  const pid = getPluginId(plugin);
  const version = getPluginVersion(plugin);
  const runtimeStatus = plugin.incompatible_reason
    ? "incompatible"
    : (plugin.status ?? (plugin.enabled ? "running" : "stopped"));

  return (
    <div className="space-y-6">
      <div className="space-y-2">
        <nav
          aria-label="Breadcrumb"
          className="flex items-center gap-1.5 text-xs text-muted-foreground"
        >
          <Link to="/console/plugins" className="hover:text-foreground">
            {t("nav.plugins", { defaultValue: "Plugins" })}
          </Link>
          <ChevronRight className="h-3.5 w-3.5" />
          <span className="text-foreground font-medium truncate">
            {displayName}
          </span>
        </nav>

        <PageHeader
          title={displayName}
          description={pluginMeta?.description}
          badge={
            <div className="flex items-center gap-2">
              <Badge variant={getRuntimeStatusVariant(runtimeStatus)}>
                {t(`page.plugins.status_${runtimeStatus}`, {
                  defaultValue: runtimeStatus,
                })}
              </Badge>
              <span className="font-mono text-xs text-muted-foreground">
                v{version}
              </span>
              {(() => {
                const sourceKey = getInstallSourceI18nKey(
                  plugin.install_source,
                );
                return sourceKey ? (
                  <Badge
                    variant="outline"
                    className="text-[11px] font-normal text-muted-foreground"
                  >
                    {t(sourceKey)}
                  </Badge>
                ) : null;
              })()}
              {plugin.esm_authorized && (
                <Badge
                  variant="secondary"
                  className="text-[11px] font-normal"
                  data-testid="plugin-esm-authorized-badge"
                >
                  {t("page.plugins.esm_authorized_badge", {
                    defaultValue: "ESM Authorized",
                  })}
                </Badge>
              )}
            </div>
          }
        />
      </div>

      <SettingsShell
        items={navItems}
        value={activeTab}
        onChange={handleTabChange}
        wide
        ariaLabel={t("page.plugins.detail_tabs_aria", {
          defaultValue: "Plugin detail sections",
        })}
      >
        {activeTab === "overview" && (
          <div className="space-y-6">
            {plugin.last_error && (
              <InlineAlert
                variant="destructive"
                title={t("page.plugins.runtime_error", {
                  defaultValue: "Runtime Error",
                })}
                message={plugin.last_error}
              />
            )}

            {plugin.incompatible_reason && (
              <InlineAlert
                variant="warning"
                title={t("page.plugins.incompatible_inline", {
                  defaultValue: "Incompatible with current core version.",
                })}
                message={
                  plugin.incompatible_reason.failed_contracts
                    ?.map(
                      (fc) =>
                        `${fc.kind} ${fc.id}: required ${fc.required}, actual ${fc.actual}`,
                    )
                    .join("; ") ?? ""
                }
                action={
                  plugin.was_enabled_before_incompat && canWritePlugins ? (
                    <SuperAdminHint allowed={canManageLifecycle}>
                      <Button
                        size="sm"
                        variant="outline"
                        disabled={restoring || !canManageLifecycle}
                        onClick={() => void handleRestore()}
                      >
                        <RotateCcw className="h-3.5 w-3.5 mr-1.5" />
                        {t("page.plugins.restore", { defaultValue: "Restore" })}
                      </Button>
                    </SuperAdminHint>
                  ) : undefined
                }
              />
            )}

            <section className="rounded-lg border border-border bg-card p-5 space-y-4">
              <h3 className="text-sm font-semibold">
                {t("page.plugins.metadata_title", {
                  defaultValue: "Package Details",
                })}
              </h3>
              <dl className="grid grid-cols-1 sm:grid-cols-2 gap-x-6 gap-y-3 text-xs">
                <div>
                  <dt className="text-muted-foreground">
                    {t("page.plugins.plugin_id", { defaultValue: "Plugin ID" })}
                  </dt>
                  <dd className="font-mono mt-0.5">{pid}</dd>
                </div>
                <div>
                  <dt className="text-muted-foreground">
                    {t("page.open_platform.plugins.active_version")}
                  </dt>
                  <dd className="font-mono mt-0.5">v{version}</dd>
                </div>
                <div>
                  <dt className="text-muted-foreground">
                    {t("page.plugins.publisher", { defaultValue: "Publisher" })}
                  </dt>
                  <dd className="mt-0.5 flex items-center gap-1.5">
                    <span>
                      {plugin.publisher ?? plugin.manifest?.publisher ?? "-"}
                    </span>
                    {plugin.approved_by_operator && (
                      <Badge variant="success" className="text-[10px]">
                        {t("page.plugins.approved", {
                          defaultValue: "Approved",
                        })}
                      </Badge>
                    )}
                  </dd>
                </div>
                <div>
                  <dt className="text-muted-foreground">
                    {t("page.plugins.digest", { defaultValue: "Image Digest" })}
                  </dt>
                  <dd className="font-mono truncate mt-0.5">
                    {plugin.image_digest ?? "-"}
                  </dd>
                </div>
              </dl>
            </section>

            {pluginMeta?.readme && (
              <section className="rounded-lg border border-border bg-card p-5 space-y-3">
                <h3 className="text-sm font-semibold">
                  {t("page.plugins.readme", { defaultValue: "README" })}
                </h3>
                <div className="text-xs text-foreground whitespace-pre-wrap leading-relaxed">
                  {pluginMeta.readme}
                </div>
              </section>
            )}

            <section className="rounded-lg border border-border bg-card p-5 space-y-4">
              <h3 className="text-sm font-semibold">
                {t("page.plugins.controls_title", {
                  defaultValue: "Runtime Controls",
                })}
              </h3>
              <div className="flex items-center justify-between gap-4 py-1">
                <div className="space-y-0.5">
                  <div className="text-xs font-medium">
                    {t("page.plugins.enabled_label", {
                      defaultValue: "Enable Plugin",
                    })}
                  </div>
                  <p className="text-xs text-muted-foreground">
                    {t("page.plugins.enabled_desc", {
                      defaultValue:
                        "Run this plugin in the WASM host and expose its slots and hooks.",
                    })}
                  </p>
                </div>
                {/* Disabling stays a plain plugins:write action. */}
                <SuperAdminHint allowed={canManageLifecycle || plugin.enabled}>
                  <Switch
                    checked={Boolean(plugin.enabled)}
                    disabled={
                      !canWritePlugins ||
                      (!canManageLifecycle && !plugin.enabled)
                    }
                    onCheckedChange={() => void handleToggleEnable()}
                  />
                </SuperAdminHint>
              </div>

              <div className="flex items-center justify-between gap-4 border-t border-border pt-3">
                <div className="space-y-0.5">
                  <div className="text-xs font-medium">
                    {t("page.open_platform.plugins.auto_update")}
                  </div>
                  <p className="text-xs text-muted-foreground">
                    {t("page.plugins.auto_update_desc", {
                      defaultValue:
                        "Automatically install compatible updates from trusted catalog sources.",
                    })}
                  </p>
                </div>
                <SuperAdminHint allowed={canManageLifecycle}>
                  <Switch
                    checked={Boolean(plugin.auto_update)}
                    disabled={!canWritePlugins || !canManageLifecycle}
                    onCheckedChange={(c) => void handleToggleAutoUpdate(c)}
                  />
                </SuperAdminHint>
              </div>

              {(plugin.manifest?.actions?.length ?? 0) > 0 &&
                canWritePlugins && (
                  <div className="border-t border-border pt-3 space-y-2">
                    <div className="text-xs font-medium">
                      {t("page.plugins.quick_actions", {
                        defaultValue: "Quick Actions",
                      })}
                    </div>
                    <div className="flex flex-wrap gap-2">
                      {plugin.manifest?.actions?.map(
                        (action: PluginActionManifest) => (
                          <Button
                            key={action.id}
                            size="sm"
                            variant={getActionButtonVariant(action.kind)}
                            disabled={
                              !plugin.enabled || runningActionId === action.id
                            }
                            onClick={() => void handleRunAction(action.id)}
                          >
                            <Play className="h-3.5 w-3.5 mr-1.5" />
                            {t(action.label_key, { defaultValue: action.id })}
                          </Button>
                        ),
                      )}
                    </div>
                  </div>
                )}
            </section>
          </div>
        )}

        {activeTab === "settings" && (
          <div className="space-y-6">
            {configLoadError && (
              <InlineAlert
                variant="destructive"
                title={t("page.open_platform.plugins.config_load_error")}
                message={configLoadError}
              />
            )}
            {configDecryptionReset && (
              <InlineAlert
                variant="warning"
                title={t("page.plugins.decryption_reset_title", {
                  defaultValue: "Secrets need re-entry",
                })}
                message={t("page.plugins.decryption_reset_desc", {
                  defaultValue:
                    "Existing encrypted secret fields could not be decrypted and must be re-entered.",
                })}
              />
            )}

            <form onSubmit={handleSaveConfig} className="space-y-4">
              <JsonSchemaForm
                schema={plugin.manifest?.config_schema}
                value={configDraft}
                configuredFields={configSecrets}
                i18nPrefix={`plugin.${pid}.config`}
                onChange={setConfigDraft}
                onAction={(actionId) => void handleRunAction(actionId)}
                runningActionId={runningActionId}
              />

              {canWritePlugins && (
                <div className="sticky bottom-0 z-10 flex items-center justify-end gap-2 rounded-lg border border-border bg-background/95 px-4 py-3 backdrop-blur">
                  <Button type="submit" disabled={savingConfig}>
                    <Save className="h-4 w-4 mr-1.5" />
                    {savingConfig
                      ? t("common.saving", { defaultValue: "Saving…" })
                      : t("action.save", { defaultValue: "Save Settings" })}
                  </Button>
                </div>
              )}
            </form>
          </div>
        )}

        {activeTab === "access" && (
          <div className="space-y-6">
            <PluginVisibilityPanel
              pluginId={pid}
              pluginName={displayName}
              canWrite={canWritePlugins}
            />

            <section className="rounded-lg border border-border bg-card p-5 space-y-4">
              <div className="space-y-1">
                <h3 className="text-sm font-semibold">
                  {t("page.plugins.domain_scope_title", {
                    defaultValue: "Domain Scope",
                  })}
                </h3>
                <p className="text-xs text-muted-foreground">
                  {t("page.plugins.domain_scope_desc", {
                    defaultValue:
                      "Restrict which mail domains this plugin can operate on.",
                  })}
                </p>
              </div>

              <div className="flex flex-wrap gap-3">
                <label className="inline-flex items-center gap-2 text-xs cursor-pointer">
                  <input
                    type="radio"
                    name="domain-scope-mode"
                    checked={domainScope === "all"}
                    onChange={() => setDomainScope("all")}
                    disabled={!canWritePlugins}
                  />
                  <span>
                    {t("page.plugins.domain_scope_all", {
                      defaultValue: "All domains",
                    })}
                  </span>
                </label>
                <label className="inline-flex items-center gap-2 text-xs cursor-pointer">
                  <input
                    type="radio"
                    name="domain-scope-mode"
                    checked={domainScope === "selected"}
                    onChange={() => setDomainScope("selected")}
                    disabled={!canWritePlugins}
                  />
                  <span>
                    {t("page.plugins.domain_scope_selected", {
                      defaultValue: "Selected domains only",
                    })}
                  </span>
                </label>
              </div>

              {domainScope === "selected" && (
                <div className="grid grid-cols-1 sm:grid-cols-2 gap-2 rounded-md border border-border p-3 max-h-60 overflow-y-auto">
                  {domains.length === 0 ? (
                    <p className="text-xs text-muted-foreground">
                      {t("page.plugins.no_domains", {
                        defaultValue: "No domains available.",
                      })}
                    </p>
                  ) : (
                    domains.map((d) => {
                      const label = d.name || d.domain || `#${d.id}`;
                      const checked = selectedDomainIds.includes(d.id);
                      return (
                        <label
                          key={d.id}
                          className="flex items-center gap-2 text-xs cursor-pointer"
                        >
                          <Checkbox
                            checked={checked}
                            disabled={!canWritePlugins}
                            onCheckedChange={(next) => {
                              setSelectedDomainIds((prev) =>
                                next
                                  ? [...prev, d.id]
                                  : prev.filter((x) => x !== d.id),
                              );
                            }}
                          />
                          <span className="truncate">{label}</span>
                        </label>
                      );
                    })
                  )}
                </div>
              )}

              {canWritePlugins && (
                <div className="flex justify-end">
                  <SuperAdminHint allowed={canManageLifecycle}>
                    <Button
                      type="button"
                      size="sm"
                      disabled={savingDomainScope || !canManageLifecycle}
                      onClick={() => void handleSaveDomainScope()}
                    >
                      <Save className="h-3.5 w-3.5 mr-1.5" />
                      {savingDomainScope
                        ? t("common.saving", { defaultValue: "Saving…" })
                        : t("page.plugins.save_domain_scope", {
                            defaultValue: "Save Domain Scope",
                          })}
                    </Button>
                  </SuperAdminHint>
                </div>
              )}
            </section>
          </div>
        )}

        {activeTab === "permissions" && (
          <div className="space-y-4">
            <section className="rounded-lg border border-border bg-card p-4 flex items-center justify-between gap-4">
              <div className="space-y-1">
                <div className="flex items-center gap-2">
                  <h4 className="text-xs font-semibold text-foreground">
                    {t("page.plugins.esm_auth_title", {
                      defaultValue: "ESM Runtime Authorization",
                    })}
                  </h4>
                  <Badge
                    variant={plugin.esm_authorized ? "success" : "secondary"}
                    className="text-[10px]"
                  >
                    {plugin.esm_authorized
                      ? t("page.plugins.esm_auth_enabled", {
                          defaultValue: "Authorized",
                        })
                      : t("page.plugins.esm_auth_disabled", {
                          defaultValue: "Not Authorized",
                        })}
                  </Badge>
                </div>
                <p className="text-xs text-muted-foreground">
                  {t("page.plugins.esm_auth_desc", {
                    defaultValue:
                      "Allow this plugin to serve first-party/signed ESM UI extensions. Requires Super Admin Step-Up verification.",
                  })}
                </p>
              </div>
              <Switch
                checked={Boolean(plugin.esm_authorized)}
                disabled={!isSuperAdmin || esmAuthSaving}
                onCheckedChange={(next) =>
                  setStepUpAction({ kind: "esm_auth", authorized: next })
                }
                aria-label={t("page.plugins.esm_auth_aria", {
                  defaultValue: "Toggle ESM authorization",
                })}
                data-testid="plugin-esm-auth-switch"
              />
            </section>
            <PermissionTagGroup
              title={t("page.plugins.approved_scopes", {
                defaultValue: "Approved Platform Scopes",
              })}
              items={plugin.approved_scopes ?? plugin.manifest?.scopes ?? []}
              mono
            />
            <PermissionTagGroup
              title={t("page.plugins.delegated_scopes", {
                defaultValue: "Delegated Mailbox Scopes",
              })}
              items={plugin.manifest?.delegated_scopes ?? []}
              mono
            />
            <PermissionTagGroup
              title={t("page.open_platform.plugins.allowed_hosts")}
              items={
                plugin.approved_hosts ?? plugin.manifest?.allowed_hosts ?? []
              }
              mono
            />
            <PermissionTagGroup
              title={t("page.plugins.host_capabilities", {
                defaultValue: "Host Capabilities",
              })}
              items={
                plugin.approved_host_capabilities ??
                plugin.manifest?.host_capabilities ??
                []
              }
              mono
            />
            <PermissionTagGroup
              title={t("page.plugins.declared_hooks", {
                defaultValue: "Declared Hooks",
              })}
              items={(plugin.manifest?.hooks ?? []).map((h) =>
                typeof h === "string" ? h : `${h.stage ?? ""}:${h.name ?? ""}`,
              )}
              mono
            />
            <PermissionTagGroup
              title={t("page.plugins.provided_capabilities", {
                defaultValue: "Capabilities Provided",
              })}
              items={
                plugin.manifest?.provides_capabilities ??
                plugin.manifest?.capabilities ??
                []
              }
              mono
            />
          </div>
        )}

        {activeTab === "versions" && (
          <div className="space-y-6">
            {catalogUpdate && (
              <InlineAlert
                variant="info"
                title={t("page.plugins.update_available_inline", {
                  defaultValue: "Version {{version}} is available.",
                  version: catalogUpdate.release.version,
                })}
                message={`${t("page.plugins.source", { defaultValue: "Source" })}: ${catalogUpdate.source_name}`}
                action={
                  canWritePlugins ? (
                    <Button
                      size="sm"
                      disabled={upgrading}
                      onClick={() => void handleUpgrade()}
                    >
                      <ArrowUpCircle className="h-3.5 w-3.5 mr-1.5" />
                      {upgrading
                        ? t("page.plugins.updating", {
                            defaultValue: "Updating…",
                          })
                        : t("page.plugins.upgrade", {
                            defaultValue: "Upgrade",
                          })}
                    </Button>
                  ) : undefined
                }
              />
            )}

            {(plugin.permission_diff ||
              plugin.status === "pending_reapproval") && (
              <InlineAlert
                variant="warning"
                title={t("page.plugins.permission_diff_title", {
                  defaultValue: "Expanded permissions require re-approval",
                })}
                message={[
                  ...(plugin.permission_diff?.added_scopes ?? []),
                  ...(plugin.permission_diff?.added_delegated_scopes ?? []),
                  ...(plugin.permission_diff?.added_host_capabilities ?? []),
                  ...(plugin.permission_diff?.added_allowed_hosts ?? []),
                  ...(plugin.permission_diff?.elevated_hooks ?? []),
                ].join(", ")}
                action={
                  canWritePlugins ? (
                    <SuperAdminHint allowed={canManageLifecycle}>
                      <Button
                        size="sm"
                        variant="outline"
                        disabled={restoring || !canManageLifecycle}
                        onClick={() => void handleRestore()}
                      >
                        {t("page.plugins.reapprove_restore", {
                          defaultValue: "Approve & Restore",
                        })}
                      </Button>
                    </SuperAdminHint>
                  ) : undefined
                }
              />
            )}

            <div className="rounded-lg border border-border bg-card overflow-hidden">
              <div className="flex items-center justify-between px-4 py-3 border-b border-border">
                <h3 className="text-sm font-semibold">
                  {t("page.plugins.version_history", {
                    defaultValue: "Version History",
                  })}
                </h3>
                <Button
                  type="button"
                  size="sm"
                  variant="ghost"
                  onClick={() => void loadPackages()}
                  disabled={loadingPackages}
                >
                  <RefreshCw className="h-3.5 w-3.5 mr-1" />
                  {t("action.refresh", { defaultValue: "Refresh" })}
                </Button>
              </div>
              {loadingPackages ? (
                <div className="p-4 space-y-2">
                  <Skeleton className="h-8 w-full" />
                  <Skeleton className="h-8 w-full" />
                </div>
              ) : packages.length === 0 ? (
                <div className="p-6 text-center text-xs text-muted-foreground">
                  {t("page.plugins.no_versions", {
                    defaultValue: "No archived package versions found.",
                  })}
                </div>
              ) : (
                <Table>
                  <TableHeader>
                    <TableRow>
                      <TableHead>
                        {t("page.plugins.version", { defaultValue: "Version" })}
                      </TableHead>
                      <TableHead>
                        {t("page.plugins.digest", { defaultValue: "Digest" })}
                      </TableHead>
                      <TableHead>
                        {t("page.plugins.installed_at", {
                          defaultValue: "Installed",
                        })}
                      </TableHead>
                      <TableHead className="text-right">
                        {t("page.open_platform.plugins.actions")}
                      </TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {packages.map((pkg) => {
                      const isCurrent = pkg.version === version;
                      return (
                        <TableRow key={`${pkg.version}-${pkg.digest}`}>
                          <TableCell className="font-mono text-xs">
                            v{pkg.version}
                            {isCurrent && (
                              <Badge
                                variant="success"
                                className="ml-2 text-[10px]"
                              >
                                {t("page.plugins.current", {
                                  defaultValue: "Current",
                                })}
                              </Badge>
                            )}
                          </TableCell>
                          <TableCell className="font-mono text-xs text-muted-foreground max-w-[200px] truncate">
                            {pkg.digest}
                          </TableCell>
                          <TableCell className="text-xs text-muted-foreground">
                            {formatH23DateTime(pkg.installed_at)}
                          </TableCell>
                          <TableCell className="text-right">
                            {!isCurrent && canWritePlugins && (
                              <SuperAdminHint allowed={canManageLifecycle}>
                                <Button
                                  size="sm"
                                  variant="outline"
                                  disabled={
                                    rollingBackVersion === pkg.version ||
                                    !canManageLifecycle
                                  }
                                  onClick={() =>
                                    void handleRollback(pkg.version)
                                  }
                                >
                                  <RotateCcw className="h-3.5 w-3.5 mr-1" />
                                  {rollingBackVersion === pkg.version
                                    ? t("page.plugins.rolling_back", {
                                        defaultValue: "Rolling back…",
                                      })
                                    : t("page.plugins.rollback", {
                                        defaultValue: "Rollback",
                                      })}
                                </Button>
                              </SuperAdminHint>
                            )}
                          </TableCell>
                        </TableRow>
                      );
                    })}
                  </TableBody>
                </Table>
              )}
            </div>
          </div>
        )}
      </SettingsShell>

      <Dialog open={approvalOpen} onOpenChange={setApprovalOpen}>
        <DialogContent className="max-w-lg">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              <AlertTriangle className="h-4 w-4 text-primary" />
              {t("page.open_platform.plugins.approval_title", {
                name: displayName,
              })}
            </DialogTitle>
            <DialogDescription>
              {t("page.open_platform.plugins.approval_desc")}
            </DialogDescription>
          </DialogHeader>
          <div className="space-y-3 text-xs">
            {getHighRiskScopes(
              plugin.manifest?.scopes,
              plugin.manifest?.delegated_scopes,
              plugin.high_risk_scopes,
            ).length > 0 && (
              <InlineAlert
                variant="warning"
                title={t("page.plugins.high_risk_scopes", {
                  defaultValue: "High-risk scopes requested",
                })}
                message={getHighRiskScopes(
                  plugin.manifest?.scopes,
                  plugin.manifest?.delegated_scopes,
                  plugin.high_risk_scopes,
                ).join(", ")}
              />
            )}
            <label className="flex items-start gap-2 pt-1 cursor-pointer">
              <Checkbox
                checked={approvalConfirmed}
                onCheckedChange={(c) => setApprovalConfirmed(Boolean(c))}
              />
              <span>{t("page.open_platform.plugins.approval_confirm")}</span>
            </label>
          </div>
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              onClick={() => setApprovalOpen(false)}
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
        plugin={reapprovalOpen ? plugin : null}
        busy={restoring}
        onCancel={() => setReapprovalOpen(false)}
        onConfirm={() => {
          // Close first: the Step-Up dialog must not stack on this one.
          setReapprovalOpen(false);
          void runRestore(true);
        }}
      />

      {stepUpDialog}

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

function PermissionTagGroup({
  title,
  items,
  mono,
}: {
  title: string;
  items: string[];
  mono?: boolean;
}) {
  const { t } = useTranslation();
  return (
    <section className="rounded-lg border border-border bg-card p-4 space-y-2">
      <h4 className="text-xs font-semibold text-foreground">{title}</h4>
      {items.length === 0 ? (
        <p className="text-xs text-muted-foreground">
          {t("common.none", { defaultValue: "None" })}
        </p>
      ) : (
        <div className="flex flex-wrap gap-1.5">
          {items.map((item) => (
            <Badge
              key={item}
              variant="secondary"
              className={mono ? "font-mono text-[11px]" : "text-[11px]"}
            >
              {item}
            </Badge>
          ))}
        </div>
      )}
    </section>
  );
}
