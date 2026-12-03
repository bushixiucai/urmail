import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { ApiRequestError } from "@/lib/api/client";
import { ConfirmDialog } from "@/components/ui/notice-dialog";
import {
  applyMailboxSelection,
  prepareMailboxSelection,
  type MessageRef,
} from "@/features/webmail/mailbox-api";

export type SelectionScope = Parameters<typeof prepareMailboxSelection>[0];
export type MailSelection = Awaited<ReturnType<typeof prepareMailboxSelection>>;
export type BulkAction =
  Parameters<typeof applyMailboxSelection>[1] | "archive";
export interface BatchTarget {
  snapshot?: MailSelection;
  refs?: MessageRef[];
  conversationScope?: SelectionScope;
  folder?: string;
  label: string;
}

const actionLabels = {
  archive: "webmail_next.bulk_archive",
  move: "webmail_next.move_to",
  read: "webmail_next.bulk_read",
  unread: "webmail_next.bulk_unread",
  expunge: "webmail_next.permanent_delete_confirm",
  trash: "webmail_next.move_to_trash",
  star: "webmail_next.bulk_star",
  unstar: "webmail_next.remove_star",
} as const;

export function useMailboxBulkActions({
  onApplied,
  archive,
  probe,
  onSettled,
}: {
  onApplied: (
    action: BulkAction,
    refs: MessageRef[],
    destination?: string,
  ) => void;
  archive?: string;
  probe?: MessageRef;
  onSettled: () => void;
}) {
  const { t } = useTranslation();
  const [busy, setBusy] = useState(false);
  const running = useRef(false);
  const [status, setStatus] = useState("");
  const [undo, setUndo] = useState<{ to: string; refs: MessageRef[] }[] | null>(
    null,
  );
  const [retry, setRetry] = useState<(() => void) | null>(null);
  const [confirmation, setConfirmation] = useState<{
    title: string;
    description: string;
    destructive: boolean;
    resolve: (choice: boolean) => void;
  } | null>(null);
  const pending = useRef<((accepted: boolean) => void) | null>(null);
  useEffect(
    () => () => {
      pending.current?.(false);
    },
    [],
  );
  const settledRef = useRef(onSettled);
  settledRef.current = onSettled;
  const onAppliedRef = useRef(onApplied);
  onAppliedRef.current = onApplied;

  async function selectMatching(scope: SelectionScope) {
    if (running.current) return;
    running.current = true;
    setBusy(true);
    try {
      const selection = await prepareMailboxSelection(scope);
      if (!selection.count) setStatus(t("webmail_next.bulk_no_matches"));
      return selection;
    } catch {
      setStatus(t("webmail_next.bulk_prepare_error"));
    } finally {
      running.current = false;
      setBusy(false);
    }
  }

  async function execute(
    action: BulkAction,
    target: BatchTarget,
    to?: string,
    destinationLabel?: string,
    completed?: () => void,
    advance?: (next: MailSelection) => void,
  ) {
    if (running.current) return;
    running.current = true;
    setBusy(true);
    setRetry(null);
    setUndo(null);
    setStatus("");
    let appliedRequest = false;
    let currentSelection = target.snapshot;
    const retryWithSelection = (selection: MailSelection) => {
      const retryAction = action;
      setRetry(
        () => () =>
          void execute(
            retryAction,
            { ...target, snapshot: selection },
            to,
            destinationLabel,
            completed,
            advance,
          ),
      );
    };
    try {
      if (
        target.conversationScope &&
        (!target.conversationScope.conversation_revision ||
          !target.conversationScope.conversation_ids?.length)
      ) {
        setStatus(t("webmail_next.conversation_scope_changed"));
        settledRef.current();
        return;
      }
      const selection =
        target.snapshot ??
        (await prepareMailboxSelection(
          target.conversationScope
            ? { ...target.conversationScope, probe }
            : target.refs
              ? { refs: target.refs }
              : {
                  folder: target.folder,
                  empty_trash: action === "expunge" || undefined,
                  probe,
                  q: action === "read" ? "is:unseen" : undefined,
                },
        ));
      if (target.conversationScope && !selection.conversation_scope) {
        setStatus(t("webmail_next.conversation_scope_changed"));
        settledRef.current();
        return;
      }
      currentSelection = selection;
      if (!selection.count) {
        setStatus(t("webmail_next.bulk_no_matches"));
        return;
      }
      if (action === "trash" && selection.trash_count) {
        if (selection.trash_count !== selection.count) {
          setStatus(t("webmail_next.bulk_mixed_trash"));
          return;
        }
        action = "expunge";
      }
      if (action === "archive") {
        if (!archive) {
          setStatus(t("webmail_next.bulk_archive_unavailable"));
          return;
        }
        to = archive;
      }
      const actionName = destinationLabel
        ? t("webmail_next.bulk_move_destination", { folder: destinationLabel })
        : t(actionLabels[action]);
      if (
        target.snapshot ||
        target.conversationScope ||
        target.folder ||
        action === "expunge" ||
        (selection.count > 1 &&
          (action === "trash" || action === "move" || action === "archive"))
      ) {
        const choice = await new Promise<boolean>((resolve) => {
          pending.current = resolve;
          setConfirmation({
            title: actionName,
            destructive: action === "trash" || action === "expunge",
            description: t(
              action === "expunge"
                ? "webmail_next.bulk_confirm_expunge"
                : "webmail_next.bulk_confirm_scope",
              {
                scope: target.label,
                count: selection.count,
                action: actionName,
              },
            ),
            resolve,
          });
        });
        if (!choice) return;
      }
      let token = selection.token;
      let remaining = selection.count;
      let processed = 0;
      const receipts: { to: string; refs: MessageRef[] }[] = [];
      let reversible = ["move", "archive", "trash"].includes(action);
      do {
        setStatus(
          t("webmail_next.bulk_progress", {
            done: processed,
            total: selection.count,
          }),
        );
        appliedRequest = true;
        const result = await applyMailboxSelection(
          token,
          action === "archive" ? "move" : action,
          { to, folder: target.folder },
        );
        token = result.token;
        currentSelection = { ...selection, token, count: result.remaining };
        advance?.(currentSelection);
        processed += result.applied;
        if (reversible && result.results.length) {
          const from = result.results[0].folder_enc;
          const destination = result.destination_enc;
          const validity = result.destination_uid_validity;
          if (
            destination &&
            validity &&
            result.results.every(
              (item) =>
                item.folder_enc === from &&
                item.status === "success" &&
                item.destination_uid,
            )
          ) {
            receipts.push({
              to: from,
              refs: result.results.map((item) => ({
                folder_enc: destination,
                uid_validity: validity,
                uid: item.destination_uid!,
              })),
            });
          } else if (from !== to) reversible = false;
        }
        onAppliedRef.current(
          action,
          result.results.filter((entry) => entry.status === "success"),
          to,
        );
        if (
          result.uncertain ||
          result.failed ||
          (result.remaining && result.remaining >= remaining)
        ) {
          setStatus(
            t(
              result.uncertain
                ? "webmail_next.bulk_uncertain"
                : "webmail_next.bulk_partial",
              {
                done: processed,
                remaining: result.remaining,
                uncertain: result.uncertain,
              },
            ),
          );
          if (result.uncertain) completed?.();
          else if (result.failed && result.remaining)
            retryWithSelection(currentSelection);
          return;
        }
        remaining = result.remaining;
      } while (remaining > 0);
      if (
        target.folder &&
        probe &&
        selection.contains_probe &&
        action === "expunge"
      )
        onAppliedRef.current(action, [probe]);
      setStatus(t("webmail_next.bulk_complete", { count: processed }));
      if (reversible && receipts.length) setUndo(receipts);
      completed?.();
    } catch (error) {
      if (
        target.conversationScope &&
        !appliedRequest &&
        error instanceof ApiRequestError &&
        error.status === 409
      ) {
        setStatus(t("webmail_next.conversation_scope_changed"));
        settledRef.current();
        return;
      }
      const message = t(
        appliedRequest
          ? "webmail_next.bulk_request_error"
          : "webmail_next.bulk_prepare_error",
      );
      setStatus(
        appliedRequest &&
          error instanceof ApiRequestError &&
          error.code === "FOLDER_CONFLICT"
          ? t("webmail_next.bulk_scope_conflict")
          : error instanceof ApiRequestError
            ? t(`error.${error.code}`, { defaultValue: message })
            : message,
      );
      if (
        error instanceof ApiRequestError &&
        error.code === "MAILBOX_SELECTION_EXPIRED"
      ) {
        completed?.();
      } else if (
        currentSelection &&
        appliedRequest &&
        (!(error instanceof ApiRequestError) ||
          error.status >= 500 ||
          ["DRAFT_SEND_LOCKED", "FOLDER_CONFLICT", "DRAFT_CHANGED"].includes(
            error.code,
          ))
      ) {
        // The server replays a lost response to the same operation/token. A
        // new preview here could include new arrivals or repeat successful work.
        advance?.(currentSelection);
        retryWithSelection(currentSelection);
      }
    } finally {
      if (appliedRequest) settledRef.current();
      running.current = false;
      setBusy(false);
    }
  }

  async function undoMoves() {
    if (!undo || running.current) return;
    running.current = true;
    setBusy(true);
    setUndo(null);
    let done = 0;
    const total = undo.reduce((count, chunk) => count + chunk.refs.length, 0);
    try {
      for (const chunk of undo) {
        setStatus(t("webmail_next.bulk_progress", { done, total }));
        const prepared = await prepareMailboxSelection({ refs: chunk.refs });
        const result = await applyMailboxSelection(prepared.token, "move", {
          to: chunk.to,
        });
        done += result.applied;
        onAppliedRef.current(
          "move",
          result.results.filter((item) => item.status === "success"),
          chunk.to,
        );
        if (result.failed || result.uncertain || result.remaining) {
          setStatus(t("webmail_next.bulk_undo_partial", { done, total }));
          return;
        }
      }
      setStatus(t("webmail_next.bulk_move_undone"));
    } catch {
      setStatus(t("webmail_next.bulk_undo_partial", { done, total }));
    } finally {
      settledRef.current();
      running.current = false;
      setBusy(false);
    }
  }
  function close(accepted: boolean) {
    confirmation?.resolve(accepted);
    pending.current = null;
    setConfirmation(null);
  }
  const feedback = (
    <>
      {status && (
        <div
          role="status"
          className="flex items-center gap-2 px-3 py-1 text-xs bg-[var(--vellum-surface-muted)]"
        >
          <span>{status}</span>
          {undo && !busy && (
            <button
              type="button"
              className="underline"
              onClick={() => void undoMoves()}
            >
              {t("webmail_next.undo_move")}
            </button>
          )}
          {retry && !busy && (
            <button type="button" className="underline" onClick={retry}>
              {t("action.retry")}
            </button>
          )}
          {!busy && (
            <button
              type="button"
              className="ml-auto"
              onClick={() => {
                setStatus("");
                setRetry(null);
                setUndo(null);
              }}
            >
              {t("action.close")}
            </button>
          )}
        </div>
      )}
      {confirmation && (
        <ConfirmDialog
          open
          title={confirmation.title}
          description={confirmation.description}
          destructive={confirmation.destructive}
          confirmLabel={confirmation.title}
          onOpenChange={(open) => {
            if (!open) close(false);
          }}
          onConfirm={() => close(true)}
        />
      )}
    </>
  );
  return { busy, execute, selectMatching, feedback };
}
