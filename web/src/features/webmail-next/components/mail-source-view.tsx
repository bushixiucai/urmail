import { workspaceKeys } from "@/lib/query/workspace-keys";
import {
  type ReactElement,
  type Ref,
  useImperativeHandle,
  useState,
} from "react";
import { useQuery, useInfiniteQuery, useMutation } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  AlertOctagon,
  Archive,
  FileText,
  Folder,
  Inbox,
  Send,
  Trash2,
  type LucideIcon,
} from "lucide-react";
import { Button } from "@/components/ui/button";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip";
import { sanitizeHtmlMail } from "@/features/webmail/sanitize-html-mail";
import {
  fileToOutgoingAttachment,
  type MailboxFolder,
} from "@/features/webmail/mailbox-api";
import { getFolderDisplayName } from "../lib/folder-names";
import {
  getAccountColorClass,
  mergeMailFeeds,
  parseSourceFolder,
  sourceAccountKey,
  sourceCall,
  sourceFolderKey,
  type Feed,
  type SourceAccount,
  type SourceFolder,
  type SourceMessage,
  type SourceDetail,
} from "../mail-sources";

function resolveSourceFolderIcon(folder: SourceFolder): LucideIcon {
  const flags = (folder.flags ?? []).map((f) => f.toLowerCase());
  const idLower = (folder.id || "").toLowerCase();
  const nameLower = (folder.name || "").toLowerCase();
  if (flags.includes("\\inbox") || idLower === "inbox" || nameLower === "inbox")
    return Inbox;
  if (
    flags.includes("\\drafts") ||
    idLower === "drafts" ||
    nameLower === "drafts"
  )
    return FileText;
  if (flags.includes("\\sent") || idLower === "sent" || nameLower === "sent")
    return Send;
  if (
    flags.includes("\\junk") ||
    idLower === "junk" ||
    idLower === "spam" ||
    nameLower === "junk" ||
    nameLower === "spam"
  )
    return AlertOctagon;
  if (flags.includes("\\trash") || idLower === "trash" || nameLower === "trash")
    return Trash2;
  if (
    flags.includes("\\archive") ||
    idLower === "archive" ||
    nameLower === "archive"
  )
    return Archive;
  return Folder;
}

function localizeSourceFolder(
  folder: SourceFolder,
  t: (key: string) => string,
): string {
  const asMailbox: MailboxFolder = {
    name: folder.name || folder.id,
    name_enc: folder.id,
    delimiter: "/",
    flags: folder.flags,
  };
  return getFolderDisplayName(folder.id, [asMailbox], t);
}

