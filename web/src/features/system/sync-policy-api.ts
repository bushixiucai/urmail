import { request } from "@/lib/api/client";
import { stepUpHeaders } from "@/features/plugins/api";

/**
 * M5 可写来源同步 · 控制台（管理员）接口。
 * 写入 / 暂停 / 挂起 / 解锁一律走 Step-Up（首次不带令牌，由后端 STEP_UP_REQUIRED 驱动二次验证）。
 */

const base = "/api/v1/console/workspace-sync";

// ---------------------------------------------------------------------------
// 租户策略（GET|PUT /console/workspace-sync/policy）
// ---------------------------------------------------------------------------

export interface SyncPolicy {
  writable_enabled: boolean;
  direct_dav_writable: "off" | "allowlist" | string;
  direct_dav_hosts: string[];
  max_items_per_link: number;
  max_pending_per_link: number;
  mass_delete_percent: number;
  mass_delete_floor: number;
  daily_delete_cap: number;
  delete_grace_seconds: number;
  poll_interval_seconds: number;
  scheduling_edit_enabled: boolean;
  notify_grace_seconds: number;
  notify_daily_recipients_mailbox: number;
  notify_daily_recipients_tenant: number;
  notify_cold_recipients_daily: number;
  notify_burst_recipients_10m: number;
  notify_breaker_recipients_1h: number;
  notify_batch_max_events: number;
}

export type SyncPolicyNumberField = {
  [K in keyof SyncPolicy]: SyncPolicy[K] extends number ? K : never;
}[keyof SyncPolicy];

/** 数值型字段的硬上下限（与迁移 0265 的 CHECK 一致；越界时后端回 INVALID_PARAMS）。 */
export const SYNC_POLICY_BOUNDS: Record<
  SyncPolicyNumberField,
  { min: number; max: number }
> = {
  max_items_per_link: { min: 100, max: 50000 },
  max_pending_per_link: { min: 100, max: 50000 },
  mass_delete_percent: { min: 1, max: 100 },
  mass_delete_floor: { min: 1, max: 500 },
  daily_delete_cap: { min: 1, max: 500 },
  delete_grace_seconds: { min: 0, max: 3600 },
  poll_interval_seconds: { min: 60, max: 3600 },
  notify_grace_seconds: { min: 0, max: 900 },
  notify_daily_recipients_mailbox: { min: 1, max: 500 },
  notify_daily_recipients_tenant: { min: 1, max: 20000 },
  notify_cold_recipients_daily: { min: 0, max: 100 },
  notify_burst_recipients_10m: { min: 1, max: 200 },
  notify_breaker_recipients_1h: { min: 10, max: 1000 },
  notify_batch_max_events: { min: 1, max: 50 },
};

export function getSyncPolicy(): Promise<SyncPolicy> {
  return request<SyncPolicy>(`${base}/policy`, { cache: "no-store" });
}

/** 局部更新：只发送变更字段。 */
export function putSyncPolicy(
  patch: Partial<SyncPolicy>,
  stepUpToken?: string,
): Promise<SyncPolicy> {
  return request<SyncPolicy>(`${base}/policy`, {
    method: "PUT",
    ...stepUpHeaders(stepUpToken),
    body: patch,
  });
}

// ---------------------------------------------------------------------------
// 链路（脱敏列表 / 挂起 / 解除调度锁 / 暂停某应用的全部链路）
// ---------------------------------------------------------------------------

export interface AdminSyncLink {
  id: number;
  mailbox_id: number;
  kind: "calendar" | "contacts" | string;
  adapter: string;
  plugin_id?: string;
  direction: string;
  state: string;
  state_reason?: string;
  last_pull_at?: string;
  last_push_at?: string;
  counts?: {
    pending?: number;
    failed?: number;
    held?: number;
    conflicts?: number;
  };
  /** 链路调度锁：'' | NOTIFY_BREAKER | DOUBLE_SEND_SUSPECTED | ADMIN。非空才显示「解锁调度」。 */
  sched_lock?: string;
}

export async function listSyncLinks(): Promise<AdminSyncLink[]> {
  const res = await request<{ links?: AdminSyncLink[] }>(`${base}/links`, {
    cache: "no-store",
  });
  return res?.links ?? [];
}

export function suspendSyncLink(
  id: number,
  stepUpToken?: string,
): Promise<{ ok: boolean }> {
  return request(`${base}/links/${id}/suspend`, {
    method: "POST",
    ...stepUpHeaders(stepUpToken),
    body: {},
  });
}

