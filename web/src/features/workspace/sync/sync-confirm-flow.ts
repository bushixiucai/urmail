import { ApiRequestError } from "@/lib/api/client";
import { syncBatchPreview, syncPreview, type SyncGrant } from "./sync-api";
import type {
  SyncAckFlag,
  SyncNotification,
  SyncPlan,
  SyncPreviewRequest,
  SyncPreviewResponse,
  SyncRecipient,
} from "./sync-types";

/**
 * 调度确认编排（设计 §15.2.4，Q1=C）。
 *
 * 前端的职责只有三件：把「服务端要求确认」时的预览展示给用户、把令牌放进请求头、在令牌失效时重新预览。
 * 「是否需要确认」「需要哪些确认项」「令牌是否有效」一律由服务端决定；前端既不跳过也不替代服务端校验。
 */

/** 用户在确认对话框里点了取消。调用方应当静默放弃本次编辑（不报错）。 */
export class SyncConfirmCancelledError extends Error {
  constructor() {
    super("sync confirmation cancelled");
    this.name = "SyncConfirmCancelledError";
  }
}

export function isSyncConfirmCancelled(err: unknown): boolean {
  return err instanceof SyncConfirmCancelledError;
}

export function apiErrorCode(err: unknown): string | undefined {
  return err instanceof ApiRequestError ? err.code : undefined;
}

/** 提取 `details.required_ack`（SYNC_CONFIRM_ACK_REQUIRED 携带）。 */
export function requiredAckFromError(err: unknown): SyncAckFlag[] | undefined {
  if (!(err instanceof ApiRequestError)) return undefined;
  const details = err.details;
  if (typeof details !== "object" || details === null) return undefined;
  const raw = (details as { required_ack?: unknown }).required_ack;
  if (!Array.isArray(raw)) return undefined;
  return raw.filter((v): v is SyncAckFlag => typeof v === "string");
}

/** 提取 `details.lock_reason`（SYNC_ITEM_LOCKED 携带）。 */
export function lockReasonFromError(err: unknown): string | undefined {
  if (!(err instanceof ApiRequestError)) return undefined;
  const details = err.details;
  if (typeof details !== "object" || details === null) return undefined;
  const raw = (details as { lock_reason?: unknown }).lock_reason;
  return typeof raw === "string" && raw ? raw : undefined;
}

export interface ConfirmSessionRequest<T> {
  initial: SyncPreviewResponse;
  /** 令牌失效（STALE / EXPIRED / USED）后重新预览。 */
  refresh: () => Promise<SyncPreviewResponse>;
  /** 带令牌与确认项落地；失败时抛出原始 ApiRequestError，由对话框按错误码处理。 */
  submit: (grant: SyncGrant) => Promise<T>;
}

export interface SyncConfirmHost {
  confirm<T>(request: ConfirmSessionRequest<T>): Promise<T>;
  applied(notification: SyncNotification | undefined): void;
}

/**
 * 宿主栈：App 级的全局宿主常驻，页面里按需再挂载的局部宿主（如问题面板的独立测试挂载）压在其上；
 * 局部宿主卸载后自动回到下面一个，不会把全局宿主一并注销。
 */
const hosts: SyncConfirmHost[] = [];
let host: SyncConfirmHost | null = null;

function syncActiveHost() {
  host = hosts.length > 0 ? hosts[hosts.length - 1] : null;
}

/** Provider 挂载时登记；返回注销函数。同一时刻最近登记且仍在挂载的宿主生效。 */
export function registerSyncConfirmHost(next: SyncConfirmHost): () => void {
  hosts.push(next);
  syncActiveHost();
  return () => {
    const i = hosts.lastIndexOf(next);
    if (i >= 0) hosts.splice(i, 1);
    syncActiveHost();
  };
}

export function hasSyncConfirmHost(): boolean {
  return host !== null;
}

/**
 * 不需要确认流程的写入（如联系人删除）在成功后调用：若响应带撤销入口就登记撤销条。
 * 没有宿主（例如未挂载 Provider 的页面）时静默忽略。
 */
export function announceSyncApplied(result: unknown): void {
  host?.applied(extractNotification(result));
}

