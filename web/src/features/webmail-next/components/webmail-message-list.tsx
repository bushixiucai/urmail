import { useLayoutEffect, useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { useVirtualizer } from "@tanstack/react-virtual";
import {
  CheckSquare,
  Square,
  SlidersHorizontal,
  RefreshCw,
  Archive,
  Trash2,
  Mail,
  MailOpen,
  Star,
  FolderInput,
  Inbox,
  SearchX,
  CheckCircle2,
  AlarmClock,
  Tag,
  Paperclip,
  AlertTriangle,
  Loader2,
} from "lucide-react";
import { formatListDate } from "../lib/format-list-date";
import { formatH23Time } from "@/lib/format-h23";
import {
  decodeHtmlEntities,
  getAccountAccent,
  getCompactAccountLabel,
} from "../lib/mail-source-display";
import type { MailSourceAccount } from "../extensions/types";
import { WebmailMessageRow } from "./webmail-message-row";
import {
  WebmailRowContextMenu,
  type RowContextMenuState,
  type RowContextMenuActionHandlers,
  type ContextMenuFolder,
} from "./webmail-row-context-menu";
import { useMessageThreading } from "../hooks/use-message-threading";
import { useDelayedFlag } from "../hooks/use-delayed-flag";
import { Button } from "@/components/ui/button";
import { useDismissable } from "../hooks/use-dismissable";
import { MailListSkeleton, SkeletonRow } from "./webmail-skeleton";
import { WebmailEmptyState } from "./webmail-empty-state";
import type {
  BatchTarget,
  BulkAction,
  MailSelection,
} from "../hooks/use-mailbox-bulk-actions";
import { useRangeSelection } from "../hooks/use-range-selection";
import type {
  MessageSummary,
  MessageRef,
  MailboxSortKey,
  MailboxLabel,
} from "@/features/webmail/mailbox-api";
import type { DensityMode, WebmailItem } from "../types";
import { decodeFolderName, sameMailbox, mailboxKey } from "../lib/folder-names";
import { THREAD_WEAK_AGGREGATION_THRESHOLD } from "../lib/thread-members-api";

/** Cross-folder result rows from other boxes are excluded from selection
 * and folder-scoped quick actions so bulk ops can never touch a same-
 * numeric-uid copy in the browsing folder (QA/UIUX review). */
/** Cross-folder/search row WITHOUT its own folder identity has UNKNOWN
 * provenance: it must not group, be selected, be written to, or open a
 * context menu. Only a trusted single-box view may borrow the browsing
 * box; isCrossFolder rows NEVER infer it (UIUX unified rule). */
function isUnknownProvenance(
  item: { folderEnc?: string },
  isCrossFolder: boolean,
): boolean {
  return isCrossFolder && item.folderEnc == null;
}

function isForeignRow(
  item: { folderEnc?: string },
  activeFolderEnc?: string,
): boolean {
  return (
    activeFolderEnc != null &&
    item.folderEnc != null &&
    !sameMailbox(item.folderEnc, activeFolderEnc)
  );
}

/** Payload type for dragging UIDs from the list onto a folder. */
export const MAILBOX_DRAG_TYPE = "application/x-urmail-mailbox-uids";

export interface SelectionApi {
  toggle: (uid: number, shift: boolean, meta: boolean, folder?: string) => void;
  remove: (refs: MessageRef[]) => void;
  run: (action: BulkAction) => boolean;
  runRow: (
    uid: number,
    folder: string | undefined,
    action: BulkAction,
    toggleStar: boolean,
  ) => boolean;
  clear: () => void;
  selected: () => number[];
}

interface MoveFolder {
  name: string;
  name_enc: string;
  displayName?: string;
}

interface WebmailMessageListProps {
  folderName: string;
  /** Encoded browsing folder — disambiguates same-uid rows in cross-folder
   * result sets (selection is folder-scoped). */
  activeFolderEnc?: string;
  /** Folder currently being read (search results may differ) — drives the
   * active-row highlight. */
  readingFolderEnc?: string;
  /** Composite cursor identity (folder of the cursor entry). */
  cursorFolderEnc?: string | null;
  /** True for cross-folder (mixed) search results — rows without
   * folder_enc there have UNKNOWN provenance (defensive boundary). */
  isCrossFolder?: boolean;
  messages: MessageSummary[];
  activeUid: number | null;
  cursorUid?: number | null;
  /** folderEnc disambiguates same-uid rows in cross-folder result sets. */
  onSelectMessage: (
    uid: number,
    folderEnc?: string,
    unknownProvenance?: boolean,
  ) => void;
  density: DensityMode;
  sort: MailboxSortKey;
  order: "asc" | "desc";
  onOpenFilters?: () => void;
  onSortChange: (sort: MailboxSortKey, order: "asc" | "desc") => void;
  onRefresh?: () => void;
  isRefreshing?: boolean;
  onToggleStar?: (uid: number) => void;
  onDeleteMessage?: (uid: number) => void;
  onToggleRead?: (uid: number) => void;
  moveFolders?: MoveFolder[];
  uidValidity?: number;
  bulkBusy?: boolean;
  scopeLabel?: string;
  trashEnc?: string;
  draftsEnc?: string;
  onDragTarget?: (target: BatchTarget | null) => void;
  onSelectMatching?: () => Promise<MailSelection | undefined>;
  onBatch?: (
    action: BulkAction,
    target: BatchTarget,
    to?: string,
    destinationLabel?: string,
    completed?: () => void,
    advance?: (snapshot: MailSelection) => void,
  ) => Promise<void>;
  onBulkArchive?: (uids: number[]) => void;
  onBulkTrash?: (uids: number[]) => void;
  onBulkRead?: (uids: number[]) => void;
  onBulkUnread?: (uids: number[]) => void;
  onBulkStar?: (uids: number[]) => void;
  onBulkMove?: (uids: number[], folderName: string) => void;
  onBulkLabel?: (uids: number[], keyword: string) => void;
  onBulkSnooze?: (uids: number[], untilIso: string) => void;
  onSnoozeRow?: (uid: number, untilIso: string, folderEnc?: string) => void;
  onToggleRowLabel?: (
    uid: number,
    keyword: string,
    active: boolean,
    folderEnc?: string,
  ) => void;
  onBindSelection?: (api: SelectionApi | null) => void;
  /** Row context menu (P1-1): folders for the move submenu. */
  contextFolders?: ContextMenuFolder[];
  /** Row context menu (P1-1): reuse the P0 semantic handlers. */
  contextHandlers?: RowContextMenuActionHandlers;
  partialSearch?: boolean;
  totalCount?: number;
  totalMessages?: number;
  conversationRevision?: number;
  conversationMode?: "indexed" | "individual";
  query?: string;
  hasMore?: boolean;
  nextPageFailed?: boolean;
  catchupFailed?: boolean;
  folderUnavailable?: boolean;
  cursorReset?: boolean;
  isLoadingMore?: boolean;
  isInitialLoading?: boolean;
  /** Fetch failure for the current view: show an error, never "no messages". */
  loadError?: Error | null;
  onNearEnd?: () => void;
  onLoadedUids?: (uids: number[]) => void;
  /** Test and embedding override. Production measures the scroller. */
  viewportHeight?: number;
  /** B2-2 空态三场景：当前视图为搜索（无结果时展示 SearchX 空态）。 */
  isSearchView?: boolean;
  /** B2-2 空态动作：清除搜索条件。 */
  onClearSearch?: () => void;
  /** B2-2 空态动作：发起写信。 */
  onCompose?: () => void;
  /** B2-3：批量选择数量变化上报（移动端写信 FAB 让位批量条）。 */
  onSelectionCountChange?: (count: number) => void;
  labels?: MailboxLabel[];
}

export function WebmailMessageList({
  folderName,
  activeFolderEnc,
  readingFolderEnc,
  cursorFolderEnc,
  isCrossFolder = false,
  messages,
  activeUid,
  cursorUid = null,
  onSelectMessage,
  density,
  sort,
  order,
  onSortChange,
  onOpenFilters,
  onRefresh,
  isRefreshing = false,
  onToggleStar,
  onDeleteMessage,
  onToggleRead,
  moveFolders = [],
  uidValidity,
  bulkBusy = false,
  scopeLabel = folderName,
  trashEnc,
  draftsEnc,
  onDragTarget,
  onSelectMatching,
  onBatch,
  onBulkArchive,
  onBulkTrash,
  onBulkRead,
  onBulkUnread,
  onBulkStar,
  onBulkMove,
  onBulkLabel,
  onBulkSnooze,
  onSnoozeRow,
  onToggleRowLabel,
  onBindSelection,
  contextFolders = [],
  contextHandlers,
  totalCount,
  totalMessages,
  conversationRevision,
  conversationMode,
  query,
  hasMore,
  nextPageFailed,
  catchupFailed,
  folderUnavailable,
  cursorReset,
  partialSearch = false,
  isLoadingMore = false,
  isInitialLoading = false,
  loadError = null,
  onNearEnd,
  onLoadedUids,
  viewportHeight,
  isSearchView = false,
  onClearSearch,
  onCompose,
  onSelectionCountChange,
  labels = [],
}: WebmailMessageListProps) {
  const { t } = useTranslation();
  const { items, toggleThreadExpand } = useMessageThreading(
    messages,
    isCrossFolder ? undefined : activeFolderEnc,
    isCrossFolder,
    sort !== "date" || order !== "desc",
    isCrossFolder || conversationMode != null,
  );
  const keyOf = (
    folder: string | undefined,
    validity: number | undefined,
    uid: number,
  ) =>
    JSON.stringify([
      mailboxKey(folder ?? activeFolderEnc ?? ""),
      validity ?? (isCrossFolder ? undefined : uidValidity),
      uid,
    ]);
  const itemKey = (item: WebmailItem) =>
    item.conversationId ?? keyOf(item.folderEnc, item.uid_validity, item.uid);
  const messageKey = (m: MessageSummary) =>
    m.conversation_id ?? keyOf(m.folder_enc, m.uid_validity, m.uid);
  const usable = (m: MessageSummary) =>
    (conversationMode !== "indexed" ||
      (!!m.conversation_id && !!conversationRevision && !!uidValidity)) &&
    (!isCrossFolder || !!m.folder_enc) &&
    (onBatch
      ? !!(m.uid_validity || (!isCrossFolder && uidValidity))
      : !isForeignRow({ folderEnc: m.folder_enc }, activeFolderEnc));
  const candidates = messages.filter(usable);
  const keys = candidates.map(messageKey);
  const { selected, toggle, selectAll, clear, setSelected } =
    useRangeSelection(keys);
  const [snapshot, setSnapshot] = useState<MailSelection | undefined>();
  const clearSelection = () => {
    clear();
    setSnapshot(undefined);
  };
  const selectedRows = candidates.filter((m) => selected.has(messageKey(m)));
  const count =
    snapshot?.count ??
    selectedRows.reduce((sum, row) => sum + (row.conversation_count ?? 1), 0);
  const selectedList = selectedRows.map((m) => m.uid);
  const targetRefs = (rows: MessageSummary[]): MessageRef[] =>
    rows.map((m) => ({
      uid: m.uid,
      uid_validity: (m.uid_validity ?? uidValidity)!,
      folder_enc: (m.folder_enc ?? activeFolderEnc)!,
    }));
  const rowTarget = (
    rows: MessageSummary[],
    frozen?: MailSelection,
  ): BatchTarget => {
    if (frozen) return { snapshot: frozen, refs: undefined, label: scopeLabel };
    if (conversationMode === "indexed") {
      const revision = rows[0]?.conversation_revision ?? conversationRevision;
      // A later page can preserve list order across an index update while
      // carrying a different generation for actions on its own rows.
      const sameRevision = rows.every(
        (row) =>
          (row.conversation_revision ?? conversationRevision) === revision,
      );
      return {
        conversationScope: {
          folder: activeFolderEnc,
          uid_validity: uidValidity,
          conversation_revision: sameRevision ? revision : undefined,
          q: query || undefined,
          conversation_ids: rows.map((row) => row.conversation_id!),
        },
        label: scopeLabel,
      };
    }
    return { refs: targetRefs(rows), label: scopeLabel };
  };
  const runConversationAction = (item: WebmailItem, action: BulkAction) => {
    if (!item.conversationId || !onBatch) return false;
    const row = candidates.find(
      (m) => m.conversation_id === item.conversationId,
    );
    if (row && !bulkBusy) void onBatch(action, rowTarget([row]));
    return true;
  };
  const runSelection = (action: BulkAction, dest?: MoveFolder) => {
    if (!onBatch || !count) return false;
    if (!bulkBusy)
      void onBatch(
        action,
        rowTarget(selectedRows, snapshot),
        dest?.name_enc,
        dest?.displayName ?? dest?.name,
        clearSelection,
        snapshot || conversationMode === "indexed" ? setSnapshot : undefined,
      );
    return true;
  };
  const toggleSelect = (item: WebmailItem, shift: boolean) => {
    if (bulkBusy) return;
    if (snapshot) {
      clearSelection();
      return;
    }
    toggle(itemKey(item), shift);
  };
  const [moveOpen, setMoveOpen] = useState(false);
  const bulkMoveRef = useRef<HTMLDivElement>(null);
  const bulkMoveButtonRef = useRef<HTMLButtonElement>(null);
  useDismissable(
    moveOpen,
    bulkMoveRef,
    () => setMoveOpen(false),
    bulkMoveButtonRef,
  );
  const [bulkLabelOpen, setBulkLabelOpen] = useState(false);
  const bulkLabelRef = useRef<HTMLDivElement>(null);
  const bulkLabelButtonRef = useRef<HTMLButtonElement>(null);
  useDismissable(
    bulkLabelOpen,
    bulkLabelRef,
    () => setBulkLabelOpen(false),
    bulkLabelButtonRef,
  );
  const [bulkSnoozeOpen, setBulkSnoozeOpen] = useState(false);
  const bulkSnoozeRef = useRef<HTMLDivElement>(null);
  const bulkSnoozeButtonRef = useRef<HTMLButtonElement>(null);
  useDismissable(
    bulkSnoozeOpen,
    bulkSnoozeRef,
    () => setBulkSnoozeOpen(false),
    bulkSnoozeButtonRef,
  );
  const [quickRowMenu, setQuickRowMenu] = useState<{
    type: "snooze" | "label";
    uid: number;
    folderEnc?: string;
    flags: string[];
    x: number;
    y: number;
  } | null>(null);
  const quickRowMenuRef = useRef<HTMLDivElement>(null);
  useDismissable(quickRowMenu !== null, quickRowMenuRef, () =>
    setQuickRowMenu(null),
  );
  // C1 D-D: loaded member count per thread_id, for the pill's
  // "inline-expand vs open-stack" decision.
  const loadedThreadCounts = useMemo(() => {
    const counts = new Map<number, number>();
    for (const message of messages) {
      if (message.thread_id != null) {
        counts.set(message.thread_id, (counts.get(message.thread_id) ?? 0) + 1);
      }
    }
    return counts;
  }, [messages]);
  // P1-1: one row context menu instance for the whole list.
  const [menuState, setMenuState] = useState<RowContextMenuState | null>(null);
  const currentMenu =
    menuState &&
    items.some(
      (item) =>
        item.uid === menuState.uid &&
        mailboxKey(item.folderEnc ?? activeFolderEnc ?? "") ===
          mailboxKey(menuState.folder_enc ?? "") &&
        (item.uid_validity ?? uidValidity) === menuState.validity,
    )
      ? menuState
      : null;
  useEffect(() => {
    if (menuState && !currentMenu) setMenuState(null);
  }, [menuState, currentMenu]);
  const itemsRef = useRef(items);
  itemsRef.current = items;

  const openContextMenu = (
    uid: number,
    x: number,
    y: number,
    folderEnc?: string,
  ) => {
    // Composite identity: with same-uid rows from two boxes present, the
    // right-clicked ROW decides the target copy (QA/UIUX).
    const candidates = itemsRef.current.filter((item) => item.uid === uid);
    const target = folderEnc
      ? candidates.find((item) =>
          sameMailbox(item.folderEnc ?? activeFolderEnc, folderEnc),
        )
      : // No captured folder: a SINGLE folder-less row is accepted only in
        // a trusted single-box view. In cross-folder/search context its
        // provenance is unknown — never infer the browsing box, refuse.
        candidates.length === 1 &&
          candidates[0].folderEnc == null &&
          !isCrossFolder
        ? candidates[0]
        : undefined;
    if (!target) {
      return;
    }
    if (bulkBusy) return;
    const source = target.folderEnc ?? activeFolderEnc;
    const member = messages.find(
      (m) => usable(m) && messageKey(m) === itemKey(target),
    );
    const inSelection = selected.has(itemKey(target)) && count > 0;
    const multi = inSelection && (count > 1 || !!snapshot);
    const captured =
      onBatch &&
      (multi ||
        ((!!target.conversationId ||
          !sameMailbox(source, activeFolderEnc) ||
          candidates.length > 1) &&
          member))
        ? rowTarget(
            multi ? selectedRows : member ? [member] : [],
            multi ? snapshot : undefined,
          )
        : undefined;
    setMenuState({
      batch: captured,
      targetsSelection: multi,
      opensConversation:
        !!target.conversationId &&
        (target.threadCount ?? 0) > 1 &&
        (!multi || (!snapshot && selectedRows.length === 1)),
      count: multi ? count : target.conversationId ? target.threadCount : 1,
      isDraft: source != null && sameMailbox(source, draftsEnc),
      isTrash: multi
        ? snapshot
          ? snapshot.trash_count === snapshot.count
          : selectedRows.every((m) =>
              sameMailbox(m.folder_enc ?? activeFolderEnc, trashEnc),
            )
        : source != null && sameMailbox(source, trashEnc),
      validity: target.uid_validity ?? uidValidity,
      sourceFolders: multi
        ? snapshot
          ? undefined
          : [
              ...new Set(
                selectedRows.map(
                  (row) => row.folder_enc ?? activeFolderEnc ?? "",
                ),
              ),
            ]
        : source
          ? [source]
          : undefined,

      uid,
      // Bind the menu to the row's known folder at OPEN time. A legacy
      // row may borrow the browsing box ONLY in a trusted single-box view;
      // in search/mixed context its box is unknowable (menu refused above
      // unless the row itself carried folder_enc).
      folder_enc: target.folderEnc ?? activeFolderEnc,
      x,
      y,
      isUnread: target.isUnread,
    });
  };

  const openMenuRef = useRef(openContextMenu);
  openMenuRef.current = openContextMenu;
  // P1-1 keyboard parity: Shift+F10 or the Menu key opens the menu on the
  // focused (or cursor) row, anchored near that row.
  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (
        event.key !== "ContextMenu" &&
        !(event.shiftKey && event.key === "F10")
      )
        return;
      if (
        event.defaultPrevented ||
        document.querySelector('[role="dialog"], [role="menu"]')
      )
        return;
      const row = document.activeElement?.closest<HTMLElement>(
        "[data-testid^='mail-row-']",
      );
      if (!row && document.activeElement !== document.body) return;
      const uid = row
        ? Number(row.dataset.testid?.replace("mail-row-", ""))
        : (cursorUid ?? itemsRef.current[0]?.uid);
      if (uid == null || !contextHandlers) return;
      const folder = row?.dataset.folderEnc || cursorFolderEnc;
      const matches = itemsRef.current.filter(
        (it) =>
          it.uid === uid &&
          (!folder || sameMailbox(it.folderEnc ?? activeFolderEnc, folder)),
      );
      if (
        matches.length !== 1 ||
        (!onBatch && isForeignRow(matches[0], activeFolderEnc)) ||
        isUnknownProvenance(matches[0], isCrossFolder)
      )
        return;
      event.preventDefault();
      const rect = row?.getBoundingClientRect();
      openMenuRef.current(
        uid,
        rect?.left ?? 80,
        (rect?.bottom ?? 80) + 4,
        matches[0].folderEnc ?? activeFolderEnc,
      );
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [
    cursorUid,
    contextHandlers,
    activeFolderEnc,
    isCrossFolder,
    cursorFolderEnc,
    onBatch,
  ]);

  // Keep the denominator identical to the selectable set so a mixed
  // cross-folder list can still be fully deselected (QA sequence ④).
  const isAllSelected =
    !!snapshot || (keys.length > 0 && selectedRows.length === keys.length);
  const parentRef = useRef<HTMLDivElement>(null);
  const rowHeight =
    density === "comfortable" ? 52 : density === "list_only" ? 32 : 40;
  // B2-2 防闪：in-flight >300ms 才渲染骨架（<300ms 直接空→内容）。
  const showInitialSkeleton = useDelayedFlag(isInitialLoading, 300);
  // B2-2 场景三「全部已处理」：列表非空、全部已读、非搜索视图时在列表末尾提示。
  const allCaughtUp =
    !isSearchView &&
    items.length > 0 &&
    (totalCount == null || messages.length >= totalCount) &&
    messages.every((m) =>
      m.conversation_unread == null
        ? m.flags?.includes("\\Seen")
        : m.conversation_unread === 0,
    );
  const virtualizer = useVirtualizer({
    count: items.length,
    getScrollElement: () => parentRef.current,
    estimateSize: () => rowHeight,
    overscan: 8,
    initialRect: { width: 380, height: viewportHeight ?? 640 },
    ...(viewportHeight
      ? {
          observeElementRect: (
            _instance: unknown,
            cb: (rect: { width: number; height: number }) => void,
          ) => {
            cb({ width: 380, height: viewportHeight });
            return () => {};
          },
        }
      : {}),
  });
  // Never let a refreshed projection widen an existing selection. Preserve the
  // first visible conversation and its scroll offset when it still exists.
  const previousView = useRef({ revision: conversationRevision, items });
  useLayoutEffect(() => {
    const previous = previousView.current;
    previousView.current = { revision: conversationRevision, items };
    if (previous.revision === conversationRevision) return;
    setSelected(new Set());
    setSnapshot(undefined);
    setMenuState(null);
    const scroller = parentRef.current;
    if (!scroller) return;
    const id =
      previous.items[Math.floor(scroller.scrollTop / rowHeight)]
        ?.conversationId;
    const index = id
      ? items.findIndex((item) => item.conversationId === id)
      : -1;
    scroller.scrollTop =
      index < 0 ? 0 : index * rowHeight + (scroller.scrollTop % rowHeight);
  }, [conversationRevision, items, rowHeight, setSelected]);
  const virtualItems = virtualizer.getVirtualItems();
  const virtualizerRef = useRef(virtualizer);
  virtualizerRef.current = virtualizer;

  useEffect(() => {
    onLoadedUids?.(items.map((item) => item.uid));
  }, [items, onLoadedUids]);

  useEffect(() => {
    if (cursorUid == null) return;
    const index = items.findIndex(
      (item) =>
        item.uid === cursorUid &&
        (!cursorFolderEnc ||
          sameMailbox(item.folderEnc ?? activeFolderEnc, cursorFolderEnc)),
    );
    if (index >= 0) {
      virtualizerRef.current.scrollToIndex(index, { align: "auto" });
    }
  }, [cursorUid, cursorFolderEnc, activeFolderEnc, items]);

  useEffect(() => {
    const element = parentRef.current;
    if (!element || !onNearEnd) return;
    const onScroll = () => {
      if (element.clientHeight <= 0) return;
      const remaining =
        element.scrollHeight - element.scrollTop - element.clientHeight;
      if (!nextPageFailed && remaining <= 240) onNearEnd();
    };
    element.addEventListener("scroll", onScroll, { passive: true });
    return () => element.removeEventListener("scroll", onScroll);
  }, [onNearEnd, items.length, nextPageFailed]);

  // Session-expiry return-to-position (REVIEW-FE-008): persist the browsing
  // folder's scroll offset so returning after re-login lands where the user
  // was. Throttled writes; keyed per folder; search views are excluded.
  const scrollScope =
    sort === "date" && order === "desc"
      ? activeFolderEnc
      : `${activeFolderEnc}:${sort}:${order}`;
  const savedScrollFolderRef = useRef<string | null>(null);
  useEffect(() => {
    const element = parentRef.current;
    if (!element || !activeFolderEnc || isSearchView) return;
    let timer = 0;
    const onScroll = () => {
      if (timer) return;
      timer = window.setTimeout(() => {
        timer = 0;
        try {
          window.sessionStorage.setItem(
            `urmail.webmail.list-scroll:${scrollScope}`,
            String(Math.round(element.scrollTop)),
          );
        } catch {
          // Storage is optional.
        }
      }, 300);
    };
    element.addEventListener("scroll", onScroll, { passive: true });
    return () => {
      element.removeEventListener("scroll", onScroll);
      if (timer) window.clearTimeout(timer);
    };
  }, [activeFolderEnc, scrollScope, isSearchView]);

  useEffect(() => {
    if (!activeFolderEnc || isSearchView) return;
    if (savedScrollFolderRef.current === scrollScope) return;
    const element = parentRef.current;
    if (!element || isInitialLoading || items.length === 0) return;
    savedScrollFolderRef.current = scrollScope ?? null;
    try {
      const raw = window.sessionStorage.getItem(
        `urmail.webmail.list-scroll:${scrollScope}`,
      );
      const top = raw == null ? NaN : Number(raw);
      if (Number.isFinite(top) && top > 0) element.scrollTop = top;
    } catch {
      // Storage is optional.
    }
  }, [
    activeFolderEnc,
    scrollScope,
    isSearchView,
    isInitialLoading,
    items.length,
  ]);

  const loadedLabel =
    conversationMode === "indexed"
      ? t("webmail_next.conversation_range", {
          loaded: messages.length,
          rows: totalCount,
          count: totalMessages,
        })
      : partialSearch
        ? t("webmail_next.results_shown", { count: messages.length })
        : messages.length > 0
          ? t("webmail_next.loaded_range", {
              from: 1,
              to: messages.length,
              total: totalCount ?? messages.length,
            })
          : "";
  // Use the actual list width to choose the compact count.
  const loadedLabelShort =
    conversationMode === "indexed"
      ? loadedLabel
      : partialSearch
        ? loadedLabel
        : messages.length > 0
          ? t("webmail_next.loaded_range_short", {
              from: 1,
              to: messages.length,
              total: totalCount ?? messages.length,
            })
          : "";

  useEffect(() => {
    onBindSelection?.({
      toggle: (uid, shift, _meta, folder) => {
        const matches = items.filter(
          (item) =>
            item.uid === uid &&
            (!folder || sameMailbox(item.folderEnc ?? activeFolderEnc, folder)),
        );
        if (matches.length === 1) toggleSelect(matches[0], shift);
      },
      clear: clearSelection,
      selected: () =>
        selectedRows.every((m) =>
          sameMailbox(m.folder_enc ?? activeFolderEnc, activeFolderEnc),
        )
          ? selectedList
          : [],
      run: runSelection,
      runRow: (uid, folder, action, toggleStar) => {
        if (conversationMode !== "indexed") return false;
        const row = items.find(
          (item) =>
            item.uid === uid &&
            sameMailbox(
              item.folderEnc ?? activeFolderEnc,
              folder ?? activeFolderEnc,
            ),
        );
        if (row)
          runConversationAction(
            row,
            toggleStar && row.isStarred ? "unstar" : action,
          );
        return true;
      },
      remove: (refs) => {
        setSelected((prev) => {
          const next = new Set(prev);
          for (const ref of refs)
            next.delete(keyOf(ref.folder_enc, ref.uid_validity, ref.uid));
          return next;
        });
      },
    });
    return () => onBindSelection?.(null);
  });
  useEffect(() => {
    onSelectionCountChange?.(count);
  }, [onSelectionCountChange, count]);

  const handleToggleSelectAll = () => {
    if (bulkBusy) return;
    if (isAllSelected) clearSelection();
    else selectAll();
  };

  const sortFields = ["date", "arrival", "subject", "from", "size"] as const;
  const shownSort = sort || "date";
  const shownOrder = order;
  const sortLabel = (
    field: (typeof sortFields)[number],
    direction: "asc" | "desc",
  ) => {
    const orderKind =
      field === "date" || field === "arrival"
        ? "time"
        : field === "size"
          ? "size"
          : "text";
    return `${t(`webmail_next.sort_field_${field}`)} · ${t(`webmail_next.sort_${orderKind}_${direction}`)}`;
  };

  const runBulk = (kind: BulkAction, action?: (uids: number[]) => void) => {
    if (runSelection(kind)) {
      setMoveOpen(false);
      return;
    }
    if (!action || selectedList.length === 0) return;
    action(selectedList);
    clearSelection();
    setMoveOpen(false);
  };

  const rowActionsRef = useRef({
    onSelectMessage,
    toggleSelect,
    onToggleStar,
    toggleThreadExpand,
    onDeleteMessage,
    onToggleRead,
    openContextMenu,
    runConversationAction,
  });
  rowActionsRef.current = {
    onSelectMessage,
    toggleSelect,
    onToggleStar,
    toggleThreadExpand,
    onDeleteMessage,
    onToggleRead,
    openContextMenu,
    runConversationAction,
  };

  const rowKey = (item: WebmailItem) => itemKey(item);
  // Highlight follows the full identity: the row's own folder (or the
  // browsing folder when it carries none) must equal the folder being
  // read (readingFolderEnc falls back to the browsing folder).
  const highlightEnc = readingFolderEnc ?? activeFolderEnc;
  const isRowActive = (item: WebmailItem) => {
    if (activeUid !== item.uid) return false;
    if (highlightEnc == null) return true;
    const rowEnc = item.folderEnc ?? activeFolderEnc;
    return rowEnc == null || sameMailbox(rowEnc, highlightEnc);
  };
  const renderMessageRow = (item: WebmailItem) => (
    <WebmailMessageRow
      item={item}
      showArrival={shownSort === "arrival"}
      labels={labels}
      isSelected={selected.has(itemKey(item))}
      isActive={isRowActive(item)}
      isCursor={
        cursorUid === item.uid &&
        (cursorFolderEnc == null ||
          sameMailbox(item.folderEnc ?? activeFolderEnc, cursorFolderEnc))
      }
      density={density}
      onSelect={() => {
        if (isUnknownProvenance(item, isCrossFolder)) {
          rowActionsRef.current.onSelectMessage(item.uid, item.folderEnc, true);
        } else {
          rowActionsRef.current.onSelectMessage(item.uid, item.folderEnc);
        }
      }}
      onToggleCheck={(event) => {
        if (
          (!onBatch && isForeignRow(item, activeFolderEnc)) ||
          isUnknownProvenance(item, isCrossFolder)
        )
          return;
        rowActionsRef.current.toggleSelect(item, event.shiftKey);
      }}
      onToggleStar={(event) => {
        event.stopPropagation();
        if (
          rowActionsRef.current.runConversationAction(
            item,
            item.isStarred ? "unstar" : "star",
          )
        )
          return;
        if (
          isForeignRow(item, activeFolderEnc) ||
          isUnknownProvenance(item, isCrossFolder)
        )
          return; // folder-scoped op
        rowActionsRef.current.onToggleStar?.(item.uid);
      }}
      onToggleThread={(event) => {
        event.stopPropagation();
        if (item.conversationId) {
          rowActionsRef.current.onSelectMessage(item.uid, item.folderEnc);
          return;
        }
        if (!item.threadId) return;
        // Q3 (interview 2026-11-26): this D-D conditional — fully loaded
        // → inline expansion, missing members → reading stack — is the
        // CONFIRMED terminal state; do not re-apply V0620 §7's original
        // "remove inline entirely" draft.
        // D-D (C1): inline expansion only when every member of the thread
        // is already loaded in the list; otherwise the pill opens the
        // reading stack, which progressively loads the missing members.
        const loaded = loadedThreadCounts.get(item.threadId) ?? 0;
        // Q4 giant-thread exemption (interview 2026-11-26): threads above
        // the server weak threshold (weak_aggregation, >20 members) never
        // inline-expand — children stay collapsed by default and the pill
        // remains the reading-stack entry.
        if (
          item.weakAggregation ||
          (item.threadCount ?? 0) > THREAD_WEAK_AGGREGATION_THRESHOLD
        ) {
          rowActionsRef.current.onSelectMessage(item.uid, item.folderEnc);
          return;
        }
        if ((item.threadCount ?? 0) > loaded) {
          rowActionsRef.current.onSelectMessage(item.uid, item.folderEnc);
          return;
        }
        rowActionsRef.current.toggleThreadExpand(
          item.threadGroupKey ?? String(item.threadId),
        );
      }}
      onDelete={(event) => {
        event.stopPropagation();
        if (rowActionsRef.current.runConversationAction(item, "trash")) return;
        if (
          isForeignRow(item, activeFolderEnc) ||
          isUnknownProvenance(item, isCrossFolder)
        )
          return; // folder-scoped op
        rowActionsRef.current.onDeleteMessage?.(item.uid);
      }}
      onToggleRead={(event) => {
        event.stopPropagation();
        if (
          rowActionsRef.current.runConversationAction(
            item,
            item.isUnread ? "read" : "unread",
          )
        )
          return;
        if (
          isForeignRow(item, activeFolderEnc) ||
          isUnknownProvenance(item, isCrossFolder)
        )
          return; // folder-scoped op
        rowActionsRef.current.onToggleRead?.(item.uid);
      }}
      onSnooze={
        onSnoozeRow &&
        !isForeignRow(item, activeFolderEnc) &&
        !isUnknownProvenance(item, isCrossFolder)
          ? (e) => {
              e.stopPropagation();
              const rect = e.currentTarget.getBoundingClientRect();
              setQuickRowMenu({
                type: "snooze",
                uid: item.uid,
                folderEnc: item.folderEnc,
                flags: item.flags ?? [],
                x: Math.min(rect.left, window.innerWidth - 200),
                y: rect.bottom + 4,
              });
            }
          : undefined
      }
      onLabel={
        onToggleRowLabel &&
        labels.length > 0 &&
        !isForeignRow(item, activeFolderEnc) &&
        !isUnknownProvenance(item, isCrossFolder)
          ? (e) => {
              e.stopPropagation();
              const rect = e.currentTarget.getBoundingClientRect();
              setQuickRowMenu({
                type: "label",
                uid: item.uid,
                folderEnc: item.folderEnc,
                flags: item.flags ?? [],
                x: Math.min(rect.left, window.innerWidth - 200),
                y: rect.bottom + 4,
              });
            }
          : undefined
      }
      onContextMenu={
        isUnknownProvenance(item, isCrossFolder)
          ? undefined
          : (x, y) => {
              if (
                (!onBatch && isForeignRow(item, activeFolderEnc)) ||
                isUnknownProvenance(item, isCrossFolder)
              )
                return; // menu actions are folder-scoped
              rowActionsRef.current.openContextMenu(
                item.uid,
                x,
                y,
                item.folderEnc,
              );
            }
      }
      onEndDrag={onDragTarget ? () => onDragTarget(null) : undefined}
      onDragStartUids={(fallbackUids) => {
        if (onDragTarget) {
          const row = candidates.find((m) => messageKey(m) === itemKey(item));
          if (!row || bulkBusy) return [];
          const partOfSelection = selected.has(itemKey(item));
          const rows = partOfSelection ? selectedRows : [row];
          onDragTarget(rowTarget(rows, partOfSelection ? snapshot : undefined));
          return rows.map((m) => m.uid);
        }
        // Folder-scoped move may only start from a row whose box is known
        // (foreign/unknown provenance must never start a write chain).
        if (
          isForeignRow(item, activeFolderEnc) ||
          isUnknownProvenance(item, isCrossFolder)
        ) {
          return [];
        }
        // Dragging a member of the selection carries the whole selection;
        // otherwise it carries just this row.
        if (
          snapshot ||
          selectedRows.some(
            (m) =>
              !sameMailbox(m.folder_enc ?? activeFolderEnc, activeFolderEnc),
          )
        )
          return [];
        const uids = selected.has(itemKey(item)) ? selectedList : fallbackUids;
        return uids;
      }}
    />
  );

  return (
    <div
      data-testid="webmail-message-list"
      className="h-full flex flex-col bg-[var(--vellum-surface)] overflow-hidden select-none"
    >
      {catchupFailed && !nextPageFailed && items.length > 0 && (
        <div
          role="alert"
          className="flex items-center justify-between gap-2 px-3 py-1 text-xs"
        >
          {t("webmail_next.list_catchup_failed")}
          <Button
            type="button"
            variant="link"
            size="sm"
            disabled={isRefreshing}
            onClick={onRefresh}
            className="h-auto p-0 text-xs underline"
          >
            {t("action.retry")}
          </Button>
        </div>
      )}
      {cursorReset && (
        <p
          role="status"
          className="px-3 py-1 text-xs text-[var(--vellum-ink-secondary)]"
        >
          {t("webmail_next.list_reset")}
        </p>
      )}
      {isAllSelected &&
        !snapshot &&
        onSelectMatching &&
        (isCrossFolder || (totalCount ?? 0) > selectedRows.length) && (
          <Button
            type="button"
            variant="ghost"
            size="sm"
            data-testid="select-matching"
            disabled={bulkBusy}
            className="h-auto justify-start rounded-none px-3 py-2 text-left text-xs font-normal underline bg-[var(--vellum-surface-muted)]"
            onClick={async () => {
              const frozen = await onSelectMatching();
              if (frozen?.count) setSnapshot(frozen);
            }}
          >
            {t(
              isCrossFolder
                ? "webmail_next.select_matching"
                : "webmail_next.select_matching_count",
              { count: totalMessages ?? totalCount },
            )}
          </Button>
        )}
      {count > 0 ? (
        <div
          role="toolbar"
          aria-label={t("page.webmail.bulk_actions")}
          aria-busy={bulkBusy}
          inert={bulkBusy || undefined}
          data-testid="webmail-bulk-bar"
          className="h-10 px-3 border-b border-[var(--vellum-border)] bg-[var(--vellum-ink)] text-[var(--vellum-cta-foreground)] flex items-center justify-between text-xs shrink-0 max-md:fixed max-md:inset-x-0 max-md:bottom-0 max-md:z-20 max-md:border-b-0 max-md:border-t"
        >
          <div className="flex items-center gap-2">
            <Button
              data-testid="select-all-button"
              type="button"
              variant="ghost"
              size="icon"
              onClick={handleToggleSelectAll}
              className="h-7 w-7 p-1.5 rounded text-[var(--vellum-cta-foreground)] hover:bg-[var(--vellum-cta-foreground)]/10 hover:text-[var(--vellum-cta-foreground)]"
              aria-label={
                isAllSelected
                  ? t("webmail_next.deselect_all")
                  : t("webmail_next.select_loaded")
              }
            >
              {isAllSelected ? (
                <CheckSquare className="w-3.5 h-3.5" />
              ) : (
                <Square className="w-3.5 h-3.5" />
              )}
            </Button>
            <span data-testid="bulk-selected-label">
              {conversationMode === "indexed" && !snapshot
                ? t("webmail_next.conversation_selection", {
                    rows: selectedRows.length,
                    count,
                  })
                : t(
                    snapshot
                      ? "webmail_next.selected_matching"
                      : "webmail_next.selected_loaded",
                    { count },
                  )}
            </span>
          </div>
          <span data-testid="loaded-range" className="sr-only">
            {loadedLabel}
          </span>
          <div className="flex items-center gap-1">
            <Button
              type="button"
              variant="ghost"
              size="icon"
              data-testid="bulk-archive"
              className="h-7 w-7 p-1.5 rounded text-[var(--vellum-cta-foreground)] hover:bg-[var(--vellum-cta-foreground)]/10 hover:text-[var(--vellum-cta-foreground)]"
              aria-label={t("webmail_next.bulk_archive")}
              onClick={() => runBulk("archive", onBulkArchive)}
            >
              <Archive className="w-3.5 h-3.5" />
            </Button>
            <Button
              type="button"
              variant="ghost"
              size="icon"
              data-testid="bulk-trash"
              className="h-7 w-7 p-1.5 rounded text-[var(--vellum-cta-foreground)] hover:bg-[var(--vellum-cta-foreground)]/10 hover:text-[var(--vellum-cta-foreground)]"
              aria-label={t("webmail_next.bulk_trash")}
              onClick={() => runBulk("trash", onBulkTrash)}
            >
              <Trash2 className="w-3.5 h-3.5" />
            </Button>
            <Button
              type="button"
              variant="ghost"
              size="icon"
              data-testid="bulk-read"
              className="h-7 w-7 p-1.5 rounded text-[var(--vellum-cta-foreground)] hover:bg-[var(--vellum-cta-foreground)]/10 hover:text-[var(--vellum-cta-foreground)]"
              aria-label={t("webmail_next.bulk_read")}
              onClick={() => runBulk("read", onBulkRead)}
            >
              <MailOpen className="w-3.5 h-3.5" />
            </Button>
            <Button
              type="button"
              variant="ghost"
              size="icon"
              data-testid="bulk-unread"
              className="h-7 w-7 p-1.5 rounded text-[var(--vellum-cta-foreground)] hover:bg-[var(--vellum-cta-foreground)]/10 hover:text-[var(--vellum-cta-foreground)]"
              aria-label={t("webmail_next.bulk_unread")}
              onClick={() => runBulk("unread", onBulkUnread)}
            >
              <Mail className="w-3.5 h-3.5" />
            </Button>
            <Button
              type="button"
              variant="ghost"
              size="icon"
              data-testid="bulk-star"
              className="h-7 w-7 p-1.5 rounded text-[var(--vellum-cta-foreground)] hover:bg-[var(--vellum-cta-foreground)]/10 hover:text-[var(--vellum-cta-foreground)]"
              aria-label={t("webmail_next.bulk_star")}
              onClick={() => runBulk("star", onBulkStar)}
            >
              <Star className="w-3.5 h-3.5" />
            </Button>
            <div className="relative" ref={bulkMoveRef}>
              <button
                ref={bulkMoveButtonRef}
                type="button"
                data-testid="bulk-move"
                className="p-1.5 rounded hover:bg-[var(--vellum-cta-foreground)]/10"
                aria-label={t("webmail_next.bulk_move")}
                onClick={() => setMoveOpen((open) => !open)}
              >
                <FolderInput className="w-3.5 h-3.5" />
              </button>
              {moveOpen && (
                <div
                  data-testid="bulk-move-menu"
                  className="absolute right-0 top-7 z-20 min-w-36 bg-[var(--vellum-surface)] text-[var(--vellum-ink)] border border-[var(--vellum-border)] rounded shadow-lg py-1"
                >
                  {moveFolders
                    .filter(
                      (folder) =>
                        snapshot ||
                        !selectedRows.every((row) =>
                          sameMailbox(
                            row.folder_enc ?? activeFolderEnc,
                            folder.name_enc,
                          ),
                        ),
                    )
                    .map((folder) => (
                      <Button
                        key={folder.name_enc}
                        type="button"
                        variant="ghost"
                        className="w-full h-auto rounded-none justify-start font-normal text-left px-3 py-1.5 text-xs hover:bg-[var(--vellum-surface-muted)]"
                        onClick={() => {
                          if (!runSelection("move", folder)) {
                            onBulkMove?.(selectedList, folder.name);
                            clearSelection();
                          }
                          setMoveOpen(false);
                        }}
                      >
                        {folder.displayName ?? decodeFolderName(folder.name)}
                      </Button>
                    ))}
                </div>
              )}
            </div>
            {onBulkLabel && labels.length > 0 && (
              <div className="relative" ref={bulkLabelRef}>
                <button
                  ref={bulkLabelButtonRef}
                  type="button"
                  data-testid="bulk-label"
                  className="p-1.5 rounded hover:bg-[var(--vellum-cta-foreground)]/10"
                  aria-label={t("webmail_next.labels_title", "Labels")}
                  title={t("webmail_next.labels_title", "Labels")}
                  onClick={() => setBulkLabelOpen((open) => !open)}
                >
                  <Tag className="w-3.5 h-3.5" />
                </button>
                {bulkLabelOpen && (
                  <div
                    data-testid="bulk-label-menu"
                    className="absolute right-0 top-7 z-20 min-w-40 bg-[var(--vellum-surface)] text-[var(--vellum-ink)] border border-[var(--vellum-border)] rounded shadow-lg py-1"
                  >
                    {labels.map((lbl) => (
                      <Button
                        key={lbl.id}
                        type="button"
                        variant="ghost"
                        className="w-full h-auto rounded-none justify-start font-normal flex items-center gap-2 text-left px-3 py-1.5 text-xs hover:bg-[var(--vellum-surface-muted)]"
                        onClick={() => {
                          onBulkLabel(selectedList, lbl.keyword);
                          clearSelection();
                          setBulkLabelOpen(false);
                        }}
                      >
                        <span
                          className={`w-2 h-2 rounded-full shrink-0 vellum-label-dot-${lbl.color_idx % 8}`}
                        />
                        <span className="truncate">{lbl.name}</span>
                      </Button>
                    ))}
                  </div>
                )}
              </div>
            )}
            {onBulkSnooze && (
              <div className="relative" ref={bulkSnoozeRef}>
                <button
                  ref={bulkSnoozeButtonRef}
                  type="button"
                  data-testid="bulk-snooze"
                  className="p-1.5 rounded hover:bg-[var(--vellum-cta-foreground)]/10"
                  aria-label={t("webmail_next.snooze", "Snooze")}
                  title={t("webmail_next.snooze", "Snooze")}
                  onClick={() => setBulkSnoozeOpen((open) => !open)}
                >
                  <AlarmClock className="w-3.5 h-3.5" />
                </button>
                {bulkSnoozeOpen && (
                  <div
                    data-testid="bulk-snooze-menu"
                    className="absolute right-0 top-7 z-20 min-w-44 bg-[var(--vellum-surface)] text-[var(--vellum-ink)] border border-[var(--vellum-border)] rounded shadow-lg py-1"
                  >
                    {[
                      {
                        label: t(
                          "webmail_next.snooze_later_today",
                          "Later today (+3h)",
                        ),
                        at: () => new Date(Date.now() + 3 * 3600 * 1000),
                      },
                      {
                        label: t(
                          "webmail_next.snooze_tomorrow",
                          "Tomorrow 09:00",
                        ),
                        at: () => {
                          const d = new Date();
                          d.setDate(d.getDate() + 1);
                          d.setHours(9, 0, 0, 0);
                          return d;
                        },
                      },
                      {
                        label: t(
                          "webmail_next.snooze_next_week",
                          "Next Monday 09:00",
                        ),
                        at: () => {
                          const d = new Date();
                          const delta = (8 - d.getDay()) % 7 || 7;
                          d.setDate(d.getDate() + delta);
                          d.setHours(9, 0, 0, 0);
                          return d;
                        },
                      },
                    ].map((opt) => (
                      <Button
                        key={opt.label}
                        type="button"
                        variant="ghost"
                        className="w-full h-auto rounded-none justify-start font-normal text-left px-3 py-1.5 text-xs hover:bg-[var(--vellum-surface-muted)]"
                        onClick={() => {
                          onBulkSnooze(selectedList, opt.at().toISOString());
                          clearSelection();
                          setBulkSnoozeOpen(false);
                        }}
                      >
                        {opt.label}
                      </Button>
                    ))}
                  </div>
                )}
              </div>
            )}
          </div>
        </div>
      ) : (
        <div className="@container/list-header min-h-10 px-3 py-1 gap-x-2 gap-y-1 border-b border-[var(--vellum-border)] bg-[var(--vellum-ground)]/70 flex flex-wrap items-center justify-between text-xs text-[var(--vellum-ink-secondary)] shrink-0">
          <div className="flex flex-auto basis-max max-w-full flex-wrap items-center gap-x-2 gap-y-1">
            <Button
              data-testid="select-all-button"
              type="button"
              variant="ghost"
              size="icon"
              onClick={handleToggleSelectAll}
              className="h-7 w-7 p-1.5 rounded hover:bg-[var(--vellum-border)] hover:text-[var(--vellum-ink)] transition-colors"
              aria-label={
                isAllSelected
                  ? t("webmail_next.deselect_all")
                  : t("webmail_next.select_loaded")
              }
            >
              {isAllSelected ? (
                <CheckSquare className="w-3.5 h-3.5 text-[var(--vellum-cta)]" />
              ) : (
                <Square className="w-3.5 h-3.5" />
              )}
            </Button>
            <span
              data-testid="folder-name-header"
              className="max-w-full font-semibold text-[var(--vellum-ink)] [overflow-wrap:anywhere]"
            >
              {decodeFolderName(folderName)}
            </span>
            <span
              data-testid="loaded-range"
              className="max-w-full text-xs text-[var(--vellum-ink-secondary)] [overflow-wrap:anywhere]"
            >
              <span className="hidden @min-[27rem]/list-header:inline">
                {loadedLabel}
              </span>
              <span className="@min-[27rem]/list-header:hidden">
                {loadedLabelShort}
              </span>
            </span>
          </div>

          <div className="ml-auto flex items-center gap-1.5 shrink-0">
            {onOpenFilters && (
              <Button
                type="button"
                variant="ghost"
                size="icon"
                data-testid="list-filter-button"
                onClick={onOpenFilters}
                className="h-6 w-6 rounded p-1 hover:bg-[var(--vellum-border)]"
                aria-label={t("webmail_next.advanced_filter")}
                title={t("webmail_next.advanced_filter")}
              >
                <SlidersHorizontal className="h-3.5 w-3.5" />
              </Button>
            )}
            <select
              data-testid="sort-toggle-button"
              aria-label={t("page.webmail.sort_by")}
              title={sortLabel(shownSort, shownOrder)}
              value={`${shownSort}:${shownOrder}`}
              onChange={(event) => {
                const [field, direction] = event.target.value.split(":");
                onSortChange(
                  field as MailboxSortKey,
                  direction as "asc" | "desc",
                );
              }}
              className="w-auto shrink-0 rounded bg-transparent py-1 text-xs whitespace-nowrap hover:bg-[var(--vellum-border)]"
            >
              {sortFields.map((field) =>
                (["desc", "asc"] as const).map((direction) => (
                  <option
                    key={`${field}:${direction}`}
                    value={`${field}:${direction}`}
                  >
                    {sortLabel(field, direction)}
                  </option>
                )),
              )}
            </select>

            {onRefresh && (
              <Button
                type="button"
                variant="ghost"
                size="icon"
                onClick={onRefresh}
                disabled={isRefreshing}
                className={`h-7 w-7 touch-target p-1.5 rounded hover:bg-[var(--vellum-border)] hover:text-[var(--vellum-ink)] ${
                  isRefreshing ? "animate-spin" : ""
                }`}
                aria-label={t("webmail_next.refresh")}
              >
                <RefreshCw className="w-3.5 h-3.5" />
              </Button>
            )}
          </div>
        </div>
      )}

      <div
        ref={parentRef}
        data-testid="message-rows-container"
        className="flex-1 overflow-y-auto contain-strict will-change-scroll"
        style={{ contain: "layout paint" }}
      >
        {items.length === 0 ? (
          showInitialSkeleton ? (
            <div key="list-skeleton">
              <MailListSkeleton
                testId="list-initial-skeleton"
                rows={8}
                rowHeight={rowHeight}
              />
            </div>
          ) : loadError ? (
            <div
              key="list-error"
              data-testid="list-load-error"
              role="alert"
              className="h-full flex flex-col items-center justify-center gap-2 text-xs text-[var(--vellum-ink-secondary)] px-6 text-center"
            >
              <Mail className="w-6 h-6 opacity-40" />
              <p>
                <span>
                  {t(
                    folderUnavailable
                      ? "webmail_next.folder_unavailable"
                      : catchupFailed
                        ? "webmail_next.list_catchup_failed"
                        : "webmail_next.list_load_failed",
                  )}
                </span>
              </p>
              {onRefresh && (
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  onClick={onRefresh}
                  className="h-auto px-3 py-1 rounded border-[var(--vellum-border)] text-xs font-normal text-[var(--vellum-ink)] hover:bg-[var(--vellum-surface-muted)] transition-colors"
                >
                  <span>{t("action.retry")}</span>
                </Button>
              )}
            </div>
          ) : isInitialLoading ? (
            // REVIEW-UIUX-015: data has not arrived and the skeleton delay
            // has not elapsed — stay blank instead of flashing "empty folder"
            // on a slow first load.
            <div key="list-loading" data-testid="list-loading" />
          ) : isSearchView ? (
            <div key="list-empty-search" className="h-full">
              <WebmailEmptyState
                testId="empty-search"
                icon={SearchX}
                title={t(
                  partialSearch
                    ? "webmail_next.partial_search_empty"
                    : "webmail_next.empty_search_title",
                )}
                description={t("webmail_next.empty_search_body")}
                actionLabel={t("webmail_next.empty_search_action")}
                onAction={onClearSearch}
              />
            </div>
          ) : (
            <div key="list-empty-folder" className="h-full">
              <WebmailEmptyState
                testId="empty-folder"
                icon={Inbox}
                title={t("webmail_next.empty_folder_title")}
                description={t("webmail_next.empty_folder_body")}
                actionLabel={t("webmail_next.empty_folder_action")}
                onAction={onCompose}
              />
            </div>
          )
        ) : virtualItems.length > 0 ? (
          <div
            key="list-virtual"
            style={{
              height: virtualizer.getTotalSize(),
              position: "relative",
              width: "100%",
            }}
          >
            {virtualItems.map((virtualRow) => {
              const item = items[virtualRow.index];
              if (!item) return null;
              return (
                <div
                  key={rowKey(item)}
                  style={{
                    position: "absolute",
                    top: 0,
                    left: 0,
                    width: "100%",
                    height: rowHeight,
                    transform: `translateY(${virtualRow.start}px)`,
                  }}
                >
                  {renderMessageRow(item)}
                </div>
              );
            })}
          </div>
        ) : (
          <div key="list-flat">
            {items.map((item) => (
              <div key={rowKey(item)} className="contents">
                {renderMessageRow(item)}
              </div>
            ))}
          </div>
        )}
        {allCaughtUp && (
          <div
            data-testid="list-all-caught-up"
            className="py-8 border-t border-[var(--vellum-border)]"
          >
            <WebmailEmptyState
              icon={CheckCircle2}
              title={t("webmail_next.empty_all_done_title")}
              description={t("webmail_next.empty_all_done_body")}
            />
          </div>
        )}
        {hasMore && !isLoadingMore && (
          <div className="p-2 text-center">
            {nextPageFailed && (
              <p role="alert">
                {t(
                  catchupFailed
                    ? "webmail_next.list_catchup_failed"
                    : "webmail_next.list_next_failed",
                )}
              </p>
            )}
            <Button
              type="button"
              variant="ghost"
              size="sm"
              data-testid="list-load-more"
              className="h-auto rounded px-3 py-1.5 text-xs font-normal hover:bg-[var(--vellum-row-hover)]"
              onClick={onNearEnd}
            >
              {t(
                nextPageFailed ? "action.retry" : "webmail_next.list_more_rows",
              )}
            </Button>
          </div>
        )}
        {isLoadingMore && (
          <div data-testid="list-page-skeleton" aria-busy="true">
            <SkeletonRow height={rowHeight} />
          </div>
        )}
      </div>
      {contextHandlers && (
        <WebmailRowContextMenu
          state={currentMenu}
          folders={contextFolders}
          handlers={contextHandlers}
          onBatch={(action, dest) => {
            if (menuState?.batch)
              void onBatch?.(
                action,
                menuState.batch,
                dest?.name_enc,
                dest?.displayName ?? dest?.name,
                menuState.targetsSelection ? clearSelection : undefined,
                menuState.targetsSelection &&
                  (menuState.batch.snapshot ||
                    menuState.batch.conversationScope)
                  ? setSnapshot
                  : undefined,
              );
          }}
          onClose={() => setMenuState(null)}
        />
      )}
      {quickRowMenu && (
        <div
          ref={quickRowMenuRef}
          data-testid="row-quick-action-menu"
          className="fixed z-50 w-48 rounded-lg border border-[var(--vellum-border)] bg-[var(--vellum-surface)] shadow-xl py-1 text-xs"
          style={{ left: quickRowMenu.x, top: quickRowMenu.y }}
        >
          {quickRowMenu.type === "snooze" &&
            onSnoozeRow &&
            [
              {
                label: t(
                  "webmail_next.snooze_later_today",
                  "Later today (+3h)",
                ),
                at: () => new Date(Date.now() + 3 * 3600 * 1000),
              },
              {
                label: t("webmail_next.snooze_tomorrow", "Tomorrow 09:00"),
                at: () => {
                  const d = new Date();
                  d.setDate(d.getDate() + 1);
                  d.setHours(9, 0, 0, 0);
                  return d;
                },
              },
              {
                label: t("webmail_next.snooze_next_week", "Next Monday 09:00"),
                at: () => {
                  const d = new Date();
                  const delta = (8 - d.getDay()) % 7 || 7;
                  d.setDate(d.getDate() + delta);
                  d.setHours(9, 0, 0, 0);
                  return d;
                },
              },
            ].map((opt) => (
              <Button
                key={opt.label}
                type="button"
                variant="ghost"
                className="w-full h-auto rounded-none justify-start font-normal text-left px-3 py-1.5 text-xs text-[var(--vellum-ink)] hover:bg-[var(--vellum-surface-muted)]"
                onClick={() => {
                  onSnoozeRow(
                    quickRowMenu.uid,
                    opt.at().toISOString(),
                    quickRowMenu.folderEnc,
                  );
                  setQuickRowMenu(null);
                }}
              >
                {opt.label}
              </Button>
            ))}
          {quickRowMenu.type === "label" &&
            onToggleRowLabel &&
            labels.map((lbl) => {
              const active = (quickRowMenu.flags ?? []).includes(lbl.keyword);
              return (
                <Button
                  key={lbl.id}
                  type="button"
                  variant="ghost"
                  className="w-full h-auto rounded-none font-normal px-3 py-1.5 text-xs flex items-center justify-between gap-2 text-[var(--vellum-ink)] hover:bg-[var(--vellum-surface-muted)]"
                  onClick={() => {
                    onToggleRowLabel(
                      quickRowMenu.uid,
                      lbl.keyword,
                      active,
                      quickRowMenu.folderEnc,
                    );
                    setQuickRowMenu(null);
                  }}
                >
                  <span className="flex items-center gap-2 min-w-0">
                    <span
                      className={`w-2 h-2 rounded-full shrink-0 vellum-label-dot-${lbl.color_idx % 8}`}
                    />
                    <span className="truncate">{lbl.name}</span>
                  </span>
                  {active && <span className="text-[10px]">✓</span>}
                </Button>
              );
            })}
        </div>
      )}
    </div>
  );
}

