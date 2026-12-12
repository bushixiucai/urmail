import { useTranslation } from "react-i18next";
import { Undo2, X } from "lucide-react";
import { Button } from "@/components/ui/button";
import type { SyncNotification } from "./sync-types";

export interface SyncUndoState {
  /** counting：窗口内可撤销；undoing：撤销请求进行中；undone：已撤销；done：窗口已过（已同步 / 已通知）。 */
  phase: "counting" | "undoing" | "undone" | "done";
  outboxId: number;
  untilMs: number;
  recipientCount: number;
  mode?: SyncNotification["mode"];
  /** 仅撤销入口（删除）：没有通知，文案讲「同步到来源」而不是「通知收件人」。 */
  undoOnly?: boolean;
  error: string | null;
}

export function formatCountdown(ms: number): string {
  const total = Math.max(0, Math.ceil(ms / 1000));
  const minutes = Math.floor(total / 60);
  const seconds = total % 60;
  return `${String(minutes).padStart(2, "0")}:${String(seconds).padStart(2, "0")}`;
}

/**
 * 撤销条（设计 §15.2.6 / §17.1）：保存后窗口内可撤销（撤销不会向上游发起任何请求，因此不产生通知）；
 * 窗口过后撤销入口消失，提示「如需更正请再次编辑（将产生新的通知）」。
 */
export function SyncUndoBar({
  state,
  now,
  onUndo,
  onDismiss,
  label,
}: {
  state: SyncUndoState;
  now: number;
  onUndo: () => void;
  onDismiss: () => void;
  label: string;
}) {
  const { t } = useTranslation();
  const remaining = state.untilMs - now;
  const notifies = state.recipientCount > 0;
  let message: string;
  switch (state.phase) {
    case "counting":
    case "undoing":
      message = notifies
        ? t("workspace.sync.undo.counting_notify", {
            count: state.recipientCount,
          })
        : state.undoOnly
          ? t("workspace.sync.undo.counting_delete")
          : t("workspace.sync.undo.counting");
      break;
    case "undone":
      message = state.undoOnly
        ? t("workspace.sync.undo.undone_delete")
        : t("workspace.sync.undo.undone");
      break;
    default:
      message = notifies
        ? t("workspace.sync.undo.done_notify", { count: state.recipientCount })
        : state.undoOnly
          ? t("workspace.sync.undo.done_delete")
          : t("workspace.sync.undo.done");
  }
  return (
    <div
      role="region"
      aria-label={label}
      className="fixed bottom-4 left-1/2 z-[60] w-[min(92vw,40rem)] -translate-x-1/2"
      data-testid="sync-undo-bar"
      data-phase={state.phase}
    >
      <div className="flex flex-wrap items-center gap-x-3 gap-y-2 rounded-xl border border-[var(--um-border-strong)] bg-[var(--um-surface)] px-4 py-3 text-[13px] text-[var(--um-ink)] shadow-[var(--um-shadow-card)]">
        <p role="status" className="min-w-0 flex-1">
          {message}
          {state.phase === "done" && !state.undoOnly && (
            <span className="block text-xs text-[var(--um-ink-muted)]">
              {t("workspace.sync.undo.correct_hint")}
            </span>
          )}
          {state.error && (
            <span
              role="alert"
              className="block text-xs text-[var(--um-danger-text)]"
            >
              {state.error}
            </span>
          )}
        </p>
        {(state.phase === "counting" || state.phase === "undoing") && (
          <>
            <span
              role="timer"
              aria-label={t("workspace.sync.undo.remaining_aria")}
              className="tabular-nums text-[var(--um-ink-secondary)]"
              data-testid="sync-undo-countdown"
            >
              {formatCountdown(remaining)}
            </span>
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={state.phase === "undoing"}
              onClick={onUndo}
              data-testid="sync-undo-button"
            >
              <Undo2 className="mr-1.5 h-3.5 w-3.5" aria-hidden="true" />
              {t("workspace.sync.undo.action")}
            </Button>
          </>
        )}
        {(state.phase === "done" || state.phase === "undone") && (
          <Button
            type="button"
            size="sm"
            variant="ghost"
            onClick={onDismiss}
            aria-label={t("workspace.sync.undo.dismiss")}
          >
            <X className="h-3.5 w-3.5" aria-hidden="true" />
          </Button>
        )}
      </div>
    </div>
  );
}
