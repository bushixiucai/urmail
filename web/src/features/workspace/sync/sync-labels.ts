import type { SyncState } from "./sync-types";

/**
 * 稳定码 → i18n key 的封闭映射。
 * 键以字面量出现在源码里（i18ncheck 据此判定「在用」），未知码回退到 `*.unknown`，永不渲染原始码。
 */

export const SYNC_STATE_KEYS: Record<SyncState | "readonly", string> = {
  initial_sync: "workspace.sync.state.initial_sync",
  active: "workspace.sync.state.active",
  degraded: "workspace.sync.state.degraded",
  needs_attention: "workspace.sync.state.needs_attention",
  paused: "workspace.sync.state.paused",
  suspended: "workspace.sync.state.suspended",
  readonly: "workspace.sync.state.readonly",
};

/** 链路状态 / 暂停 / 挂起的原因码（`state_reason`）。 */
export const SYNC_REASON_KEYS: Record<string, string> = {
  AUTH_FAILED: "workspace.sync.reason.AUTH_FAILED",
  RESTORE_RECONCILE: "workspace.sync.reason.RESTORE_RECONCILE",
  MASS_DELETE_HOLD: "workspace.sync.reason.MASS_DELETE_HOLD",
  REMOTE_MASS_DELETE: "workspace.sync.reason.REMOTE_MASS_DELETE",
  INCOMPLETE_LISTING: "workspace.sync.reason.INCOMPLETE_LISTING",
  CLOCK_ANOMALY: "workspace.sync.reason.CLOCK_ANOMALY",
  INSTANCE_DISABLED: "workspace.sync.reason.INSTANCE_DISABLED",
  POLICY_DISABLED: "workspace.sync.reason.POLICY_DISABLED",
  WRITE_SCOPE_REVOKED: "workspace.sync.reason.WRITE_SCOPE_REVOKED",
  GRANT_REVOKED: "workspace.sync.reason.GRANT_REVOKED",
  CONSENT_MISSING: "workspace.sync.reason.CONSENT_MISSING",
  WRITE_FORBIDDEN: "workspace.sync.reason.WRITE_FORBIDDEN",
  HOST_NOT_ALLOWED: "workspace.sync.reason.HOST_NOT_ALLOWED",
  CONTACTS_DISABLED: "workspace.sync.reason.CONTACTS_DISABLED",
  SOURCE_READ_ONLY: "workspace.sync.reason.SOURCE_READ_ONLY",
  SYNC_TOO_LARGE: "workspace.sync.reason.SYNC_TOO_LARGE",
  ADMIN_PAUSE: "workspace.sync.reason.ADMIN_PAUSE",
  USER_PAUSE: "workspace.sync.reason.USER_PAUSE",
  REDIRECT: "workspace.sync.reason.REDIRECT",
  TEMPORARY: "workspace.sync.reason.TEMPORARY",
  BREAKER_OPEN: "workspace.sync.reason.BREAKER_OPEN",
  SAFE_MODE: "workspace.sync.reason.SAFE_MODE",
  NO_ADAPTER: "workspace.sync.reason.NO_ADAPTER",
  SOURCE_FORBIDDEN: "workspace.sync.reason.SOURCE_FORBIDDEN",
  SCHED_REBASE: "workspace.sync.reason.SCHED_REBASE",
  SCHED_LOCKED: "workspace.sync.reason.SCHED_LOCKED",
  NOTIFY_BREAKER: "workspace.sync.reason.NOTIFY_BREAKER",
  DOUBLE_SEND_SUSPECTED: "workspace.sync.reason.DOUBLE_SEND_SUSPECTED",
  REJECTED: "workspace.sync.reason.REJECTED",
  PRECONDITION_FAILED: "workspace.sync.reason.PRECONDITION_FAILED",
  ADMIN: "workspace.sync.reason.ADMIN",
  NOTIFY_FAILED: "workspace.sync.reason.NOTIFY_FAILED",
  NOTIFY_UNCERTAIN: "workspace.sync.reason.NOTIFY_UNCERTAIN",
  UNPARSEABLE: "workspace.sync.reason.UNPARSEABLE",
  TOO_LARGE: "workspace.sync.reason.TOO_LARGE",
  APPLY_FAILED: "workspace.sync.reason.APPLY_FAILED",
  SCOPE_UNSUPPORTED: "workspace.sync.reason.SCOPE_UNSUPPORTED",
  SPLIT_PREREQ: "workspace.sync.reason.SPLIT_PREREQ",
  SPLIT_ORPHAN: "workspace.sync.reason.SPLIT_ORPHAN",
};
export const SYNC_REASON_UNKNOWN_KEY = "workspace.sync.reason.unknown";

