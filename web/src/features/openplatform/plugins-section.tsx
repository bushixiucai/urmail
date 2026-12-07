import {
  FormEvent,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { useTranslation } from "react-i18next";
import {
  AlertTriangle,
  Blocks,
  CheckCircle2,
  History,
  Play,
  RefreshCw,
  RotateCcw,
  Settings2,
  ShieldAlert,
  Trash2,
  Upload,
} from "lucide-react";
import { useOptionalAuth } from "@/app/auth-context";
import { ApiRequestError, request } from "@/lib/api/client";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { formatH23DateTime } from "@/lib/format-h23";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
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
import { toast } from "@/components/ui/toast";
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
import { JsonSchemaForm } from "./json-schema-form";
import { StepUpDialog } from "./step-up-dialog";
import type {
  FailedContract,
  HookStageSafeMode,
  PluginActionManifest,
  PluginActionResult,
  PluginPackageVersion,
  PluginRecord,
  UpgradePreflightReport,
} from "./types";

const KNOWN_HIGH_RISK_SCOPES = new Set(["auth:challenge:respond", "mail:send"]);

function getPluginId(p: PluginRecord): string {
  return String(p.plugin_id ?? p.manifest?.id ?? p.id);
}

function getPluginName(p: PluginRecord): string {
  return p.manifest?.name ?? getPluginId(p);
}

function getHighRiskScopes(
  scopes?: string[],
  delegatedScopes?: string[],
  explicitHighRisk?: string[],
): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const s of explicitHighRisk ?? []) {
    if (s && !seen.has(s)) {
      seen.add(s);
      out.push(s);
    }
  }
  for (const s of [...(scopes ?? []), ...(delegatedScopes ?? [])]) {
    if (KNOWN_HIGH_RISK_SCOPES.has(s) && !seen.has(s)) {
      seen.add(s);
      out.push(s);
    }
  }
  return out.sort();
}

function getRuntimeStatusVariant(
  status?: string,
): "success" | "destructive" | "secondary" {
  if (status === "running") return "success";
  if (status === "degraded") return "destructive";
  return "secondary";
}

function getActionButtonVariant(
  kind?: string,
): "default" | "destructive" | "outline" {
  if (kind === "primary") return "default";
  if (kind === "danger") return "destructive";
  return "outline";
}

function encodeArrayBufferToBase64(buffer: ArrayBuffer): string {
  const bytes = new Uint8Array(buffer);
  const chunkSize = 0x8000;
  let binary = "";
  for (let i = 0; i < bytes.length; i += chunkSize) {
    const chunk = bytes.subarray(i, i + chunkSize);
    binary += String.fromCharCode(...chunk);
  }
  return btoa(binary);
}

type ApprovalTarget = { kind: "approve"; plugin: PluginRecord };

type StepUpTarget =
  | {
      kind: "approve";
      plugin: PluginRecord;
      approvedScopes: string[];
      approvedHosts: string[];
    }
  | { kind: "enable"; plugin: PluginRecord }
  | { kind: "uninstall"; plugin: PluginRecord }
  | { kind: "upload"; file: File }
  | { kind: "ack_safe_mode"; stage: string }
  | { kind: "restore_reapproval"; plugin: PluginRecord };

