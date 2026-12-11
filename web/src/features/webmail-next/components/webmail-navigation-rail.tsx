import {
  getAccountColorClass,
  parseSourceFolder,
  sourceAccountKey,
  sourceFolderKey,
  type SourceAccount,
} from "../mail-sources";
import { SourceAccountFolderList } from "./mail-source-view";
import { useRef, useState, type ReactElement } from "react";
import { useTranslation } from "react-i18next";
import {
  Inbox,
  FileText,
  Send,
  Clock,
  AlertOctagon,
  Trash2,
  Archive,
  SquarePen,
  Folder,
  FolderPlus,
  MoreHorizontal,
  AlarmClock,
  Tag,
  Plus,
  X,
  Pencil,
  Settings,
  ChevronDown,
  ChevronUp,
  type LucideIcon,
} from "lucide-react";
import { ConfirmDialog } from "@/components/ui/notice-dialog";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from "@/components/ui/tooltip";
import type {
  MailboxFolder,
  MailboxLabel,
} from "@/features/webmail/mailbox-api";
import {
  resolveSpecialFolder,
  SCHEDULED_VIEW,
  SNOOZED_VIEW,
} from "../lib/special-folders";
import {
  WebmailFolderContextMenu,
  type FolderMenuState,
} from "./webmail-folder-context-menu";
import { isHiddenInternalFolder, sameMailbox } from "../lib/folder-names";
import { MAILBOX_DRAG_TYPE } from "./webmail-message-list";

function CollapsedTooltip({
  enabled,
  label,
  children,
}: {
  enabled: boolean;
  label: string;
  children: ReactElement;
}) {
  if (!enabled) return children;
  return (
    <Tooltip>
      <TooltipTrigger asChild>{children}</TooltipTrigger>
      <TooltipContent side="right">{label}</TooltipContent>
    </Tooltip>
  );
}

interface WebmailNavigationRailProps {
  isCollapsed: boolean;
  activeFolder: string;
  onFolderAction?: (
    action: "read" | "expunge",
    folder: FolderMenuState,
  ) => void;
  onSelectFolder: (folderEnc: string) => void;
  folders: MailboxFolder[];
  onCompose: () => void;
  inboxUnread?: number;
  quota?: { used_bytes: number; quota_bytes: number } | null;
  /** P1-2: move dropped UIDs; resolves false when the move failed. */
  onDropUids?: (
    folderEnc: string,
    uids: number[],
  ) => Promise<boolean> | boolean;
  /** P1-7: create a folder; resolves to null on failure. */
  onCreateFolder?: (name: string) => Promise<MailboxFolder | null>;
  /** P1-7: rename a custom folder; resolves to false on failure. */
  onRenameFolder?: (
    nameEnc: string,
    name: string,
  ) => Promise<boolean> | boolean;
  /** P1-7: delete a custom folder (messages go with it). */
  onDeleteFolder?: (nameEnc: string) => Promise<boolean> | boolean;
  /** P1-7: confirm dialog element selector rendered by the workbench. */
  deleteConfirmSlot?: (props: {
    open: boolean;
    folderName: string;
    onCancel: () => void;
    onConfirm: () => void;
  }) => React.ReactNode;
  labels?: MailboxLabel[];
  activeLabelKeyword?: string | null;
  onSelectLabel?: (keyword: string) => void;
  onCreateLabel?: (name: string, colorIdx: number) => Promise<void> | void;
  onUpdateLabel?: (
    id: number,
    patch: { name?: string; color_idx?: number },
  ) => Promise<void> | void;
  onDeleteLabel?: (id: number) => Promise<void> | void;
  sourceAccounts?: SourceAccount[];
  mailboxAddress?: string;
  mailboxScope?: string;
  onOpenAccountSettings?: () => void;
}

const SYSTEM: Array<{
  flag: string;
  fallback: string;
  labelKey: string;
  icon: LucideIcon;
  testId: string;
}> = [
  {
    flag: "\\Inbox",
    fallback: "INBOX",
    labelKey: "webmail_next.inbox",
    icon: Inbox,
    testId: "inbox",
  },
  {
    flag: "\\Drafts",
    fallback: "Drafts",
    labelKey: "webmail_next.drafts",
    icon: FileText,
    testId: "drafts",
  },
  {
    flag: "\\Sent",
    fallback: "Sent",
    labelKey: "webmail_next.sent",
    icon: Send,
    testId: "sent",
  },
  {
    flag: "\\Junk",
    fallback: "Junk",
    labelKey: "webmail_next.junk",
    icon: AlertOctagon,
    testId: "junk",
  },
  {
    flag: "\\Trash",
    fallback: "Trash",
    labelKey: "webmail_next.trash",
    icon: Trash2,
    testId: "trash",
  },
  {
    flag: "\\Archive",
    fallback: "Archive",
    labelKey: "webmail_next.archive",
    icon: Archive,
    testId: "archive",
  },
];

function formatBytes(value: number): string {
  if (!Number.isFinite(value) || value < 0) return "";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let size = value;
  let unit = 0;
  while (size >= 1024 && unit < units.length - 1) {
    size /= 1024;
    unit += 1;
  }
  const digits = unit === 0 ? 0 : 1;
  return `${size.toFixed(digits)} ${units[unit]}`;
}