export function extractNotification(
  result: unknown,
): SyncNotification | undefined {
  if (typeof result !== "object" || result === null) return undefined;
  const body = result as {
    notification?: unknown;
    outbox_id?: unknown;
    undo_until?: unknown;
  };
  // 删除响应把撤销入口放在顶层（outbox_id / undo_until）；有 notification 块时并入其中，没有时合成一个无收件人的条目。
  const topOutbox =
    typeof body.outbox_id === "number" && body.outbox_id > 0
      ? body.outbox_id
      : undefined;
  const topUntil =
    typeof body.undo_until === "string" && body.undo_until
      ? body.undo_until
      : undefined;
  const n = body.notification;
  if (typeof n === "object" && n !== null) {
    const status = (n as { status?: unknown }).status;
    if (typeof status !== "string") return undefined;
    const base = n as SyncNotification;
    return {
      ...base,
      ...(base.outbox_id === undefined && topOutbox !== undefined
        ? { outbox_id: topOutbox }
        : {}),
      ...(base.undo_until === undefined && topUntil !== undefined
        ? { undo_until: topUntil }
        : {}),
    };
  }
  if (topOutbox !== undefined && topUntil !== undefined) {
    return {
      status: "scheduled",
      mode: "none",
      kind: "undo_only",
      recipient_count: 0,
      outbox_id: topOutbox,
      undo_until: topUntil,
    };
  }
  return undefined;
}

/** 把批量预览（plans[] + 一枚令牌）归一化成单个展示用计划。 */
export function normalizeBatchPreview(res: {
  plans: SyncPlan[];
  total_recipients?: number;
  confirm?: SyncPreviewResponse["confirm"];
}): SyncPreviewResponse {
  const seen = new Map<string, SyncRecipient>();
  const ack = new Set<SyncAckFlag>();
  const warnings = new Set<string>();
  let required = false;
  let significant = false;
  let messages = 1;
  let undoWindow: number | undefined;
  const changes: NonNullable<SyncPlan["changes"]> = [];
  for (const plan of res.plans) {
    required ||= plan.required;
    significant ||= plan.significant === true;
    messages = Math.max(messages, plan.messages_per_recipient ?? 1);
    if (plan.undo_window_seconds !== undefined) {
      undoWindow = Math.min(
        undoWindow ?? plan.undo_window_seconds,
        plan.undo_window_seconds,
      );
    }
    for (const r of plan.recipients ?? []) {
      const key = r.address.trim().toLowerCase();
      const prev = seen.get(key);
      seen.set(key, {
        ...r,
        external: Boolean(prev?.external || r.external),
        cold: Boolean(prev?.cold || r.cold),
      });
    }
    for (const f of plan.required_ack ?? []) ack.add(f);
    for (const w of plan.warnings ?? []) warnings.add(w);
    changes.push(...(plan.changes ?? []));
  }
  // 批量落地始终要求手工输入人数（设计 §15.2.4）。
  if (res.plans.length > 1) ack.add("retyped_count");
  const recipients = [...seen.values()];
  return {
    plan: {
      required,
      class: "batch",
      significant,
      recipients,
      recipient_count: res.total_recipients ?? recipients.length,
      messages_per_recipient: messages,
      changes,
      required_ack: [...ack],
      warnings: [...warnings],
      ...(undoWindow !== undefined ? { undo_window_seconds: undoWindow } : {}),
    },
    confirm: res.confirm,
  };
}

export interface RunWithSyncConfirmOptions<T> {
  /** 预览请求（与落地请求描述同一个编辑）。 */
  preview: SyncPreviewRequest;
  /** 落地：无令牌时直接写；有令牌时需带 `X-Urmail-Sync-Confirm` 与 `sync_ack`。 */
  apply: (grant?: SyncGrant) => Promise<T>;
  /**
   * `optimistic`（默认）：先直接落地；服务端以 428 `SYNC_CONFIRM_REQUIRED` 要求确认时再预览。
   * `preview`：始终先预览（重新发送通知这类必须带令牌的操作）。
   * 两种模式下是否弹出对话框都由服务端决定；落地由服务端 / 数据库守卫强制。
   */
  mode?: "optimistic" | "preview";
}

async function fetchPreview(
  request: SyncPreviewRequest,
): Promise<SyncPreviewResponse> {
  if (request.kind === "batch") {
    return normalizeBatchPreview(await syncBatchPreview(request.body));
  }
  return syncPreview(request);
}

export async function runWithSyncConfirm<T>(
  options: RunWithSyncConfirmOptions<T>,
): Promise<T> {
  const h = host;
  if (options.mode !== "preview") {
    try {
      const result = await options.apply(undefined);
      h?.applied(extractNotification(result));
      return result;
    } catch (err) {
      if (apiErrorCode(err) !== "SYNC_CONFIRM_REQUIRED" || !h) throw err;
    }
  }
  if (!h) {
    throw new Error("sync confirmation host is not mounted");
  }
  const initial = await fetchPreview(options.preview);
  if (!initial.plan.required || !initial.confirm) {
    // 服务端明确无需确认：直接落地，不带令牌。
    const result = await options.apply(undefined);
    h.applied(extractNotification(result));
    return result;
  }
  const result = await h.confirm<T>({
    initial,
    refresh: () => fetchPreview(options.preview),
    submit: (grant) => options.apply(grant),
  });
  h.applied(extractNotification(result));
  return result;
}
