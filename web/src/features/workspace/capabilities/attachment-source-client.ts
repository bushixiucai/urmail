import { useCallback, useMemo } from "react";
import { useWorkspaceTheme } from "@/features/workspace/workspace-shell";
import { callCapability, getCapabilityProviders } from "./capability-client";

const ATTACHMENT_SOURCE_CAP = "attachment.source@1";

export interface ExternalAttachmentFile {
  id: string;
  source_id: string;
  name: string;
  mime_type?: string;
  size_bytes?: number;
}

export function useAttachmentSources() {
  const workspaceTheme = useWorkspaceTheme();
  const providers = getCapabilityProviders(
    workspaceTheme?.capabilities,
    ATTACHMENT_SOURCE_CAP,
  );
  const available = providers.length > 0;

  const listFiles = useCallback(
    async (query?: string): Promise<ExternalAttachmentFile[]> => {
      if (providers.length === 0) return [];
      const results = await Promise.allSettled(
        providers.map(async (provider) => {
          const res = await callCapability<{
            files?: ExternalAttachmentFile[];
          }>(ATTACHMENT_SOURCE_CAP, "/files", {
            provider,
            query: { q: query },
          });
          return (res?.files ?? []).map((f) => ({ ...f, source_id: provider }));
        }),
      );
      return results.flatMap((r) => (r.status === "fulfilled" ? r.value : []));
    },
    [providers],
  );

  const downloadFileBase64 = useCallback(
    async (
      provider: string,
      fileId: string,
    ): Promise<{
      filename: string;
      content_type: string;
      content_base64: string;
    }> => {
      return callCapability(
        ATTACHMENT_SOURCE_CAP,
        `/files/${encodeURIComponent(fileId)}/download`,
        { provider },
      );
    },
    [],
  );

  return useMemo(
    () => ({
      available,
      providers,
      listFiles,
      downloadFileBase64,
    }),
    [available, providers, listFiles, downloadFileBase64],
  );
}
