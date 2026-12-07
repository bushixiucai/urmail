import { useCallback, useEffect, useMemo, useState } from "react";
import { WEBMAIL_EXTENSIONS_REFRESH_EVENT } from "./registry";
import type {
  MailSourceAccount,
  MailSourceFolder,
  WebmailExtension,
  WebmailMailSourceContribution,
} from "./types";

export interface UseWebmailMailSourcesResult {
  mailSources: WebmailMailSourceContribution[];
  accounts: MailSourceAccount[];
  canAddAccount: boolean;
  firstSettingsTabId: string | undefined;
  foldersByAccount: Record<string, MailSourceFolder[]>;
  loading: boolean;
  refreshAccounts: () => Promise<void>;
  loadFolders: (sourceId: string, accountId: string) => Promise<void>;
}

export function useWebmailMailSources(
  activeExtensions: WebmailExtension[],
): UseWebmailMailSourcesResult {
  const mailSources = useMemo(
    () => activeExtensions.flatMap((ext) => ext.mailSources ?? []),
    [activeExtensions],
  );
  const [accounts, setAccounts] = useState<MailSourceAccount[]>([]);
  const [canAddAccount, setCanAddAccount] = useState(false);
  const [foldersByAccount, setFoldersByAccount] = useState<
    Record<string, MailSourceFolder[]>
  >({});
  const [loading, setLoading] = useState(false);

  const firstSettingsTabId = useMemo(
    () => mailSources.find((s) => s.settingsTabId)?.settingsTabId,
    [mailSources],
  );

  const refreshAccounts = useCallback(async () => {
    if (mailSources.length === 0) {
      setAccounts([]);
      setCanAddAccount(false);
      return;
    }
    setLoading(true);
    try {
      const [accountLists, addChecks] = await Promise.all([
        Promise.all(
          mailSources.map((src) => src.listAccounts().catch(() => [])),
        ),
        Promise.all(
          mailSources.map((src) =>
            src.canAddAccount
              ? Promise.resolve(src.canAddAccount()).catch(() => false)
              : Promise.resolve(false),
          ),
        ),
      ]);
      setAccounts(accountLists.flat());
      setCanAddAccount(addChecks.some(Boolean));
    } finally {
      setLoading(false);
    }
  }, [mailSources]);

  useEffect(() => {
    void refreshAccounts();
  }, [refreshAccounts]);

  useEffect(() => {
    if (typeof window === "undefined") return;
    const onRefresh = () => {
      void refreshAccounts();
    };
    window.addEventListener(WEBMAIL_EXTENSIONS_REFRESH_EVENT, onRefresh);
    return () => {
      window.removeEventListener(WEBMAIL_EXTENSIONS_REFRESH_EVENT, onRefresh);
    };
  }, [refreshAccounts]);

  const loadFolders = useCallback(
    async (sourceId: string, accountId: string) => {
      const source = mailSources.find((s) => s.id === sourceId);
      if (!source) return;
      try {
        const list = await source.listFolders(accountId);
        setFoldersByAccount((prev) => ({
          ...prev,
          [`${sourceId}:${accountId}`]: list,
        }));
      } catch {
        // Non-fatal: keep fallback folder list
      }
    },
    [mailSources],
  );

  return {
    mailSources,
    accounts,
    canAddAccount,
    firstSettingsTabId,
    foldersByAccount,
    loading,
    refreshAccounts,
    loadFolders,
  };
}
