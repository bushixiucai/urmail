import { request } from "@/lib/api/client";
import { stepUpHeaders } from "./api";

/**
 * 应用「远程服务」（M3）控制台接口：端点 / 白名单 / 签名密钥 / 回调凭据 / 连通性测试 / 近 24 小时统计。
 *
 * 权限分层（后端强制，前端只做提示）：
 * - 读取与「收紧类」写操作（停用、删除白名单规则、撤销凭据、测试）：plugins:write；
 * - 「放宽类」写操作（改端点、启用、加白名单、轮换 / 撤销密钥、创建凭据）：超级管理员 + Step-Up。
 *   首次请求不带令牌，由后端 STEP_UP_REQUIRED 驱动二次验证（见 useStepUpRetry）。
 */

export type RemoteServiceStatusCode =
  "unsupported" | "disabled" | "unconfigured" | "enabled";

export type RemoteBreakerState = "closed" | "open" | "half_open" | "unknown";

export interface RemoteStats {
  calls: number;
  ok: number;
  errors: number;
  blocked: number;
  timeouts: number;
  breaker_rejects: number;
  avg_ms: number;
  max_ms: number;
  last_error?: string;
}

export interface RemoteLastTest {
  at: string;
  ok: boolean;
  status: string;
  ms: number;
}

export interface RemoteService {
  service_id: string;
  label_key?: string;
  protocol: string;
  protocol_supported: boolean;
  default_endpoint?: string;
  endpoint: string;
  endpoint_overridden: boolean;
  contracts: string[];
  tools: string[];
  enabled: boolean;
  status: RemoteServiceStatusCode;
  breaker: RemoteBreakerState;
  credential_epoch: number;
  last_test?: RemoteLastTest;
  stats_24h: RemoteStats;
}

export type RemoteKeyState = "active" | "retiring" | "revoked";

export interface RemoteKey {
  key_id: string;
  public_key: string;
  state: RemoteKeyState;
  retire_at?: string;
  revoked_at?: string;
  created_at: string;
}

export type RemoteAllowKind = "host" | "cidr";

export interface RemoteAllowEntry {
  id: number;
  plugin_id: string;
  kind: RemoteAllowKind;
  value: string;
  ports: number[];
  note?: string;
  created_at: string;
}

export interface RemoteOverview {
  plugin_id: string;
  official: boolean;
  services: RemoteService[];
  keys: RemoteKey[];
  allowlist: RemoteAllowEntry[];
}

export interface RemoteCredential {
  cred_id: string;
  service_id: string;
  label?: string;
  scopes: string[];
  expires_at: string;
  revoked_at?: string;
  created_at: string;
  last_used_at?: string;
}

export interface RemoteIssuedCredential extends RemoteCredential {
  /** 只在创建响应中出现一次。 */
  secret: string;
}

export interface RemoteTestResult {
  ok: boolean;
  status: string;
  ms: number;
}

export interface RemoteAllowBody {
  kind: RemoteAllowKind;
  value: string;
  ports: number[];
  note: string;
}

export interface RemoteCredentialBody {
  label: string;
  scopes: string[];
  ttl_days: number;
}

/** 清单是否声明了远程服务或 MCP 工具（决定是否展示「远程服务」面板）。 */
export function declaresRemote(manifest: unknown): boolean {
  const ext = (
    manifest as { providers?: { ext?: Record<string, unknown> } } | undefined
  )?.providers?.ext;
  return Boolean(ext && (ext["remote.service@1"] || ext["mcp.tool@1"]));
}

const base = (pluginId: string) =>
  `/api/v1/plugins/${encodeURIComponent(pluginId)}/remote`;

const svc = (pluginId: string, serviceId: string) =>
  `${base(pluginId)}/services/${encodeURIComponent(serviceId)}`;