export interface UnifiedOrExternalItem {
  key: string;
  kind: "native" | "external";
  uid?: number;
  folderEnc?: string;
  sourceId?: string;
  accountId?: string;
  providerNativeId?: string;
  sourceLabel?: string;
  senderName: string;
  senderEmail: string;
  subject: string;
  snippet?: string;
  date?: string;
  sortUnix: number;
  isUnread: boolean;
  isStarred: boolean;
  hasAttachments: boolean;
}

export interface UnifiedFilterChip {
  id: string;
  label: string;
  active: boolean;
  onClick: () => void;
}

interface ExternalMailListViewProps {
  title: string;
  filterChips?: UnifiedFilterChip[];
  items: UnifiedOrExternalItem[];
  activeItemKey: string | null;
  density?: "compact" | "comfortable" | "list_only";
  showSourceBadge?: boolean;
  unreadOnly?: boolean;
  onToggleUnreadOnly?: () => void;
  starredOnly?: boolean;
  onToggleStarredOnly?: () => void;
  hasMore?: boolean;
  isLoadingMore?: boolean;
  onLoadMore?: () => void;
  authWarningAccounts?: MailSourceAccount[];
  onOpenMailSourceSettings?: () => void;
  searchQuery?: string;
  isLoading?: boolean;
  isRefreshing?: boolean;
  loadError?: Error | null;
  onRefresh?: () => void;
  totalCount?: number;
  isSyncing?: boolean;
  lastSyncUnix?: number;
  onSync?: () => void;
  onSelectItem: (item: UnifiedOrExternalItem) => void;
  onPrefetchItem?: (item: UnifiedOrExternalItem) => void;
  onToggleRead: (item: UnifiedOrExternalItem) => void;
  onToggleStar: (item: UnifiedOrExternalItem) => void;
  onDeleteItem: (item: UnifiedOrExternalItem) => void;
  onBatchRead?: (items: UnifiedOrExternalItem[], read: boolean) => void;
  onBatchStar?: (items: UnifiedOrExternalItem[], starred: boolean) => void;
  onBatchDelete?: (items: UnifiedOrExternalItem[]) => void;
}

