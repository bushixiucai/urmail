import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { type ColumnDef } from "@tanstack/react-table";
import { useTranslation } from "react-i18next";
import {
  Activity,
  CheckCircle2,
  Eye,
  Play,
  SendHorizontal,
  Trash2,
} from "lucide-react";
import { useOptionalAuth } from "@/app/auth-context";
import { useOptionalConsoleDomain } from "@/app/console-context";
import { request } from "@/lib/api/client";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { formatBytes } from "@/lib/format-bytes";
import { formatH23DateTime } from "@/lib/format-h23";
import { consoleQueryKeys } from "@/lib/query/keys";
import {
  DataTable,
  DetailDrawer,
  FilterBar,
  InlineAlert,
  PageHeader,
  StatCard,
} from "@/components/console";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { ConfirmDialog } from "@/components/ui/notice-dialog";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { toast } from "@/components/ui/toast";

interface Health {
  terminal_recipients: number;
  accepted_recipients: number;
  acceptance_rate: number | null;
  recipient_outcomes: Record<string, number>;
  fresh: boolean;
  collection_gap: boolean;
  observed_at: string | null;
}

interface QueueEntry {
  queue_id: string;
  queue_name: string;
  arrival_time: number;
  sender: string;
  message_size: number;
  recipients: { address: string; delay_reason?: string }[];
}

interface Queue {
  observed_at: string;
  truncated: boolean;
  entries: QueueEntry[];
}

