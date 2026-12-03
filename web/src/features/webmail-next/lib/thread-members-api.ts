// web/src/features/webmail-next/lib/thread-members-api.ts
import type { MessageSummary } from "@/features/webmail/mailbox-api";
import { mailboxRequest } from "@/features/webmail/mailbox-api";

/**
 * Cross-folder thread-members client (THREAD-MEMBERS-API-CONTRACT v1).
 * The endpoint is anchored on any known member (folder + uid); list rows
 * pass their root uid as {uid} since thread_id is the in-folder root.
 */

export const THREAD_LOAD_STEP = 20;

/** Server WeakAggregationThreshold (internal/webmail/threading.go): threads
 * above this size carry the weak_aggregation stamp — weakened "related
 * count" wording (contract §7-6) and no inline expansion; the pill stays
 * the reading-stack entry (Q4 giant-thread exemption, interview
 * 2026-11-26). */
export const THREAD_WEAK_AGGREGATION_THRESHOLD = 20;

/**
 * Stable member identity across folders: numeric uids are only unique per
 * folder (Sent 148 and INBOX 148 are different mails and may sit in the
 * SAME thread), so every stack key/ref/callback must carry folder+uid.
 */
export function threadMemberKey(m: {
  folder_enc?: string;
  uid: number;
}): string {
  return `${m.folder_enc ?? ""}:${m.uid}`;
}

export interface ThreadMemberSummary extends MessageSummary {
  /** Owning folder of this member (Sent members carry their own path). */
  folder: string;
  folder_enc: string;
  uid_validity: number;
}

export interface ThreadMembersResponse {
  /** In-folder root uid, same value space as the list's thread_id. */
  thread_id: number;
  conversation_id?: string;
  newest?: string;
  /** Full member count (incl. Sent, incl. unloaded pages). */
  total: number;
  /** Unread count across origin-folder members only (Sent always read). */
  unread_count: number;
  scope: "server" | "folder" | "bounded" | "indexed";
  /** date ascending (stack order) — the frontend must not re-sort. */
  messages: ThreadMemberSummary[];
  /** false → the summary bar is done (thread start reached). */
  has_more_older: boolean;
  /** Opaque keyset cursor for "load earlier": echo back as `before`. */
  oldest?: string;
  /** True when members newer than this window exist (deep anchor). */
  has_more_newer?: boolean;
  /** Count of unloaded newer members; "更早的" = total-loaded-newer_count. */
  newer_count?: number;
}

export interface FetchThreadMembersOptions {
  limit?: number;
  /** Window anchor: the selected member (kept inside the window). */
  anchorUid?: number;
  /** "Load earlier" cursor from a previous response's `oldest`. */
  before?: string;
  after?: string;
  conversationId?: string;
  uidValidity?: number;
  signal?: AbortSignal;
}

export async function fetchThreadMembers(
  originFolderEnc: string,
  originUid: number,
  options: FetchThreadMembersOptions = {},
): Promise<ThreadMembersResponse> {
  const {
    limit,
    anchorUid,
    before,
    after,
    conversationId,
    uidValidity,
    signal,
  } = options;
  const params = new URLSearchParams();
  if (limit != null) params.set("limit", String(limit));
  if (anchorUid != null) params.set("anchor_uid", String(anchorUid));
  if (before) params.set("before", before);
  if (after) params.set("after", after);
  if (conversationId) params.set("conversation_id", conversationId);
  if (uidValidity) params.set("uid_validity", String(uidValidity));
  const qs = params.toString();
  const page = await mailboxRequest<ThreadMembersResponse>(
    `/api/v1/mailbox/folders/${encodeURIComponent(originFolderEnc)}/messages/${originUid}/thread${qs ? `?${qs}` : ""}`,
    { signal },
  );
  if (!Array.isArray(page?.messages) || page.messages.some((m) => !m?.uid)) {
    throw new Error("Invalid thread member response");
  }
  if (
    conversationId &&
    (!page.conversation_id ||
      page.messages.some(
        (member) => !member.folder_enc || !member.uid_validity,
      ))
  ) {
    throw new Error("Missing indexed conversation provenance");
  }
  return page;
}