export function syncReasonKey(code: string | undefined): string {
  return (code && SYNC_REASON_KEYS[code]) || SYNC_REASON_UNKNOWN_KEY;
}

/** 「需处理」引导：告诉成员下一步该做什么。 */
export const SYNC_HINT_KEYS: Record<string, string> = {
  AUTH_FAILED: "workspace.sync.hint.AUTH_FAILED",
  RESTORE_RECONCILE: "workspace.sync.hint.RESTORE_RECONCILE",
  MASS_DELETE_HOLD: "workspace.sync.hint.MASS_DELETE_HOLD",
  REMOTE_MASS_DELETE: "workspace.sync.hint.REMOTE_MASS_DELETE",
  INCOMPLETE_LISTING: "workspace.sync.hint.INCOMPLETE_LISTING",
  CLOCK_ANOMALY: "workspace.sync.hint.CLOCK_ANOMALY",
  REDIRECT: "workspace.sync.hint.REDIRECT",
  SYNC_TOO_LARGE: "workspace.sync.hint.SYNC_TOO_LARGE",
  UNPARSEABLE: "workspace.sync.hint.UNPARSEABLE",
  TOO_LARGE: "workspace.sync.hint.TOO_LARGE",
  APPLY_FAILED: "workspace.sync.hint.APPLY_FAILED",
  SCOPE_UNSUPPORTED: "workspace.sync.hint.SCOPE_UNSUPPORTED",
  SPLIT_PREREQ: "workspace.sync.hint.SPLIT_PREREQ",
  SPLIT_ORPHAN: "workspace.sync.hint.SPLIT_ORPHAN",
};
export const SYNC_HINT_DEFAULT_KEY = "workspace.sync.hint.default";

export function syncHintKey(code: string | undefined): string {
  return (code && SYNC_HINT_KEYS[code]) || SYNC_HINT_DEFAULT_KEY;
}

/** 写回被拒原因（四层 AND 的哪一层没满足 / 来源自身限制）。 */
export const BLOCKED_REASON_KEYS: Record<string, string> = {
  INSTANCE: "workspace.sync.blocked.INSTANCE",
  TENANT: "workspace.sync.blocked.TENANT",
  SCOPE: "workspace.sync.blocked.SCOPE",
  CONSENT: "workspace.sync.blocked.CONSENT",
  SOURCE_READ_ONLY: "workspace.sync.blocked.SOURCE_READ_ONLY",
  HOST_NOT_ALLOWED: "workspace.sync.blocked.HOST_NOT_ALLOWED",
  CONTACTS_DISABLED: "workspace.sync.blocked.CONTACTS_DISABLED",
};
export const BLOCKED_REASON_UNKNOWN_KEY = "workspace.sync.blocked.unknown";

export function blockedReasonKey(code: string): string {
  return BLOCKED_REASON_KEYS[code] ?? BLOCKED_REASON_UNKNOWN_KEY;
}

