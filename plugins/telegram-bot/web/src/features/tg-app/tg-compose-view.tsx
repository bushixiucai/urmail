import {
  ChangeEvent,
  FormEvent,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { useTranslation } from "react-i18next";
import {
  ChevronDown,
  ChevronUp,
  Paperclip,
  Send,
  Trash2,
  X,
} from "lucide-react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import {
  getTelegramWebApp,
  hapticError,
  hapticSelection,
  hapticSuccess,
} from "./telegram-sdk";
import {
  listTgContacts,
  sendTgMail,
  TgContactItem,
  TgMailboxBinding,
  TgSendAttachment,
} from "./tg-app-api";
import { formatFileSize } from "./tg-app-utils";

const MAX_ATTACHMENT_BYTES = 5 * 1024 * 1024;
const MAX_TOTAL_ATTACHMENT_BYTES = 10 * 1024 * 1024;
const MAX_ATTACHMENTS = 10;

export interface ComposeSeed {
  mailboxId?: number;
  to?: string;
  cc?: string;
  bcc?: string;
  subject?: string;
  body?: string;
  quotedText?: string;
  inReplyTo?: string;
  references?: string;
  attachments?: AttachedFile[];
  skipSignature?: boolean;
  nonce: number;
}

export interface PendingTgSend {
  mailboxId: number;
  payload: {
    to: string[];
    cc?: string[];
    bcc?: string[];
    subject: string;
    body: string;
    in_reply_to?: string;
    references?: string;
    attachments?: TgSendAttachment[];
  };
  restoreSeed: Omit<ComposeSeed, "nonce">;
}

export interface TgComposeViewProps {
  bindings: TgMailboxBinding[];
  defaultMailboxId: number;
  signatureByMailbox?: Record<number, string>;
  seed: ComposeSeed | null;
  onQueueSend?: (pending: PendingTgSend) => void;
  onSent: () => void;
}

export interface AttachedFile extends TgSendAttachment {
  size: number;
}

function readFileAsBase64(file: File): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => {
      const res = typeof reader.result === "string" ? reader.result : "";
      const idx = res.indexOf(",");
      resolve(idx >= 0 ? res.slice(idx + 1) : res);
    };
    reader.onerror = () => reject(reader.error ?? new Error("read failed"));
    reader.readAsDataURL(file);
  });
}

function draftKey(mailboxId: number): string {
  return `urmail_tg_compose_draft_v1_${mailboxId}`;
}

