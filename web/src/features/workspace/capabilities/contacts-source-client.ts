import { useCallback, useMemo } from "react";
import { useWorkspaceTheme } from "@/features/workspace/workspace-shell";
import { callCapability, getCapabilityProviders } from "./capability-client";

const CONTACTS_SOURCE_CAP = "contacts.source@1";

export interface ExternalContactBook {
  id: string;
  source_id: string;
  name: string;
}

export interface ExternalContactItem {
  id: string;
  book_id?: string;
  source_id: string;
  display_name: string;
  email?: string;
  phone?: string;
  organization?: string;
  title?: string;
}

export function useContactsSources() {
  const workspaceTheme = useWorkspaceTheme();
  const providers = getCapabilityProviders(
    workspaceTheme?.capabilities,
    CONTACTS_SOURCE_CAP,
  );
  const available = providers.length > 0;

  const listBooks = useCallback(async (): Promise<ExternalContactBook[]> => {
    if (providers.length === 0) return [];
    const results = await Promise.allSettled(
      providers.map(async (provider) => {
        const res = await callCapability<{ books?: ExternalContactBook[] }>(
          CONTACTS_SOURCE_CAP,
          "/books",
          { provider },
        );
        return (res?.books ?? []).map((b) => ({ ...b, source_id: provider }));
      }),
    );
    return results.flatMap((r) => (r.status === "fulfilled" ? r.value : []));
  }, [providers]);

  const listContacts = useCallback(
    async (query?: string): Promise<ExternalContactItem[]> => {
      if (providers.length === 0) return [];
      const results = await Promise.allSettled(
        providers.map(async (provider) => {
          const res = await callCapability<{
            contacts?: ExternalContactItem[];
          }>(CONTACTS_SOURCE_CAP, "/contacts", {
            provider,
            query: { q: query },
          });
          return (res?.contacts ?? []).map((c) => ({
            ...c,
            source_id: provider,
          }));
        }),
      );
      return results.flatMap((r) => (r.status === "fulfilled" ? r.value : []));
    },
    [providers],
  );

  return useMemo(
    () => ({
      available,
      providers,
      listBooks,
      listContacts,
    }),
    [available, providers, listBooks, listContacts],
  );
}
