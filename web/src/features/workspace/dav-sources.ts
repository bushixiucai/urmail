import { useQuery } from "@tanstack/react-query";
import {
  getMailboxAddress,
  mailboxRequest,
} from "@/features/webmail/mailbox-api";
import type { SyncBlock } from "./sync/sync-types";

export type DAVSourceKind = "calendar" | "contacts";
export type DAVSource = {
  id: number;
  name: string;
  kind: DAVSourceKind;
  endpoint: string;
  collection_id: number;
  last_synced_at?: string;
  /** M5：同步块；旧后端不返回（等同只读镜像）。 */
  sync?: SyncBlock;
};

/**
 * 来源是否处于「可写」：direction≠pull 且服务端声明 can_write。
 * 这只用于界面呈现；真正的拒绝由服务端与数据库触发器强制。
 */
export function isSourceWritable(source: DAVSource): boolean {
  const sync = source.sync;
  return Boolean(
    sync &&
    sync.direction !== "pull" &&
    sync.capabilities?.can_write === true &&
    !sync.writable_blocked_reason &&
    sync.state !== "suspended",
  );
}
export const davSourcesPath = "/api/v1/workspace/dav-sources";
export function davSourcesKey() {
  return [
    "workspace-dav-sources",
    getMailboxAddress()?.toLowerCase() ?? "",
  ] as const;
}

export function useDAVSources() {
  const key = davSourcesKey();
  return useQuery({
    queryKey: key,
    queryFn: ({ signal }) =>
      mailboxRequest<{ sources: DAVSource[] }>(davSourcesPath, { signal }),
    enabled: Boolean(key[1]),
  });
}
