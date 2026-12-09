import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  Forward,
  Layers,
  Loader2,
  Mail,
  MailOpen,
  Paperclip,
  RefreshCw,
  Reply,
  ReplyAll,
  Star,
  Trash2,
} from "lucide-react";
import { Button } from "@/components/ui/button";
import {
  deleteMessages,
  flagMessages,
  getMessage,
  listMessages,
  type MessageDetail,
} from "@/features/webmail/mailbox-api";
import {
  parseSourceFolderKey,
  UNIFIED_INBOX_VIEW,
  type MailSourceMessageDetail,
  type MailSourceMessageSummary,
  type WebmailMailSourceContribution,
} from "../extensions/types";
import type { ExternalAccountBundle } from "./external-mail-accounts-nav";
import { WebmailReadingPane } from "./webmail-reading-pane";
import { cn } from "@/lib/utils";

interface UnifiedRow extends MailSourceMessageSummary {
  nativeUid?: number;
  nativeFolderEnc?: string;
  nativeUidValidity?: number;
}

export function ExternalMailPane({
  activeFolder,
  sources,
  accountBundles,
  onComposeFromExternal,
  onComposeNative,
}: {
  activeFolder: string;
  sources: WebmailMailSourceContribution[];
  accountBundles: ExternalAccountBundle[];
  onComposeFromExternal: (params: {
    from: string;
    to: string[];
    cc?: string[];
    subject: string;
    inReplyTo?: string;
    text?: string;
  }) => void;
  onComposeNative?: (params: {
    to: string[];
    cc?: string[];
    subject: string;
    inReplyTo?: string;
    text?: string;
    html?: string;
  }) => void;
}) {
  const { t } = useTranslation();
  const [rows, setRows] = useState<UnifiedRow[]>([]);
  const [loading, setLoading] = useState(false);
  const [selected, setSelected] = useState<UnifiedRow | null>(null);
  const [extDetail, setExtDetail] = useState<MailSourceMessageDetail | null>(
    null,
  );
  const [nativeDetail, setNativeDetail] = useState<MessageDetail | null>(null);
  const [loadingDetail, setLoadingDetail] = useState(false);
  const [uiLabels, setUiLabels] = useState<Record<string, string>>({});

  const isUnified = activeFolder === UNIFIED_INBOX_VIEW;
  const parsedExt = parseSourceFolderKey(activeFolder);

  useEffect(() => {
    if (sources.length === 0) return;
    let cancelled = false;
    void Promise.all(
      sources.map((s) => (s.getStatus ? s.getStatus() : Promise.resolve(null))),
    ).then((statuses) => {
      if (cancelled) return;
      const merged: Record<string, string> = {};
      for (const st of statuses) {
        if (st?.uiLabels) Object.assign(merged, st.uiLabels);
      }
      setUiLabels(merged);
    });
    return () => {
      cancelled = true;
    };
  }, [sources]);

  const loadList = async () => {
    setLoading(true);
    setSelected(null);
    setExtDetail(null);
    setNativeDetail(null);
    try {
      if (isUnified) {
        const [nativeRes, ...extResults] = await Promise.allSettled([
          listMessages("INBOX", { limit: 30, offset: 0 }),
          ...sources.map((s) =>
            s.getUnifiedMessages
              ? s.getUnifiedMessages({ limit: 30, offset: 0 })
              : Promise.resolve({ messages: [], total: 0 }),
          ),
        ]);
        const merged: UnifiedRow[] = [];
        if (nativeRes.status === "fulfilled") {
          for (const m of nativeRes.value.messages ?? []) {
            const ts = m.date
              ? Math.floor(new Date(m.date).getTime() / 1000)
              : 0;
            merged.push({
              accountId: "native",
              sourceId: "native",
              accountEmail: t("webmail_next.primary_mailbox", {
                defaultValue: "Primary Mailbox",
              }),
              id: `native:${m.uid}`,
              subject: m.subject,
              from: m.from,
              read: Boolean(m.flags?.includes("\\Seen")),
              starred: Boolean(m.flags?.includes("\\Flagged")),
              hasAttachments: Boolean(m.has_attachments),
              date: m.date,
              sortUnix: Number.isFinite(ts) ? ts : 0,
              messageId: m.message_id,
              nativeUid: m.uid,
              nativeFolderEnc: m.folder_enc || "INBOX",
              nativeUidValidity: nativeRes.value.uid_validity,
            });
          }
        }
        for (const res of extResults) {
          if (res.status === "fulfilled") {
            merged.push(...res.value.messages);
          }
        }
        merged.sort((a, b) => (b.sortUnix || 0) - (a.sortUnix || 0));
        setRows(merged);
      } else if (parsedExt) {
        const src = sources.find((s) => s.id === parsedExt.sourceId);
        if (!src) {
          setRows([]);
          return;
        }
        const res = await src.listMessages(parsedExt.accountId, {
          folder: parsedExt.folderId,
          limit: 50,
          offset: 0,
        });
        setRows(res.messages);
      }
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    void loadList();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [activeFolder, sources.map((s) => s.id).join(",")]);

  const handleSelectRow = async (row: UnifiedRow) => {
    setSelected(row);
    setExtDetail(null);
    setNativeDetail(null);
    setLoadingDetail(true);
    try {
      if (row.sourceId === "native" && row.nativeUid && row.nativeFolderEnc) {
        const detail = await getMessage(row.nativeFolderEnc, row.nativeUid);
        setNativeDetail(detail);
        if (!row.read) {
          void flagMessages(row.nativeFolderEnc, {
            uids: [row.nativeUid],
            uid_validity: detail.uid_validity ?? row.nativeUidValidity,
            add: ["\\Seen"],
            remove: [],
          });
          setRows((prev) =>
            prev.map((r) => (r.id === row.id ? { ...r, read: true } : r)),
          );
        }
        return;
      }

      const src = sources.find((s) => s.id === row.sourceId);
      if (!src) return;
      const d = await src.getMessage(row.accountId, row.id);
      setExtDetail(d);
      if (!row.read) {
        void src.markRead(row.accountId, [row.id], true);
        setRows((prev) =>
          prev.map((r) => (r.id === row.id ? { ...r, read: true } : r)),
        );
      }
    } finally {
      setLoadingDetail(false);
    }
  };

  const resolveFromToken = (sourceId: string, accountId: string): string => {
    const bundle = accountBundles.find(
      (b) => b.source.id === sourceId && b.account.id === accountId,
    );
    return bundle
      ? `__ext__:${sourceId}:${accountId}:${bundle.account.email}`
      : "";
  };

  const activeSource = extDetail
    ? sources.find((s) => s.id === extDetail.sourceId)
    : undefined;

  const headerTitle = isUnified
    ? t(uiLabels.unified_inbox ?? "Unified Inbox", {
        defaultValue: "Unified Inbox",
      })
    : parsedExt?.folderId || "INBOX";

  return (
    <div
      data-testid="external-mail-pane"
      className="flex-1 flex min-w-0 min-h-0 overflow-hidden bg-[var(--vellum-ground)]"
    >
      {/* Message List */}
      <div className="w-80 lg:w-96 shrink-0 border-r border-[var(--vellum-border)] bg-[var(--vellum-surface)] flex flex-col min-h-0">
        <div className="flex items-center justify-between px-3 py-2.5 border-b border-[var(--vellum-border)]">
          <div className="flex items-center gap-2 text-xs font-semibold truncate">
            <Layers className="w-4 h-4 text-[var(--brand-primary)] shrink-0" />
            <span className="truncate">{headerTitle}</span>
          </div>
          <Button
            type="button"
            variant="ghost"
            size="icon"
            onClick={() => void loadList()}
            className="h-7 w-7"
            title={t("webmail_next.refresh", { defaultValue: "Refresh" })}
          >
            <RefreshCw className={cn("w-3.5 h-3.5", loading && "animate-spin")} />
          </Button>
        </div>

        <div className="flex-1 overflow-y-auto divide-y divide-[var(--vellum-border-subtle)]">
          {loading ? (
            <div className="flex items-center justify-center py-10">
              <Loader2 className="w-5 h-5 animate-spin text-muted-foreground" />
            </div>
          ) : rows.length === 0 ? (
            <div className="p-6 text-center text-xs text-muted-foreground">
              {t(uiLabels.no_messages ?? "webmail_next.empty_folder", {
                defaultValue: "No messages",
              })}
            </div>
          ) : (
            rows.map((row) => {
              const isSelected = selected?.id === row.id;
              const sender =
                row.from?.[0]?.name || row.from?.[0]?.email || "(Unknown)";
              return (
                <button
                  key={`${row.sourceId}:${row.accountId}:${row.id}`}
                  type="button"
                  onClick={() => void handleSelectRow(row)}
                  className={cn(
                    "mail-row-item w-full text-left px-3 py-2.5 transition-colors space-y-1",
                    isSelected
                      ? "bg-[var(--vellum-row-active)]"
                      : "hover:bg-[var(--vellum-row-hover)]",
                  )}
                >
                  <div className="flex items-center justify-between gap-2 text-xs">
                    <span
                      className={cn(
                        "truncate",
                        !row.read
                          ? "font-semibold text-[var(--vellum-ink)]"
                          : "text-[var(--vellum-ink-secondary)]",
                      )}
                    >
                      {sender}
                    </span>
                    <span className="text-[10px] text-muted-foreground shrink-0">
                      {row.date ? new Date(row.date).toLocaleDateString() : ""}
                    </span>
                  </div>
                  <div className="flex items-center gap-1.5">
                    <span
                      className={cn(
                        "text-xs truncate flex-1",
                        !row.read
                          ? "font-medium text-[var(--vellum-ink)]"
                          : "text-[var(--vellum-ink-secondary)]",
                      )}
                    >
                      {row.subject ||
                        t("page.webmail.no_subject", {
                          defaultValue: "(No Subject)",
                        })}
                    </span>
                    {row.hasAttachments && (
                      <Paperclip className="w-3 h-3 shrink-0 text-muted-foreground" />
                    )}
                  </div>
                  {row.accountEmail && (
                    <span className="inline-block text-[10px] px-1.5 py-0.5 rounded bg-[var(--vellum-surface-muted)] text-[var(--vellum-ink-secondary)] truncate max-w-full">
                      {row.accountEmail}
                    </span>
                  )}
                </button>
              );
            })
          )}
        </div>
      </div>

      {/* In-place Reading Area */}
      <div className="flex-1 flex flex-col min-w-0 min-h-0 bg-[var(--vellum-surface)] overflow-y-auto">
        {loadingDetail ? (
          <div className="flex-1 flex items-center justify-center">
            <Loader2 className="w-5 h-5 animate-spin text-muted-foreground" />
          </div>
        ) : nativeDetail && selected?.nativeFolderEnc ? (
          <WebmailReadingPane
            message={nativeDetail}
            folderEnc={selected.nativeFolderEnc}
            onReply={(msg) =>
              onComposeNative?.({
                to: msg.from?.map((f) => f.email) ?? [],
                subject: msg.subject?.startsWith("Re:")
                  ? msg.subject
                  : `Re: ${msg.subject || ""}`,
                inReplyTo: msg.message_id,
              })
            }
            onReplyAll={(msg) =>
              onComposeNative?.({
                to: msg.from?.map((f) => f.email) ?? [],
                cc: msg.cc?.map((c) => c.email) ?? [],
                subject: msg.subject?.startsWith("Re:")
                  ? msg.subject
                  : `Re: ${msg.subject || ""}`,
                inReplyTo: msg.message_id,
              })
            }
            onForward={(msg) =>
              onComposeNative?.({
                to: [],
                subject: `Fwd: ${msg.subject || ""}`,
                text: msg.text || "",
                html: msg.html || undefined,
              })
            }
            onDelete={async (uid, fEnc) => {
              const targetFolder = fEnc ?? selected.nativeFolderEnc!;
              await deleteMessages(targetFolder, {
                uids: [uid],
                uid_validity: nativeDetail.uid_validity,
              });
              setRows((prev) => prev.filter((r) => r.nativeUid !== uid));
              setNativeDetail(null);
              setSelected(null);
            }}
            onToggleStar={async (uid, fEnc) => {
              const targetFolder = fEnc ?? selected.nativeFolderEnc!;
              const nextStarred = !nativeDetail.flags?.includes("\\Flagged");
              await flagMessages(targetFolder, {
                uids: [uid],
                uid_validity: nativeDetail.uid_validity,
                add: nextStarred ? ["\\Flagged"] : [],
                remove: nextStarred ? [] : ["\\Flagged"],
              });
              setNativeDetail((prev) =>
                prev
                  ? {
                      ...prev,
                      flags: nextStarred
                        ? [...(prev.flags ?? []), "\\Flagged"]
                        : (prev.flags ?? []).filter((f) => f !== "\\Flagged"),
                    }
                  : prev,
              );
              setRows((prev) =>
                prev.map((r) =>
                  r.nativeUid === uid ? { ...r, starred: nextStarred } : r,
                ),
              );
            }}
            onMarkUnread={async (uid, fEnc) => {
              const targetFolder = fEnc ?? selected.nativeFolderEnc!;
              await flagMessages(targetFolder, {
                uids: [uid],
                uid_validity: nativeDetail.uid_validity,
                add: [],
                remove: ["\\Seen"],
              });
              setRows((prev) =>
                prev.map((r) =>
                  r.nativeUid === uid ? { ...r, read: false } : r,
                ),
              );
            }}
          />
        ) : !extDetail ? (
          <div className="flex-1 flex items-center justify-center text-xs text-muted-foreground">
            {t(uiLabels.select_message ?? "Select a message to read", {
              defaultValue: "Select a message to read",
            })}
          </div>
        ) : (
          <div className="p-5 space-y-4">
            <div className="flex items-start justify-between gap-3 border-b border-[var(--vellum-border)] pb-3">
              <div className="space-y-1 min-w-0">
                <h2 className="text-base font-semibold break-words">
                  {extDetail.subject ||
                    t("page.webmail.no_subject", {
                      defaultValue: "(No Subject)",
                    })}
                </h2>
                <div className="text-xs text-[var(--vellum-ink-secondary)]">
                  {extDetail.from?.map((f) => f.email).join(", ")}
                </div>
              </div>
              <div className="flex items-center gap-1 shrink-0">
                <Button
                  type="button"
                  size="sm"
                  variant="ghost"
                  onClick={() =>
                    onComposeFromExternal({
                      from: resolveFromToken(
                        extDetail.sourceId,
                        extDetail.accountId,
                      ),
                      to: extDetail.from?.map((f) => f.email) ?? [],
                      subject: extDetail.subject.startsWith("Re:")
                        ? extDetail.subject
                        : `Re: ${extDetail.subject}`,
                      inReplyTo: extDetail.messageId,
                    })
                  }
                  className="h-7 gap-1 text-xs"
                >
                  <Reply className="w-3.5 h-3.5" />
                  <span>
                    {t("webmail_next.reply", { defaultValue: "Reply" })}
                  </span>
                </Button>
                <Button
                  type="button"
                  size="sm"
                  variant="ghost"
                  title={t("webmail_next.reply_all", {
                    defaultValue: "Reply all",
                  })}
                  onClick={() =>
                    onComposeFromExternal({
                      from: resolveFromToken(
                        extDetail.sourceId,
                        extDetail.accountId,
                      ),
                      to: extDetail.from?.map((f) => f.email) ?? [],
                      cc: extDetail.cc?.map((c) => c.email) ?? [],
                      subject: extDetail.subject.startsWith("Re:")
                        ? extDetail.subject
                        : `Re: ${extDetail.subject}`,
                      inReplyTo: extDetail.messageId,
                    })
                  }
                  className="h-7 gap-1 text-xs"
                >
                  <ReplyAll className="w-3.5 h-3.5" />
                </Button>
                <Button
                  type="button"
                  size="sm"
                  variant="ghost"
                  title={t("webmail_next.forward", { defaultValue: "Forward" })}
                  onClick={() =>
                    onComposeFromExternal({
                      from: resolveFromToken(
                        extDetail.sourceId,
                        extDetail.accountId,
                      ),
                      to: [],
                      subject: `Fwd: ${extDetail.subject}`,
                      text: extDetail.textBody || "",
                    })
                  }
                  className="h-7 gap-1 text-xs"
                >
                  <Forward className="w-3.5 h-3.5" />
                </Button>
                {activeSource && (
                  <>
                    <Button
                      type="button"
                      size="icon"
                      variant="ghost"
                      title={
                        extDetail.read
                          ? t("webmail_next.mark_unread", {
                              defaultValue: "Mark as unread",
                            })
                          : t("webmail_next.mark_read", {
                              defaultValue: "Mark as read",
                            })
                      }
                      onClick={async () => {
                        const nextRead = !extDetail.read;
                        await activeSource.markRead(
                          extDetail.accountId,
                          [extDetail.id],
                          nextRead,
                        );
                        setExtDetail({ ...extDetail, read: nextRead });
                        setRows((prev) =>
                          prev.map((r) =>
                            r.id === extDetail.id
                              ? { ...r, read: nextRead }
                              : r,
                          ),
                        );
                      }}
                      className="h-7 w-7"
                    >
                      {extDetail.read ? (
                        <Mail className="w-3.5 h-3.5" />
                      ) : (
                        <MailOpen className="w-3.5 h-3.5" />
                      )}
                    </Button>
                    <Button
                      type="button"
                      size="icon"
                      variant="ghost"
                      onClick={async () => {
                        await activeSource.markStarred(
                          extDetail.accountId,
                          [extDetail.id],
                          !extDetail.starred,
                        );
                        setExtDetail({
                          ...extDetail,
                          starred: !extDetail.starred,
                        });
                      }}
                      className="h-7 w-7"
                    >
                      <Star
                        className={cn(
                          "w-3.5 h-3.5",
                          extDetail.starred && "fill-amber-400 text-amber-400",
                        )}
                      />
                    </Button>
                    <Button
                      type="button"
                      size="icon"
                      variant="ghost"
                      title={t("webmail_next.delete", {
                        defaultValue: "Delete",
                      })}
                      onClick={async () => {
                        await activeSource.deleteMessages(extDetail.accountId, [
                          extDetail.id,
                        ]);
                        setRows((prev) =>
                          prev.filter((r) => r.id !== extDetail.id),
                        );
                        setExtDetail(null);
                      }}
                      className="h-7 w-7 text-destructive"
                    >
                      <Trash2 className="w-3.5 h-3.5" />
                    </Button>
                  </>
                )}
              </div>
            </div>

            {extDetail.attachments &&
              extDetail.attachments.length > 0 &&
              activeSource && (
                <div className="flex flex-wrap gap-2">
                  {extDetail.attachments.map((att) => (
                    <a
                      key={att.partId}
                      href={activeSource.getAttachmentUrl(
                        extDetail.accountId,
                        extDetail.id,
                        att.partId,
                      )}
                      target="_blank"
                      rel="noopener noreferrer"
                      className="inline-flex items-center gap-1.5 rounded-md border border-[var(--vellum-border)] bg-[var(--vellum-surface-muted)] px-2.5 py-1 text-xs hover:bg-[var(--vellum-row-hover)]"
                    >
                      <Paperclip className="w-3 h-3" />
                      <span>{att.filename}</span>
                    </a>
                  ))}
                </div>
              )}

            {extDetail.htmlBody ? (
              <iframe
                title={extDetail.subject || "Message"}
                sandbox=""
                srcDoc={extDetail.htmlBody}
                className="w-full min-h-[420px] border-0 bg-white rounded-md"
              />
            ) : (
              <pre className="whitespace-pre-wrap text-sm font-sans leading-relaxed">
                {extDetail.textBody || ""}
              </pre>
            )}
          </div>
        )}
      </div>
    </div>
  );
}
