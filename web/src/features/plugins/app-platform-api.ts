import { request } from "@/lib/api/client";
import { stepUpHeaders } from "./api";

/**
 * 控制台「应用扩展性」管理接口（M1-D）：应用服务主体授权、能力绑定、运行状态。
 * 写入 / 撤销一律带 Step-Up 令牌（首次不带，由后端 STEP_UP_REQUIRED 驱动二次验证）。
 */

// ---------------------------------------------------------------------------
// 应用服务主体授权（GET/PUT/DELETE /api/v1/plugins/{id}/service-grant）
// ---------------------------------------------------------------------------

export type ServiceGrantRangeKind =
  "all" | "domains" | "departments" | "groups";

export const SERVICE_GRANT_RANGE_KINDS: ServiceGrantRangeKind[] = [
  "all",
  "domains",
  "departments",
  "groups",
];

export interface ServiceGrantBody {
  range_kind: ServiceGrantRangeKind;
  domain_ids: number[];
  department_ids: number[];
  group_ids: number[];
  allowed_scopes: string[];
}

export interface ServiceGrant extends ServiceGrantBody {
  approved_by_user_id?: number;
  approved_at?: string;
}

const ORG_SCOPE_PREFIX = "app:workspace.";

/** 应用服务主体使用的组织级 scope（目录前缀 `app:workspace.`）。 */
export function isOrgScope(scope: string): boolean {
  return scope.startsWith(ORG_SCOPE_PREFIX);
}

/**
 * 组织级 scope 能跨邮箱读写组织数据，除组织目录只读外一律视为高风险
 * （与后端 workspace_scopes.go 的目录一致）。
 */
export function isHighRiskOrgScope(scope: string): boolean {
  return isOrgScope(scope) && scope !== "app:workspace.directory.read";
}

export async function getServiceGrant(
  pluginId: string,
): Promise<ServiceGrant | null> {
  const res = await request<{ grant?: ServiceGrant | null }>(
    `/api/v1/plugins/${encodeURIComponent(pluginId)}/service-grant`,
    { cache: "no-store" },
  );
  return res?.grant ?? null;
}

export async function putServiceGrant(
  pluginId: string,
  body: ServiceGrantBody,
  stepUpToken?: string,
): Promise<ServiceGrant | null> {
  const res = await request<{ grant?: ServiceGrant | null }>(
    `/api/v1/plugins/${encodeURIComponent(pluginId)}/service-grant`,
    { method: "PUT", ...stepUpHeaders(stepUpToken), body },
  );
  return res?.grant ?? null;
}

export async function deleteServiceGrant(
  pluginId: string,
  stepUpToken?: string,
): Promise<void> {
  await request(
    `/api/v1/plugins/${encodeURIComponent(pluginId)}/service-grant`,
    { method: "DELETE", ...stepUpHeaders(stepUpToken) },
  );
}

// ---------------------------------------------------------------------------
// 能力绑定（/api/open/v1/plugins/capability-bindings）
// ---------------------------------------------------------------------------

export type CapabilityBindingStatus = "approved" | "revoked";

export interface CapabilityBinding {
  id: number;
  caller_plugin_id: string;
  provider_plugin_id: string;
  capability: string;
  status: CapabilityBindingStatus | string;
  approved_by?: number | null;
  approved_at?: string;
  revoked_at?: string | null;
}

/** approved：已批准；unbound：有提供方但尚未批准；provider_missing：没有已安装的提供方。 */
export type CapabilityRequirementStatus =
  "approved" | "unbound" | "provider_missing";

export interface CapabilityRequirement {
  caller_plugin_id: string;
  capability: string;
  provider_plugin_id?: string;
  status: CapabilityRequirementStatus | string;
}

export interface CapabilityBindingsResponse {
  bindings: CapabilityBinding[];
  requirements: CapabilityRequirement[];
}

export async function listCapabilityBindings(): Promise<CapabilityBindingsResponse> {
  const res = await request<{
    bindings?: CapabilityBinding[];
    requirements?: CapabilityRequirement[];
  }>("/api/open/v1/plugins/capability-bindings", { cache: "no-store" });
  return {
    bindings: res?.bindings ?? [],
    requirements: res?.requirements ?? [],
  };
}

export async function approveCapabilityBinding(
  payload: {
    caller_plugin_id: string;
    provider_plugin_id: string;
    capability: string;
  },
  stepUpToken?: string,
): Promise<CapabilityBinding> {
  const res = await request<{ binding: CapabilityBinding }>(
    "/api/open/v1/plugins/capability-bindings",
    { method: "POST", ...stepUpHeaders(stepUpToken), body: payload },
  );
  return res.binding;
}

