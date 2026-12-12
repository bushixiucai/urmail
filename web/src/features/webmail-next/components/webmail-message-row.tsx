import React from "react";
import { useTranslation } from "react-i18next";
import {
  Star,
  Paperclip,
  ChevronRight,
  ChevronDown,
  Trash2,
  MoreHorizontal,
  MailOpen,
  Mail,
  CheckSquare,
  Square,
  AlarmClock,
  Tag,
} from "lucide-react";
import type { MailboxLabel } from "@/features/webmail/mailbox-api";
import type { WorkspaceRowBadge } from "@/features/workspace/ui-actions";
import type { WebmailItem, DensityMode } from "../types";
import { usableMessageDate } from "@/features/webmail/message-date";
import { formatFullDate, formatListDate } from "../lib/format-list-date";
import { decodeFolderName } from "../lib/folder-names";
import { isSystemSender } from "../lib/system-sender";

interface WebmailMessageRowProps {
  item: WebmailItem;
  showArrival?: boolean;
  isSelected: boolean;
  isActive: boolean;
  density: DensityMode;
  isCursor?: boolean;
  labels?: MailboxLabel[];
  /** Badges from `mail.message.row.badge` apps (one batch call per page). */
  badges?: WorkspaceRowBadge[];
  onSelect: (e: React.MouseEvent) => void;
  onToggleCheck: (e: React.MouseEvent) => void;
  onToggleStar: (e: React.MouseEvent) => void;
  onToggleThread?: (e: React.MouseEvent) => void;
  onDelete?: (e: React.MouseEvent) => void;
  onToggleRead?: (e: React.MouseEvent) => void;
  onSnooze?: (e: React.MouseEvent) => void;
  onLabel?: (e: React.MouseEvent) => void;
  /** P1-1: open the row context menu at viewport coordinates. */
  onContextMenu?: (x: number, y: number) => void;
  /** P1-2: begin a drag carrying the dragged (or selected) UIDs. */
  onEndDrag?: () => void;
  onDragStartUids?: (uids: number[]) => number[];
}

const ROW_BADGE_TONE: Record<WorkspaceRowBadge["tone"], string> = {
  neutral: "bg-[var(--um-surface-muted)] text-[var(--um-ink-secondary)]",
  info: "bg-[var(--um-brand-soft)] text-[var(--um-ink)]",
  success: "bg-[var(--um-success-fill)] text-[var(--um-success-text)]",
  warning: "bg-[var(--um-warning-fill)] text-[var(--um-warning-text)]",
  danger: "bg-[var(--um-danger-fill-soft)] text-[var(--um-danger-text)]",
};
const ROW_BADGE_MAX = 2;

/** Per-density metrics (Vellum Editorial: paper cards on the ground canvas).
 * comfortable = 3 lines (sender / subject / snippet), compact = 2 lines
 * (sender / subject + snippet), list_only = one line. The virtualised wrapper
 * adds 1px top/bottom inset, so list rowHeight = row height + 2. */
const DENSITY = {
  comfortable: {
    row: "h-[78px] px-2.5 py-2.5 items-start",
    line1: "text-[13px] leading-5",
    subject: "text-[13.5px] leading-5",
    line2: "text-xs leading-4",
    senderMax: "max-w-[168px]",
  },
  compact: {
    row: "h-[56px] px-2.5 py-[7px] items-start",
    line1: "text-[13px] leading-5",
    subject: "text-[13px] leading-5",
    line2: "text-xs leading-5",
    senderMax: "max-w-[140px]",
  },
  list_only: {
    row: "h-8 px-2.5 py-0 items-center",
    line1: "text-xs leading-4",
    subject: "text-xs leading-4",
    line2: "text-xs leading-4",
    senderMax: "max-w-[96px]",
  },
} as const satisfies Record<DensityMode, Record<string, string>>;

