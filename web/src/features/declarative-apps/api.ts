import { request } from "@/lib/api/client";
import { mailboxRequest } from "@/features/webmail/mailbox-api";
import { stepUpHeaders } from "@/features/plugins/api";
import type {
  DeclarativeActionRequest,
  DeclarativeActionResponse,
  DeclarativeAppDetail,
  DeclarativeAppRecord,
  DeclarativeExportResult,
  DeclarativeImportResult,
  DeclarativePreview,
  DeclarativeQueryRequest,
  DeclarativeQueryResponse,
  DeclarativeVersionRecord,
  DeclarativeViewsResponse,
} from "./types";

/**
 * Every URL this feature talks to lives in `paths` so that aligning with the
 * backend routes is a one-place change.
 *
 * - `member`: the mailbox-bearer runtime API of the declarative runtime
 *   (`internal/api/handlers/declarative_runtime.go`). There is deliberately no
 *   image route: collections hold JSON only, so the `image` node never loads
 *   bytes (see `member-host.ts`).
 * - `admin`: the console (Open API, panel session) lifecycle API of
 *   `internal/services/gateway/declarative_admin.go`:
 *     POST   /declarative-apps/preview   dry run, `{manifest}` -> `{preview}`
 *     POST   /declarative-apps           import, `{manifest, digest}` (super admin)
 *     GET    /declarative-apps           `{apps}`
 *     GET    /declarative-apps/{id}      `{plugin, unsigned, pending_*}`
 *     GET    /declarative-apps/{id}/versions   `{versions}`
 *     GET    /declarative-apps/{id}/export     `{plugin_id, version, digest, manifest}`
 *     POST   /declarative-apps/{id}/approve    `{digest}`   (super admin + Step-Up)
 *     POST   /declarative-apps/{id}/enable                  (super admin + Step-Up)
 *     POST   /declarative-apps/{id}/disable
 *     POST   /declarative-apps/{id}/rollback   `{version}`  (super admin + Step-Up)
 *     DELETE /declarative-apps/{id}            uninstall, data kept (super admin + Step-Up)
 *   Step-Up travels in the `X-UrMail-Step-Up` header. The list is not paginated.
 */
export const declarativePaths = {
  member: {
    views: (id: string) =>
      `/api/v1/mailbox/apps/${encodeURIComponent(id)}/views`,
    query: (id: string) =>
      `/api/v1/mailbox/apps/${encodeURIComponent(id)}/query`,
    actions: (id: string) =>
      `/api/v1/mailbox/apps/${encodeURIComponent(id)}/actions`,
  },
  admin: {
    list: "/api/open/v1/declarative-apps",
    preview: "/api/open/v1/declarative-apps/preview",
    import: "/api/open/v1/declarative-apps",
    item: (id: string) =>
      `/api/open/v1/declarative-apps/${encodeURIComponent(id)}`,
    approve: (id: string) =>
      `/api/open/v1/declarative-apps/${encodeURIComponent(id)}/approve`,
    enable: (id: string) =>
      `/api/open/v1/declarative-apps/${encodeURIComponent(id)}/enable`,
    disable: (id: string) =>
      `/api/open/v1/declarative-apps/${encodeURIComponent(id)}/disable`,
    versions: (id: string) =>
      `/api/open/v1/declarative-apps/${encodeURIComponent(id)}/versions`,
    rollback: (id: string) =>
      `/api/open/v1/declarative-apps/${encodeURIComponent(id)}/rollback`,
    export: (id: string) =>
      `/api/open/v1/declarative-apps/${encodeURIComponent(id)}/export`,
  },
} as const;

// ---- member runtime --------------------------------------------------------

export function getDeclarativeViews(
  appId: string,
  signal?: AbortSignal,
): Promise<DeclarativeViewsResponse> {
  return mailboxRequest<DeclarativeViewsResponse>(
    declarativePaths.member.views(appId),
    { signal },
  );
}

export function queryDeclarative(
  appId: string,
  body: DeclarativeQueryRequest,
  signal?: AbortSignal,
): Promise<DeclarativeQueryResponse> {
  return mailboxRequest<DeclarativeQueryResponse>(
    declarativePaths.member.query(appId),
    { method: "POST", body, signal },
  );
}

