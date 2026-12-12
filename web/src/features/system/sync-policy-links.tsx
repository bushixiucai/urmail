import { useState } from "react";
import { useTranslation } from "react-i18next";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { LockOpen, PauseCircle } from "lucide-react";
import { InlineAlert } from "@/components/console";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { ConfirmDialog } from "@/components/ui/notice-dialog";
import { Skeleton } from "@/components/ui/skeleton";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { toast } from "@/components/ui/toast";
import {
  isStepUpCancelled,
  useStepUpRetry,
} from "@/features/openplatform/use-step-up-retry";
import { usePluginLifecycleErrorMessage } from "@/features/plugins/plugin-lifecycle";
import { ApiRequestError } from "@/lib/api/client";
import { formatH23DateTime } from "@/lib/format-h23";
import {
  SYNC_REASON_KEYS,
  SYNC_REASON_UNKNOWN_KEY,
  SYNC_STATE_KEYS,
  safeText,
} from "@/features/workspace/sync/sync-labels";
import type { SyncState } from "@/features/workspace/sync/sync-types";
import {
  listSyncLinks,
  suspendSyncLink,
  unlockSchedulingLink,
  type AdminSyncLink,
} from "./sync-policy-api";

export const SYNC_LINKS_QUERY_KEY = ["console", "workspace-sync", "links"];

function needsDoubleSendAck(err: unknown): boolean {
  if (
    !(err instanceof ApiRequestError) ||
    err.code !== "SYNC_CONFIRM_ACK_REQUIRED"
  ) {
    return false;
  }
  const details = err.details as { required_ack?: unknown } | undefined;
  return (
    Array.isArray(details?.required_ack) &&
    details.required_ack.includes("acknowledge_double_send")
  );
}

function stateLabelKey(state: string): string {
  return (
    (SYNC_STATE_KEYS as Record<string, string>)[state] ??
    "console.sync.links.state_unknown"
  );
}

/**
 * 可写链路的脱敏列表：管理员只看到链路 id、邮箱 id、来源类型 / 适配器、状态与计数，
 * 不含任何日程 / 联系人内容。提供「挂起」与「解除调度锁」（均走 Step-Up）。
 */