/** 条目锁定原因（`lock_reason`，§15.2.1 / §5.4）。 */
export const LOCK_REASON_KEYS: Record<string, string> = {
  FOREIGN: "workspace.sync.lock.FOREIGN",
  DELEGATED: "workspace.sync.lock.DELEGATED",
  RESOURCE_ATTENDEE: "workspace.sync.lock.RESOURCE_ATTENDEE",
  TOO_MANY_ATTENDEES: "workspace.sync.lock.TOO_MANY_ATTENDEES",
  TOO_MANY_OVERRIDES: "workspace.sync.lock.TOO_MANY_OVERRIDES",
  SCHED_DISABLED: "workspace.sync.lock.SCHED_DISABLED",
  SCHED_LOCKED: "workspace.sync.lock.SCHED_LOCKED",
  UNPATCHABLE: "workspace.sync.lock.UNPATCHABLE",
  ITEM_ACL: "workspace.sync.lock.ITEM_ACL",
  GROUP: "workspace.sync.lock.GROUP",
};
export const LOCK_REASON_UNKNOWN_KEY = "workspace.sync.lock.unknown";

export function lockReasonKey(code: string | undefined): string {
  return (code && LOCK_REASON_KEYS[code]) || LOCK_REASON_UNKNOWN_KEY;
}

/** 冲突版本区原因（`sync_conflicts.reason`）。 */
export const CONFLICT_REASON_KEYS: Record<string, string> = {
  lww_lost_local: "workspace.sync.conflict.lww_lost_local",
  lww_lost_remote: "workspace.sync.conflict.lww_lost_remote",
  remote_deleted_local_edit:
    "workspace.sync.conflict.remote_deleted_local_edit",
  local_deleted_remote_edit:
    "workspace.sync.conflict.local_deleted_remote_edit",
  orphaned_local_edit: "workspace.sync.conflict.orphaned_local_edit",
  push_rejected: "workspace.sync.conflict.push_rejected",
  ping_pong: "workspace.sync.conflict.ping_pong",
};

export function conflictReasonKey(code: string): string {
  return CONFLICT_REASON_KEYS[code] ?? SYNC_REASON_UNKNOWN_KEY;
}

/** 日历事件字段名（变更摘要）。未知字段按文本回显（已转义）。 */
export const CHANGE_FIELD_KEYS: Record<string, string> = {
  summary: "workspace.sync.field.summary",
  description: "workspace.sync.field.description",
  location: "workspace.sync.field.location",
  starts_at: "workspace.sync.field.starts_at",
  ends_at: "workspace.sync.field.ends_at",
  all_day: "workspace.sync.field.all_day",
  timezone: "workspace.sync.field.timezone",
  rrule: "workspace.sync.field.rrule",
  status: "workspace.sync.field.status",
  attendees: "workspace.sync.field.attendees",
  partstat: "workspace.sync.field.partstat",
  reminders: "workspace.sync.field.reminders",
};

export function changeFieldKey(field: string): string | undefined {
  return CHANGE_FIELD_KEYS[field];
}

/** 把任意用户 / 来源提供的字符串收敛为可安全展示的短文本（React 本身会转义，这里只限长并去控制字符）。 */
export function safeText(value: string | undefined | null, max = 200): string {
  if (!value) return "";
  // eslint-disable-next-line no-control-regex
  const CONTROL_CHARS = /[\u0000-\u001f\u007f\u202a-\u202e\u2066-\u2069]/g;
  const cleaned = value.replace(CONTROL_CHARS, " ");
  return cleaned.length > max ? cleaned.slice(0, max) + "…" : cleaned;
}

/** 日程在可写来源中的调度分类（`sync.class`）：用于预览里的来源徽标。 */
export const EVENT_CLASS_KEYS: Record<string, string> = {
  personal: "workspace.sync.event_class.personal",
  organizer: "workspace.sync.event_class.organizer",
  attendee: "workspace.sync.event_class.attendee",
  foreign: "workspace.sync.event_class.foreign",
};
export function eventClassKey(code: string | undefined): string | undefined {
  return code ? EVENT_CLASS_KEYS[code] : undefined;
}