export function unlockSchedulingLink(
  id: number,
  acknowledgeDoubleSend: boolean,
  stepUpToken?: string,
): Promise<{ unlocked: boolean }> {
  return request(`${base}/links/${id}/unlock-scheduling`, {
    method: "POST",
    ...stepUpHeaders(stepUpToken),
    body: acknowledgeDoubleSend ? { acknowledge_double_send: true } : {},
  });
}

export function pausePluginSync(
  pluginId: string,
  stepUpToken?: string,
): Promise<{ paused: number }> {
  return request(
    `/api/v1/console/plugins/${encodeURIComponent(pluginId)}/sync/pause`,
    { method: "POST", ...stepUpHeaders(stepUpToken), body: {} },
  );
}

// ---------------------------------------------------------------------------
// 熔断 / 死信诊断（GET /console/workspace-sync/diagnostics，plugins:read）与死信重放（超管 + Step-Up）
// ---------------------------------------------------------------------------

export interface SyncBreakerView {
  /** plugin = 按应用熔断；host = 按上游主机熔断。 */
  kind: "plugin" | "host" | string;
  /** 应用 ID 或上游主机名（外部输入，按文本渲染）。 */
  key: string;
  state: "closed" | "open" | "half_open" | string;
  links: number;
}

export interface SyncTrippedLink {
  id: number;
  mailbox_id: number;
  kind: string;
  state: string;
  state_reason?: string;
  failure_count: number;
  backoff_until?: string;
  hold_deletes: boolean;
  sched_lock: string;
  plugin_id?: string;
}

export interface SyncDeadLetter {
  id: number;
  link_id: number;
  mailbox_id: number;
  kind: string;
  op: string;
  attempts: number;
  error_code: string;
  first_enqueued_at: string;
  last_enqueued_at: string;
  /** false：涉及调度通知，只能由成员重新编辑后重发。 */
  replayable: boolean;
}

export interface SyncDiagnostics {
  breakers: SyncBreakerView[];
  tripped_links: SyncTrippedLink[];
  dead_letters: SyncDeadLetter[];
  dead_letter_total: number;
  next_cursor?: number;
}

export const SYNC_DIAGNOSTICS_PAGE = 50;

export function getSyncDiagnostics(
  opts: { pluginId?: string; cursor?: number; limit?: number } = {},
): Promise<SyncDiagnostics> {
  const params = new URLSearchParams();
  if (opts.pluginId) params.set("plugin_id", opts.pluginId);
  if (opts.cursor) params.set("cursor", String(opts.cursor));
  params.set("limit", String(opts.limit ?? SYNC_DIAGNOSTICS_PAGE));
  return request<SyncDiagnostics>(`${base}/diagnostics?${params}`, {
    cache: "no-store",
  });
}

export function replayDeadLetter(
  id: number,
  stepUpToken?: string,
): Promise<{ ok: boolean }> {
  return request(`${base}/dead-letters/${id}/replay`, {
    method: "POST",
    ...stepUpHeaders(stepUpToken),
    body: {},
  });
}

// ---------------------------------------------------------------------------
// 存量墓碑清理（回收站回填）：状态 + 暂停 / 继续 / 中止
// ---------------------------------------------------------------------------

export type TrashBackfillStage =
  "stamp" | "wait" | "purge" | "done" | "paused" | "aborted" | "";

export interface TrashBackfillTenant {
  tenant_id: number;
  visible: number;
  to_purge: number;
  mailboxes: number;
  earliest_purge?: string;
  latest_purge?: string;
}

export interface TrashBackfillStatus {
  started: boolean;
  stage: TrashBackfillStage | string;
  pause_reason?: string;
  resume_stage?: string;
  t0?: string;
  cutoff?: string;
  armed_at?: string;
  counts?: {
    stamped_visible?: number;
    stamped_expired?: number;
    purged?: number;
  };
  tenants?: TrashBackfillTenant[];
}

export type TrashBackfillAction = "pause" | "resume" | "abort";

export function getTrashBackfill(): Promise<TrashBackfillStatus> {
  return request<TrashBackfillStatus>(`${base}/trash-backfill`, {
    cache: "no-store",
  });
}

export function controlTrashBackfill(
  action: TrashBackfillAction,
  stepUpToken?: string,
): Promise<TrashBackfillStatus> {
  return request<TrashBackfillStatus>(`${base}/trash-backfill/${action}`, {
    method: "POST",
    ...stepUpHeaders(stepUpToken),
    body: {},
  });
}
