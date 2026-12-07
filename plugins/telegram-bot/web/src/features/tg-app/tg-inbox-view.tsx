import { TouchEvent, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  Archive,
  Check,
  CheckCheck,
  CheckSquare,
  Inbox,
  Mail,
  MailOpen,
  Paperclip,
  RefreshCw,
  Search,
  Star,
  Trash2,
  X,
} from "lucide-react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  confirmTelegramAction,
  hapticImpact,
  hapticSelection,
} from "./telegram-sdk";
import type {
  TgFolder,
  TgMailAction,
  TgMailboxBinding,
  TgMessageItem,
} from "./tg-app-api";
import type { LeftSwipeAction } from "./tg-app-prefs";
import {
  formatRelativeMailTime,
  getFolderUnread,
  isArchiveFolder,
  isSentOrDraftsFolder,
  localizeFolderName,
  parseSenderVisual,
  sortFoldersForMobile,
  TG_SAFE_TOP,
} from "./tg-app-utils";

export const UNIFIED_MAILBOX_ID = -1;

export interface TgInboxViewProps {
  bindings: TgMailboxBinding[];
  activeMailboxId: number;
  onSelectMailbox: (mailboxId: number) => void;
  folders: TgFolder[];
  folder: string;
  onSelectFolder: (folderName: string) => void;
  unreadOnly: boolean;
  onToggleUnreadOnly: () => void;
  starredOnly: boolean;
  onToggleStarredOnly: () => void;
  leftSwipeAction: LeftSwipeAction;
  searchQuery: string;
  onSearchQueryChange: (q: string) => void;
  onSearchSubmit: (overrideQuery?: string) => void;
  messages: TgMessageItem[];
  total: number;
  hasMore: boolean;
  loading: boolean;
  loadingMore: boolean;
  error: string | null;
  onRefresh: () => void;
  onLoadMore: () => void;
  onOpenMessage: (item: TgMessageItem) => void;
  onQuickAction: (item: TgMessageItem, action: TgMailAction) => Promise<void>;
  onBatchAction: (
    items: TgMessageItem[],
    action: TgMailAction,
  ) => Promise<void>;
}

function messageKey(
  item: TgMessageItem,
  fallbackMailboxId: number,
  fallbackFolder: string,
): string {
  const mbId = item.mailbox_id ?? fallbackMailboxId;
  const fld = item.folder ?? fallbackFolder;
  return `${mbId}:${fld}:${item.uid}`;
}

interface SwipeRowProps {
  item: TgMessageItem;
  unified: boolean;
  showRecipient: boolean;
  canArchive: boolean;
  leftSwipeAction: LeftSwipeAction;
  selectMode: boolean;
  selected: boolean;
  onToggleSelect: () => void;
  onOpen: () => void;
  onSwipeLeft: () => void;
  onSwipeToggleRead: () => void;
}

