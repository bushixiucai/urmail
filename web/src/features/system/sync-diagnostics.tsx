import { useState } from "react";
import { useTranslation } from "react-i18next";
import {
  useInfiniteQuery,
  useMutation,
  useQueryClient,
} from "@tanstack/react-query";
import { RotateCcw } from "lucide-react";
import { InlineAlert } from "@/components/console";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { ConfirmDialog } from "@/components/ui/notice-dialog";
import { Skeleton } from "@/components/ui/skeleton";
import { toast } from "@/components/ui/toast";
import {
  isStepUpCancelled,
  useStepUpRetry,
} from "@/features/openplatform/use-step-up-retry";
import {
  usePluginLifecycleErrorMessage,
  usePluginSuperAdmin,
} from "@/features/plugins/plugin-lifecycle";
import {
  SYNC_REASON_KEYS,
  SYNC_REASON_UNKNOWN_KEY,
  safeText,
} from "@/features/workspace/sync/sync-labels";
import { formatH23DateTime } from "@/lib/format-h23";
import {
  getSyncDiagnostics,
  replayDeadLetter,
  type SyncBreakerView,
  type SyncDeadLetter,
} from "./sync-policy-api";

export const SYNC_DIAGNOSTICS_QUERY_KEY = [
  "console",
  "workspace-sync",
  "diagnostics",
];

/** 熔断器状态 → 标签（封闭枚举，未知状态回退到 unknown）。 */
const BREAKER_STATE_KEYS: Record<string, string> = {
  closed: "console.sync.diag.breaker_closed",
  open: "console.sync.diag.breaker_open",
  half_open: "console.sync.diag.breaker_half_open",
};

const BREAKER_KIND_KEYS: Record<string, string> = {
  plugin: "console.sync.diag.kind_plugin",
  host: "console.sync.diag.kind_host",
};

const OP_KEYS: Record<string, string> = {
  upsert: "console.sync.diag.op_upsert",
  delete: "console.sync.diag.op_delete",
};

function BreakerRow({ b }: { b: SyncBreakerView }) {
  const { t } = useTranslation();
  return (
    <li
      className="flex flex-wrap items-center justify-between gap-2 rounded border border-border/60 bg-muted/20 px-2.5 py-1.5 text-xs"
      data-testid={`sync-breaker-${b.kind}-${b.key}`}
    >
      <span className="min-w-0 break-all">
        <span className="text-muted-foreground">
          {t(BREAKER_KIND_KEYS[b.kind] ?? "console.sync.diag.kind_unknown")}
        </span>{" "}
        <span className="font-mono">{safeText(b.key, 120)}</span>
      </span>
      <span className="flex items-center gap-2">
        <span className="text-muted-foreground">
          {t("console.sync.diag.breaker_links", { count: b.links })}
        </span>
        <Badge variant={b.state === "closed" ? "success" : "warning"}>
          {t(BREAKER_STATE_KEYS[b.state] ?? "console.sync.diag.state_unknown")}
        </Badge>
      </span>
    </li>
  );
}

/**
 * 熔断 / 死信诊断（设计 §9.6 / C.0.4·E）：
 * - 熔断器状态与「已触发保护」的链路数只读展示（plugins:read）；
 * - 死信列表只有标识 / 操作 / 次数 / 错误码 / 时间，没有条目内容或收件人；
 * - 重放（仅超级管理员，Step-Up）把死信放回出站队列；涉及调度通知的死信不能由管理员重放。
 */
