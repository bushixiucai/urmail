import React, { useState, useRef, useEffect, useLayoutEffect } from "react";
import { useTranslation } from "react-i18next";
import {
  Minus,
  Maximize2,
  Minimize2,
  X,
  Send,
  Paperclip,
  Trash2,
  AlertCircle,
  RotateCcw,
  Sparkles,
  Clock,
  FileText,
  ExternalLink,
  ChevronDown,
} from "lucide-react";
import { WebmailRecipientChips } from "./webmail-recipient-chips";
import {
  WebmailEditorTiptap,
  type WebmailEditorApi,
} from "./webmail-editor-tiptap";
import { useDismissable } from "../hooks/use-dismissable";
import { WebmailComposeAICompanion } from "./ai/webmail-compose-ai-companion";
import { useMailboxAICapabilities } from "../hooks/use-mailbox-ai-capabilities";
import {
  useScheduledDraft,
  useDirectDraftSend,
} from "../hooks/use-scheduled-draft";
import { useDebouncedDraft } from "../hooks/use-debounced-draft";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  cancelScheduledSend,
  hasMailboxSession,
  listMailboxIdentities,
  listMailboxSnippets,
  getMailboxSettings,
  MAX_SEND_ATTACHMENT_BYTES,
  MAX_SEND_TOTAL_ATTACHMENT_BYTES,
  type MailboxIdentity,
  type MailboxSettingsView,
  type MailboxSnippet,
  type OutgoingAttachment,
} from "@/features/webmail/mailbox-api";
import type {
  MailSourceAccount,
  MailSourceSendPayload,
} from "../extensions/types";

interface WebmailComposeDockProps {
  isOpen: boolean;
  onClose: () => void;
  initialFrom?: string;
  initialTo?: string[];
  initialCc?: string[];
  initialBcc?: string[];
  initialSubject?: string;
  initialHtml?: string;
  initialText?: string;
  initialAttachments?: OutgoingAttachment[];
  initialUid?: number;
  initialUidValidity?: number;
  draftFolderEnc?: string;
  onMailChanged?: () => void;
  /** Original Message-ID for reply/forward; sent as in_reply_to. */
  inReplyTo?: string;
  sendNonce?: number;
  minimizeNonce?: number;
  undoDelaySeconds?: number;
  serverManagedUndo?: boolean;
  onMinimizeToTray?: (draft: {
    from?: string;
    to: string[];
    cc: string[];
    bcc: string[];
    subject: string;
    html: string;
    text: string;
    attachments: OutgoingAttachment[];
    uid?: number;
    uidValidity?: number;
    inReplyTo?: string;
  }) => void;
  onOpenAISettings?: () => void;
  onTrashDraft?: (uid: number, validity: number) => Promise<boolean>;
  mailSourceAccounts?: MailSourceAccount[];
  initialMailSourceKey?: string;
  composeToolbarSlot?: React.ReactNode;
  onSendMailSource?: (
    sourceId: string,
    accountId: string,
    payload: MailSourceSendPayload,
  ) => Promise<void>;
}