export async function getRemoteOverview(
  pluginId: string,
): Promise<RemoteOverview> {
  const res = await request<RemoteOverview>(base(pluginId), {
    cache: "no-store",
  });
  return {
    ...res,
    services: res?.services ?? [],
    keys: res?.keys ?? [],
    allowlist: res?.allowlist ?? [],
  };
}

export async function putRemoteEndpoint(
  pluginId: string,
  serviceId: string,
  endpoint: string,
  stepUpToken?: string,
): Promise<RemoteService> {
  const res = await request<{ service: RemoteService }>(
    `${svc(pluginId, serviceId)}/endpoint`,
    { method: "PUT", ...stepUpHeaders(stepUpToken), body: { endpoint } },
  );
  return res.service;
}

export async function putRemoteEnabled(
  pluginId: string,
  serviceId: string,
  enabled: boolean,
  stepUpToken?: string,
): Promise<RemoteService> {
  const res = await request<{ service: RemoteService }>(
    `${svc(pluginId, serviceId)}/enabled`,
    { method: "PUT", ...stepUpHeaders(stepUpToken), body: { enabled } },
  );
  return res.service;
}

export async function testRemoteService(
  pluginId: string,
  serviceId: string,
): Promise<RemoteTestResult> {
  return request<RemoteTestResult>(`${svc(pluginId, serviceId)}/test`, {
    method: "POST",
  });
}

export async function listRemoteCredentials(
  pluginId: string,
  serviceId: string,
): Promise<RemoteCredential[]> {
  const res = await request<{ credentials?: RemoteCredential[] }>(
    `${svc(pluginId, serviceId)}/credentials`,
    { cache: "no-store" },
  );
  return res?.credentials ?? [];
}

export async function createRemoteCredential(
  pluginId: string,
  serviceId: string,
  body: RemoteCredentialBody,
  stepUpToken?: string,
): Promise<RemoteIssuedCredential> {
  const res = await request<{ credential: RemoteIssuedCredential }>(
    `${svc(pluginId, serviceId)}/credentials`,
    { method: "POST", ...stepUpHeaders(stepUpToken), body },
  );
  return res.credential;
}

export async function revokeRemoteCredential(
  pluginId: string,
  credId: string,
): Promise<void> {
  await request(`${base(pluginId)}/credentials/${encodeURIComponent(credId)}`, {
    method: "DELETE",
  });
}

export async function revokeAllRemoteCredentials(
  pluginId: string,
  serviceId: string,
): Promise<number> {
  const res = await request<{ revoked?: number }>(
    `${svc(pluginId, serviceId)}/credentials/revoke-all`,
    { method: "POST" },
  );
  return res?.revoked ?? 0;
}

export async function addRemoteAllow(
  pluginId: string,
  body: RemoteAllowBody,
  stepUpToken?: string,
): Promise<RemoteAllowEntry> {
  const res = await request<{ rule: RemoteAllowEntry }>(
    `${base(pluginId)}/allowlist`,
    { method: "POST", ...stepUpHeaders(stepUpToken), body },
  );
  return res.rule;
}

export async function deleteRemoteAllow(
  pluginId: string,
  ruleId: number,
): Promise<void> {
  await request(`${base(pluginId)}/allowlist/${ruleId}`, { method: "DELETE" });
}

export async function rotateRemoteKey(
  pluginId: string,
  graceHours: number,
  stepUpToken?: string,
): Promise<RemoteKey> {
  const res = await request<{ key: RemoteKey }>(
    `${base(pluginId)}/keys/rotate`,
    {
      method: "POST",
      ...stepUpHeaders(stepUpToken),
      body: { grace_hours: graceHours },
    },
  );
  return res.key;
}

export async function revokeRemoteKey(
  pluginId: string,
  keyId: string,
  stepUpToken?: string,
): Promise<void> {
  await request(`${base(pluginId)}/keys/${encodeURIComponent(keyId)}/revoke`, {
    method: "POST",
    ...stepUpHeaders(stepUpToken),
  });
}
