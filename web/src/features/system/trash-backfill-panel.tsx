import { useState } from "react";
import { useTranslation } from "react-i18next";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Pause, Play, RefreshCw, Square, Trash2 } from "lucide-react";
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
import { formatH23DateTime } from "@/lib/format-h23";
import {
  controlTrashBackfill,
  getTrashBackfill,
  type TrashBackfillAction,
  type TrashBackfillStatus,
} from "./sync-policy-api";

export const TRASH_BACKFILL_QUERY_KEY = [
  "console",
  "workspace-sync",
  "trash-backfill",
];

/** 阶段 / 暂停原因 → i18n key 的封闭映射（字面量，i18ncheck 据此判定「在用」）。 */
const STAGE_KEYS: Record<string, string> = {
  stamp: "console.sync.backfill.stage.stamp",
  wait: "console.sync.backfill.stage.wait",
  purge: "console.sync.backfill.stage.purge",
  done: "console.sync.backfill.stage.done",
  paused: "console.sync.backfill.stage.paused",
  aborted: "console.sync.backfill.stage.aborted",
};
const PAUSE_REASON_KEYS: Record<string, string> = {
  RESTORE: "console.sync.backfill.pause.RESTORE",
  ERRORS: "console.sync.backfill.pause.ERRORS",
  OPERATOR: "console.sync.backfill.pause.OPERATOR",
};

function fmt(value?: string): string {
  return value ? formatH23DateTime(value) : "—";
}

function canDo(status: TrashBackfillStatus, action: TrashBackfillAction) {
  if (!status.started) return false;
  const stage = status.stage;
  if (action === "pause")
    return stage === "stamp" || stage === "wait" || stage === "purge";
  if (action === "resume") return stage === "paused";
  // abort：未结束的阶段都可中止
  return stage !== "done" && stage !== "aborted";
}

/**
 * 存量墓碑清理（回收站回填，设计 §9.3.1）的状态与控制：
 * 展示阶段、各租户「可见 N / 将清理 N / 涉及邮箱 M / 最早与最晚清理时刻」；
 * 暂停 / 继续 / 中止走 Step-Up，仅超级管理员（与后端一致）。
 */
