import { FormEvent, useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  ChevronDown,
  ChevronRight,
  Plus,
  RefreshCw,
  RotateCcw,
  Trash2,
  Webhook,
} from "lucide-react";
import { useOptionalAuth } from "@/app/auth-context";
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
import { ConfirmDialog } from "@/components/ui/notice-dialog";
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
import { OneTimeSecretDialog } from "./secret-dialog";
import type { WebhookDelivery, WebhookEndpoint } from "./types";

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

export function WebhooksSection() {
  const { t } = useTranslation();
  const errorMessage = useApiErrorMessage();
  const auth = useOptionalAuth();
  const canReadWebhooks = auth
    ? auth.hasAnyPermission("open_api:read", "open_api:write")
    : true;

  const [webhooks, setWebhooks] = useState<WebhookEndpoint[]>([]);
  const [loadingWebhooks, setLoadingWebhooks] = useState(true);
  const [webhooksError, setWebhooksError] = useState<string | null>(null);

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
  const [revealedSecret, setRevealedSecret] = useState<string | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<WebhookEndpoint | null>(
    null,
  );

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

  useEffect(() => {
    void loadWebhooks();
  }, [loadWebhooks]);

  const loadDeliveries = async (endpointId: number, cursor = "") => {
    setLoadingDeliveries(true);
    try {
      const qs = cursor
        ? `?cursor=${encodeURIComponent(cursor)}&limit=10`
        : "?limit=10";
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
      toast.error(errorMessage(err));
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
      toast.error(errorMessage(err));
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
      toast.error(errorMessage(err));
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
      toast.error(errorMessage(err));
    }
  };

  const handleReplayDelivery = async (deliveryId: number) => {
    try {
      await request(`/api/open/v1/webhooks/deliveries/${deliveryId}/replay`, {
        method: "POST",
      });
      toast.success(
        t("page.open_platform.webhooks.replay_queued", {
          id: deliveryId,
        }),
      );
      if (expandedEndpointId) {
        void loadDeliveries(expandedEndpointId);
      }
    } catch (err: unknown) {
      toast.error(errorMessage(err));
    }
  };

  return (
    <div className="space-y-6">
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
                      <TableHead>
                        {t("page.open_platform.webhooks.url")}
                      </TableHead>
                      <TableHead>
                        {t("page.open_platform.webhooks.events")}
                      </TableHead>
                      <TableHead>
                        {t("page.open_platform.common.status")}
                      </TableHead>
                      <TableHead>
                        {t("page.open_platform.common.created_at")}
                      </TableHead>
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
                              onClick={() =>
                                handleToggleExpandDeliveries(wh.id)
                              }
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
                                onCheckedChange={() =>
                                  void handleToggleWebhook(wh)
                                }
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
                          <TableCell className="text-right space-x-1">
                            <Button
                              variant="outline"
                              size="sm"
                              className="h-7 text-xs"
                              onClick={() =>
                                handleToggleExpandDeliveries(wh.id)
                              }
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
                            <TableHead>
                              {t("page.open_platform.webhooks.events")}
                            </TableHead>
                            <TableHead>
                              {t("page.open_platform.common.status")}
                            </TableHead>
                            <TableHead>HTTP</TableHead>
                            <TableHead>
                              {t("page.open_platform.common.created_at")}
                            </TableHead>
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
                                  onClick={() =>
                                    void handleReplayDelivery(del.id)
                                  }
                                >
                                  <RotateCcw className="h-3 w-3" />
                                  {t(
                                    "page.open_platform.webhooks.replay_button",
                                  )}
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
                          void loadDeliveries(
                            expandedEndpointId,
                            deliveriesNextCursor,
                          )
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

      {/* Create Webhook Dialog */}
      <Dialog open={createWebhookOpen} onOpenChange={setCreateWebhookOpen}>
        <DialogContent className="max-w-lg">
          <DialogHeader>
            <DialogTitle>{t("page.open_platform.webhooks.create")}</DialogTitle>
            <DialogDescription>
              {t("page.open_platform.webhooks.create_desc")}
            </DialogDescription>
          </DialogHeader>
          <form
            onSubmit={(e) => void handleCreateWebhook(e)}
            className="space-y-4"
          >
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
                  creatingWebhook ||
                  !webhookUrl.trim() ||
                  webhookEvents.length === 0
                }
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
    </div>
  );
}
