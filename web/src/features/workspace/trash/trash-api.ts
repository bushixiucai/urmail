import { mailboxRequest } from "@/features/webmail/mailbox-api";
import type {
  TrashKind,
  TrashListResponse,
  TrashRestoreResult,
} from "../sync/sync-types";

/** 回收站接口（设计 §9.3 / C.0.4·C；前缀 /api/v1/workspace，仅邮箱会话）。 */
const trashPath = "/api/v1/workspace/trash";

export function trashKey(scope: string, kind: TrashKind) {
  return ["workspace-trash", scope, kind] as const;
}

export function listTrash(
  kind: TrashKind,
  opts: { cursor?: string; limit?: number; signal?: AbortSignal } = {},
) {
  const params = new URLSearchParams({ kind });
  if (opts.cursor) params.set("cursor", opts.cursor);
  if (opts.limit) params.set("limit", String(opts.limit));
  return mailboxRequest<TrashListResponse>(`${trashPath}?${params}`, {
    signal: opts.signal,
  });
}

export function restoreTrashItem(kind: TrashKind, id: number, asCopy = false) {
  return mailboxRequest<TrashRestoreResult>(
    `${trashPath}/${kind}/${id}/restore?as_copy=${asCopy ? "1" : "0"}`,
    { method: "POST" },
  );
}

export function purgeTrashItem(kind: TrashKind, id: number) {
  return mailboxRequest<void>(`${trashPath}/${kind}/${id}`, {
    method: "DELETE",
  });
}

export function emptyTrash(kind: TrashKind) {
  return mailboxRequest<void>(`${trashPath}?kind=${kind}`, {
    method: "DELETE",
  });
}