export function TrashBackfillPanel() {
  const { t } = useTranslation();
  const isSuperAdmin = usePluginSuperAdmin();
  const errorMessage = usePluginLifecycleErrorMessage();
  const queryClient = useQueryClient();
  const { withStepUp, stepUpDialog } = useStepUpRetry();
  const [abortOpen, setAbortOpen] = useState(false);

  const query = useQuery({
    queryKey: TRASH_BACKFILL_QUERY_KEY,
    queryFn: getTrashBackfill,
    enabled: isSuperAdmin,
    refetchOnWindowFocus: false,
    refetchInterval: (q) => {
      const stage = q.state.data?.stage;
      return stage === "stamp" || stage === "purge" ? 15000 : false;
    },
  });
  const status = query.data;

  const control = useMutation({
    mutationFn: (action: TrashBackfillAction) =>
      withStepUp((token) => controlTrashBackfill(action, token)),
    onSuccess: (next, action) => {
      queryClient.setQueryData(TRASH_BACKFILL_QUERY_KEY, next);
      toast.success(
        action === "pause"
          ? t("console.sync.backfill.paused")
          : action === "resume"
            ? t("console.sync.backfill.resumed")
            : t("console.sync.backfill.aborted"),
      );
    },
    onError: (err) => {
      if (!isStepUpCancelled(err)) toast.error(errorMessage(err));
    },
  });

  if (!isSuperAdmin) return null;

  const stageKey = status ? STAGE_KEYS[status.stage] : undefined;
  const pauseKey = status?.pause_reason
    ? (PAUSE_REASON_KEYS[status.pause_reason] ??
      "console.sync.backfill.pause.other")
    : undefined;

  return (
    <section
      className="space-y-4 rounded-lg border border-border bg-card p-5"
      data-testid="trash-backfill-panel"
    >
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="space-y-1">
          <h2 className="flex items-center gap-2 text-base font-semibold">
            <Trash2 className="h-4 w-4 text-primary" aria-hidden="true" />
            {t("console.sync.backfill.title")}
          </h2>
          <p className="max-w-2xl text-xs text-muted-foreground">
            {t("console.sync.backfill.desc")}
          </p>
        </div>
        <Button
          type="button"
          variant="ghost"
          size="sm"
          disabled={query.isFetching}
          onClick={() => void query.refetch()}
        >
          <RefreshCw className="mr-1 h-3.5 w-3.5" aria-hidden="true" />
          {t("action.refresh")}
        </Button>
      </div>

      {query.isLoading ? (
        <Skeleton className="h-16 w-full" />
      ) : query.isError || !status ? (
        <InlineAlert
          variant="destructive"
          title={t("console.sync.backfill.load_error")}
          message={errorMessage(query.error)}
        />
      ) : !status.started ? (
        <p
          className="text-xs text-muted-foreground"
          data-testid="trash-backfill-not-started"
        >
          {t("console.sync.backfill.not_started")}
        </p>
      ) : (
        <>
          <dl className="grid grid-cols-2 gap-x-6 gap-y-3 text-xs sm:grid-cols-4">
            <div>
              <dt className="text-muted-foreground">
                {t("console.sync.backfill.stage_label")}
              </dt>
              <dd className="mt-1" data-testid="trash-backfill-stage">
                <Badge
                  variant={
                    status.stage === "paused"
                      ? "warning"
                      : status.stage === "aborted"
                        ? "destructive"
                        : status.stage === "done"
                          ? "success"
                          : "secondary"
                  }
                >
                  {t(stageKey ?? "console.sync.backfill.stage.unknown")}
                </Badge>
              </dd>
            </div>
            <div>
              <dt className="text-muted-foreground">
                {t("console.sync.backfill.armed_at")}
              </dt>
              <dd className="mt-1">{fmt(status.armed_at)}</dd>
            </div>
            <div>
              <dt className="text-muted-foreground">
                {t("console.sync.backfill.cutoff")}
              </dt>
              <dd className="mt-1">{fmt(status.cutoff)}</dd>
            </div>
            <div>
              <dt className="text-muted-foreground">
                {t("console.sync.backfill.counts_label")}
              </dt>
              <dd className="mt-1">
                {t("console.sync.backfill.counts", {
                  visible: status.counts?.stamped_visible ?? 0,
                  expired: status.counts?.stamped_expired ?? 0,
                  purged: status.counts?.purged ?? 0,
                })}
              </dd>
            </div>
          </dl>

          {pauseKey && <InlineAlert variant="warning" message={t(pauseKey)} />}

          {(status.tenants ?? []).length > 0 && (
            <ul
              className="space-y-1.5 text-xs"
              data-testid="trash-backfill-tenants"
            >
              {(status.tenants ?? []).map((tn) => (
                <li
                  key={tn.tenant_id}
                  className="rounded border border-border/60 bg-muted/20 px-3 py-2"
                >
                  <span className="font-medium">
                    {t("console.sync.backfill.tenant", { id: tn.tenant_id })}
                  </span>
                  {" · "}
                  {t("console.sync.backfill.tenant_counts", {
                    visible: tn.visible,
                    to_purge: tn.to_purge,
                    mailboxes: tn.mailboxes,
                  })}
                  {" · "}
                  {t("console.sync.backfill.tenant_window", {
                    from: fmt(tn.earliest_purge),
                    to: fmt(tn.latest_purge),
                  })}
                </li>
              ))}
            </ul>
          )}

          <div className="flex flex-wrap items-center gap-2">
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={control.isPending || !canDo(status, "pause")}
              onClick={() => control.mutate("pause")}
              data-testid="trash-backfill-pause"
            >
              <Pause className="mr-1.5 h-3.5 w-3.5" aria-hidden="true" />
              {t("console.sync.backfill.pause_action")}
            </Button>
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={control.isPending || !canDo(status, "resume")}
              onClick={() => control.mutate("resume")}
              data-testid="trash-backfill-resume"
            >
              <Play className="mr-1.5 h-3.5 w-3.5" aria-hidden="true" />
              {t("console.sync.backfill.resume_action")}
            </Button>
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={control.isPending || !canDo(status, "abort")}
              onClick={() => setAbortOpen(true)}
              data-testid="trash-backfill-abort"
            >
              <Square className="mr-1.5 h-3.5 w-3.5" aria-hidden="true" />
              {t("console.sync.backfill.abort_action")}
            </Button>
            <span className="text-[11px] text-muted-foreground">
              {t("console.sync.policy.stepup_note")}
            </span>
          </div>
        </>
      )}

      <ConfirmDialog
        open={abortOpen}
        onOpenChange={setAbortOpen}
        title={t("console.sync.backfill.abort_title")}
        description={t("console.sync.backfill.abort_confirm")}
        confirmLabel={t("console.sync.backfill.abort_action")}
        destructive
        onConfirm={() => {
          // 先关确认框：Step-Up 对话框不能叠在它上面。
          setAbortOpen(false);
          control.mutate("abort");
        }}
      />
      {stepUpDialog}
    </section>
  );
}
