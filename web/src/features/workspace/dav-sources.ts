import { useQuery } from "@tanstack/react-query";
import {
  getMailboxAddress,
  mailboxRequest,
} from "@/features/webmail/mailbox-api";

export type DAVSourceKind = "calendar" | "contacts";
export type DAVSource = {
  id: number;
  name: string;
  kind: DAVSourceKind;
  endpoint: string;
  collection_id: number;
  last_synced_at?: string;
};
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
