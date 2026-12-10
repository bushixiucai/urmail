import { workspaceKeys } from "@/lib/query/workspace-keys";
import { type Ref, useImperativeHandle, useState } from "react";
import { useQuery, useInfiniteQuery, useMutation } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { Button } from "@/components/ui/button";
import { sanitizeHtmlMail } from "@/features/webmail/sanitize-html-mail";
import {
  fileToOutgoingAttachment,
  getMailboxAddress,
} from "@/features/webmail/mailbox-api";
import {
  allSourcesInbox,
  mergeMailFeeds,
  sourceCall,
  sourceFolderKey,
  type Feed,
  type SourceAccount,
  type SourceMessage,
  type SourceDetail,
} from "../mail-sources";

export function SourceAccountFolders({
  account,
  selected,
  onSelect,
}: {
  account: SourceAccount;
  selected: string;
  onSelect: (folder: string) => void;
}) {
  const { t } = useTranslation();
  const [expanded, setExpanded] = useState(false);
  const folders = useQuery({
    queryKey: [
      ...workspaceKeys.appContributions(getMailboxAddress() || ""),
      "source-folders",
      account.source.plugin_id,
      account.source.id,
      account.id,
      account.email,
    ],
    queryFn: ({ signal }) =>
      sourceCall<{ folders: { id: string; name?: string }[] }>(
        account.source,
        "folders",
        { account_id: account.id },
        signal,
      ),
    enabled: expanded,
  });
  const inbox = sourceFolderKey(account, "INBOX");
  return (
    <div className="pl-2 text-sm">
      <div className="flex items-center">
        <button
          className="px-1"
          type="button"
          aria-label={account.email}
          aria-expanded={expanded}
          onClick={() => setExpanded(!expanded)}
        >
          {expanded ? "▾" : "▸"}
        </button>
        <button
          className="truncate py-1 text-left"
          title={account.email}
          aria-current={selected === inbox ? "page" : undefined}
          onClick={() => onSelect(inbox)}
        >
          {account.email}
        </button>
      </div>
      {expanded &&
        (folders.isError ? (
          <button onClick={() => void folders.refetch()}>
            {t("action.retry")}
          </button>
        ) : (
          folders.data?.folders.map((f) => (
            <button
              key={f.id}
              className="block max-w-full truncate py-1 pl-5"
              onClick={() => onSelect(sourceFolderKey(account, f.id))}
            >
              {f.name || f.id}
            </button>
          ))
        ))}
    </div>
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
  const unified = activeFolder === allSourcesInbox;
  const feeds: Feed[] = unified
    ? [
        { account: null, folder: "INBOX", buffer: [] },
        ...accounts.map((account) => ({
          account,
          folder: "INBOX",
          buffer: [],
        })),
      ]
    : accounts.flatMap((account) => {
        const prefix = sourceFolderKey(account, "");
        if (!activeFolder.startsWith(prefix)) return [];
        try {
          return [
            {
              account,
              folder: decodeURIComponent(activeFolder.slice(prefix.length)),
              buffer: [],
            },
          ];
        } catch {
          return [];
        }
      });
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
    (account) => sourceFolderKey(account, "") === draft?.accountKey,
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
    const target = reply
      ? selected?.account
      : feeds.find((f) => f.account)?.account;
    if (!target) return;
    setDraft({
      accountKey: sourceFolderKey(target, ""),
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
    <section className="flex min-w-0 flex-1 flex-col overflow-auto p-4 text-foreground">
      <header className="mb-3 flex flex-wrap items-center gap-2">
        <Button
          size="sm"
          variant="outline"
          className="lg:hidden"
          onClick={onOpenFolders}
        >
          {t("page.webmail.folders")}
        </Button>
        <h2 className="mr-auto font-semibold">
          {unified
            ? t("workspace.mail_sources.unified")
            : feeds[0]?.account?.email}
        </h2>
        <Button
          size="sm"
          disabled={!accounts.length}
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
            {messages.map((msg) => {
              const text = (
                <>
                  <strong>{msg.subject || t("page.webmail.no_subject")}</strong>
                  <span className="block text-xs text-muted-foreground">
                    {msg.account?.email || mailbox} ·{" "}
                    {msg.from.map((a) => a.name || a.email).join(", ")}
                  </span>
                </>
              );
              return (
                <li key={mailKey(msg)}>
                  {msg.account ? (
                    <button
                      className="w-full py-2 text-left"
                      onClick={() => {
                        operation.reset();
                        attachment.reset();
                        setSelected(msg);
                      }}
                    >
                      {text}
                    </button>
                  ) : (
                    <Link
                      className="block py-2"
                      to={`/workspace/mail/read?folder=${encodeURIComponent(msg.folder)}&uid=${encodeURIComponent(msg.id)}${msg.uidValidity ? "&uid_validity=" + msg.uidValidity : ""}`}
                    >
                      {text}
                    </Link>
                  )}
                </li>
              );
            })}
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