export async function revokeCapabilityBinding(
  id: number,
  stepUpToken?: string,
): Promise<CapabilityBinding> {
  const res = await request<{ binding: CapabilityBinding }>(
    `/api/open/v1/plugins/capability-bindings/${encodeURIComponent(String(id))}`,
    { method: "DELETE", ...stepUpHeaders(stepUpToken) },
  );
  return res.binding;
}

// ---------------------------------------------------------------------------
// 运行状态（GET /api/v1/plugins/{id}/runtime-stats，只读）
// ---------------------------------------------------------------------------

export interface RuntimeJobFailure {
  id: number;
  export: string;
  attempt: number;
  max_attempts: number;
  error_code?: string;
  finished_at?: string | null;
}

export interface RuntimeJobs {
  queued: number;
  running: number;
  failed: number;
  failed_24h: number;
  succeeded_24h: number;
  oldest_queued_at?: string | null;
  recent_failures: RuntimeJobFailure[];
}

export type RuntimeActivityKind =
  "capability_call" | "event_publish" | "event_deliver" | "job_run";

export interface RuntimeActivityRow {
  kind: RuntimeActivityKind | string;
  direction: "outgoing" | "incoming" | string;
  total: number;
  failed: number;
  avg_ms: number;
  last_at?: string | null;
  last_failed_at?: string | null;
}

export interface RuntimeStats {
  plugin_id: string;
  window_hours: number;
  generated_at: string;
  jobs: RuntimeJobs;
  activity: RuntimeActivityRow[];
}

export async function getRuntimeStats(pluginId: string): Promise<RuntimeStats> {
  return request<RuntimeStats>(
    `/api/v1/plugins/${encodeURIComponent(pluginId)}/runtime-stats`,
    { cache: "no-store" },
  );
}

// ---------------------------------------------------------------------------
// 集合管理（M1-E：GET/PUT/DELETE /api/v1/plugins/{id}/collections*）
// ---------------------------------------------------------------------------

export type CollectionAdminStatus = "active" | "readonly" | "retired";

/** 与后端 collections.AdminCollection 一致；只含计数、状态与配额，不含记录内容。 */
export interface CollectionAdminInfo {
  name: string;
  status: CollectionAdminStatus | string;
  read_only_reason?: string;
  schema_version: number;
  app_version?: string;
  visibility: string[];
  soft_delete_days: number;
  pending_fields: string[];
  record_count: number;
  byte_count: number;
  max_records: number;
  max_bytes: number;
  declared_max_records: number;
  declared_max_bytes: number;
  quota_overridden: boolean;
  updated_at?: string;
}

export interface CollectionsAdminResponse {
  plugin_id: string;
  installed: boolean;
  collections: CollectionAdminInfo[];
  totals: { collections: number; record_count: number; byte_count: number };
}

export interface CollectionPurgeResult {
  collections: number;
  records: number;
}

export async function listPluginCollections(
  pluginId: string,
): Promise<CollectionsAdminResponse> {
  const res = await request<Partial<CollectionsAdminResponse>>(
    `/api/v1/plugins/${encodeURIComponent(pluginId)}/collections`,
    { cache: "no-store" },
  );
  return {
    plugin_id: res?.plugin_id ?? pluginId,
    installed: res?.installed ?? true,
    collections: res?.collections ?? [],
    totals: res?.totals ?? { collections: 0, record_count: 0, byte_count: 0 },
  };
}

/** 覆盖集合配额；两个字段都必须给出，0 表示恢复清单声明值。超管 + Step-Up。 */
export async function putCollectionQuota(
  pluginId: string,
  collection: string,
  quota: { max_records: number; max_bytes: number },
  stepUpToken?: string,
): Promise<CollectionAdminInfo | null> {
  const res = await request<{ collection?: CollectionAdminInfo }>(
    `/api/v1/plugins/${encodeURIComponent(pluginId)}/collections/${encodeURIComponent(collection)}/quota`,
    { method: "PUT", ...stepUpHeaders(stepUpToken), body: quota },
  );
  return res?.collection ?? null;
}

/**
 * 清除集合数据：`collection` 为空时清除整个应用的集合数据。
 * `confirm` 必须等于应用 ID；应用仍启用时后端返回 409 COLLECTION_APP_ENABLED。
 */
export async function purgeCollectionData(
  pluginId: string,
  collection: string | null,
  confirm: string,
  stepUpToken?: string,
): Promise<CollectionPurgeResult | null> {
  const base = `/api/v1/plugins/${encodeURIComponent(pluginId)}`;
  const path = collection
    ? `${base}/collections/${encodeURIComponent(collection)}/data`
    : `${base}/data`;
  const res = await request<{ purged?: CollectionPurgeResult }>(
    `${path}?confirm=${encodeURIComponent(confirm)}`,
    { method: "DELETE", ...stepUpHeaders(stepUpToken) },
  );
  return res?.purged ?? null;
}