function WebmailMessageRowView({
  item,
  showArrival = false,
  isSelected,
  isActive,
  density,
  isCursor = false,
  labels = [],
  badges,
  onSelect,
  onToggleCheck,
  onToggleStar,
  onToggleThread,
  onDelete,
  onToggleRead,
  onSnooze,
  onLabel,
  onContextMenu,
  onEndDrag,
  onDragStartUids,
}: WebmailMessageRowProps) {
  const { t, i18n } = useTranslation();
  const metrics = DENSITY[density] ?? DENSITY.comfortable;
  const isChild = Boolean(item.isThreadChild);
  // Q1 (interview 2026-11-26): a bounce/system row inside a true-chain
  // thread keeps its group but renders the「回复」prefix weakened —
  // smaller type (11px vs 12px) and muted gray — so an automated sender
  // never reads as a human reply. Marker list mirrors
  // internal/webmail/threading.go systemSenderMarkers.
  const isChildSystemSender =
    isChild && isSystemSender(item.senderEmail, item.sender);
  // Spec §4: child first-line shrinks 13→12 except list_only which is already 12.
  const childLine1 =
    density === "list_only" ? metrics.line1 : "text-xs leading-4";
  const starLabel = item.isStarred
    ? t("webmail_next.starred")
    : t("webmail_next.not_starred");
  const readLabel = item.isUnread
    ? t("webmail_next.mark_read")
    : t("webmail_next.mark_unread");
  const deleteLabel = t("webmail_next.delete");
  // Spark-style gradient: today → HH:mm, yesterday → label, older → date.
  // i18n may be absent in unit-test doubles — fall back to the browser
  // locale rather than crashing the row.
  const locale = i18n?.language;
  const listedDate = showArrival ? item.internalDate : item.date;
  const formatted = formatListDate(listedDate, locale, {
    yesterday: t("webmail_next.date_yesterday"),
  });
  const missingSentDate = !usableMessageDate(item.date);
  const dateLabel =
    formatted === "—" && !showArrival
      ? t("webmail_next.date_missing")
      : formatted;
  const dateTitle =
    showArrival && listedDate
      ? t("webmail_next.date_arrival_at", {
          value: formatFullDate(listedDate, locale),
        })
      : missingSentDate
        ? t("webmail_next.date_missing")
        : formatFullDate(listedDate, locale);
  // Q2 (contract §7-6, interview 2026-11-26): giant threads carry the
  // server weak_aggregation stamp — the pill switches to the weakened
  // 「相关 N 封」wording so a loosely related group never reads as a
  // precise verified count.
  const weakThreadLabel = t("webmail_next.thread_related_count", {
    count: item.threadCount ?? 0,
  });
  const threadTitle =
    (item.weakAggregation ?? false)
      ? weakThreadLabel
      : t("webmail_next.thread_messages_count", {
          count: item.threadCount ?? 0,
        });

  const stacked = density !== "list_only";
  const senderColor = item.isUnread
    ? "font-semibold text-[var(--um-ink)]"
    : "font-normal text-[var(--um-ink-secondary)]";
  const subjectColor = item.isUnread
    ? "font-semibold text-[var(--um-ink)]"
    : "font-normal text-[var(--um-ink)]";

  const subjectEl = (
    <span
      className={`truncate min-w-0 ${
        !stacked
          ? "flex-1"
          : density === "compact"
            ? "shrink-0 max-w-[65%]"
            : "block"
      } ${isChild ? childLine1 : metrics.subject} ${subjectColor}`}
    >
      {item.subject}
    </span>
  );
  const snippetEl = (
    <p
      data-testid={`mail-snippet-${item.uid}`}
      className={`truncate font-normal text-[var(--um-ink-muted)] ${
        density === "compact" ? "flex-1 min-w-0" : ""
      } ${stacked ? "" : "hidden"} ${metrics.line2}`}
    >
      {item.snippet ? item.snippet : " "}
    </p>
  );
  const quickActionClass =
    "p-0.5 rounded text-[var(--um-ink-secondary)] hover:text-[var(--um-ink)] hover:bg-[var(--um-surface-muted)]";

  return (
    <div
      data-testid={`mail-row-${item.uid}`}
      data-folder-enc={item.folderEnc}
      data-conversation-id={item.conversationId}
      data-density={density}
      data-thread-child={isChild ? "true" : "false"}
      data-selected={isSelected ? "true" : "false"}
      data-active={isActive ? "true" : "false"}
      data-cursor={isCursor ? "true" : "false"}
      aria-current={isCursor ? "true" : undefined}
      tabIndex={0}
      onClick={onSelect}
      onContextMenu={(event) => {
        if (!onContextMenu) return;
        event.preventDefault();
        onContextMenu?.(event.clientX, event.clientY);
      }}
      draggable={Boolean(onDragStartUids)}
      onDragEnd={onEndDrag}
      onDragStart={
        onDragStartUids
          ? (event) => {
              const uids = onDragStartUids([item.uid]);
              if (!uids.length) {
                event.preventDefault();
                return;
              }
              event.dataTransfer.setData(
                "application/x-urmail-mailbox-uids",
                JSON.stringify(uids),
              );
              event.dataTransfer.effectAllowed = "move";
            }
          : undefined
      }
      data-um-mail-row=""
      className={`mail-row-item group relative flex max-h-full overflow-hidden rounded-[10px] cursor-pointer select-none focus-visible:outline focus-visible:outline-2 focus-visible:outline-[var(--brand-primary)] focus-visible:-outline-offset-2 ${
        metrics.row
      } ${
        isActive
          ? "bg-[var(--um-surface)] shadow-[var(--um-shadow-card)]"
          : isSelected
            ? "bg-[var(--um-row-hover)]"
            : isChild
              ? "bg-[var(--um-surface-subtle)] hover:bg-[var(--um-row-hover)]"
              : "bg-transparent hover:bg-[var(--um-row-hover)]"
      } transition-[background-color] duration-150 ease-out`}
    >
      {/* Reading indicator: the one 3px brand-blue bar (budgeted). */}
      {isActive && (
        <div className="absolute left-0 top-2 bottom-2 w-[3px] rounded-full bg-[var(--brand-primary)]" />
      )}

      {/* Thread connector (VISUAL §4): vertical line on the gutter midline
          (10px pad + 9px) from the parent edge down to the last child
          mid-row, plus an 8px stub into the Reply label. Decorative only. */}
      {isChild && (
        <>
          <span
            aria-hidden
            className={`pointer-events-none absolute left-[19px] w-px bg-[var(--um-border-strong)] ${
              item.isLastThreadChild ? "top-0 h-1/2" : "-top-2 bottom-0"
            }`}
          />
          <span
            aria-hidden
            className="pointer-events-none absolute left-[19px] top-1/2 h-px w-2 -translate-y-1/2 bg-[var(--um-border-strong)]"
          />
        </>
      )}

      {/* Left gutter: unread dot, swapped for the checkbox on hover /
          focus / when checked. Fixed 18px so text never shifts. */}
      {/* On touch devices (no hover) the checkbox is always visible, so the
          gutter widens to 40px and gives the dot and checkbox their own
          slots instead of stacking them. */}
      <div className="relative h-5 w-[18px] shrink-0 mr-1.5 flex items-center justify-center [@media(hover:none)]:w-[40px]">
        {item.isUnread ? (
          <div
            data-testid={`unread-dot-${item.uid}`}
            className={`w-1.5 h-1.5 rounded-full bg-[var(--brand-primary)] transition-opacity group-hover:opacity-0 group-focus-within:opacity-0 [@media(hover:none)]:absolute [@media(hover:none)]:left-1 ${
              isSelected ? "opacity-0" : ""
            }`}
            aria-label={t("webmail_next.row_unread")}
          />
        ) : (
          <div className="w-1.5 h-1.5" />
        )}
        <button
          type="button"
          data-testid={`mail-check-${item.uid}`}
          aria-pressed={isSelected}
          aria-label={t("webmail_next.row_check")}
          onClick={(event) => {
            event.stopPropagation();
            onToggleCheck(event);
          }}
          className={`touch-target absolute inset-0 flex items-center justify-center rounded text-[var(--um-ink-secondary)] hover:text-[var(--um-ink)] transition-opacity group-hover:opacity-100 group-focus-within:opacity-100 focus-visible:opacity-100 [@media(hover:none)]:opacity-100 [@media(hover:none)]:left-auto [@media(hover:none)]:w-[18px] ${
            isSelected ? "opacity-100" : "opacity-0"
          }`}
        >
          {isSelected ? (
            <CheckSquare className="w-3.5 h-3.5 text-[var(--um-ink)]" />
          ) : (
            <Square className="w-3.5 h-3.5" />
          )}
        </button>
      </div>

      {/* Row Center — identical DOM in every density. Stacked densities put
          the subject (and snippet) under the sender line; list_only keeps one
          line. Children get a 20px indent, connector lines, Reply label. */}
      <div
        className={`relative flex-1 min-w-0 flex flex-col gap-0.5 overflow-hidden ${
          isChild ? "pl-5" : ""
        } ${stacked ? "" : "justify-center"}`}
      >
        <div className="flex items-center gap-1.5 min-w-0">
          {isChild && (
            <span
              className={`shrink-0 mr-1 ${
                isChildSystemSender
                  ? "text-[11px] text-[var(--um-ink-muted)]"
                  : "text-xs text-[var(--um-ink-secondary)]"
              }`}
            >
              {t("webmail_next.reply")}
            </span>
          )}
          <span
            className={`truncate min-w-0 ${stacked ? "" : `shrink-0 ${metrics.senderMax}`} ${
              isChild ? childLine1 : metrics.line1
            } ${senderColor}`}
          >
            {item.sender}
          </span>

          {/* Thread unread count badge pill (shown for multi-message threads or >1 unread) */}
          {item.unreadCount != null &&
            item.unreadCount > 0 &&
            (item.unreadCount > 1 || (item.threadCount ?? 0) > 1) && (
              <span
                title={t("webmail_next.conversation_unread", {
                  count: item.unreadCount,
                })}
                aria-label={t("webmail_next.conversation_unread", {
                  count: item.unreadCount,
                })}
                className="h-4 px-1.5 inline-flex items-center rounded-full text-[11px] leading-none font-semibold tabular-nums bg-[var(--um-surface-muted)] text-[var(--um-ink-secondary)] shrink-0"
              >
                {item.unreadCount}
              </span>
            )}
          {(item.threadCount ?? 0) > 1 && (
            <button
              data-testid={`thread-toggle-${item.threadId || item.uid}`}
              type="button"
              onClick={onToggleThread}
              aria-expanded={
                item.conversationId ? undefined : Boolean(item.isThreadExpanded)
              }
              className="h-4 px-1 rounded-full text-[11px] font-[650] bg-[var(--um-border)] text-[var(--um-ink-secondary)] hover:bg-[var(--um-border-strong)] flex items-center gap-0.5 shrink-0"
              title={threadTitle}
            >
              <span>
                {item.weakAggregation ? weakThreadLabel : item.threadCount}
              </span>
              {item.isThreadExpanded ? (
                <ChevronDown className="w-2.5 h-2.5" />
              ) : (
                <ChevronRight className="w-2.5 h-2.5" />
              )}
            </button>
          )}

          {!stacked && subjectEl}
          {stacked && <span className="flex-1" />}

          {labels.length > 0 && item.flags && item.flags.length > 0 && (
            <span className="flex items-center gap-1 shrink-0">
              {labels
                .filter((lbl) => item.flags?.includes(lbl.keyword))
                .slice(0, 3)
                .map((lbl) => (
                  <span
                    key={lbl.id}
                    title={lbl.name}
                    className={`w-2 h-2 rounded-full um-label-dot-${lbl.color_idx % 8}`}
                  />
                ))}
            </span>
          )}
          {badges?.slice(0, ROW_BADGE_MAX).map((badge) => (
            <span
              key={`${badge.plugin_id}/${badge.action_id}`}
              data-testid={`mail-row-badge-${item.uid}`}
              title={badge.label}
              className={`h-4 max-w-[96px] px-1.5 inline-flex items-center rounded-full text-[11px] leading-none font-medium truncate shrink-0 ${ROW_BADGE_TONE[badge.tone]}`}
            >
              {badge.label}
            </span>
          ))}
          {item.folder ? (
            <span
              data-testid={`mail-folder-${item.uid}`}
              className="shrink-0 text-xs text-[var(--um-ink-secondary)]"
            >
              {decodeFolderName(item.folder)}
            </span>
          ) : null}
          {item.hasAttachments && (
            <Paperclip className="w-3.5 h-3.5 text-[var(--um-ink-muted)] shrink-0" />
          )}

          <button
            type="button"
            onClick={onToggleStar}
            className={`touch-target shrink-0 p-0.5 rounded hover:text-[var(--um-star)] transition-opacity ${
              item.isStarred
                ? "text-[var(--um-star)]"
                : "text-[var(--um-ink-muted)] opacity-0 group-hover:opacity-100 group-focus-within:opacity-100 focus-visible:opacity-100 [@media(hover:none)]:opacity-100"
            }`}
            aria-label={starLabel}
            title={starLabel}
          >
            <Star
              className={`w-3.5 h-3.5 ${item.isStarred ? "fill-[var(--um-star)]" : ""}`}
            />
          </button>

          {/* Timestamp (always visible) + overflow menu trigger. */}
          <span className="shrink-0 text-[11px] text-[var(--um-ink-muted)] flex items-center gap-1">
            <span title={dateTitle}>
              {dateLabel}
              {showArrival && missingSentDate
                ? ` · ${t("webmail_next.date_missing")}`
                : ""}
            </span>
            {onContextMenu && (
              <button
                type="button"
                aria-haspopup="menu"
                aria-label={t("webmail_next.context_menu")}
                className="rounded w-0 overflow-hidden opacity-0 transition-opacity group-hover:w-5 group-hover:opacity-100 group-focus-within:w-5 group-focus-within:opacity-100 focus-visible:w-5 focus-visible:opacity-100 [@media(hover:none)]:w-5 [@media(hover:none)]:opacity-100"
                onClick={(event) => {
                  event.stopPropagation();
                  const rect = event.currentTarget.getBoundingClientRect();
                  onContextMenu(rect.left, rect.bottom);
                }}
              >
                <MoreHorizontal className="w-4 h-4" />
              </button>
            )}
          </span>
        </div>

        {/* Stacked line 2(/3): subject + preview snippet — the snippet is
            always rendered so the row height never collapses. */}
        {stacked && density === "compact" ? (
          <div className="flex items-baseline gap-2 min-w-0">
            {subjectEl}
            {snippetEl}
          </div>
        ) : (
          <>
            {stacked && subjectEl}
            {snippetEl}
          </>
        )}
      </div>

      {/* Hover quick actions float over the snippet corner so the narrow
          list never reflows. */}
      {(onLabel || onSnooze || onToggleRead || onDelete) && (
        <span
          className={`absolute z-10 hidden group-hover:flex group-focus-within:flex items-center gap-0.5 rounded-md border border-[var(--um-border)] bg-[var(--um-surface)] p-0.5 shadow-[var(--um-shadow-card)] ${
            stacked ? "right-2 bottom-1.5" : "right-8 top-1/2 -translate-y-1/2"
          }`}
        >
          {onLabel && (
            <button
              type="button"
              data-testid={`row-label-${item.uid}`}
              onClick={onLabel}
              className={quickActionClass}
              aria-label={t("webmail_next.labels_title", "Labels")}
              title={t("webmail_next.labels_title", "Labels")}
            >
              <Tag className="w-3.5 h-3.5" />
            </button>
          )}
          {onSnooze && (
            <button
              type="button"
              data-testid={`row-snooze-${item.uid}`}
              onClick={onSnooze}
              className={quickActionClass}
              aria-label={t("webmail_next.snooze", "Snooze")}
              title={t("webmail_next.snooze", "Snooze")}
            >
              <AlarmClock className="w-3.5 h-3.5" />
            </button>
          )}
          {onToggleRead && (
            <button
              type="button"
              onClick={onToggleRead}
              className={quickActionClass}
              aria-label={readLabel}
              title={readLabel}
            >
              {item.isUnread ? (
                <MailOpen className="w-3.5 h-3.5" />
              ) : (
                <Mail className="w-3.5 h-3.5" />
              )}
            </button>
          )}
          {onDelete && (
            <button
              type="button"
              onClick={onDelete}
              className="p-0.5 rounded text-[var(--um-ink-secondary)] hover:text-[var(--um-danger-strong)] hover:bg-[var(--um-surface-muted)]"
              aria-label={deleteLabel}
              title={deleteLabel}
            >
              <Trash2 className="w-3.5 h-3.5" />
            </button>
          )}
        </span>
      )}
    </div>
  );
}

