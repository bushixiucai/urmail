import { useBuiltinAccess } from "@/features/workspace/builtin-access";
import { useCallback, useContext, useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { UNSAFE_NavigationContext } from "react-router-dom";
import { useTranslation } from "react-i18next";
import {
  Calendar,
  CheckSquare,
  ChevronRight,
  FolderInput,
  MailOpen,
  Mail,
  Archive,
  Trash2,
  Reply,
  Forward,
  ExternalLink,
} from "lucide-react";
import type {
  BatchTarget,
  BulkAction,
} from "../hooks/use-mailbox-bulk-actions";
import { decodeFolderName, sameMailbox } from "../lib/folder-names";
import { Button } from "@/components/ui/button";

export interface ContextMenuFolder {
  name: string;
  name_enc: string;
  displayName?: string;
}

export interface RowContextMenuState {
  uid: number;
  validity?: number;
  sourceFolders?: string[];
  count?: number;
  opensConversation?: boolean;
  targetsSelection?: boolean;
  isDraft?: boolean;
  isTrash?: boolean;
  batch?: BatchTarget;
  /** Owning folder of the right-clicked row — part of the menu identity
   * so same-numeric-uid rows in other boxes are never confused. */
  folder_enc?: string;
  subject?: string;
  x: number;
  y: number;
  isUnread: boolean;
}

export interface RowContextMenuActionHandlers {
  onOpen: (uid: number, folderEnc?: string) => void;
  onReply: (uid: number, folderEnc?: string) => void;
  onForward: (uid: number, folderEnc?: string) => void;
  onArchive: (uids: number[], folderEnc?: string) => void;
  onDelete: (uids: number[], folderEnc?: string) => void;
  onToggleRead: (uid: number, folderEnc?: string) => void;
  onMoveTo: (
    uids: number[],
    folder: ContextMenuFolder,
    folderEnc?: string,
  ) => void;
  onCreateTask?: (uid: number, folderEnc?: string, subject?: string) => void;
  onCreateEvent?: (uid: number, folderEnc?: string, subject?: string) => void;
}

interface WebmailRowContextMenuProps {
  state: RowContextMenuState | null;
  folders: ContextMenuFolder[];
  handlers: RowContextMenuActionHandlers;
  onClose: () => void;
  onBatch?: (action: BulkAction, to?: ContextMenuFolder) => void;
}

const MENU_WIDTH = 220;
const ITEM_HEIGHT = 32;
const MOVE_SUB_WIDTH = 200;

function clampMenuPosition(x: number, y: number, subOpen: boolean) {
  const width = subOpen ? MENU_WIDTH + MOVE_SUB_WIDTH : MENU_WIDTH;
  const margin = 8;
  const maxX = window.innerWidth - width - margin;
  const maxY = window.innerHeight - 9 * ITEM_HEIGHT - margin;
  return {
    x: Math.max(margin, Math.min(x, Math.max(margin, maxX))),
    y: Math.max(margin, Math.min(y, Math.max(margin, maxY))),
  };
}

export function WebmailRowContextMenu({
  state,
  folders,
  handlers,
  onClose,
  onBatch,
}: WebmailRowContextMenuProps) {
  const builtinAccess = useBuiltinAccess();
  const { t } = useTranslation();
  const navContext = useContext(UNSAFE_NavigationContext);
  const [moveOpen, setMoveOpen] = useState(false);
  const rootRef = useRef<HTMLDivElement>(null);

  // Focus the first item when the menu opens; remember the opener for restore.
  useEffect(() => {
    if (!state) return;
    setMoveOpen(false);
    const opener = document.activeElement as HTMLElement | null;
    const first = rootRef.current?.querySelector<HTMLButtonElement>("button");
    first?.focus();
    return () => {
      // Return focus to the row that opened the menu.
      const row =
        opener?.closest<HTMLElement>("[data-testid^='mail-row-']") ??
        document.querySelector<HTMLElement>(
          `[data-testid='mail-row-${state.uid}']`,
        );
      row?.focus();
    };
  }, [state?.uid, state?.x, state?.y]); // eslint-disable-line react-hooks/exhaustive-deps

  const runAndClose = useCallback(
    (action: () => void) => {
      onClose();
      action();
    },
    [onClose],
  );

  useEffect(() => {
    if (!state) return;
    const onPointerDown = (event: MouseEvent) => {
      if (!rootRef.current?.contains(event.target as Node)) onClose();
    };
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        event.stopPropagation();
        onClose();
      }
    };
    window.addEventListener("mousedown", onPointerDown, true);
    window.addEventListener("keydown", onKeyDown, true);
    window.addEventListener("resize", onClose);
    window.addEventListener("blur", onClose);
    return () => {
      window.removeEventListener("mousedown", onPointerDown, true);
      window.removeEventListener("keydown", onKeyDown, true);
      window.removeEventListener("resize", onClose);
      window.removeEventListener("blur", onClose);
    };
  }, [state, onClose]);

  if (!state || typeof document === "undefined") return null;
  const pos = clampMenuPosition(state.x, state.y, moveOpen);
  const uids = [state.uid];
  const single = (state.count ?? 1) === 1;
  const destinations = folders.filter(
    (folder) =>
      !state.sourceFolders?.every((source) =>
        sameMailbox(source, folder.name_enc),
      ),
  );
  const moveLabel = t(
    state.isTrash ? "webmail_next.restore_to" : "webmail_next.move_to",
  );
  const run = (
    action: BulkAction,
    fallback: () => void,
    to?: ContextMenuFolder,
  ) => {
    if (state.batch) onBatch?.(action, to);
    else fallback();
  };

  const itemClass =
    "w-full justify-start flex items-center gap-2.5 px-3 h-8 rounded-none font-normal text-left text-xs text-[var(--um-ink)] hover:bg-[var(--um-surface-muted)] disabled:opacity-40 disabled:pointer-events-none";

  const item = (
    label: string,
    icon: React.ReactNode,
    action: () => void,
    testId?: string,
    extraClass = "",
  ) => (
    <Button
      type="button"
      variant="ghost"
      role="menuitem"
      data-testid={testId}
      className={`${itemClass} ${extraClass}`}
      onClick={() => runAndClose(action)}
    >
      {icon}
      <span className="truncate">{label}</span>
    </Button>
  );

  return createPortal(
    <div
      ref={rootRef}
      role="menu"
      onKeyDown={(event) => {
        if (event.key === "ArrowLeft" && moveOpen) {
          event.preventDefault();
          setMoveOpen(false);
          rootRef.current
            ?.querySelector<HTMLButtonElement>('[data-testid="ctx-move"]')
            ?.focus();
          return;
        }
        if (event.key !== "ArrowDown" && event.key !== "ArrowUp") return;
        event.preventDefault();
        const group = (event.target as HTMLElement).closest('[role="menu"]');
        const buttons = Array.from(
          group?.querySelectorAll<HTMLButtonElement>('[role="menuitem"]') ?? [],
        ).filter((el) => el.closest('[role="menu"]') === group);
        const index = buttons.indexOf(
          document.activeElement as HTMLButtonElement,
        );
        buttons[
          (index + (event.key === "ArrowDown" ? 1 : -1) + buttons.length) %
            buttons.length
        ]?.focus();
      }}
      aria-label={t("webmail_next.context_menu")}
      data-testid="webmail-row-context-menu"
      className="fixed z-50 rounded-lg border border-[var(--um-border)] bg-[var(--um-surface)] shadow-lg py-1 select-none"
      style={{ left: pos.x, top: pos.y, width: MENU_WIDTH }}
    >
      {!single && (
        <p className="px-3 py-1 text-xs text-[var(--um-ink-secondary)]">
          {t("webmail_next.selected_matching", { count: state.count })}
        </p>
      )}
      {(single || state.opensConversation) &&
        item(
          t(
            state.opensConversation
              ? "webmail_next.open_conversation"
              : state.isDraft
                ? "webmail_next.edit_draft"
                : "webmail_next.open_message",
          ),
          <ExternalLink className="w-3.5 h-3.5 text-[var(--um-ink-secondary)]" />,
          () => handlers.onOpen(state.uid, state.folder_enc),
          "ctx-open",
        )}
      {single && (
        <>
          {item(
            t("webmail_next.reply"),
            <Reply className="w-3.5 h-3.5 text-[var(--um-ink-secondary)]" />,
            () => handlers.onReply(state.uid, state.folder_enc),
            "ctx-reply",
          )}
          {item(
            t("webmail_next.forward"),
            <Forward className="w-3.5 h-3.5 text-[var(--um-ink-secondary)]" />,
            () => handlers.onForward(state.uid, state.folder_enc),
            "ctx-forward",
          )}
          {builtinAccess.tasks &&
            item(
              t("workspace.tasks.action.create_from_mail"),
              <CheckSquare className="w-3.5 h-3.5 text-[var(--um-ink-secondary)]" />,
              () => {
                if (handlers.onCreateTask) {
                  handlers.onCreateTask(
                    state.uid,
                    state.folder_enc,
                    state.subject,
                  );
                  return;
                }
                const params = new URLSearchParams();
                if (state.subject) params.set("from_subject", state.subject);
                if (state.folder_enc)
                  params.set("from_folder", state.folder_enc);
                params.set("from_uid", String(state.uid));
                const url = `/workspace/tasks?${params.toString()}`;
                if (navContext?.navigator) navContext.navigator.push(url);
                else window.location.assign(url);
              },
              "ctx-create-task",
            )}
          {item(
            t("webmail_next.create_event_from_mail"),
            <Calendar className="w-3.5 h-3.5 text-[var(--um-ink-secondary)]" />,
            () => {
              if (handlers.onCreateEvent) {
                handlers.onCreateEvent(
                  state.uid,
                  state.folder_enc,
                  state.subject,
                );
                return;
              }
              const params = new URLSearchParams({ new: "1" });
              if (state.subject) params.set("title", state.subject);
              const url = `/workspace/calendar?${params.toString()}`;
              if (navContext?.navigator) navContext.navigator.push(url);
              else window.location.assign(url);
            },
            "ctx-create-event",
          )}
          <div
            className="my-1 border-t border-[var(--um-border-subtle)]"
            role="separator"
          />
        </>
      )}
      {item(
        t("webmail_next.bulk_archive"),
        <Archive className="w-3.5 h-3.5 text-[var(--um-ink-secondary)]" />,
        () => run("archive", () => handlers.onArchive(uids, state.folder_enc)),
        "ctx-archive",
      )}
      {item(
        t(
          state.isTrash
            ? "webmail_next.permanent_delete_confirm"
            : "webmail_next.move_to_trash",
        ),
        <Trash2 className="w-3.5 h-3.5 text-[var(--um-danger-strong)]" />,
        () =>
          run(state.isTrash ? "expunge" : "trash", () =>
            handlers.onDelete(uids, state.folder_enc),
          ),
        "ctx-delete",
      )}
      {item(
        !single || state.isUnread
          ? t("webmail_next.mark_read")
          : t("webmail_next.mark_unread"),
        state.isUnread ? (
          <MailOpen className="w-3.5 h-3.5 text-[var(--um-ink-secondary)]" />
        ) : (
          <Mail className="w-3.5 h-3.5 text-[var(--um-ink-secondary)]" />
        ),
        () =>
          run(!single || state.isUnread ? "read" : "unread", () =>
            handlers.onToggleRead(state.uid, state.folder_enc),
          ),
        "ctx-toggle-read",
      )}
      {!single &&
        item(
          t("webmail_next.mark_unread"),
          <Mail className="w-3.5 h-3.5" />,
          () => onBatch?.("unread"),
          "ctx-unread",
        )}
      <div
        className="my-1 border-t border-[var(--um-border-subtle)]"
        role="separator"
      />
      <div className="relative">
        <Button
          type="button"
          variant="ghost"
          role="menuitem"
          aria-haspopup="menu"
          aria-expanded={moveOpen}
          data-testid="ctx-move"
          className={itemClass}
          onClick={() => setMoveOpen((open) => !open)}
          onKeyDown={(event) => {
            if (event.key === "ArrowRight") {
              event.preventDefault();
              setMoveOpen(true);
              requestAnimationFrame(() =>
                rootRef.current
                  ?.querySelector<HTMLButtonElement>(
                    '[data-testid="ctx-move-submenu"] button',
                  )
                  ?.focus(),
              );
            }
          }}
        >
          <FolderInput className="w-3.5 h-3.5 text-[var(--um-ink-secondary)]" />
          <span className="truncate flex-1">{moveLabel}</span>
          <ChevronRight className="w-3 h-3 text-[var(--um-ink-secondary)]" />
        </Button>
        {moveOpen && (
          <div
            role="menu"
            aria-label={moveLabel}
            data-testid="ctx-move-submenu"
            className="absolute rounded-lg border border-[var(--um-border)] bg-[var(--um-surface)] shadow-lg py-1"
            style={{
              left:
                window.innerWidth < MENU_WIDTH + MOVE_SUB_WIDTH + 16
                  ? 6
                  : MENU_WIDTH - 6,
              top: -4,
              width: MOVE_SUB_WIDTH,
              maxHeight: 9 * ITEM_HEIGHT,
              overflowY: "auto",
            }}
          >
            {destinations.length === 0 && (
              <div className="px-3 py-1.5 text-xs text-[var(--um-ink-secondary)]">
                {t("webmail_next.no_move_destinations")}
              </div>
            )}
            {destinations.map((folder) => (
              <Button
                key={folder.name_enc}
                type="button"
                variant="ghost"
                role="menuitem"
                data-testid={`ctx-move-${folder.name_enc}`}
                className={itemClass}
                onClick={() =>
                  runAndClose(() =>
                    run(
                      "move",
                      () => handlers.onMoveTo(uids, folder, state.folder_enc),
                      folder,
                    ),
                  )
                }
              >
                <span className="truncate">
                  {folder.displayName ?? decodeFolderName(folder.name)}
                </span>
              </Button>
            ))}
          </div>
        )}
      </div>
    </div>,
    document.body,
  );
}

/** Test seam: menu positioning reads the viewport through this helper. */
export { clampMenuPosition };
