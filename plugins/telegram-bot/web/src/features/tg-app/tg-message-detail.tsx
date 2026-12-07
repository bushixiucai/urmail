import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  Archive,
  ArrowLeft,
  ChevronDown,
  ChevronUp,
  Download,
  FolderInput,
  Forward,
  Image as ImageIcon,
  Mail,
  MailOpen,
  PenSquare,
  Reply,
  ReplyAll,
  ShieldAlert,
  Sparkles,
  Star,
  Trash2,
} from "lucide-react";
import { Button } from "@/components/ui/button";
import {
  confirmTelegramAction,
  getTelegramWebApp,
  hapticImpact,
  hapticSelection,
  openTelegramDownload,
} from "./telegram-sdk";
import {
  createTgAttachmentLink,
  TgFolder,
  TgMailAction,
  TgMessageDetail,
} from "./tg-app-api";
import {
  buildSandboxedEmailSrcDoc,
  formatFileSize,
  formatMailDetailDate,
  localizeFolderName,
  parseSenderVisual,
  sortFoldersForMobile,
  TG_SAFE_BOTTOM,
  TG_SAFE_TOP,
} from "./tg-app-utils";

export interface TgMessageDetailViewProps {
  detail: TgMessageDetail | null;
  loading: boolean;
  dark: boolean;
  lightPaperInDark?: boolean;
  imagesLoaded: boolean;
  hideBackButton?: boolean;
  canArchive?: boolean;
  canSpam?: boolean;
  isDraft?: boolean;
  folders?: TgFolder[];
  onLoadRemoteImages: () => void;
  onTrustSender?: (email: string) => Promise<void>;
  onMoveToFolder?: (targetFolder: string) => Promise<void>;
  onContinueDraft?: () => void;
  summaryText: string | null;
  summaryLoading: boolean;
  actionBusy: boolean;
  onBack: () => void;
  onSummarize: () => void;
  onAction: (action: TgMailAction) => Promise<void>;
  onReply: (mode: "reply" | "reply_all" | "forward") => void;
  onError: (err: unknown) => void;
}

const IFRAME_MIN_HEIGHT = 420;
const IFRAME_MAX_HEIGHT = 12000;

