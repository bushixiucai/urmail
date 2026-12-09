import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  ChevronDown,
  ChevronRight,
  Folder,
  Inbox,
  MailPlus,
  RefreshCw,
  Settings,
  AlertCircle,
} from "lucide-react";
import { Link } from "react-router-dom";
import {
  sourceFolderKey,
  UNIFIED_INBOX_VIEW,
  type MailSourceAccount,
  type MailSourceFolder,
  type WebmailMailSourceContribution,
} from "../extensions/types";
import { cn } from "@/lib/utils";

export interface ExternalAccountBundle {
  source: WebmailMailSourceContribution;
  account: MailSourceAccount;
  folders: MailSourceFolder[];
}

export function ExternalMailAccountsNav({
  sources,
  activeFolder,
  isCollapsed,
  layoutStyle = "tree",
  onSelectFolder,
  onAccountsLoaded,
}: {
  sources: WebmailMailSourceContribution[];
  activeFolder: string;
  isCollapsed: boolean;
  layoutStyle?: "tree" | "switcher" | string;
  onSelectFolder: (folderEnc: string) => void;
  onAccountsLoaded?: (bundles: ExternalAccountBundle[]) => void;
}) {
  const { t } = useTranslation();
  const [bundles, setBundles] = useState<ExternalAccountBundle[]>([]);
  const [expanded, setExpanded] = useState<Record<string, boolean>>({});
  const [syncingId, setSyncingId] = useState<string | null>(null);
  const [switcherScope, setSwitcherScope] = useState<string>("all");

  const loadAll = async () => {
    if (sources.length === 0) {
      setBundles([]);
      onAccountsLoaded?.([]);
      return;
    }
    const next: ExternalAccountBundle[] = [];
    for (const source of sources) {
      try {
        const accounts = await source.listAccounts();
        for (const account of accounts) {
          let folders: MailSourceFolder[] = [];
          try {
            folders = await source.listFolders(account.id);
          } catch {
            folders = [
              { id: "INBOX", name: "INBOX", unreadCount: 0, totalCount: 0 },
            ];
          }
          next.push({ source, account, folders });
        }
      } catch {
        // Ignore unavailable source so primary mailbox stays resilient.
      }
    }
    setBundles(next);
    onAccountsLoaded?.(next);
  };

  useEffect(() => {
    void loadAll();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [sources.map((s) => s.id).join(",")]);

  if (sources.length === 0) return null;

  const firstProviderId = sources[0]?.id;
  const settingsUrl = firstProviderId
    ? `/workspace/settings?tab=${encodeURIComponent(`plugin:${firstProviderId}`)}`
    : "/workspace/settings";

  const handleSync = async (bundle: ExternalAccountBundle) => {
    if (!bundle.source.syncAccount) return;
    setSyncingId(bundle.account.id);
    try {
      await bundle.source.syncAccount(bundle.account.id);
      await loadAll();
    } finally {
      setSyncingId(null);
    }
  };

  if (isCollapsed) {
    return (
      <div className="pt-2 border-t border-[var(--vellum-border)] flex flex-col items-center gap-1">
        <button
          type="button"
          data-testid="ext-unified-inbox-btn"
          onClick={() => onSelectFolder(UNIFIED_INBOX_VIEW)}
          title={t("webmail_next.unified_inbox", {
            defaultValue: "Unified Inbox",
          })}
          className={cn(
            "w-9 h-9 rounded-lg flex items-center justify-center transition-colors",
            activeFolder === UNIFIED_INBOX_VIEW
              ? "bg-[var(--vellum-row-active)] text-[var(--brand-primary)]"
              : "text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-row-hover)]",
          )}
        >
          <Inbox className="w-4 h-4" />
        </button>
      </div>
    );
  }

  return (
    <div
      data-testid="external-mail-accounts-nav"
      data-ext-mail-accounts={layoutStyle}
      className="pt-2 mt-2 border-t border-[var(--vellum-border)] space-y-1.5"
    >
      <button
        type="button"
        data-testid="ext-unified-inbox-btn"
        onClick={() => onSelectFolder(UNIFIED_INBOX_VIEW)}
        className={cn(
          "w-full flex items-center gap-2 px-2.5 py-1.5 rounded-md text-xs font-medium transition-colors",
          activeFolder === UNIFIED_INBOX_VIEW
            ? "bg-[var(--vellum-row-active)] text-[var(--brand-primary)]"
            : "text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)]",
        )}
      >
        <Inbox className="w-3.5 h-3.5 shrink-0" />
        <span className="truncate flex-1 text-left">
          {t("webmail_next.unified_inbox", { defaultValue: "Unified Inbox" })}
        </span>
      </button>

      {layoutStyle === "switcher" && bundles.length > 0 && (
        <div className="px-1">
          <select
            aria-label={t("webmail_next.switch_mail_account", {
              defaultValue: "Switch Mail Account",
            })}
            value={switcherScope}
            onChange={(e) => setSwitcherScope(e.target.value)}
            className="w-full h-7 rounded-md border border-[var(--vellum-border)] bg-[var(--vellum-surface)] px-2 text-xs"
          >
            <option value="all">
              {t("webmail_next.all_external_accounts", {
                defaultValue: "All External Accounts",
              })}
            </option>
            {bundles.map((b) => (
              <option key={b.account.id} value={b.account.id}>
                {b.account.displayName || b.account.email}
              </option>
            ))}
          </select>
        </div>
      )}

      {bundles
        .filter((b) =>
          layoutStyle === "switcher" && switcherScope !== "all"
            ? b.account.id === switcherScope
            : true,
        )
        .map((bundle) => {
          const isOpen =
            layoutStyle === "switcher" || (expanded[bundle.account.id] ?? true);
          const isSyncing = syncingId === bundle.account.id;
          return (
            <div
              key={`${bundle.source.id}:${bundle.account.id}`}
              className="space-y-0.5"
            >
              <div className="flex items-center gap-1 px-2 py-1 text-[11px] font-semibold text-[var(--vellum-ink-secondary)]">
                <button
                  type="button"
                  onClick={() =>
                    setExpanded((prev) => ({
                      ...prev,
                      [bundle.account.id]: !isOpen,
                    }))
                  }
                  className="flex items-center gap-1 flex-1 min-w-0 text-left hover:text-[var(--vellum-ink)]"
                >
                  {isOpen ? (
                    <ChevronDown className="w-3 h-3 shrink-0" />
                  ) : (
                    <ChevronRight className="w-3 h-3 shrink-0" />
                  )}
                  <span className="truncate">{bundle.account.email}</span>
                </button>
                {bundle.account.authStatus !== "ok" && (
                  <span
                    title={
                      bundle.account.lastError || bundle.account.authStatus
                    }
                  >
                    <AlertCircle className="w-3 h-3 text-amber-500 shrink-0" />
                  </span>
                )}
                {bundle.source.syncAccount && (
                  <button
                    type="button"
                    onClick={() => void handleSync(bundle)}
                    disabled={isSyncing}
                    title={t("webmail_next.sync_account", {
                      defaultValue: "Sync",
                    })}
                    className="p-0.5 rounded hover:bg-[var(--vellum-row-hover)]"
                  >
                    <RefreshCw
                      className={cn("w-3 h-3", isSyncing && "animate-spin")}
                    />
                  </button>
                )}
              </div>

              {isOpen && (
                <div className="pl-3 space-y-0.5">
                  {bundle.folders.map((folder) => {
                    const fKey = sourceFolderKey(
                      bundle.source.id,
                      bundle.account.id,
                      folder.id,
                    );
                    const isActive = activeFolder === fKey;
                    return (
                      <button
                        key={fKey}
                        type="button"
                        data-testid={`ext-folder-${bundle.account.id}-${folder.id}`}
                        onClick={() => onSelectFolder(fKey)}
                        className={cn(
                          "w-full flex items-center gap-2 px-2 py-1 rounded-md text-xs transition-colors",
                          isActive
                            ? "bg-[var(--vellum-row-active)] text-[var(--brand-primary)] font-medium"
                            : "text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-row-hover)] hover:text-[var(--vellum-ink)]",
                        )}
                      >
                        <Folder className="w-3.5 h-3.5 shrink-0" />
                        <span className="truncate flex-1 text-left">
                          {folder.name}
                        </span>
                        {folder.unreadCount > 0 && (
                          <span className="text-[10px] font-semibold px-1.5 py-0.5 rounded-full bg-[var(--vellum-brand-soft)] text-[var(--brand-primary)]">
                            {folder.unreadCount}
                          </span>
                        )}
                      </button>
                    );
                  })}
                </div>
              )}
            </div>
          );
        })}

      <Link
        to={settingsUrl}
        data-testid="ext-manage-accounts-link"
        className="flex items-center gap-2 px-2.5 py-1.5 rounded-md text-xs text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-row-hover)] hover:text-[var(--vellum-ink)] transition-colors"
      >
        {bundles.length === 0 ? (
          <MailPlus className="w-3.5 h-3.5 shrink-0" />
        ) : (
          <Settings className="w-3.5 h-3.5 shrink-0" />
        )}
        <span className="truncate">
          {bundles.length === 0
            ? t("webmail_next.connect_external_mail", {
                defaultValue: "Connect External Mail",
              })
            : t("webmail_next.manage_external_accounts", {
                defaultValue: "Manage External Accounts",
              })}
        </span>
      </Link>
    </div>
  );
}
