import { useEffect, useRef, useState } from "react";
import {
  useScheduledDraft,
  useDirectDraftSend,
} from "../hooks/use-scheduled-draft";
import { useTranslation } from "react-i18next";
import {
  Send,
  Maximize2,
  ExternalLink,
  Trash2,
  FileText,
  ChevronDown,
} from "lucide-react";
import { WebmailRecipientChips } from "./webmail-recipient-chips";
import { WebmailEditorTiptap } from "./webmail-editor-tiptap";
import {
  hasMailboxSession,
  listMailboxIdentities,
  listMailboxSnippets,
  getMailboxSettings,
  type MessageRef,
  saveDraft,
  cancelScheduledSend,
  type MailboxIdentity,
  type MailboxSettingsView,
  type MailboxSnippet,
} from "@/features/webmail/mailbox-api";

export interface InlineReplyDraftTransfer {
  from?: string;
  to: string[];
  cc: string[];
  bcc: string[];
  subject: string;
  html: string;
  text: string;
  inReplyTo?: string;
  draftSource?: MessageRef;
}

interface WebmailInlineReplyProps {
  initialFrom?: string;
  initialTo: string[];
  initialCc?: string[];
  initialSubject: string;
  initialHtml?: string;
  initialText?: string;
  inReplyTo?: string;
  undoDelaySeconds?: number;
  onSent: () => void;
  onDiscard: () => void;
  onTrashSaved?: (ref: MessageRef) => Promise<boolean>;
  onPopOutDock: (draft: InlineReplyDraftTransfer) => void;
  onOpenAISettings?: () => void;
}