export function PluginsSection() {
  const { t } = useTranslation();
  const errorMessage = useApiErrorMessage();
  const errorMessageRef = useRef(errorMessage);
  errorMessageRef.current = errorMessage;
  const auth = useOptionalAuth();
  const canReadPlugins = auth
    ? auth.hasAnyPermission("plugins:read", "plugins:write")
    : true;
  const canWritePlugins = auth ? auth.hasPermission("plugins:write") : true;

  const [plugins, setPlugins] = useState<PluginRecord[]>([]);
  const [loadingPlugins, setLoadingPlugins] = useState(true);
  const [pluginsError, setPluginsError] = useState<string | null>(null);

  // Generic JSON Schema plugin config dialog
  const [configPlugin, setConfigPlugin] = useState<PluginRecord | null>(null);
  const [configDraft, setConfigDraft] = useState<Record<string, unknown>>({});
  const [configSecrets, setConfigSecrets] = useState<Record<string, boolean>>(
    {},
  );
  const [savingConfig, setSavingConfig] = useState(false);

  // Scope & Host Approval Dialog
  const [approvalTarget, setApprovalTarget] = useState<ApprovalTarget | null>(
    null,
  );
  const [approvalConfirmed, setApprovalConfirmed] = useState(false);

  // Dynamic action execution state
  const [runningActionKey, setRunningActionKey] = useState<string | null>(null);
  const [lastActionResult, setLastActionResult] = useState<{
    pluginId: string;
    actionId: string;
    ok: boolean;
    message: string;
  } | null>(null);

  // Versions & Rollback Dialog
  const [versionsPlugin, setVersionsPlugin] = useState<PluginRecord | null>(
    null,
  );
  const [packages, setPackages] = useState<PluginPackageVersion[]>([]);
  const [loadingPackages, setLoadingPackages] = useState(false);
  const [rollingBackVersion, setRollingBackVersion] = useState<string | null>(
    null,
  );

  // .urplug Package Upload Dialog
  const [uploadOpen, setUploadOpen] = useState(false);
  const [uploadFile, setUploadFile] = useState<File | null>(null);
  const [uploadingPackage, setUploadingPackage] = useState(false);
  const [uploadIncompatible, setUploadIncompatible] = useState<{
    message: string;
    failedContracts: FailedContract[];
  } | null>(null);

  // Hook stage safe mode banner state (D-E11)
  const [safeModeStages, setSafeModeStages] = useState<HookStageSafeMode[]>([]);

  // Restore & Re-approval state (D-E08)
  const [restoringPluginId, setRestoringPluginId] = useState<string | null>(
    null,
  );
  const [reapprovalPlugin, setReapprovalPlugin] = useState<PluginRecord | null>(
    null,
  );
  const [reapprovalConfirmed, setReapprovalConfirmed] = useState(false);

  // Upgrade Pre-flight Check Dialog
  const [preflightOpen, setPreflightOpen] = useState(false);
  const [preflightTargetVersion, setPreflightTargetVersion] = useState("1.1.0");
  const [preflightLoading, setPreflightLoading] = useState(false);
  const [preflightReport, setPreflightReport] =
    useState<UpgradePreflightReport | null>(null);
  const [preflightError, setPreflightError] = useState<string | null>(null);

  // Step-up dialog state for privileged plugin lifecycle operations
  const [stepUpAction, setStepUpAction] = useState<StepUpTarget | null>(null);

  // CLI fallback modal when agent socket is unavailable (503 AGENT_UNAVAILABLE)
  const [cliFallbackCmd, setCliFallbackCmd] = useState<string | null>(null);

  const loadSafeMode = useCallback(async () => {
    try {
      const res = await request<
        { stages?: HookStageSafeMode[] } | HookStageSafeMode[]
      >("/api/open/v1/plugins/safe-mode", { cache: "no-store" });
      const list = Array.isArray(res) ? res : (res.stages ?? []);
      setSafeModeStages(Array.isArray(list) ? list : []);
    } catch {
      // Gracefully ignore 404 or unavailable safe-mode endpoint.
      setSafeModeStages([]);
    }
  }, []);

  const loadPlugins = useCallback(async () => {
    setLoadingPlugins(true);
    setPluginsError(null);
    try {
      const res = await request<{ plugins?: PluginRecord[] } | PluginRecord[]>(
        "/api/open/v1/plugins",
        { cache: "no-store" },
      );
      setPlugins(Array.isArray(res) ? res : (res.plugins ?? []));
    } catch (err: unknown) {
      setPluginsError(errorMessageRef.current(err));
    } finally {
      setLoadingPlugins(false);
    }
  }, []);

  useEffect(() => {
    void loadPlugins();
    void loadSafeMode();
  }, [loadPlugins, loadSafeMode]);

  const openApprovalDialog = (target: ApprovalTarget) => {
    setApprovalTarget(target);
    setApprovalConfirmed(false);
  };

  const handleConfirmApproval = () => {
    if (!approvalTarget || !approvalConfirmed) return;
    const target = approvalTarget;
    setApprovalTarget(null);
    setApprovalConfirmed(false);

    if (target.kind === "approve") {
      const scopes = [
        ...(target.plugin.manifest?.scopes ?? []),
        ...(target.plugin.manifest?.delegated_scopes ?? []),
      ];
      const hosts = target.plugin.manifest?.allowed_hosts ?? [];
      setStepUpAction({
        kind: "approve",
        plugin: target.plugin,
        approvedScopes: scopes,
        approvedHosts: hosts,
      });
    }
  };

  const handleTogglePlugin = async (plugin: PluginRecord) => {
    const pid = getPluginId(plugin);
    const current = Boolean(plugin.enabled);
    if (current) {
      try {
        await request(
          `/api/open/v1/plugins/${encodeURIComponent(pid)}/disable`,
          { method: "POST" },
        );
        await loadPlugins();
      } catch (err: unknown) {
        toast.error(errorMessage(err));
      }
      return;
    }
    if (plugin.approved_by_operator === false) {
      openApprovalDialog({ kind: "approve", plugin });
      return;
    }
    setStepUpAction({ kind: "enable", plugin });
  };

  const openConfigDialog = async (plugin: PluginRecord) => {
    const pid = getPluginId(plugin);
    setConfigPlugin(plugin);
    setConfigDraft(plugin.config ?? {});
    setConfigSecrets({});
    try {
      const res = await request<{
        config?: Record<string, unknown>;
        configured_secrets?: Record<string, boolean>;
      }>(`/api/open/v1/plugins/${encodeURIComponent(pid)}/config`, {
        cache: "no-store",
      });
      if (res.config) {
        setConfigDraft(res.config);
      }
      setConfigSecrets(res.configured_secrets ?? {});
    } catch {
      // Keep fallback plugin.config already set above.
    }
  };

  const handleSavePluginConfig = async (e: FormEvent) => {
    e.preventDefault();
    if (!configPlugin) return;
    setSavingConfig(true);
    try {
      const pid = getPluginId(configPlugin);
      await request(`/api/open/v1/plugins/${encodeURIComponent(pid)}/config`, {
        method: "PUT",
        body: configDraft,
      });
      setConfigPlugin(null);
      toast.success(t("page.open_platform.plugins.config_saved"));
      await loadPlugins();
    } catch (err: unknown) {
      toast.error(errorMessage(err));
    } finally {
      setSavingConfig(false);
    }
  };

  const handleRunPluginAction = async (
    plugin: PluginRecord,
    action: PluginActionManifest,
  ) => {
    const pid = getPluginId(plugin);
    const key = `${pid}:${action.id}`;
    setRunningActionKey(key);
    try {
      const res = await request<PluginActionResult & { error?: string }>(
        `/api/open/v1/plugins/${encodeURIComponent(pid)}/actions/${encodeURIComponent(action.id)}`,
        { method: "POST" },
      );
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
      setLastActionResult({
        pluginId: pid,
        actionId: action.id,
        ok: isOk,
        message: msg,
      });
      if (isOk) {
        toast.success(msg);
      } else {
        toast.error(msg);
      }
    } catch (err: unknown) {
      const msg = errorMessage(err);
      setLastActionResult({
        pluginId: pid,
        actionId: action.id,
        ok: false,
        message: msg,
      });
      toast.error(msg);
    } finally {
      setRunningActionKey(null);
    }
  };

  const openVersionsDialog = async (plugin: PluginRecord) => {
    const pid = getPluginId(plugin);
    setVersionsPlugin(plugin);
    setLoadingPackages(true);
    try {
      const res = await request<
        { packages?: PluginPackageVersion[] } | PluginPackageVersion[]
      >(`/api/open/v1/plugins/${encodeURIComponent(pid)}/packages`, {
        cache: "no-store",
      });
      setPackages(Array.isArray(res) ? res : (res.packages ?? []));
    } catch (err: unknown) {
      setPackages([]);
      toast.error(errorMessage(err));
    } finally {
      setLoadingPackages(false);
    }
  };

  const handleRollbackVersion = async (
    plugin: PluginRecord,
    version: string,
  ) => {
    const pid = getPluginId(plugin);
    setRollingBackVersion(version);
    try {
      await request(
        `/api/open/v1/plugins/${encodeURIComponent(pid)}/rollback`,
        {
          method: "POST",
          body: { version },
        },
      );
      toast.success(
        t("page.open_platform.plugins.rollback_succeeded", { version }),
      );
      setVersionsPlugin(null);
      await loadPlugins();
    } catch (err: unknown) {
      toast.error(errorMessage(err));
    } finally {
      setRollingBackVersion(null);
    }
  };

  const handleOneClickRestore = async (plugin: PluginRecord) => {
    const pid = getPluginId(plugin);
    setRestoringPluginId(pid);
    try {
      await request(`/api/open/v1/plugins/${encodeURIComponent(pid)}/restore`, {
        method: "POST",
        body: {},
      });
      toast.success(t("page.open_platform.plugins.restore_succeeded"));
      await loadPlugins();
    } catch (err: unknown) {
      toast.error(errorMessage(err));
    } finally {
      setRestoringPluginId(null);
    }
  };

  const handleConfirmReapproval = () => {
    if (!reapprovalPlugin || !reapprovalConfirmed) return;
    const plugin = reapprovalPlugin;
    setReapprovalPlugin(null);
    setReapprovalConfirmed(false);
    setStepUpAction({ kind: "restore_reapproval", plugin });
  };

  const handleRunPreflightCheck = async (e: FormEvent) => {
    e.preventDefault();
    const targetVersion = preflightTargetVersion.trim();
    if (!targetVersion) return;
    setPreflightLoading(true);
    setPreflightError(null);
    try {
      const res = await request<UpgradePreflightReport>(
        "/api/v1/console/system/upgrade-check",
        {
          method: "POST",
          body: { target_version: targetVersion },
        },
      );
      setPreflightReport(res);
    } catch (err: unknown) {
      setPreflightError(errorMessage(err));
      setPreflightReport(null);
    } finally {
      setPreflightLoading(false);
    }
  };

  const handleUploadPackageSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!uploadFile) return;
    const file = uploadFile;
    setUploadOpen(false);
    setUploadFile(null);
    setStepUpAction({ kind: "upload", file });
  };

  const handleStepUpVerified = async (stepUpToken: string) => {
    if (!stepUpAction) return;
    const action = stepUpAction;
    setStepUpAction(null);

    if (action.kind === "enable") {
      const pid = getPluginId(action.plugin);
      try {
        await request(
          `/api/open/v1/plugins/${encodeURIComponent(pid)}/enable`,
          {
            method: "POST",
            headers: { "X-UrMail-Step-Up": stepUpToken },
            body: {},
          },
        );
        await loadPlugins();
      } catch (err: unknown) {
        toast.error(errorMessage(err));
      }
    } else if (action.kind === "approve") {
      const pid = getPluginId(action.plugin);
      try {
        await request(
          `/api/open/v1/plugins/${encodeURIComponent(pid)}/enable`,
          {
            method: "POST",
            headers: { "X-UrMail-Step-Up": stepUpToken },
            body: {
              approved_scopes: action.approvedScopes,
              approved_hosts: action.approvedHosts,
            },
          },
        );
        toast.success(t("page.open_platform.plugins.approve_succeeded"));
        await loadPlugins();
      } catch (err: unknown) {
        toast.error(errorMessage(err));
      }
    } else if (action.kind === "upload") {
      setUploadingPackage(true);
      setUploadIncompatible(null);
      try {
        const packageB64 = encodeArrayBufferToBase64(
          await action.file.arrayBuffer(),
        );
        await request("/api/open/v1/plugins", {
          method: "POST",
          headers: { "X-UrMail-Step-Up": stepUpToken },
          body: { package_b64: packageB64 },
        });
        toast.success(t("page.open_platform.plugins.upload_succeeded"));
        await loadPlugins();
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
        await request(
          `/api/open/v1/plugins/safe-mode/${encodeURIComponent(action.stage)}/ack`,
          {
            method: "POST",
            headers: { "X-UrMail-Step-Up": stepUpToken },
            body: {},
          },
        );
        toast.success(
          t("page.open_platform.plugins.ack_safe_mode_succeeded", {
            stage: action.stage,
          }),
        );
        await Promise.all([loadSafeMode(), loadPlugins()]);
      } catch (err: unknown) {
        toast.error(errorMessage(err));
      }
    } else if (action.kind === "restore_reapproval") {
      const pid = getPluginId(action.plugin);
      setRestoringPluginId(pid);
      try {
        await request(
          `/api/open/v1/plugins/${encodeURIComponent(pid)}/restore`,
          {
            method: "POST",
            headers: { "X-UrMail-Step-Up": stepUpToken },
            body: { approve_expanded: true },
          },
        );
        toast.success(t("page.open_platform.plugins.restore_succeeded"));
        await loadPlugins();
      } catch (err: unknown) {
        toast.error(errorMessage(err));
      } finally {
        setRestoringPluginId(null);
      }
    } else {
      const pid = getPluginId(action.plugin);
      try {
        await request(`/api/open/v1/plugins/${encodeURIComponent(pid)}`, {
          method: "DELETE",
          headers: { "X-UrMail-Step-Up": stepUpToken },
        });
        await loadPlugins();
      } catch (err: unknown) {
        if (
          err instanceof ApiRequestError &&
          (err.status === 503 || err.code === "AGENT_UNAVAILABLE")
        ) {
          setCliFallbackCmd(`urmailctl plugin remove ${pid}`);
          return;
        }
        toast.error(errorMessage(err));
      }
    }
  };

  // Derived data for Scope & Host Approval Dialog
  const approvalMeta = useMemo(() => {
    if (!approvalTarget) return null;
    const p = approvalTarget.plugin;
    const scopes = p.manifest?.scopes ?? [];
    const delegatedScopes = p.manifest?.delegated_scopes ?? [];
    const allowedHosts = p.manifest?.allowed_hosts ?? [];
    const highRiskScopes = getHighRiskScopes(
      scopes,
      delegatedScopes,
      p.high_risk_scopes ?? p.manifest?.high_risk_scopes,
    );
    return {
      name: getPluginName(p),
      id: getPluginId(p),
      version: p.active_version ?? p.version ?? p.manifest?.version,
      publisher: p.publisher ?? p.manifest?.publisher,
      scopes,
      delegatedScopes,
      allowedHosts,
      highRiskScopes,
    };
  }, [approvalTarget]);

  const unackedSafeModeStages = useMemo(
    () => safeModeStages.filter((s) => !s.acked_at),
    [safeModeStages],
  );

  return (
    <div className="space-y-6">
      {unackedSafeModeStages.length > 0 && (
        <div
          role="alert"
          className="rounded-md border border-destructive/50 bg-destructive/10 p-4 text-destructive space-y-3"
        >
          <div className="flex items-start gap-2.5">
            <AlertTriangle className="h-5 w-5 shrink-0 mt-0.5" />
            <div className="space-y-1 flex-1">
              <div className="text-sm font-semibold">
                {t("page.open_platform.plugins.safe_mode_banner_title")}
              </div>
              <p className="text-xs text-destructive/90">
                {t("page.open_platform.plugins.safe_mode_banner_desc")}
              </p>
            </div>
          </div>
          <div className="space-y-2 pl-7">
            {unackedSafeModeStages.map((stageItem) => (
              <div
                key={stageItem.stage}
                className="flex flex-wrap items-center justify-between gap-2 rounded border border-destructive/30 bg-background/60 px-3 py-2 text-xs"
              >
                <div className="space-y-0.5">
                  <div className="font-mono font-semibold">
                    {stageItem.stage}
                  </div>
                  {stageItem.entered_at && (
                    <div className="text-[11px] text-muted-foreground">
                      {formatH23DateTime(stageItem.entered_at)}
                    </div>
                  )}
                </div>
                {canWritePlugins && (
                  <Button
                    type="button"
                    variant="destructive"
                    size="sm"
                    className="h-7 text-xs"
                    onClick={() =>
                      setStepUpAction({
                        kind: "ack_safe_mode",
                        stage: stageItem.stage,
                      })
                    }
                  >
                    {t("page.open_platform.plugins.ack_safe_mode")}
                  </Button>
                )}
              </div>
            ))}
          </div>
        </div>
      )}

      {/* Installed Plugins */}
      <Card>
        <CardHeader className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3 space-y-0">
          <div>
            <CardTitle className="flex items-center gap-2 text-base">
              <Blocks className="h-4 w-4 text-primary" />
              {t("page.open_platform.plugins.title")}
            </CardTitle>
            <CardDescription>
              {t("page.open_platform.plugins.desc")}
            </CardDescription>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            {canReadPlugins && (
              <Button
                variant="outline"
                size="sm"
                className="h-8 gap-1.5 text-xs"
                onClick={() => {
                  setPreflightReport(null);
                  setPreflightError(null);
                  setPreflightOpen(true);
                }}
              >
                <ShieldAlert className="h-3.5 w-3.5" />
                {t("page.open_platform.plugins.upgrade_preflight")}
              </Button>
            )}
            {canWritePlugins && (
              <Button
                variant="outline"
                size="sm"
                className="h-8 gap-1.5 text-xs"
                onClick={() => setUploadOpen(true)}
                disabled={uploadingPackage}
              >
                <Upload className="h-3.5 w-3.5" />
                {t("page.open_platform.plugins.upload_package")}
              </Button>
            )}
            <Button
              variant="outline"
              size="sm"
              className="h-8 gap-1.5 text-xs"
              onClick={() => {
                void loadPlugins();
                void loadSafeMode();
              }}
              disabled={loadingPlugins}
            >
              <RefreshCw
                className={`h-3.5 w-3.5 ${loadingPlugins ? "animate-spin" : ""}`}
              />
              {t("action.refresh")}
            </Button>
          </div>
        </CardHeader>
        <CardContent className="space-y-4">
          {uploadIncompatible && (
            <div className="rounded-md border border-destructive/40 bg-destructive/10 p-3 text-xs text-destructive space-y-2">
              <div className="flex items-center justify-between gap-2 font-semibold">
                <span className="flex items-center gap-1.5">
                  <AlertTriangle className="h-4 w-4" />
                  {t("page.open_platform.plugins.upload_incompatible_title")}
                </span>
                <button
                  type="button"
                  className="text-xs underline cursor-pointer"
                  onClick={() => setUploadIncompatible(null)}
                >
                  {t("action.close")}
                </button>
              </div>
              <p>{uploadIncompatible.message}</p>
              {uploadIncompatible.failedContracts.length > 0 && (
                <div className="space-y-1">
                  {uploadIncompatible.failedContracts.map((fc, idx) => (
                    <div
                      key={`${fc.kind}-${fc.id}-${idx}`}
                      className="font-mono text-[11px] rounded bg-background/60 px-2 py-1 border border-destructive/20"
                    >
                      {fc.kind} · {fc.id}: {fc.required} ({fc.actual})
                    </div>
                  ))}
                </div>
              )}
            </div>
          )}

          {lastActionResult && (
            <div
              className={`rounded-md border p-2.5 text-xs flex items-center justify-between gap-2 ${
                lastActionResult.ok
                  ? "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300"
                  : "border-destructive/30 bg-destructive/10 text-destructive"
              }`}
            >
              <span>
                <span className="font-mono font-medium mr-1.5">
                  [{lastActionResult.pluginId}]
                </span>
                {lastActionResult.message}
              </span>
              <button
                type="button"
                className="text-xs underline cursor-pointer"
                onClick={() => setLastActionResult(null)}
              >
                {t("action.close")}
              </button>
            </div>
          )}

          {loadingPlugins ? (
            <Skeleton className="h-20 w-full" />
          ) : pluginsError ? (
            <div className="rounded-md border border-destructive/30 bg-destructive/10 p-3 text-sm text-destructive">
              {pluginsError}
            </div>
          ) : plugins.length === 0 ? (
            <EmptyState
              icon={<Blocks className="h-6 w-6" />}
              title={t("page.open_platform.plugins.empty_title")}
              description={t("page.open_platform.plugins.empty_desc")}
            />
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{t("page.open_platform.common.name")}</TableHead>
                  <TableHead>
                    {t("page.open_platform.plugins.version")}
                  </TableHead>
                  <TableHead>
                    {t("page.open_platform.plugins.digest")}
                  </TableHead>
                  <TableHead>{t("page.open_platform.common.status")}</TableHead>
                  <TableHead className="text-right">
                    {t("page.open_platform.common.actions")}
                  </TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {plugins.map((plugin) => {
                  const pid = getPluginId(plugin);
                  const isActive = Boolean(plugin.enabled);
                  const activeVersion =
                    plugin.active_version ??
                    plugin.version ??
                    plugin.manifest?.version ??
                    "-";
                  const publisher =
                    plugin.publisher ?? plugin.manifest?.publisher;
                  const runtimeStatus =
                    plugin.status ?? (isActive ? "running" : "stopped");
                  const actions = plugin.manifest?.actions ?? [];

                  return (
                    <TableRow key={pid}>
                      <TableCell>
                        <div className="font-medium">
                          {t(`plugin.${pid}.name`, {
                            defaultValue: getPluginName(plugin),
                          })}
                        </div>
                        <div className="text-xs font-mono text-muted-foreground">
                          {pid}
                          {publisher ? ` · ${publisher}` : ""}
                        </div>
                      </TableCell>
                      <TableCell className="font-mono text-xs">
                        {activeVersion}
                      </TableCell>
                      <TableCell className="font-mono text-xs text-muted-foreground max-w-[180px] truncate">
                        {plugin.image_digest ?? "-"}
                      </TableCell>
                      <TableCell>
                        <div className="space-y-1">
                          <div className="flex flex-wrap items-center gap-1.5">
                            {plugin.status === "disabled_incompatible" ? (
                              <Badge variant="destructive">
                                {t(
                                  "page.open_platform.plugins.status_disabled_incompatible",
                                )}
                              </Badge>
                            ) : plugin.status === "ready_to_restore" ? (
                              <Badge variant="default">
                                {t(
                                  "page.open_platform.plugins.status_ready_to_restore",
                                )}
                              </Badge>
                            ) : plugin.status === "pending_reapproval" ? (
                              <Badge
                                variant="outline"
                                className="border-[var(--vellum-warning-border)] text-[var(--vellum-warning-text)]"
                              >
                                {t(
                                  "page.open_platform.plugins.status_pending_reapproval",
                                )}
                              </Badge>
                            ) : !isActive ? (
                              <Badge variant="secondary">
                                {t("status.disabled")}
                              </Badge>
                            ) : runtimeStatus === "running" ||
                              runtimeStatus === "degraded" ? (
                              <Badge
                                variant={getRuntimeStatusVariant(runtimeStatus)}
                              >
                                {t(
                                  `page.open_platform.plugins.runtime_status_${runtimeStatus}`,
                                )}
                              </Badge>
                            ) : (
                              <Badge variant="outline">
                                {t(
                                  "page.open_platform.plugins.runtime_status_starting",
                                )}
                              </Badge>
                            )}
                            {plugin.warning_untested && (
                              <Badge variant="warning">
                                {t(
                                  "page.open_platform.plugins.warning_untested",
                                )}
                              </Badge>
                            )}
                            {plugin.approved_by_operator === false && (
                              <Badge variant="outline">
                                {t(
                                  "page.open_platform.plugins.pending_approval",
                                )}
                              </Badge>
                            )}
                          </div>
                          {plugin.incompatible_reason?.failed_contracts &&
                            plugin.incompatible_reason.failed_contracts.length >
                              0 && (
                              <div className="rounded border border-destructive/30 bg-destructive/5 p-1.5 space-y-1 text-[11px] text-destructive">
                                <div className="font-medium">
                                  {t(
                                    "page.open_platform.plugins.incompatible_diagnostics_title",
                                  )}
                                </div>
                                {plugin.incompatible_reason.failed_contracts.map(
                                  (fc, idx) => (
                                    <div
                                      key={`${fc.kind}-${fc.id}-${idx}`}
                                      className="font-mono"
                                    >
                                      {fc.kind} · {fc.id}: {fc.required} (
                                      {fc.actual})
                                    </div>
                                  ),
                                )}
                              </div>
                            )}
                          {plugin.last_error && (
                            <div className="text-[11px] text-destructive max-w-xs truncate">
                              {plugin.last_error}
                            </div>
                          )}
                        </div>
                      </TableCell>
                      <TableCell className="text-right">
                        <div className="inline-flex flex-wrap items-center justify-end gap-2">
                          {canWritePlugins &&
                            plugin.status === "ready_to_restore" && (
                              <Button
                                variant="default"
                                size="sm"
                                className="h-7 text-xs gap-1"
                                disabled={restoringPluginId === pid}
                                onClick={() =>
                                  void handleOneClickRestore(plugin)
                                }
                              >
                                <RotateCcw className="h-3.5 w-3.5" />
                                {t("page.open_platform.plugins.restore")}
                              </Button>
                            )}
                          {canWritePlugins &&
                            plugin.status === "pending_reapproval" && (
                              <Button
                                variant="outline"
                                size="sm"
                                className="h-7 text-xs gap-1 border-[var(--vellum-warning-border)] text-[var(--vellum-warning-text)]"
                                disabled={restoringPluginId === pid}
                                onClick={() => {
                                  setReapprovalPlugin(plugin);
                                  setReapprovalConfirmed(false);
                                }}
                              >
                                <ShieldAlert className="h-3.5 w-3.5" />
                                {t(
                                  "page.open_platform.plugins.review_and_restore",
                                )}
                              </Button>
                            )}
                          {canWritePlugins &&
                            plugin.approved_by_operator === false && (
                              <Button
                                variant="outline"
                                size="sm"
                                className="h-7 text-xs gap-1"
                                onClick={() =>
                                  openApprovalDialog({
                                    kind: "approve",
                                    plugin,
                                  })
                                }
                              >
                                <CheckCircle2 className="h-3.5 w-3.5" />
                                {t("page.open_platform.plugins.approve")}
                              </Button>
                            )}
                          {canWritePlugins &&
                            isActive &&
                            plugin.approved_by_operator !== false &&
                            actions.map((action) => {
                              const actionKey = `${pid}:${action.id}`;
                              const running = runningActionKey === actionKey;
                              return (
                                <Button
                                  key={action.id}
                                  variant={getActionButtonVariant(action.kind)}
                                  size="sm"
                                  className="h-7 text-xs gap-1"
                                  disabled={running}
                                  onClick={() =>
                                    void handleRunPluginAction(plugin, action)
                                  }
                                >
                                  <Play className="h-3 w-3" />
                                  {t(action.label_key)}
                                </Button>
                              );
                            })}
                          {canWritePlugins && (
                            <Button
                              variant="outline"
                              size="sm"
                              className="h-7 text-xs gap-1"
                              disabled={plugin.approved_by_operator === false}
                              onClick={() => void openConfigDialog(plugin)}
                            >
                              <Settings2 className="h-3.5 w-3.5" />
                              {t("page.open_platform.plugins.configure")}
                            </Button>
                          )}
                          {canReadPlugins && (
                            <Button
                              variant="outline"
                              size="sm"
                              className="h-7 text-xs gap-1"
                              onClick={() => void openVersionsDialog(plugin)}
                            >
                              <History className="h-3.5 w-3.5" />
                              {t("page.open_platform.plugins.versions")}
                            </Button>
                          )}
                          <Switch
                            checked={isActive}
                            disabled={!canWritePlugins}
                            onCheckedChange={() =>
                              void handleTogglePlugin(plugin)
                            }
                            aria-label={pid}
                          />
                          {canWritePlugins && (
                            <Button
                              variant="ghost"
                              size="sm"
                              className="h-7 text-xs text-destructive"
                              onClick={() =>
                                setStepUpAction({ kind: "uninstall", plugin })
                              }
                            >
                              <Trash2 className="h-3.5 w-3.5" />
                            </Button>
                          )}
                        </div>
                      </TableCell>
                    </TableRow>
                  );
                })}
              </TableBody>
            </Table>
          )}
        </CardContent>
      </Card>

      {/* Generic JSON Schema Plugin Config Dialog */}
      <Dialog
        open={Boolean(configPlugin)}
        onOpenChange={(open) => {
          if (!open) setConfigPlugin(null);
        }}
      >
        <DialogContent className="max-w-lg max-h-[85vh] overflow-y-auto">
          <DialogHeader>
            <DialogTitle>
              {t("page.open_platform.plugins.configure_title", {
                name: configPlugin
                  ? t(`plugin.${getPluginId(configPlugin)}.name`, {
                      defaultValue: getPluginName(configPlugin),
                    })
                  : "",
              })}
            </DialogTitle>
          </DialogHeader>
          <form
            onSubmit={(e) => void handleSavePluginConfig(e)}
            className="space-y-4"
          >
            <JsonSchemaForm
              schema={configPlugin?.manifest?.config_schema}
              value={configDraft}
              configuredFields={configSecrets}
              i18nPrefix={
                configPlugin
                  ? `plugin.${getPluginId(configPlugin)}.config`
                  : undefined
              }
              onChange={setConfigDraft}
            />
            <DialogFooter>
              <Button
                type="button"
                variant="outline"
                onClick={() => setConfigPlugin(null)}
              >
                {t("action.cancel")}
              </Button>
              <Button type="submit" disabled={savingConfig}>
                {t("action.save")}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* Scope & Host Approval Dialog */}
      <Dialog
        open={Boolean(approvalTarget)}
        onOpenChange={(open) => {
          if (!open) {
            setApprovalTarget(null);
            setApprovalConfirmed(false);
          }
        }}
      >
        <DialogContent className="max-w-lg">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              <ShieldAlert className="h-4 w-4 text-primary" />
              {t("page.open_platform.plugins.approval_title", {
                name: approvalMeta?.name ?? "",
              })}
            </DialogTitle>
            <DialogDescription>
              {t("page.open_platform.plugins.approval_desc")}
            </DialogDescription>
          </DialogHeader>
          {approvalMeta && (
            <div className="space-y-3 text-xs">
              <div className="rounded-md border bg-muted/30 p-2.5 font-mono">
                {approvalMeta.id}
                {approvalMeta.version ? ` · v${approvalMeta.version}` : ""}
                {approvalMeta.publisher ? ` · ${approvalMeta.publisher}` : ""}
              </div>

              {approvalMeta.highRiskScopes.length > 0 && (
                <div className="rounded-md border border-destructive/40 bg-destructive/10 p-3 space-y-1.5">
                  <div className="flex items-center gap-1.5 font-semibold text-destructive">
                    <AlertTriangle className="h-4 w-4" />
                    {t("page.open_platform.plugins.high_risk_scopes_title")}
                  </div>
                  <p className="text-[11px] text-destructive/90">
                    {t("page.open_platform.plugins.high_risk_scopes_desc")}
                  </p>
                  <div className="flex flex-wrap gap-1 pt-1">
                    {approvalMeta.highRiskScopes.map((sc) => (
                      <Badge
                        key={sc}
                        variant="destructive"
                        className="font-mono text-[10px]"
                      >
                        {sc}
                      </Badge>
                    ))}
                  </div>
                </div>
              )}

              <div className="space-y-1">
                <div className="font-medium">
                  {t("page.open_platform.plugins.platform_scopes")}
                </div>
                {approvalMeta.scopes.length > 0 ? (
                  <div className="flex flex-wrap gap-1">
                    {approvalMeta.scopes.map((sc) => (
                      <Badge
                        key={sc}
                        variant={
                          approvalMeta.highRiskScopes.includes(sc)
                            ? "destructive"
                            : "secondary"
                        }
                        className="font-mono text-[10px]"
                      >
                        {sc}
                      </Badge>
                    ))}
                  </div>
                ) : (
                  <p className="text-muted-foreground">
                    {t("page.open_platform.plugins.none")}
                  </p>
                )}
              </div>

              <div className="space-y-1">
                <div className="font-medium">
                  {t("page.open_platform.plugins.delegated_scopes")}
                </div>
                {approvalMeta.delegatedScopes.length > 0 ? (
                  <div className="flex flex-wrap gap-1">
                    {approvalMeta.delegatedScopes.map((sc) => (
                      <Badge
                        key={sc}
                        variant={
                          approvalMeta.highRiskScopes.includes(sc)
                            ? "destructive"
                            : "secondary"
                        }
                        className="font-mono text-[10px]"
                      >
                        {sc}
                      </Badge>
                    ))}
                  </div>
                ) : (
                  <p className="text-muted-foreground">
                    {t("page.open_platform.plugins.none")}
                  </p>
                )}
              </div>

              <div className="space-y-1">
                <div className="font-medium">
                  {t("page.open_platform.plugins.allowed_hosts")}
                </div>
                {approvalMeta.allowedHosts.length > 0 ? (
                  <div className="space-y-1.5">
                    <div className="flex flex-wrap gap-1">
                      {approvalMeta.allowedHosts.map((host) => (
                        <Badge
                          key={host}
                          variant={host === "*" ? "secondary" : "outline"}
                          className="font-mono text-[10px]"
                        >
                          {host === "*"
                            ? t(
                                "page.open_platform.plugins.wildcard_host_badge",
                                {
                                  defaultValue: "* (Public HTTPS)",
                                },
                              )
                            : host}
                        </Badge>
                      ))}
                    </div>
                    {approvalMeta.allowedHosts.includes("*") && (
                      <p className="text-[11px] text-amber-700 dark:text-amber-400">
                        {t("page.open_platform.plugins.wildcard_host_hint", {
                          defaultValue:
                            "Allows outbound HTTPS requests to public endpoints only; private networks and core services require explicit plugin configuration.",
                        })}
                      </p>
                    )}
                  </div>
                ) : (
                  <p className="text-muted-foreground">
                    {t("page.open_platform.plugins.none")}
                  </p>
                )}
              </div>

              <label className="flex items-start gap-2 pt-2 border-t cursor-pointer">
                <input
                  type="checkbox"
                  checked={approvalConfirmed}
                  onChange={(e) => setApprovalConfirmed(e.target.checked)}
                  className="mt-0.5"
                />
                <span>{t("page.open_platform.plugins.approval_confirm")}</span>
              </label>
            </div>
          )}
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              onClick={() => {
                setApprovalTarget(null);
                setApprovalConfirmed(false);
              }}
            >
              {t("action.cancel")}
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

      {/* Plugin Versions & Rollback Dialog */}
      <Dialog
        open={Boolean(versionsPlugin)}
        onOpenChange={(open) => {
          if (!open) setVersionsPlugin(null);
        }}
      >
        <DialogContent className="max-w-lg">
          <DialogHeader>
            <DialogTitle>
              {t("page.open_platform.plugins.versions_title", {
                name: versionsPlugin ? getPluginName(versionsPlugin) : "",
              })}
            </DialogTitle>
            <DialogDescription>
              {t("page.open_platform.plugins.versions_desc")}
            </DialogDescription>
          </DialogHeader>
          {loadingPackages ? (
            <Skeleton className="h-24 w-full" />
          ) : packages.length === 0 ? (
            <p className="text-xs text-muted-foreground py-4 text-center">
              {t("page.open_platform.plugins.versions_empty")}
            </p>
          ) : (
            <div className="space-y-2 max-h-72 overflow-y-auto">
              {packages.map((pkg) => {
                const activeVer =
                  versionsPlugin?.active_version ?? versionsPlugin?.version;
                const isCurrent = activeVer === pkg.version;
                return (
                  <div
                    key={`${pkg.plugin_id}-${pkg.version}`}
                    className="flex items-center justify-between gap-2 rounded-md border p-2.5 text-xs"
                  >
                    <div className="space-y-0.5 min-w-0">
                      <div className="flex items-center gap-1.5 font-mono font-medium">
                        <span>v{pkg.version}</span>
                        {isCurrent && (
                          <Badge variant="success" className="text-[10px]">
                            {t("page.open_platform.plugins.active_version")}
                          </Badge>
                        )}
                      </div>
                      <div className="font-mono text-[11px] text-muted-foreground truncate">
                        {pkg.digest}
                      </div>
                      <div className="text-[11px] text-muted-foreground">
                        {formatH23DateTime(pkg.installed_at)}
                      </div>
                    </div>
                    {canWritePlugins && !isCurrent && versionsPlugin && (
                      <Button
                        type="button"
                        variant="outline"
                        size="sm"
                        className="h-7 text-xs gap-1 shrink-0"
                        disabled={rollingBackVersion === pkg.version}
                        onClick={() =>
                          void handleRollbackVersion(
                            versionsPlugin,
                            pkg.version,
                          )
                        }
                      >
                        <RotateCcw className="h-3 w-3" />
                        {t("page.open_platform.plugins.rollback")}
                      </Button>
                    )}
                  </div>
                );
              })}
            </div>
          )}
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              onClick={() => setVersionsPlugin(null)}
            >
              {t("action.close")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* Upload .urplug Package Dialog */}
      <Dialog
        open={uploadOpen}
        onOpenChange={(open) => {
          setUploadOpen(open);
          if (!open) setUploadFile(null);
        }}
      >
        <DialogContent className="max-w-md">
          <DialogHeader>
            <DialogTitle>
              {t("page.open_platform.plugins.upload_title")}
            </DialogTitle>
            <DialogDescription>
              {t("page.open_platform.plugins.upload_desc")}
            </DialogDescription>
          </DialogHeader>
          <form onSubmit={handleUploadPackageSubmit} className="space-y-4">
            <div className="space-y-1.5">
              <label
                htmlFor="urplug-package-file"
                className="text-xs font-medium"
              >
                {t("page.open_platform.plugins.upload_file_label")}
              </label>
              <Input
                id="urplug-package-file"
                type="file"
                accept=".urplug"
                onChange={(e) => setUploadFile(e.target.files?.[0] ?? null)}
                required
              />
            </div>
            <DialogFooter>
              <Button
                type="button"
                variant="outline"
                onClick={() => {
                  setUploadOpen(false);
                  setUploadFile(null);
                }}
              >
                {t("action.cancel")}
              </Button>
              <Button type="submit" disabled={!uploadFile || uploadingPackage}>
                {t("page.open_platform.plugins.upload_submit")}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* Re-approval & Restore Dialog (D-E08) */}
      <Dialog
        open={Boolean(reapprovalPlugin)}
        onOpenChange={(open) => {
          if (!open) {
            setReapprovalPlugin(null);
            setReapprovalConfirmed(false);
          }
        }}
      >
        <DialogContent className="max-w-lg">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              <ShieldAlert className="h-4 w-4 text-amber-600" />
              {t("page.open_platform.plugins.reapproval_title", {
                name: reapprovalPlugin ? getPluginName(reapprovalPlugin) : "",
              })}
            </DialogTitle>
            <DialogDescription>
              {t("page.open_platform.plugins.reapproval_desc")}
            </DialogDescription>
          </DialogHeader>
          {reapprovalPlugin && (
            <div className="space-y-3 text-xs">
              {(
                [
                  [
                    "diff_added_scopes",
                    reapprovalPlugin.permission_diff?.added_scopes,
                  ],
                  [
                    "diff_added_delegated_scopes",
                    reapprovalPlugin.permission_diff?.added_delegated_scopes,
                  ],
                  [
                    "diff_added_host_capabilities",
                    reapprovalPlugin.permission_diff?.added_host_capabilities,
                  ],
                  [
                    "diff_added_allowed_hosts",
                    reapprovalPlugin.permission_diff?.added_allowed_hosts,
                  ],
                  [
                    "diff_added_routes",
                    reapprovalPlugin.permission_diff?.added_routes,
                  ],
                  [
                    "diff_elevated_hooks",
                    reapprovalPlugin.permission_diff?.elevated_hooks,
                  ],
                ] as const
              )
                .filter(([, list]) => Array.isArray(list) && list.length > 0)
                .map(([labelKey, list]) => (
                  <div key={labelKey} className="space-y-1">
                    <div className="font-medium">
                      {t(`page.open_platform.plugins.${labelKey}`)}
                    </div>
                    <div className="flex flex-wrap gap-1">
                      {list!.map((item) => (
                        <Badge
                          key={item}
                          variant="secondary"
                          className="font-mono text-[10px]"
                        >
                          {item}
                        </Badge>
                      ))}
                    </div>
                  </div>
                ))}

              <label className="flex items-start gap-2 pt-2 border-t cursor-pointer">
                <input
                  type="checkbox"
                  checked={reapprovalConfirmed}
                  onChange={(e) => setReapprovalConfirmed(e.target.checked)}
                  className="mt-0.5"
                />
                <span>
                  {t("page.open_platform.plugins.reapproval_confirm")}
                </span>
              </label>
            </div>
          )}
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              onClick={() => {
                setReapprovalPlugin(null);
                setReapprovalConfirmed(false);
              }}
            >
              {t("action.cancel")}
            </Button>
            <Button
              type="button"
              disabled={!reapprovalConfirmed}
              onClick={handleConfirmReapproval}
            >
              {t("page.open_platform.plugins.reapproval_proceed")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* Upgrade Pre-flight Check Dialog */}
      <Dialog
        open={preflightOpen}
        onOpenChange={(open) => {
          setPreflightOpen(open);
          if (!open) {
            setPreflightError(null);
          }
        }}
      >
        <DialogContent className="max-w-xl max-h-[85vh] overflow-y-auto">
          <DialogHeader>
            <DialogTitle>
              {t("page.open_platform.plugins.upgrade_preflight_title")}
            </DialogTitle>
            <DialogDescription>
              {t("page.open_platform.plugins.upgrade_preflight_desc")}
            </DialogDescription>
          </DialogHeader>
          <form
            onSubmit={(e) => void handleRunPreflightCheck(e)}
            className="space-y-4"
          >
            <div className="flex items-end gap-2">
              <div className="flex-1 space-y-1">
                <label
                  htmlFor="upgrade-preflight-target-version"
                  className="text-xs font-medium"
                >
                  {t(
                    "page.open_platform.plugins.upgrade_preflight_target_version",
                  )}
                </label>
                <Input
                  id="upgrade-preflight-target-version"
                  value={preflightTargetVersion}
                  onChange={(e) => setPreflightTargetVersion(e.target.value)}
                  placeholder="1.1.0"
                  required
                />
              </div>
              <Button type="submit" disabled={preflightLoading}>
                {t("page.open_platform.plugins.upgrade_preflight_check")}
              </Button>
            </div>

            {preflightError && (
              <div className="rounded-md border border-destructive/30 bg-destructive/10 p-3 text-xs text-destructive">
                {preflightError}
              </div>
            )}

            {preflightReport && (
              <div className="space-y-3 text-xs">
                <div className="rounded-md border border-[var(--vellum-success-border)] bg-[var(--vellum-success-fill)] p-3 space-y-1.5">
                  <div className="font-semibold text-[var(--vellum-success-text)]">
                    {t(
                      "page.open_platform.plugins.upgrade_preflight_compatible",
                    )}{" "}
                    ({preflightReport.compatible.length})
                  </div>
                  {preflightReport.compatible.length === 0 ? (
                    <p className="text-muted-foreground">
                      {t("page.open_platform.plugins.upgrade_preflight_empty")}
                    </p>
                  ) : (
                    <ul className="space-y-1 font-mono">
                      {preflightReport.compatible.map((item) => (
                        <li key={item.id}>
                          {item.name ?? item.id}
                          {item.current_version
                            ? ` (v${item.current_version})`
                            : ""}
                        </li>
                      ))}
                    </ul>
                  )}
                </div>

                <div className="rounded-md border border-destructive/30 bg-destructive/10 p-3 space-y-1.5">
                  <div className="font-semibold text-destructive">
                    {t(
                      "page.open_platform.plugins.upgrade_preflight_will_disable",
                    )}{" "}
                    ({preflightReport.will_disable.length})
                  </div>
                  {preflightReport.will_disable.length === 0 ? (
                    <p className="text-muted-foreground">
                      {t("page.open_platform.plugins.upgrade_preflight_empty")}
                    </p>
                  ) : (
                    <ul className="space-y-1.5 font-mono">
                      {preflightReport.will_disable.map((item) => (
                        <li key={item.id} className="space-y-0.5">
                          <div>
                            {item.name ?? item.id}
                            {item.current_version
                              ? ` (v${item.current_version})`
                              : ""}
                          </div>
                          {item.failed_contracts?.map((fc, idx) => (
                            <div
                              key={`${fc.kind}-${fc.id}-${idx}`}
                              className="text-[11px] text-destructive/90 pl-2"
                            >
                              {fc.kind} · {fc.id}: {fc.required} ({fc.actual})
                            </div>
                          ))}
                        </li>
                      ))}
                    </ul>
                  )}
                </div>

                <div className="rounded-md border border-blue-500/30 bg-blue-500/10 p-3 space-y-1.5">
                  <div className="font-semibold text-blue-700">
                    {t(
                      "page.open_platform.plugins.upgrade_preflight_available_updates",
                    )}{" "}
                    ({preflightReport.available_updates.length})
                  </div>
                  {preflightReport.available_updates.length === 0 ? (
                    <p className="text-muted-foreground">
                      {t("page.open_platform.plugins.upgrade_preflight_empty")}
                    </p>
                  ) : (
                    <ul className="space-y-1 font-mono">
                      {preflightReport.available_updates.map((item) => (
                        <li key={item.id}>
                          {item.name ?? item.id}
                          {item.current_version && item.compatible_version
                            ? ` (v${item.current_version} -> v${item.compatible_version})`
                            : ""}
                        </li>
                      ))}
                    </ul>
                  )}
                </div>
              </div>
            )}
          </form>
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              onClick={() => setPreflightOpen(false)}
            >
              {t("action.close")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <StepUpDialog
        open={Boolean(stepUpAction)}
        onOpenChange={(open) => {
          if (!open) setStepUpAction(null);
        }}
        onVerified={(tok) => void handleStepUpVerified(tok)}
      />

      <Dialog
        open={Boolean(cliFallbackCmd)}
        onOpenChange={(open) => {
          if (!open) setCliFallbackCmd(null);
        }}
      >
        <DialogContent className="max-w-lg">
          <DialogHeader>
            <DialogTitle>
              {t("page.open_platform.plugins.agent_unavailable_title")}
            </DialogTitle>
            <DialogDescription>
              {t("page.open_platform.plugins.agent_unavailable_desc")}
            </DialogDescription>
          </DialogHeader>
          <pre className="rounded-md border bg-muted/40 p-3 font-mono text-xs overflow-x-auto">
            <code>{cliFallbackCmd}</code>
          </pre>
          <DialogFooter>
            <Button type="button" onClick={() => setCliFallbackCmd(null)}>
              {t("action.close")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
