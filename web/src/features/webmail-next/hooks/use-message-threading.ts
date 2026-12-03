// web/src/features/webmail-next/hooks/use-message-threading.ts
import { useMemo, useState, useCallback } from "react";
import { usableMessageDate } from "@/features/webmail/message-date";
import type { MessageSummary } from "@/features/webmail/mailbox-api";
import type { WebmailItem } from "../types";

/** Composite grouping identity: thread_id is a per-folder root UID and two
 * boxes can legally share the same numeric id (Backend audit). Rows without
 * folder_enc keep legacy single-box grouping semantics. */
function groupKeyOf(m: MessageSummary, knownFolderEnc?: string): string {
  // Known browsing folder fills the identity for legacy rows that omit
  // folder_enc (Backend: single-box lists omit it); rows WITH folder_enc
  // always use their own box. Unknown source without any folder context
  // falls back to the legacy single-box key (compat).
  const box = m.folder_enc ?? knownFolderEnc ?? "legacy";
  return `${box}:${m.thread_id ?? 0}`;
}

export function useMessageThreading(
  messages: MessageSummary[],
  knownFolderEnc?: string,
  /** Cross-folder/search context: a row without folder_enc has UNKNOWN
   * provenance — it must stay standalone (no grouping by bare thread_id).
   * Single-box callers keep the legacy "assume browsing box" behavior. */
  unknownProvenanceIsStandalone = false,
  followServerOrder = false,
  serverRows = false,
) {
  // Q3 final-state ratification (interview 2026-11-26): children start
  // COLLAPSED by default (this in-memory Set fills only on an explicit
  // pill click), including system-sender true-chain threads (Q1: grouping
  // kept, children collapsed, bounce rows render a weakened reply
  // prefix). The D-D conditional — fully loaded → inline expansion,
  // missing members → reading stack — is the CONFIRMED terminal state;
  // do NOT re-apply V0620 §7's original "remove inline entirely" draft.
  const [expandedThreadIds, setExpandedThreadIds] = useState<Set<string>>(
    new Set(),
  );

  const toggleThreadExpand = useCallback((key: string) => {
    setExpandedThreadIds((prev) => {
      const next = new Set(prev);
      if (next.has(key)) {
        next.delete(key);
      } else {
        next.add(key);
      }
      return next;
    });
  }, []);

  const items = useMemo<WebmailItem[]>(() => {
    if (!Array.isArray(messages)) return [];

    const threadGroups = new Map<string, MessageSummary[]>();
    const standalones: MessageSummary[] = [];

    for (const msg of messages) {
      if (!msg) continue;
      if (
        unknownProvenanceIsStandalone &&
        msg.folder_enc == null &&
        knownFolderEnc == null
      ) {
        // Unknown provenance in a mixed context: never group.
        standalones.push(msg);
        continue;
      }
      if (
        !serverRows &&
        msg.thread_id &&
        msg.thread_count &&
        msg.thread_count > 1
      ) {
        const gk = groupKeyOf(msg, knownFolderEnc);
        const group = threadGroups.get(gk) || [];
        group.push(msg);
        threadGroups.set(gk, group);
      } else {
        standalones.push(msg);
      }
    }

    // Helper to format MessageSummary into WebmailItem
    const toWebmailItem = (m: MessageSummary, isChild = false): WebmailItem => {
      const senderObj = m.from?.[0];
      const senderName =
        senderObj?.name || senderObj?.email?.split("@")[0] || "Unknown";
      const flags = Array.isArray(m.flags) ? m.flags : [];
      const isUnread = !flags.includes("\\Seen");
      const isStarred = flags.includes("\\Flagged");

      return {
        uid: m.uid,
        uid_validity: m.uid_validity,
        subject: m.subject || "(No subject)",
        sender: senderName,
        senderEmail: senderObj?.email || "",
        date: m.date,
        internalDate: m.internal_date,
        snippet: m.preview && m.preview !== m.subject ? m.preview : undefined,
        isUnread:
          m.conversation_unread == null ? isUnread : m.conversation_unread > 0,
        unreadCount: m.conversation_unread,
        conversationId: m.conversation_id,
        isStarred,
        flags,
        hasAttachments: Boolean(m.has_attachments),
        size: m.size,
        threadId: serverRows ? undefined : m.thread_id,
        threadCount: serverRows
          ? m.conversation_count
          : isChild
            ? undefined
            : m.thread_count,
        threadVerification: m.thread_verification,
        weakAggregation: m.weak_aggregation,
        threadGroupKey: groupKeyOf(m, knownFolderEnc),
        isThreadChild: isChild || undefined,
        folder: m.folder,
        folderEnc: m.folder_enc,
      };
    };

    type TopEntry = {
      order: number;
      rows: WebmailItem[];
    };
    const entries: TopEntry[] = [];
    const indexOfMsg = new Map<MessageSummary, number>();
    messages.forEach((m, idx) => {
      if (m) indexOfMsg.set(m, idx);
    });

    // Process threads: take the top message as representative
    for (const [, msgs] of threadGroups.entries()) {
      // Sort msgs newest first
      const sorted = [...msgs].sort(
        (a, b) =>
          (usableMessageDate(b.date)?.getTime() ?? Number.NEGATIVE_INFINITY) -
          (usableMessageDate(a.date)?.getTime() ?? Number.NEGATIVE_INFINITY),
      );
      const root = followServerOrder ? msgs[0] : sorted[0];
      const children = sorted.filter((member) => member !== root);
      const groupKey = groupKeyOf(root, knownFolderEnc);
      const isExpanded = expandedThreadIds.has(groupKey);

      const maxServerCount = Math.max(
        ...msgs.map((m) => m.thread_count ?? 0),
        root.thread_count ?? 0,
      );
      const totalCount =
        maxServerCount > msgs.length ? maxServerCount : msgs.length;

      const parentItem = toWebmailItem(root);
      parentItem.threadCount = totalCount;
      parentItem.isUnread = msgs.some((m) => !m.flags?.includes("\\Seen"));
      parentItem.threadGroupKey = groupKey;
      parentItem.isThreadExpanded = isExpanded;
      parentItem.childUids = children.map((c) => c.uid);

      // Senders summary
      const uniqueSenders = Array.from(
        new Set(
          sorted
            .map((s) => s.from?.[0]?.name || s.from?.[0]?.email?.split("@")[0])
            .filter(Boolean),
        ),
      );
      parentItem.sender = `${uniqueSenders.join(", ")} (${totalCount})`;

      const rows: WebmailItem[] = [parentItem];
      if (isExpanded) {
        // Spec: children under the parent, oldest → newest (exclude the
        // representative which is the newest message).
        children.reverse().forEach((child, index) => {
          const item = toWebmailItem(child, true);
          if (index === children.length - 1) item.isLastThreadChild = true;
          rows.push(item);
        });
      }
      const minOrder = Math.min(
        ...msgs.map((m) => indexOfMsg.get(m) ?? Number.MAX_SAFE_INTEGER),
      );
      entries.push({
        order: minOrder,
        rows,
      });
    }

    // Process standalones
    for (const msg of standalones) {
      entries.push({
        order: indexOfMsg.get(msg) ?? Number.MAX_SAFE_INTEGER,
        rows: [toWebmailItem(msg)],
      });
    }

    entries.sort((a, b) => a.order - b.order);

    const result: WebmailItem[] = [];
    for (const entry of entries) {
      result.push(...entry.rows);
    }
    return result;
  }, [
    messages,
    knownFolderEnc,
    unknownProvenanceIsStandalone,
    followServerOrder,
    serverRows,
    expandedThreadIds,
  ]);

  return {
    items,
    expandedThreadIds,
    toggleThreadExpand,
  };
}