export function webmailMessageRowPropsAreEqual(
  prev: WebmailMessageRowProps,
  next: WebmailMessageRowProps,
): boolean {
  const a = prev.item;
  const b = next.item;
  return (
    a.uid === b.uid &&
    a.subject === b.subject &&
    a.sender === b.sender &&
    a.date === b.date &&
    a.internalDate === b.internalDate &&
    prev.showArrival === next.showArrival &&
    a.snippet === b.snippet &&
    a.isUnread === b.isUnread &&
    a.isStarred === b.isStarred &&
    a.hasAttachments === b.hasAttachments &&
    a.threadId === b.threadId &&
    a.threadCount === b.threadCount &&
    a.conversationId === b.conversationId &&
    a.unreadCount === b.unreadCount &&
    a.isThreadExpanded === b.isThreadExpanded &&
    a.isThreadChild === b.isThreadChild &&
    a.isLastThreadChild === b.isLastThreadChild &&
    a.weakAggregation === b.weakAggregation &&
    a.senderEmail === b.senderEmail &&
    a.folder === b.folder &&
    prev.badges === next.badges &&
    prev.isSelected === next.isSelected &&
    prev.isActive === next.isActive &&
    Boolean(prev.isCursor) === Boolean(next.isCursor) &&
    prev.density === next.density &&
    prev.onContextMenu === next.onContextMenu &&
    prev.onDragStartUids === next.onDragStartUids
  );
}

export const WebmailMessageRow = React.memo(
  WebmailMessageRowView,
  webmailMessageRowPropsAreEqual,
);