export function WebmailComposeDock({
  isOpen,
  onClose,
  initialFrom = "",
  initialTo = [],
  initialCc = [],
  initialBcc = [],
  initialSubject = "",
  initialHtml = "",
  initialText = "",
  initialAttachments = [],
  initialUid,
  initialUidValidity,
  draftFolderEnc,
  onMailChanged,
  inReplyTo,
  sendNonce = 0,
  minimizeNonce = 0,
  undoDelaySeconds = 10,
  serverManagedUndo = false,
  onMinimizeToTray,
  onOpenAISettings,
  onTrashDraft,
  mailSourceAccounts = [],
  initialMailSourceKey,
  composeToolbarSlot,
  onSendMailSource,
}: WebmailComposeDockProps) {
  const { t } = useTranslation();
  const aiCaps = useMailboxAICapabilities();
  const [isMinimized, setIsMinimized] = useState(false);
  const [isMaximized, setIsMaximized] = useState(false);
  const [showCc, setShowCc] = useState(initialCc.length > 0);
  const [showBcc, setShowBcc] = useState(initialBcc.length > 0);
  const [isPlainText, setIsPlainText] = useState(false);
  const [attachmentError, setAttachmentError] = useState<string | null>(null);
  const [isAICompanionOpen, setIsAICompanionOpen] = useState(false);
  const [defaultFrom, setDefaultFrom] = useState(
    initialMailSourceKey ? `source:${initialMailSourceKey}` : initialFrom,
  );
  const [readingAttachments, setReadingAttachments] = useState(false);
  const [discarding, setDiscarding] = useState(false);
  const [identities, setIdentities] = useState<MailboxIdentity[]>([]);
  const [settings, setSettings] = useState<MailboxSettingsView | null>(null);
  const [snippets, setSnippets] = useState<MailboxSnippet[]>([]);
  const [snippetsOpen, setSnippetsOpen] = useState(false);
  const [scheduleOpen, setScheduleOpen] = useState(false);
  const [customScheduleAt, setCustomScheduleAt] = useState("");
  const [isDragOverFiles, setIsDragOverFiles] = useState(false);
  const editorApiRef = useRef<WebmailEditorApi | null>(null);
  const scheduleMenuRef = useRef<HTMLDivElement>(null);
  const scheduleButtonRef = useRef<HTMLButtonElement>(null);
  const snippetsMenuRef = useRef<HTMLDivElement>(null);
  const snippetsButtonRef = useRef<HTMLButtonElement>(null);
  useDismissable(
    scheduleOpen,
    scheduleMenuRef,
    () => setScheduleOpen(false),
    scheduleButtonRef,
  );
  useDismissable(
    snippetsOpen,
    snippetsMenuRef,
    () => setSnippetsOpen(false),
    snippetsButtonRef,
  );

  // Undo Toast State
  type SendPhase =
    | "sending"
    | "sent"
    | "failed"
    | "unconfirmed"
    | "submissionUnconfirmed"
    | "cancelFailed";
  const scheduling = useScheduledDraft();
  const direct = useDirectDraftSend();
  const submitting = useRef(false);
  const timedRetry = useRef<string | null>(null);
  const [preparing, setPreparing] = useState(false);
  const [undoToast, setUndoToast] = useState<{
    visible: boolean;
    countdown: number;
    phase: SendPhase;
    requestKey?: string;
    scheduledId?: number;
  }>({ visible: false, countdown: undoDelaySeconds, phase: "sending" });

  useEffect(() => {
    if (!isOpen || !hasMailboxSession()) return;
    void Promise.all([
      listMailboxIdentities().catch(() => ({ identities: [] })),
      getMailboxSettings().catch(() => null),
      listMailboxSnippets().catch(() => ({ snippets: [] })),
    ]).then(([idRes, setRes, snipRes]) => {
      setIdentities(idRes.identities ?? []);
      setSettings(setRes);
      setSnippets(snipRes.snippets ?? []);
      if (!initialFrom) {
        const primary =
          (idRes.identities ?? []).find((i) => i.primary)?.address ||
          setRes?.address ||
          "";
        const preferred =
          (setRes?.preferences?.default_from as string | undefined) || primary;
        if (preferred) setDefaultFrom(preferred);
      }
    });
  }, [isOpen, initialFrom]);

  const undoTimerRef = useRef<NodeJS.Timeout | null>(null);

  const mounted = useRef(false);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      if (undoTimerRef.current) clearInterval(undoTimerRef.current);
    };
  }, []);

  const initialDraftProp =
    initialTo.length > 0 ||
    initialCc.length > 0 ||
    initialBcc.length > 0 ||
    Boolean(initialSubject) ||
    Boolean(initialHtml) ||
    Boolean(initialText) ||
    initialAttachments.length > 0 ||
    initialUid != null
      ? {
          from: initialFrom || undefined,
          to: initialTo,
          cc: initialCc,
          bcc: initialBcc,
          subject: initialSubject,
          html: initialHtml,
          text: initialText,
          attachments: initialAttachments,
          folder_enc: draftFolderEnc,
          uid: initialUid,
          uid_validity: initialUidValidity,
          in_reply_to: inReplyTo,
        }
      : undefined;

  const {
    draft,
    updateDraft,
    clearDraft,
    discardDraft,
    discardError,
    isSaving,
    lastSavedAt,
    lastSaveFailed,
    saveErrorCode,
    retrySave,
    flushPending,
    savedForSend,
    restoredFromStash,
  } = useDebouncedDraft(
    initialDraftProp,
    defaultFrom,
    onTrashDraft,
    onMailChanged,
  );
  const from = draft.from || defaultFrom;
  const handleClose = useRef<() => void>(() => {});
  handleClose.current = () => {
    if (
      readingAttachments ||
      discarding ||
      preparing ||
      undoToast.scheduledId ||
      scheduling.attempt.current ||
      direct.attempt.current ||
      saveErrorCode === "DRAFT_CHANGED"
    )
      return;
    const save = flushPending();
    if (!save) {
      onClose();
      return;
    }
    void save.then((saved) => {
      if (saved) onClose();
    });
  };
  const sendAction = useRef<() => void>(() => {});
  const seenSend = useRef(0);
  const seenMinimize = useRef(0);

  // REVIEW-UX-002: a composer restored from the local stash represents the
  // user's only copy — push one save attempt up immediately so the draft
  // reaches the server as soon as the endpoint answers, without waiting for
  // the next keystroke.
  const didRestoreFlush = useRef(false);
  useEffect(() => {
    if (!isOpen || didRestoreFlush.current) return;
    if (initialDraftProp || !restoredFromStash) return;
    didRestoreFlush.current = true;
    void retrySave();
    // Runs once per dock instance (remounted per open via composeKey).
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [isOpen]);

  useEffect(() => {
    if (!isOpen || !sendNonce || sendNonce === seenSend.current) return;
    seenSend.current = sendNonce;
    sendAction.current();
  }, [sendNonce, isOpen]);

  useEffect(() => {
    if (!isOpen || !minimizeNonce || minimizeNonce === seenMinimize.current) {
      return;
    }
    seenMinimize.current = minimizeNonce;
    setIsMinimized(true);
  }, [minimizeNonce, isOpen]);

  const openerRef = useRef<HTMLElement | null>(null);
  const openerRecordedRef = useRef(false);
  useLayoutEffect(() => {
    if (isOpen) {
      if (!openerRecordedRef.current) {
        const opener = document.activeElement;
        openerRef.current =
          opener instanceof HTMLElement && opener !== document.body
            ? opener
            : null;
        openerRecordedRef.current = true;
      }
      return;
    }
    if (!openerRecordedRef.current) return;
    openerRecordedRef.current = false;
    const opener = openerRef.current;
    openerRef.current = null;
    if (opener && document.contains(opener)) {
      opener.focus();
      return;
    }
    document
      .querySelector<HTMLElement>('[data-testid="webmail-compose-button"]')
      ?.focus();
  }, [isOpen]);

  useEffect(() => {
    if (!isOpen) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") handleClose.current();
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [isOpen, onClose]);

  useEffect(() => {
    if (!isOpen || isMinimized) return;
    const frame = requestAnimationFrame(() => {
      document
        // REVIEW-UIUX-016 ①: target the dock's actual To field test id — the
        // generic "recipient-input" id was renamed per-field, so focus never
        // moved into the panel on open.
        .querySelector<HTMLInputElement>('[data-testid="compose-to-input"]')
        ?.focus();
    });
    return () => cancelAnimationFrame(frame);
  }, [isOpen, isMinimized]);

  if (!isOpen) return null;

  const addAttachmentFiles = async (files: File[]) => {
    if (files.length === 0 || readingAttachments || discarding) return;
    if (files.some((file) => file.size > MAX_SEND_ATTACHMENT_BYTES)) {
      setAttachmentError(t("webmail_next.attachment_too_large"));
      return;
    }
    const existing = draft.attachments ?? [];
    const total =
      existing.reduce(
        (bytes, part) => bytes + (part.content_base64.length * 3) / 4,
        0,
      ) + files.reduce((bytes, file) => bytes + file.size, 0);
    if (total > MAX_SEND_TOTAL_ATTACHMENT_BYTES) {
      setAttachmentError(t("webmail_next.total_attachments_too_large"));
      return;
    }
    setAttachmentError(null);
    setReadingAttachments(true);
    try {
      const parts = await Promise.all(
        files.map(
          (file) =>
            new Promise<OutgoingAttachment>((resolve, reject) => {
              const reader = new FileReader();
              reader.onload = () =>
                resolve({
                  filename: file.name || "attachment",
                  content_type: file.type || "application/octet-stream",
                  content_base64: String(reader.result).split(",")[1] ?? "",
                });
              reader.onerror = reject;
              reader.onabort = reject;
              reader.readAsDataURL(file);
            }),
        ),
      );
      updateDraft({
        attachments: [...existing, ...parts],
        from: from || undefined,
      });
    } catch {
      setAttachmentError(t("page.webmail.compose_attachment_read_failed"));
    } finally {
      setReadingAttachments(false);
    }
  };

  const handleFileUpload = async (e: React.ChangeEvent<HTMLInputElement>) => {
    const files = Array.from(e.target.files ?? []);
    e.target.value = "";
    await addAttachmentFiles(files);
  };

  const handleRemoveAttachment = (idx: number) => {
    const updated = (draft.attachments || []).filter((_, i) => i !== idx);
    updateDraft({ attachments: updated });
    setAttachmentError(null);
  };

  const handleSelectIdentity = (nextAddr: string) => {
    updateDraft({ from: nextAddr });
    if (!settings) return;
    const prof = settings.identity_profiles?.[nextAddr];
    const sigHtml = prof?.signature_html || settings.signature_html || "";
    const sigText = prof?.signature_text || settings.signature_text || "";
    if (sigHtml && !(draft.html || "").includes(sigHtml)) {
      updateDraft({
        html: `${draft.html || ""}<div class="urmail-sig">${sigHtml}</div>`,
      });
    }
    if (sigText && !(draft.text || "").includes(sigText)) {
      updateDraft({
        text: `${draft.text || ""}\n\n-- \n${sigText}`,
      });
    }
  };

  const scheduleSource = async () => {
    const saved = await savedForSend();
    return { draft_uid: saved.uid, draft_uidvalidity: saved.uid_validity };
  };

  const handleScheduleAt = async (isoDate: string) => {
    if (draft.to.length === 0 || !isoDate) return;
    setScheduleOpen(false);
    if (submitting.current) return;
    timedRetry.current = isoDate;
    submitting.current = true;
    setPreparing(true);
    try {
      await scheduling.submit(async () => ({
        ...(await scheduleSource()),
        send_at: new Date(isoDate).toISOString(),
      }));
      onMailChanged?.();
      if (!mounted.current) return;
      timedRetry.current = null;
      clearDraft();
      onClose();
    } catch {
      setUndoToast({
        visible: true,
        countdown: 0,
        phase: scheduling.attempt.current ? "unconfirmed" : "failed",
      });
    } finally {
      submitting.current = false;
      setPreparing(false);
    }
  };

  const handleSend = async () => {
    if (readingAttachments || discarding) return;
    if (draft.to.length === 0) return;

    if (submitting.current || undoTimerRef.current) return;

    if (from.startsWith("source:") && onSendMailSource) {
      const rest = from.slice("source:".length);
      const sep = rest.indexOf(":");
      if (sep > 0) {
        const sourceId = rest.slice(0, sep);
        const accountId = rest.slice(sep + 1);
        const srcAccount = mailSourceAccounts.find(
          (a) => a.sourceId === sourceId && a.id === accountId,
        );
        submitting.current = true;
        setPreparing(true);
        setUndoToast({ visible: true, countdown: 0, phase: "sending" });
        try {
          await onSendMailSource(sourceId, accountId, {
            from: srcAccount?.email,
            to: draft.to,
            cc: draft.cc && draft.cc.length > 0 ? draft.cc : undefined,
            bcc: draft.bcc && draft.bcc.length > 0 ? draft.bcc : undefined,
            subject: draft.subject,
            textBody: isPlainText ? draft.text : undefined,
            htmlBody: !isPlainText ? draft.html : undefined,
            inReplyTo: inReplyTo,
            attachments:
              draft.attachments && draft.attachments.length > 0
                ? draft.attachments.map((att) => ({
                    filename: att.filename,
                    contentType: att.content_type,
                    contentBase64: att.content_base64,
                  }))
                : undefined,
          });
          onMailChanged?.();
          if (!mounted.current) return;
          clearDraft();
          onClose();
        } catch {
          if (mounted.current) {
            setUndoToast({ visible: true, countdown: 0, phase: "failed" });
          }
        } finally {
          submitting.current = false;
          setPreparing(false);
        }
        return;
      }
    }

    if (
      serverManagedUndo &&
      !direct.attempt.current &&
      (undoDelaySeconds > 0 || scheduling.attempt.current)
    ) {
      if (submitting.current || undoToast.scheduledId) return;
      submitting.current = true;
      setPreparing(true);
      try {
        const sched = await scheduling.submit(async () => ({
          ...(await scheduleSource()),
          undo_seconds: undoDelaySeconds,
        }));
        onMailChanged?.();
        if (!mounted.current) return;
        if (
          sched.status !== "pending" ||
          !Number.isFinite(Date.parse(sched.send_at))
        ) {
          if (sched.status === "cancelled" || sched.status === "failed") {
            setUndoToast({ visible: true, countdown: 0, phase: "failed" });
          } else {
            clearDraft();
            onClose();
          }
          return;
        }
        // The server owns the accepted draft. Expiry of its undo window
        // confirms scheduling only; SMTP delivery is tracked in Scheduled.
        const due = Date.parse(sched.send_at);
        const tick = () => {
          const remaining = Math.max(0, Math.ceil((due - Date.now()) / 1000));
          if (remaining === 0) {
            if (undoTimerRef.current) clearInterval(undoTimerRef.current);
            undoTimerRef.current = null;
            setUndoToast({ visible: false, countdown: 0, phase: "sending" });
            clearDraft();
            onClose();
            return;
          }
          setUndoToast({
            visible: true,
            countdown: remaining,
            phase: "sending",
            scheduledId: sched.id,
          });
        };
        undoTimerRef.current = setInterval(tick, 1000);
        tick();
      } catch {
        setUndoToast({
          visible: true,
          countdown: 0,
          phase: scheduling.attempt.current ? "unconfirmed" : "failed",
        });
      } finally {
        submitting.current = false;
        setPreparing(false);
      }
      return;
    }

    // Strict terminal-state toast (global-review 追加①): the "sent" surface
    // only appears after POST /mailbox/send resolves successfully. The
    // countdown window below is a cancel window BEFORE the send fires; undo
    // during it cancels the send entirely (Undo semantics preserved).
    setUndoToast({
      visible: true,
      countdown: undoDelaySeconds,
      phase: "sending",
    });

    let remaining = direct.attempt.current ? 0 : undoDelaySeconds;
    const finishSend = async () => {
      if (undoTimerRef.current) {
        clearInterval(undoTimerRef.current);
        undoTimerRef.current = null;
      }
      setUndoToast((prev) => ({ ...prev, countdown: 0, phase: "sending" }));
      submitting.current = true;
      setPreparing(true);
      try {
        await direct.submit(async () => {
          const saved = serverManagedUndo ? await savedForSend() : undefined;
          const folder = saved?.folder_enc || draftFolderEnc;
          if (saved && !folder) throw new Error("Missing draft folder");
          return {
            draft_source:
              saved && folder
                ? {
                    uid: saved.uid,
                    uid_validity: saved.uid_validity,
                    folder_enc: folder,
                  }
                : undefined,
            from: from || undefined,
            to: draft.to,
            cc: draft.cc,
            bcc: draft.bcc,
            subject: draft.subject,
            // Reply/forward flows pass the original Message-ID so the SMTP
            // layer writes In-Reply-To/References and the reply threads.
            // Resumed drafts carry their own original Message-ID; fall back
            // to the prop for a dock that was opened for this reply.
            in_reply_to: inReplyTo || draft.in_reply_to || undefined,
            text: draft.text,
            html: draft.html || undefined,
            attachments: draft.attachments,
          };
        });
        onMailChanged?.();
        if (!mounted.current) return;
        setUndoToast({ visible: true, countdown: 0, phase: "sent" });
        setTimeout(() => {
          setUndoToast((prev) =>
            prev.phase === "sent" ? { ...prev, visible: false } : prev,
          );
        }, 3000);
        clearDraft();
        onClose();
      } catch {
        // Send failed: the toast must not claim success. Keep the draft and
        // the dock open, surface the failure with an explicit retry entry.
        setUndoToast({
          visible: true,
          countdown: 0,
          phase: direct.attempt.current ? "submissionUnconfirmed" : "failed",
        });
      } finally {
        submitting.current = false;
        setPreparing(false);
      }
    };

    if (remaining <= 0) {
      void finishSend();
      return;
    }

    undoTimerRef.current = setInterval(() => {
      remaining -= 1;
      if (remaining <= 0) {
        void finishSend();
      } else {
        setUndoToast((prev) => ({ ...prev, countdown: remaining }));
      }
    }, 1000);
  };
  sendAction.current = () => {
    void handleSend();
  };

  const handleUndo = async () => {
    if (undoTimerRef.current) {
      clearInterval(undoTimerRef.current);
      undoTimerRef.current = null;
    }
    if (undoToast.scheduledId != null) {
      if (submitting.current) return;
      submitting.current = true;
      try {
        const result = await cancelScheduledSend(undoToast.scheduledId);
        if (!result.cancelled) throw new Error("Cancellation not confirmed");
        onMailChanged?.();
      } catch {
        setUndoToast((previous) => ({ ...previous, phase: "cancelFailed" }));
        return;
      } finally {
        submitting.current = false;
      }
    }
    setUndoToast({
      visible: false,
      countdown: undoDelaySeconds,
      phase: "sending",
    });
    // Keep draft intact for modification
  };

  return (
    <>
      {/* 1. Floating Docked Compose Window */}
      <div
        data-testid="webmail-compose-dock"
        data-compose-dock="true"
        inert={
          discarding ||
          preparing ||
          Boolean(
            undoToast.scheduledId ||
            scheduling.attempt.current ||
            direct.attempt.current,
          ) ||
          undefined
        }
        aria-busy={discarding || preparing || undefined}
        data-minimized={isMinimized ? "true" : "false"}
        onDragOver={(e) => {
          if (e.dataTransfer?.types?.includes("Files")) {
            e.preventDefault();
            setIsDragOverFiles(true);
          }
        }}
        onDragLeave={(e) => {
          if (!e.currentTarget.contains(e.relatedTarget as Node | null)) {
            setIsDragOverFiles(false);
          }
        }}
        onDrop={(e) => {
          setIsDragOverFiles(false);
          const files = Array.from(e.dataTransfer?.files ?? []);
          if (files.length > 0) {
            e.preventDefault();
            void addAttachmentFiles(files);
          }
        }}
        onPaste={(e) => {
          const files = Array.from(e.clipboardData?.files ?? []);
          if (files.length > 0) {
            e.preventDefault();
            void addAttachmentFiles(files);
          }
        }}
        className={`vellum-compose-surface fixed z-50 transition-all duration-200 bg-[var(--vellum-surface)] border shadow-2xl flex flex-col ${
          isDragOverFiles
            ? "border-[var(--brand-primary)] ring-2 ring-[var(--brand-primary)]"
            : "border-[var(--vellum-border)]"
        } ${
          isMaximized
            ? "inset-4 rounded-xl"
            : isMinimized
              ? "bottom-0 right-8 w-72 h-10 rounded-t-lg overflow-hidden"
              : `bottom-0 right-8 ${isAICompanionOpen ? "w-[880px]" : "w-[580px]"} h-[640px] rounded-t-xl`
        }`}
      >
        {/* Dock Header */}
        <div className="h-10 px-4 bg-[var(--vellum-ink)] text-[var(--vellum-cta-foreground)] flex items-center justify-between shrink-0 select-none rounded-t-lg">
          <span className="text-xs font-semibold truncate">
            {draft.subject || t("webmail_next.compose")}
          </span>
          <div className="flex items-center gap-1.5">
            <Button
              type="button"
              variant="ghost"
              size="icon"
              onClick={() => {
                if (readingAttachments || discarding) return;
                if (onMinimizeToTray && !isMinimized) {
                  onMinimizeToTray({
                    from: from || undefined,
                    to: draft.to,
                    cc: draft.cc || [],
                    bcc: draft.bcc || [],
                    subject: draft.subject,
                    html: draft.html || "",
                    text: draft.text,
                    attachments: draft.attachments || [],
                    uid: draft.uid,
                    uidValidity: draft.uid_validity,
                    inReplyTo: inReplyTo || draft.in_reply_to,
                  });
                  return;
                }
                setIsMinimized((p) => !p);
              }}
              className="h-6 w-6 p-1 hover:bg-[var(--vellum-cta-foreground)]/20 hover:text-[var(--vellum-cta-foreground)] rounded text-[var(--vellum-cta-foreground)]"
              aria-label={
                isMinimized
                  ? t("webmail_next.expand")
                  : t("webmail_next.minimize")
              }
              title={
                isMinimized
                  ? t("webmail_next.expand")
                  : t("webmail_next.minimize")
              }
            >
              <Minus className="w-3.5 h-3.5" />
            </Button>
            <Button
              type="button"
              variant="ghost"
              size="icon"
              onClick={() => {
                const params = new URLSearchParams();
                if (draft.to.length) params.set("to", draft.to.join(","));
                if (draft.subject) params.set("subject", draft.subject);
                window.open(
                  `/webmail/compose?${params.toString()}`,
                  "_blank",
                  "noopener",
                );
              }}
              className="h-6 w-6 p-1 hover:bg-[var(--vellum-cta-foreground)]/20 hover:text-[var(--vellum-cta-foreground)] rounded text-[var(--vellum-cta-foreground)]"
              aria-label={t("webmail_next.popout_window", "Open in new window")}
              title={t("webmail_next.popout_window", "Open in new window")}
            >
              <ExternalLink className="w-3.5 h-3.5" />
            </Button>
            <Button
              type="button"
              variant="ghost"
              size="icon"
              onClick={() => setIsMaximized((p) => !p)}
              className="h-6 w-6 p-1 hover:bg-[var(--vellum-cta-foreground)]/20 hover:text-[var(--vellum-cta-foreground)] rounded text-[var(--vellum-cta-foreground)]"
              aria-label={
                isMaximized
                  ? t("webmail_next.restore")
                  : t("webmail_next.maximize")
              }
              title={
                isMaximized
                  ? t("webmail_next.restore")
                  : t("webmail_next.maximize")
              }
            >
              {isMaximized ? (
                <Minimize2 className="w-3.5 h-3.5" />
              ) : (
                <Maximize2 className="w-3.5 h-3.5" />
              )}
            </Button>
            <Button
              data-testid="compose-close-button"
              type="button"
              variant="ghost"
              size="icon"
              onClick={() => handleClose.current()}
              className="h-6 w-6 p-1 hover:bg-[var(--vellum-cta-foreground)]/20 hover:text-[var(--vellum-cta-foreground)] rounded text-[var(--vellum-cta-foreground)]"
              aria-label={t("webmail_next.close")}
              title={t("webmail_next.close")}
            >
              <X className="w-3.5 h-3.5" />
            </Button>
          </div>
        </div>

        {/* Dock Body (Hidden when minimized) */}
        {!isMinimized && (
          <div className="flex-1 flex overflow-hidden bg-[var(--vellum-surface)]">
            {/* Left Column: Editor & Form Controls */}
            <div className="flex-1 flex flex-col min-w-0 overflow-hidden bg-[var(--vellum-surface)]">
              {/* Header Form: From identity, Recipient chips & Cc/Bcc */}
              <div className="px-4 pt-2 border-b border-[var(--vellum-border)] space-y-0.5 bg-[var(--vellum-surface)] shrink-0">
                {(identities.length > 0 || mailSourceAccounts.length > 0) && (
                  <div className="flex items-center gap-2 py-1 border-b border-[var(--vellum-border-subtle)]">
                    <span className="text-xs text-[var(--vellum-ink-secondary)] shrink-0">
                      {t("webmail_next.from_label", "From")}
                    </span>
                    <div className="relative flex items-center">
                      <select
                        data-testid="compose-from-select"
                        value={from}
                        onChange={(e) => handleSelectIdentity(e.target.value)}
                        className="appearance-none bg-transparent pr-5 text-xs font-medium text-[var(--vellum-ink)] focus:outline-none"
                      >
                        {identities.map((id) => (
                          <option key={id.address} value={id.address}>
                            {id.address}
                          </option>
                        ))}
                        {mailSourceAccounts.map((acct) => {
                          const val = `source:${acct.sourceId}:${acct.id}`;
                          return (
                            <option key={val} value={val}>
                              {acct.displayName
                                ? `${acct.displayName} <${acct.email}>`
                                : acct.email}
                              {acct.providerLabel
                                ? ` (${acct.providerLabel})`
                                : ""}
                            </option>
                          );
                        })}
                      </select>
                      <ChevronDown className="w-3 h-3 text-[var(--vellum-ink-secondary)] pointer-events-none -ml-4" />
                    </div>
                  </div>
                )}
                <div className="relative">
                  <WebmailRecipientChips
                    label="To"
                    recipients={draft.to}
                    onChange={(to) => updateDraft({ to })}
                    testId="compose-to-input"
                  />
                  <div className="absolute right-0 top-1.5 flex items-center gap-2 text-xs text-[var(--vellum-ink-secondary)]">
                    {!showCc && (
                      <Button
                        type="button"
                        variant="ghost"
                        size="sm"
                        onClick={() => setShowCc(true)}
                        className="h-auto px-1 py-0 text-xs font-normal hover:bg-transparent hover:text-[var(--vellum-ink)]"
                      >
                        Cc
                      </Button>
                    )}
                    {!showBcc && (
                      <Button
                        type="button"
                        variant="ghost"
                        size="sm"
                        onClick={() => setShowBcc(true)}
                        className="h-auto px-1 py-0 text-xs font-normal hover:bg-transparent hover:text-[var(--vellum-ink)]"
                      >
                        Bcc
                      </Button>
                    )}
                  </div>
                </div>

                {showCc && (
                  <WebmailRecipientChips
                    label="Cc"
                    recipients={draft.cc || []}
                    onChange={(cc) => updateDraft({ cc })}
                    testId="compose-cc-input"
                  />
                )}

                {showBcc && (
                  <WebmailRecipientChips
                    label="Bcc"
                    recipients={draft.bcc || []}
                    onChange={(bcc) => updateDraft({ bcc })}
                    testId="compose-bcc-input"
                  />
                )}

                <div className="flex items-center py-1">
                  <Input
                    data-testid="compose-subject-input"
                    type="text"
                    value={draft.subject}
                    onChange={(e) => updateDraft({ subject: e.target.value })}
                    placeholder={t("compose.subject_placeholder")}
                    className="w-full h-auto border-0 shadow-none px-0 bg-transparent text-xs text-[var(--vellum-ink)] font-medium focus-visible:ring-0 py-1"
                  />
                </div>
              </div>

              {/* Attachment Error Notice */}
              {attachmentError && (
                <div
                  data-testid="attachment-error-notice"
                  className="px-4 py-1.5 bg-[var(--vellum-danger-fill)] border-b border-[var(--vellum-danger-border)] flex items-center gap-2 text-xs text-[var(--vellum-danger-strong)]"
                >
                  <AlertCircle className="w-3.5 h-3.5 shrink-0" />
                  <span>{attachmentError}</span>
                </div>
              )}

              {/* Attachments Pill List */}
              {draft.attachments && draft.attachments.length > 0 && (
                <div className="px-4 py-1.5 border-b border-[var(--vellum-border)] flex flex-wrap gap-1.5 max-h-24 overflow-y-auto bg-[var(--vellum-ground)]">
                  {draft.attachments.map((att, idx) => (
                    <div
                      key={att.filename + idx}
                      className="flex items-center gap-1 px-2 py-0.5 bg-[var(--vellum-surface)] border border-[var(--vellum-border)] rounded text-xs text-[var(--vellum-ink)]"
                    >
                      <Paperclip className="w-3 h-3 text-[var(--vellum-ink-secondary)]" />
                      <span className="truncate max-w-[140px]">
                        {att.filename}
                      </span>
                      <Button
                        type="button"
                        variant="ghost"
                        size="icon"
                        onClick={() => handleRemoveAttachment(idx)}
                        className="h-4 w-4 p-0.5 hover:bg-transparent hover:text-[var(--vellum-danger-strong)]"
                      >
                        <X className="w-3 h-3" />
                      </Button>
                    </div>
                  ))}
                </div>
              )}

              {/* TipTap Rich Text Editor */}
              <WebmailEditorTiptap
                content={draft.html || draft.text}
                isPlainText={isPlainText}
                onChange={(html, text) => updateDraft({ html, text })}
                onTogglePlainText={() => setIsPlainText((p) => !p)}
                onOpenAISettings={onOpenAISettings}
                snippets={snippets}
                editorApiRef={editorApiRef}
              />

              {/* Dock Bottom Footer Bar */}
              <div className="h-12 px-4 border-t border-[var(--vellum-border)] bg-[var(--vellum-ground)] flex items-center justify-between shrink-0 select-none">
                <div className="flex items-center gap-2">
                  <div
                    className="relative flex items-center"
                    ref={scheduleMenuRef}
                  >
                    <Button
                      data-testid="compose-send-button"
                      type="button"
                      size="sm"
                      onClick={handleSend}
                      disabled={
                        draft.to.length === 0 ||
                        Boolean(attachmentError) ||
                        (undoToast.visible && undoToast.phase === "sending")
                      }
                      className="h-auto flex items-center gap-2 px-4 py-1.5 bg-[var(--vellum-cta)] hover:bg-[var(--vellum-cta)] text-[var(--vellum-cta-foreground)] text-xs font-semibold rounded-none rounded-l-lg shadow-sm hover:brightness-105 active:brightness-95 disabled:opacity-50 disabled:pointer-events-none transition-all"
                    >
                      <Send className="w-3.5 h-3.5" />
                      <span>{t("webmail_next.send")}</span>
                    </Button>
                    <button
                      ref={scheduleButtonRef}
                      data-testid="compose-schedule-toggle"
                      type="button"
                      disabled={
                        draft.to.length === 0 || Boolean(attachmentError)
                      }
                      onClick={() => setScheduleOpen((o) => !o)}
                      className="px-1.5 py-1.5 bg-[var(--vellum-cta)] text-[var(--vellum-cta-foreground)] border-l border-white/20 rounded-r-lg hover:brightness-105 disabled:opacity-50"
                      title={t("webmail_next.schedule_send", "Schedule send")}
                      aria-label={t(
                        "webmail_next.schedule_send",
                        "Schedule send",
                      )}
                    >
                      <Clock className="w-3.5 h-3.5" />
                    </button>
                    {scheduleOpen && (
                      <div className="absolute bottom-10 left-0 z-40 w-60 rounded-lg border border-[var(--vellum-border)] bg-[var(--vellum-surface)] shadow-xl p-2 space-y-1.5 text-xs">
                        {[
                          {
                            label: t(
                              "webmail_next.schedule_tomorrow_morning",
                              "Tomorrow 09:00",
                            ),
                            at: () => {
                              const d = new Date();
                              d.setDate(d.getDate() + 1);
                              d.setHours(9, 0, 0, 0);
                              return d.toISOString();
                            },
                          },
                          {
                            label: t(
                              "webmail_next.schedule_tomorrow_afternoon",
                              "Tomorrow 14:00",
                            ),
                            at: () => {
                              const d = new Date();
                              d.setDate(d.getDate() + 1);
                              d.setHours(14, 0, 0, 0);
                              return d.toISOString();
                            },
                          },
                        ].map((preset) => (
                          <Button
                            key={preset.label}
                            type="button"
                            variant="ghost"
                            size="sm"
                            onClick={() => void handleScheduleAt(preset.at())}
                            className="w-full h-auto justify-start text-left px-2.5 py-1.5 rounded hover:bg-[var(--vellum-surface-muted)] text-xs font-normal text-[var(--vellum-ink)]"
                          >
                            {preset.label}
                          </Button>
                        ))}
                        <div className="pt-1 border-t border-[var(--vellum-border)] flex items-center gap-1">
                          <Input
                            type="datetime-local"
                            min={new Date(Date.now() + 60_000)
                              .toISOString()
                              .slice(0, 16)}
                            value={customScheduleAt}
                            onChange={(e) =>
                              setCustomScheduleAt(e.target.value)
                            }
                            className="flex-1 h-7 px-1.5 rounded border-[var(--vellum-border)] bg-[var(--vellum-ground)] text-xs text-[var(--vellum-ink)] shadow-none"
                          />
                          <Button
                            type="button"
                            size="sm"
                            disabled={!customScheduleAt}
                            onClick={() =>
                              void handleScheduleAt(customScheduleAt)
                            }
                            className="px-2 h-7 rounded bg-[var(--vellum-cta)] hover:bg-[var(--vellum-cta-hover)] text-[var(--vellum-cta-foreground)] text-xs font-medium disabled:opacity-50"
                          >
                            {t("webmail_next.schedule_go", "Set")}
                          </Button>
                        </div>
                      </div>
                    )}
                  </div>

                  {snippets.length > 0 && (
                    <div className="relative" ref={snippetsMenuRef}>
                      <button
                        ref={snippetsButtonRef}
                        type="button"
                        onClick={() => setSnippetsOpen((o) => !o)}
                        className="p-1.5 text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)] hover:bg-[var(--vellum-border)] rounded transition-colors"
                        title={t("webmail_next.snippets", "Snippets")}
                        aria-label={t("webmail_next.snippets", "Snippets")}
                      >
                        <FileText className="w-4 h-4" />
                      </button>
                      {snippetsOpen && (
                        <div className="absolute bottom-10 left-0 z-40 w-56 rounded-lg border border-[var(--vellum-border)] bg-[var(--vellum-surface)] shadow-xl py-1">
                          {snippets.map((s) => (
                            <Button
                              key={s.id}
                              type="button"
                              variant="ghost"
                              onClick={() => {
                                setSnippetsOpen(false);
                                if (editorApiRef.current) {
                                  editorApiRef.current.insertContent(s.content);
                                } else {
                                  updateDraft({
                                    text: `${draft.text || ""}${draft.text ? "\n" : ""}${s.content}`,
                                  });
                                }
                              }}
                              className="w-full h-auto rounded-none flex-col items-start text-left px-3 py-1.5 text-xs font-normal hover:bg-[var(--vellum-surface-muted)]"
                            >
                              <div className="font-medium text-[var(--vellum-ink)] truncate">
                                {s.title}
                              </div>
                              <div className="text-[var(--vellum-ink-secondary)] truncate">
                                /{s.shortcut}
                              </div>
                            </Button>
                          ))}
                        </div>
                      )}
                    </div>
                  )}

                  <label
                    className="p-1.5 text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)] hover:bg-[var(--vellum-border)] rounded cursor-pointer transition-colors"
                    title={t(
                      "webmail_next.attach_file_limit",
                      "Attach file (max 5MB single, 10MB total)",
                    )}
                  >
                    <Paperclip className="w-4 h-4" />
                    <input
                      data-testid="compose-file-input"
                      type="file"
                      multiple
                      disabled={readingAttachments || discarding}
                      onChange={handleFileUpload}
                      className="hidden"
                    />
                  </label>

                  {/* AI Writing Assistant Toggle Button */}
                  {aiCaps.canWriteAssist && (
                    <Button
                      data-testid="compose-ai-button"
                      type="button"
                      variant="ghost"
                      size="sm"
                      onClick={() => setIsAICompanionOpen((p) => !p)}
                      className={`h-auto flex items-center gap-1.5 px-2.5 py-1.5 rounded-lg text-xs font-medium transition-colors ${
                        isAICompanionOpen
                          ? "bg-[var(--vellum-ai-accent-soft)] text-[var(--vellum-ai-accent-strong)]"
                          : "text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)] hover:bg-[var(--vellum-border)]"
                      }`}
                      title={t("webmail_next.ai_companion_toggle")}
                    >
                      <Sparkles className="w-3.5 h-3.5 text-[var(--vellum-ai-accent)]" />
                      <span>{t("webmail_next.ai_companion_btn")}</span>
                    </Button>
                  )}
                  {composeToolbarSlot}
                </div>

                <div className="flex items-center gap-3 text-xs text-[var(--vellum-ink-secondary)]">
                  {readingAttachments ? (
                    <span role="status">
                      {t("page.webmail.compose_reading_attachments")}
                    </span>
                  ) : isSaving ? (
                    <span data-testid="draft-status-indicator">
                      {t("webmail_next.saving_draft", "Saving draft...")}
                    </span>
                  ) : discardError ? (
                    <span role="alert">{t(discardError)}</span>
                  ) : lastSaveFailed ? (
                    <span
                      data-testid="draft-save-error-notice"
                      role="status"
                      className="flex items-center gap-2 text-[var(--vellum-danger-strong)]"
                    >
                      {saveErrorCode
                        ? t(`error.${saveErrorCode}`)
                        : t("webmail_next.draft_save_failed")}
                      <Button
                        type="button"
                        variant="link"
                        size="sm"
                        data-testid="draft-save-retry"
                        onClick={() => void retrySave()}
                        className="h-auto p-0 text-xs text-[var(--vellum-danger-strong)] underline underline-offset-2 font-medium hover:opacity-80"
                      >
                        {t("webmail_next.draft_retry_save")}
                      </Button>
                    </span>
                  ) : (
                    <span data-testid="draft-status-indicator">
                      {lastSavedAt
                        ? `${t("webmail_next.draft_saved")} ${lastSavedAt}`
                        : !draft.uid &&
                            (draft.subject.trim() ||
                              draft.text.trim() ||
                              draft.to.length > 0)
                          ? t("webmail_next.draft_local_only")
                          : ""}
                    </span>
                  )}

                  <Button
                    type="button"
                    variant="ghost"
                    size="icon"
                    disabled={readingAttachments || discarding}
                    onClick={async () => {
                      setDiscarding(true);
                      try {
                        if (await discardDraft()) {
                          onClose();
                        }
                      } finally {
                        setDiscarding(false);
                      }
                    }}
                    className="h-7 w-7 p-1.5 text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-danger-strong)] hover:bg-[var(--vellum-border)] rounded transition-colors"
                    title={t("page.webmail.compose_discard")}
                  >
                    <Trash2 className="w-4 h-4" />
                  </Button>
                </div>
              </div>
            </div>

            {/* Right Column: Side-by-Side AI Companion Panel */}
            {aiCaps.canWriteAssist && isAICompanionOpen && (
              <WebmailComposeAICompanion
                currentSubject={draft.subject}
                currentBody={draft.text || draft.html || ""}
                isReply={draft.subject.startsWith("Re:")}
                onRollback={(ver) => {
                  updateDraft({
                    subject: ver.subject,
                    text: ver.body,
                    html: ver.body,
                  });
                }}
                onApply={(ver) => {
                  updateDraft({
                    subject: ver.subject,
                    text: ver.body,
                    html: ver.body,
                  });
                }}
                onClose={() => setIsAICompanionOpen(false)}
                onOpenAISettings={onOpenAISettings}
              />
            )}
          </div>
        )}
      </div>

      {/* 2. Send Toast — strictly reflects the send API terminal state:
          countdown/cancel window while "sending", success only after the
          POST resolves, failure keeps the draft with an explicit retry. */}
      {undoToast.visible && (
        <div
          data-testid="undo-send-toast"
          className="fixed bottom-6 left-1/2 -translate-x-1/2 z-[100] px-4 py-2 bg-[var(--vellum-ink)] text-[var(--vellum-cta-foreground)] rounded-lg shadow-2xl flex items-center gap-4 text-xs font-medium animate-in fade-in slide-in-from-bottom-2"
        >
          {undoToast.phase === "submissionUnconfirmed" ? (
            <span data-testid="send-unconfirmed-toast" role="alert">
              {t("error.MAILBOX_SEND_UNCERTAIN")}
            </span>
          ) : undoToast.phase === "unconfirmed" ||
            undoToast.phase === "cancelFailed" ? (
            <span role="alert">
              {t(
                undoToast.phase === "unconfirmed"
                  ? "page.webmail.compose_schedule_uncertain"
                  : "page.webmail.scheduled_cancel_failed",
              )}
            </span>
          ) : undoToast.phase === "failed" ? (
            <span
              data-testid="send-failed-toast"
              role="status"
              className="text-[var(--vellum-danger-strong)]"
            >
              {t("webmail_next.send_failed")}
            </span>
          ) : undoToast.phase === "sent" ? (
            <span data-testid="send-sent-toast">
              {t("webmail_next.mail_sent")}
            </span>
          ) : (
            <span data-testid="send-pending-toast">
              {t("webmail_next.send_pending")} ({undoToast.countdown}s)
            </span>
          )}
          {((undoToast.phase === "sending" && undoToast.countdown > 0) ||
            undoToast.phase === "cancelFailed") && (
            <Button
              data-testid="undo-send-button"
              type="button"
              variant="ghost"
              size="sm"
              onClick={handleUndo}
              className="h-auto flex items-center gap-1 px-2 py-0.5 bg-[var(--vellum-cta-foreground)]/20 hover:bg-[var(--vellum-cta-foreground)]/30 hover:text-[var(--vellum-cta-foreground)] text-[var(--vellum-cta-foreground)] rounded text-xs font-bold transition-colors"
            >
              <RotateCcw className="w-3 h-3" />
              <span>{t("webmail_next.undo_send")}</span>
            </Button>
          )}
          {(undoToast.phase === "failed" ||
            undoToast.phase === "unconfirmed" ||
            undoToast.phase === "submissionUnconfirmed") && (
            <Button
              data-testid="send-retry-button"
              type="button"
              variant="ghost"
              size="sm"
              onClick={() =>
                void (timedRetry.current
                  ? handleScheduleAt(timedRetry.current)
                  : handleSend())
              }
              className="h-auto flex items-center gap-1 px-2 py-0.5 bg-[var(--vellum-cta-foreground)]/20 hover:bg-[var(--vellum-cta-foreground)]/30 hover:text-[var(--vellum-cta-foreground)] text-[var(--vellum-cta-foreground)] rounded text-xs font-bold transition-colors"
            >
              <RotateCcw className="w-3 h-3" />
              <span>{t("webmail_next.send_retry")}</span>
            </Button>
          )}
        </div>
      )}
    </>
  );
}
