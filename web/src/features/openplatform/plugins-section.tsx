import { WorkspaceAIAdminPanel } from "./workspace-ai-admin-panel";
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
  ArrowUpCircle,
  Blocks,
  CheckCircle2,
  Download,
  Eye,
  Globe,
  History,
  Layers,
  Play,
  RefreshCw,
  RotateCcw,
  Settings2,
  ShieldAlert,
  ShieldCheck,
  Store,
  Trash2,
  Upload,
} from "lucide-react";
import { useOptionalAuth } from "@/app/auth-context";
import { ConsoleTabs } from "@/components/console";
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
import { PluginVisibilityPanel } from "./plugin-visibility-panel";
import {
  isReapprovalRequiredError,
  SuperAdminHint,
  usePluginLifecycleErrorMessage,
  usePluginSuperAdmin,
} from "@/features/plugins/plugin-lifecycle";
import { stepUpHeaders } from "@/features/plugins/api";
import { StepUpDialog } from "./step-up-dialog";
import { isStepUpCancelled, useStepUpRetry } from "./use-step-up-retry";
import type {
  CapabilityProviderRecord,
  CatalogSourceRecord,
  CatalogUpdateRecord,
  FailedContract,
  HookStageSafeMode,
  PluginActionManifest,
  PluginActionResult,
  PluginPackageVersion,
  PluginRecord,
  TrustedPublisherRecord,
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

interface CatalogPluginEntry {
  id: string;
  name: string;
  kind?: string;
  publisher?: string;
  description?: string;
  source_id?: number | string;
  source_name?: string;
  version?: string;
  latest_version?: string;
  compatible?: boolean;
  warning_untested?: boolean;
  compatibility_reason?: string;
  installed?: boolean;
  installed_version?: string;
  upgrade_available?: boolean;
  release?: { version?: string };
  releases?: Array<{ version?: string }>;
}

function extractCatalogPluginEntries(
  res:
    | CatalogPluginEntry[]
    | { entries?: CatalogPluginEntry[]; items?: CatalogPluginEntry[] }
    | null
    | undefined,
): CatalogPluginEntry[] {
  if (Array.isArray(res)) return res;
  if (Array.isArray(res?.entries)) return res.entries;
  if (Array.isArray(res?.items)) return res.items;
  return [];
}

function getCatalogPluginVersion(entry: CatalogPluginEntry): string {
  return (
    entry.latest_version ??
    entry.version ??
    entry.release?.version ??
    entry.releases?.[0]?.version ??
    "-"
  );
}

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
  | {
      kind: "add_trusted_publisher";
      payload: {
        publisher: string;
        public_key_b64: string;
      };
    }
  | { kind: "revoke_trusted_publisher"; publisher: string };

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
  // enable / approve / uninstall / auto-update / domain-scope / rollback /
  // restore / catalog sources are super-admin-only (403 FORBIDDEN otherwise).
  const isSuperAdmin = usePluginSuperAdmin();
  const lifecycleErrorMessage = usePluginLifecycleErrorMessage();
  const { withStepUp, stepUpDialog } = useStepUpRetry();

  const [plugins, setPlugins] = useState<PluginRecord[]>([]);
  const [devMode, setDevMode] = useState(false);
  const [catalogUpdates, setCatalogUpdates] = useState<CatalogUpdateRecord[]>(
    [],
  );
  const [upgradingPluginId, setUpgradingPluginId] = useState<string | null>(
    null,
  );
  const [togglingAutoUpdateId, setTogglingAutoUpdateId] = useState<
    string | null
  >(null);
  const [loadingPlugins, setLoadingPlugins] = useState(true);
  const [pluginsError, setPluginsError] = useState<string | null>(null);
  const [activeView, setActiveView] = useState<"installed" | "catalog">(
    "installed",
  );
  const [catalogEntries, setCatalogEntries] = useState<CatalogPluginEntry[]>(
    [],
  );
  const [loadingCatalogEntries, setLoadingCatalogEntries] = useState(false);
  const [catalogEntriesError, setCatalogEntriesError] = useState<string | null>(
    null,
  );
  const [installingCatalogId, setInstallingCatalogId] = useState<string | null>(
    null,
  );

  // Catalog & Trust Management Dialog
  const [catalogTrustOpen, setCatalogTrustOpen] = useState(false);
  const [catalogSources, setCatalogSources] = useState<CatalogSourceRecord[]>(
    [],
  );
  const [trustedPublishers, setTrustedPublishers] = useState<
    TrustedPublisherRecord[]
  >([]);
  const [loadingCatalogTrust, setLoadingCatalogTrust] = useState(false);
  const [syncingSourceId, setSyncingSourceId] = useState<string | null>(null);
  const [newSourceName, setNewSourceName] = useState("");
  const [newSourceUrl, setNewSourceUrl] = useState("");
  const [newSourcePublisher, setNewSourcePublisher] = useState("");
  const [newSourcePublicKey, setNewSourcePublicKey] = useState("");
  const [newPublisherName, setNewPublisherName] = useState("");
  const [newPublisherPublicKey, setNewPublisherPublicKey] = useState("");

  // Generic JSON Schema plugin config dialog
  const [configPlugin, setConfigPlugin] = useState<PluginRecord | null>(null);
  const [configDraft, setConfigDraft] = useState<Record<string, unknown>>({});
  const [configSecrets, setConfigSecrets] = useState<Record<string, boolean>>(
    {},
  );
  const [configLoadError, setConfigLoadError] = useState<string | null>(null);
  const [configDecryptionResetRequired, setConfigDecryptionResetRequired] =
    useState(false);
  const [savingConfig, setSavingConfig] = useState(false);
  const [visibilityPlugin, setVisibilityPlugin] = useState<PluginRecord | null>(
    null,
  );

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

  // Domain Scope Dialog
  const [domainScopePlugin, setDomainScopePlugin] =
    useState<PluginRecord | null>(null);
  const [domainScopeValue, setDomainScopeValue] = useState<"all" | "selected">(
    "all",
  );
  const [domainIdsInput, setDomainIdsInput] = useState("");
  const [savingDomainScope, setSavingDomainScope] = useState(false);

  // Capabilities Dialog
  const [capabilitiesOpen, setCapabilitiesOpen] = useState(false);
  const [capabilities, setCapabilities] = useState<CapabilityProviderRecord[]>(
    [],
  );
  const [loadingCapabilities, setLoadingCapabilities] = useState(false);
  const [settingDefaultCapKey, setSettingDefaultCapKey] = useState<
    string | null
  >(null);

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

  const loadCatalogEntries = useCallback(async () => {
    setLoadingCatalogEntries(true);
    setCatalogEntriesError(null);
    try {
      const res = await request<
        | CatalogPluginEntry[]
        | { entries?: CatalogPluginEntry[]; items?: CatalogPluginEntry[] }
      >("/api/open/v1/catalog/entries?kind=plugin", { cache: "no-store" });
      setCatalogEntries(extractCatalogPluginEntries(res));
    } catch (err: unknown) {
      setCatalogEntriesError(errorMessageRef.current(err));
    } finally {
      setLoadingCatalogEntries(false);
    }
  }, []);

  const loadCatalogUpdates = useCallback(async () => {
    try {
      const res = await request<
        { updates?: CatalogUpdateRecord[] } | CatalogUpdateRecord[]
      >("/api/open/v1/plugins/catalog-updates", { cache: "no-store" });
      const list = Array.isArray(res) ? res : (res.updates ?? []);
      setCatalogUpdates(Array.isArray(list) ? list : []);
    } catch {
      // Gracefully ignore 404 or unavailable catalog-updates endpoint.
      setCatalogUpdates([]);
    }
  }, []);

  const loadPlugins = useCallback(async () => {
    setLoadingPlugins(true);
    setPluginsError(null);
    try {
      const res = await request<
        { plugins?: PluginRecord[]; dev_mode?: boolean } | PluginRecord[]
      >("/api/open/v1/plugins", { cache: "no-store" });
      if (Array.isArray(res)) {
        setPlugins(res);
        setDevMode(false);
      } else {
        setPlugins(res.plugins ?? []);
        setDevMode(res.dev_mode === true);
      }
    } catch (err: unknown) {
      setPluginsError(errorMessageRef.current(err));
    } finally {
      setLoadingPlugins(false);
    }
  }, []);

  const loadCatalogAndTrust = useCallback(async () => {
    setLoadingCatalogTrust(true);
    try {
      const [sourcesRes, publishersRes] = await Promise.all([
        request<{ sources?: CatalogSourceRecord[] } | CatalogSourceRecord[]>(
          "/api/open/v1/plugins/catalog-sources",
          { cache: "no-store" },
        ).catch(() => []),
        request<
          { publishers?: TrustedPublisherRecord[] } | TrustedPublisherRecord[]
        >("/api/open/v1/plugins/trusted-publishers", {
          cache: "no-store",
        }).catch(() => []),
      ]);
      const srcList = Array.isArray(sourcesRes)
        ? sourcesRes
        : (sourcesRes.sources ?? []);
      const pubList = Array.isArray(publishersRes)
        ? publishersRes
        : (publishersRes.publishers ?? []);
      setCatalogSources(Array.isArray(srcList) ? srcList : []);
      setTrustedPublishers(Array.isArray(pubList) ? pubList : []);
    } finally {
      setLoadingCatalogTrust(false);
    }
  }, []);

  const loadCapabilities = useCallback(async () => {
    setLoadingCapabilities(true);
    try {
      const res = await request<
        | {
            providers?: CapabilityProviderRecord[];
            capabilities?: CapabilityProviderRecord[];
          }
        | CapabilityProviderRecord[]
      >("/api/open/v1/plugins/capabilities", { cache: "no-store" });
      const list = Array.isArray(res)
        ? res
        : (res.providers ?? res.capabilities ?? []);
      setCapabilities(Array.isArray(list) ? list : []);
    } catch {
      // Gracefully ignore 404 or unavailable capabilities endpoint.
      setCapabilities([]);
    } finally {
      setLoadingCapabilities(false);
    }
  }, []);

  const openDomainScopeDialog = (plugin: PluginRecord) => {
    setDomainScopePlugin(plugin);
    setDomainScopeValue(
      plugin.domain_scope === "selected" ? "selected" : "all",
    );
    setDomainIdsInput((plugin.domain_ids ?? []).join(", "));
  };

  const handleSaveDomainScope = async (e: FormEvent) => {
    e.preventDefault();
    if (!domainScopePlugin) return;
    setSavingDomainScope(true);
    try {
      const pid = getPluginId(domainScopePlugin);
      const parsedIds =
        domainScopeValue === "selected"
          ? Array.from(
              new Set(
                domainIdsInput
                  .split(",")
                  .map((s) => Number.parseInt(s.trim(), 10))
                  .filter((n) => Number.isFinite(n) && n > 0),
              ),
            )
          : [];
      await withStepUp((stepUpToken) =>
        request(
          `/api/open/v1/plugins/${encodeURIComponent(pid)}/domain-scope`,
          {
            method: "PUT",
            ...stepUpHeaders(stepUpToken),
            body: {
              domain_scope: domainScopeValue,
              domain_ids: parsedIds,
            },
          },
        ),
      );
      setDomainScopePlugin(null);
      toast.success(t("page.open_platform.plugins.domain_scope_saved"));
      await loadPlugins();
    } catch (err: unknown) {
      if (!isStepUpCancelled(err)) toast.error(lifecycleErrorMessage(err));
    } finally {
      setSavingDomainScope(false);
    }
  };

  const handleSetDefaultCapability = async (cap: string, pluginId: string) => {
    const key = `${cap}:${pluginId}`;
    setSettingDefaultCapKey(key);
    try {
      await request(
        `/api/open/v1/plugins/capabilities/${encodeURIComponent(cap)}/default`,
        {
          method: "PUT",
          body: { plugin_id: pluginId },
        },
      );
      toast.success(t("page.open_platform.plugins.capability_default_saved"));
      await loadCapabilities();
    } catch (err: unknown) {
      toast.error(errorMessage(err));
    } finally {
      setSettingDefaultCapKey(null);
    }
  };

  useEffect(() => {
    void loadPlugins();
    void loadSafeMode();
    void loadCatalogUpdates();
  }, [loadPlugins, loadSafeMode, loadCatalogUpdates]);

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
    setConfigLoadError(null);
    setConfigDecryptionResetRequired(false);
    try {
      const res = await request<{
        config?: Record<string, unknown>;
        configured_secrets?: Record<string, boolean>;
        decryption_reset_required?: boolean;
      }>(`/api/open/v1/plugins/${encodeURIComponent(pid)}/config`, {
        cache: "no-store",
      });
      if (res.config) {
        setConfigDraft(res.config);
      }
      setConfigSecrets(res.configured_secrets ?? {});
      if (res.decryption_reset_required) {
        setConfigDecryptionResetRequired(true);
      }
    } catch (err: unknown) {
      setConfigLoadError(
        errorMessage(err) || t("page.open_platform.plugins.config_load_error"),
      );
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
      await withStepUp((stepUpToken) =>
        request(`/api/open/v1/plugins/${encodeURIComponent(pid)}/rollback`, {
          method: "POST",
          ...stepUpHeaders(stepUpToken),
          body: { version },
        }),
      );
      toast.success(
        t("page.open_platform.plugins.rollback_succeeded", { version }),
      );
      setVersionsPlugin(null);
      await loadPlugins();
    } catch (err: unknown) {
      if (!isStepUpCancelled(err)) toast.error(lifecycleErrorMessage(err));
    } finally {
      setRollingBackVersion(null);
    }
  };

  const runRestore = async (plugin: PluginRecord, approveExpanded: boolean) => {
    const pid = getPluginId(plugin);
    setRestoringPluginId(pid);
    try {
      // Step-Up is only demanded for some plugins (re-approval, staged
      // upgrade, UI surface): let the backend decide and retry once.
      await withStepUp((stepUpToken) =>
        request(`/api/open/v1/plugins/${encodeURIComponent(pid)}/restore`, {
          method: "POST",
          ...stepUpHeaders(stepUpToken),
          body: approveExpanded ? { approve_expanded: true } : {},
        }),
      );
      toast.success(t("page.open_platform.plugins.restore_succeeded"));
      await loadPlugins();
    } catch (err: unknown) {
      if (isStepUpCancelled(err)) return;
      if (!approveExpanded && isReapprovalRequiredError(err)) {
        // The plugin asks for expanded permissions: make the admin confirm.
        setReapprovalPlugin(plugin);
        setReapprovalConfirmed(false);
        return;
      }
      toast.error(lifecycleErrorMessage(err));
    } finally {
      setRestoringPluginId(null);
    }
  };

  const handleOneClickRestore = (plugin: PluginRecord) =>
    runRestore(plugin, false);

  const handleInstallFromCatalog = async (entry: CatalogPluginEntry) => {
    const targetVersion = getCatalogPluginVersion(entry);
    const installed = plugins.find((p) => getPluginId(p) === entry.id);
    const installedVer =
      installed?.active_version ??
      installed?.version ??
      installed?.manifest?.version ??
      entry.installed_version;
    const isUpgrade =
      Boolean(entry.upgrade_available) ||
      Boolean(
        (installed || entry.installed) &&
        targetVersion !== "-" &&
        installedVer !== targetVersion,
      );
    setInstallingCatalogId(entry.id);
    try {
      await withStepUp((stepUpToken) =>
        request("/api/open/v1/plugins/install-from-catalog", {
          method: "POST",
          ...stepUpHeaders(stepUpToken),
          body: {
            id: entry.id,
            ...(targetVersion !== "-" ? { version: targetVersion } : {}),
            ...(entry.source_id !== undefined
              ? { source_id: entry.source_id }
              : {}),
          },
        }),
      );
      toast.success(
        isUpgrade
          ? t("page.open_platform.plugins.upgrade_succeeded", {
              defaultValue: "插件已升级",
            })
          : t("page.open_platform.plugins.catalog_install_succeeded", {
              defaultValue: "插件 {{name}} 已安装",
              name: entry.name || entry.id,
            }),
      );
      await Promise.all([
        loadPlugins(),
        loadCatalogUpdates(),
        loadCatalogEntries(),
      ]);
    } catch (err: unknown) {
      if (!isStepUpCancelled(err)) toast.error(lifecycleErrorMessage(err));
    } finally {
      setInstallingCatalogId(null);
    }
  };

  const handleUpgradeFromCatalog = async (plugin: PluginRecord) => {
    const pid = getPluginId(plugin);
    setUpgradingPluginId(pid);
    try {
      const res = await withStepUp((stepUpToken) =>
        request<{ plugin?: { status?: string } }>(
          `/api/open/v1/plugins/${encodeURIComponent(pid)}/upgrade-from-catalog`,
          {
            method: "POST",
            ...stepUpHeaders(stepUpToken),
            body: {},
          },
        ),
      );
      if (res?.plugin?.status === "pending_reapproval") {
        toast.warning(t("page.open_platform.plugins.upgrade_staged"));
      } else {
        toast.success(t("page.open_platform.plugins.upgrade_succeeded"));
      }
      await Promise.all([loadPlugins(), loadCatalogUpdates()]);
    } catch (err: unknown) {
      if (!isStepUpCancelled(err)) toast.error(lifecycleErrorMessage(err));
    } finally {
      setUpgradingPluginId(null);
    }
  };

  const handleToggleAutoUpdate = async (
    plugin: PluginRecord,
    next: boolean,
  ) => {
    const pid = getPluginId(plugin);
    setTogglingAutoUpdateId(pid);
    try {
      await withStepUp((stepUpToken) =>
        request(`/api/open/v1/plugins/${encodeURIComponent(pid)}/auto-update`, {
          method: "POST",
          ...stepUpHeaders(stepUpToken),
          body: { auto_update: next },
        }),
      );
      toast.success(t("page.open_platform.plugins.auto_update_saved"));
      await loadPlugins();
    } catch (err: unknown) {
      if (!isStepUpCancelled(err)) toast.error(lifecycleErrorMessage(err));
    } finally {
      setTogglingAutoUpdateId(null);
    }
  };

  const handleSyncCatalogSource = async (source: CatalogSourceRecord) => {
    const sid = String(source.id);
    setSyncingSourceId(sid);
    try {
      await request(
        `/api/open/v1/plugins/catalog-sources/${encodeURIComponent(sid)}/sync`,
        {
          method: "POST",
          body: {},
        },
      );
      toast.success(t("page.open_platform.plugins.catalog_source_synced"));
      await Promise.all([loadCatalogAndTrust(), loadCatalogUpdates()]);
    } catch (err: unknown) {
      toast.error(errorMessage(err));
    } finally {
      setSyncingSourceId(null);
    }
  };

  const handleAddCatalogSourceSubmit = (e: FormEvent) => {
    e.preventDefault();
    const name = newSourceName.trim();
    const indexUrl = newSourceUrl.trim();
    const publisher = newSourcePublisher.trim();
    const publicKeyB64 = newSourcePublicKey.trim();
    if (!name || !indexUrl || !publisher || !publicKeyB64) return;
    const payload = {
      name,
      index_url: indexUrl,
      publisher,
      public_key_b64: publicKeyB64,
    };
    void (async () => {
      try {
        // A non-super admin gets 403 FORBIDDEN first and is never prompted.
        await withStepUp((stepUpToken) =>
          request("/api/open/v1/plugins/catalog-sources", {
            method: "POST",
            ...stepUpHeaders(stepUpToken),
            body: payload,
          }),
        );
        toast.success(t("page.open_platform.plugins.catalog_source_added"));
        setNewSourceName("");
        setNewSourceUrl("");
        setNewSourcePublisher("");
        setNewSourcePublicKey("");
        await Promise.all([loadCatalogAndTrust(), loadCatalogUpdates()]);
      } catch (err: unknown) {
        if (!isStepUpCancelled(err)) toast.error(lifecycleErrorMessage(err));
      }
    })();
  };

  const handleDeleteCatalogSource = async (source: CatalogSourceRecord) => {
    try {
      await withStepUp((stepUpToken) =>
        request(
          `/api/open/v1/plugins/catalog-sources/${encodeURIComponent(String(source.id))}`,
          {
            method: "DELETE",
            ...stepUpHeaders(stepUpToken),
          },
        ),
      );
      toast.success(t("page.open_platform.plugins.catalog_source_deleted"));
      await Promise.all([loadCatalogAndTrust(), loadCatalogUpdates()]);
    } catch (err: unknown) {
      if (!isStepUpCancelled(err)) toast.error(lifecycleErrorMessage(err));
    }
  };

  const handleAddTrustedPublisherSubmit = (e: FormEvent) => {
    e.preventDefault();
    const publisher = newPublisherName.trim();
    const publicKeyB64 = newPublisherPublicKey.trim();
    if (!publisher || !publicKeyB64) return;
    setStepUpAction({
      kind: "add_trusted_publisher",
      payload: {
        publisher,
        public_key_b64: publicKeyB64,
      },
    });
  };

  const handleConfirmReapproval = () => {
    if (!reapprovalPlugin || !reapprovalConfirmed) return;
    const plugin = reapprovalPlugin;
    // Close first: the Step-Up dialog must not stack on this one.
    setReapprovalPlugin(null);
    setReapprovalConfirmed(false);
    void runRestore(plugin, true);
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
    // A non-super admin gets 403 FORBIDDEN from the lifecycle actions here.
    const errorMessage = lifecycleErrorMessage;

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
    } else if (action.kind === "add_trusted_publisher") {
      try {
        await request("/api/open/v1/plugins/trusted-publishers", {
          method: "POST",
          headers: { "X-UrMail-Step-Up": stepUpToken },
          body: action.payload,
        });
        toast.success(t("page.open_platform.plugins.publisher_added"));
        setNewPublisherName("");
        setNewPublisherPublicKey("");
        await loadCatalogAndTrust();
      } catch (err: unknown) {
        toast.error(errorMessage(err));
      }
    } else if (action.kind === "revoke_trusted_publisher") {
      try {
        await request(
          `/api/open/v1/plugins/trusted-publishers/${encodeURIComponent(action.publisher)}/revoke`,
          {
            method: "POST",
            headers: { "X-UrMail-Step-Up": stepUpToken },
            body: {},
          },
        );
        toast.success(t("page.open_platform.plugins.publisher_revoked"));
        await loadCatalogAndTrust();
      } catch (err: unknown) {
        toast.error(errorMessage(err));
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

  const catalogUpdateMap = useMemo(() => {
    const map = new Map<string, CatalogUpdateRecord>();
    for (const item of catalogUpdates) {
      if (item?.id) {
        map.set(item.id, item);
      }
    }
    return map;
  }, [catalogUpdates]);

  return (
    <div className="space-y-6">
      <WorkspaceAIAdminPanel canWrite={canWritePlugins} />
      {devMode && (
        <div
          role="alert"
          className="rounded-md border border-amber-500/50 bg-amber-500/10 p-4 text-amber-800 dark:text-amber-300"
        >
          <div className="flex items-start gap-2.5">
            <AlertTriangle className="h-5 w-5 shrink-0 mt-0.5 text-amber-600 dark:text-amber-400" />
            <div className="space-y-1 flex-1">
              <div className="text-sm font-semibold">
                {t("page.open_platform.plugins.dev_mode_banner_title")}
              </div>
              <p className="text-xs opacity-90">
                {t("page.open_platform.plugins.dev_mode_banner_desc")}
              </p>
            </div>
          </div>
        </div>
      )}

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
                  setCatalogTrustOpen(true);
                  void loadCatalogAndTrust();
                }}
              >
                <ShieldCheck className="h-3.5 w-3.5" />
                {t("page.open_platform.plugins.catalog_and_trust")}
              </Button>
            )}
            {canReadPlugins && (
              <Button
                variant="outline"
                size="sm"
                className="h-8 gap-1.5 text-xs"
                onClick={() => {
                  setCapabilitiesOpen(true);
                  void loadCapabilities();
                }}
              >
                <Layers className="h-3.5 w-3.5" />
                {t("page.open_platform.plugins.capabilities")}
              </Button>
            )}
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
                void loadCatalogUpdates();
                if (activeView === "catalog") {
                  void loadCatalogEntries();
                }
              }}
              disabled={loadingPlugins || loadingCatalogEntries}
            >
              <RefreshCw
                className={`h-3.5 w-3.5 ${loadingPlugins || loadingCatalogEntries ? "animate-spin" : ""}`}
              />
              {t("action.refresh")}
            </Button>
          </div>
        </CardHeader>
        <CardContent className="space-y-4">
          <ConsoleTabs
            tabs={[
              {
                id: "installed" as const,
                label: t("page.open_platform.plugins.tab_installed", {
                  defaultValue: "已安装插件",
                }),
                icon: Blocks,
              },
              {
                id: "catalog" as const,
                label: t("page.open_platform.plugins.tab_catalog", {
                  defaultValue: "插件目录",
                }),
                icon: Store,
              },
            ]}
            value={activeView}
            onChange={(next) => {
              setActiveView(next);
              if (next === "catalog") {
                void loadCatalogEntries();
              }
            }}
            ariaLabel={t("page.open_platform.plugins.tabs_aria", {
              defaultValue: "插件视图切换",
            })}
          />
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

          {activeView === "catalog" ? (
            loadingCatalogEntries ? (
              <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
                <Skeleton className="h-44 w-full" />
                <Skeleton className="h-44 w-full" />
                <Skeleton className="h-44 w-full" />
              </div>
            ) : catalogEntriesError ? (
              <div className="rounded-md border border-destructive/30 bg-destructive/10 p-3 text-sm text-destructive flex items-center justify-between gap-2">
                <span>{catalogEntriesError}</span>
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  onClick={() => void loadCatalogEntries()}
                >
                  {t("action.retry", { defaultValue: "重试" })}
                </Button>
              </div>
            ) : catalogEntries.length === 0 ? (
              <EmptyState
                icon={<Store className="h-6 w-6" />}
                title={t("page.open_platform.plugins.catalog_empty_title", {
                  defaultValue: "暂无可用目录插件",
                })}
                description={t(
                  "page.open_platform.plugins.catalog_empty_desc",
                  {
                    defaultValue:
                      "可在「目录与信任管理」中同步已订阅目录源，或点击右上角上传本地 .urplug 包。",
                  },
                )}
              />
            ) : (
              <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
                {catalogEntries.map((entry) => {
                  const installed = plugins.find(
                    (p) => getPluginId(p) === entry.id,
                  );
                  const catalogVersion = getCatalogPluginVersion(entry);
                  const installedVersion =
                    installed?.active_version ??
                    installed?.version ??
                    installed?.manifest?.version ??
                    entry.installed_version;
                  const isInstalled = Boolean(installed || entry.installed);
                  const hasUpgrade =
                    Boolean(entry.upgrade_available) ||
                    (isInstalled &&
                      Boolean(installedVersion) &&
                      catalogVersion !== "-" &&
                      installedVersion !== catalogVersion);
                  const isCompatible = entry.compatible !== false;
                  const isBusy = installingCatalogId === entry.id;

                  return (
                    <div
                      key={`${entry.source_id ?? "default"}-${entry.id}`}
                      className="flex flex-col justify-between rounded-lg border p-4 space-y-3 bg-card"
                    >
                      <div className="space-y-2">
                        <div className="flex items-start justify-between gap-2">
                          <div className="min-w-0">
                            <div className="text-sm font-semibold truncate flex items-center gap-1.5">
                              <Blocks className="h-4 w-4 text-primary shrink-0" />
                              <span className="truncate">
                                {entry.name || entry.id}
                              </span>
                            </div>
                            <div className="text-xs font-mono text-muted-foreground truncate">
                              {entry.id}
                            </div>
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
                        <div className="flex flex-wrap items-center gap-1.5">
                          {isCompatible ? (
                            entry.warning_untested ? (
                              <Badge
                                variant="warning"
                                className="text-[11px] gap-1"
                              >
                                <AlertTriangle className="h-3 w-3" />
                                {t(
                                  "page.open_platform.plugins.compat_untested",
                                  {
                                    defaultValue: "未完整验证",
                                  },
                                )}
                              </Badge>
                            ) : (
                              <Badge
                                variant="success"
                                className="text-[11px] gap-1"
                              >
                                <CheckCircle2 className="h-3 w-3" />
                                {t("page.open_platform.plugins.compat_ok", {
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
                              {t(
                                "page.open_platform.plugins.compat_incompatible",
                                {
                                  defaultValue: "不兼容",
                                },
                              )}
                            </Badge>
                          )}
                          {isInstalled && (
                            <Badge variant="outline" className="text-[11px]">
                              {t("page.open_platform.plugins.installed_badge", {
                                defaultValue: "已安装",
                              })}
                              {installedVersion ? ` v${installedVersion}` : ""}
                            </Badge>
                          )}
                        </div>
                        {entry.description && (
                          <p className="text-xs text-muted-foreground line-clamp-2">
                            {entry.description}
                          </p>
                        )}
                        <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-[11px] text-muted-foreground">
                          {entry.publisher && (
                            <span>
                              {t("page.open_platform.plugins.publisher", {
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
                              {t("page.open_platform.plugins.catalog_source", {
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
                      </div>
                      {canWritePlugins && (
                        <div>
                          {hasUpgrade ? (
                            <Button
                              type="button"
                              size="sm"
                              className="w-full"
                              disabled={!isCompatible || isBusy}
                              onClick={() =>
                                void handleInstallFromCatalog(entry)
                              }
                            >
                              <ArrowUpCircle className="h-4 w-4 mr-1.5" />
                              {isBusy
                                ? t("page.open_platform.plugins.upgrading", {
                                    defaultValue: "升级中…",
                                  })
                                : t(
                                    "page.open_platform.plugins.catalog_upgrade",
                                    {
                                      defaultValue: "升级",
                                    },
                                  )}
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
                              {t(
                                "page.open_platform.plugins.already_installed",
                                {
                                  defaultValue: "已安装最新版",
                                },
                              )}
                            </Button>
                          ) : (
                            <Button
                              type="button"
                              size="sm"
                              className="w-full"
                              disabled={!isCompatible || isBusy}
                              onClick={() =>
                                void handleInstallFromCatalog(entry)
                              }
                            >
                              <Download className="h-4 w-4 mr-1.5" />
                              {isBusy
                                ? t("page.open_platform.plugins.installing", {
                                    defaultValue: "安装中…",
                                  })
                                : t(
                                    "page.open_platform.plugins.catalog_install",
                                    {
                                      defaultValue: "安装插件",
                                    },
                                  )}
                            </Button>
                          )}
                        </div>
                      )}
                    </div>
                  );
                })}
              </div>
            )
          ) : loadingPlugins ? (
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
                  const catalogUpdate = catalogUpdateMap.get(pid);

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
                                className="border-[var(--um-warning-border)] text-[var(--um-warning-text)]"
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
                            {catalogUpdate && (
                              <Badge
                                variant="outline"
                                className="border-blue-500/40 bg-blue-500/10 text-blue-700 dark:text-blue-300"
                              >
                                {t(
                                  "page.open_platform.plugins.compatible_update_badge",
                                  { version: catalogUpdate.release.version },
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
                          {canWritePlugins && catalogUpdate && (
                            <Button
                              variant="default"
                              size="sm"
                              className="h-7 text-xs gap-1"
                              disabled={upgradingPluginId === pid}
                              onClick={() =>
                                void handleUpgradeFromCatalog(plugin)
                              }
                            >
                              <ArrowUpCircle className="h-3.5 w-3.5" />
                              {t(
                                "page.open_platform.plugins.upgrade_from_catalog",
                              )}
                            </Button>
                          )}
                          {canWritePlugins &&
                            plugin.status === "ready_to_restore" && (
                              <SuperAdminHint allowed={isSuperAdmin}>
                                <Button
                                  variant="default"
                                  size="sm"
                                  className="h-7 text-xs gap-1"
                                  disabled={
                                    restoringPluginId === pid || !isSuperAdmin
                                  }
                                  onClick={() =>
                                    void handleOneClickRestore(plugin)
                                  }
                                >
                                  <RotateCcw className="h-3.5 w-3.5" />
                                  {t("page.open_platform.plugins.restore")}
                                </Button>
                              </SuperAdminHint>
                            )}
                          {canWritePlugins &&
                            plugin.status === "pending_reapproval" && (
                              <SuperAdminHint allowed={isSuperAdmin}>
                                <Button
                                  variant="outline"
                                  size="sm"
                                  className="h-7 text-xs gap-1 border-[var(--um-warning-border)] text-[var(--um-warning-text)]"
                                  disabled={
                                    restoringPluginId === pid || !isSuperAdmin
                                  }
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
                              </SuperAdminHint>
                            )}
                          {canWritePlugins &&
                            plugin.approved_by_operator === false && (
                              <SuperAdminHint allowed={isSuperAdmin}>
                                <Button
                                  variant="outline"
                                  size="sm"
                                  className="h-7 text-xs gap-1"
                                  disabled={!isSuperAdmin}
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
                              </SuperAdminHint>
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
                          {canWritePlugins && (
                            <Button
                              variant="outline"
                              size="sm"
                              className="h-7 text-xs gap-1"
                              onClick={() => openDomainScopeDialog(plugin)}
                            >
                              <Globe className="h-3.5 w-3.5" />
                              {t("page.open_platform.plugins.domain_scope")}
                            </Button>
                          )}
                          {canReadPlugins && (
                            <Button
                              variant="outline"
                              size="sm"
                              className="h-7 text-xs gap-1"
                              onClick={() => setVisibilityPlugin(plugin)}
                            >
                              <Eye className="h-3.5 w-3.5" />
                              {t("page.open_platform.plugins.visibility_title")}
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
                          <label className="inline-flex items-center gap-1.5 text-xs text-muted-foreground">
                            <span>
                              {t("page.open_platform.plugins.auto_update")}
                            </span>
                            <SuperAdminHint allowed={isSuperAdmin}>
                              <Switch
                                checked={Boolean(plugin.auto_update)}
                                disabled={
                                  !canWritePlugins ||
                                  !isSuperAdmin ||
                                  togglingAutoUpdateId === pid
                                }
                                onCheckedChange={(next) =>
                                  void handleToggleAutoUpdate(plugin, next)
                                }
                                aria-label={`${t("page.open_platform.plugins.auto_update")} ${pid}`}
                              />
                            </SuperAdminHint>
                          </label>
                          {/* Disabling stays a plain plugins:write action. */}
                          <SuperAdminHint allowed={isSuperAdmin || isActive}>
                            <Switch
                              checked={isActive}
                              disabled={
                                !canWritePlugins || (!isSuperAdmin && !isActive)
                              }
                              onCheckedChange={() =>
                                void handleTogglePlugin(plugin)
                              }
                              aria-label={pid}
                            />
                          </SuperAdminHint>
                          {canWritePlugins && (
                            <SuperAdminHint allowed={isSuperAdmin}>
                              <Button
                                variant="ghost"
                                size="sm"
                                className="h-7 text-xs text-destructive"
                                disabled={!isSuperAdmin}
                                onClick={() =>
                                  setStepUpAction({ kind: "uninstall", plugin })
                                }
                              >
                                <Trash2 className="h-3.5 w-3.5" />
                              </Button>
                            </SuperAdminHint>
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
        {(() => {
          const configPid = configPlugin ? getPluginId(configPlugin) : "";
          return (
            <DialogContent className="max-w-lg max-h-[85vh] overflow-y-auto">
              <DialogHeader>
                <DialogTitle>
                  {t("page.open_platform.plugins.configure_title", {
                    name: configPlugin
                      ? t(`plugin.${configPid}.name`, {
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
                {configLoadError && (
                  <div
                    role="alert"
                    className="flex items-start gap-2 rounded-md border border-destructive/40 bg-destructive/10 px-3 py-2 text-xs text-destructive"
                  >
                    <AlertTriangle className="h-4 w-4 shrink-0 mt-0.5" />
                    <span>{configLoadError}</span>
                  </div>
                )}
                {configDecryptionResetRequired && (
                  <div
                    role="alert"
                    className="flex items-start gap-2 rounded-md border border-amber-500/40 bg-amber-500/10 px-3 py-2 text-xs text-amber-700 dark:text-amber-300"
                  >
                    <AlertTriangle className="h-4 w-4 shrink-0 mt-0.5" />
                    <span>
                      {t(
                        "page.open_platform.plugins.config_decryption_reset_required",
                      )}
                    </span>
                  </div>
                )}
                <JsonSchemaForm
                  schema={configPlugin?.manifest?.config_schema}
                  value={configDraft}
                  configuredFields={configSecrets}
                  i18nPrefix={
                    configPlugin ? `plugin.${configPid}.config` : undefined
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
          );
        })()}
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

      {/* Workspace Visibility Dialog */}
      <Dialog
        open={Boolean(visibilityPlugin)}
        onOpenChange={(open) => {
          if (!open) setVisibilityPlugin(null);
        }}
      >
        <DialogContent className="max-w-lg max-h-[85vh] overflow-y-auto p-0 border-0 bg-transparent shadow-none">
          <DialogHeader className="sr-only">
            <DialogTitle>
              {t("page.open_platform.plugins.visibility_title")}
            </DialogTitle>
          </DialogHeader>
          {visibilityPlugin && (
            <PluginVisibilityPanel
              pluginId={getPluginId(visibilityPlugin)}
              pluginName={t(`plugin.${getPluginId(visibilityPlugin)}.name`, {
                defaultValue: getPluginName(visibilityPlugin),
              })}
              canWrite={canWritePlugins}
            />
          )}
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
                      <SuperAdminHint allowed={isSuperAdmin}>
                        <Button
                          type="button"
                          variant="outline"
                          size="sm"
                          className="h-7 text-xs gap-1 shrink-0"
                          disabled={
                            rollingBackVersion === pkg.version || !isSuperAdmin
                          }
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
                      </SuperAdminHint>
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
                    "diff_added_provider_access",
                    reapprovalPlugin.permission_diff?.added_provider_access,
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
                <div className="rounded-md border border-[var(--um-success-border)] bg-[var(--um-success-fill)] p-3 space-y-1.5">
                  <div className="font-semibold text-[var(--um-success-text)]">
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
                  <div className="font-semibold text-blue-700 dark:text-blue-400">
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

      {/* Catalog & Trust Management Dialog */}
      <Dialog
        open={catalogTrustOpen}
        onOpenChange={(open) => {
          setCatalogTrustOpen(open);
        }}
      >
        <DialogContent className="max-w-2xl max-h-[85vh] overflow-y-auto">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              <ShieldCheck className="h-4 w-4 text-primary" />
              {t("page.open_platform.plugins.catalog_and_trust_title")}
            </DialogTitle>
            <DialogDescription>
              {t("page.open_platform.plugins.catalog_and_trust_desc")}
            </DialogDescription>
          </DialogHeader>

          {loadingCatalogTrust ? (
            <Skeleton className="h-32 w-full" />
          ) : (
            <div className="space-y-6 text-xs">
              {/* Catalog Sources */}
              <div className="space-y-3">
                <div className="text-sm font-semibold">
                  {t("page.open_platform.plugins.catalog_sources_title")}
                </div>
                {catalogSources.length === 0 ? (
                  <p className="text-muted-foreground">
                    {t("page.open_platform.plugins.catalog_sources_empty")}
                  </p>
                ) : (
                  <div className="space-y-2">
                    {catalogSources.map((src) => {
                      const sid = String(src.id);
                      return (
                        <div
                          key={sid}
                          className="flex flex-wrap items-start justify-between gap-2 rounded-md border p-3"
                        >
                          <div className="space-y-1 min-w-0 flex-1">
                            <div className="flex flex-wrap items-center gap-1.5">
                              <span className="font-semibold">{src.name}</span>
                              <Badge
                                variant={src.enabled ? "success" : "secondary"}
                                className="text-[10px]"
                              >
                                {src.enabled
                                  ? t(
                                      "page.open_platform.plugins.catalog_source_enabled",
                                    )
                                  : t(
                                      "page.open_platform.plugins.catalog_source_disabled",
                                    )}
                              </Badge>
                              <span className="font-mono text-[11px] text-muted-foreground">
                                {src.publisher}
                              </span>
                            </div>
                            <div className="font-mono text-[11px] text-muted-foreground break-all">
                              {src.index_url}
                            </div>
                            {src.last_synced_at && (
                              <div className="text-[11px] text-muted-foreground">
                                {formatH23DateTime(src.last_synced_at)}
                              </div>
                            )}
                            {src.last_error && (
                              <div className="text-[11px] text-destructive">
                                {t("page.open_platform.plugins.last_error")}:{" "}
                                {src.last_error}
                              </div>
                            )}
                          </div>
                          {canWritePlugins && (
                            <div className="flex items-center gap-1.5 shrink-0">
                              <Button
                                type="button"
                                variant="outline"
                                size="sm"
                                className="h-7 text-xs gap-1"
                                disabled={syncingSourceId === sid}
                                onClick={() =>
                                  void handleSyncCatalogSource(src)
                                }
                              >
                                <RefreshCw
                                  className={`h-3 w-3 ${syncingSourceId === sid ? "animate-spin" : ""}`}
                                />
                                {t(
                                  "page.open_platform.plugins.catalog_sync_source",
                                )}
                              </Button>
                              <SuperAdminHint allowed={isSuperAdmin}>
                                <Button
                                  type="button"
                                  variant="ghost"
                                  size="sm"
                                  className="h-7 text-xs text-destructive"
                                  disabled={!isSuperAdmin}
                                  onClick={() =>
                                    void handleDeleteCatalogSource(src)
                                  }
                                >
                                  <Trash2 className="h-3.5 w-3.5" />
                                  <span className="sr-only">
                                    {t(
                                      "page.open_platform.plugins.catalog_delete_source",
                                    )}
                                  </span>
                                </Button>
                              </SuperAdminHint>
                            </div>
                          )}
                        </div>
                      );
                    })}
                  </div>
                )}

                {canWritePlugins && (
                  <form
                    onSubmit={handleAddCatalogSourceSubmit}
                    className="grid grid-cols-1 sm:grid-cols-2 gap-2 rounded-md border bg-muted/20 p-3"
                  >
                    <Input
                      value={newSourceName}
                      onChange={(e) => setNewSourceName(e.target.value)}
                      placeholder={t(
                        "page.open_platform.plugins.catalog_source_name",
                      )}
                      required
                    />
                    <Input
                      value={newSourceUrl}
                      onChange={(e) => setNewSourceUrl(e.target.value)}
                      placeholder={t(
                        "page.open_platform.plugins.catalog_source_index_url",
                      )}
                      required
                    />
                    <Input
                      value={newSourcePublisher}
                      onChange={(e) => setNewSourcePublisher(e.target.value)}
                      placeholder={t(
                        "page.open_platform.plugins.catalog_source_publisher",
                      )}
                      required
                    />
                    <Input
                      value={newSourcePublicKey}
                      onChange={(e) => setNewSourcePublicKey(e.target.value)}
                      placeholder={t(
                        "page.open_platform.plugins.catalog_source_public_key",
                      )}
                      required
                    />
                    <div className="sm:col-span-2 flex justify-end">
                      <SuperAdminHint allowed={isSuperAdmin}>
                        <Button
                          type="submit"
                          size="sm"
                          className="h-7 text-xs"
                          disabled={!isSuperAdmin}
                        >
                          {t("page.open_platform.plugins.catalog_add_source")}
                        </Button>
                      </SuperAdminHint>
                    </div>
                  </form>
                )}
              </div>

              {/* Trusted Publishers */}
              <div className="space-y-3 border-t pt-4">
                <div className="text-sm font-semibold">
                  {t("page.open_platform.plugins.trusted_publishers_title")}
                </div>
                {trustedPublishers.length === 0 ? (
                  <p className="text-muted-foreground">
                    {t("page.open_platform.plugins.trusted_publishers_empty")}
                  </p>
                ) : (
                  <div className="space-y-2">
                    {trustedPublishers.map((pub) => {
                      const isRevoked = Boolean(pub.revoked_at);
                      return (
                        <div
                          key={pub.publisher}
                          className="flex flex-wrap items-center justify-between gap-2 rounded-md border p-3"
                        >
                          <div className="space-y-1 min-w-0 flex-1">
                            <div className="flex flex-wrap items-center gap-1.5">
                              <span className="font-mono font-semibold">
                                {pub.publisher}
                              </span>
                              {pub.builtin && (
                                <Badge
                                  variant="secondary"
                                  className="text-[10px]"
                                >
                                  {t(
                                    "page.open_platform.plugins.publisher_builtin",
                                  )}
                                </Badge>
                              )}
                              <Badge
                                variant={isRevoked ? "destructive" : "success"}
                                className="text-[10px]"
                              >
                                {isRevoked
                                  ? t(
                                      "page.open_platform.plugins.publisher_revoked_status",
                                    )
                                  : t(
                                      "page.open_platform.plugins.publisher_active",
                                    )}
                              </Badge>
                            </div>
                            <div className="font-mono text-[11px] text-muted-foreground truncate">
                              {pub.public_key_b64}
                            </div>
                            <div className="text-[11px] text-muted-foreground">
                              {formatH23DateTime(pub.added_at)}
                            </div>
                          </div>
                          {canWritePlugins && !isRevoked && (
                            <Button
                              type="button"
                              variant="outline"
                              size="sm"
                              className="h-7 text-xs text-destructive shrink-0"
                              onClick={() =>
                                setStepUpAction({
                                  kind: "revoke_trusted_publisher",
                                  publisher: pub.publisher,
                                })
                              }
                            >
                              {t("page.open_platform.plugins.publisher_revoke")}
                            </Button>
                          )}
                        </div>
                      );
                    })}
                  </div>
                )}

                {canWritePlugins && (
                  <form
                    onSubmit={handleAddTrustedPublisherSubmit}
                    className="grid grid-cols-1 sm:grid-cols-2 gap-2 rounded-md border bg-muted/20 p-3"
                  >
                    <Input
                      value={newPublisherName}
                      onChange={(e) => setNewPublisherName(e.target.value)}
                      placeholder={t(
                        "page.open_platform.plugins.publisher_name",
                      )}
                      required
                    />
                    <Input
                      value={newPublisherPublicKey}
                      onChange={(e) => setNewPublisherPublicKey(e.target.value)}
                      placeholder={t(
                        "page.open_platform.plugins.publisher_public_key",
                      )}
                      required
                    />
                    <div className="sm:col-span-2 flex justify-end">
                      <Button type="submit" size="sm" className="h-7 text-xs">
                        {t("page.open_platform.plugins.publisher_add")}
                      </Button>
                    </div>
                  </form>
                )}
              </div>
            </div>
          )}

          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              onClick={() => setCatalogTrustOpen(false)}
            >
              {t("action.close")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <Dialog
        open={Boolean(domainScopePlugin)}
        onOpenChange={(open) => {
          if (!open) setDomainScopePlugin(null);
        }}
      >
        <DialogContent className="max-w-md">
          <DialogHeader>
            <DialogTitle>
              {t("page.open_platform.plugins.domain_scope_title", {
                name: domainScopePlugin ? getPluginName(domainScopePlugin) : "",
              })}
            </DialogTitle>
            <DialogDescription>
              {t("page.open_platform.plugins.domain_scope_desc")}
            </DialogDescription>
          </DialogHeader>
          <form
            onSubmit={(e) => void handleSaveDomainScope(e)}
            className="space-y-4"
          >
            <div className="flex flex-col gap-2">
              <label className="inline-flex items-center gap-2 text-sm cursor-pointer">
                <input
                  type="radio"
                  name="plugin_domain_scope"
                  value="all"
                  checked={domainScopeValue === "all"}
                  onChange={() => setDomainScopeValue("all")}
                />
                <span>{t("page.open_platform.plugins.domain_scope_all")}</span>
              </label>
              <label className="inline-flex items-center gap-2 text-sm cursor-pointer">
                <input
                  type="radio"
                  name="plugin_domain_scope"
                  value="selected"
                  checked={domainScopeValue === "selected"}
                  onChange={() => setDomainScopeValue("selected")}
                />
                <span>
                  {t("page.open_platform.plugins.domain_scope_selected")}
                </span>
              </label>
            </div>
            {domainScopeValue === "selected" && (
              <div className="space-y-1.5">
                <label
                  htmlFor="plugin-domain-ids-input"
                  className="text-xs font-medium text-muted-foreground"
                >
                  {t("page.open_platform.plugins.domain_scope_ids_label")}
                </label>
                <Input
                  id="plugin-domain-ids-input"
                  value={domainIdsInput}
                  onChange={(e) => setDomainIdsInput(e.target.value)}
                  placeholder={t(
                    "page.open_platform.plugins.domain_scope_ids_placeholder",
                  )}
                />
              </div>
            )}
            <DialogFooter>
              <Button
                type="button"
                variant="outline"
                onClick={() => setDomainScopePlugin(null)}
              >
                {t("action.cancel")}
              </Button>
              <SuperAdminHint allowed={isSuperAdmin}>
                <Button
                  type="submit"
                  disabled={savingDomainScope || !isSuperAdmin}
                >
                  {t("action.save")}
                </Button>
              </SuperAdminHint>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      <Dialog
        open={capabilitiesOpen}
        onOpenChange={(open) => {
          setCapabilitiesOpen(open);
        }}
      >
        <DialogContent className="max-w-3xl max-h-[85vh] overflow-y-auto">
          <DialogHeader>
            <DialogTitle>
              {t("page.open_platform.plugins.capabilities_title")}
            </DialogTitle>
            <DialogDescription>
              {t("page.open_platform.plugins.capabilities_desc")}
            </DialogDescription>
          </DialogHeader>
          {loadingCapabilities ? (
            <div className="space-y-2 py-2">
              <Skeleton className="h-8 w-full" />
              <Skeleton className="h-8 w-full" />
            </div>
          ) : capabilities.length === 0 ? (
            <EmptyState
              icon={<Layers className="h-6 w-6 text-muted-foreground" />}
              title={t("page.open_platform.plugins.capabilities_empty")}
            />
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>
                    {t("page.open_platform.plugins.capability_col_capability")}
                  </TableHead>
                  <TableHead>
                    {t("page.open_platform.plugins.capability_col_plugin")}
                  </TableHead>
                  <TableHead>
                    {t("page.open_platform.plugins.capability_col_scope")}
                  </TableHead>
                  <TableHead>
                    {t("page.open_platform.plugins.capability_col_priority")}
                  </TableHead>
                  <TableHead>
                    {t("page.open_platform.plugins.capability_col_status")}
                  </TableHead>
                  <TableHead className="text-right" />
                </TableRow>
              </TableHeader>
              <TableBody>
                {capabilities.map((cap) => {
                  const key = `${cap.capability}:${cap.plugin_id}`;
                  return (
                    <TableRow key={key}>
                      <TableCell className="font-mono text-xs">
                        {cap.capability}
                      </TableCell>
                      <TableCell className="text-xs">
                        <span className="font-mono">{cap.plugin_id}</span>{" "}
                        <span className="text-muted-foreground">
                          v{cap.version}
                        </span>
                      </TableCell>
                      <TableCell className="text-xs">
                        {cap.domain_scope}
                      </TableCell>
                      <TableCell className="font-mono text-xs">
                        {cap.priority}
                      </TableCell>
                      <TableCell>
                        <div className="flex items-center gap-1.5">
                          {cap.is_default && (
                            <Badge variant="default" className="text-[11px]">
                              {t(
                                "page.open_platform.plugins.capability_default_badge",
                              )}
                            </Badge>
                          )}
                          <Badge
                            variant={cap.enabled ? "success" : "secondary"}
                            className="text-[11px]"
                          >
                            {cap.enabled
                              ? t("page.open_platform.plugins.status_running")
                              : t("page.open_platform.plugins.status_stopped")}
                          </Badge>
                        </div>
                      </TableCell>
                      <TableCell className="text-right">
                        {canWritePlugins && !cap.is_default && (
                          <Button
                            type="button"
                            size="sm"
                            variant="outline"
                            className="h-7 text-xs"
                            disabled={settingDefaultCapKey === key}
                            onClick={() =>
                              void handleSetDefaultCapability(
                                cap.capability,
                                cap.plugin_id,
                              )
                            }
                          >
                            {t(
                              "page.open_platform.plugins.capability_set_default",
                            )}
                          </Button>
                        )}
                      </TableCell>
                    </TableRow>
                  );
                })}
              </TableBody>
            </Table>
          )}
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              onClick={() => setCapabilitiesOpen(false)}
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
      {stepUpDialog}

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