export function TgMessageDetailView({
  detail,
  loading,
  dark,
  lightPaperInDark = true,
  imagesLoaded,
  hideBackButton = false,
  canArchive = true,
  canSpam = true,
  isDraft = false,
  folders = [],
  onLoadRemoteImages,
  onTrustSender,
  onMoveToFolder,
  onContinueDraft,
  summaryText,
  summaryLoading,
  actionBusy,
  onBack,
  onSummarize,
  onAction,
  onReply,
  onError,
}: TgMessageDetailViewProps) {
  const { t } = useTranslation();
  const [headerExpanded, setHeaderExpanded] = useState(false);
  const [movePickerOpen, setMovePickerOpen] = useState(false);
  const [trustBusy, setTrustBusy] = useState(false);
  const [downloadingPart, setDownloadingPart] = useState<string | null>(null);
  const [iframeHeight, setIframeHeight] = useState(IFRAME_MIN_HEIGHT);
  const iframeRef = useRef<HTMLIFrameElement | null>(null);

  useEffect(() => {
    setHeaderExpanded(false);
    setMovePickerOpen(false);
  }, [detail?.uid, detail?.mailbox_id]);

  const sender = useMemo(() => {
    const first = detail?.from?.[0];
    if (!first) return parseSenderVisual("");
    const raw = first.name ? `${first.name} <${first.email}>` : first.email;
    return parseSenderVisual(raw);
  }, [detail?.from]);

  const srcDoc = useMemo(() => {
    if (!detail?.html) return "";
    const wa = getTelegramWebApp();
    const useLightPaper = dark && lightPaperInDark;
    return buildSandboxedEmailSrcDoc(detail.html, {
      dark: useLightPaper ? false : dark,
      allowRemoteImages: imagesLoaded,
      bgColor: useLightPaper ? "#ffffff" : wa?.themeParams?.bg_color,
      textColor: useLightPaper ? "#18181b" : wa?.themeParams?.text_color,
      linkColor: useLightPaper ? "#2563eb" : wa?.themeParams?.link_color,
    });
  }, [detail?.html, dark, lightPaperInDark, imagesLoaded]);

  const moveTargets = useMemo(() => {
    if (!detail) return [];
    const cur = (detail.folder ?? "").toLowerCase().trim();
    return sortFoldersForMobile(folders).filter(
      (f) => f.name.toLowerCase().trim() !== cur,
    );
  }, [folders, detail]);

  const measureIframe = useCallback(() => {
    const iframe = iframeRef.current;
    if (!iframe) return;
    try {
      const doc = iframe.contentDocument;
      if (!doc || !doc.body) return;
      const body = doc.body;
      const root = doc.documentElement;
      const wrap = doc.querySelector(".urmail-email-wrap");
      const rawHeight = Math.max(
        body.scrollHeight ?? 0,
        root?.scrollHeight ?? 0,
        wrap?.scrollHeight ?? 0,
        body.offsetHeight ?? 0,
      );
      if (rawHeight > 0) {
        const next = Math.max(
          IFRAME_MIN_HEIGHT,
          Math.min(IFRAME_MAX_HEIGHT, Math.ceil(rawHeight) + 16),
        );
        setIframeHeight((prev) => (Math.abs(prev - next) > 1 ? next : prev));
      }
    } catch {
      // Cross-origin fallback: keep reasonable height.
    }
  }, []);

  useEffect(() => {
    if (!srcDoc) return;
    setIframeHeight(IFRAME_MIN_HEIGHT);
    const frame = iframeRef.current;
    if (!frame) return;

    let observer: ResizeObserver | null = null;
    let pollTimer: number | undefined;
    let maxPollTimer: number | undefined;
    const timers: number[] = [];

    const stopPoll = () => {
      if (pollTimer !== undefined) {
        window.clearInterval(pollTimer);
        pollTimer = undefined;
      }
      if (maxPollTimer !== undefined) {
        window.clearTimeout(maxPollTimer);
        maxPollTimer = undefined;
      }
    };

    const attach = () => {
      const doc = frame.contentDocument;
      if (!doc || !doc.body) return;
      if (typeof ResizeObserver !== "undefined") {
        observer?.disconnect();
        observer = new ResizeObserver(() => measureIframe());
        observer.observe(doc.body);
        const wrap = doc.querySelector(".urmail-email-wrap");
        if (wrap) observer.observe(wrap);
      }
      doc.querySelectorAll("img").forEach((img) => {
        if (!img.complete) {
          img.addEventListener("load", measureIframe, { once: true });
          img.addEventListener("error", measureIframe, { once: true });
        }
      });
      measureIframe();
    };

    const tryMeasureInteractive = () => {
      const doc = frame.contentDocument;
      if (
        !doc ||
        doc.readyState === "loading" ||
        !doc.body ||
        !(doc.body.childNodes?.length > 0)
      ) {
        return false;
      }
      attach();
      return true;
    };

    const onLoad = () => {
      stopPoll();
      attach();
      if (typeof window.requestAnimationFrame === "function") {
        window.requestAnimationFrame(() => measureIframe());
      }
      timers.push(window.setTimeout(measureIframe, 150));
    };

    if (!tryMeasureInteractive()) {
      pollTimer = window.setInterval(() => {
        if (tryMeasureInteractive()) {
          stopPoll();
        }
      }, 50);
      maxPollTimer = window.setTimeout(stopPoll, 15000);
    }
    frame.addEventListener("load", onLoad);

    return () => {
      stopPoll();
      frame.removeEventListener("load", onLoad);
      observer?.disconnect();
      for (const id of timers) {
        window.clearTimeout(id);
      }
    };
  }, [srcDoc, measureIframe]);

  const handleDownload = async (partId: string, filename: string) => {
    if (!detail || !partId) return;
    setDownloadingPart(partId);
    try {
      hapticImpact("light");
      const link = await createTgAttachmentLink(
        detail.mailbox_id,
        detail.uid,
        detail.folder,
        partId,
      );
      openTelegramDownload(link.url, filename);
    } catch (err: unknown) {
      onError(err);
    } finally {
      setDownloadingPart(null);
    }
  };

  const handleDelete = async () => {
    const ok = await confirmTelegramAction(
      t("tg_app.confirm_delete_msg", {
        defaultValue: "确定要删除这封邮件吗？",
      }),
    );
    if (!ok) return;
    await onAction("delete");
  };

  const formattedDate = useMemo(
    () => formatMailDetailDate(detail?.date),
    [detail?.date],
  );

  const canReplyAll = (detail?.to?.length ?? 0) + (detail?.cc?.length ?? 0) > 1;

  return (
    <div className="flex flex-1 flex-col bg-[var(--tg-theme-bg-color,hsl(var(--background)))]">
      {/* Top bar */}
      <div
        style={{ top: TG_SAFE_TOP }}
        className="sticky z-10 flex min-h-12 items-center justify-between border-b border-border/60 bg-[var(--tg-theme-header-bg-color,hsl(var(--background)))] px-3 py-2"
      >
        {!hideBackButton ? (
          <Button
            type="button"
            variant="ghost"
            size="sm"
            className="h-8 rounded-lg px-2 text-xs"
            onClick={onBack}
          >
            <ArrowLeft className="mr-1 h-4 w-4" />
            {t("tg_app.back", { defaultValue: "返回" })}
          </Button>
        ) : (
          <span className="truncate text-xs font-medium text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
            {detail?.folder ? localizeFolderName(detail.folder, t) : ""}
          </span>
        )}

        {detail && (
          <div className="flex items-center gap-1">
            <Button
              type="button"
              size="sm"
              variant="ghost"
              disabled={actionBusy}
              className="h-8 w-8 rounded-lg p-0"
              aria-label={
                detail.flagged
                  ? t("tg_app.unstar", { defaultValue: "取消星标" })
                  : t("tg_app.star", { defaultValue: "星标" })
              }
              onClick={() => {
                hapticSelection();
                void onAction(detail.flagged ? "unstar" : "star");
              }}
            >
              <Star
                className={`h-4 w-4 ${
                  detail.flagged ? "fill-amber-400 text-amber-400" : ""
                }`}
              />
            </Button>
            {canArchive && (
              <Button
                type="button"
                size="sm"
                variant="ghost"
                disabled={actionBusy}
                className="h-8 w-8 rounded-lg p-0"
                aria-label={t("tg_app.archive", { defaultValue: "归档" })}
                onClick={() => {
                  hapticImpact("medium");
                  void onAction("archive");
                }}
              >
                <Archive className="h-4 w-4" />
              </Button>
            )}
            <Button
              type="button"
              size="sm"
              variant="ghost"
              disabled={actionBusy}
              className="h-8 w-8 rounded-lg p-0 text-destructive"
              aria-label={t("tg_app.delete", { defaultValue: "删除" })}
              onClick={() => void handleDelete()}
            >
              <Trash2 className="h-4 w-4" />
            </Button>
          </div>
        )}
      </div>

      {loading || !detail ? (
        <div className="space-y-3 p-4">
          <div className="h-6 w-3/4 animate-pulse rounded bg-muted" />
          <div className="h-10 w-full animate-pulse rounded-xl bg-muted/70" />
          <div className="h-44 w-full animate-pulse rounded-xl bg-muted/50" />
        </div>
      ) : (
        <div
          className="flex-1 space-y-3"
          style={{
            paddingBottom: `calc(5rem + ${TG_SAFE_BOTTOM})`,
          }}
        >
          {/* Subject + Sender card */}
          <div className="space-y-3 px-4 pt-3">
            <h2 className="text-base font-semibold leading-snug">
              {detail.subject ||
                t("tg_app.no_subject", { defaultValue: "(无主题)" })}
            </h2>

            <div className="flex items-start gap-2.5">
              <div
                className="flex h-9 w-9 shrink-0 items-center justify-center rounded-full text-sm font-semibold text-white"
                style={{ backgroundColor: sender.avatarBg }}
              >
                {sender.initial}
              </div>
              <div className="min-w-0 flex-1">
                <div className="flex items-center justify-between gap-2">
                  <span className="truncate text-sm font-medium">
                    {sender.name}
                  </span>
                  <button
                    type="button"
                    onClick={() => setHeaderExpanded((v) => !v)}
                    className="inline-flex shrink-0 items-center gap-0.5 text-[11px] text-[var(--tg-theme-link-color,hsl(var(--primary)))]"
                  >
                    {t("tg_app.details", { defaultValue: "详情" })}
                    {headerExpanded ? (
                      <ChevronUp className="h-3.5 w-3.5" />
                    ) : (
                      <ChevronDown className="h-3.5 w-3.5" />
                    )}
                  </button>
                </div>
                <div className="truncate text-xs text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
                  {sender.email}
                </div>
              </div>
            </div>

            {headerExpanded && (
              <div className="space-y-1 rounded-xl bg-[var(--tg-theme-secondary-bg-color,hsl(var(--muted)/0.5))] p-3 text-xs text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
                <div>
                  <span className="font-medium text-foreground/80">
                    {t("tg_app.from", { defaultValue: "发件人" })}:{" "}
                  </span>
                  {(detail.from ?? [])
                    .map((a) => (a.name ? `${a.name} <${a.email}>` : a.email))
                    .join(", ")}
                </div>
                {detail.to && detail.to.length > 0 && (
                  <div>
                    <span className="font-medium text-foreground/80">
                      {t("tg_app.to", { defaultValue: "收件人" })}:{" "}
                    </span>
                    {detail.to
                      .map((a) => (a.name ? `${a.name} <${a.email}>` : a.email))
                      .join(", ")}
                  </div>
                )}
                {detail.cc && detail.cc.length > 0 && (
                  <div>
                    <span className="font-medium text-foreground/80">
                      {t("tg_app.cc", { defaultValue: "抄送" })}:{" "}
                    </span>
                    {detail.cc
                      .map((a) => (a.name ? `${a.name} <${a.email}>` : a.email))
                      .join(", ")}
                  </div>
                )}
                {detail.reply_to && detail.reply_to.length > 0 && (
                  <div>
                    <span className="font-medium text-foreground/80">
                      {t("tg_app.reply_to", { defaultValue: "回复地址" })}:{" "}
                    </span>
                    {detail.reply_to
                      .map((a) => (a.name ? `${a.name} <${a.email}>` : a.email))
                      .join(", ")}
                  </div>
                )}
                {formattedDate && (
                  <div>
                    <span className="font-medium text-foreground/80">
                      {t("tg_app.date", { defaultValue: "时间" })}:{" "}
                    </span>
                    {formattedDate}
                  </div>
                )}
              </div>
            )}

            {/* Secondary action pills */}
            <div className="flex flex-wrap gap-1.5">
              <Button
                type="button"
                size="sm"
                variant="outline"
                disabled={summaryLoading}
                className="h-8 rounded-full px-3 text-xs"
                onClick={onSummarize}
              >
                <Sparkles className="mr-1 h-3.5 w-3.5" />
                {summaryLoading
                  ? t("tg_app.summarizing", { defaultValue: "生成中..." })
                  : t("tg_app.ai_summary", { defaultValue: "AI 摘要" })}
              </Button>
              <Button
                type="button"
                size="sm"
                variant="outline"
                disabled={actionBusy}
                className="h-8 rounded-full px-3 text-xs"
                onClick={() => void onAction(detail.unread ? "read" : "unread")}
              >
                {detail.unread ? (
                  <>
                    <MailOpen className="mr-1 h-3.5 w-3.5" />
                    {t("tg_app.mark_read", { defaultValue: "标为已读" })}
                  </>
                ) : (
                  <>
                    <Mail className="mr-1 h-3.5 w-3.5" />
                    {t("tg_app.mark_unread", { defaultValue: "标为未读" })}
                  </>
                )}
              </Button>
              {canSpam && (
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  disabled={actionBusy}
                  className="h-8 rounded-full px-3 text-xs"
                  onClick={() => void onAction("spam")}
                >
                  <ShieldAlert className="mr-1 h-3.5 w-3.5" />
                  {t("tg_app.spam", { defaultValue: "垃圾" })}
                </Button>
              )}
              {onMoveToFolder && moveTargets.length > 0 && (
                <Button
                  type="button"
                  size="sm"
                  variant={movePickerOpen ? "default" : "outline"}
                  disabled={actionBusy}
                  className="h-8 rounded-full px-3 text-xs"
                  onClick={() => {
                    hapticSelection();
                    setMovePickerOpen((v) => !v);
                  }}
                >
                  <FolderInput className="mr-1 h-3.5 w-3.5" />
                  {t("tg_app.move_to", { defaultValue: "移动" })}
                </Button>
              )}
            </div>

            {movePickerOpen && onMoveToFolder && moveTargets.length > 0 && (
              <div className="flex flex-wrap gap-1.5 rounded-xl bg-[var(--tg-theme-secondary-bg-color,hsl(var(--muted)/0.6))] p-2.5">
                {moveTargets.map((f) => (
                  <button
                    key={f.name}
                    type="button"
                    disabled={actionBusy}
                    onClick={() => {
                      setMovePickerOpen(false);
                      void onMoveToFolder(f.name);
                    }}
                    className="rounded-full border border-border/60 bg-[var(--tg-theme-bg-color,hsl(var(--background)))] px-2.5 py-1 text-xs font-medium hover:bg-muted"
                  >
                    {localizeFolderName(f, t)}
                  </button>
                ))}
              </div>
            )}

            {summaryText && (
              <div className="rounded-2xl border border-primary/25 bg-primary/5 p-3.5 text-xs leading-relaxed">
                <div className="mb-1 flex items-center gap-1.5 font-semibold text-primary">
                  <Sparkles className="h-3.5 w-3.5" />
                  {t("tg_app.ai_summary", { defaultValue: "AI 摘要" })}
                </div>
                <div className="whitespace-pre-wrap">{summaryText}</div>
              </div>
            )}

            {detail.has_remote_images && !imagesLoaded && (
              <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-amber-500/30 bg-amber-500/10 px-3 py-2 text-xs">
                <span className="flex items-center gap-1.5 text-amber-700 dark:text-amber-300">
                  <ImageIcon className="h-3.5 w-3.5 shrink-0" />
                  {t("tg_app.remote_images_blocked", {
                    defaultValue: "已为隐私保护拦截远程图片",
                  })}
                </span>
                <div className="flex items-center gap-1.5">
                  {onTrustSender && sender.email && (
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      disabled={trustBusy}
                      className="h-7 shrink-0 rounded-lg px-2 text-xs"
                      onClick={() => {
                        setTrustBusy(true);
                        void onTrustSender(sender.email).finally(() =>
                          setTrustBusy(false),
                        );
                      }}
                    >
                      {t("tg_app.trust_sender", { defaultValue: "信任发件人" })}
                    </Button>
                  )}
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    className="h-7 shrink-0 rounded-lg px-2.5 text-xs"
                    onClick={onLoadRemoteImages}
                  >
                    {t("tg_app.load_images", { defaultValue: "加载图片" })}
                  </Button>
                </div>
              </div>
            )}
          </div>

          {/* Email body */}
          {detail.html ? (
            <div className="border-y border-border/50">
              <iframe
                ref={iframeRef}
                title={detail.subject || "email"}
                sandbox="allow-same-origin allow-popups allow-popups-to-escape-sandbox"
                srcDoc={srcDoc}
                style={{
                  height: `${iframeHeight}px`,
                  minHeight: `${IFRAME_MIN_HEIGHT}px`,
                }}
                className="block w-full border-0 bg-transparent"
              />
            </div>
          ) : (
            <div className="whitespace-pre-wrap break-words border-y border-border/50 px-4 py-3 text-sm leading-relaxed">
              {detail.text || ""}
            </div>
          )}

          {/* Attachments */}
          {detail.attachments && detail.attachments.length > 0 && (
            <div className="space-y-2 px-4">
              <div className="text-xs font-medium text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
                {t("tg_app.attachments", {
                  count: detail.attachments.length,
                  defaultValue: `附件 (${detail.attachments.length})`,
                })}
              </div>
              <div className="flex flex-wrap gap-2">
                {detail.attachments.map((att, idx) => {
                  const key = att.part_id || String(idx);
                  const busy = downloadingPart === att.part_id;
                  return (
                    <Button
                      key={key}
                      type="button"
                      size="sm"
                      variant="outline"
                      disabled={!att.part_id || busy}
                      className="h-9 max-w-full rounded-xl text-xs"
                      onClick={() =>
                        att.part_id &&
                        void handleDownload(att.part_id, att.filename)
                      }
                    >
                      <Download className="mr-1.5 h-3.5 w-3.5 shrink-0" />
                      <span className="truncate">{att.filename}</span>
                      <span className="ml-1.5 shrink-0 text-[10px] opacity-65">
                        {formatFileSize(att.size_bytes)}
                      </span>
                    </Button>
                  );
                })}
              </div>
            </div>
          )}
        </div>
      )}

      {/* Sticky reply/forward footer */}
      {detail && !loading && (
        <div
          style={{
            paddingBottom: `calc(0.5rem + ${TG_SAFE_BOTTOM})`,
          }}
          className="fixed bottom-0 left-0 right-0 z-20 mx-auto flex max-w-xl gap-2 border-t border-border/60 bg-[var(--tg-theme-header-bg-color,hsl(var(--background)))] px-3 pt-2"
        >
          {isDraft && onContinueDraft ? (
            <Button
              type="button"
              size="sm"
              className="h-9 flex-1 rounded-xl text-xs font-medium"
              style={{
                backgroundColor:
                  "var(--tg-theme-button-color, hsl(var(--primary)))",
                color:
                  "var(--tg-theme-button-text-color, hsl(var(--primary-foreground)))",
              }}
              onClick={() => {
                hapticSelection();
                onContinueDraft();
              }}
            >
              <PenSquare className="mr-1.5 h-3.5 w-3.5" />
              {t("tg_app.continue_draft", { defaultValue: "继续编辑草稿" })}
            </Button>
          ) : (
            <>
              <Button
                type="button"
                size="sm"
                className="h-9 flex-1 rounded-xl text-xs font-medium"
                style={{
                  backgroundColor:
                    "var(--tg-theme-button-color, hsl(var(--primary)))",
                  color:
                    "var(--tg-theme-button-text-color, hsl(var(--primary-foreground)))",
                }}
                onClick={() => {
                  hapticSelection();
                  onReply("reply");
                }}
              >
                <Reply className="mr-1.5 h-3.5 w-3.5" />
                {t("tg_app.reply", { defaultValue: "回复" })}
              </Button>
              {canReplyAll && (
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  className="h-9 flex-1 rounded-xl text-xs"
                  onClick={() => {
                    hapticSelection();
                    onReply("reply_all");
                  }}
                >
                  <ReplyAll className="mr-1.5 h-3.5 w-3.5" />
                  {t("tg_app.reply_all", { defaultValue: "回复全部" })}
                </Button>
              )}
              <Button
                type="button"
                size="sm"
                variant="outline"
                className="h-9 flex-1 rounded-xl text-xs"
                onClick={() => {
                  hapticSelection();
                  onReply("forward");
                }}
              >
                <Forward className="mr-1.5 h-3.5 w-3.5" />
                {t("tg_app.forward", { defaultValue: "转发" })}
              </Button>
            </>
          )}
        </div>
      )}
    </div>
  );
}