export function DeliveryPage() {
  const { t } = useTranslation();
  const auth = useOptionalAuth();
  const consoleDomain = useOptionalConsoleDomain();
  const activeDomainFqdn = consoleDomain?.selectedDomain?.fqdn ?? null;
  const queryClient = useQueryClient();
  const errorMessage = useApiErrorMessage();
  const canManage = auth ? auth.hasPermission("delivery:manage") : false;
  const canFlushAll =
    canManage && (auth ? auth.domainScope !== "selected" : true);

  const [windowVal, setWindowVal] = useState("24h");
  const [search, setSearch] = useState("");
  const [selectedEntry, setSelectedEntry] = useState<QueueEntry | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<QueueEntry | null>(null);

  const healthQuery = useQuery({
    queryKey: consoleQueryKeys.deliveryHealth(windowVal),
    queryFn: ({ signal }) =>
      request<Health>(`/api/v1/mail/health?window=${windowVal}`, { signal }),
    refetchInterval: 30_000,
  });

  const queueQuery = useQuery({
    queryKey: consoleQueryKeys.deliveryQueue,
    queryFn: ({ signal }) => request<Queue>("/api/v1/mail/queue", { signal }),
    refetchInterval: 30_000,
  });

  const flushMutation = useMutation({
    mutationFn: (queueID?: string) =>
      request("/api/v1/mail/queue/flush", {
        method: "POST",
        body: queueID ? { queue_id: queueID } : {},
      }),
    onSuccess: (_res, queueID) => {
      toast.success(
        queueID
          ? t("delivery.flush_entry_ok", {
              id: queueID,
              defaultValue: `已触发队列 ${queueID} 重试`,
            })
          : t("delivery.flush_all_ok", {
              defaultValue: "已触发全量队列立即重试",
            }),
      );
      void queryClient.invalidateQueries({
        queryKey: consoleQueryKeys.deliveryQueue,
      });
    },
    onError: (err) => toast.error(errorMessage(err)),
  });

  const deleteMutation = useMutation({
    mutationFn: (queueID: string) =>
      request(`/api/v1/mail/queue/${encodeURIComponent(queueID)}`, {
        method: "DELETE",
      }),
    onSuccess: () => {
      setDeleteTarget(null);
      toast.success(
        t("delivery.delete_entry_ok", { defaultValue: "队列邮件已移除" }),
      );
      void queryClient.invalidateQueries({
        queryKey: consoleQueryKeys.deliveryQueue,
      });
      void queryClient.invalidateQueries({
        queryKey: consoleQueryKeys.overview,
      });
    },
    onError: (err) => {
      setDeleteTarget(null);
      toast.error(errorMessage(err));
    },
  });

  const health = healthQuery.data;
  const queue = queueQuery.data;

  const filteredEntries = (queue?.entries ?? []).filter((entry) => {
    if (activeDomainFqdn) {
      const suffix = `@${activeDomainFqdn.toLowerCase()}`;
      const normalize = (addr: string) =>
        addr.trim().toLowerCase().replace(/^<|>$/g, "");
      const senderMatch = normalize(entry.sender).endsWith(suffix);
      const rcptMatch = (entry.recipients ?? []).some((r) =>
        normalize(r.address).endsWith(suffix),
      );
      if (!senderMatch && !rcptMatch) {
        return false;
      }
    }
    if (!search.trim()) return true;
    const q = search.trim().toLowerCase();
    if (
      entry.queue_id.toLowerCase().includes(q) ||
      entry.sender.toLowerCase().includes(q)
    ) {
      return true;
    }
    return (entry.recipients ?? []).some((r) =>
      r.address.toLowerCase().includes(q),
    );
  });

  const acceptanceRate =
    health?.acceptance_rate == null
      ? t("delivery.no_terminal")
      : `${(health.acceptance_rate * 100).toFixed(2)}%`;

  const columns: ColumnDef<QueueEntry, unknown>[] = [
    {
      id: "queue_id",
      header: t("delivery.col_id", { defaultValue: "队列 ID" }),
      cell: ({ row }) => (
        <div className="space-y-0.5">
          <div className="font-mono text-xs font-medium text-foreground">
            {row.original.queue_id}
          </div>
          <Badge variant="outline" className="text-[11px]">
            {row.original.queue_name}
          </Badge>
        </div>
      ),
    },
    {
      id: "sender",
      header: t("delivery.col_sender", { defaultValue: "发件人" }),
      cell: ({ row }) => (
        <span className="text-sm break-all">{row.original.sender || "—"}</span>
      ),
    },
    {
      id: "recipients",
      header: t("delivery.col_recipients", { defaultValue: "收件人与状态" }),
      cell: ({ row }) => {
        const rcpts = row.original.recipients ?? [];
        const first = rcpts[0];
        return (
          <div className="min-w-0 space-y-0.5">
            <div className="text-sm truncate">
              {first?.address ?? "—"}
              {rcpts.length > 1 && (
                <Badge
                  variant="secondary"
                  className="ml-1.5 text-[11px] tabular-nums"
                >
                  +{rcpts.length - 1}
                </Badge>
              )}
            </div>
            {first?.delay_reason && (
              <div className="text-xs text-muted-foreground truncate max-w-xs">
                {first.delay_reason}
              </div>
            )}
          </div>
        );
      },
    },
    {
      id: "size",
      header: t("delivery.col_size", { defaultValue: "大小" }),
      cell: ({ row }) => (
        <span className="text-xs text-muted-foreground tabular-nums">
          {formatBytes(row.original.message_size)}
        </span>
      ),
    },
    {
      id: "arrival",
      header: t("delivery.col_arrival", { defaultValue: "入队时间" }),
      cell: ({ row }) => (
        <span className="text-xs text-muted-foreground tabular-nums">
          {formatH23DateTime(row.original.arrival_time * 1000)}
        </span>
      ),
    },
    {
      id: "actions",
      header: () => (
        <span className="sr-only">
          {t("common.actions", { defaultValue: "操作" })}
        </span>
      ),
      cell: ({ row }) => {
        const entry = row.original;
        return (
          <div className="flex items-center justify-end gap-1">
            <Button
              size="sm"
              variant="ghost"
              aria-label={t("action.view", { defaultValue: "详情" })}
              onClick={() => setSelectedEntry(entry)}
            >
              <Eye className="h-3.5 w-3.5" />
            </Button>
            {canManage && (
              <>
                <Button
                  size="sm"
                  variant="outline"
                  disabled={flushMutation.isPending}
                  onClick={() => flushMutation.mutate(entry.queue_id)}
                >
                  <Play className="h-3 w-3 mr-1" />
                  {t("delivery.retry_one", { defaultValue: "重试" })}
                </Button>
                <Button
                  size="sm"
                  variant="ghost"
                  aria-label={t("action.delete")}
                  className="text-destructive hover:bg-destructive/10"
                  onClick={() => setDeleteTarget(entry)}
                >
                  <Trash2 className="h-3.5 w-3.5" />
                </Button>
              </>
            )}
          </div>
        );
      },
    },
  ];

  const refreshAll = () => {
    void healthQuery.refetch();
    void queueQuery.refetch();
  };

  return (
    <div className="space-y-6">
      <PageHeader
        title={t("delivery.title")}
        description={t("delivery.semantics")}
        badge={
          health ? (
            <Badge
              variant={
                health.collection_gap
                  ? "warning"
                  : health.fresh
                    ? "success"
                    : "destructive"
              }
            >
              {t(
                health.collection_gap
                  ? "delivery.collection_gap"
                  : health.fresh
                    ? "delivery.fresh"
                    : "delivery.stale",
              )}
            </Badge>
          ) : undefined
        }
        actions={
          canFlushAll ? (
            <Button
              size="sm"
              variant="outline"
              disabled={flushMutation.isPending}
              onClick={() => flushMutation.mutate(undefined)}
            >
              <Play className="h-3.5 w-3.5 mr-1.5" />
              {t("delivery.flush_all", { defaultValue: "立即重试全部队列" })}
            </Button>
          ) : undefined
        }
      />

      {healthQuery.error && (
        <InlineAlert
          variant="destructive"
          message={errorMessage(healthQuery.error)}
        />
      )}

      <div className="grid gap-4 sm:grid-cols-3">
        <StatCard
          title={t("delivery.accepted")}
          value={
            health ? (health.accepted_recipients ?? 0).toLocaleString() : "—"
          }
          icon={CheckCircle2}
          hint={
            health
              ? t("delivery.observed", {
                  time: health.observed_at
                    ? formatH23DateTime(health.observed_at)
                    : t("delivery.never_observed"),
                })
              : undefined
          }
        />
        <StatCard
          title={t("delivery.denominator")}
          value={
            health ? (health.terminal_recipients ?? 0).toLocaleString() : "—"
          }
          icon={SendHorizontal}
          hint={
            health ? (
              <div className="flex flex-wrap gap-2">
                {["sent", "bounced", "expired", "deferred"].map((s) => (
                  <span key={s}>
                    {t(`delivery.status_${s}`)}:{" "}
                    {(health.recipient_outcomes?.[s] ?? 0).toLocaleString()}
                  </span>
                ))}
              </div>
            ) : undefined
          }
        />
        <StatCard
          title={t("delivery.rate")}
          value={acceptanceRate}
          icon={Activity}
          hint={t("delivery.auto_refresh")}
        />
      </div>

      <div className="space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div>
            <h2 className="text-base font-semibold tracking-tight">
              {t("delivery.queue")}
            </h2>
            <p className="text-xs text-muted-foreground">
              {t("delivery.queue_scope")}
            </p>
          </div>
        </div>

        <FilterBar
          search={search}
          onSearchChange={setSearch}
          searchPlaceholder={t("delivery.search_queue", {
            defaultValue: "搜索队列 ID、发件人或收件人...",
          })}
          hasActiveFilters={Boolean(search)}
          onReset={() => setSearch("")}
          onRefresh={refreshAll}
          refreshing={healthQuery.isFetching || queueQuery.isFetching}
          filters={
            <Select value={windowVal} onValueChange={setWindowVal}>
              <SelectTrigger className="h-9 w-36 text-xs">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {["1h", "24h", "7d", "30d"].map((value) => (
                  <SelectItem key={value} value={value}>
                    {t(`delivery.window_${value}`)}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          }
        />

        {activeDomainFqdn && (
          <div className="flex items-center justify-between gap-2 rounded-lg border border-[var(--console-border,var(--border))] bg-muted/40 px-3 py-2 text-xs text-muted-foreground">
            <span>
              {t("delivery.domain_filter_active", {
                domain: activeDomainFqdn,
                defaultValue: `已按域名 @${activeDomainFqdn} 筛选队列`,
              })}
            </span>
            <Button
              type="button"
              variant="ghost"
              size="sm"
              className="h-6 px-2 text-xs"
              onClick={() => consoleDomain?.setSelectedDomainId(null)}
            >
              {t("common.clear", { defaultValue: "清除筛选" })}
            </Button>
          </div>
        )}

        {queueQuery.error && (
          <InlineAlert
            variant="destructive"
            message={errorMessage(queueQuery.error)}
          />
        )}

        {queue?.truncated && (
          <InlineAlert variant="warning" message={t("delivery.truncated")} />
        )}

        <DataTable
          columns={columns}
          data={filteredEntries}
          getRowId={(entry) => entry.queue_id}
          loading={queueQuery.isLoading}
          emptyIcon={<SendHorizontal className="h-5 w-5" />}
          emptyTitle={t("delivery.queue_empty")}
        />
      </div>

      <DetailDrawer
        open={selectedEntry !== null}
        onOpenChange={(open) => !open && setSelectedEntry(null)}
        title={selectedEntry?.queue_id ?? ""}
        description={
          selectedEntry
            ? `${selectedEntry.queue_name} · ${selectedEntry.sender} · ${formatH23DateTime(selectedEntry.arrival_time * 1000)}`
            : undefined
        }
      >
        {selectedEntry && (
          <div className="space-y-4">
            <div className="text-xs text-muted-foreground tabular-nums">
              {t("delivery.col_size", { defaultValue: "大小" })}:{" "}
              {formatBytes(selectedEntry.message_size)}
            </div>
            <div className="space-y-2">
              <h3 className="text-sm font-medium">
                {t("delivery.col_recipients", {
                  defaultValue: "收件人与延迟原因",
                })}
              </h3>
              <ul className="divide-y divide-[var(--console-border,var(--border))] rounded-lg border border-[var(--console-border,var(--border))] bg-[var(--console-surface,var(--card))]">
                {(selectedEntry.recipients ?? []).map((r, idx) => (
                  <li key={`${r.address}-${idx}`} className="p-3 space-y-1">
                    <div className="text-sm font-medium break-all">
                      {r.address}
                    </div>
                    {r.delay_reason && (
                      <div className="text-xs text-muted-foreground break-words">
                        {r.delay_reason}
                      </div>
                    )}
                  </li>
                ))}
              </ul>
            </div>
          </div>
        )}
      </DetailDrawer>

      <ConfirmDialog
        open={deleteTarget !== null}
        onOpenChange={(open) => !open && setDeleteTarget(null)}
        title={t("delivery.delete_confirm_title", {
          defaultValue: "确认从队列中删除邮件",
        })}
        description={t("delivery.delete_confirm_desc", {
          id: deleteTarget?.queue_id ?? "",
          defaultValue: `确定从 Postfix 队列移除 ${deleteTarget?.queue_id ?? ""} 吗？此操作不可撤销。`,
        })}
        confirmLabel={t("action.delete")}
        destructive
        onConfirm={() =>
          deleteTarget
            ? deleteMutation
                .mutateAsync(deleteTarget.queue_id)
                .then(() => undefined)
            : Promise.resolve()
        }
      />
    </div>
  );
}