function SwipeMessageRow({
  item,
  unified,
  showRecipient,
  canArchive,
  leftSwipeAction,
  selectMode,
  selected,
  onToggleSelect,
  onOpen,
  onSwipeLeft,
  onSwipeToggleRead,
}: SwipeRowProps) {
  const { t } = useTranslation();
  const [offsetX, setOffsetX] = useState(0);
  const [swiping, setSwiping] = useState(false);
  const startRef = useRef<{ x: number; y: number; locked: "h" | "v" | null }>({
    x: 0,
    y: 0,
    locked: null,
  });

  const displayAddress = showRecipient ? item.to || item.from : item.from;
  const sender = useMemo(
    () => parseSenderVisual(displayAddress),
    [displayAddress],
  );
  const timeLabel = useMemo(
    () => formatRelativeMailTime(item.date, t),
    [item.date, t],
  );

  const onTouchStart = (e: TouchEvent<HTMLDivElement>) => {
    if (selectMode || e.touches.length !== 1) return;
    startRef.current = {
      x: e.touches[0].clientX,
      y: e.touches[0].clientY,
      locked: null,
    };
  };

  const canSwipeLeft = leftSwipeAction === "delete" || canArchive;

  const onTouchMove = (e: TouchEvent<HTMLDivElement>) => {
    if (selectMode || e.touches.length !== 1) return;
    const dx = e.touches[0].clientX - startRef.current.x;
    const dy = e.touches[0].clientY - startRef.current.y;
    if (!startRef.current.locked) {
      if (Math.abs(dx) < 8 && Math.abs(dy) < 8) return;
      startRef.current.locked = Math.abs(dx) > Math.abs(dy) * 1.2 ? "h" : "v";
    }
    if (startRef.current.locked !== "h") return;
    const minX = canSwipeLeft ? -104 : 0;
    const clamped = Math.max(minX, Math.min(104, dx));
    if (clamped === 0 && !swiping) return;
    setSwiping(true);
    setOffsetX(clamped);
  };

  const onTouchEnd = () => {
    if (!swiping) return;
    const finalX = offsetX;
    setSwiping(false);
    setOffsetX(0);
    if (canSwipeLeft && finalX <= -72) {
      hapticImpact("medium");
      onSwipeLeft();
    } else if (finalX >= 72) {
      hapticSelection();
      onSwipeToggleRead();
    }
  };

  return (
    <div className="relative overflow-hidden">
      {/* Background swipe action hints */}
      {offsetX !== 0 && (
        <div
          className={`pointer-events-none absolute inset-0 flex items-center justify-between px-4 text-xs font-medium text-white ${
            offsetX < 0
              ? leftSwipeAction === "delete"
                ? "bg-destructive"
                : "bg-amber-600"
              : "bg-blue-600"
          }`}
        >
          <span
            className={`flex items-center gap-1.5 ${offsetX > 0 ? "opacity-100" : "opacity-0"}`}
          >
            {item.unread ? (
              <MailOpen className="h-4 w-4" />
            ) : (
              <Mail className="h-4 w-4" />
            )}
            {item.unread
              ? t("tg_app.mark_read", { defaultValue: "标为已读" })
              : t("tg_app.mark_unread", { defaultValue: "标为未读" })}
          </span>
          <span
            className={`flex items-center gap-1.5 ${offsetX < 0 ? "opacity-100" : "opacity-0"}`}
          >
            {leftSwipeAction === "delete" ? (
              <>
                {t("tg_app.delete", { defaultValue: "删除" })}
                <Trash2 className="h-4 w-4" />
              </>
            ) : (
              <>
                {t("tg_app.archive", { defaultValue: "归档" })}
                <Archive className="h-4 w-4" />
              </>
            )}
          </span>
        </div>
      )}

      <div
        role="button"
        tabIndex={0}
        onTouchStart={onTouchStart}
        onTouchMove={onTouchMove}
        onTouchEnd={onTouchEnd}
        onTouchCancel={onTouchEnd}
        onClick={() => {
          if (selectMode) {
            hapticSelection();
            onToggleSelect();
          } else {
            onOpen();
          }
        }}
        onKeyDown={(e) => {
          if (e.key === "Enter" || e.key === " ") {
            e.preventDefault();
            if (selectMode) onToggleSelect();
            else onOpen();
          }
        }}
        style={{
          transform: offsetX ? `translateX(${offsetX}px)` : undefined,
          transition: swiping ? "none" : "transform 180ms ease-out",
        }}
        className={`relative flex w-full items-start gap-3 bg-[var(--tg-theme-bg-color,hsl(var(--background)))] px-3.5 py-3 text-left active:bg-[var(--tg-theme-secondary-bg-color,hsl(var(--muted)/0.6))] ${
          selected
            ? "bg-[var(--tg-theme-button-color,hsl(var(--primary)))]/10"
            : ""
        }`}
      >
        {selectMode ? (
          <div
            className={`mt-1 flex h-9 w-9 shrink-0 items-center justify-center rounded-full border-2 transition-colors ${
              selected
                ? "border-[var(--tg-theme-button-color,hsl(var(--primary)))] bg-[var(--tg-theme-button-color,hsl(var(--primary)))] text-white"
                : "border-muted-foreground/40"
            }`}
          >
            {selected && <Check className="h-4 w-4" />}
          </div>
        ) : (
          <div className="relative mt-0.5 shrink-0">
            <div
              className="flex h-10 w-10 items-center justify-center rounded-full text-sm font-semibold text-white"
              style={{ backgroundColor: sender.avatarBg }}
            >
              {sender.initial}
            </div>
            {item.unread && (
              <span
                aria-label="unread"
                className="absolute -right-0.5 -top-0.5 h-3 w-3 rounded-full border-2 border-[var(--tg-theme-bg-color,hsl(var(--background)))] bg-[var(--tg-theme-button-color,hsl(var(--primary)))]"
              />
            )}
          </div>
        )}

        <div className="min-w-0 flex-1">
          <div className="flex items-center justify-between gap-2">
            <span
              className={`truncate text-sm ${
                item.unread
                  ? "font-semibold text-[var(--tg-theme-text-color,hsl(var(--foreground)))]"
                  : "font-medium text-[var(--tg-theme-text-color,hsl(var(--foreground)))]/85"
              }`}
            >
              {sender.name}
            </span>
            <div className="flex shrink-0 items-center gap-1 text-[11px] text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
              {item.has_attachments && <Paperclip className="h-3 w-3" />}
              {item.flagged && (
                <Star className="h-3 w-3 fill-amber-400 text-amber-400" />
              )}
              <span className="tabular-nums">{timeLabel}</span>
            </div>
          </div>

          <div
            className={`mt-0.5 truncate text-[13px] ${
              item.unread
                ? "font-semibold text-[var(--tg-theme-text-color,hsl(var(--foreground)))]"
                : "text-[var(--tg-theme-text-color,hsl(var(--foreground)))]/90"
            }`}
          >
            {item.subject ||
              t("tg_app.no_subject", { defaultValue: "(无主题)" })}
          </div>

          {(item.snippet || (unified && item.mailbox_address)) && (
            <div className="mt-0.5 flex items-center gap-1.5">
              {unified && item.mailbox_address && (
                <span className="shrink-0 rounded bg-[var(--tg-theme-secondary-bg-color,hsl(var(--muted)))] px-1.5 py-0.5 text-[10px] font-medium text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
                  {item.mailbox_address.split("@")[0]}
                </span>
              )}
              {item.snippet && (
                <p className="truncate text-xs text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
                  {item.snippet}
                </p>
              )}
            </div>
          )}
        </div>
      </div>
    </div>
  );
}

