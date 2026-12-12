/**
 * M5 可写来源与同步：前端类型（严格对应设计文档附录 C.0.4 的冻结契约）。
 * 前端只做展示与令牌传递；是否需要确认、能否写回一律以服务端响应为准。
 */

export type SyncDirection = "pull" | "push" | "both";
export type SyncConflictPolicy = "lww" | "remote_wins" | "local_wins";
export type SyncDeletePolicy = "propagate" | "local_only";
export type SyncState =
  | "initial_sync"
  | "active"
  | "degraded"
  | "needs_attention"
  | "paused"
  | "suspended";

/** 写回被拒的稳定原因（C.0.4·A `writable_blocked_reason`）。 */
export type WritableBlockedReason =
  | "INSTANCE"
  | "TENANT"
  | "SCOPE"
  | "CONSENT"
  | "SOURCE_READ_ONLY"
  | "HOST_NOT_ALLOWED"
  | "CONTACTS_DISABLED"
  | "";

export interface SyncCounts {
  pending: number;
  failed: number;
  held: number;
  conflicts: number;
}

export interface SyncCapabilities {
  can_write?: boolean;
  scheduling?: {
    /** 上游调度能力标识（字符串，如 none / caldav-sched / ...）；仅展示。 */
    upstream?: string;
    locked?: boolean;
    unverified?: boolean;
  };
}

/** `GET /workspace/dav-sources` 每个来源追加的 `sync` 块。 */
export interface SyncBlock {
  direction: SyncDirection;
  conflict_policy: SyncConflictPolicy;
  delete_policy: SyncDeletePolicy;
  state: SyncState;
  /** 稳定原因码（如 AUTH_FAILED、RESTORE_RECONCILE、MASS_DELETE_HOLD）。 */
  state_reason?: string;
  topology?: string;
  last_pull_at?: string;
  last_push_at?: string;
  counts?: Partial<SyncCounts>;
  capabilities?: SyncCapabilities;
  writable_blocked_reason?: WritableBlockedReason | string;
}

export interface SyncConsent {
  version: string;
  sha256: string;
}

export interface SyncPatchBody {
  direction?: SyncDirection;
  conflict_policy?: SyncConflictPolicy;
  delete_policy?: SyncDeletePolicy;
  consent?: SyncConsent;
}

// ---------------------------------------------------------------------------
// 同步问题（失败 / 冲突 / 待确认删除）
// ---------------------------------------------------------------------------

export type SyncIssueKind = "failed" | "conflict" | "held";
export type SyncIssueAction =
  "retry" | "discard" | "restore" | "confirm" | "dismiss";

export interface SyncIssue {
  /** 不透明字符串：`o<outbox id>` / `c<conflict id>` / `l<ledger id>` / `q<quarantine mapping id>`（后端实现，非整数）。 */
  id: string;
  kind: SyncIssueKind;
  source_id: number;
  local_id?: number;
  /** 条目标题：用户内容，必须按文本渲染。 */
  title?: string;
  reason: string;
  detected_at: string;
  expires_at?: string;
}

export interface SyncIssuesResponse {
  items: SyncIssue[];
  next_cursor?: string;
}

// ---------------------------------------------------------------------------
// 调度确认（C.0.4·B）
// ---------------------------------------------------------------------------

export type SyncOp = "create" | "update" | "delete" | "rsvp" | "resend";
export type SyncScope = "this" | "all" | "thisandfuture";
export type SyncAckFlag =
  "external" | "retyped_count" | "no_notification" | "unverified" | "reauth";
export type SyncSenderKind = "source" | "mailbox" | "nobody";
export type SyncRecipientOrigin = "existing" | "added" | "removed";
export type SyncRecipientMethod = "REQUEST" | "UPDATE" | "CANCEL" | "REPLY";

export interface SyncRecipient {
  /** 外部输入的邮箱地址：必须按文本渲染。 */
  address: string;
  external?: boolean;
  cold?: boolean;
  origin?: SyncRecipientOrigin;
  method?: SyncRecipientMethod;
}

export interface SyncChange {
  field: string;
  from?: string;
  to?: string;
}

export interface SyncPlan {
  required: boolean;
  class?: string;
  mode?: "server" | "client" | "none";
  sender?: { kind: SyncSenderKind; label?: string };
  significant?: boolean;
  scope?: SyncScope;
  affected_instances?: number;
  existing_overrides?: number;
  messages_per_recipient?: number;
  recipients?: SyncRecipient[];
  recipient_count?: number;
  changes?: SyncChange[];
  required_ack?: SyncAckFlag[];
  undo_window_seconds?: number;
  limits?: { daily_remaining?: number; cold_remaining?: number };
  warnings?: string[];
}

export interface SyncConfirmToken {
  token: string;
  batch_id?: string;
  expires_at?: string;
  earliest_consume_at?: string;
}

export interface SyncPreviewResponse {
  plan: SyncPlan;
  confirm?: SyncConfirmToken;
}

export interface SyncBatchPreviewResponse {
  plans: SyncPlan[];
  total_recipients?: number;
  confirm?: SyncConfirmToken;
}

export interface SyncAck {
  flags: SyncAckFlag[];
  typed_count?: number;
  reauth_password?: string;
}

/** 写入响应里的 `notification` 块（落地端点追加）。 */
export interface SyncNotification {
  status: "scheduled" | "none" | string;
  mode?: "server" | "client" | "none";
  recipient_count?: number;
  outbox_id?: number;
  undo_until?: string;
  /** 前端合成：删除响应只带撤销入口、没有通知块时为 `undo_only`。 */
  kind?: "undo_only";
}

export interface SyncPreviewChanges {
  [field: string]: unknown;
}

export interface SyncPreviewBody {
  op: Exclude<SyncOp, "create">;
  version?: number;
  scope?: SyncScope;
  recurrence_id?: string;
  changes?: SyncPreviewChanges;
  partstat?: "accepted" | "declined" | "tentative";
  ledger_id?: number;
}

export type SyncPreviewRequest =
  | { kind: "event"; id: number; body: SyncPreviewBody }
  | {
      kind: "create";
      body: { op: "create"; calendar_id: number; event: unknown };
    }
  | {
      kind: "batch";
      body: {
        items: Array<{
          id: number;
          version: number;
          op: SyncOp;
          scope?: SyncScope;
          recurrence_id?: string;
          changes?: SyncPreviewChanges;
        }>;
      };
    };

// ---------------------------------------------------------------------------
// 回收站（C.0.4·C）
// ---------------------------------------------------------------------------

export type TrashKind = "event" | "contact";

export interface TrashItem {
  id: number;
  kind: TrashKind;
  title: string;
  collection_name?: string;
  source_name?: string;
  deleted_at: string;
  purge_after: string;
  days_left: number;
  trashed_by?: string;
}

export interface TrashListResponse {
  items: TrashItem[];
  next_cursor?: string;
}

export interface TrashRestoreResult {
  restored: boolean;
  id: number;
  recreated_upstream?: boolean;
  copied_to_default?: boolean;
  relocated_to_default?: boolean;
}