export function WebmailInlineReply({
  initialFrom = "",
  initialTo,
  initialCc = [],
  initialSubject,
  initialHtml = "",
  initialText = "",
  inReplyTo,
  undoDelaySeconds = 5,
  onSent,
  onDiscard,
  onTrashSaved,
  onPopOutDock,
  onOpenAISettings,
}: WebmailInlineReplyProps) {
  const { t } = useTranslation();
  const [to, setTo] = useState<string[]>(initialTo);
  const [cc, setCc] = useState<string[]>(initialCc);
  const [bcc, setBcc] = useState<string[]>([]);
  const [showCc, setShowCc] = useState(initialCc.length > 0);
  const [showBcc, setShowBcc] = useState(false);
  const [subject] = useState(initialSubject);
  const [html, setHtml] = useState(initialHtml);
  const [text, setText] = useState(initialText);
  const [isPlainText, setIsPlainText] = useState(false);
  const [from, setFrom] = useState(initialFrom);
  const [identities, setIdentities] = useState<MailboxIdentity[]>([]);
  const [settings, setSettings] = useState<MailboxSettingsView | null>(null);
  const [snippets, setSnippets] = useState<MailboxSnippet[]>([]);
  const [snippetsOpen, setSnippetsOpen] = useState(false);
  const [sending, setSending] = useState(false);
  const [pendingScheduleId, setPendingScheduleId] = useState<number | null>(
    null,
  );
  const scheduling = useScheduledDraft();
  const direct = useDirectDraftSend();
  const savedDraft = useRef<MessageRef | null>(null);
  const mounted = useRef(false);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);
  const [countdown, setCountdown] = useState(0);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (!hasMailboxSession()) return;
    void Promise.all([
      listMailboxIdentities().catch(() => ({ identities: [] })),
      getMailboxSettings().catch(() => null),
      listMailboxSnippets().catch(() => ({ snippets: [] })),
    ]).then(([idRes, setRes, snipRes]) => {
      setIdentities(idRes.identities ?? []);
      setSettings(setRes);
      setSnippets(snipRes.snippets ?? []);
      const primary =
        (idRes.identities ?? []).find((i) => i.primary)?.address ||
        setRes?.address ||
        "";
      const preferred =
        (setRes?.preferences?.default_from as string | undefined) || primary;
      if (!initialFrom && preferred) setFrom(preferred);
    });
  }, [initialFrom]);

  useEffect(() => {
    if (pendingScheduleId == null || countdown <= 0) return;
    const timer = window.setTimeout(() => {
      setCountdown((c) => {
        if (c <= 1) {
          setPendingScheduleId(null);
          onSent();
          return 0;
        }
        return c - 1;
      });
    }, 1000);
    return () => window.clearTimeout(timer);
  }, [pendingScheduleId, countdown, onSent]);

  const handleSelectIdentity = (nextAddr: string) => {
    setFrom(nextAddr);
    if (!settings) return;
    const prof = settings.identity_profiles?.[nextAddr];
    const sigHtml = prof?.signature_html || settings.signature_html || "";
    const sigText = prof?.signature_text || settings.signature_text || "";
    if (sigHtml && !html.includes(sigHtml)) {
      setHtml((prev) => `${prev}<div class="urmail-sig">${sigHtml}</div>`);
    }
    if (sigText && !text.includes(sigText)) {
      setText((prev) => `${prev}\n\n-- \n${sigText}`);
    }
  };

  const insertSnippet = (snip: MailboxSnippet) => {
    setSnippetsOpen(false);
    setText((prev) => `${prev}${prev ? "\n" : ""}${snip.content}`);
    setHtml((prev) => `${prev}<p>${snip.content}</p>`);
  };

  const submissionLocked = Boolean(
    sending ||
    pendingScheduleId ||
    scheduling.attempt.current ||
    direct.attempt.current,
  );
  const outgoing = {
    from: from || undefined,
    to,
    cc,
    bcc,
    subject,
    text,
    html: html || undefined,
    in_reply_to: inReplyTo,
  };
  const persistDraft = async (): Promise<MessageRef> => {
    const saved = await saveDraft({
      ...outgoing,
      uid: savedDraft.current?.uid,
      uid_validity: savedDraft.current?.uid_validity,
    });
    if (!saved.saved || !saved.uid || !saved.uid_validity || !saved.name_enc)
      throw new Error(t("webmail_next.send_failed"));
    savedDraft.current = {
      uid: saved.uid,
      uid_validity: saved.uid_validity,
      folder_enc: saved.name_enc,
    };
    return savedDraft.current;
  };

  const handleSend = async () => {
    if (to.length === 0 || sending || pendingScheduleId != null) return;
    setSending(true);
    setError(null);
    try {
      if (
        !direct.attempt.current &&
        (undoDelaySeconds > 0 || scheduling.attempt.current) &&
        hasMailboxSession()
      ) {
        const scheduled = await scheduling.submit(async () => {
          const saved = await persistDraft();
          return {
            draft_uid: saved.uid,
            draft_uidvalidity: saved.uid_validity,
            undo_seconds: undoDelaySeconds,
          };
        });
        if (!mounted.current) return;
        if (scheduled.status === "failed" || scheduled.status === "cancelled")
          throw new Error(t("webmail_next.send_failed"));
        if (
          scheduled.status !== "pending" ||
          Date.parse(scheduled.send_at) <= Date.now()
        ) {
          onSent();
          return;
        }
        setPendingScheduleId(scheduled.id);
        setCountdown(
          Math.max(
            1,
            Math.ceil((Date.parse(scheduled.send_at) - Date.now()) / 1000),
          ),
        );
        return;
      }
      await direct.submit(async () => ({
        ...outgoing,
        draft_source: hasMailboxSession() ? await persistDraft() : undefined,
      }));
      if (mounted.current) onSent();
    } catch (err) {
      setError(
        direct.attempt.current
          ? t("error.MAILBOX_SEND_UNCERTAIN")
          : scheduling.attempt.current
            ? t("page.webmail.compose_schedule_uncertain")
            : err instanceof Error
              ? err.message
              : t("webmail_next.send_failed", "Failed to send message"),
      );
    } finally {
      setSending(false);
    }
  };

  const handleUndo = async () => {
    if (pendingScheduleId == null) return;
    try {
      setCountdown(0);
      if (!(await cancelScheduledSend(pendingScheduleId)).cancelled)
        throw new Error("Cancellation not confirmed");
    } catch {
      setError(t("page.webmail.scheduled_cancel_failed"));
      return;
    }
    setError(null);
    setPendingScheduleId(null);
    setCountdown(0);
  };

  const handlePopOutWindow = () => {
    const params = new URLSearchParams();
    if (to.length) params.set("to", to.join(","));
    if (subject) params.set("subject", subject);
    window.open(`/webmail/compose?${params.toString()}`, "_blank", "noopener");
  };

  return (
    <div
      data-testid="webmail-inline-reply"
      className="mt-4 rounded-xl border border-[var(--vellum-border-strong)] bg-[var(--vellum-surface)] shadow-sm overflow-hidden"
    >
      <div
        inert={submissionLocked || undefined}
        className="px-4 py-2 border-b border-[var(--vellum-border)] flex items-center justify-between gap-2 bg-[var(--vellum-surface-muted)]"
      >
        <div className="flex items-center gap-2 min-w-0">
          {identities.length > 0 && (
            <div className="relative flex items-center">
              <select
                data-testid="inline-reply-from-select"
                value={from}
                onChange={(e) => handleSelectIdentity(e.target.value)}
                className="appearance-none bg-[var(--vellum-surface)] border border-[var(--vellum-border)] rounded px-2 py-1 pr-6 text-xs text-[var(--vellum-ink)] focus:outline-none focus:border-[var(--brand-primary)]"
              >
                {identities.map((id) => (
                  <option key={id.address} value={id.address}>
                    {id.address}
                  </option>
                ))}
              </select>
              <ChevronDown className="w-3 h-3 text-[var(--vellum-ink-secondary)] pointer-events-none -ml-5" />
            </div>
          )}
          <span className="text-xs text-[var(--vellum-ink-secondary)] truncate">
            {subject}
          </span>
        </div>
        <div className="flex items-center gap-1 shrink-0">
          <button
            type="button"
            data-testid="inline-reply-popout-dock"
            onClick={() =>
              onPopOutDock({
                from: from || undefined,
                to,
                cc,
                bcc,
                subject,
                html,
                text,
                inReplyTo,
                draftSource: savedDraft.current ?? undefined,
              })
            }
            className="p-1.5 rounded text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)]"
            title={t("webmail_next.popout_dock", "Pop out to dock")}
            aria-label={t("webmail_next.popout_dock", "Pop out to dock")}
          >
            <Maximize2 className="w-3.5 h-3.5" />
          </button>
          <button
            type="button"
            onClick={handlePopOutWindow}
            className="p-1.5 rounded text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)]"
            title={t("webmail_next.popout_window", "Open in new window")}
            aria-label={t("webmail_next.popout_window", "Open in new window")}
          >
            <ExternalLink className="w-3.5 h-3.5" />
          </button>
        </div>
      </div>

      <div
        inert={submissionLocked || undefined}
        className="px-4 pt-2 border-b border-[var(--vellum-border)] space-y-0.5"
      >
        <div className="relative">
          <WebmailRecipientChips
            label="To"
            recipients={to}
            onChange={setTo}
            testId="inline-reply-to-input"
          />
          <div className="absolute right-0 top-1.5 flex items-center gap-2 text-xs text-[var(--vellum-ink-secondary)]">
            {!showCc && (
              <button
                type="button"
                onClick={() => setShowCc(true)}
                className="hover:text-[var(--vellum-ink)]"
              >
                Cc
              </button>
            )}
            {!showBcc && (
              <button
                type="button"
                onClick={() => setShowBcc(true)}
                className="hover:text-[var(--vellum-ink)]"
              >
                Bcc
              </button>
            )}
          </div>
        </div>
        {showCc && (
          <WebmailRecipientChips
            label="Cc"
            recipients={cc}
            onChange={setCc}
            testId="inline-reply-cc-input"
          />
        )}
        {showBcc && (
          <WebmailRecipientChips
            label="Bcc"
            recipients={bcc}
            onChange={setBcc}
            testId="inline-reply-bcc-input"
          />
        )}
      </div>

      <div
        inert={submissionLocked || undefined}
        className="min-h-[160px] flex flex-col"
      >
        <WebmailEditorTiptap
          content={html || text}
          isPlainText={isPlainText}
          onChange={(nextHtml, nextText) => {
            setHtml(nextHtml);
            setText(nextText);
          }}
          onTogglePlainText={() => setIsPlainText((p) => !p)}
          onOpenAISettings={onOpenAISettings}
        />
      </div>

      {error && (
        <div className="px-4 py-1.5 text-xs text-[var(--vellum-danger-text)] bg-[var(--vellum-danger-fill-soft)] border-t border-[var(--vellum-danger-border)]">
          {error}
        </div>
      )}

      <div className="px-4 py-2 border-t border-[var(--vellum-border)] bg-[var(--vellum-ground)] flex items-center justify-between gap-2">
        <div className="flex items-center gap-2 relative">
          {pendingScheduleId != null ? (
            <button
              type="button"
              data-testid="inline-reply-undo-button"
              onClick={() => void handleUndo()}
              className="px-3 py-1.5 rounded-md bg-[var(--vellum-warning-fill)] border border-[var(--vellum-warning-border)] text-xs font-medium text-[var(--vellum-warning-text)] tabular-nums"
            >
              {t("webmail_next.undo_send", "Undo")} ({countdown}s)
            </button>
          ) : (
            <button
              type="button"
              data-testid="inline-reply-send-button"
              disabled={sending || to.length === 0}
              onClick={() => void handleSend()}
              className="flex items-center gap-1.5 px-3.5 py-1.5 rounded-md bg-[var(--vellum-cta)] text-[var(--vellum-cta-foreground)] text-xs font-semibold disabled:opacity-50"
            >
              <Send className="w-3.5 h-3.5" />
              <span>
                {direct.attempt.current || scheduling.attempt.current
                  ? t("webmail_next.send_retry")
                  : t("webmail_next.send", "Send")}
              </span>
            </button>
          )}

          {snippets.length > 0 && (
            <div className="relative">
              <button
                type="button"
                disabled={submissionLocked}
                onClick={() => setSnippetsOpen((o) => !o)}
                className="flex items-center gap-1 px-2 py-1 rounded text-xs text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-row-hover)] hover:text-[var(--vellum-ink)]"
              >
                <FileText className="w-3.5 h-3.5" />
                <span>{t("webmail_next.snippets", "Snippets")}</span>
              </button>
              {snippetsOpen && (
                <div className="absolute bottom-8 left-0 z-30 w-56 rounded-lg border border-[var(--vellum-border)] bg-[var(--vellum-surface)] shadow-lg py-1">
                  {snippets.map((s) => (
                    <button
                      key={s.id}
                      type="button"
                      onClick={() => insertSnippet(s)}
                      className="w-full text-left px-3 py-1.5 text-xs hover:bg-[var(--vellum-surface-muted)]"
                    >
                      <div className="font-medium text-[var(--vellum-ink)] truncate">
                        {s.title}
                      </div>
                      <div className="text-[var(--vellum-ink-secondary)] truncate">
                        /{s.shortcut}
                      </div>
                    </button>
                  ))}
                </div>
              )}
            </div>
          )}
        </div>

        <button
          type="button"
          data-testid="inline-reply-discard-button"
          disabled={submissionLocked}
          onClick={async () => {
            const saved = savedDraft.current;
            if (saved) {
              setSending(true);
              try {
                if (!onTrashSaved || !(await onTrashSaved(saved)))
                  throw new Error();
              } catch {
                setError(t("page.webmail.draft_trash_failed"));
                return;
              } finally {
                setSending(false);
              }
            }
            if (mounted.current) onDiscard();
          }}
          className="p-1.5 rounded text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-danger-strong)] hover:bg-[var(--vellum-row-hover)]"
          title={t("webmail_next.discard_draft", "Discard")}
          aria-label={t("webmail_next.discard_draft", "Discard")}
        >
          <Trash2 className="w-4 h-4" />
        </button>
      </div>
    </div>
  );
}
