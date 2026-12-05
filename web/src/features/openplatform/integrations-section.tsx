import { FormEvent, useCallback, useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  Blocks,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  ExternalLink,
  Plus,
  RefreshCw,
  RotateCcw,
  Search,
  Settings2,
  Store,
  Trash2,
  Webhook,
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
import { ConfirmDialog, NoticeDialog } from "@/components/ui/notice-dialog";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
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
import { PluginIframeSlot } from "./plugin-iframe-slot";
import { OneTimeSecretDialog } from "./secret-dialog";
import { StepUpDialog } from "./step-up-dialog";
import type {
  MarketplaceEntry,
  PluginRecord,
  RemoteIndexSubscription,
  TelegramPlatformConfig,
  TelegramPlatformTestResult,
  WebhookDelivery,
  WebhookEndpoint,
} from "./types";

const STANDARD_WEBHOOK_EVENTS = [
  "tenant.created.v1",
  "tenant.suspended.v1",
  "domain.verified.v1",
  "domain.dns_error.v1",
  "mailbox.created.v1",
  "mailbox.updated.v1",
  "mailbox.deleted.v1",
  "alias.changed.v1",
  "auth.login_succeeded.v1",
  "auth.login_failed_anomaly.v1",
  "auth.mfa_changed.v1",
  "message.received.v1",
  "inbound.route_matched.v1",
  "delivery.sent.v1",
  "delivery.bounced.v1",
  "delivery.complained.v1",
  "quota.warning.v1",
  "quota.exceeded.v1",
  "bounce_rate.high.v1",
  "backup.completed.v1",
  "backup.failed.v1",
];

function getPluginId(p: PluginRecord): string {
  return String(p.plugin_id ?? p.manifest?.id ?? p.id);
}

function getPluginName(p: PluginRecord): string {
  return p.manifest?.name ?? getPluginId(p);
}

export function IntegrationsSection() {
  const { t } = useTranslation();
  const errorMessage = useApiErrorMessage();
  const auth = useOptionalAuth();
  const canReadPlugins = auth
    ? auth.hasAnyPermission("plugins:read", "plugins:write")
    : true;
  const canWritePlugins = auth ? auth.hasPermission("plugins:write") : true;
  const canReadWebhooks = auth
    ? auth.hasAnyPermission("open_api:read", "open_api:write")
    : true;

  const [webhooks, setWebhooks] = useState<WebhookEndpoint[]>([]);
  const [plugins, setPlugins] = useState<PluginRecord[]>([]);
  const [catalog, setCatalog] = useState<MarketplaceEntry[]>([]);
  const [indexes, setIndexes] = useState<RemoteIndexSubscription[]>([]);

  const [loadingWebhooks, setLoadingWebhooks] = useState(true);
  const [loadingPlugins, setLoadingPlugins] = useState(true);
  const [loadingCatalog, setLoadingCatalog] = useState(true);
  const [loadingIndexes, setLoadingIndexes] = useState(true);

  const [webhooksError, setWebhooksError] = useState<string | null>(null);
  const [pluginsError, setPluginsError] = useState<string | null>(null);
  const [catalogError, setCatalogError] = useState<string | null>(null);

  const [catalogSearch, setCatalogSearch] = useState("");

  // Webhook delivery log state
  const [expandedEndpointId, setExpandedEndpointId] = useState<number | null>(
    null,
  );
  const [deliveries, setDeliveries] = useState<WebhookDelivery[]>([]);
  const [deliveriesNextCursor, setDeliveriesNextCursor] = useState<string>("");
  const [deliveriesHasMore, setDeliveriesHasMore] = useState(false);
  const [loadingDeliveries, setLoadingDeliveries] = useState(false);

  // Create webhook dialog
  const [createWebhookOpen, setCreateWebhookOpen] = useState(false);
  const [webhookUrl, setWebhookUrl] = useState("");
  const [webhookEvents, setWebhookEvents] = useState<string[]>([
    "message.received.v1",
    "delivery.sent.v1",
  ]);
  const [creatingWebhook, setCreatingWebhook] = useState(false);

  // Remote index dialog
  const [addIndexOpen, setAddIndexOpen] = useState(false);
  const [indexName, setIndexName] = useState("");
  const [indexUrl, setIndexUrl] = useState("");
  const [indexPubKey, setIndexPubKey] = useState("");
  const [addingIndex, setAddingIndex] = useState(false);

  // Tenant plugin config dialog
  const [configPlugin, setConfigPlugin] = useState<PluginRecord | null>(null);
  const [configDraft, setConfigDraft] = useState<Record<string, unknown>>({});
  const [savingConfig, setSavingConfig] = useState(false);

  // Platform plugin config dialog (e.g. telegram-bot)
  const [platformConfigPlugin, setPlatformConfigPlugin] =
    useState<PluginRecord | null>(null);
  const [loadingPlatformConfig, setLoadingPlatformConfig] = useState(false);
  const [savingPlatformConfig, setSavingPlatformConfig] = useState(false);
  const [testingPlatformConfig, setTestingPlatformConfig] = useState(false);
  const [platformTestResult, setPlatformTestResult] =
    useState<TelegramPlatformTestResult | null>(null);
  const [platformConfigError, setPlatformConfigError] = useState<string | null>(
    null,
  );
  const [botTokenConfigured, setBotTokenConfigured] = useState(false);
  const [botTokenMasked, setBotTokenMasked] = useState("");
  const [botTokenInput, setBotTokenInput] = useState("");
  const [clearBotToken, setClearBotToken] = useState(false);
  const [botUsername, setBotUsername] = useState("");
  const [botMode, setBotMode] = useState<"webhook" | "polling">("webhook");
  const [webhookUrlInput, setWebhookUrlInput] = useState("");
  const [apiBaseUrlInput, setApiBaseUrlInput] = useState("");
  const [miniAppUrlInput, setMiniAppUrlInput] = useState("");
  const [opsChatIdsInput, setOpsChatIdsInput] = useState("");

  // Step-up dialog state for privileged plugin install/uninstall
  const [stepUpAction, setStepUpAction] = useState<
    | { kind: "install"; entry: MarketplaceEntry }
    | { kind: "uninstall"; plugin: PluginRecord }
    | null
  >(null);

  // CLI fallback modal when agent socket is unavailable (503 AGENT_UNAVAILABLE)
  const [cliFallbackCmd, setCliFallbackCmd] = useState<string | null>(null);

  const [revealedSecret, setRevealedSecret] = useState<string | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<WebhookEndpoint | null>(
    null,
  );
  const [notice, setNotice] = useState<{
    variant: "error" | "info";
    message: string;
  } | null>(null);

  const loadWebhooks = useCallback(async () => {
    if (!canReadWebhooks) {
      setLoadingWebhooks(false);
      return;
    }
    setLoadingWebhooks(true);
    setWebhooksError(null);
    try {
      const res = await request<
        { webhooks?: WebhookEndpoint[] } | WebhookEndpoint[]
      >("/api/open/v1/webhooks", { cache: "no-store" });
      setWebhooks(Array.isArray(res) ? res : (res.webhooks ?? []));
    } catch (err: unknown) {
      setWebhooksError(errorMessage(err));
    } finally {
      setLoadingWebhooks(false);
    }
  }, [errorMessage, canReadWebhooks]);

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
      setPluginsError(errorMessage(err));
    } finally {
      setLoadingPlugins(false);
    }
  }, [errorMessage]);

  const loadCatalog = useCallback(async () => {
    setLoadingCatalog(true);
    setCatalogError(null);
    try {
      const res = await request<
        { items?: MarketplaceEntry[] } | MarketplaceEntry[]
      >("/api/open/v1/marketplace/catalog", { cache: "no-store" });
      setCatalog(Array.isArray(res) ? res : (res.items ?? []));
    } catch (err: unknown) {
      setCatalogError(errorMessage(err));
    } finally {
      setLoadingCatalog(false);
    }
  }, [errorMessage]);

  const loadIndexes = useCallback(async () => {
    if (!canReadPlugins) {
      setLoadingIndexes(false);
      return;
    }
    setLoadingIndexes(true);
    try {
      const res = await request<{ indexes?: RemoteIndexSubscription[] }>(
        "/api/open/v1/marketplace/indexes",
        { cache: "no-store" },
      );
      setIndexes(res.indexes ?? []);
    } catch {
      setIndexes([]);
    } finally {
      setLoadingIndexes(false);
    }
  }, [canReadPlugins]);

  useEffect(() => {
    void loadWebhooks();
    void loadPlugins();
    void loadCatalog();
    void loadIndexes();
  }, [loadWebhooks, loadPlugins, loadCatalog, loadIndexes]);

  const loadDeliveries = async (endpointId: number, cursor = "") => {
    setLoadingDeliveries(true);
    try {
      const qs = cursor ? `?cursor=${encodeURIComponent(cursor)}&limit=10` : "?limit=10";
      const res = await request<{
        items?: WebhookDelivery[];
        page_info?: { next_cursor?: string; has_more?: boolean };
      }>(`/api/open/v1/webhooks/${endpointId}/deliveries${qs}`, {
        cache: "no-store",
      });
      setDeliveries((prev) =>
        cursor ? [...prev, ...(res.items ?? [])] : (res.items ?? []),
      );
      setDeliveriesNextCursor(res.page_info?.next_cursor ?? "");
      setDeliveriesHasMore(Boolean(res.page_info?.has_more));
    } catch (err: unknown) {
      setNotice({ variant: "error", message: errorMessage(err) });
    } finally {
      setLoadingDeliveries(false);
    }
  };

  const handleToggleExpandDeliveries = (endpointId: number) => {
    if (expandedEndpointId === endpointId) {
      setExpandedEndpointId(null);
      setDeliveries([]);
      return;
    }
    setExpandedEndpointId(endpointId);
    void loadDeliveries(endpointId);
  };

  const filteredCatalog = useMemo(() => {
    const q = catalogSearch.trim().toLowerCase();
    if (!q) return catalog;
    return catalog.filter(
      (entry) =>
        entry.name.toLowerCase().includes(q) ||
        entry.id.toLowerCase().includes(q) ||
        (entry.description ?? "").toLowerCase().includes(q),
    );
  }, [catalog, catalogSearch]);

  const handleCreateWebhook = async (e: FormEvent) => {
    e.preventDefault();
    if (!webhookUrl.trim()) return;
    setCreatingWebhook(true);
    try {
      const res = await request<{ secret?: string }>("/api/open/v1/webhooks", {
        method: "POST",
        body: {
          url: webhookUrl.trim(),
          event_types: webhookEvents,
        },
      });
      setCreateWebhookOpen(false);
      setWebhookUrl("");
      if (res.secret) setRevealedSecret(res.secret);
      await loadWebhooks();
    } catch (err: unknown) {
      setNotice({ variant: "error", message: errorMessage(err) });
    } finally {
      setCreatingWebhook(false);
    }
  };

  const handleToggleWebhook = async (wh: WebhookEndpoint) => {
    try {
      await request(`/api/open/v1/webhooks/${wh.id}`, {
        method: "PATCH",
        body: { enabled: !wh.enabled },
      });
      await loadWebhooks();
    } catch (err: unknown) {
      setNotice({ variant: "error", message: errorMessage(err) });
    }
  };

  const handleDeleteWebhook = async () => {
    if (!deleteTarget) return;
    try {
      await request(`/api/open/v1/webhooks/${deleteTarget.id}`, {
        method: "DELETE",
      });
      setDeleteTarget(null);
      await loadWebhooks();
    } catch (err: unknown) {
      setDeleteTarget(null);
      setNotice({ variant: "error", message: errorMessage(err) });
    }
  };

  const handleReplayDelivery = async (deliveryId: number) => {
    try {
      await request(`/api/open/v1/webhooks/deliveries/${deliveryId}/replay`, {
        method: "POST",
      });
      setNotice({
        variant: "info",
        message: t("page.open_platform.webhooks.replay_queued", {
          id: deliveryId,
        }),
      });
      if (expandedEndpointId) {
        void loadDeliveries(expandedEndpointId);
      }
    } catch (err: unknown) {
      setNotice({ variant: "error", message: errorMessage(err) });
    }
  };

  const handleApprovePlugin = async (plugin: PluginRecord) => {
    const pid = getPluginId(plugin);
    try {
      await request(
        `/api/open/v1/plugins/${encodeURIComponent(pid)}/approve`,
        {
          method: "POST",
          body: { enabled: true },
        },
      );
      await loadPlugins();
    } catch (err: unknown) {
      setNotice({ variant: "error", message: errorMessage(err) });
    }
  };

  const handleTogglePlugin = async (plugin: PluginRecord) => {
    const pid = getPluginId(plugin);
    const current = Boolean(plugin.enabled);
    try {
      await request(`/api/open/v1/plugins/${encodeURIComponent(pid)}`, {
        method: "PATCH",
        body: { enabled: !current },
      });
      await loadPlugins();
    } catch (err: unknown) {
      setNotice({ variant: "error", message: errorMessage(err) });
    }
  };

  const handleSavePluginConfig = async (e: FormEvent) => {
    e.preventDefault();
    if (!configPlugin) return;
    setSavingConfig(true);
    try {
      const pid = getPluginId(configPlugin);
      await request(`/api/open/v1/plugins/${encodeURIComponent(pid)}`, {
        method: "PATCH",
        body: { config: configDraft },
      });
      setConfigPlugin(null);
      await loadPlugins();
    } catch (err: unknown) {
      setNotice({ variant: "error", message: errorMessage(err) });
    } finally {
      setSavingConfig(false);
    }
  };

  const openPlatformConfig = async (plugin: PluginRecord) => {
    const pid = getPluginId(plugin);
    setPlatformConfigPlugin(plugin);
    setLoadingPlatformConfig(true);
    setPlatformConfigError(null);
    setPlatformTestResult(null);
    setBotTokenInput("");
    setClearBotToken(false);
    try {
      const res = await request<TelegramPlatformConfig>(
        `/api/open/v1/plugins/${encodeURIComponent(pid)}/platform-config`,
        { cache: "no-store" },
      );
      setBotTokenConfigured(Boolean(res.bot_token_configured));
      setBotTokenMasked(res.bot_token_masked ?? "");
      setBotUsername(res.bot_username ?? "");
      setBotMode(res.mode === "polling" ? "polling" : "webhook");
      setWebhookUrlInput(res.webhook_url ?? "");
      setApiBaseUrlInput(res.api_base_url ?? "");
      setMiniAppUrlInput(res.mini_app_url ?? "");
      setOpsChatIdsInput(
        Array.isArray(res.ops_chat_ids) ? res.ops_chat_ids.join(", ") : "",
      );
    } catch (err: unknown) {
      setPlatformConfigError(errorMessage(err));
    } finally {
      setLoadingPlatformConfig(false);
    }
  };

  const handleSavePlatformConfig = async (e: FormEvent) => {
    e.preventDefault();
    if (!platformConfigPlugin) return;
    const pid = getPluginId(platformConfigPlugin);
    const parsedChatIds = opsChatIdsInput
      .split(",")
      .map((s) => s.trim())
      .filter((s) => s.length > 0)
      .map((s) => Number(s))
      .filter((n) => Number.isInteger(n));

    setSavingPlatformConfig(true);
    setPlatformConfigError(null);
    try {
      const body: Record<string, unknown> = {
        bot_username: botUsername.trim(),
        mode: botMode,
        webhook_url: webhookUrlInput.trim(),
        api_base_url: apiBaseUrlInput.trim(),
        mini_app_url: miniAppUrlInput.trim(),
        ops_chat_ids: parsedChatIds,
      };
      if (clearBotToken) {
        body.clear_bot_token = true;
      } else if (botTokenInput.trim()) {
        body.bot_token = botTokenInput.trim();
      }
      await request(
        `/api/open/v1/plugins/${encodeURIComponent(pid)}/platform-config`,
        {
          method: "PUT",
          body,
        },
      );
      setPlatformConfigPlugin(null);
      await loadPlugins();
    } catch (err: unknown) {
      setPlatformConfigError(errorMessage(err));
    } finally {
      setSavingPlatformConfig(false);
    }
  };

  const handleTestPlatformConfig = async () => {
    if (!platformConfigPlugin) return;
    const pid = getPluginId(platformConfigPlugin);
    setTestingPlatformConfig(true);
    setPlatformConfigError(null);
    setPlatformTestResult(null);
    try {
      const res = await request<TelegramPlatformTestResult>(
        `/api/open/v1/plugins/${encodeURIComponent(pid)}/test`,
        { method: "POST" },
      );
      setPlatformTestResult(res);
    } catch (err: unknown) {
      setPlatformConfigError(errorMessage(err));
    } finally {
      setTestingPlatformConfig(false);
    }
  };

  const handleStepUpVerified = async (stepUpToken: string) => {
    if (!stepUpAction) return;
    const action = stepUpAction;
    setStepUpAction(null);
    if (action.kind === "install") {
      const entry = action.entry;
      try {
        await request("/api/open/v1/plugins", {
          method: "POST",
          headers: { "X-UrMail-Step-Up": stepUpToken },
          body: {
            plugin_id: entry.id,
            version: entry.version,
            digest: entry.digest,
          },
        });
        setNotice({
          variant: "info",
          message: t("page.open_platform.marketplace.install_requested", {
            name: entry.name,
          }),
        });
        await Promise.all([loadPlugins(), loadCatalog()]);
      } catch (err: unknown) {
        if (
          err instanceof ApiRequestError &&
          (err.status === 503 || err.code === "AGENT_UNAVAILABLE")
        ) {
          const ref = entry.image && entry.digest
            ? `${entry.image}@${entry.digest}`
            : `${entry.id}@${entry.digest ?? "sha256:..."}`;
          setCliFallbackCmd(`urmailctl plugin install ${ref}`);
          return;
        }
        setNotice({ variant: "error", message: errorMessage(err) });
      }
    } else {
      const pid = getPluginId(action.plugin);
      try {
        await request(`/api/open/v1/plugins/${encodeURIComponent(pid)}`, {
          method: "DELETE",
          headers: { "X-UrMail-Step-Up": stepUpToken },
        });
        await Promise.all([loadPlugins(), loadCatalog()]);
      } catch (err: unknown) {
        if (
          err instanceof ApiRequestError &&
          (err.status === 503 || err.code === "AGENT_UNAVAILABLE")
        ) {
          setCliFallbackCmd(`urmailctl plugin remove ${pid}`);
          return;
        }
        setNotice({ variant: "error", message: errorMessage(err) });
      }
    }
  };

  const handleAddIndex = async (e: FormEvent) => {
    e.preventDefault();
    setAddingIndex(true);
    try {
      await request("/api/open/v1/marketplace/indexes", {
        method: "POST",
        body: {
          name: indexName.trim(),
          index_url: indexUrl.trim(),
          public_key_b64: indexPubKey.trim(),
        },
      });
      setAddIndexOpen(false);
      setIndexName("");
      setIndexUrl("");
      setIndexPubKey("");
      await loadIndexes();
    } catch (err: unknown) {
      setNotice({ variant: "error", message: errorMessage(err) });
    } finally {
      setAddingIndex(false);
    }
  };

  const handleRefreshIndex = async (id: number) => {
    try {
      await request(`/api/open/v1/marketplace/indexes/${id}/refresh`, {
        method: "POST",
      });
      await Promise.all([loadIndexes(), loadCatalog()]);
    } catch (err: unknown) {
      setNotice({ variant: "error", message: errorMessage(err) });
    }
  };

  const handleDeleteIndex = async (id: number) => {
    try {
      await request(`/api/open/v1/marketplace/indexes/${id}`, {
        method: "DELETE",
      });
      await Promise.all([loadIndexes(), loadCatalog()]);
    } catch (err: unknown) {
      setNotice({ variant: "error", message: errorMessage(err) });
    }
  };

  return (
    <div className="space-y-6">
      {/* Webhooks */}
      {canReadWebhooks && (
        <Card>
          <CardHeader className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3 space-y-0">
            <div>
              <CardTitle className="flex items-center gap-2 text-base">
                <Webhook className="h-4 w-4 text-primary" />
                {t("page.open_platform.webhooks.title")}
              </CardTitle>
              <CardDescription>
                {t("page.open_platform.webhooks.desc")}
              </CardDescription>
            </div>
            <div className="flex items-center gap-2">
              <Button
                variant="outline"
                size="sm"
                className="h-8 gap-1.5 text-xs"
                onClick={() => void loadWebhooks()}
                disabled={loadingWebhooks}
              >
                <RefreshCw
                  className={`h-3.5 w-3.5 ${loadingWebhooks ? "animate-spin" : ""}`}
                />
                {t("action.refresh")}
              </Button>
              <Button
                size="sm"
                className="h-8 gap-1.5 text-xs"
                onClick={() => setCreateWebhookOpen(true)}
              >
                <Plus className="h-3.5 w-3.5" />
                {t("page.open_platform.webhooks.create")}
              </Button>
            </div>
          </CardHeader>
          <CardContent className="space-y-4">
            {loadingWebhooks ? (
              <Skeleton className="h-24 w-full" />
            ) : webhooksError ? (
              <div className="rounded-md border border-destructive/30 bg-destructive/10 p-3 text-sm text-destructive">
                {webhooksError}
              </div>
            ) : webhooks.length === 0 ? (
              <EmptyState
                icon={<Webhook className="h-6 w-6" />}
                title={t("page.open_platform.webhooks.empty_title")}
                description={t("page.open_platform.webhooks.empty_desc")}
              />
            ) : (
              <div className="space-y-3">
                <Table>
                  <TableHeader>
                    <TableRow>
                      <TableHead>{t("page.open_platform.webhooks.url")}</TableHead>
                      <TableHead>{t("page.open_platform.webhooks.events")}</TableHead>
                      <TableHead>{t("page.open_platform.common.status")}</TableHead>
                      <TableHead>{t("page.open_platform.common.created_at")}</TableHead>
                      <TableHead className="text-right">
                        {t("page.open_platform.common.actions")}
                      </TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {webhooks.map((wh) => {
                      const isExpanded = expandedEndpointId === wh.id;
                      return (
                        <TableRow key={wh.id}>
                          <TableCell className="font-mono text-xs max-w-xs truncate">
                            <button
                              type="button"
                              onClick={() => handleToggleExpandDeliveries(wh.id)}
                              className="inline-flex items-center gap-1.5 hover:underline cursor-pointer"
                            >
                              {isExpanded ? (
                                <ChevronDown className="h-3.5 w-3.5" />
                              ) : (
                                <ChevronRight className="h-3.5 w-3.5" />
                              )}
                              <span>{wh.url}</span>
                            </button>
                          </TableCell>
                          <TableCell>
                            <div className="flex flex-wrap gap-1 max-w-xs">
                              {(wh.event_types ?? []).map((ev) => (
                                <Badge
                                  key={ev}
                                  variant="secondary"
                                  className="font-mono text-[11px]"
                                >
                                  {ev}
                                </Badge>
                              ))}
                            </div>
                          </TableCell>
                          <TableCell>
                            <div className="flex items-center gap-2">
                              <Switch
                                checked={wh.enabled}
                                onCheckedChange={() => void handleToggleWebhook(wh)}
                                aria-label={wh.url}
                              />
                              <Badge variant={wh.enabled ? "success" : "secondary"}>
                                {wh.enabled ? t("status.active") : t("status.disabled")}
                              </Badge>
                              {wh.consecutive_failures > 0 && (
                                <span className="text-xs text-destructive">
                                  ({wh.consecutive_failures})
                                </span>
                              )}
                            </div>
                          </TableCell>
                          <TableCell className="text-xs text-muted-foreground">
                            {formatH23DateTime(wh.created_at)}
                          </TableCell>
                          <TableCell className="text-right space-x-1">
                            <Button
                              variant="outline"
                              size="sm"
                              className="h-7 text-xs"
                              onClick={() => handleToggleExpandDeliveries(wh.id)}
                            >
                              {t("page.open_platform.webhooks.deliveries")}
                            </Button>
                            <Button
                              variant="ghost"
                              size="sm"
                              className="h-7 text-xs text-destructive hover:text-destructive"
                              onClick={() => setDeleteTarget(wh)}
                            >
                              <Trash2 className="h-3.5 w-3.5 mr-1" />
                              {t("action.delete")}
                            </Button>
                          </TableCell>
                        </TableRow>
                      );
                    })}
                  </TableBody>
                </Table>

                {expandedEndpointId !== null && (
                  <div className="rounded-md border bg-muted/20 p-3 space-y-2">
                    <div className="flex items-center justify-between">
                      <span className="text-xs font-semibold">
                        {t("page.open_platform.webhooks.delivery_logs_title", {
                          id: expandedEndpointId,
                        })}
                      </span>
                      <Button
                        variant="ghost"
                        size="sm"
                        className="h-7 text-xs"
                        onClick={() => void loadDeliveries(expandedEndpointId)}
                      >
                        <RefreshCw className="h-3 w-3 mr-1" />
                        {t("action.refresh")}
                      </Button>
                    </div>
                    {loadingDeliveries && deliveries.length === 0 ? (
                      <Skeleton className="h-16 w-full" />
                    ) : deliveries.length === 0 ? (
                      <p className="text-xs text-muted-foreground">
                        {t("page.open_platform.webhooks.no_deliveries")}
                      </p>
                    ) : (
                      <Table>
                        <TableHeader>
                          <TableRow>
                            <TableHead>ID</TableHead>
                            <TableHead>{t("page.open_platform.webhooks.events")}</TableHead>
                            <TableHead>{t("page.open_platform.common.status")}</TableHead>
                            <TableHead>HTTP</TableHead>
                            <TableHead>{t("page.open_platform.common.created_at")}</TableHead>
                            <TableHead className="text-right">
                              {t("page.open_platform.common.actions")}
                            </TableHead>
                          </TableRow>
                        </TableHeader>
                        <TableBody>
                          {deliveries.map((del) => (
                            <TableRow key={del.id}>
                              <TableCell className="font-mono text-xs">
                                #{del.id}
                              </TableCell>
                              <TableCell className="font-mono text-xs">
                                {del.event_type}
                              </TableCell>
                              <TableCell>
                                <Badge
                                  variant={
                                    del.status === "delivered"
                                      ? "success"
                                      : del.status === "failed"
                                        ? "destructive"
                                        : "secondary"
                                  }
                                >
                                  {del.status}
                                </Badge>
                              </TableCell>
                              <TableCell className="font-mono text-xs">
                                {del.http_status ?? "-"}
                              </TableCell>
                              <TableCell className="text-xs text-muted-foreground">
                                {formatH23DateTime(del.created_at)}
                              </TableCell>
                              <TableCell className="text-right">
                                <Button
                                  variant="outline"
                                  size="sm"
                                  className="h-7 text-xs gap-1"
                                  onClick={() => void handleReplayDelivery(del.id)}
                                >
                                  <RotateCcw className="h-3 w-3" />
                                  {t("page.open_platform.webhooks.replay_button")}
                                </Button>
                              </TableCell>
                            </TableRow>
                          ))}
                        </TableBody>
                      </Table>
                    )}
                    {deliveriesHasMore && deliveriesNextCursor && (
                      <Button
                        variant="outline"
                        size="sm"
                        className="h-7 text-xs"
                        onClick={() =>
                          void loadDeliveries(expandedEndpointId, deliveriesNextCursor)
                        }
                      >
                        {t("page.open_platform.common.load_more")}
                      </Button>
                    )}
                  </div>
                )}
              </div>
            )}
          </CardContent>
        </Card>
      )}

      {/* Remote Marketplace Indexes */}
      {canReadPlugins && (
        <Card>
          <CardHeader className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3 space-y-0">
            <div>
              <CardTitle className="flex items-center gap-2 text-base">
                <Store className="h-4 w-4 text-primary" />
                {t("page.open_platform.indexes.title")}
              </CardTitle>
              <CardDescription>
                {t("page.open_platform.indexes.desc")}
              </CardDescription>
            </div>
            <Button
              size="sm"
              className="h-8 gap-1.5 text-xs"
              onClick={() => setAddIndexOpen(true)}
            >
              <Plus className="h-3.5 w-3.5" />
              {t("page.open_platform.indexes.add")}
            </Button>
          </CardHeader>
          <CardContent>
            {loadingIndexes ? (
              <Skeleton className="h-16 w-full" />
            ) : indexes.length === 0 ? (
              <EmptyState
                icon={<Store className="h-6 w-6" />}
                title={t("page.open_platform.indexes.empty_title")}
                description={t("page.open_platform.indexes.empty_desc")}
              />
            ) : (
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>{t("page.open_platform.common.name")}</TableHead>
                    <TableHead>URL</TableHead>
                    <TableHead>{t("page.open_platform.common.status")}</TableHead>
                    <TableHead className="text-right">
                      {t("page.open_platform.common.actions")}
                    </TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {indexes.map((idx) => (
                    <TableRow key={idx.id}>
                      <TableCell className="font-medium">{idx.name}</TableCell>
                      <TableCell className="font-mono text-xs max-w-xs truncate">
                        {idx.index_url}
                      </TableCell>
                      <TableCell>
                        {idx.last_error ? (
                          <Badge variant="destructive">{idx.last_error}</Badge>
                        ) : idx.last_synced_at ? (
                          <Badge variant="success">
                            {formatH23DateTime(idx.last_synced_at)}
                          </Badge>
                        ) : (
                          <Badge variant="secondary">
                            {t("page.open_platform.indexes.not_synced")}
                          </Badge>
                        )}
                      </TableCell>
                      <TableCell className="text-right space-x-1">
                        <Button
                          variant="outline"
                          size="sm"
                          className="h-7 text-xs gap-1"
                          onClick={() => void handleRefreshIndex(idx.id)}
                        >
                          <RefreshCw className="h-3 w-3" />
                          {t("page.open_platform.indexes.sync")}
                        </Button>
                        <Button
                          variant="ghost"
                          size="sm"
                          className="h-7 text-xs text-destructive"
                          onClick={() => void handleDeleteIndex(idx.id)}
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </Button>
                      </TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            )}
          </CardContent>
        </Card>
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
          <Button
            variant="outline"
            size="sm"
            className="h-8 gap-1.5 text-xs"
            onClick={() => void loadPlugins()}
            disabled={loadingPlugins}
          >
            <RefreshCw
              className={`h-3.5 w-3.5 ${loadingPlugins ? "animate-spin" : ""}`}
            />
            {t("action.refresh")}
          </Button>
        </CardHeader>
        <CardContent className="space-y-4">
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
                  <TableHead>{t("page.open_platform.plugins.version")}</TableHead>
                  <TableHead>{t("page.open_platform.plugins.digest")}</TableHead>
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
                  return (
                    <TableRow key={pid}>
                      <TableCell>
                        <div className="font-medium">{getPluginName(plugin)}</div>
                        <div className="text-xs font-mono text-muted-foreground">
                          {pid}
                        </div>
                      </TableCell>
                      <TableCell className="font-mono text-xs">
                        {plugin.version ?? plugin.manifest?.version ?? "-"}
                      </TableCell>
                      <TableCell className="font-mono text-xs text-muted-foreground max-w-[180px] truncate">
                        {plugin.image_digest ?? "-"}
                      </TableCell>
                      <TableCell>
                        <div className="flex items-center gap-1.5">
                          <Badge variant={isActive ? "success" : "secondary"}>
                            {isActive ? t("status.active") : t("status.disabled")}
                          </Badge>
                          {plugin.approved_by_operator === false && (
                            <Badge variant="outline">
                              {t("page.open_platform.plugins.pending_approval")}
                            </Badge>
                          )}
                        </div>
                      </TableCell>
                      <TableCell className="text-right">
                        <div className="inline-flex items-center gap-2">
                          {canWritePlugins &&
                            plugin.approved_by_operator === false && (
                              <Button
                                variant="outline"
                                size="sm"
                                className="h-7 text-xs gap-1"
                                onClick={() => void handleApprovePlugin(plugin)}
                              >
                                <CheckCircle2 className="h-3.5 w-3.5" />
                                {t("page.open_platform.plugins.approve")}
                              </Button>
                            )}
                          {canWritePlugins &&
                            (Boolean(plugin.manifest?.platform_config_schema) ||
                              pid === "telegram-bot") && (
                              <Button
                                variant="outline"
                                size="sm"
                                className="h-7 text-xs gap-1"
                                onClick={() => void openPlatformConfig(plugin)}
                              >
                                <Settings2 className="h-3.5 w-3.5" />
                                {t("page.open_platform.plugins.platform_config")}
                              </Button>
                            )}
                          {canWritePlugins && (
                            <Button
                              variant="outline"
                              size="sm"
                              className="h-7 text-xs gap-1"
                              disabled={!plugin.approved_by_operator || !plugin.enabled}
                              onClick={() => {
                                setConfigPlugin(plugin);
                                setConfigDraft(plugin.config ?? {});
                              }}
                            >
                              <Settings2 className="h-3.5 w-3.5" />
                              {t("page.open_platform.plugins.configure")}
                            </Button>
                          )}
                          <Switch
                            checked={isActive}
                            disabled={!canWritePlugins}
                            onCheckedChange={() => void handleTogglePlugin(plugin)}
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

          {/* Render any sandboxed UI slots declared by enabled plugins */}
          {plugins
            .filter(
              (p) =>
                p.enabled &&
                p.manifest?.ui_slots &&
                p.manifest.ui_slots.length > 0,
            )
            .map((p) =>
                (p.manifest?.ui_slots ?? []).map((slot) => (
                  <div
                    key={`${getPluginId(p)}-${slot.slot}`}
                    className="space-y-2 pt-2 border-t"
                  >
                    <div className="text-xs font-medium">
                      {getPluginName(p)} — {slot.slot}
                    </div>
                    <PluginIframeSlot
                      pluginId={getPluginId(p)}
                      iframeUrl={slot.iframe_url}
                      title={`${getPluginName(p)} ${slot.slot}`}
                    />
                  </div>
                )),
              )}
        </CardContent>
      </Card>

      {/* Marketplace Catalog */}
      <Card>
        <CardHeader className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3 space-y-0">
          <div>
            <CardTitle className="flex items-center gap-2 text-base">
              <Store className="h-4 w-4 text-primary" />
              {t("page.open_platform.marketplace.title")}
            </CardTitle>
            <CardDescription>
              {t("page.open_platform.marketplace.desc")}
            </CardDescription>
          </div>
          <div className="flex items-center gap-2">
            <div className="relative">
              <Search className="h-3.5 w-3.5 text-muted-foreground absolute left-2.5 top-2.5" />
              <Input
                value={catalogSearch}
                onChange={(e) => setCatalogSearch(e.target.value)}
                placeholder={t("page.open_platform.marketplace.search")}
                className="h-8 pl-8 w-52 text-xs"
              />
            </div>
            <Button
              variant="outline"
              size="sm"
              className="h-8 gap-1.5 text-xs"
              onClick={() => void loadCatalog()}
              disabled={loadingCatalog}
            >
              <RefreshCw
                className={`h-3.5 w-3.5 ${loadingCatalog ? "animate-spin" : ""}`}
              />
              {t("action.refresh")}
            </Button>
          </div>
        </CardHeader>
        <CardContent>
          {loadingCatalog ? (
            <div className="grid gap-4 md:grid-cols-2 lg:grid-cols-3">
              <Skeleton className="h-36 w-full" />
              <Skeleton className="h-36 w-full" />
              <Skeleton className="h-36 w-full" />
            </div>
          ) : catalogError ? (
            <div className="rounded-md border border-destructive/30 bg-destructive/10 p-3 text-sm text-destructive">
              {catalogError}
            </div>
          ) : filteredCatalog.length === 0 ? (
            <EmptyState
              icon={<Store className="h-6 w-6" />}
              title={t("page.open_platform.marketplace.empty_title")}
              description={t("page.open_platform.marketplace.empty_desc")}
            />
          ) : (
            <div className="grid gap-4 md:grid-cols-2 lg:grid-cols-3">
              {filteredCatalog.map((entry) => (
                <div
                  key={entry.id}
                  className="flex flex-col justify-between rounded-lg border bg-card p-4 space-y-3"
                >
                  <div className="space-y-2">
                    <div className="flex items-start justify-between gap-2">
                      <div>
                        <h4 className="font-semibold text-sm">{entry.name}</h4>
                        <div className="text-[11px] font-mono text-muted-foreground">
                          {entry.id}
                          {entry.version ? ` · v${entry.version}` : ""}
                        </div>
                      </div>
                      <Badge variant="outline" className="text-[10px]">
                        {entry.kind}
                      </Badge>
                    </div>
                    {entry.description && (
                      <p className="text-xs text-muted-foreground line-clamp-2">
                        {entry.description}
                      </p>
                    )}
                    {entry.scopes && entry.scopes.length > 0 && (
                      <div className="flex flex-wrap gap-1">
                        {entry.scopes.map((sc) => (
                          <Badge
                            key={sc}
                            variant="secondary"
                            className="font-mono text-[10px]"
                          >
                            {sc}
                          </Badge>
                        ))}
                      </div>
                    )}
                  </div>
                  <div className="flex items-center justify-between gap-2 pt-2 border-t">
                    {entry.homepage_url ? (
                      <a
                        href={entry.homepage_url}
                        target="_blank"
                        rel="noreferrer"
                        className="inline-flex items-center gap-1 text-xs text-muted-foreground hover:text-foreground"
                      >
                        <ExternalLink className="h-3 w-3" />
                        {t("page.open_platform.marketplace.docs")}
                      </a>
                    ) : (
                      <span />
                    )}
                    {entry.installed || entry.authorized ? (
                      <Badge variant="success">
                        {t("page.open_platform.marketplace.installed")}
                      </Badge>
                    ) : entry.kind === "plugin" && canWritePlugins ? (
                      <Button
                        size="sm"
                        variant="outline"
                        className="h-7 text-xs"
                        onClick={() =>
                          setStepUpAction({ kind: "install", entry })
                        }
                      >
                        {t("page.open_platform.marketplace.install")}
                      </Button>
                    ) : (
                      <Badge variant="secondary">
                        {entry.kind === "oauth_app"
                          ? "OAuth 2.1"
                          : t("page.open_platform.marketplace.operator_only")}
                      </Badge>
                    )}
                  </div>
                </div>
              ))}
            </div>
          )}
        </CardContent>
      </Card>

      {/* Create Webhook Dialog */}
      <Dialog open={createWebhookOpen} onOpenChange={setCreateWebhookOpen}>
        <DialogContent className="max-w-lg">
          <DialogHeader>
            <DialogTitle>{t("page.open_platform.webhooks.create")}</DialogTitle>
            <DialogDescription>
              {t("page.open_platform.webhooks.create_desc")}
            </DialogDescription>
          </DialogHeader>
          <form onSubmit={(e) => void handleCreateWebhook(e)} className="space-y-4">
            <div className="space-y-1.5">
              <label className="text-xs font-medium">
                {t("page.open_platform.webhooks.url")}
              </label>
              <Input
                type="url"
                value={webhookUrl}
                onChange={(e) => setWebhookUrl(e.target.value)}
                placeholder="https://hooks.example.com/urmail"
                required
              />
            </div>
            <div className="space-y-1.5">
              <label className="text-xs font-medium">
                {t("page.open_platform.webhooks.events")}
              </label>
              <div className="flex flex-wrap gap-1.5 max-h-40 overflow-y-auto rounded-md border p-2">
                {STANDARD_WEBHOOK_EVENTS.map((ev) => {
                  const selected = webhookEvents.includes(ev);
                  return (
                    <button
                      key={ev}
                      type="button"
                      onClick={() =>
                        setWebhookEvents(
                          selected
                            ? webhookEvents.filter((x) => x !== ev)
                            : [...webhookEvents, ev],
                        )
                      }
                      className={`px-2 py-1 rounded text-[11px] font-mono border cursor-pointer ${
                        selected
                          ? "bg-primary text-primary-foreground border-primary"
                          : "bg-background hover:bg-muted border-border"
                      }`}
                    >
                      {ev}
                    </button>
                  );
                })}
              </div>
            </div>
            <DialogFooter>
              <Button
                type="button"
                variant="outline"
                onClick={() => setCreateWebhookOpen(false)}
              >
                {t("action.cancel")}
              </Button>
              <Button
                type="submit"
                disabled={
                  creatingWebhook || !webhookUrl.trim() || webhookEvents.length === 0
                }
              >
                {t("action.create")}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* Add Remote Index Dialog */}
      <Dialog open={addIndexOpen} onOpenChange={setAddIndexOpen}>
        <DialogContent className="max-w-md">
          <DialogHeader>
            <DialogTitle>{t("page.open_platform.indexes.add")}</DialogTitle>
            <DialogDescription>
              {t("page.open_platform.indexes.add_desc")}
            </DialogDescription>
          </DialogHeader>
          <form onSubmit={(e) => void handleAddIndex(e)} className="space-y-4">
            <div className="space-y-1.5">
              <label className="text-xs font-medium">
                {t("page.open_platform.common.name")}
              </label>
              <Input
                value={indexName}
                onChange={(e) => setIndexName(e.target.value)}
                placeholder="Official urMail Index"
                required
              />
            </div>
            <div className="space-y-1.5">
              <label className="text-xs font-medium">Index JSON URL</label>
              <Input
                type="url"
                value={indexUrl}
                onChange={(e) => setIndexUrl(e.target.value)}
                placeholder="https://raw.githubusercontent.com/.../index.json"
                required
              />
            </div>
            <div className="space-y-1.5">
              <label className="text-xs font-medium">
                {t("page.open_platform.indexes.public_key")}
              </label>
              <Input
                value={indexPubKey}
                onChange={(e) => setIndexPubKey(e.target.value)}
                placeholder="Base64 Ed25519 public key"
                className="font-mono text-xs"
                required
              />
            </div>
            <DialogFooter>
              <Button
                type="button"
                variant="outline"
                onClick={() => setAddIndexOpen(false)}
              >
                {t("action.cancel")}
              </Button>
              <Button type="submit" disabled={addingIndex}>
                {t("action.create")}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* Tenant Plugin JSON Schema Config Dialog */}
      <Dialog
        open={Boolean(configPlugin)}
        onOpenChange={(open) => {
          if (!open) setConfigPlugin(null);
        }}
      >
        <DialogContent className="max-w-lg">
          <DialogHeader>
            <DialogTitle>
              {t("page.open_platform.plugins.configure_title", {
                name: configPlugin ? getPluginName(configPlugin) : "",
              })}
            </DialogTitle>
          </DialogHeader>
          <form onSubmit={(e) => void handleSavePluginConfig(e)} className="space-y-4">
            <JsonSchemaForm
              schema={configPlugin?.manifest?.config_schema}
              value={configDraft}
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

      {/* Platform Plugin Config Dialog */}
      <Dialog
        open={Boolean(platformConfigPlugin)}
        onOpenChange={(open) => {
          if (!open) setPlatformConfigPlugin(null);
        }}
      >
        <DialogContent className="max-w-lg">
          <DialogHeader>
            <DialogTitle>
              {t("page.open_platform.plugins.platform_config_title", {
                name: platformConfigPlugin
                  ? getPluginName(platformConfigPlugin)
                  : "",
              })}
            </DialogTitle>
            <DialogDescription>
              {t("page.open_platform.plugins.platform_config_desc")}
            </DialogDescription>
          </DialogHeader>
          {loadingPlatformConfig ? (
            <Skeleton className="h-32 w-full" />
          ) : (
            <form
              onSubmit={(e) => void handleSavePlatformConfig(e)}
              className="space-y-3"
            >
              <div className="space-y-1.5">
                <div className="flex items-center justify-between gap-2">
                  <label
                    htmlFor="platform-bot-token"
                    className="text-xs font-medium"
                  >
                    {t("page.open_platform.plugins.telegram.bot_token")}
                  </label>
                  {botTokenConfigured && (
                    <Badge variant="success" className="text-[11px]">
                      {t("page.open_platform.plugins.telegram.token_configured")}
                      {botTokenMasked ? ` (${botTokenMasked})` : ""}
                    </Badge>
                  )}
                </div>
                <Input
                  id="platform-bot-token"
                  type="password"
                  autoComplete="new-password"
                  value={botTokenInput}
                  onChange={(e) => {
                    setBotTokenInput(e.target.value);
                    if (e.target.value) setClearBotToken(false);
                  }}
                  placeholder={
                    botTokenConfigured
                      ? t(
                          "page.open_platform.plugins.telegram.bot_token_keep_placeholder",
                        )
                      : "123456:ABC-DEF..."
                  }
                />
                {botTokenConfigured && (
                  <label className="flex items-center gap-2 text-xs text-muted-foreground cursor-pointer">
                    <input
                      type="checkbox"
                      checked={clearBotToken}
                      onChange={(e) => {
                        setClearBotToken(e.target.checked);
                        if (e.target.checked) setBotTokenInput("");
                      }}
                    />
                    {t("page.open_platform.plugins.telegram.clear_bot_token")}
                  </label>
                )}
              </div>

              <div className="grid gap-3 sm:grid-cols-2">
                <div className="space-y-1.5">
                  <label
                    htmlFor="platform-bot-username"
                    className="text-xs font-medium"
                  >
                    {t("page.open_platform.plugins.telegram.bot_username")}
                  </label>
                  <Input
                    id="platform-bot-username"
                    value={botUsername}
                    onChange={(e) => setBotUsername(e.target.value)}
                    placeholder="urmail_bot"
                  />
                </div>
                <div className="space-y-1.5">
                  <label className="text-xs font-medium">
                    {t("page.open_platform.plugins.telegram.mode")}
                  </label>
                  <Select
                    value={botMode}
                    onValueChange={(v) =>
                      setBotMode(v === "polling" ? "polling" : "webhook")
                    }
                  >
                    <SelectTrigger>
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="webhook">webhook</SelectItem>
                      <SelectItem value="polling">polling</SelectItem>
                    </SelectContent>
                  </Select>
                </div>
              </div>

              <div className="space-y-1.5">
                <label
                  htmlFor="platform-webhook-url"
                  className="text-xs font-medium"
                >
                  {t("page.open_platform.plugins.telegram.webhook_url")}
                </label>
                <Input
                  id="platform-webhook-url"
                  type="url"
                  value={webhookUrlInput}
                  onChange={(e) => setWebhookUrlInput(e.target.value)}
                  placeholder="https://mail.example.com/api/open/v1/plugins/telegram-bot/webhook"
                />
              </div>

              <div className="space-y-1.5">
                <label
                  htmlFor="platform-api-base-url"
                  className="text-xs font-medium"
                >
                  {t("page.open_platform.plugins.telegram.api_base_url")}
                </label>
                <Input
                  id="platform-api-base-url"
                  type="url"
                  value={apiBaseUrlInput}
                  onChange={(e) => setApiBaseUrlInput(e.target.value)}
                  placeholder="https://api.telegram.org"
                />
              </div>

              <div className="space-y-1.5">
                <label
                  htmlFor="platform-mini-app-url"
                  className="text-xs font-medium"
                >
                  {t("page.open_platform.plugins.telegram.mini_app_url")}
                </label>
                <Input
                  id="platform-mini-app-url"
                  type="url"
                  value={miniAppUrlInput}
                  onChange={(e) => setMiniAppUrlInput(e.target.value)}
                  placeholder="https://box.urmail.cn/tg-app"
                />
              </div>

              <div className="space-y-1.5">
                <label
                  htmlFor="platform-ops-chat-ids"
                  className="text-xs font-medium"
                >
                  {t("page.open_platform.plugins.telegram.ops_chat_ids")}
                </label>
                <Input
                  id="platform-ops-chat-ids"
                  value={opsChatIdsInput}
                  onChange={(e) => setOpsChatIdsInput(e.target.value)}
                  placeholder="123456789, -100987654321"
                />
                <p className="text-[11px] text-muted-foreground">
                  {t("page.open_platform.plugins.telegram.ops_chat_ids_hint")}
                </p>
              </div>

              {platformConfigError && (
                <div className="rounded-md border border-destructive/30 bg-destructive/10 p-2.5 text-xs text-destructive">
                  {platformConfigError}
                </div>
              )}

              {platformTestResult && (
                <div
                  className={`rounded-md border p-2.5 text-xs ${
                    platformTestResult.ok
                      ? "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300"
                      : "border-destructive/30 bg-destructive/10 text-destructive"
                  }`}
                >
                  {platformTestResult.ok
                    ? t("page.open_platform.plugins.telegram.test_ok", {
                        username: platformTestResult.bot_username ?? "",
                        mode: platformTestResult.mode ?? "",
                        synced: platformTestResult.webhook_synced
                          ? t("common.yes")
                          : t("common.no"),
                      })
                    : t("page.open_platform.plugins.telegram.test_failed")}
                </div>
              )}

              <DialogFooter className="flex flex-wrap gap-2 sm:justify-between">
                <Button
                  type="button"
                  variant="outline"
                  onClick={() => void handleTestPlatformConfig()}
                  disabled={testingPlatformConfig || savingPlatformConfig}
                >
                  {testingPlatformConfig
                    ? t("state.loading")
                    : t("page.open_platform.plugins.telegram.test_and_sync")}
                </Button>
                <div className="flex gap-2">
                  <Button
                    type="button"
                    variant="outline"
                    onClick={() => setPlatformConfigPlugin(null)}
                  >
                    {t("action.cancel")}
                  </Button>
                  <Button type="submit" disabled={savingPlatformConfig}>
                    {t("action.save")}
                  </Button>
                </div>
              </DialogFooter>
            </form>
          )}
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

      <OneTimeSecretDialog
        open={Boolean(revealedSecret)}
        onOpenChange={(open) => {
          if (!open) setRevealedSecret(null);
        }}
        title={t("page.open_platform.webhooks.secret_title")}
        description={t("page.open_platform.webhooks.secret_desc")}
        secret={revealedSecret ?? ""}
      />

      <ConfirmDialog
        open={Boolean(deleteTarget)}
        onOpenChange={(open) => {
          if (!open) setDeleteTarget(null);
        }}
        title={t("page.open_platform.webhooks.delete_confirm_title")}
        description={t("page.open_platform.webhooks.delete_confirm_desc", {
          url: deleteTarget?.url ?? "",
        })}
        confirmLabel={t("action.delete")}
        destructive
        onConfirm={handleDeleteWebhook}
      />

      <NoticeDialog
        open={Boolean(notice)}
        onOpenChange={(open) => {
          if (!open) setNotice(null);
        }}
        message={notice?.message ?? ""}
        variant={notice?.variant ?? "info"}
      />
    </div>
  );
}
