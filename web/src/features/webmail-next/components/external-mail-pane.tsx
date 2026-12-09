import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  Forward,
  Inbox,
  Loader2,
  Paperclip,
  RefreshCw,
  Reply,
  Star,
  Trash2,
} from "lucide-react";
import { Button } from "@/components/ui/button";
import { listMessages } from "@/features/webmail/mailbox-api";
import {
  parseSourceFolderKey,
  UNIFIED_INBOX_VIEW,
  type MailSourceMessageDetail,
  type MailSourceMessageSummary,
  type WebmailMailSourceContribution,
} from "../extensions/types";
import type { ExternalAccountBundle } from "./external-mail-accounts-nav";
import { cn } from "@/lib/utils";

interface UnifiedRow extends MailSourceMessageSummary {
  nativeUid?: number;
  nativeFolderEnc?: string;
}

export function ExternalMailPane({
  activeFolder,
  sources,
  accountBundles,
  onOpenNativeMessage,
  onComposeFromExternal,
}: {
  activeFolder: string;
  sources: WebmailMailSourceContribution[];
  accountBundles: ExternalAccountBundle[];
  onOpenNativeMessage: (uid: number, folderEnc: string) => void;
  onComposeFromExternal: (params: {
    from: string;
    to: string[];
    subject: string;
    inReplyTo?: string;
    text?: string;
  }) => void;
}) {
  const { t } = useTranslation();
  const [rows, setRows] = useState<UnifiedRow[]>([]);
  const [loading, setLoading] = useState(false);
  const [selected, setSelected] = useState<UnifiedRow | null>(null);
  const [detail, setDetail] = useState<MailSourceMessageDetail | null>(null);
  const [loadingDetail, setLoadingDetail] = useState(false);

  const isUnified = activeFolder === UNIFIED_INBOX_VIEW;
  const parsedExt = parseSourceFolderKey(activeFolder);

  const loadList = async () => {
    setLoading(true);
    setSelected(null);
    setDetail(null);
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
    if (row.sourceId === "native" && row.nativeUid && row.nativeFolderEnc) {
      onOpenNativeMessage(row.nativeUid, row.nativeFolderEnc);
      return;
    }
    setSelected(row);
    const src = sources.find((s) => s.id === row.sourceId);
    if (!src) return;
    setLoadingDetail(true);
    try {
      const d = await src.getMessage(row.accountId, row.id);
      setDetail(d);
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

  const activeSource = detail
    ? sources.find((s) => s.id === detail.sourceId)
    : undefined;

  return (
    <div
      data-testid="external-mail-pane"
      className="flex-1 flex min-w-0 min-h-0 overflow-hidden bg-[var(--vellum-ground)]"
    >
      {/* Message List */}
      <div className="w-80 lg:w-96 shrink-0 border-r border-[var(--vellum-border)] bg-[var(--vellum-surface)] flex flex-col min-h-0">
        <div className="flex items-center justify-between px-3 py-2.5 border-b border-[var(--vellum-border)]">
          <div className="flex items-center gap-2 text-xs font-semibold truncate">
            <Inbox className="w-4 h-4 text-[var(--brand-primary)] shrink-0" />
            <span className="truncate">
              {isUnified
                ? t("webmail_next.unified_inbox", {
                    defaultValue: "Unified Inbox",
                  })
                : parsedExt?.folderId || "INBOX"}
            </span>
          </div>
          <Button
            type="button"
            variant="ghost"
            size="icon"
            onClick={() => void loadList()}
            className="h-7 w-7"
            title={t("common.refresh", { defaultValue: "Refresh" })}
          >
            <RefreshCw
              className={cn("w-3.5 h-3.5", loading && "animate-spin")}
            />
          </Button>
        </div>

        <div className="flex-1 overflow-y-auto divide-y divide-[var(--vellum-border-subtle)]">
          {loading ? (
            <div className="flex items-center justify-center py-10">
              <Loader2 className="w-5 h-5 animate-spin text-muted-foreground" />
            </div>
          ) : rows.length === 0 ? (
            <div className="p-6 text-center text-xs text-muted-foreground">
              {t("webmail_next.empty_folder", { defaultValue: "No messages" })}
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
                          ? "font-medium"
                          : "text-[var(--vellum-ink-secondary)]",
                      )}
                    >
                      {row.subject ||
                        t("page.webmail.no_subject", "(No Subject)")}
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

      {/* Reading Area */}
      <div className="flex-1 flex flex-col min-w-0 min-h-0 bg-[var(--vellum-surface)] overflow-y-auto">
        {loadingDetail ? (
          <div className="flex-1 flex items-center justify-center">
            <Loader2 className="w-5 h-5 animate-spin text-muted-foreground" />
          </div>
        ) : !detail ? (
          <div className="flex-1 flex items-center justify-center text-xs text-muted-foreground">
            {t("webmail_next.select_message", {
              defaultValue: "Select a message to read",
            })}
          </div>
        ) : (
          <div className="p-5 space-y-4">
            <div className="flex items-start justify-between gap-3 border-b border-[var(--vellum-border)] pb-3">
              <div className="space-y-1 min-w-0">
                <h2 className="text-base font-semibold break-words">
                  {detail.subject ||
                    t("page.webmail.no_subject", "(No Subject)")}
                </h2>
                <div className="text-xs text-[var(--vellum-ink-secondary)]">
                  {detail.from?.map((f) => f.email).join(", ")}
                </div>
              </div>
              <div className="flex items-center gap-1 shrink-0">
                <Button
                  type="button"
                  size="sm"
                  variant="ghost"
                  onClick={() =>
                    onComposeFromExternal({
                      from: resolveFromToken(detail.sourceId, detail.accountId),
                      to: detail.from?.map((f) => f.email) ?? [],
                      subject: detail.subject.startsWith("Re:")
                        ? detail.subject
                        : `Re: ${detail.subject}`,
                      inReplyTo: detail.messageId,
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
                  onClick={() =>
                    onComposeFromExternal({
                      from: resolveFromToken(detail.sourceId, detail.accountId),
                      to: [],
                      subject: `Fwd: ${detail.subject}`,
                      text: detail.textBody || "",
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
                      onClick={async () => {
                        await activeSource.markStarred(
                          detail.accountId,
                          [detail.id],
                          !detail.starred,
                        );
                        setDetail({ ...detail, starred: !detail.starred });
                      }}
                      className="h-7 w-7"
                    >
                      <Star
                        className={cn(
                          "w-3.5 h-3.5",
                          detail.starred && "fill-amber-400 text-amber-400",
                        )}
                      />
                    </Button>
                    <Button
                      type="button"
                      size="icon"
                      variant="ghost"
                      onClick={async () => {
                        await activeSource.deleteMessages(detail.accountId, [
                          detail.id,
                        ]);
                        setRows((prev) =>
                          prev.filter((r) => r.id !== detail.id),
                        );
                        setDetail(null);
                      }}
                      className="h-7 w-7 text-destructive"
                    >
                      <Trash2 className="w-3.5 h-3.5" />
                    </Button>
                  </>
                )}
              </div>
            </div>

            {detail.attachments &&
              detail.attachments.length > 0 &&
              activeSource && (
                <div className="flex flex-wrap gap-2">
                  {detail.attachments.map((att) => (
                    <a
                      key={att.partId}
                      href={activeSource.getAttachmentUrl(
                        detail.accountId,
                        detail.id,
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

            {detail.htmlBody ? (
              <iframe
                title={detail.subject || "Message"}
                sandbox=""
                srcDoc={detail.htmlBody}
                className="w-full min-h-[420px] border-0 bg-white rounded-md"
              />
            ) : (
              <pre className="whitespace-pre-wrap text-sm font-sans leading-relaxed">
                {detail.textBody || ""}
              </pre>
            )}
          </div>
        )}
      </div>
    </div>
  );
}