export function TgInboxView({
  bindings,
  activeMailboxId,
  onSelectMailbox,
  folders,
  folder,
  onSelectFolder,
  unreadOnly,
  onToggleUnreadOnly,
  starredOnly,
  onToggleStarredOnly,
  leftSwipeAction,
  searchQuery,
  onSearchQueryChange,
  onSearchSubmit,
  messages,
  total,
  hasMore,
  loading,
  loadingMore,
  error,
  onRefresh,
  onLoadMore,
  onOpenMessage,
  onQuickAction,
  onBatchAction,
}: TgInboxViewProps) {
  const { t } = useTranslation();
  const [selectMode, setSelectMode] = useState(false);
  const [selectedKeys, setSelectedKeys] = useState<Set<string>>(new Set());
  const [batchBusy, setBatchBusy] = useState(false);

  const isUnified = activeMailboxId === UNIFIED_MAILBOX_ID;
  const sortedFolders = useMemo(() => sortFoldersForMobile(folders), [folders]);
  const showRecipient = !isUnified && isSentOrDraftsFolder(folder, folders);
  const canArchive = isUnified || !isArchiveFolder(folder, folders);

  const selectedItems = useMemo(
    () =>
      messages.filter((m) =>
        selectedKeys.has(messageKey(m, activeMailboxId, folder)),
      ),
    [messages, selectedKeys, activeMailboxId, folder],
  );

  const exitSelectMode = () => {
    setSelectMode(false);
    setSelectedKeys(new Set());
  };

  const toggleSelectItem = (item: TgMessageItem) => {
    const key = messageKey(item, activeMailboxId, folder);
    setSelectedKeys((prev) => {
      const next = new Set(prev);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      return next;
    });
  };

  const runBatch = async (action: TgMailAction) => {
    if (selectedItems.length === 0 || batchBusy) return;
    if (action === "delete") {
      const ok = await confirmTelegramAction(
        t("tg_app.confirm_batch_delete", {
          count: selectedItems.length,
          defaultValue: `确定删除选中的 ${selectedItems.length} 封邮件吗？`,
        }),
      );
      if (!ok) return;
    }
    setBatchBusy(true);
    try {
      await onBatchAction(selectedItems, action);
      exitSelectMode();
    } finally {
      setBatchBusy(false);
    }
  };

  return (
    <div className="flex flex-col">
      {/* Sticky controls header */}
      <div
        style={{ top: TG_SAFE_TOP }}
        className="sticky z-10 space-y-2 border-b border-border/60 bg-[var(--tg-theme-header-bg-color,hsl(var(--background)))]/95 px-3 py-2.5 backdrop-blur"
      >
        <div className="flex items-center gap-2">
          <select
            aria-label={t("tg_app.select_mailbox", {
              defaultValue: "切换邮箱",
            })}
            value={activeMailboxId}
            onChange={(e) => {
              exitSelectMode();
              hapticSelection();
              onSelectMailbox(Number(e.target.value));
            }}
            className="h-9 min-w-0 flex-1 rounded-xl border border-border/60 bg-[var(--tg-theme-bg-color,hsl(var(--background)))] px-2.5 text-xs font-medium"
          >
            {bindings.length > 1 && (
              <option value={UNIFIED_MAILBOX_ID}>
                {t("tg_app.all_mailboxes", {
                  count: bindings.length,
                  defaultValue: `全部邮箱 (${bindings.length})`,
                })}
              </option>
            )}
            {bindings.map((b) => (
              <option key={b.mailbox_id} value={b.mailbox_id}>
                {b.mailbox_address}
              </option>
            ))}
          </select>

          <Button
            type="button"
            size="sm"
            variant={selectMode ? "default" : "outline"}
            className="h-9 w-9 shrink-0 rounded-xl p-0"
            aria-label={t("tg_app.multi_select", { defaultValue: "批量选择" })}
            onClick={() => {
              hapticSelection();
              if (selectMode) exitSelectMode();
              else setSelectMode(true);
            }}
          >
            {selectMode ? (
              <X className="h-4 w-4" />
            ) : (
              <CheckSquare className="h-4 w-4" />
            )}
          </Button>

          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={loading}
            className="h-9 w-9 shrink-0 rounded-xl p-0"
            aria-label={t("tg_app.refresh", { defaultValue: "刷新" })}
            onClick={() => {
              hapticImpact("light");
              onRefresh();
            }}
          >
            <RefreshCw className={`h-4 w-4 ${loading ? "animate-spin" : ""}`} />
          </Button>
        </div>

        {/* Search + Unread filter */}
        <div className="flex items-center gap-1.5">
          <div className="relative flex-1">
            <Search className="pointer-events-none absolute left-2.5 top-2.5 h-3.5 w-3.5 text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]" />
            <Input
              value={searchQuery}
              onChange={(e) => onSearchQueryChange(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter") onSearchSubmit();
              }}
              placeholder={t("tg_app.search_placeholder", {
                defaultValue: "搜索主题或发件人...",
              })}
              className="h-8.5 rounded-xl bg-[var(--tg-theme-bg-color,hsl(var(--background)))] pl-8 pr-7 text-xs"
            />
            {searchQuery && (
              <button
                type="button"
                aria-label={t("tg_app.clear_search", {
                  defaultValue: "清空搜索",
                })}
                onClick={() => {
                  onSearchQueryChange("");
                  onSearchSubmit("");
                }}
                className="absolute right-2 top-2 text-muted-foreground"
              >
                <X className="h-4 w-4" />
              </button>
            )}
          </div>
          <Button
            type="button"
            size="sm"
            variant={unreadOnly ? "default" : "outline"}
            className="h-8.5 shrink-0 rounded-xl px-2.5 text-xs"
            onClick={() => {
              hapticSelection();
              onToggleUnreadOnly();
            }}
          >
            {t("tg_app.unread_only", { defaultValue: "未读" })}
          </Button>
          <Button
            type="button"
            size="sm"
            variant={starredOnly ? "default" : "outline"}
            className="h-8.5 shrink-0 rounded-xl px-2.5 text-xs"
            onClick={() => {
              hapticSelection();
              onToggleStarredOnly();
            }}
          >
            <Star
              className={`mr-1 h-3 w-3 ${starredOnly ? "fill-current" : ""}`}
            />
            {t("tg_app.starred_only", { defaultValue: "星标" })}
          </Button>
        </div>

        {/* Localized folder chips (hidden in Unified Inbox mode) */}
        {!isUnified && sortedFolders.length > 0 && (
          <div className="flex gap-1.5 overflow-x-auto pb-0.5 [-ms-overflow-style:none] [scrollbar-width:none] [&::-webkit-scrollbar]:hidden">
            {sortedFolders.map((f) => {
              const active = f.name === folder;
              const unseen = getFolderUnread(f);
              return (
                <button
                  key={f.name}
                  type="button"
                  onClick={() => {
                    exitSelectMode();
                    hapticSelection();
                    onSelectFolder(f.name);
                  }}
                  className={`inline-flex shrink-0 items-center gap-1 rounded-full px-3 py-1 text-xs font-medium transition-colors ${
                    active
                      ? "bg-[var(--tg-theme-button-color,hsl(var(--primary)))] text-[var(--tg-theme-button-text-color,hsl(var(--primary-foreground)))]"
                      : "bg-[var(--tg-theme-secondary-bg-color,hsl(var(--muted)))] text-[var(--tg-theme-text-color,hsl(var(--foreground)))]/80"
                  }`}
                >
                  <span>{localizeFolderName(f, t)}</span>
                  {unseen > 0 && (
                    <span
                      className={`rounded-full px-1.5 py-0 text-[10px] tabular-nums ${
                        active
                          ? "bg-white/25 text-white"
                          : "bg-primary/15 text-primary"
                      }`}
                    >
                      {unseen > 99 ? "99+" : unseen}
                    </span>
                  )}
                </button>
              );
            })}
          </div>
        )}
      </div>

      {/* Multi-select bar */}
      {selectMode && (
        <div className="flex items-center justify-between gap-2 border-b border-border/60 bg-[var(--tg-theme-secondary-bg-color,hsl(var(--muted)/0.7))] px-3 py-2 text-xs">
          <span className="font-medium">
            {t("tg_app.selected_count", {
              count: selectedItems.length,
              defaultValue: `已选 ${selectedItems.length} 封`,
            })}
          </span>
          <div className="flex items-center gap-1">
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={selectedItems.length === 0 || batchBusy}
              className="h-7 rounded-lg px-2 text-xs"
              onClick={() => void runBatch("read")}
            >
              <CheckCheck className="mr-1 h-3.5 w-3.5" />
              {t("tg_app.mark_read", { defaultValue: "已读" })}
            </Button>
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={selectedItems.length === 0 || batchBusy}
              className="h-7 rounded-lg px-2 text-xs"
              onClick={() => void runBatch("unread")}
            >
              <Mail className="mr-1 h-3.5 w-3.5" />
              {t("tg_app.mark_unread_short", { defaultValue: "未读" })}
            </Button>
            {canArchive && (
              <Button
                type="button"
                size="sm"
                variant="outline"
                disabled={selectedItems.length === 0 || batchBusy}
                className="h-7 rounded-lg px-2 text-xs"
                onClick={() => void runBatch("archive")}
              >
                <Archive className="mr-1 h-3.5 w-3.5" />
                {t("tg_app.archive", { defaultValue: "归档" })}
              </Button>
            )}
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={selectedItems.length === 0 || batchBusy}
              className="h-7 rounded-lg px-2 text-xs text-destructive"
              onClick={() => void runBatch("delete")}
            >
              <Trash2 className="h-3.5 w-3.5" />
            </Button>
          </div>
        </div>
      )}

      {error && (
        <div className="m-3 rounded-xl bg-destructive/10 px-3 py-2 text-xs text-destructive">
          {error}
        </div>
      )}

      {loading && messages.length === 0 ? (
        <div className="divide-y divide-border/50">
          {[0, 1, 2, 3, 4].map((idx) => (
            <div key={idx} className="flex items-center gap-3 px-3.5 py-3.5">
              <div className="h-10 w-10 shrink-0 animate-pulse rounded-full bg-muted" />
              <div className="flex-1 space-y-2">
                <div className="h-3.5 w-1/3 animate-pulse rounded bg-muted" />
                <div className="h-3.5 w-3/4 animate-pulse rounded bg-muted" />
                <div className="h-3 w-2/3 animate-pulse rounded bg-muted/70" />
              </div>
            </div>
          ))}
        </div>
      ) : messages.length === 0 ? (
        <div className="flex flex-col items-center justify-center px-6 py-16 text-center text-sm text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
          <Inbox className="mb-3 h-10 w-10 opacity-35" />
          <p>
            {t("tg_app.empty_folder", { defaultValue: "当前文件夹没有邮件" })}
          </p>
        </div>
      ) : (
        <>
          <div className="divide-y divide-border/50">
            {messages.map((m) => {
              const key = messageKey(m, activeMailboxId, folder);
              return (
                <SwipeMessageRow
                  key={key}
                  item={m}
                  unified={isUnified}
                  showRecipient={showRecipient}
                  canArchive={canArchive}
                  leftSwipeAction={leftSwipeAction}
                  selectMode={selectMode}
                  selected={selectedKeys.has(key)}
                  onToggleSelect={() => toggleSelectItem(m)}
                  onOpen={() => onOpenMessage(m)}
                  onSwipeLeft={() => {
                    if (leftSwipeAction === "delete") {
                      void confirmTelegramAction(
                        t("tg_app.confirm_delete_msg", {
                          defaultValue: "确定要删除这封邮件吗？",
                        }),
                      ).then((ok) => {
                        if (ok) void onQuickAction(m, "delete");
                      });
                    } else {
                      void onQuickAction(m, "archive");
                    }
                  }}
                  onSwipeToggleRead={() =>
                    void onQuickAction(m, m.unread ? "read" : "unread")
                  }
                />
              );
            })}
          </div>

          {hasMore && (
            <div className="p-3 text-center">
              <Button
                type="button"
                variant="outline"
                size="sm"
                disabled={loadingMore}
                className="h-9 w-full rounded-xl text-xs"
                onClick={onLoadMore}
              >
                {loadingMore
                  ? t("tg_app.loading", { defaultValue: "加载中..." })
                  : t("tg_app.load_more", {
                      shown: messages.length,
                      total,
                      defaultValue: `加载更多 (${messages.length}/${total})`,
                    })}
              </Button>
            </div>
          )}
        </>
      )}
    </div>
  );
}
