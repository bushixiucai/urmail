import { request } from "@/lib/api/client";
import type {
  BindDomainDNSCredentialPayload,
  CreateDomainPayload,
  CreateDomainResponse,
  DNSCheckResult,
  DNSPlan,
  DeploymentPreflight,
  DiscoveredRecord,
  DomainDetailResponse,
  DomainItem,
  PlatformDNSCredential,
  PreviewDNSPlanPayload,
  SavePlatformDNSCredentialPayload,
  UpdateDomainPayload,
  ZoneMatchResult,
} from "./types";

export async function fetchDomains(
  signal?: AbortSignal,
): Promise<DomainItem[]> {
  const res = await request<{ domains: DomainItem[] }>("/api/v1/domains", {
    signal,
  });
  return res.domains ?? [];
}

export function fetchDomainDetail(
  id: number,
  signal?: AbortSignal,
): Promise<DomainDetailResponse> {
  return request<DomainDetailResponse>(`/api/v1/domains/${id}`, { signal });
}

export function createDomain(
  payload: CreateDomainPayload,
): Promise<CreateDomainResponse> {
  return request<CreateDomainResponse>("/api/v1/domains", {
    method: "POST",
    body: payload,
  });
}

export function verifyDomain(id: number): Promise<{ status: string }> {
  return request<{ status: string }>(`/api/v1/domains/${id}/verify`, {
    method: "POST",
  });
}

export function reissueDomainChallenge(
  id: number,
): Promise<{ verification_name?: string; verification_value?: string }> {
  return request<{ verification_name?: string; verification_value?: string }>(
    `/api/v1/domains/${id}/challenge`,
    { method: "POST" },
  );
}

export function updateDomain(
  id: number,
  payload: UpdateDomainPayload,
): Promise<{ domain: DomainItem }> {
  return request<{ domain: DomainItem }>(`/api/v1/domains/${id}`, {
    method: "PATCH",
    body: payload,
  });
}

export function deleteDomain(id: number): Promise<void> {
  return request<void>(`/api/v1/domains/${id}`, { method: "DELETE" });
}

function normalizeDNSCheck(raw: Record<string, unknown>): DNSCheckResult {
  const candidate =
    (raw.check as Record<string, unknown> | undefined) ??
    (raw.dns_health_detail as Record<string, unknown> | undefined) ??
    raw;
  const records = Array.isArray(candidate?.records)
    ? (candidate.records as DNSCheckResult["records"])
    : [];
  const advisoryWarnings = Array.isArray(candidate?.advisory_warnings)
    ? (candidate.advisory_warnings as string[])
    : [];
  const healthStatus =
    (candidate?.health_status as DNSCheckResult["health_status"]) ??
    (raw.dns_health_status as DNSCheckResult["health_status"]) ??
    "unknown";
  return {
    health_status: healthStatus,
    checked_at:
      (candidate?.checked_at as string) ??
      (raw.dns_last_checked_at as string) ??
      new Date().toISOString(),
    records,
    advisory: Boolean(candidate?.advisory) || advisoryWarnings.length > 0,
  };
}

export async function fetchDomainDNSStatus(
  id: number,
  signal?: AbortSignal,
): Promise<DNSCheckResult> {
  const res = await request<Record<string, unknown>>(
    `/api/v1/domains/${id}/dns/status`,
    { signal },
  );
  return normalizeDNSCheck(res);
}

export async function checkDomainDNS(id: number): Promise<DNSCheckResult> {
  const res = await request<Record<string, unknown>>(
    `/api/v1/domains/${id}/dns/check`,
    { method: "POST" },
  );
  return normalizeDNSCheck(res);
}

export async function discoverDomainDNS(
  id: number,
): Promise<DiscoveredRecord[]> {
  const res = await request<{ records: DiscoveredRecord[] }>(
    `/api/v1/domains/${id}/dns/discover`,
    { method: "POST" },
  );
  return res.records ?? [];
}

export async function fetchPlatformDNSCredentials(
  signal?: AbortSignal,
): Promise<PlatformDNSCredential[]> {
  const res = await request<{ credentials: PlatformDNSCredential[] }>(
    "/api/v1/dns/credentials",
    { signal },
  );
  return res.credentials ?? [];
}

export function savePlatformDNSCredential(
  payload: SavePlatformDNSCredentialPayload,
): Promise<{ id: number }> {
  return request<{ id: number }>("/api/v1/dns/credentials", {
    method: "POST",
    body: payload,
  });
}

export function deletePlatformDNSCredential(credId: number): Promise<void> {
  return request<void>(`/api/v1/dns/credentials/${credId}`, {
    method: "DELETE",
  });
}

export function matchPlatformDNSZone(
  credId: number,
  fqdn: string,
): Promise<ZoneMatchResult> {
  return request<ZoneMatchResult>(
    `/api/v1/dns/credentials/${credId}/match-zone`,
    {
      method: "POST",
      body: { fqdn },
    },
  );
}

export function bindDomainDNSCredential(
  id: number,
  payload: BindDomainDNSCredentialPayload,
): Promise<{ verified?: boolean; domain?: DomainItem }> {
  return request<{ verified?: boolean; domain?: DomainItem }>(
    `/api/v1/domains/${id}/dns/credentials`,
    {
      method: "PUT",
      body: payload,
    },
  );
}

export async function previewDNSPlan(
  id: number,
  payload: PreviewDNSPlanPayload,
): Promise<{ plan: DNSPlan }> {
  const { options, ...rest } = payload;
  const body = {
    ...rest,
    ...(options?.include_optional
      ? { include_optional: options.include_optional }
      : {}),
    ...(options?.conflict_resolutions
      ? { conflict_resolutions: options.conflict_resolutions }
      : {}),
  };
  const res = await request<Record<string, unknown>>(
    `/api/v1/domains/${id}/dns/plans`,
    {
      method: "POST",
      body,
    },
  );
  if (res.plan) {
    return { plan: res.plan as DNSPlan };
  }
  const expiresIn =
    typeof res.expires_in_seconds === "number" ? res.expires_in_seconds : 900;
  return {
    plan: {
      id: String(res.id ?? ""),
      kind: String(res.kind ?? payload.kind),
      status: String(res.status ?? "draft"),
      source_digest: String(res.source_digest ?? ""),
      before_records: (res.before_records as DNSPlan["before_records"]) ?? [],
      desired_records:
        (res.desired_records as DNSPlan["desired_records"]) ?? [],
      changes: (res.changes as DNSPlan["changes"]) ?? {
        actions: [],
        conflicts: [],
      },
      expires_at:
        typeof res.expires_at === "string"
          ? res.expires_at
          : new Date(Date.now() + expiresIn * 1000).toISOString(),
      last_error_code: (res.last_error_code as string | null) ?? null,
    },
  };
}

export function confirmDNSPlan(
  id: number,
  planId: string,
  sourceDigest: string,
): Promise<void> {
  return request<void>(`/api/v1/domains/${id}/dns/plans/${planId}/confirm`, {
    method: "POST",
    body: {
      confirm: true,
      source_digest: sourceDigest,
    },
  });
}

export function cancelDNSPlan(id: number, planId: string): Promise<void> {
  return request<void>(`/api/v1/domains/${id}/dns/plans/${planId}/cancel`, {
    method: "POST",
    body: { reason: "" },
  });
}

export function fetchDeploymentPreflight(
  signal?: AbortSignal,
): Promise<DeploymentPreflight> {
  return request<DeploymentPreflight>("/api/v1/system/deployment-preflight", {
    signal,
  });
}