export function ExternalMailListView({
  title,
  filterChips,
  items,
  activeItemKey,
  density = "comfortable",
  showSourceBadge = true,
  unreadOnly = false,
  onToggleUnreadOnly,
  starredOnly = false,
  onToggleStarredOnly,
  hasMore = false,
  isLoadingMore = false,
  onLoadMore,
  authWarningAccounts = [],
  onOpenMailSourceSettings,
  searchQuery = "",
  isLoading = false,
  isRefreshing = false,
  loadError = null,
  onRefresh,
  totalCount,
  isSyncing = false,
  lastSyncUnix,
  onSync,
  onSelectItem,
  onPrefetchItem,
  onToggleRead,
  onToggleStar,
  onDeleteItem,
  onBatchRead,
  onBatchStar,
  onBatchDelete,
}: ExternalMailListViewProps) {
  const { t, i18n } = useTranslation();
  const locale = i18n?.language;
  const [selectedKeys, setSelectedKeys] = useState<Set<string>>(new Set());

  const visibleKeys = useMemo(() => new Set(items.map((i) => i.key)), [items]);
  const selectedItems = useMemo(
    () => items.filter((i) => selectedKeys.has(i.key)),
    [items, selectedKeys],
  );
  const allSelected = items.length > 0 && selectedItems.length === items.length;
  const hasBatchActions = Boolean(onBatchRead || onBatchStar || onBatchDelete);
  const isCompact = density === "compact";

  const toggleSelectKey = (key: string) => {
    setSelectedKeys((prev) => {
      const next = new Set(prev);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      return next;
    });
  };

  const toggleSelectAll = () => {
    if (allSelected) {
      setSelectedKeys(new Set());
    } else {
      setSelectedKeys(new Set(visibleKeys));
    }
  };

  return (
    <div
      data-testid="mail-source-list-view"
      className="h-full flex flex-col bg-[var(--vellum-surface)]"
    >
      <div className="px-3 py-2 border-b border-[var(--vellum-border)] flex items-center justify-between gap-2 shrink-0">
        <div className="flex items-center gap-2 min-w-0">
          {hasBatchActions && items.length > 0 && (
            <Button
              type="button"
              variant="ghost"
              size="icon"
              data-testid="btn-ext-select-all"
              onClick={toggleSelectAll}
              className="h-6 w-6 p-1 rounded hover:bg-[var(--vellum-row-hover)] text-[var(--vellum-ink-secondary)] shrink-0"
              title={
                allSelected
                  ? t("webmail_next.deselect_all", "Deselect all")
                  : t("webmail_next.select_all", "Select all")
              }
              aria-label={
                allSelected
                  ? t("webmail_next.deselect_all", "Deselect all")
                  : t("webmail_next.select_all", "Select all")
              }
            >
              {allSelected ? (
                <CheckSquare className="w-4 h-4 text-[var(--vellum-ink)]" />
              ) : (
                <Square className="w-4 h-4" />
              )}
            </Button>
          )}
          <h2 className="text-sm font-semibold text-[var(--vellum-ink)] truncate">
            {title}
          </h2>
          <span className="text-xs text-[var(--vellum-ink-secondary)] tabular-nums shrink-0">
            {totalCount && totalCount > items.length
              ? `${items.length.toLocaleString()} / ${totalCount.toLocaleString()}`
              : items.length.toLocaleString()}
          </span>
        </div>

        <div className="flex items-center gap-1 shrink-0">
          {onToggleUnreadOnly && (
            <Button
              type="button"
              variant="ghost"
              size="sm"
              data-testid="btn-ext-filter-unread"
              onClick={onToggleUnreadOnly}
              className={`h-auto px-2 py-1 rounded text-[11px] font-medium transition-colors ${
                unreadOnly
                  ? "bg-[var(--vellum-ink)] text-[var(--vellum-cta-foreground)] hover:bg-[var(--vellum-ink)] hover:text-[var(--vellum-cta-foreground)]"
                  : "text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-row-hover)] hover:text-[var(--vellum-ink)]"
              }`}
            >
              {t("webmail_next.external_mail.filter_unread", "Unread")}
            </Button>
          )}
          {onToggleStarredOnly && (
            <Button
              type="button"
              variant="ghost"
              size="sm"
              data-testid="btn-ext-filter-starred"
              onClick={onToggleStarredOnly}
              className={`h-auto px-2 py-1 rounded text-[11px] font-medium transition-colors ${
                starredOnly
                  ? "bg-[var(--vellum-ink)] text-[var(--vellum-cta-foreground)] hover:bg-[var(--vellum-ink)] hover:text-[var(--vellum-cta-foreground)]"
                  : "text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-row-hover)] hover:text-[var(--vellum-ink)]"
              }`}
            >
              {t("webmail_next.external_mail.filter_starred", "Starred")}
            </Button>
          )}
          {onRefresh && (
            <Button
              type="button"
              variant="ghost"
              size="icon"
              data-testid="btn-refresh-external-list"
              onClick={onRefresh}
              disabled={isRefreshing}
              className="h-7 w-7 p-1.5 rounded hover:bg-[var(--vellum-row-hover)] text-[var(--vellum-ink-secondary)] disabled:opacity-50"
              title={t("webmail_next.refresh", "Refresh")}
              aria-label={t("webmail_next.refresh", "Refresh")}
            >
              <RefreshCw
                className={`w-4 h-4 ${isRefreshing ? "animate-spin" : ""}`}
              />
            </Button>
          )}
        </div>
      </div>

      {(onSync || (totalCount !== undefined && totalCount > 0)) && (
        <div className="relative px-4 py-1.5 border-b border-[var(--vellum-border-subtle)] bg-[var(--vellum-ground)]/50 flex items-center justify-between gap-2 text-[11px] text-[var(--vellum-ink-secondary)] shrink-0">
          <div className="flex items-center gap-2 min-w-0 truncate">
            {isSyncing ? (
              <span className="inline-flex items-center gap-1.5 text-[var(--vellum-ink)] font-medium">
                <Loader2 className="w-3 h-3 animate-spin shrink-0" />
                {t(
                  "webmail_next.external_mail.syncing_status",
                  "Syncing messages…",
                )}
              </span>
            ) : (
              <>
                {totalCount !== undefined && totalCount > 0 && (
                  <span className="tabular-nums">
                    {t("webmail_next.external_mail.loaded_progress", {
                      loaded: items.length.toLocaleString(),
                      total: totalCount.toLocaleString(),
                      defaultValue: `Loaded ${items.length.toLocaleString()} of ${totalCount.toLocaleString()}`,
                    })}
                  </span>
                )}
                {lastSyncUnix && lastSyncUnix > 0 ? (
                  <span className="truncate opacity-80">
                    {t("webmail_next.external_mail.last_sync", {
                      time: formatH23Time(lastSyncUnix),
                      defaultValue: `Last synced ${formatH23Time(lastSyncUnix)}`,
                    })}
                  </span>
                ) : null}
              </>
            )}
          </div>
          {onSync && (
            <Button
              type="button"
              variant="outline"
              size="sm"
              data-testid="btn-ext-sync-account"
              onClick={onSync}
              disabled={isSyncing}
              className="h-auto inline-flex items-center gap-1 px-2 py-0.5 rounded border-[var(--vellum-border-strong)] bg-transparent text-[11px] font-medium text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)] disabled:opacity-50 shrink-0"
            >
              <RefreshCw
                className={`w-3 h-3 ${isSyncing ? "animate-spin" : ""}`}
              />
              {t("webmail_next.external_mail.sync_button", "Sync")}
            </Button>
          )}
          {(isSyncing || isLoadingMore) && (
            <div className="absolute inset-x-0 bottom-0 h-0.5 bg-[var(--vellum-border-subtle)] overflow-hidden">
              <div className="h-full w-1/3 bg-[var(--vellum-ink)] animate-pulse" />
            </div>
          )}
        </div>
      )}

      {selectedItems.length > 0 && hasBatchActions && (
        <div
          data-testid="ext-batch-action-bar"
          className="px-3 py-1.5 border-b border-[var(--vellum-border)] bg-[var(--vellum-ground)] flex items-center justify-between gap-2 shrink-0"
        >
          <span className="text-xs font-medium text-[var(--vellum-ink)] tabular-nums">
            {t("webmail_next.selected_count", {
              count: selectedItems.length,
              defaultValue: `${selectedItems.length} selected`,
            })}
          </span>
          <div className="flex items-center gap-1">
            {onBatchRead && (
              <>
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  data-testid="btn-ext-batch-read"
                  onClick={() => {
                    onBatchRead(selectedItems, true);
                    setSelectedKeys(new Set());
                  }}
                  className="h-auto px-2 py-1 rounded text-xs font-normal text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)]"
                >
                  {t("webmail_next.mark_read", "Mark read")}
                </Button>
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  data-testid="btn-ext-batch-unread"
                  onClick={() => {
                    onBatchRead(selectedItems, false);
                    setSelectedKeys(new Set());
                  }}
                  className="h-auto px-2 py-1 rounded text-xs font-normal text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)]"
                >
                  {t("webmail_next.mark_unread", "Mark unread")}
                </Button>
              </>
            )}
            {onBatchStar && (
              <Button
                type="button"
                variant="ghost"
                size="sm"
                data-testid="btn-ext-batch-star"
                onClick={() => {
                  onBatchStar(selectedItems, true);
                  setSelectedKeys(new Set());
                }}
                className="h-auto px-2 py-1 rounded text-xs font-normal text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)]"
              >
                {t("webmail_next.starred", "Star")}
              </Button>
            )}
            {onBatchDelete && (
              <Button
                type="button"
                variant="ghost"
                size="sm"
                data-testid="btn-ext-batch-delete"
                onClick={() => {
                  onBatchDelete(selectedItems);
                  setSelectedKeys(new Set());
                }}
                className="h-auto px-2 py-1 rounded text-xs font-normal text-[var(--vellum-danger-text)] hover:bg-[var(--vellum-danger-fill)] hover:text-[var(--vellum-danger-text)]"
              >
                {t("webmail_next.delete", "Delete")}
              </Button>
            )}
            <Button
              type="button"
              variant="ghost"
              size="sm"
              onClick={() => setSelectedKeys(new Set())}
              className="h-auto px-2 py-1 rounded text-xs font-normal text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-row-hover)]"
            >
              {t("common.cancel", "Cancel")}
            </Button>
          </div>
        </div>
      )}

      {authWarningAccounts.length > 0 && (
        <div
          data-testid="ext-auth-warning-banner"
          className="px-3 py-2 border-b border-[var(--vellum-warning-border)] bg-[var(--vellum-warning-fill)] flex items-center justify-between gap-2 text-xs text-[var(--vellum-warning-text)] shrink-0"
        >
          <div className="flex items-center gap-1.5 min-w-0">
            <AlertTriangle className="w-3.5 h-3.5 shrink-0 text-[var(--vellum-warning-text)]" />
            <span className="truncate">
              {t("webmail_next.external_mail.auth_warning_banner", {
                accounts: authWarningAccounts.map((a) => a.email).join(", "),
                defaultValue: `Account needs attention: ${authWarningAccounts
                  .map((a) => a.email)
                  .join(", ")}`,
              })}
            </span>
          </div>
          {onOpenMailSourceSettings && (
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={onOpenMailSourceSettings}
              className="h-auto px-2 py-0.5 rounded border-amber-500/40 bg-transparent text-xs font-medium hover:bg-amber-500/20 shrink-0"
            >
              {t("webmail_next.external_mail.manage_accounts", "Manage")}
            </Button>
          )}
        </div>
      )}

      {filterChips && filterChips.length > 0 && (
        <div
          data-testid="unified-inbox-filter-chips"
          className="px-3 py-2 border-b border-[var(--vellum-border)] flex items-center gap-1.5 overflow-x-auto shrink-0 bg-[var(--vellum-ground)]/50"
        >
          {filterChips.map((chip) => {
            const accent =
              chip.id === "all"
                ? null
                : getAccountAccent(
                    chip.id === "native" ? "native" : chip.label,
                  );
            return (
              <Button
                key={chip.id}
                type="button"
                variant="ghost"
                size="sm"
                data-testid={`unified-chip-${chip.id}`}
                onClick={chip.onClick}
                className={`h-auto inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full text-xs font-medium whitespace-nowrap transition-colors ${
                  chip.active
                    ? "bg-[var(--vellum-ink)] text-[var(--vellum-cta-foreground)] hover:bg-[var(--vellum-ink)] hover:text-[var(--vellum-cta-foreground)]"
                    : "bg-[var(--vellum-surface)] text-[var(--vellum-ink-secondary)] border border-[var(--vellum-border)] hover:text-[var(--vellum-ink)]"
                }`}
              >
                {accent && (
                  <span
                    className={`w-1.5 h-1.5 rounded-full shrink-0 ${
                      chip.active
                        ? "bg-[var(--vellum-cta-foreground)]/80"
                        : accent.dotClass
                    }`}
                  />
                )}
                <span>{chip.label}</span>
              </Button>
            );
          })}
        </div>
      )}

      <div className="flex-1 overflow-y-auto">
        {isLoading && items.length === 0 ? (
          <MailListSkeleton rowHeight={isCompact ? 42 : 52} />
        ) : loadError && items.length === 0 ? (
          <div className="p-6 text-center space-y-2">
            <p className="text-xs text-[var(--vellum-danger-text)]">
              {loadError.message}
            </p>
            {onRefresh && (
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={onRefresh}
                className="h-auto px-3 py-1.5 rounded border-[var(--vellum-border-strong)] text-xs font-normal text-[var(--vellum-ink)]"
              >
                {t("webmail_next.retry", "Retry")}
              </Button>
            )}
          </div>
        ) : items.length === 0 ? (
          <WebmailEmptyState
            icon={searchQuery.trim() ? SearchX : Inbox}
            title={
              searchQuery.trim()
                ? t("webmail_next.no_search_results", "No matching messages")
                : t("webmail_next.empty_folder", "No messages")
            }
            description={
              searchQuery.trim()
                ? t("webmail_next.search_empty_hint", {
                    query: searchQuery.trim(),
                    defaultValue: `No messages matched "${searchQuery.trim()}".`,
                  })
                : t(
                    "webmail_next.external_mail.empty_messages",
                    "This folder has no messages yet.",
                  )
            }
          />
        ) : (
          <>
            <div className="divide-y divide-[var(--vellum-border-subtle)]">
              {items.map((item) => {
                const isActive = activeItemKey === item.key;
                const isChecked = selectedKeys.has(item.key);
                const dateLabel = item.date
                  ? formatListDate(item.date, locale, {
                      yesterday: t("webmail_next.date_yesterday"),
                    })
                  : "—";
                const decodedSnippet = decodeHtmlEntities(item.snippet);
                const accent = getAccountAccent(
                  item.kind === "native"
                    ? "native"
                    : item.sourceLabel || item.accountId || "",
                );
                const badgeText =
                  item.sourceLabel && item.kind === "external"
                    ? getCompactAccountLabel(item.sourceLabel)
                    : item.sourceLabel;

                return (
                  <div
                    key={item.key}
                    data-testid={`unified-row-${item.key}`}
                    data-active={isActive ? "true" : "false"}
                    onClick={() => onSelectItem(item)}
                    onMouseEnter={() => onPrefetchItem?.(item)}
                    className={`group px-3 ${
                      isCompact ? "py-1.5" : "py-2.5"
                    } cursor-pointer transition-colors flex items-start gap-2 ${
                      isChecked
                        ? "bg-[var(--vellum-row-selected)]/70"
                        : isActive
                          ? "bg-[var(--vellum-row-selected)]"
                          : "hover:bg-[var(--vellum-row-hover)]"
                    }`}
                  >
                    {hasBatchActions && (
                      <Button
                        type="button"
                        variant="ghost"
                        size="icon"
                        data-testid={`btn-ext-select-${item.key}`}
                        onClick={(e) => {
                          e.stopPropagation();
                          toggleSelectKey(item.key);
                        }}
                        className={`mt-0.5 h-5 w-5 p-0.5 rounded text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)] shrink-0 transition-opacity ${
                          isChecked || selectedKeys.size > 0
                            ? "opacity-100"
                            : "opacity-0 group-hover:opacity-100 focus:opacity-100"
                        }`}
                        aria-label={t("webmail_next.select", "Select")}
                      >
                        {isChecked ? (
                          <CheckSquare className="w-3.5 h-3.5 text-[var(--vellum-ink)]" />
                        ) : (
                          <Square className="w-3.5 h-3.5" />
                        )}
                      </Button>
                    )}

                    <div className="min-w-0 flex-1 flex flex-col gap-0.5">
                      <div className="flex items-center justify-between gap-2">
                        <div className="flex items-center gap-1.5 min-w-0">
                          {item.isUnread && (
                            <span className="w-2 h-2 rounded-full bg-[var(--brand-primary)] shrink-0" />
                          )}
                          <span
                            className={`text-[13px] truncate ${
                              item.isUnread
                                ? "font-[650] text-[var(--vellum-ink)]"
                                : "font-medium text-[var(--vellum-ink-read)]"
                            }`}
                          >
                            {item.senderName || item.senderEmail || "—"}
                          </span>
                          {showSourceBadge && badgeText && (
                            <span
                              data-testid={`row-source-badge-${item.key}`}
                              title={item.sourceLabel}
                              className={`inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[10px] font-medium border truncate max-w-[110px] shrink-0 ${accent.pillClass}`}
                            >
                              <span
                                className={`w-1.5 h-1.5 rounded-full shrink-0 ${accent.dotClass}`}
                              />
                              <span className="truncate">{badgeText}</span>
                            </span>
                          )}
                        </div>
                        <div className="flex items-center gap-1.5 shrink-0">
                          {item.isStarred && (
                            <Star className="w-3 h-3 fill-amber-400 text-amber-400 shrink-0" />
                          )}
                          {item.hasAttachments && (
                            <Paperclip className="w-3.5 h-3.5 text-[var(--vellum-ink-secondary)]" />
                          )}
                          <span className="text-[11px] text-[var(--vellum-ink-secondary)] tabular-nums">
                            {dateLabel}
                          </span>
                        </div>
                      </div>

                      <div className="flex items-center justify-between gap-2">
                        <div className="min-w-0 flex-1">
                          <div
                            className={`text-xs truncate ${
                              item.isUnread
                                ? "font-semibold text-[var(--vellum-ink)]"
                                : "text-[var(--vellum-ink-secondary)]"
                            }`}
                          >
                            {item.subject ||
                              t("webmail_next.no_subject", "(No subject)")}
                          </div>
                          {!isCompact && decodedSnippet && (
                            <div className="text-[11px] text-[var(--vellum-ink-secondary)] truncate">
                              {decodedSnippet}
                            </div>
                          )}
                        </div>

                        <div className="flex items-center gap-1 opacity-100 sm:opacity-0 sm:group-hover:opacity-100 transition-opacity shrink-0">
                          <Button
                            type="button"
                            variant="ghost"
                            size="icon"
                            data-testid={`btn-ext-star-${item.key}`}
                            onClick={(e) => {
                              e.stopPropagation();
                              onToggleStar(item);
                            }}
                            className="h-6 w-6 p-1 rounded hover:bg-[var(--vellum-border)]/60 text-[var(--vellum-ink-secondary)]"
                            title={
                              item.isStarred
                                ? t("webmail_next.starred")
                                : t("webmail_next.not_starred")
                            }
                          >
                            <Star
                              className={`w-3.5 h-3.5 ${
                                item.isStarred
                                  ? "fill-amber-400 text-amber-400"
                                  : ""
                              }`}
                            />
                          </Button>
                          <Button
                            type="button"
                            variant="ghost"
                            size="icon"
                            data-testid={`btn-ext-read-${item.key}`}
                            onClick={(e) => {
                              e.stopPropagation();
                              onToggleRead(item);
                            }}
                            className="h-6 w-6 p-1 rounded hover:bg-[var(--vellum-border)]/60 text-[var(--vellum-ink-secondary)]"
                            title={
                              item.isUnread
                                ? t("webmail_next.mark_read")
                                : t("webmail_next.mark_unread")
                            }
                          >
                            {item.isUnread ? (
                              <MailOpen className="w-3.5 h-3.5" />
                            ) : (
                              <Mail className="w-3.5 h-3.5" />
                            )}
                          </Button>
                          <Button
                            type="button"
                            variant="ghost"
                            size="icon"
                            data-testid={`btn-ext-delete-${item.key}`}
                            onClick={(e) => {
                              e.stopPropagation();
                              onDeleteItem(item);
                            }}
                            className="h-6 w-6 p-1 rounded hover:bg-[var(--vellum-danger-fill)] text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-danger-text)]"
                            title={t("webmail_next.delete")}
                          >
                            <Trash2 className="w-3.5 h-3.5" />
                          </Button>
                        </div>
                      </div>
                    </div>
                  </div>
                );
              })}
            </div>

            {hasMore && onLoadMore && (
              <div className="p-3 text-center border-t border-[var(--vellum-border-subtle)]">
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  data-testid="btn-ext-load-more"
                  onClick={onLoadMore}
                  disabled={isLoadingMore}
                  className="h-auto px-3 py-1.5 rounded-md border-[var(--vellum-border-strong)] text-xs font-medium text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)] disabled:opacity-50"
                >
                  {isLoadingMore
                    ? t("webmail_next.loading_more", "Loading...")
                    : totalCount && totalCount > items.length
                      ? t(
                          "webmail_next.external_mail.load_older_with_remaining",
                          {
                            remaining: (
                              totalCount - items.length
                            ).toLocaleString(),
                            defaultValue: `Load older messages (~${(totalCount - items.length).toLocaleString()} remaining)`,
                          },
                        )
                      : t("webmail_next.load_more", "Load more")}
                </Button>
              </div>
            )}
          </>
        )}
      </div>
    </div>
  );
}