export function SyncDiagnosticsPanel({ pluginId }: { pluginId?: string }) {
  const { t } = useTranslation();
  const isSuperAdmin = usePluginSuperAdmin();
  const errorMessage = usePluginLifecycleErrorMessage();
  const queryClient = useQueryClient();
  const { withStepUp, stepUpDialog } = useStepUpRetry();
  const [replayTarget, setReplayTarget] = useState<SyncDeadLetter | null>(null);

  const key = [...SYNC_DIAGNOSTICS_QUERY_KEY, pluginId ?? ""];
  const query = useInfiniteQuery({
    queryKey: key,
    queryFn: ({ pageParam }) =>
      getSyncDiagnostics({ pluginId, cursor: pageParam }),
    initialPageParam: 0,
    getNextPageParam: (last) => last?.next_cursor || undefined,
    refetchOnWindowFocus: false,
  });

  const replay = useMutation({
    mutationFn: (letter: SyncDeadLetter) =>
      withStepUp((token) => replayDeadLetter(letter.id, token)),
    onSuccess: () => {
      toast.success(t("console.sync.diag.replayed"));
      void queryClient.invalidateQueries({
        queryKey: SYNC_DIAGNOSTICS_QUERY_KEY,
      });
      void queryClient.invalidateQueries({
        queryKey: ["console", "workspace-sync", "links"],
      });
    },
    onError: (err) => {
      if (!isStepUpCancelled(err)) toast.error(errorMessage(err));
    },
  });

  const pages = query.data?.pages ?? [];
  const breakers = pages[0]?.breakers ?? [];
  const tripped = pages[0]?.tripped_links ?? [];
  const letters = pages.flatMap((p) => p?.dead_letters ?? []);
  const total = pages[0]?.dead_letter_total ?? letters.length;

  return (
    <div className="space-y-3" data-testid="sync-diagnostics">
      <div className="space-y-1">
        <h3 className="text-sm font-semibold">
          {t("console.sync.diag.title")}
        </h3>
        <p className="text-xs text-muted-foreground">
          {t("console.sync.diag.desc")}
        </p>
      </div>

      {query.isLoading ? (
        <Skeleton className="h-16 w-full" />
      ) : query.isError ? (
        <InlineAlert
          variant="destructive"
          title={t("console.sync.diag.load_error")}
          message={errorMessage(query.error)}
        />
      ) : (
        <>
          <div className="space-y-1.5">
            <h4 className="text-xs font-medium">
              {t("console.sync.diag.breakers")}
              {tripped.length > 0 && (
                <span
                  className="ml-2 font-normal text-[var(--um-warning-text)]"
                  data-testid="sync-diag-tripped"
                >
                  {t("console.sync.diag.tripped", { count: tripped.length })}
                </span>
              )}
            </h4>
            {breakers.length === 0 ? (
              <p
                className="text-xs text-muted-foreground"
                data-testid="sync-diag-no-breakers"
              >
                {t("console.sync.diag.no_breakers")}
              </p>
            ) : (
              <ul className="space-y-1.5">
                {breakers.map((b) => (
                  <BreakerRow key={`${b.kind}:${b.key}`} b={b} />
                ))}
              </ul>
            )}
          </div>

          <div className="space-y-1.5">
            <h4 className="text-xs font-medium">
              {t("console.sync.diag.dead_letters", { count: total })}
            </h4>
            {letters.length === 0 ? (
              <p
                className="text-xs text-muted-foreground"
                data-testid="sync-diag-no-dead-letters"
              >
                {t("console.sync.diag.no_dead_letters")}
              </p>
            ) : (
              <ul className="space-y-1.5">
                {letters.map((d) => (
                  <li
                    key={d.id}
                    className="flex flex-wrap items-start justify-between gap-2 rounded border border-border/60 px-2.5 py-1.5 text-xs"
                    data-testid={`sync-dead-letter-${d.id}`}
                  >
                    <div className="min-w-0 space-y-0.5">
                      <div>
                        {t("console.sync.diag.letter_head", {
                          link: d.link_id,
                          mailbox: d.mailbox_id,
                        })}{" "}
                        <span className="text-muted-foreground">
                          {t(OP_KEYS[d.op] ?? "console.sync.diag.op_unknown")}
                        </span>
                      </div>
                      <div className="text-muted-foreground">
                        {t(
                          SYNC_REASON_KEYS[d.error_code] ??
                            SYNC_REASON_UNKNOWN_KEY,
                        )}{" "}
                        <code className="font-mono text-[11px]">
                          {safeText(d.error_code, 48)}
                        </code>
                        {" · "}
                        {t("console.sync.diag.attempts", { count: d.attempts })}
                        {" · "}
                        {formatH23DateTime(d.last_enqueued_at)}
                      </div>
                      {!d.replayable && (
                        <div
                          className="text-[var(--um-warning-text)]"
                          data-testid={`sync-dead-letter-locked-${d.id}`}
                        >
                          {t("console.sync.diag.not_replayable")}
                        </div>
                      )}
                    </div>
                    {isSuperAdmin && d.replayable && (
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        disabled={
                          replay.isPending && replay.variables?.id === d.id
                        }
                        onClick={() => setReplayTarget(d)}
                        data-testid={`sync-dead-letter-replay-${d.id}`}
                      >
                        <RotateCcw
                          className="mr-1.5 h-3.5 w-3.5"
                          aria-hidden="true"
                        />
                        {t("console.sync.diag.replay")}
                      </Button>
                    )}
                  </li>
                ))}
              </ul>
            )}
            {query.hasNextPage && (
              <Button
                type="button"
                size="sm"
                variant="ghost"
                disabled={query.isFetchingNextPage}
                onClick={() => void query.fetchNextPage()}
                data-testid="sync-diag-more"
              >
                {t("console.sync.diag.more")}
              </Button>
            )}
          </div>
        </>
      )}

      <ConfirmDialog
        open={replayTarget !== null}
        onOpenChange={(next) => {
          if (!next) setReplayTarget(null);
        }}
        title={t("console.sync.diag.replay_title")}
        description={t("console.sync.diag.replay_confirm")}
        confirmLabel={t("console.sync.diag.replay")}
        onConfirm={() => {
          // 先关确认框：Step-Up 对话框不能叠在它上面。
          const target = replayTarget;
          setReplayTarget(null);
          if (target) replay.mutate(target);
        }}
      />
      {stepUpDialog}
    </div>
  );
}
