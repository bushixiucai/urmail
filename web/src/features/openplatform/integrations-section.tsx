import { FormEvent, useCallback, useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  Blocks,
  ExternalLink,
  Plus,
  RefreshCw,
  RotateCcw,
  Search,
  Store,
  Trash2,
  Webhook,
} from "lucide-react";
import { request } from "@/lib/api/client";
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
import { OneTimeSecretDialog } from "./secret-dialog";
import type {
  MarketplaceEntry,
  PluginRecord,
  WebhookEndpoint,
} from "./types";

function getPluginId(p: PluginRecord): string {
  return String(p.plugin_id ?? p.manifest?.id ?? p.id);
}

function getPluginName(p: PluginRecord): string {
  return p.manifest?.name ?? getPluginId(p);
}

export function IntegrationsSection() {
  const { t } = useTranslation();
  const errorMessage = useApiErrorMessage();

  const [webhooks, setWebhooks] = useState<WebhookEndpoint[]>([]);
  const [plugins, setPlugins] = useState<PluginRecord[]>([]);
  const [catalog, setCatalog] = useState<MarketplaceEntry[]>([]);

  const [loadingWebhooks, setLoadingWebhooks] = useState(true);
  const [loadingPlugins, setLoadingPlugins] = useState(true);
  const [loadingCatalog, setLoadingCatalog] = useState(true);

  const [webhooksError, setWebhooksError] = useState<string | null>(null);
  const [pluginsError, setPluginsError] = useState<string | null>(null);
  const [catalogError, setCatalogError] = useState<string | null>(null);

  const [catalogSearch, setCatalogSearch] = useState("");
  const [replayDeliveryId, setReplayDeliveryId] = useState("");
  const [replaying, setReplaying] = useState(false);

  // Create webhook dialog
  const [createWebhookOpen, setCreateWebhookOpen] = useState(false);
  const [webhookUrl, setWebhookUrl] = useState("");
  const [webhookEvents, setWebhookEvents] = useState(
    "message.received,message.sent",
  );
  const [creatingWebhook, setCreatingWebhook] = useState(false);

  const [revealedSecret, setRevealedSecret] = useState<string | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<WebhookEndpoint | null>(
    null,
  );
  const [notice, setNotice] = useState<{
    variant: "error" | "info";
    message: string;
  } | null>(null);

  const loadWebhooks = useCallback(async () => {
    setLoadingWebhooks(true);
    setWebhooksError(null);
    try {
      const res = await request<
        | {
            webhooks?: WebhookEndpoint[];
            endpoints?: WebhookEndpoint[];
            items?: WebhookEndpoint[];
          }
        | WebhookEndpoint[]
      >("/api/open/v1/webhooks", { cache: "no-store" });
      const list = Array.isArray(res)
        ? res
        : (res.webhooks ?? res.endpoints ?? res.items ?? []);
      setWebhooks(list);
    } catch (err: unknown) {
      setWebhooksError(errorMessage(err));
    } finally {
      setLoadingWebhooks(false);
    }
  }, [errorMessage]);

  const loadPlugins = useCallback(async () => {
    setLoadingPlugins(true);
    setPluginsError(null);
    try {
      const res = await request<
        { plugins?: PluginRecord[]; items?: PluginRecord[] } | PluginRecord[]
      >("/api/open/v1/plugins", { cache: "no-store" });
      const list = Array.isArray(res) ? res : (res.plugins ?? res.items ?? []);
      setPlugins(list);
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
        | { items?: MarketplaceEntry[]; entries?: MarketplaceEntry[] }
        | MarketplaceEntry[]
      >("/api/open/v1/marketplace/catalog", { cache: "no-store" });
      const list = Array.isArray(res)
        ? res
        : (res.items ?? res.entries ?? []);
      setCatalog(list);
    } catch (err: unknown) {
      setCatalogError(errorMessage(err));
    } finally {
      setLoadingCatalog(false);
    }
  }, [errorMessage]);

  useEffect(() => {
    void loadWebhooks();
    void loadPlugins();
    void loadCatalog();
  }, [loadWebhooks, loadPlugins, loadCatalog]);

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
      const eventTypes = webhookEvents
        .split(",")
        .map((s) => s.trim())
        .filter(Boolean);
      const res = await request<{ secret?: string }>("/api/open/v1/webhooks", {
        method: "POST",
        body: {
          url: webhookUrl.trim(),
          event_types: eventTypes,
        },
      });
      setCreateWebhookOpen(false);
      setWebhookUrl("");
      if (res.secret) {
        setRevealedSecret(res.secret);
      }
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

  const handleReplayDelivery = async (e: FormEvent) => {
    e.preventDefault();
    const id = Number(replayDeliveryId);
    if (!Number.isFinite(id) || id <= 0) return;
    setReplaying(true);
    try {
      await request(`/api/open/v1/webhooks/deliveries/${id}/replay`, {
        method: "POST",
      });
      setReplayDeliveryId("");
      setNotice({
        variant: "info",
        message: t("page.open_platform.webhooks.replay_queued", { id }),
      });
    } catch (err: unknown) {
      setNotice({ variant: "error", message: errorMessage(err) });
    } finally {
      setReplaying(false);
    }
  };

  const handleTogglePlugin = async (plugin: PluginRecord) => {
    const pid = getPluginId(plugin);
    try {
      await request(`/api/open/v1/plugins/${encodeURIComponent(pid)}`, {
        method: "PATCH",
        body: { enabled: !plugin.enabled },
      });
      await loadPlugins();
    } catch (err: unknown) {
      setNotice({ variant: "error", message: errorMessage(err) });
    }
  };

  const handleInstallCatalogEntry = async (entry: MarketplaceEntry) => {
    try {
      await request("/api/open/v1/plugins", {
        method: "POST",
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
      setNotice({ variant: "error", message: errorMessage(err) });
    }
  };

  return (
    <div className="space-y-6">
      {/* Webhooks */}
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
            <div className="space-y-2">
              <Skeleton className="h-10 w-full" />
              <Skeleton className="h-10 w-full" />
            </div>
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
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{t("page.open_platform.webhooks.url")}</TableHead>
                  <TableHead>
                    {t("page.open_platform.webhooks.events")}
                  </TableHead>
                  <TableHead>{t("page.open_platform.common.status")}</TableHead>
                  <TableHead>
                    {t("page.open_platform.common.created_at")}
                  </TableHead>
                  <TableHead className="text-right">
                    {t("page.open_platform.common.actions")}
                  </TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {webhooks.map((wh) => (
                  <TableRow key={wh.id}>
                    <TableCell className="font-mono text-xs max-w-xs truncate">
                      {wh.url}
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
                        <Badge
                          variant={wh.enabled ? "success" : "secondary"}
                        >
                          {wh.enabled
                            ? t("status.active")
                            : t("status.disabled")}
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
                    <TableCell className="text-right">
                      <Button
                        variant="ghost"
                        size="sm"
                        className="h-8 text-xs text-destructive hover:text-destructive"
                        onClick={() => setDeleteTarget(wh)}
                      >
                        <Trash2 className="h-3.5 w-3.5 mr-1" />
                        {t("action.delete")}
                      </Button>
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          )}

          {/* Delivery replay bar */}
          <form
            onSubmit={(e) => void handleReplayDelivery(e)}
            className="flex flex-wrap items-center gap-2 pt-2 border-t"
          >
            <Input
              type="number"
              min={1}
              value={replayDeliveryId}
              onChange={(e) => setReplayDeliveryId(e.target.value)}
              placeholder={t("page.open_platform.webhooks.replay_placeholder")}
              className="w-56 h-8 text-xs"
            />
            <Button
              type="submit"
              variant="outline"
              size="sm"
              className="h-8 gap-1.5 text-xs"
              disabled={replaying || !replayDeliveryId}
            >
              <RotateCcw className="h-3.5 w-3.5" />
              {t("page.open_platform.webhooks.replay_button")}
            </Button>
          </form>
        </CardContent>
      </Card>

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
        <CardContent>
          {loadingPlugins ? (
            <div className="space-y-2">
              <Skeleton className="h-10 w-full" />
              <Skeleton className="h-10 w-full" />
            </div>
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
                  return (
                    <TableRow key={pid}>
                      <TableCell>
                        <div className="font-medium">
                          {getPluginName(plugin)}
                        </div>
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
                          <Badge
                            variant={plugin.enabled ? "success" : "secondary"}
                          >
                            {plugin.enabled
                              ? t("status.active")
                              : t("status.disabled")}
                          </Badge>
                          {plugin.approved_by_operator === false && (
                            <Badge variant="outline">
                              {t("page.open_platform.plugins.pending_approval")}
                            </Badge>
                          )}
                        </div>
                      </TableCell>
                      <TableCell className="text-right">
                        <Switch
                          checked={plugin.enabled}
                          onCheckedChange={() => void handleTogglePlugin(plugin)}
                          aria-label={pid}
                        />
                      </TableCell>
                    </TableRow>
                  );
                })}
              </TableBody>
            </Table>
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
                    ) : (
                      <Button
                        size="sm"
                        variant="outline"
                        className="h-7 text-xs"
                        onClick={() => void handleInstallCatalogEntry(entry)}
                      >
                        {t("page.open_platform.marketplace.install")}
                      </Button>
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
        <DialogContent className="max-w-md">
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
              <Input
                value={webhookEvents}
                onChange={(e) => setWebhookEvents(e.target.value)}
                placeholder="message.received,message.sent"
              />
              <p className="text-[11px] text-muted-foreground">
                {t("page.open_platform.common.comma_separated_hint")}
              </p>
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
                disabled={creatingWebhook || !webhookUrl.trim()}
              >
                {t("action.create")}
              </Button>
            </DialogFooter>
          </form>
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
