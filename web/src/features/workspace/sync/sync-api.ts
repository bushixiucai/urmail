import { mailboxRequest } from "@/features/webmail/mailbox-api";
import { sha256Hex } from "./sha256";
import type {
  SyncAck,
  SyncBatchPreviewResponse,
  SyncBlock,
  SyncConsent,
  SyncIssueAction,
  SyncIssueKind,
  SyncIssuesResponse,
  SyncPatchBody,
  SyncPreviewRequest,
  SyncPreviewResponse,
} from "./sync-types";

/** 成员链路 / 同步问题 / 撤销接口前缀（C.0.4·A）。 */
export const syncWorkspacePath = "/api/v1/workspace";
/** 调度确认接口前缀（C.0.4·B）。 */
export const syncCalendarPath = "/api/v1/mailbox/calendars";
/** 请求头：服务端强制的二次确认令牌。 */
export const SYNC_CONFIRM_HEADER = "X-Urmail-Sync-Confirm";
/** 请求头：通讯录批量闸成员确认标记。 */
export const SYNC_BATCH_CONFIRM_HEADER = "X-UrMail-Batch-Confirm";

/**
 * 同意文本版本。同意对话框里的五条说明各对应一个稳定 id；摘要对「版本 + id 列表」计算，
 * 与界面语言无关，服务端据此记录「用户同意的是哪一版说明」。
 */
export const SYNC_CONSENT_VERSION = "m5-v1";
export const SYNC_CONSENT_ITEMS = [
  "scope",
  "delete_default",
  "undo_10m",
  "trash_30d",
  "notify_attendees",
] as const;

export function buildSyncConsent(): SyncConsent {
  return {
    version: SYNC_CONSENT_VERSION,
    sha256: sha256Hex(
      `urmail.sync.consent:${SYNC_CONSENT_VERSION}:${SYNC_CONSENT_ITEMS.join(",")}`,
    ),
  };
}

// ---------------------------------------------------------------------------
// 链路
// ---------------------------------------------------------------------------

export function patchSourceSync(id: number, body: SyncPatchBody) {
  return mailboxRequest<SyncBlock>(
    `${syncWorkspacePath}/dav-sources/${id}/sync`,
    { method: "PATCH", body },
  );
}

export function runSourceSync(id: number) {
  return mailboxRequest<unknown>(
    `${syncWorkspacePath}/dav-sources/${id}/sync/run`,
    { method: "POST" },
  );
}

export function pauseSourceSync(id: number) {
  return mailboxRequest<unknown>(
    `${syncWorkspacePath}/dav-sources/${id}/sync/pause`,
    { method: "POST" },
  );
}

export function resumeSourceSync(id: number) {
  return mailboxRequest<unknown>(
    `${syncWorkspacePath}/dav-sources/${id}/sync/resume`,
    { method: "POST" },
  );
}

// ---------------------------------------------------------------------------
// 同步问题与撤销
// ---------------------------------------------------------------------------

export function syncIssuesKey(scope: string, kind: SyncIssueKind) {
  return ["workspace-sync-issues", scope, kind] as const;
}

export function listSyncIssues(
  kind: SyncIssueKind,
  opts: { sourceId?: number; signal?: AbortSignal } = {},
) {
  const params = new URLSearchParams({ kind });
  if (opts.sourceId) params.set("source_id", String(opts.sourceId));
  return mailboxRequest<SyncIssuesResponse>(
    `${syncWorkspacePath}/sync/issues?${params}`,
    { signal: opts.signal },
  );
}

export function actOnSyncIssue(
  id: string,
  action: SyncIssueAction,
  body?: { batch_ids?: string[]; reauth_password?: string },
) {
  return mailboxRequest<{ ok: boolean }>(
    `${syncWorkspacePath}/sync/issues/${encodeURIComponent(id)}/${action}`,
    { method: "POST", ...(body ? { body } : {}) },
  );
}

export function undoOutbox(id: number) {
  return mailboxRequest<{ undone: boolean }>(
    `${syncWorkspacePath}/sync/outbox/${id}/undo`,
    { method: "POST" },
  );
}

export function releaseUserReviewOutbox(id: number) {
  return mailboxRequest<{ released: boolean }>(
    `${syncWorkspacePath}/sync/outbox/${id}/release`,
    { method: "POST" },
  );
}

export function keepUpstreamOutbox(id: number) {
  return mailboxRequest<{ kept_upstream: boolean }>(
    `${syncWorkspacePath}/sync/outbox/${id}/keep-upstream`,
    { method: "POST" },
  );
}

// ---------------------------------------------------------------------------
// 调度确认：预览 → 令牌 → 落地（令牌只经请求头传输，且只出现一次）
// ---------------------------------------------------------------------------

export function syncPreview(
  request: Extract<SyncPreviewRequest, { kind: "event" | "create" }>,
  signal?: AbortSignal,
): Promise<SyncPreviewResponse> {
  const path =
    request.kind === "create"
      ? `${syncCalendarPath}/events/sync-preview`
      : `${syncCalendarPath}/events/${request.id}/sync-preview`;
  return mailboxRequest<SyncPreviewResponse>(path, {
    method: "POST",
    body: request.body,
    signal,
  });
}

export function syncBatchPreview(
  body: Extract<SyncPreviewRequest, { kind: "batch" }>["body"],
  signal?: AbortSignal,
): Promise<SyncBatchPreviewResponse> {
  return mailboxRequest<SyncBatchPreviewResponse>(
    `${syncCalendarPath}/events/batch-sync-preview`,
    { method: "POST", body, signal },
  );
}

/** 落地请求要附带的令牌与确认项。令牌永远不写入 URL / 日志 / 状态持久化。 */
export interface SyncGrant {
  token: string;
  ack?: SyncAck;
}

export function grantHeaders(grant?: SyncGrant): Record<string, string> {
  return grant ? { [SYNC_CONFIRM_HEADER]: grant.token } : {};
}

/** 把 `sync_ack` 并入请求体（无令牌时原样返回）。 */
export function withSyncAck<T extends object>(
  body: T,
  grant?: SyncGrant,
): T | (T & { sync_ack: SyncAck }) {
  if (!grant?.ack) return body;
  return { ...body, sync_ack: grant.ack };
}

export function resendNotification(ledgerId: number, grant: SyncGrant) {
  return mailboxRequest<{ ok?: boolean; notification?: unknown }>(
    `${syncWorkspacePath}/sync/notifications/${ledgerId}/resend`,
    {
      method: "POST",
      body: withSyncAck({}, grant),
      headers: grantHeaders(grant),
    },
  );
}

export function putEventLocalNote(eventId: number, note: string) {
  return mailboxRequest<unknown>(
    `${syncCalendarPath}/events/${eventId}/local-note`,
    { method: "PUT", body: { note } },
  );
}

export function deleteEventLocalNote(eventId: number) {
  return mailboxRequest<void>(
    `${syncCalendarPath}/events/${eventId}/local-note`,
    { method: "DELETE" },
  );
}