export function runDeclarativeAction(
  appId: string,
  body: DeclarativeActionRequest,
): Promise<DeclarativeActionResponse> {
  return mailboxRequest<DeclarativeActionResponse>(
    declarativePaths.member.actions(appId),
    {
      method: "POST",
      body,
      ...(body.request_id ? { idempotencyKey: body.request_id } : {}),
    },
  );
}

// ---- console ---------------------------------------------------------------

/** A parsed app definition (the request bodies carry it as a JSON object). */
export type DeclarativeManifestDocument = Record<string, unknown>;

/**
 * Parses pasted / uploaded text into the manifest object the API expects, or
 * `null` when it is not a JSON object (the API would answer MANIFEST_REQUIRED).
 */
export function parseManifestDocument(
  text: string,
): DeclarativeManifestDocument | null {
  try {
    const parsed: unknown = JSON.parse(text);
    if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) {
      return parsed as DeclarativeManifestDocument;
    }
  } catch {
    // fall through
  }
  return null;
}

export async function listDeclarativeApps(): Promise<DeclarativeAppRecord[]> {
  const res = await request<{ apps?: DeclarativeAppRecord[] }>(
    declarativePaths.admin.list,
    { cache: "no-store" },
  );
  return res.apps ?? [];
}

export async function previewDeclarativeApp(
  manifest: DeclarativeManifestDocument,
): Promise<DeclarativePreview> {
  const res = await request<{ preview: DeclarativePreview }>(
    declarativePaths.admin.preview,
    { method: "POST", body: { manifest } },
  );
  return res.preview;
}

/** Imports exactly the manifest that was previewed; `digest` is the preview's. */
export function importDeclarativeApp(
  manifest: DeclarativeManifestDocument,
  digest: string,
  stepUpToken?: string,
): Promise<DeclarativeImportResult> {
  return request<DeclarativeImportResult>(declarativePaths.admin.import, {
    method: "POST",
    ...stepUpHeaders(stepUpToken),
    body: { manifest, digest },
  });
}

/**
 * One app plus what is waiting for approval. There is no separate "pending"
 * route: the version to review comes back as `pending_digest` /
 * `pending_version` / `pending_permissions`.
 */
export function getDeclarativeApp(id: string): Promise<DeclarativeAppDetail> {
  return request<DeclarativeAppDetail>(declarativePaths.admin.item(id), {
    cache: "no-store",
  });
}

/** Approval is bound to the digest the operator reviewed. */
export async function approveDeclarativeApp(
  id: string,
  digest: string,
  stepUpToken?: string,
): Promise<void> {
  await request(declarativePaths.admin.approve(id), {
    method: "POST",
    ...stepUpHeaders(stepUpToken),
    body: { digest },
  });
}

export async function enableDeclarativeApp(
  id: string,
  stepUpToken?: string,
): Promise<void> {
  await request(declarativePaths.admin.enable(id), {
    method: "POST",
    ...stepUpHeaders(stepUpToken),
  });
}

export async function disableDeclarativeApp(id: string): Promise<void> {
  await request(declarativePaths.admin.disable(id), { method: "POST" });
}

export async function listDeclarativeVersions(
  id: string,
): Promise<DeclarativeVersionRecord[]> {
  const res = await request<{ versions?: DeclarativeVersionRecord[] }>(
    declarativePaths.admin.versions(id),
    { cache: "no-store" },
  );
  return res.versions ?? [];
}

export async function rollbackDeclarativeApp(
  id: string,
  version: string,
  stepUpToken?: string,
): Promise<void> {
  await request(declarativePaths.admin.rollback(id), {
    method: "POST",
    ...stepUpHeaders(stepUpToken),
    body: { version },
  });
}

export function exportDeclarativeApp(
  id: string,
): Promise<DeclarativeExportResult> {
  return request<DeclarativeExportResult>(declarativePaths.admin.export(id), {
    cache: "no-store",
  });
}

/** Uninstalling keeps the app's collection data; purging is a separate, explicit capability. */
export async function uninstallDeclarativeApp(
  id: string,
  stepUpToken?: string,
): Promise<void> {
  await request(declarativePaths.admin.item(id), {
    method: "DELETE",
    ...stepUpHeaders(stepUpToken),
  });
}