function FolderTooltip({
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

export function SourceAccountFolderList({
  account,
  activeFolder,
  isCollapsed,
  onSelectFolder,
  mailbox,
}: {
  account: SourceAccount;
  activeFolder: string;
  isCollapsed: boolean;
  onSelectFolder: (folder: string) => void;
  mailbox: string;
}) {
  const { t } = useTranslation();
  const foldersQuery = useQuery({
    queryKey: [
      ...workspaceKeys.appContributions(mailbox),
      "source-folders",
      account.source.plugin_id,
      account.source.id,
      account.id,
      account.email,
    ],
    queryFn: ({ signal }) =>
      sourceCall<{ folders: SourceFolder[] }>(
        account.source,
        "folders",
        { account_id: account.id },
        signal,
      ),
    retry: false,
  });

  if (foldersQuery.isPending) {
    return !isCollapsed ? (
      <div
        data-testid="source-folders-loading"
        className="mt-3 px-3 py-2 text-xs text-[var(--um-ink-secondary)]"
        role="status"
      >
        {t("state.loading")}
      </div>
    ) : null;
  }

  if (foldersQuery.isError) {
    return (
      <div
        data-testid="source-folders-error"
        className="mt-3 px-2 py-2 space-y-2 text-xs text-[var(--um-ink-secondary)]"
      >
        {!isCollapsed && <p role="alert">{t("error.SOURCE_UNAVAILABLE")}</p>}
        <Button
          type="button"
          variant="outline"
          size="sm"
          onClick={() => void foldersQuery.refetch()}
          className="h-7 px-2 text-xs"
        >
          {t("action.retry")}
        </Button>
      </div>
    );
  }

  const rawFolders = foldersQuery.data?.folders ?? [];
  const items: SourceFolder[] =
    rawFolders.length > 0 ? rawFolders : [{ id: "INBOX", name: "INBOX" }];

  return (
    <nav
      data-testid="source-account-folder-list"
      aria-label={account.displayName || account.email}
      className="mt-3 space-y-0.5 w-full"
    >
      {items.map((folder) => {
        const key = sourceFolderKey(account, folder.id);
        const isActive = activeFolder === key;
        const Icon = resolveSourceFolderIcon(folder);
        const label = localizeSourceFolder(folder, t);
        const unread =
          folder.unseen ?? folder.unread ?? folder.unread_count ?? 0;
        const tooltipLabel = `${label}${unread > 0 ? ` (${unread})` : ""}`;
        return (
          <FolderTooltip
            key={folder.id}
            enabled={isCollapsed}
            label={tooltipLabel}
          >
            <Button
              data-testid={`source-folder-${folder.id}`}
              type="button"
              variant="ghost"
              onClick={() => onSelectFolder(key)}
              aria-current={isActive ? "page" : undefined}
              title={label}
              className={`w-full h-auto justify-start flex items-center gap-3 px-3 py-2 rounded-md text-xs transition-colors ${
                isActive
                  ? "bg-[var(--um-row-selected)] text-[var(--um-ink)] font-semibold"
                  : "font-normal text-[var(--um-ink)] hover:bg-[var(--um-row-hover)]"
              }`}
            >
              <Icon className="w-4 h-4 shrink-0" />
              {!isCollapsed && (
                <div className="flex-1 flex items-center justify-between overflow-hidden">
                  <span className="truncate">{label}</span>
                  {unread > 0 && (
                    <span
                      data-testid="folder-unread-badge"
                      className="px-1.5 py-0.5 rounded-full text-xs bg-[var(--um-ink)] text-[var(--um-cta-foreground)] font-bold tabular-nums leading-none"
                    >
                      {unread}
                    </span>
                  )}
                </div>
              )}
            </Button>
          </FolderTooltip>
        );
      })}
    </nav>
  );
}

function mailKey(message: SourceMessage) {
  return JSON.stringify([
    message.account?.source.plugin_id,
    message.account?.source.id,
    message.account?.id,
    message.folder,
    message.id,
  ]);
}
export function MailSourceView({
  accounts,
  activeFolder,
  mailbox,
  q,
  onOpenFolders,
  composeRef,
}: {
  accounts: SourceAccount[];
  activeFolder: string;
  mailbox: string;
  q: string;
  onOpenFolders: () => void;
  composeRef: Ref<() => void>;
}) {
  const { t } = useTranslation();
  const [selected, setSelected] = useState<SourceMessage | null>(null);
  const [draft, setDraft] = useState<{
    accountKey: string;
    to: string;
    subject: string;
    text: string;
    inReplyTo?: string;
  } | null>(null);
  const [files, setFiles] = useState<File[]>([]);
  const activeSource = parseSourceFolder(activeFolder, accounts);
  const feeds: Feed[] = activeSource
    ? [
        {
          account: activeSource.account,
          folder: activeSource.folder,
          buffer: [],
        },
      ]
    : [];
  const accentClass = activeSource
    ? getAccountColorClass(activeSource.account, accounts)
    : "";
  const activeFolderLabel = activeSource
    ? getFolderDisplayName(activeSource.folder, [], t)
    : "";
  const page = useInfiniteQuery({
    queryKey: [
      ...workspaceKeys.appContributions(mailbox),
      "mail-source-list",
      activeFolder,
      q,
      feeds.map((f) =>
        f.account ? sourceFolderKey(f.account, f.folder) : "local",
      ),
    ],
    initialPageParam: feeds,
    queryFn: ({ pageParam, signal }) => mergeMailFeeds(pageParam, q, signal),
    getNextPageParam: (last) => last.next,
    retry: false,
    enabled: feeds.length > 0,
  });
  const detail = useQuery({
    queryKey: [
      ...workspaceKeys.appContributions(mailbox),
      "mail-source-detail",
      selected && mailKey(selected),
    ],
    enabled: Boolean(selected?.account),
    retry: false,
    queryFn: ({ signal }) =>
      sourceCall<{ message: SourceDetail }>(
        selected!.account!.source,
        "read",
        { account_id: selected!.account!.id, message_id: selected!.id },
        signal,
      ),
  });
  const operation = useMutation({
    mutationFn: async (action: "mark_read" | "mark_starred" | "delete") => {
      if (!selected?.account) return;
      await sourceCall(selected.account.source, action, {
        account_id: selected.account.id,
        ids: [selected.id],
        read: !selected.read,
        starred: !selected.starred,
      });
      if (action === "delete") setSelected(null);
      else
        setSelected({
          ...selected,
          ...(action === "mark_read"
            ? { read: !selected.read }
            : { starred: !selected.starred }),
        });
      await page.refetch();
    },
  });
  const attachment = useMutation({
    mutationFn: async (part: { part_id: string; filename: string }) => {
      if (!selected?.account) return;
      const data = await sourceCall<{ content_b64: string }>(
        selected.account.source,
        "attachment",
        {
          account_id: selected.account.id,
          message_id: selected.id,
          part_id: part.part_id,
        },
      );
      const bytes = Uint8Array.from(atob(data.content_b64), (char) =>
        char.charCodeAt(0),
      );
      const url = URL.createObjectURL(
        new Blob([bytes], { type: "application/octet-stream" }),
      );
      const a = document.createElement("a");
      a.href = url;
      a.download = part.filename;
      a.click();
      setTimeout(() => URL.revokeObjectURL(url), 1000);
    },
  });
  const sender = accounts.find(
    (account) => sourceAccountKey(account) === draft?.accountKey,
  );
  const send = useMutation({
    mutationFn: async () => {
      if (!draft) return;
      const account = sender;
      if (!account) throw new Error("SOURCE_UNAVAILABLE");
      const attachments = await Promise.all(
        files.map((file) => fileToOutgoingAttachment(file)),
      );
      await sourceCall(account.source, "send", {
        account_id: account.id,
        from: account.email,
        to: draft.to
          .split(/[,;]/)
          .map((s) => s.trim())
          .filter(Boolean),
        subject: draft.subject,
        text_body: draft.text,
        in_reply_to: draft.inReplyTo,
        attachments: attachments.map((file) => ({
          filename: file.filename,
          content_type: file.content_type,
          content_b64: file.content_base64,
        })),
      });
      setFiles([]);
      setDraft(null);
    },
  });
  const m = detail.isError ? undefined : detail.data?.message;
  const messages = page.isError
    ? []
    : (page.data?.pages.flatMap((p) => p.messages) ?? []);
  const startDraft = (reply: boolean) => {
    send.reset();
    setFiles([]);
    const target = reply ? selected?.account : activeSource?.account;
    if (!target) return;
    setDraft({
      accountKey: sourceAccountKey(target),
      to: reply ? m?.reply_to?.[0]?.email || m?.from?.[0]?.email || "" : "",
      subject:
        reply && m
          ? /^re:/i.test(m.subject)
            ? m.subject
            : "Re: " + m.subject
          : "",
      text: "",
      inReplyTo: reply ? m?.message_id : undefined,
    });
  };
  useImperativeHandle(composeRef, () => () => startDraft(false));
  return (
    <section
      data-testid="mail-source-view"
      className="flex min-w-0 flex-1 flex-col overflow-auto p-4 text-foreground"
    >
      <header className="mb-3 flex flex-wrap items-center gap-2">
        <Button
          size="sm"
          variant="outline"
          className="lg:hidden"
          onClick={onOpenFolders}
        >
          {t("page.webmail.folders")}
        </Button>
        <div className="mr-auto flex min-w-0 items-center gap-2">
          {activeSource && (
            <span
              aria-hidden="true"
              data-testid="mail-source-accent-bar"
              className={`h-5 w-[3px] shrink-0 rounded-full ${accentClass}`}
            />
          )}
          <div className="min-w-0">
            <h2 className="truncate font-semibold leading-tight">
              {activeFolderLabel || activeSource?.account.email}
            </h2>
            {activeSource && (
              <p className="truncate text-xs text-[var(--um-ink-secondary)]">
                {activeSource.account.displayName
                  ? `${activeSource.account.displayName} · ${activeSource.account.email}`
                  : activeSource.account.email}
              </p>
            )}
          </div>
        </div>
        <Button
          size="sm"
          disabled={!activeSource}
          onClick={() => startDraft(false)}
        >
          {t("webmail_next.compose")}
        </Button>
        <Button size="sm" variant="outline" onClick={() => void page.refetch()}>
          {t("action.refresh")}
        </Button>
      </header>
      {(page.isError ||
        detail.isError ||
        operation.isError ||
        send.isError ||
        attachment.isError ||
        !feeds.length) && <p role="alert">{t("error.SOURCE_UNAVAILABLE")}</p>}
      {draft ? (
        <form
          className="grid max-w-xl gap-3"
          onSubmit={(e) => {
            e.preventDefault();
            send.mutate();
          }}
        >
          <label>
            {t("workspace.mail_sources.from")}
            <select
              className="block w-full border p-2"
              value={draft.accountKey}
              onChange={(e) =>
                setDraft({ ...draft, accountKey: e.target.value })
              }
            >
              {accounts.map((a) => (
                <option
                  key={sourceFolderKey(a, "")}
                  value={sourceFolderKey(a, "")}
                >
                  {a.email}
                </option>
              ))}
            </select>
          </label>
          <label>
            {t("page.webmail.to")}
            <input
              className="block w-full border p-2"
              type="email"
              multiple
              required
              value={draft.to}
              onChange={(e) => setDraft({ ...draft, to: e.target.value })}
            />
          </label>
          <label>
            {t("workspace.mail_sources.subject")}
            <input
              className="block w-full border p-2"
              value={draft.subject}
              onChange={(e) => setDraft({ ...draft, subject: e.target.value })}
            />
          </label>
          <textarea
            aria-label={t("workspace.mail_sources.body")}
            className="min-h-36 border p-2"
            value={draft.text}
            onChange={(e) => setDraft({ ...draft, text: e.target.value })}
          />
          <input
            type="file"
            multiple
            aria-label={t("workspace.mail_sources.attachments")}
            onChange={(e) => setFiles(Array.from(e.target.files ?? []))}
          />
          <div className="flex gap-2">
            <Button disabled={send.isPending || !sender}>
              {t("action.send")}
            </Button>
            <Button
              type="button"
              variant="outline"
              disabled={send.isPending}
              onClick={() => setDraft(null)}
            >
              {t("action.cancel")}
            </Button>
          </div>
        </form>
      ) : selected ? (
        <>
          <div className="flex flex-wrap gap-2">
            <Button
              variant="outline"
              size="sm"
              onClick={() => setSelected(null)}
            >
              {t("action.back")}
            </Button>
            <Button
              variant="outline"
              size="sm"
              disabled={!m}
              onClick={() => startDraft(true)}
            >
              {t("webmail_next.reply")}
            </Button>
            <Button
              variant="outline"
              size="sm"
              disabled={operation.isPending}
              onClick={() => operation.mutate("mark_read")}
            >
              {t(
                selected.read
                  ? "webmail_next.mark_unread"
                  : "webmail_next.mark_read",
              )}
            </Button>
            <Button
              variant="outline"
              size="sm"
              disabled={operation.isPending}
              onClick={() => operation.mutate("mark_starred")}
            >
              {t(
                selected.starred
                  ? "workspace.mail_sources.unstar"
                  : "webmail_next.star",
              )}
            </Button>
            <Button
              variant="outline"
              size="sm"
              disabled={operation.isPending}
              onClick={() => operation.mutate("delete")}
            >
              {t("action.delete")}
            </Button>
          </div>
          <h3 className="mt-4 text-lg font-semibold">{selected.subject}</h3>
          <p className="mb-3 text-sm">
            {selected.from.map((a) => a.email).join(", ")}
          </p>
          {m?.text_body ? (
            <p className="whitespace-pre-wrap">{m.text_body}</p>
          ) : m?.html_body ? (
            <iframe
              sandbox=""
              referrerPolicy="no-referrer"
              title={selected.subject}
              className="min-h-72"
              srcDoc={sanitizeHtmlMail(m.html_body)}
            />
          ) : null}
          {m?.attachments?.map((part) => (
            <Button
              key={part.part_id}
              variant="link"
              onClick={() => attachment.mutate(part)}
            >
              {part.filename}
            </Button>
          ))}
        </>
      ) : (
        <>
          <ul className="divide-y">
            {messages.map((msg) => (
              <li key={mailKey(msg)}>
                <button
                  type="button"
                  className="w-full py-2 text-left hover:bg-[var(--um-row-hover)] px-2 rounded transition-colors"
                  onClick={() => {
                    operation.reset();
                    attachment.reset();
                    setSelected(msg);
                  }}
                >
                  <strong
                    className={msg.read ? "font-normal" : "font-semibold"}
                  >
                    {msg.subject || t("page.webmail.no_subject")}
                  </strong>
                  <span className="block text-xs text-muted-foreground">
                    {msg.from.map((a) => a.name || a.email).join(", ")}
                  </span>
                </button>
              </li>
            ))}
          </ul>
          {page.hasNextPage && (
            <Button
              variant="outline"
              disabled={page.isFetchingNextPage}
              onClick={() => void page.fetchNextPage()}
            >
              {t("workspace.mail_sources.more")}
            </Button>
          )}
          {!page.isPending && !page.isError && messages.length === 0 && (
            <p>{t("workspace.mail_sources.empty")}</p>
          )}
        </>
      )}
    </section>
  );
}