export function TgComposeView({
  bindings,
  defaultMailboxId,
  signatureByMailbox,
  seed,
  onQueueSend,
  onSent,
}: TgComposeViewProps) {
  const { t } = useTranslation();
  const errorMessage = useApiErrorMessage();

  const [mailboxId, setMailboxId] = useState<number>(
    seed?.mailboxId || defaultMailboxId || bindings[0]?.mailbox_id || 0,
  );
  const [to, setTo] = useState("");
  const [cc, setCc] = useState("");
  const [bcc, setBcc] = useState("");
  const [showCc, setShowCc] = useState(false);
  const [showBcc, setShowBcc] = useState(false);
  const [subject, setSubject] = useState("");
  const [body, setBody] = useState("");
  const [quotedText, setQuotedText] = useState("");
  const [showQuoted, setShowQuoted] = useState(false);
  const [includeSignature, setIncludeSignature] = useState(true);
  const [inReplyTo, setInReplyTo] = useState("");
  const [references, setReferences] = useState("");
  const [attachments, setAttachments] = useState<AttachedFile[]>([]);
  const [sending, setSending] = useState(false);
  const [statusMsg, setStatusMsg] = useState<{
    kind: "ok" | "err";
    text: string;
  } | null>(null);
  const [draftSavedHint, setDraftSavedHint] = useState(false);

  const signatureText = (signatureByMailbox?.[mailboxId] ?? "").trim();

  // Recent contacts autocomplete
  const [contacts, setContacts] = useState<TgContactItem[]>([]);
  const [toFocused, setToFocused] = useState(false);
  const fileInputRef = useRef<HTMLInputElement | null>(null);

  // Apply reply/forward/draft/undo seed when changed.
  useEffect(() => {
    if (!seed) return;
    if (seed.mailboxId) setMailboxId(seed.mailboxId);
    setTo(seed.to ?? "");
    setCc(seed.cc ?? "");
    setBcc(seed.bcc ?? "");
    setShowCc(Boolean(seed.cc));
    setShowBcc(Boolean(seed.bcc));
    setSubject(seed.subject ?? "");
    setBody(seed.body ?? "");
    setQuotedText(seed.quotedText ?? "");
    setShowQuoted(false);
    setIncludeSignature(!seed.skipSignature);
    setInReplyTo(seed.inReplyTo ?? "");
    setReferences(seed.references ?? "");
    setAttachments(seed.attachments ?? []);
    setStatusMsg(null);
  }, [seed]);

  // Restore draft from localStorage when opening blank compose.
  useEffect(() => {
    if (seed || !mailboxId) return;
    try {
      const raw = window.localStorage.getItem(draftKey(mailboxId));
      if (!raw) return;
      const saved = JSON.parse(raw) as {
        to?: string;
        cc?: string;
        bcc?: string;
        subject?: string;
        body?: string;
      };
      if (saved.to || saved.cc || saved.bcc || saved.subject || saved.body) {
        setTo(saved.to ?? "");
        setCc(saved.cc ?? "");
        setBcc(saved.bcc ?? "");
        if (saved.cc) setShowCc(true);
        if (saved.bcc) setShowBcc(true);
        setSubject(saved.subject ?? "");
        setBody(saved.body ?? "");
      }
    } catch {
      // ignore corrupted draft
    }
  }, [mailboxId, seed]);

  // Auto-save draft to localStorage.
  useEffect(() => {
    if (!mailboxId) return;
    const timer = window.setTimeout(() => {
      try {
        if (
          !to.trim() &&
          !cc.trim() &&
          !bcc.trim() &&
          !subject.trim() &&
          !body.trim()
        ) {
          window.localStorage.removeItem(draftKey(mailboxId));
          setDraftSavedHint(false);
          return;
        }
        window.localStorage.setItem(
          draftKey(mailboxId),
          JSON.stringify({ to, cc, bcc, subject, body }),
        );
        setDraftSavedHint(true);
      } catch {
        // storage quota full
      }
    }, 500);
    return () => window.clearTimeout(timer);
  }, [mailboxId, to, cc, bcc, subject, body]);

  // Load recent contacts for selected mailbox.
  useEffect(() => {
    if (!mailboxId) return;
    let cancelled = false;
    void listTgContacts(mailboxId, "", 30)
      .then((res) => {
        if (!cancelled) setContacts(res.contacts ?? []);
      })
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, [mailboxId]);

  const filteredContacts = useMemo(() => {
    const tokens = to.split(/[,\s;]+/);
    const last = (tokens[tokens.length - 1] ?? "").trim().toLowerCase();
    const existing = new Set(
      tokens
        .slice(0, -1)
        .map((s) => s.trim().toLowerCase())
        .filter(Boolean),
    );
    return contacts
      .filter((c) => !existing.has(c.email.toLowerCase()))
      .filter(
        (c) =>
          !last ||
          c.email.toLowerCase().includes(last) ||
          (c.display_name ?? "").toLowerCase().includes(last),
      )
      .slice(0, 6);
  }, [contacts, to]);

  const pickContact = (email: string) => {
    hapticSelection();
    const parts = to
      .split(",")
      .map((s) => s.trim())
      .filter(Boolean);
    if (parts.length > 0 && !parts[parts.length - 1].includes("@")) {
      parts[parts.length - 1] = email;
    } else {
      parts.push(email);
    }
    setTo(parts.join(", ") + ", ");
    setToFocused(false);
  };

  const handleFileChange = async (e: ChangeEvent<HTMLInputElement>) => {
    const files = Array.from(e.target.files ?? []);
    e.target.value = "";
    if (files.length === 0) return;

    let currentTotal = attachments.reduce((acc, a) => acc + a.size, 0);
    const next = [...attachments];
    for (const file of files) {
      if (next.length >= MAX_ATTACHMENTS) {
        setStatusMsg({
          kind: "err",
          text: t("tg_app.att_limit_count", {
            max: MAX_ATTACHMENTS,
            defaultValue: `最多可添加 ${MAX_ATTACHMENTS} 个附件`,
          }),
        });
        break;
      }
      if (file.size > MAX_ATTACHMENT_BYTES) {
        setStatusMsg({
          kind: "err",
          text: t("tg_app.att_limit_single", {
            name: file.name,
            defaultValue: `${file.name} 超过 5 MB 限制`,
          }),
        });
        continue;
      }
      if (currentTotal + file.size > MAX_TOTAL_ATTACHMENT_BYTES) {
        setStatusMsg({
          kind: "err",
          text: t("tg_app.att_limit_total", {
            defaultValue: "附件总大小不能超过 10 MB",
          }),
        });
        break;
      }
      try {
        const b64 = await readFileAsBase64(file);
        next.push({
          filename: file.name || "attachment.bin",
          content_type: file.type || "application/octet-stream",
          content_base64: b64,
          size: file.size,
        });
        currentTotal += file.size;
      } catch {
        // skip unreadable file
      }
    }
    setAttachments(next);
  };

  const submitSend = async (e?: FormEvent) => {
    e?.preventDefault();
    if (!mailboxId || sending) return;
    const toList = to
      .split(/[,\n;]/)
      .map((s) => s.trim())
      .filter(Boolean);
    const ccList = cc
      .split(/[,\n;]/)
      .map((s) => s.trim())
      .filter(Boolean);
    const bccList = bcc
      .split(/[,\n;]/)
      .map((s) => s.trim())
      .filter(Boolean);
    if (toList.length === 0) {
      setStatusMsg({
        kind: "err",
        text: t("tg_app.to_required", { defaultValue: "请填写至少一个收件人" }),
      });
      return;
    }
    let bodyWithSig = body.trim();
    if (
      includeSignature &&
      signatureText &&
      !bodyWithSig.includes(signatureText)
    ) {
      bodyWithSig = bodyWithSig
        ? `${bodyWithSig}\n\n-- \n${signatureText}`
        : `-- \n${signatureText}`;
    }
    const combinedBody = quotedText.trim()
      ? `${bodyWithSig}\n\n${quotedText.trim()}`
      : bodyWithSig;
    if (!combinedBody) {
      setStatusMsg({
        kind: "err",
        text: t("tg_app.body_required", { defaultValue: "请输入邮件正文" }),
      });
      return;
    }

    const payload = {
      to: toList,
      cc: ccList.length > 0 ? ccList : undefined,
      bcc: bccList.length > 0 ? bccList : undefined,
      subject: subject.trim(),
      body: combinedBody,
      in_reply_to: inReplyTo || undefined,
      references: references || undefined,
      attachments:
        attachments.length > 0
          ? attachments.map(({ filename, content_type, content_base64 }) => ({
              filename,
              content_type,
              content_base64,
            }))
          : undefined,
    };

    if (onQueueSend) {
      const restoreSeed: Omit<ComposeSeed, "nonce"> = {
        mailboxId,
        to,
        cc,
        bcc,
        subject,
        body,
        quotedText,
        inReplyTo,
        references,
        attachments: [...attachments],
        skipSignature: !includeSignature,
      };
      try {
        window.localStorage.removeItem(draftKey(mailboxId));
      } catch {
        // ignore
      }
      setTo("");
      setCc("");
      setBcc("");
      setSubject("");
      setBody("");
      setQuotedText("");
      setInReplyTo("");
      setReferences("");
      setAttachments([]);
      setDraftSavedHint(false);
      onQueueSend({ mailboxId, payload, restoreSeed });
      return;
    }

    setSending(true);
    setStatusMsg(null);
    try {
      await sendTgMail(mailboxId, payload);
      hapticSuccess();
      try {
        window.localStorage.removeItem(draftKey(mailboxId));
      } catch {
        // ignore
      }
      setTo("");
      setCc("");
      setBcc("");
      setSubject("");
      setBody("");
      setQuotedText("");
      setInReplyTo("");
      setReferences("");
      setAttachments([]);
      setDraftSavedHint(false);
      setStatusMsg({
        kind: "ok",
        text: t("tg_app.sent_success", { defaultValue: "邮件已发送" }),
      });
      onSent();
    } catch (err: unknown) {
      hapticError();
      setStatusMsg({ kind: "err", text: errorMessage(err) });
    } finally {
      setSending(false);
    }
  };

  const sendRef = useRef(submitSend);
  sendRef.current = submitSend;

  // Sync Telegram native MainButton with send action.
  useEffect(() => {
    const wa = getTelegramWebApp();
    const mb = wa?.MainButton;
    if (!mb) return;
    const onClick = () => void sendRef.current();
    mb.setText(t("tg_app.send_btn", { defaultValue: "发送邮件" }));
    if (sending) {
      mb.showProgress?.(false);
      mb.disable?.();
    } else {
      mb.hideProgress?.();
      mb.enable?.();
    }
    mb.show();
    mb.onClick(onClick);
    return () => {
      mb.offClick(onClick);
      mb.hideProgress?.();
      mb.hide();
    };
  }, [sending, t]);

  const clearDraft = () => {
    setTo("");
    setCc("");
    setBcc("");
    setSubject("");
    setBody("");
    setQuotedText("");
    setInReplyTo("");
    setReferences("");
    setAttachments([]);
    setDraftSavedHint(false);
    setStatusMsg(null);
    if (mailboxId) {
      try {
        window.localStorage.removeItem(draftKey(mailboxId));
      } catch {
        // ignore
      }
    }
  };

  const hasNativeMainButton = Boolean(getTelegramWebApp()?.MainButton);

  return (
    <form
      onSubmit={submitSend}
      className={`space-y-3 p-3 ${hasNativeMainButton ? "pb-6" : "pb-24"}`}
    >
      <div className="flex items-center justify-between">
        <div className="flex items-center gap-2">
          <h2 className="text-sm font-semibold">
            {t("tg_app.compose_title", { defaultValue: "撰写邮件" })}
          </h2>
          {draftSavedHint && (
            <span className="text-[11px] text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
              {t("tg_app.draft_saved", { defaultValue: "草稿已自动保存" })}
            </span>
          )}
        </div>
        {(to || cc || bcc || subject || body || attachments.length > 0) && (
          <Button
            type="button"
            variant="ghost"
            size="sm"
            className="h-7 rounded-lg px-2 text-xs text-muted-foreground"
            onClick={clearDraft}
          >
            <Trash2 className="mr-1 h-3.5 w-3.5" />
            {t("tg_app.discard_draft", { defaultValue: "清空" })}
          </Button>
        )}
      </div>

      <div className="space-y-2.5 rounded-2xl border border-border/60 bg-[var(--tg-theme-section-bg-color,hsl(var(--card)))] p-3.5">
        {bindings.length > 1 && (
          <div className="flex items-center gap-2 border-b border-border/50 pb-2">
            <span className="w-12 shrink-0 text-xs text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
              {t("tg_app.from", { defaultValue: "发件" })}
            </span>
            <select
              value={mailboxId}
              onChange={(e) => setMailboxId(Number(e.target.value))}
              className="h-8 flex-1 bg-transparent text-xs font-medium outline-none"
            >
              {bindings.map((b) => (
                <option key={b.mailbox_id} value={b.mailbox_id}>
                  {b.mailbox_address}
                </option>
              ))}
            </select>
          </div>
        )}

        {/* To + Recent Contacts Autocomplete */}
        <div className="relative">
          <div className="flex items-center gap-2 border-b border-border/50 pb-2">
            <span className="w-12 shrink-0 text-xs text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
              {t("tg_app.to", { defaultValue: "收件人" })}
            </span>
            <Input
              value={to}
              onFocus={() => setToFocused(true)}
              onBlur={() => setTimeout(() => setToFocused(false), 180)}
              onChange={(e) => setTo(e.target.value)}
              placeholder="alice@example.com"
              className="h-8 border-0 bg-transparent px-0 text-sm shadow-none focus-visible:ring-0"
              required
            />
            <div className="flex shrink-0 items-center gap-2">
              {!showCc && (
                <button
                  type="button"
                  onClick={() => setShowCc(true)}
                  className="shrink-0 text-xs text-[var(--tg-theme-link-color,hsl(var(--primary)))]"
                >
                  Cc
                </button>
              )}
              {!showBcc && (
                <button
                  type="button"
                  onClick={() => setShowBcc(true)}
                  className="shrink-0 text-xs text-[var(--tg-theme-link-color,hsl(var(--primary)))]"
                >
                  Bcc
                </button>
              )}
            </div>
          </div>

          {toFocused && filteredContacts.length > 0 && (
            <div className="absolute left-0 right-0 top-full z-20 mt-1 overflow-hidden rounded-xl border border-border bg-[var(--tg-theme-bg-color,hsl(var(--popover)))] shadow-lg">
              {filteredContacts.map((c) => (
                <button
                  key={c.email}
                  type="button"
                  onMouseDown={(e) => {
                    e.preventDefault();
                    pickContact(c.email);
                  }}
                  className="flex w-full items-center justify-between px-3 py-2 text-left text-xs hover:bg-muted/60"
                >
                  <div className="min-w-0">
                    {c.display_name && (
                      <div className="truncate font-medium">
                        {c.display_name}
                      </div>
                    )}
                    <div className="truncate text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
                      {c.email}
                    </div>
                  </div>
                </button>
              ))}
            </div>
          )}
        </div>

        {showCc && (
          <div className="flex items-center gap-2 border-b border-border/50 pb-2">
            <span className="w-12 shrink-0 text-xs text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
              {t("tg_app.cc", { defaultValue: "抄送" })}
            </span>
            <Input
              value={cc}
              onChange={(e) => setCc(e.target.value)}
              placeholder="cc@example.com"
              className="h-8 border-0 bg-transparent px-0 text-sm shadow-none focus-visible:ring-0"
            />
          </div>
        )}

        {showBcc && (
          <div className="flex items-center gap-2 border-b border-border/50 pb-2">
            <span className="w-12 shrink-0 text-xs text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
              {t("tg_app.bcc", { defaultValue: "密送" })}
            </span>
            <Input
              value={bcc}
              onChange={(e) => setBcc(e.target.value)}
              placeholder="bcc@example.com"
              className="h-8 border-0 bg-transparent px-0 text-sm shadow-none focus-visible:ring-0"
            />
          </div>
        )}

        <div className="flex items-center gap-2 border-b border-border/50 pb-2">
          <span className="w-12 shrink-0 text-xs text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
            {t("tg_app.subject", { defaultValue: "主题" })}
          </span>
          <Input
            value={subject}
            onChange={(e) => setSubject(e.target.value)}
            placeholder={t("tg_app.subject_placeholder", {
              defaultValue: "邮件主题",
            })}
            className="h-8 border-0 bg-transparent px-0 text-sm shadow-none focus-visible:ring-0"
          />
        </div>

        <textarea
          value={body}
          onChange={(e) => setBody(e.target.value)}
          rows={7}
          placeholder={t("tg_app.body_placeholder", {
            defaultValue: "输入邮件正文...",
          })}
          className="w-full resize-none bg-transparent pt-1 text-sm leading-relaxed outline-none placeholder:text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]"
        />

        {signatureText && (
          <div className="space-y-1.5 rounded-xl bg-[var(--tg-theme-secondary-bg-color,hsl(var(--muted)/0.4))] p-2.5 text-xs">
            <div className="flex items-center justify-between">
              <span className="font-medium text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
                {t("tg_app.include_signature", { defaultValue: "附带签名" })}
              </span>
              <Switch
                aria-label={t("tg_app.include_signature", {
                  defaultValue: "附带签名",
                })}
                checked={includeSignature}
                onCheckedChange={(checked) => {
                  hapticSelection();
                  setIncludeSignature(checked);
                }}
              />
            </div>
            {includeSignature && (
              <pre className="whitespace-pre-wrap break-words font-sans text-[11px] opacity-75">
                -- {"\n"}
                {signatureText}
              </pre>
            )}
          </div>
        )}

        {quotedText && (
          <div className="rounded-xl bg-[var(--tg-theme-secondary-bg-color,hsl(var(--muted)/0.5))] p-2.5 text-xs">
            <button
              type="button"
              onClick={() => setShowQuoted((v) => !v)}
              className="flex w-full items-center justify-between font-medium text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]"
            >
              <span>
                {t("tg_app.quoted_original", {
                  defaultValue: "引用原邮件内容",
                })}
              </span>
              {showQuoted ? (
                <ChevronUp className="h-3.5 w-3.5" />
              ) : (
                <ChevronDown className="h-3.5 w-3.5" />
              )}
            </button>
            {showQuoted && (
              <pre className="mt-2 max-h-40 overflow-auto whitespace-pre-wrap break-words font-sans text-[11px] opacity-80">
                {quotedText}
              </pre>
            )}
          </div>
        )}
      </div>

      {/* Attachment picker + chips */}
      <div className="space-y-2">
        <input
          ref={fileInputRef}
          type="file"
          multiple
          onChange={(e) => void handleFileChange(e)}
          className="hidden"
        />
        <Button
          type="button"
          variant="outline"
          size="sm"
          className="h-9 rounded-xl text-xs"
          onClick={() => fileInputRef.current?.click()}
        >
          <Paperclip className="mr-1.5 h-3.5 w-3.5" />
          {t("tg_app.add_attachment", { defaultValue: "添加附件 / 图片" })}
        </Button>

        {attachments.length > 0 && (
          <div className="flex flex-wrap gap-1.5">
            {attachments.map((att, idx) => (
              <span
                key={`${att.filename}-${idx}`}
                className="inline-flex max-w-full items-center gap-1.5 rounded-full border border-border/70 bg-[var(--tg-theme-section-bg-color,hsl(var(--card)))] px-2.5 py-1 text-xs"
              >
                <span className="truncate max-w-[160px]">{att.filename}</span>
                <span className="shrink-0 text-[10px] opacity-65">
                  {formatFileSize(att.size)}
                </span>
                <button
                  type="button"
                  aria-label={t("tg_app.remove_attachment", {
                    defaultValue: "移除附件",
                  })}
                  onClick={() =>
                    setAttachments((prev) => prev.filter((_, i) => i !== idx))
                  }
                  className="text-muted-foreground hover:text-destructive"
                >
                  <X className="h-3 w-3" />
                </button>
              </span>
            ))}
          </div>
        )}
      </div>

      {statusMsg && (
        <div
          className={`rounded-xl px-3 py-2 text-xs ${
            statusMsg.kind === "ok"
              ? "bg-emerald-500/10 text-emerald-700 dark:text-emerald-300"
              : "bg-destructive/10 text-destructive"
          }`}
        >
          {statusMsg.text}
        </div>
      )}

      {!hasNativeMainButton && (
        <Button
          type="submit"
          disabled={sending}
          className="h-11 w-full rounded-xl font-medium"
          style={{
            backgroundColor:
              "var(--tg-theme-button-color, hsl(var(--primary)))",
            color:
              "var(--tg-theme-button-text-color, hsl(var(--primary-foreground)))",
          }}
        >
          <Send className="mr-1.5 h-4 w-4" />
          {sending
            ? t("tg_app.sending", { defaultValue: "发送中..." })
            : t("tg_app.send_btn", { defaultValue: "发送邮件" })}
        </Button>
      )}
    </form>
  );
}
