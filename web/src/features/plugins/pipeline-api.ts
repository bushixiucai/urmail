import { request, getCSRFToken, getSessionToken } from "@/lib/api/client";
import { ApiRequestError, parseApiErrorPayload } from "@/lib/api/client";
import { stepUpHeaders } from "./api";

/**
 * 邮件管线（M4）控制台接口：应用「邮件管线」面板与归档导出。
 * 设置写入 / 死信重放仅超级管理员（Step-Up）；归档导出需要系统管理权限（Step-Up）。
 */

export type PipelineStage =
  | "after_store"
  | "rule_ext"
  | "compose_template"
  | "attachment_scan"
  | "archive_export";

export const PIPELINE_STAGES: PipelineStage[] = [
  "after_store",
  "rule_ext",
  "compose_template",
  "attachment_scan",
  "archive_export",
];

export type ScanFailMode = "open" | "closed";

export interface PipelineSettings {
  plugin_id: string;
  stages: PipelineStage[];
  timeout_ms: number;
  scan_fail_mode: ScanFailMode;
  content_granted: boolean;
  max_per_minute: number;
  daily_budget: number;
  updated_by?: string;
  updated_at?: string;
}

export interface PipelineStats {
  after_store_delivered: number;
  after_store_pending: number;
  after_store_dead: number;
  rule_actions_applied: number;
  rule_actions_failed: number;
  scan_findings: number;
  scan_quarantined: number;
  exports_succeeded: number;
  exports_failed: number;
}

export interface PipelineView {
  plugin_id: string;
  declared_stages: PipelineStage[];
  settings: PipelineSettings;
  stats: PipelineStats;
  scopes: { content_approved: boolean };
}

export type PipelineSettingsBody = Omit<
  PipelineSettings,
  "plugin_id" | "updated_by" | "updated_at"
>;

export interface ScanFinding {
  id: number;
  mailbox_id: number;
  filename: string;
  sha256: string;
  verdict: string;
  reason: string;
  action: string;
  created_at: string;
}

const base = (pluginId: string) =>
  `/api/v1/plugins/${encodeURIComponent(pluginId)}/pipeline`;

export function getPipeline(pluginId: string): Promise<PipelineView> {
  return request<PipelineView>(base(pluginId), { cache: "no-store" });
}

export async function putPipeline(
  pluginId: string,
  body: PipelineSettingsBody,
  stepUpToken?: string,
): Promise<PipelineSettings> {
  const res = await request<{ settings: PipelineSettings }>(base(pluginId), {
    method: "PUT",
    ...stepUpHeaders(stepUpToken),
    body,
  });
  return res.settings;
}

export async function requeuePipelineDead(
  pluginId: string,
  stepUpToken?: string,
): Promise<number> {
  const res = await request<{ requeued: number }>(`${base(pluginId)}/requeue`, {
    method: "POST",
    ...stepUpHeaders(stepUpToken),
    body: {},
  });
  return res.requeued;
}

export async function listScanFindings(
  pluginId: string,
): Promise<ScanFinding[]> {
  const res = await request<{ findings?: ScanFinding[] }>(
    `${base(pluginId)}/findings`,
    { cache: "no-store" },
  );
  return res?.findings ?? [];
}

// ---------------------------------------------------------------------------
// 归档导出
// ---------------------------------------------------------------------------

export interface ExportTarget {
  plugin_id: string;
  plugin_name: string;
  target: string;
  label_key: string;
  formats: string[];
  include_attachments: boolean;
  content_granted: boolean;
}

export type ExportStatus =
  "queued" | "running" | "succeeded" | "failed" | "canceled" | "expired";

export interface ArchiveExport {
  id: number;
  plugin_id: string;
  target: string;
  format: string;
  requested_by: string;
  mailbox_ids: number[];
  folder: string;
  from?: string;
  to?: string;
  include_attachments: boolean;
  max_messages: number;
  status: ExportStatus;
  message_count: number;
  artifact_name?: string;
  artifact_size?: number;
  reference?: string;
  expires_at?: string;
  error_code?: string;
  created_at: string;
  finished_at?: string;
}

export interface ExportRequestBody {
  plugin_id: string;
  target: string;
  format: string;
  mailbox_ids: number[];
  folder?: string;
  from?: string;
  to?: string;
  include_attachments: boolean;
  max_messages: number;
}

export async function listExportTargets(): Promise<ExportTarget[]> {
  const res = await request<{ targets?: ExportTarget[] }>(
    "/api/v1/archive-exports/targets",
    { cache: "no-store" },
  );
  return res?.targets ?? [];
}

export async function listArchiveExports(): Promise<ArchiveExport[]> {
  const res = await request<{ exports?: ArchiveExport[] }>(
    "/api/v1/archive-exports",
    { cache: "no-store" },
  );
  return res?.exports ?? [];
}

export async function createArchiveExport(
  body: ExportRequestBody,
  stepUpToken?: string,
): Promise<ArchiveExport> {
  const res = await request<{ export: ArchiveExport }>(
    "/api/v1/archive-exports",
    { method: "POST", ...stepUpHeaders(stepUpToken), body },
  );
  return res.export;
}

export async function cancelArchiveExport(
  id: number,
  stepUpToken?: string,
): Promise<void> {
  await request(`/api/v1/archive-exports/${id}`, {
    method: "DELETE",
    ...stepUpHeaders(stepUpToken),
  });
}

/** 下载产物（POST：状态变更类请求会被审计并受 CSRF 保护）。返回文件名与字节。 */
export async function downloadArchiveExport(
  id: number,
  stepUpToken?: string,
): Promise<{ filename: string; blob: Blob }> {
  const headers: Record<string, string> = {
    Accept: "application/octet-stream",
  };
  const token = getSessionToken();
  if (token) headers.Authorization = `Bearer ${token}`;
  const csrf = getCSRFToken();
  if (csrf) headers["X-CSRF-Token"] = csrf;
  if (stepUpToken) headers["X-UrMail-Step-Up"] = stepUpToken;
  const response = await fetch(`/api/v1/archive-exports/${id}/download`, {
    method: "POST",
    headers,
    credentials: "include",
  });
  if (!response.ok) {
    const parsed = parseApiErrorPayload(
      await response.json().catch(() => null),
    );
    throw new ApiRequestError(
      response.status,
      parsed ?? { error: { code: "INTERNAL_ERROR" } },
    );
  }
  const disposition = response.headers.get("Content-Disposition") ?? "";
  const match = /filename="([^"]+)"/.exec(disposition);
  return {
    filename: match?.[1] ?? `export-${id}.bin`,
    blob: await response.blob(),
  };
}