export function SyncLinksTable({ pluginId }: { pluginId?: string } = {}) {
  const { t } = useTranslation();
  const errorMessage = usePluginLifecycleErrorMessage();
  const queryClient = useQueryClient();
  const { withStepUp, stepUpDialog } = useStepUpRetry();
  const [suspendTarget, setSuspendTarget] = useState<AdminSyncLink | null>(
    null,
  );
  const [doubleSendTarget, setDoubleSendTarget] =
    useState<AdminSyncLink | null>(null);

  const query = useQuery({
    queryKey: SYNC_LINKS_QUERY_KEY,
    queryFn: listSyncLinks,
    refetchOnWindowFocus: false,
  });
  const links = (query.data ?? []).filter(
    (l) => !pluginId || l.plugin_id === pluginId,
  );

  const refresh = () =>
    queryClient.invalidateQueries({ queryKey: SYNC_LINKS_QUERY_KEY });

  const suspend = useMutation({
    mutationFn: (link: AdminSyncLink) =>
      withStepUp((token) => suspendSyncLink(link.id, token)),
    onSuccess: () => {
      toast.success(t("console.sync.links.suspended"));
      void refresh();
    },
    onError: (err) => {
      if (!isStepUpCancelled(err)) toast.error(errorMessage(err));
    },
  });

  const unlock = useMutation({
    mutationFn: async (vars: { link: AdminSyncLink; ack: boolean }) => {
      try {
        return await withStepUp((token) =>
          unlockSchedulingLink(vars.link.id, vars.ack, token),
        );
      } catch (err) {
        if (!vars.ack && needsDoubleSendAck(err)) {
          // 疑似双发：需要管理员显式确认已核实上游，再重试一次（带 acknowledge_double_send）。
          setDoubleSendTarget(vars.link);
          return null;
        }
        throw err;
      }
    },
    onSuccess: (res) => {
      if (!res) return;
      toast.success(
        res.unlocked
          ? t("console.sync.links.unlocked")
          : t("console.sync.links.not_locked"),
      );
      void refresh();
    },
    onError: (err) => {
      if (!isStepUpCancelled(err)) toast.error(errorMessage(err));
    },
  });

  return (
    <div className="space-y-3" data-testid="sync-links-table">
      <div className="space-y-1">
        <h3 className="text-sm font-semibold">
          {t("console.sync.links.title")}
        </h3>
        <p className="text-xs text-muted-foreground">
          {t("console.sync.links.desc")}
        </p>
      </div>

      {query.isLoading ? (
        <Skeleton className="h-16 w-full" />
      ) : query.isError ? (
        <InlineAlert
          variant="destructive"
          title={t("console.sync.links.load_error")}
          message={errorMessage(query.error)}
        />
      ) : links.length === 0 ? (
        <p
          className="text-xs text-muted-foreground"
          data-testid="sync-links-empty"
        >
          {t("console.sync.links.empty")}
        </p>
      ) : (
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>{t("console.sync.links.col_link")}</TableHead>
              <TableHead>{t("console.sync.links.col_source")}</TableHead>
              <TableHead>{t("console.sync.links.col_state")}</TableHead>
              <TableHead>{t("console.sync.links.col_counts")}</TableHead>
              <TableHead>{t("console.sync.links.col_last")}</TableHead>
              <TableHead className="text-right">
                {t("console.sync.links.col_actions")}
              </TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {links.map((link) => {
              const reason = link.state_reason;
              const isCalendar = link.kind === "calendar";
              const busy =
                (suspend.isPending && suspend.variables?.id === link.id) ||
                (unlock.isPending && unlock.variables?.link.id === link.id);
              return (
                <TableRow key={link.id} data-testid={`sync-link-${link.id}`}>
                  <TableCell className="text-xs">
                    <div className="font-mono">#{link.id}</div>
                    <div className="text-muted-foreground">
                      {t("console.sync.links.mailbox", { id: link.mailbox_id })}
                    </div>
                  </TableCell>
                  <TableCell className="text-xs">
                    <div>
                      {isCalendar
                        ? t("console.sync.links.kind_calendar")
                        : t("console.sync.links.kind_contacts")}
                    </div>
                    <div className="text-muted-foreground">
                      {safeText(link.plugin_id || link.adapter, 80)}
                    </div>
                  </TableCell>
                  <TableCell className="text-xs">
                    <Badge
                      variant={
                        link.state === "active"
                          ? "success"
                          : link.state === "needs_attention" ||
                              link.state === "suspended"
                            ? "warning"
                            : "secondary"
                      }
                    >
                      {t(stateLabelKey(link.state as SyncState))}
                    </Badge>
                    {reason && (
                      <div className="mt-1 text-muted-foreground">
                        {t(SYNC_REASON_KEYS[reason] ?? SYNC_REASON_UNKNOWN_KEY)}
                      </div>
                    )}
                    {isCalendar && link.sched_lock && (
                      <div
                        className="mt-1 text-[var(--um-warning-text)]"
                        data-testid={`sync-link-sched-lock-${link.id}`}
                      >
                        {t(
                          SYNC_REASON_KEYS[link.sched_lock] ??
                            SYNC_REASON_UNKNOWN_KEY,
                        )}
                      </div>
                    )}
                  </TableCell>
                  <TableCell className="text-xs">
                    {t("console.sync.links.counts", {
                      pending: link.counts?.pending ?? 0,
                      failed: link.counts?.failed ?? 0,
                      held: link.counts?.held ?? 0,
                      conflicts: link.counts?.conflicts ?? 0,
                    })}
                  </TableCell>
                  <TableCell className="text-xs text-muted-foreground">
                    {link.last_push_at || link.last_pull_at
                      ? formatH23DateTime(
                          (link.last_push_at || link.last_pull_at) as string,
                        )
                      : "—"}
                  </TableCell>
                  <TableCell className="text-right">
                    <div className="flex flex-wrap justify-end gap-2">
                      {isCalendar && Boolean(link.sched_lock) && (
                        <Button
                          type="button"
                          size="sm"
                          variant="outline"
                          disabled={busy}
                          onClick={() => unlock.mutate({ link, ack: false })}
                          data-testid={`sync-link-unlock-${link.id}`}
                        >
                          <LockOpen
                            className="mr-1.5 h-3.5 w-3.5"
                            aria-hidden="true"
                          />
                          {t("console.sync.links.unlock")}
                        </Button>
                      )}
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        disabled={busy || link.state === "suspended"}
                        onClick={() => setSuspendTarget(link)}
                        data-testid={`sync-link-suspend-${link.id}`}
                      >
                        <PauseCircle
                          className="mr-1.5 h-3.5 w-3.5"
                          aria-hidden="true"
                        />
                        {t("console.sync.links.suspend")}
                      </Button>
                    </div>
                  </TableCell>
                </TableRow>
              );
            })}
          </TableBody>
        </Table>
      )}

      <ConfirmDialog
        open={suspendTarget !== null}
        onOpenChange={(next) => {
          if (!next) setSuspendTarget(null);
        }}
        title={t("console.sync.links.suspend_title")}
        description={t("console.sync.links.suspend_confirm")}
        confirmLabel={t("console.sync.links.suspend")}
        destructive
        onConfirm={() => {
          // 先关确认框：Step-Up 对话框不能叠在它上面。
          const target = suspendTarget;
          setSuspendTarget(null);
          if (target) suspend.mutate(target);
        }}
      />
      <ConfirmDialog
        open={doubleSendTarget !== null}
        onOpenChange={(next) => {
          if (!next) setDoubleSendTarget(null);
        }}
        title={t("console.sync.links.double_send_title")}
        description={t("console.sync.links.double_send_confirm")}
        confirmLabel={t("console.sync.links.double_send_action")}
        destructive
        onConfirm={() => {
          const target = doubleSendTarget;
          setDoubleSendTarget(null);
          if (target) unlock.mutate({ link: target, ack: true });
        }}
      />
      {stepUpDialog}
    </div>
  );
}
