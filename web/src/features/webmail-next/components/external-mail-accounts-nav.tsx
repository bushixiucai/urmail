import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  AlertCircle,
  AlertOctagon,
  Archive,
  Bookmark,
  ChevronDown,
  ChevronRight,
  FileText,
  Folder,
  Inbox,
  MailPlus,
  RefreshCw,
  Send,
  Settings,
  Star,
  Tag,
  Trash2,
  type LucideIcon,
} from "lucide-react";
import { Link } from "react-router-dom";
import {
  parseSourceFolderKey,
  sourceFolderKey,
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

interface NormalizedExternalFolder {
  raw: MailSourceFolder;
  label: string;
  icon: LucideIcon;
  order: number;
  isCategory: boolean;
}

const CATEGORY_MAP: Record<
  string,
  { uiLabelField: string; fallback: string }
> = {
  CATEGORY_PERSONAL: {
    uiLabelField: "category_personal",
    fallback: "Personal",
  },
  CATEGORY_SOCIAL: {
    uiLabelField: "category_social",
    fallback: "Social",
  },
  CATEGORY_PROMOTIONS: {
    uiLabelField: "category_promotions",
    fallback: "Promotions",
  },
  CATEGORY_UPDATES: {
    uiLabelField: "category_updates",
    fallback: "Updates",
  },
  CATEGORY_FORUMS: {
    uiLabelField: "category_forums",
    fallback: "Forums",
  },
};

function normalizeExternalFolder(
  folder: MailSourceFolder,
  t: (key: string, opts?: Record<string, unknown>) => string,
  uiLabels?: Record<string, string>,
): NormalizedExternalFolder {
  const su = (folder.specialUse ?? "").toLowerCase();
  const upper = folder.name.trim().toUpperCase();

  if (CATEGORY_MAP[upper]) {
    const meta = CATEGORY_MAP[upper];
    return {
      raw: folder,
      label: t(uiLabels?.[meta.uiLabelField] ?? meta.fallback, {
        defaultValue: meta.fallback,
      }),
      icon: Tag,
      order: 100,
      isCategory: true,
    };
  }

  if (su === "\\inbox" || upper === "INBOX") {
    return {
      raw: folder,
      label: t("webmail_next.inbox", { defaultValue: "Inbox" }),
      icon: Inbox,
      order: 1,
      isCategory: false,
    };
  }
  if (su === "\\drafts" || upper === "DRAFT" || upper === "DRAFTS") {
    return {
      raw: folder,
      label: t("webmail_next.drafts", { defaultValue: "Drafts" }),
      icon: FileText,
      order: 2,
      isCategory: false,
    };
  }
  if (
    su === "\\sent" ||
    upper === "SENT" ||
    upper === "SENT MESSAGES" ||
    upper === "SENT ITEMS"
  ) {
    return {
      raw: folder,
      label: t("webmail_next.sent", { defaultValue: "Sent" }),
      icon: Send,
      order: 3,
      isCategory: false,
    };
  }
  if (su === "\\flagged" || upper === "STARRED" || upper === "FLAGGED") {
    return {
      raw: folder,
      label: t("webmail_next.starred", { defaultValue: "Starred" }),
      icon: Star,
      order: 4,
      isCategory: false,
    };
  }
  if (su === "\\important" || upper === "IMPORTANT") {
    return {
      raw: folder,
      label: t("webmail_next.important", { defaultValue: "Important" }),
      icon: Bookmark,
      order: 5,
      isCategory: false,
    };
  }
  if (
    su === "\\junk" ||
    upper === "SPAM" ||
    upper === "JUNK" ||
    upper === "JUNK EMAIL"
  ) {
    return {
      raw: folder,
      label: t("webmail_next.junk", { defaultValue: "Junk" }),
      icon: AlertOctagon,
      order: 6,
      isCategory: false,
    };
  }
  if (
    su === "\\trash" ||
    upper === "TRASH" ||
    upper === "DELETED MESSAGES" ||
    upper === "DELETED ITEMS"
  ) {
    return {
      raw: folder,
      label: t("webmail_next.trash", { defaultValue: "Trash" }),
      icon: Trash2,
      order: 7,
      isCategory: false,
    };
  }
  if (su === "\\archive" || upper === "ARCHIVE" || upper === "ALL MAIL") {
    return {
      raw: folder,
      label: t("webmail_next.archive", { defaultValue: "Archive" }),
      icon: Archive,
      order: 8,
      isCategory: false,
    };
  }

  return {
    raw: folder,
    label: folder.name,
    icon: Folder,
    order: 50,
    isCategory: false,
  };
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
  const [uiLabels, setUiLabels] = useState<Record<string, string>>({});
  const [expanded, setExpanded] = useState<Record<string, boolean>>({});
  const [categoriesOpen, setCategoriesOpen] = useState<Record<string, boolean>>(
    {},
  );
  const [syncingId, setSyncingId] = useState<string | null>(null);
  const [switcherScope, setSwitcherScope] = useState<string>("all");

  const activeParsed = parseSourceFolderKey(activeFolder);

  const loadAll = async () => {
    if (sources.length === 0) {
      setBundles([]);
      setUiLabels({});
      onAccountsLoaded?.([]);
      return;
    }
    const next: ExternalAccountBundle[] = [];
    const mergedLabels: Record<string, string> = {};
    for (const source of sources) {
      if (source.getStatus) {
        try {
          const st = await source.getStatus();
          if (st.uiLabels) {
            Object.assign(mergedLabels, st.uiLabels);
          }
        } catch {
          // Ignore status fetch error.
        }
      }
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
    setUiLabels(mergedLabels);
    setBundles(next);
    onAccountsLoaded?.(next);
  };

  useEffect(() => {
    void loadAll();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [sources.map((s) => s.id).join(",")]);

  if (sources.length === 0 || isCollapsed) return null;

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

  return (
    <div
      data-testid="external-mail-accounts-nav"
      data-ext-mail-accounts={layoutStyle}
      className="pt-4 mt-4 border-t border-[var(--vellum-border-subtle)] space-y-1.5"
    >
      <div className="flex items-center justify-between px-3 py-1">
        <span className="text-[11px] font-semibold uppercase tracking-wider text-[var(--vellum-ink-secondary)]">
          {t(uiLabels.accounts ?? "External Accounts", {
            defaultValue: "External Accounts",
          })}
        </span>
        <Link
          to={settingsUrl}
          data-testid="ext-manage-accounts-link"
          title={
            bundles.length === 0
              ? t(uiLabels.connect_account ?? "Connect External Mail", {
                  defaultValue: "Connect External Mail",
                })
              : t(uiLabels.manage_accounts ?? "Manage External Accounts", {
                  defaultValue: "Manage External Accounts",
                })
          }
          className="p-1 rounded text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-row-hover)] hover:text-[var(--vellum-ink)] transition-colors"
        >
          {bundles.length === 0 ? (
            <MailPlus className="w-3.5 h-3.5" />
          ) : (
            <Settings className="w-3.5 h-3.5" />
          )}
        </Link>
      </div>

      {bundles.length === 0 && (
        <Link
          to={settingsUrl}
          className="flex items-center gap-2 px-3 py-1.5 rounded-md text-xs text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-row-hover)] hover:text-[var(--vellum-ink)] transition-colors"
        >
          <MailPlus className="w-3.5 h-3.5 shrink-0" />
          <span className="truncate">
            {t(uiLabels.connect_account ?? "Connect External Mail", {
              defaultValue: "Connect External Mail",
            })}
          </span>
        </Link>
      )}

      {layoutStyle === "switcher" && bundles.length > 0 && (
        <div className="px-1">
          <select
            aria-label={t(uiLabels.switch_account ?? "Switch Mail Account", {
              defaultValue: "Switch Mail Account",
            })}
            value={switcherScope}
            onChange={(e) => setSwitcherScope(e.target.value)}
            className="w-full h-7 rounded-md border border-[var(--vellum-border)] bg-[var(--vellum-surface)] px-2 text-xs"
          >
            <option value="all">
              {t(uiLabels.all_accounts ?? "All External Accounts", {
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
          const ownsActive =
            activeParsed?.sourceId === bundle.source.id &&
            activeParsed?.accountId === bundle.account.id;
          const isOpen =
            layoutStyle === "switcher" ||
            (expanded[bundle.account.id] ?? ownsActive);
          const isSyncing = syncingId === bundle.account.id;

          const inboxUnread =
            bundle.folders.find(
              (f) =>
                f.specialUse?.toLowerCase() === "\\inbox" ||
                f.name.trim().toUpperCase() === "INBOX",
            )?.unreadCount ?? 0;

          const normalized = bundle.folders
            .map((f) => normalizeExternalFolder(f, t, uiLabels))
            .sort((a, b) =>
              a.order !== b.order
                ? a.order - b.order
                : a.label.localeCompare(b.label),
            );
          const primaryFolders = normalized.filter((f) => !f.isCategory);
          const categoryFolders = normalized.filter((f) => f.isCategory);
          const isCatOpen = categoriesOpen[bundle.account.id] ?? false;

          const renderFolderBtn = (item: NormalizedExternalFolder) => {
            const fKey = sourceFolderKey(
              bundle.source.id,
              bundle.account.id,
              item.raw.id,
            );
            const isActive = activeFolder === fKey;
            const Icon = item.icon;
            return (
              <button
                key={fKey}
                type="button"
                data-testid={`ext-folder-${bundle.account.id}-${item.raw.id}`}
                onClick={() => onSelectFolder(fKey)}
                className={cn(
                  "w-full flex items-center gap-2.5 px-2.5 py-1.5 rounded-md text-xs transition-colors",
                  isActive
                    ? "bg-[var(--vellum-row-active)] text-[var(--vellum-ink)] font-medium"
                    : "text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-row-hover)] hover:text-[var(--vellum-ink)]",
                )}
              >
                <Icon className="w-3.5 h-3.5 shrink-0" />
                <span className="truncate flex-1 text-left">{item.label}</span>
                {item.raw.unreadCount > 0 && (
                  <span className="text-[10px] font-semibold px-1.5 py-0.5 rounded-full bg-[var(--vellum-brand-soft)] text-[var(--brand-primary)] tabular-nums">
                    {item.raw.unreadCount}
                  </span>
                )}
              </button>
            );
          };

          return (
            <div
              key={`${bundle.source.id}:${bundle.account.id}`}
              className="space-y-0.5"
            >
              <div className="flex items-center gap-1 px-2 py-1 text-xs font-medium text-[var(--vellum-ink)] rounded-md hover:bg-[var(--vellum-row-hover)]">
                <button
                  type="button"
                  onClick={() =>
                    setExpanded((prev) => ({
                      ...prev,
                      [bundle.account.id]: !isOpen,
                    }))
                  }
                  className="flex items-center gap-1.5 flex-1 min-w-0 text-left"
                >
                  {isOpen ? (
                    <ChevronDown className="w-3.5 h-3.5 shrink-0 text-[var(--vellum-ink-secondary)]" />
                  ) : (
                    <ChevronRight className="w-3.5 h-3.5 shrink-0 text-[var(--vellum-ink-secondary)]" />
                  )}
                  <span className="truncate">{bundle.account.email}</span>
                </button>
                {!isOpen && inboxUnread > 0 && (
                  <span className="text-[10px] font-semibold px-1.5 py-0.5 rounded-full bg-[var(--vellum-surface-muted)] text-[var(--vellum-ink-secondary)] tabular-nums">
                    {inboxUnread}
                  </span>
                )}
                {bundle.account.authStatus !== "ok" && (
                  <span
                    title={
                      bundle.account.lastError || bundle.account.authStatus
                    }
                  >
                    <AlertCircle className="w-3.5 h-3.5 text-amber-500 shrink-0" />
                  </span>
                )}
                {bundle.source.syncAccount && (
                  <button
                    type="button"
                    onClick={() => void handleSync(bundle)}
                    disabled={isSyncing}
                    title={t(uiLabels.sync ?? "Sync", {
                      defaultValue: "Sync",
                    })}
                    className="p-0.5 rounded text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)]"
                  >
                    <RefreshCw
                      className={cn("w-3 h-3", isSyncing && "animate-spin")}
                    />
                  </button>
                )}
              </div>

              {isOpen && (
                <div className="pl-3 space-y-0.5">
                  {primaryFolders.map(renderFolderBtn)}
                  {categoryFolders.length > 0 && (
                    <div className="pt-0.5">
                      <button
                        type="button"
                        onClick={() =>
                          setCategoriesOpen((prev) => ({
                            ...prev,
                            [bundle.account.id]: !isCatOpen,
                          }))
                        }
                        className="w-full flex items-center gap-2 px-2.5 py-1 rounded-md text-[11px] font-medium text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-row-hover)] hover:text-[var(--vellum-ink)]"
                      >
                        {isCatOpen ? (
                          <ChevronDown className="w-3 h-3 shrink-0" />
                        ) : (
                          <ChevronRight className="w-3 h-3 shrink-0" />
                        )}
                        <span>
                          {t(uiLabels.categories ?? "Categories", {
                            defaultValue: "Categories",
                          })}
                        </span>
                      </button>
                      {isCatOpen && (
                        <div className="pl-3 space-y-0.5">
                          {categoryFolders.map(renderFolderBtn)}
                        </div>
                      )}
                    </div>
                  )}
                </div>
              )}
            </div>
          );
        })}
    </div>
  );
}