export function WebmailNavigationRail({
  isCollapsed,
  activeFolder,
  onSelectFolder,
  onFolderAction,
  folders,
  onCompose,
  inboxUnread = 0,
  quota = null,
  onDropUids,
  onCreateFolder,
  onRenameFolder,
  onDeleteFolder,
  deleteConfirmSlot,
  labels = [],
  activeLabelKeyword = null,
  onSelectLabel,
  onCreateLabel,
  onUpdateLabel,
  onDeleteLabel,
  sourceAccounts = [],
  mailboxAddress = "",
  mailboxScope = "",
  onOpenAccountSettings,
}: WebmailNavigationRailProps) {
  const { t } = useTranslation();
  const [accountsExpanded, setAccountsExpanded] = useState(false);
  const [labelFormOpen, setLabelFormOpen] = useState(false);
  const [newLabelName, setNewLabelName] = useState("");
  const [newLabelColor, setNewLabelColor] = useState(0);
  const [editingLabelId, setEditingLabelId] = useState<number | null>(null);
  const [editingLabelName, setEditingLabelName] = useState("");
  const [editingLabelColor, setEditingLabelColor] = useState(0);
  const [pendingDeleteLabel, setPendingDeleteLabel] =
    useState<MailboxLabel | null>(null);
  const resolved = SYSTEM.map((item) => ({
    ...item,
    folder: resolveSpecialFolder(folders, item.flag, item.fallback),
  })).filter((item) => item.folder);
  const primaryInboxEnc =
    resolved.find((item) => item.flag === "\\Inbox")?.folder?.name_enc ??
    "INBOX";
  const activeSource = parseSourceFolder(activeFolder, sourceAccounts);
  const activeSourceAccount = activeSource?.account ?? null;
  const primaryLabel = mailboxAddress || t("webmail_next.inbox");
  const primaryColorClass = getAccountColorClass(null, sourceAccounts);
  const maxVisibleAccounts = 4;
  const hasOverflowAccounts = 1 + sourceAccounts.length > maxVisibleAccounts;
  const visibleExternalAccounts =
    accountsExpanded || !hasOverflowAccounts
      ? sourceAccounts
      : sourceAccounts.slice(0, maxVisibleAccounts - 1);
  const hiddenAccountCount =
    sourceAccounts.length - visibleExternalAccounts.length;
  const systemEnc = new Set(
    resolved.map((item) => item.folder?.name_enc.toLowerCase()),
  );
  const trashFolder =
    resolved.find((item) => item.flag === "\\Trash")?.folder ?? null;
  const custom = folders.filter(
    (folder) =>
      !systemEnc.has(folder.name_enc.toLowerCase()) &&
      !isHiddenInternalFolder(folder, trashFolder),
  );
  const showQuota =
    quota != null &&
    Number.isFinite(quota.used_bytes) &&
    Number.isFinite(quota.quota_bytes) &&
    quota.quota_bytes > 0;
  const quotaPercent = showQuota
    ? Math.round((quota.used_bytes / quota.quota_bytes) * 100)
    : 0;
  const quotaText = showQuota
    ? `${formatBytes(quota.used_bytes)} / ${formatBytes(quota.quota_bytes)}`
    : "";

  // P1-2: drag hover state and payload reader.
  const [dropTargetEnc, setDropTargetEnc] = useState<string | null>(null);
  // P1-7: inline create input, rename state, delete confirm, folder menu.
  const [createOpen, setCreateOpen] = useState(false);
  const [createName, setCreateName] = useState("");
  const [renaming, setRenaming] = useState<{
    nameEnc: string;
    name: string;
  } | null>(null);
  const [renameValue, setRenameValue] = useState("");
  const [folderMenu, setFolderMenu] = useState<FolderMenuState | null>(null);
  const [deletePending, setDeletePending] = useState<{
    nameEnc: string;
    name: string;
  } | null>(null);
  const creating = useRef(false);
  const savingRename = useRef(false);

  const readDraggedUids = (event: React.DragEvent): number[] => {
    try {
      const raw = event.dataTransfer.getData(MAILBOX_DRAG_TYPE);
      if (!raw) return [];
      const parsed: unknown = JSON.parse(raw);
      if (!Array.isArray(parsed)) return [];
      return parsed.filter((item): item is number => typeof item === "number");
    } catch {
      return [];
    }
  };

  const itemClass = (active: boolean, hasMenu = false) =>
    `w-full h-auto justify-start flex items-center gap-3 px-3 py-2 rounded-md text-xs transition-colors ${
      hasMenu && !isCollapsed ? "group-hover:pr-7 group-focus-within:pr-7" : ""
    } ${
      active
        ? "bg-[var(--um-row-selected)] text-[var(--um-ink)] font-semibold"
        : "font-normal text-[var(--um-ink)] hover:bg-[var(--um-row-hover)]"
    }`;

  const folderMenuHandlers = (
    folder: MailboxFolder,
    name: string,
    system = false,
    trash = false,
  ) => {
    if (system && !onFolderAction) return {};
    const open = (x: number, y: number) =>
      setFolderMenu({ nameEnc: folder.name_enc, name, system, trash, x, y });
    return {
      onContextMenu: (event: React.MouseEvent<HTMLButtonElement>) => {
        event.preventDefault();
        open(event.clientX, event.clientY);
      },
      onKeyDown: (event: React.KeyboardEvent<HTMLButtonElement>) => {
        if (
          event.key !== "ContextMenu" &&
          !(event.shiftKey && event.key === "F10")
        )
          return;
        event.preventDefault();
        event.stopPropagation();
        const rect = event.currentTarget.getBoundingClientRect();
        open(rect.left, rect.bottom);
      },
    };
  };

  const moreFolderActions = (
    folder: MailboxFolder,
    name: string,
    system = false,
    trash = false,
  ) =>
    !isCollapsed &&
    (!system || onFolderAction) && (
      <Button
        type="button"
        variant="ghost"
        size="icon"
        aria-haspopup="menu"
        aria-label={t("webmail_next.folder_menu_label", { folder: name })}
        className="absolute right-1.5 top-1/2 -translate-y-1/2 h-5 w-5 shrink-0 rounded p-0.5 opacity-0 group-hover:opacity-100 group-focus-within:opacity-100 [@media(hover:none)]:opacity-100 hover:bg-[var(--um-row-active)]"
        onClick={(event) => {
          const rect = event.currentTarget.getBoundingClientRect();
          setFolderMenu({
            nameEnc: folder.name_enc,
            name,
            system,
            trash,
            x: rect.left,
            y: rect.bottom,
          });
        }}
      >
        <MoreHorizontal className="w-4 h-4" />
      </Button>
    );

  const dropHandlers = (folderEnc: string) =>
    onDropUids
      ? {
          onDragOver: (event: React.DragEvent) => {
            if (!event.dataTransfer.types.includes(MAILBOX_DRAG_TYPE)) return;
            event.preventDefault();
            event.dataTransfer.dropEffect = "move";
            setDropTargetEnc(folderEnc);
          },
          onDragLeave: () =>
            setDropTargetEnc((current) =>
              current === folderEnc ? null : current,
            ),
          onDrop: async (event: React.DragEvent) => {
            event.preventDefault();
            setDropTargetEnc(null);
            const uids = readDraggedUids(event);
            if (uids.length === 0) return;
            const ok = await onDropUids?.(folderEnc, uids);
            if (ok === false) {
              // Failure keeps the list as-is (source rows never moved).
              return;
            }
          },
        }
      : {};

  const submitCreate = async () => {
    if (creating.current) return;
    const name = createName.trim();
    if (!name || !onCreateFolder) {
      setCreateOpen(false);
      setCreateName("");
      return;
    }
    creating.current = true;
    try {
      const created = await onCreateFolder(name);
      if (created) {
        setCreateOpen(false);
        setCreateName("");
        onSelectFolder(created.name_enc);
      }
    } finally {
      creating.current = false;
    }
  };

  const submitRename = async () => {
    if (!renaming || savingRename.current) return;
    const name = renameValue.trim();
    if (!name || name === renaming.name) {
      setRenaming(null);
      return;
    }
    savingRename.current = true;
    try {
      if (await onRenameFolder?.(renaming.nameEnc, name)) setRenaming(null);
    } finally {
      savingRename.current = false;
    }
  };

  return (
    <TooltipProvider delayDuration={250}>
      <aside
        data-testid="webmail-navigation-rail"
        data-collapsed={isCollapsed ? "true" : "false"}
        data-um-sidebar=""
        className={`um-sidebar border-r border-[var(--um-border)] bg-[var(--um-ground)] flex flex-col justify-between transition-all duration-200 shrink-0 select-none ${
          isCollapsed ? "w-16 items-center" : "w-56"
        }`}
      >
        <div className="p-3 pb-0 w-full shrink-0">
          <CollapsedTooltip
            enabled={isCollapsed}
            label={t("webmail_next.compose")}
          >
            <Button
              data-testid="webmail-compose-button"
              type="button"
              onClick={onCompose}
              className={`w-full flex items-center justify-center gap-2 bg-[var(--um-cta)] hover:bg-[var(--um-cta)] text-[var(--um-cta-foreground)] font-medium rounded-lg hover:brightness-105 active:brightness-95 transition-all focus-visible:outline focus-visible:outline-2 focus-visible:outline-[var(--brand-primary)] focus-visible:outline-offset-2 ${
                isCollapsed ? "h-10 px-0" : "h-10 px-4"
              }`}
              aria-label={t("webmail_next.compose")}
              title={t("webmail_next.compose")}
            >
              <SquarePen className="w-4 h-4 shrink-0" />
              {!isCollapsed && (
                <span className="text-sm font-semibold">
                  {t("webmail_next.compose")}
                </span>
              )}
            </Button>
          </CollapsedTooltip>
        </div>

        <div className="flex-1 min-h-0 overflow-y-auto px-3 pb-3 w-full">
          {sourceAccounts.length > 0 && (
            <section
              data-testid="account-switcher"
              aria-label={t("workspace.mail_sources.accounts")}
              className="mt-3 pb-2.5 border-b border-[var(--um-border)] space-y-1"
            >
              {!isCollapsed ? (
                <>
                  <div className="px-2 flex items-center justify-between text-[11px] font-medium text-[var(--um-ink-secondary)]">
                    <span className="truncate">
                      {t("workspace.mail_sources.accounts")}
                    </span>
                    {onOpenAccountSettings && (
                      <Button
                        type="button"
                        variant="ghost"
                        size="icon"
                        data-testid="account-switcher-settings"
                        onClick={onOpenAccountSettings}
                        className="h-5 w-5 p-0.5 rounded text-[var(--um-ink-secondary)] hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)]"
                        aria-label={t("webmail_next.settings")}
                        title={t("webmail_next.settings")}
                      >
                        <Settings className="w-3.5 h-3.5" />
                      </Button>
                    )}
                  </div>
                  <div className="space-y-0.5">
                    <Button
                      type="button"
                      variant="ghost"
                      data-testid="account-switcher-primary"
                      aria-current={
                        activeSourceAccount === null ? "true" : undefined
                      }
                      title={primaryLabel}
                      onClick={() => onSelectFolder(primaryInboxEnc)}
                      className={`w-full h-auto justify-start flex items-center gap-2 px-2 py-1.5 rounded-md text-xs transition-colors ${
                        activeSourceAccount === null
                          ? "bg-[var(--um-row-selected)] text-[var(--um-ink)] font-semibold"
                          : "font-normal text-[var(--um-ink)] hover:bg-[var(--um-row-hover)]"
                      }`}
                    >
                      <span
                        aria-hidden="true"
                        data-testid="account-bar-primary"
                        className={`w-[3px] h-4 rounded-full shrink-0 ${primaryColorClass}`}
                      />
                      <span className="flex-1 truncate text-left">
                        {primaryLabel}
                      </span>
                      {inboxUnread > 0 && (
                        <span
                          data-testid="account-primary-unread"
                          className="px-1.5 py-0.5 rounded-full text-[11px] bg-[var(--um-ink)] text-[var(--um-cta-foreground)] font-bold tabular-nums leading-none shrink-0"
                        >
                          {inboxUnread}
                        </span>
                      )}
                    </Button>
                    {visibleExternalAccounts.map((account) => {
                      const accKey = sourceAccountKey(account);
                      const isActive =
                        activeSourceAccount !== null &&
                        sourceAccountKey(activeSourceAccount) === accKey;
                      const colorClass = getAccountColorClass(
                        account,
                        sourceAccounts,
                      );
                      const label =
                        account.email || account.displayName || account.id;
                      const unread =
                        typeof account.unreadCount === "number" &&
                        account.unreadCount > 0
                          ? account.unreadCount
                          : 0;
                      return (
                        <Button
                          key={accKey}
                          type="button"
                          variant="ghost"
                          data-testid={`account-switcher-${account.id}`}
                          aria-current={isActive ? "true" : undefined}
                          title={
                            account.displayName &&
                            account.displayName !== account.email
                              ? `${account.displayName} (${account.email})`
                              : label
                          }
                          onClick={() =>
                            onSelectFolder(sourceFolderKey(account, "INBOX"))
                          }
                          className={`w-full h-auto justify-start flex items-center gap-2 px-2 py-1.5 rounded-md text-xs transition-colors ${
                            isActive
                              ? "bg-[var(--um-row-selected)] text-[var(--um-ink)] font-semibold"
                              : "font-normal text-[var(--um-ink)] hover:bg-[var(--um-row-hover)]"
                          }`}
                        >
                          <span
                            aria-hidden="true"
                            data-testid={`account-bar-${account.id}`}
                            className={`w-[3px] h-4 rounded-full shrink-0 ${colorClass}`}
                          />
                          <span className="flex-1 truncate text-left">
                            {label}
                          </span>
                          {unread > 0 && (
                            <span
                              data-testid={`account-unread-${account.id}`}
                              className="px-1.5 py-0.5 rounded-full text-[11px] bg-[var(--um-ink)] text-[var(--um-cta-foreground)] font-bold tabular-nums leading-none shrink-0"
                            >
                              {unread}
                            </span>
                          )}
                        </Button>
                      );
                    })}
                    {hasOverflowAccounts && (
                      <Button
                        type="button"
                        variant="ghost"
                        data-testid="account-switcher-toggle"
                        aria-expanded={accountsExpanded}
                        onClick={() => setAccountsExpanded((prev) => !prev)}
                        className="w-full h-auto justify-start flex items-center gap-1.5 px-2 py-1 rounded-md text-[11px] font-normal text-[var(--um-ink-secondary)] hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)]"
                      >
                        {accountsExpanded ? (
                          <>
                            <ChevronUp className="w-3.5 h-3.5 shrink-0" />
                            <span>{t("action.collapse")}</span>
                          </>
                        ) : (
                          <>
                            <ChevronDown className="w-3.5 h-3.5 shrink-0" />
                            <span>
                              {t("webmail_next.expand")} (+{hiddenAccountCount})
                            </span>
                          </>
                        )}
                      </Button>
                    )}
                  </div>
                </>
              ) : (
                <div className="flex flex-col items-center gap-1">
                  <CollapsedTooltip enabled label={primaryLabel}>
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon"
                      data-testid="account-switcher-primary"
                      aria-label={primaryLabel}
                      aria-current={
                        activeSourceAccount === null ? "true" : undefined
                      }
                      onClick={() => onSelectFolder(primaryInboxEnc)}
                      className={`h-7 w-7 rounded-md ${
                        activeSourceAccount === null
                          ? "bg-[var(--um-row-selected)]"
                          : "hover:bg-[var(--um-row-hover)]"
                      }`}
                    >
                      <span
                        aria-hidden="true"
                        className={`w-[3px] h-4 rounded-full ${primaryColorClass}`}
                      />
                    </Button>
                  </CollapsedTooltip>
                  {visibleExternalAccounts.map((account) => {
                    const accKey = sourceAccountKey(account);
                    const isActive =
                      activeSourceAccount !== null &&
                      sourceAccountKey(activeSourceAccount) === accKey;
                    const colorClass = getAccountColorClass(
                      account,
                      sourceAccounts,
                    );
                    const collapsedLabel =
                      account.email || account.displayName || account.id;
                    return (
                      <CollapsedTooltip
                        key={accKey}
                        enabled
                        label={collapsedLabel}
                      >
                        <Button
                          type="button"
                          variant="ghost"
                          size="icon"
                          data-testid={`account-switcher-${account.id}`}
                          aria-label={collapsedLabel}
                          aria-current={isActive ? "true" : undefined}
                          onClick={() =>
                            onSelectFolder(sourceFolderKey(account, "INBOX"))
                          }
                          className={`h-7 w-7 rounded-md ${
                            isActive
                              ? "bg-[var(--um-row-selected)]"
                              : "hover:bg-[var(--um-row-hover)]"
                          }`}
                        >
                          <span
                            aria-hidden="true"
                            className={`w-[3px] h-4 rounded-full ${colorClass}`}
                          />
                        </Button>
                      </CollapsedTooltip>
                    );
                  })}
                </div>
              )}
            </section>
          )}

          {activeSourceAccount ? (
            <SourceAccountFolderList
              account={activeSourceAccount}
              activeFolder={activeFolder}
              isCollapsed={isCollapsed}
              onSelectFolder={onSelectFolder}
              mailbox={mailboxScope || mailboxAddress.toLowerCase()}
            />
          ) : (
            <>
              <nav className="mt-4 space-y-0.5 w-full">
                {resolved.map((item) => {
                  const folder = item.folder;
                  if (!folder) return null;
                  const Icon = item.icon;
                  const isActive = sameMailbox(activeFolder, folder.name_enc);
                  const isInbox = item.flag === "\\Inbox";
                  const unread = folder.unseen ?? (isInbox ? inboxUnread : 0);
                  const hasMenu = !isCollapsed && Boolean(onFolderAction);
                  const systemLabel = `${t(item.labelKey)}${unread > 0 ? ` (${unread})` : ""}`;
                  return (
                    <div
                      className="group relative flex items-center"
                      key={item.testId}
                    >
                      <CollapsedTooltip
                        enabled={isCollapsed}
                        label={systemLabel}
                      >
                        <Button
                          data-testid={`nav-folder-${item.testId}`}
                          type="button"
                          variant="ghost"
                          onClick={() => onSelectFolder(folder.name_enc)}
                          aria-current={isActive ? "page" : undefined}
                          className={itemClass(isActive, hasMenu)}
                          style={
                            dropTargetEnc === folder.name_enc
                              ? { backgroundColor: "var(--um-row-active)" }
                              : undefined
                          }
                          title={t(item.labelKey)}
                          {...folderMenuHandlers(
                            folder,
                            t(item.labelKey),
                            true,
                            item.flag === "\\Trash",
                          )}
                          {...dropHandlers(folder.name_enc)}
                        >
                          <Icon className="w-4 h-4 shrink-0" />
                          {!isCollapsed && (
                            <div className="flex-1 flex items-center justify-between overflow-hidden">
                              <span className="truncate">
                                {t(item.labelKey)}
                              </span>
                              {unread > 0 && (
                                <span
                                  data-testid={
                                    isInbox
                                      ? "inbox-unread-badge"
                                      : "folder-unread-badge"
                                  }
                                  className="px-1.5 py-0.5 rounded-full text-xs bg-[var(--um-ink)] text-[var(--um-cta-foreground)] font-bold tabular-nums leading-none"
                                >
                                  {unread}
                                </span>
                              )}
                            </div>
                          )}
                        </Button>
                      </CollapsedTooltip>
                      {moreFolderActions(
                        folder,
                        t(item.labelKey),
                        true,
                        item.flag === "\\Trash",
                      )}
                    </div>
                  );
                })}

                <CollapsedTooltip
                  enabled={isCollapsed}
                  label={t("webmail_next.scheduled")}
                >
                  <Button
                    data-testid="nav-folder-scheduled"
                    type="button"
                    variant="ghost"
                    onClick={() => onSelectFolder(SCHEDULED_VIEW)}
                    className={itemClass(activeFolder === SCHEDULED_VIEW)}
                    title={t("webmail_next.scheduled")}
                  >
                    <Clock className="w-4 h-4 shrink-0" />
                    {!isCollapsed && (
                      <span className="truncate">
                        {t("webmail_next.scheduled")}
                      </span>
                    )}
                  </Button>
                </CollapsedTooltip>

                <CollapsedTooltip
                  enabled={isCollapsed}
                  label={t("webmail_next.folder_snoozed", "Snoozed")}
                >
                  <Button
                    data-testid="nav-folder-snoozed"
                    type="button"
                    variant="ghost"
                    onClick={() => onSelectFolder(SNOOZED_VIEW)}
                    className={itemClass(activeFolder === SNOOZED_VIEW)}
                    title={t("webmail_next.folder_snoozed", "Snoozed")}
                  >
                    <AlarmClock className="w-4 h-4 shrink-0" />
                    {!isCollapsed && (
                      <span className="truncate">
                        {t("webmail_next.folder_snoozed", "Snoozed")}
                      </span>
                    )}
                  </Button>
                </CollapsedTooltip>
              </nav>

              {(custom.length > 0 || (onCreateFolder && !isCollapsed)) && (
                <div className="mt-3 pt-3 border-t border-[var(--um-border)] space-y-1">
                  {!isCollapsed && (
                    <div className="px-2 pb-1 text-xs font-medium text-[var(--um-ink-secondary)]">
                      {t("page.webmail.folders", "Folders")}
                    </div>
                  )}
                  <div className="space-y-0.5 w-full">
                    {custom.map((folder) =>
                      renaming?.nameEnc === folder.name_enc ? (
                        <Input
                          key={folder.name_enc}
                          data-testid="folder-rename-input"
                          autoFocus
                          value={renameValue}
                          onChange={(event) =>
                            setRenameValue(event.target.value)
                          }
                          onBlur={submitRename}
                          onKeyDown={(event) => {
                            if (event.key === "Enter") void submitRename();
                            if (event.key === "Escape") setRenaming(null);
                          }}
                          className="w-full h-auto px-2 py-1.5 rounded-md border-[var(--um-border-strong)] text-xs bg-[var(--um-surface)] shadow-none"
                          aria-label={t("webmail_next.rename_folder")}
                        />
                      ) : (
                        <div
                          className="group relative flex items-center"
                          key={folder.name_enc}
                        >
                          <CollapsedTooltip
                            enabled={isCollapsed}
                            label={`${folder.name}${folder.unseen ? ` (${folder.unseen})` : ""}`}
                          >
                            <Button
                              data-testid={`nav-folder-${folder.name_enc}`}
                              type="button"
                              variant="ghost"
                              onClick={() => onSelectFolder(folder.name_enc)}
                              {...folderMenuHandlers(folder, folder.name)}
                              className={itemClass(
                                sameMailbox(activeFolder, folder.name_enc),
                                true,
                              )}
                              style={
                                dropTargetEnc === folder.name_enc
                                  ? { backgroundColor: "var(--um-row-active)" }
                                  : undefined
                              }
                              title={folder.name}
                              {...dropHandlers(folder.name_enc)}
                            >
                              <Folder className="w-4 h-4 shrink-0" />
                              {!isCollapsed && (
                                <div className="flex-1 flex items-center justify-between overflow-hidden">
                                  <span className="truncate">
                                    {folder.name}
                                  </span>
                                  {!!folder.unseen && (
                                    <span
                                      data-testid="folder-unread-badge"
                                      className="px-1.5 py-0.5 rounded-full text-xs bg-[var(--um-ink)] text-[var(--um-cta-foreground)] font-bold tabular-nums leading-none"
                                    >
                                      {folder.unseen}
                                    </span>
                                  )}
                                </div>
                              )}
                            </Button>
                          </CollapsedTooltip>
                          {moreFolderActions(folder, folder.name)}
                        </div>
                      ),
                    )}
                  </div>

                  {/* P1-7: create folder at the bottom of the folder list. */}
                  {onCreateFolder && !isCollapsed && (
                    <div className="pt-0.5">
                      {createOpen ? (
                        <Input
                          data-testid="folder-create-input"
                          autoFocus
                          value={createName}
                          placeholder={t("webmail_next.new_folder")}
                          aria-label={t("webmail_next.new_folder")}
                          onChange={(event) =>
                            setCreateName(event.target.value)
                          }
                          onBlur={() => void submitCreate()}
                          onKeyDown={(event) => {
                            if (event.key === "Enter") void submitCreate();
                            if (event.key === "Escape") {
                              setCreateOpen(false);
                              setCreateName("");
                            }
                          }}
                          className="w-full h-auto px-2 py-1.5 rounded-md border-[var(--um-border-strong)] text-xs bg-[var(--um-surface)] shadow-none"
                        />
                      ) : (
                        <Button
                          data-testid="folder-create-button"
                          type="button"
                          variant="ghost"
                          onClick={() => {
                            setCreateName("");
                            setCreateOpen(true);
                          }}
                          className="w-full h-auto justify-start flex items-center gap-2 px-3 py-2 rounded-md text-xs font-normal text-[var(--um-ink-secondary)] hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)]"
                        >
                          <FolderPlus className="w-4 h-4 shrink-0" />
                          <span className="truncate">
                            {t("webmail_next.new_folder")}
                          </span>
                        </Button>
                      )}
                    </div>
                  )}
                </div>
              )}

              {!isCollapsed &&
                (onSelectLabel || labels.length > 0 || onCreateLabel) && (
                  <div className="mt-4 pt-3 border-t border-[var(--um-border)] space-y-1">
                    <div className="px-2 flex items-center justify-between text-xs font-medium text-[var(--um-ink-secondary)]">
                      <span className="flex items-center gap-1.5">
                        <Tag className="w-3.5 h-3.5" />
                        <span>{t("webmail_next.labels_title", "Labels")}</span>
                      </span>
                      {onCreateLabel && (
                        <Button
                          type="button"
                          variant="ghost"
                          size="icon"
                          data-testid="label-create-toggle"
                          onClick={() => setLabelFormOpen((o) => !o)}
                          className="h-5 w-5 p-0.5 rounded hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)]"
                          title={t("webmail_next.label_new", "New label")}
                          aria-label={t("webmail_next.label_new", "New label")}
                        >
                          <Plus className="w-3.5 h-3.5" />
                        </Button>
                      )}
                    </div>

                    {labelFormOpen && onCreateLabel && (
                      <form
                        className="p-2 rounded-md border border-[var(--um-border)] bg-[var(--um-surface)] space-y-2"
                        onSubmit={(e) => {
                          e.preventDefault();
                          const name = newLabelName.trim();
                          if (!name) return;
                          void onCreateLabel(name, newLabelColor);
                          setNewLabelName("");
                          setLabelFormOpen(false);
                        }}
                      >
                        <Input
                          type="text"
                          value={newLabelName}
                          onChange={(e) => setNewLabelName(e.target.value)}
                          placeholder={t(
                            "webmail_next.label_name_ph",
                            "Label name",
                          )}
                          className="w-full h-7 px-2 rounded border-[var(--um-border)] bg-[var(--um-ground)] text-xs text-[var(--um-ink)] shadow-none focus-visible:ring-0 focus:border-[var(--brand-primary)]"
                        />
                        <div className="flex items-center justify-between gap-1">
                          <div className="flex items-center gap-1">
                            {[0, 1, 2, 3, 4, 5, 6, 7].map((idx) => (
                              <Button
                                key={idx}
                                type="button"
                                variant="ghost"
                                size="icon"
                                onClick={() => setNewLabelColor(idx)}
                                className={`w-3.5 h-3.5 p-0 rounded-full um-label-dot-${idx} ${
                                  newLabelColor === idx
                                    ? "ring-2 ring-offset-1 ring-[var(--um-ink)]"
                                    : ""
                                }`}
                                aria-label={`Color ${idx}`}
                              />
                            ))}
                          </div>
                          <Button
                            type="submit"
                            size="sm"
                            className="h-auto px-2 py-0.5 rounded bg-[var(--um-cta)] hover:bg-[var(--um-cta-hover)] text-[var(--um-cta-foreground)] text-xs font-medium"
                          >
                            {t("webmail_next.label_add", "Add")}
                          </Button>
                        </div>
                      </form>
                    )}

                    {labels.map((label) =>
                      editingLabelId === label.id && onUpdateLabel ? (
                        <form
                          key={label.id}
                          data-testid={`label-edit-form-${label.id}`}
                          className="p-2 rounded-md border border-[var(--um-border)] bg-[var(--um-surface)] space-y-2"
                          onSubmit={(e) => {
                            e.preventDefault();
                            const trimmed = editingLabelName.trim();
                            if (!trimmed) return;
                            void onUpdateLabel(label.id, {
                              name: trimmed,
                              color_idx: editingLabelColor,
                            });
                            setEditingLabelId(null);
                          }}
                        >
                          <Input
                            type="text"
                            value={editingLabelName}
                            onChange={(e) =>
                              setEditingLabelName(e.target.value)
                            }
                            aria-label={t(
                              "webmail_next.label_name_ph",
                              "Label name",
                            )}
                            className="w-full h-7 px-2 rounded border-[var(--um-border)] bg-[var(--um-ground)] text-xs text-[var(--um-ink)] shadow-none focus-visible:ring-0 focus:border-[var(--brand-primary)]"
                          />
                          <div className="flex items-center justify-between gap-1">
                            <div className="flex items-center gap-1">
                              {[0, 1, 2, 3, 4, 5, 6, 7].map((idx) => (
                                <Button
                                  key={idx}
                                  type="button"
                                  variant="ghost"
                                  size="icon"
                                  onClick={() => setEditingLabelColor(idx)}
                                  className={`w-3.5 h-3.5 p-0 rounded-full um-label-dot-${idx} ${
                                    editingLabelColor === idx
                                      ? "ring-2 ring-offset-1 ring-[var(--um-ink)]"
                                      : ""
                                  }`}
                                  aria-label={`Color ${idx}`}
                                />
                              ))}
                            </div>
                            <div className="flex items-center gap-1">
                              <Button
                                type="button"
                                variant="ghost"
                                size="sm"
                                onClick={() => setEditingLabelId(null)}
                                className="h-auto px-1.5 py-0.5 rounded text-xs font-normal text-[var(--um-ink-secondary)] hover:text-[var(--um-ink)]"
                              >
                                {t("action.cancel")}
                              </Button>
                              <Button
                                type="submit"
                                size="sm"
                                className="h-auto px-2 py-0.5 rounded bg-[var(--um-cta)] hover:bg-[var(--um-cta-hover)] text-[var(--um-cta-foreground)] text-xs font-medium"
                              >
                                {t("action.save", "Save")}
                              </Button>
                            </div>
                          </div>
                        </form>
                      ) : (
                        <div
                          key={label.id}
                          className={`group flex items-center justify-between rounded-md px-2 py-1 text-xs cursor-pointer transition-colors ${
                            activeLabelKeyword === label.keyword
                              ? "bg-[var(--um-row-active)] text-[var(--um-ink)] font-medium"
                              : "text-[var(--um-ink-secondary)] hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)]"
                          }`}
                          onClick={() => onSelectLabel?.(label.keyword)}
                        >
                          <span className="flex items-center gap-2 min-w-0">
                            <span
                              className={`w-2 h-2 rounded-full shrink-0 um-label-dot-${label.color_idx % 8}`}
                            />
                            <span className="truncate">{label.name}</span>
                          </span>
                          <span className="flex items-center gap-0.5 shrink-0">
                            {onUpdateLabel && (
                              <Button
                                type="button"
                                variant="ghost"
                                size="icon"
                                data-testid={`label-edit-${label.id}`}
                                onClick={(e) => {
                                  e.stopPropagation();
                                  setEditingLabelId(label.id);
                                  setEditingLabelName(label.name);
                                  setEditingLabelColor(label.color_idx % 8);
                                }}
                                className="h-4 w-4 opacity-70 sm:opacity-0 sm:group-hover:opacity-100 p-0.5 rounded hover:text-[var(--um-ink)]"
                                aria-label={t(
                                  "webmail_next.label_edit",
                                  "Edit label",
                                )}
                              >
                                <Pencil className="w-3 h-3" />
                              </Button>
                            )}
                            {onDeleteLabel && (
                              <Button
                                type="button"
                                variant="ghost"
                                size="icon"
                                data-testid={`label-delete-${label.id}`}
                                onClick={(e) => {
                                  e.stopPropagation();
                                  setPendingDeleteLabel(label);
                                }}
                                className="h-4 w-4 opacity-70 sm:opacity-0 sm:group-hover:opacity-100 p-0.5 rounded hover:text-[var(--um-danger-strong)]"
                                aria-label={t("webmail_next.delete", "Delete")}
                              >
                                <X className="w-3 h-3" />
                              </Button>
                            )}
                          </span>
                        </div>
                      ),
                    )}
                  </div>
                )}
            </>
          )}
        </div>

        {showQuota && !activeSourceAccount && !isCollapsed && (
          <div
            data-testid="webmail-quota-bar"
            className="p-4 border-t border-[var(--um-border)] bg-[var(--um-surface)]/60"
          >
            <div className="flex justify-between items-center text-xs text-[var(--um-ink-secondary)] mb-1.5 font-medium">
              <span>{t("webmail_next.storage")}</span>
              <span>{quotaPercent}%</span>
            </div>
            <div className="w-full h-1.5 bg-[var(--um-border)] rounded-full overflow-hidden">
              <div
                className={`h-full transition-all duration-300 ${
                  quotaPercent > 95
                    ? "bg-[var(--um-danger-strong)]"
                    : quotaPercent > 80
                      ? "bg-[var(--um-warning-strong)]"
                      : "bg-[var(--um-ink-secondary)]"
                }`}
                style={{
                  width: `${Math.min(100, Math.max(0, quotaPercent))}%`,
                }}
              />
            </div>
            <div className="mt-1 text-xs text-[var(--um-ink-secondary)] truncate">
              {quotaText}
            </div>
          </div>
        )}
        {showQuota && !activeSourceAccount && isCollapsed && (
          <div
            data-testid="webmail-quota-bar-mini"
            className="p-3 border-t border-[var(--um-border)] flex justify-center"
            title={quotaText}
          >
            <div className="w-2.5 h-2.5 rounded-full bg-[var(--um-ink-secondary)]" />
          </div>
        )}

        {/* P1-7: custom-folder context menu (rename/delete). System folders
          never receive this menu, so no delete path exists for them. */}
        <WebmailFolderContextMenu
          state={folderMenu}
          onFolderAction={onFolderAction}
          onRename={(nameEnc, currentName) => {
            setRenameValue(currentName);
            setRenaming({ nameEnc, name: currentName });
          }}
          onDelete={(nameEnc, name) => {
            setDeletePending({ nameEnc, name });
          }}
          onClose={() => setFolderMenu(null)}
        />
        {deleteConfirmSlot?.({
          open: deletePending !== null,
          folderName: deletePending?.name ?? "",
          onCancel: () => setDeletePending(null),
          onConfirm: () => {
            const pending = deletePending;
            setDeletePending(null);
            if (pending) void onDeleteFolder?.(pending.nameEnc);
          },
        })}
        <ConfirmDialog
          open={pendingDeleteLabel !== null}
          onOpenChange={(open) => {
            if (!open) setPendingDeleteLabel(null);
          }}
          title={t("webmail_next.label_delete_title", "Delete label")}
          description={t("webmail_next.label_delete_confirm", {
            defaultValue: 'Delete label "{{name}}"?',
            name: pendingDeleteLabel?.name ?? "",
          })}
          confirmLabel={t("webmail_next.delete", "Delete")}
          destructive
          onConfirm={async () => {
            const target = pendingDeleteLabel;
            setPendingDeleteLabel(null);
            if (target) await onDeleteLabel?.(target.id);
          }}
        />
      </aside>
    </TooltipProvider>
  );
}
