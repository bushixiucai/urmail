import {
  useState,
  useEffect,
  useRef,
  useCallback,
  useContext,
  useEffectEvent,
} from "react";
import { QueryClientContext } from "@tanstack/react-query";
import { UNSAFE_NavigationContext } from "react-router-dom";
import type { ReadMarkDelay } from "../use-webmail-preferences";
import { useTranslation } from "react-i18next";
import i18n from "i18next";
import { usableMessageDate } from "@/features/webmail/message-date";
import { formatFullDate } from "../lib/format-list-date";
import {
  Reply,
  ReplyAll,
  Forward,
  Trash2,
  Star,
  ShieldAlert,
  ShieldCheck,
  Loader2,
  ArrowLeft,
  Calendar,
  CheckSquare,
  UserPlus,
  Check,
  Mail,
  Sun,
  Moon,
  Tag,
  AlarmClock,
  BellOff,
  Filter,
  X,
  Archive,
  FolderInput,
  OctagonAlert,
  Printer,
  MailOpen,
  Paperclip,
  Download,
  Image as ImageIcon,
  PanelRight,
} from "lucide-react";
import {
  decodeHtmlEntities,
  getAccountAccent,
} from "../lib/mail-source-display";
import type {
  MailSourceAccount,
  MailSourceMessageDetail,
} from "../extensions/types";
import { useDismissable } from "../hooks/use-dismissable";
import { useDelayedFlag } from "../hooks/use-delayed-flag";
import { avatarInitial } from "../lib/avatar-initial";
import { ReadingSkeleton, SkeletonBlock } from "./webmail-skeleton";
import {
  isHighPhishingRisk,
  MailboxSecurityDetails,
} from "@/features/webmail/mailbox-security-details";
import { WebmailAttachmentCard } from "./webmail-attachment-card";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { WebmailAICueStrip } from "./ai/webmail-ai-cue-strip";
import { WebmailStructuredSummary } from "./ai/webmail-structured-summary";
import { MailboxInvitationPanel } from "@/features/webmail/mailbox-invitation-panel";
import { MailboxMessageTools } from "@/features/webmail/mailbox-message-tools";
import {
  applyMailPaperSurface,
  sanitizeHtmlMail,
} from "@/features/webmail/sanitize-html-mail";
import {
  getCachedSanitizedHtml,
  sanitizeHtmlMailAsync,
  sanitizeWorkerAvailable,
} from "@/features/webmail/sanitize-html-mail-async";

const EMPTY_INLINE_IMAGES: Record<string, string> = {};
import {
  fetchAttachmentBlob,
  fetchMailboxAITarget,
  grantMailboxAIConsent,
  mailboxRequest,
  runMailboxAI,
  unsubscribeMessage,
  type MailboxAIAssistResponse,
  type MailboxAIIndicator,
  type MailboxLabel,
  type MailboxFolder,
  type MessageDetail,
  type MessageSummary,
} from "@/features/webmail/mailbox-api";
import { useMailboxAICapabilities } from "../hooks/use-mailbox-ai-capabilities";
import {
  peopleContacts,
  savePeopleContact,
  type PeopleContact,
} from "@/features/webmail/mailbox-people-api";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { WebmailThreadStack } from "./webmail-thread-stack";
import {
  WebmailThreadSummaryBar,
  type ThreadSummaryState,
} from "./webmail-thread-summary-bar";
import { WebmailThreadNewerBar } from "./webmail-thread-newer-bar";
import { THREAD_LOAD_STEP } from "../lib/thread-members-api";
import { Badge } from "@/components/ui/badge";
import { useWorkspaceTheme } from "@/features/workspace/workspace-shell";
import { PluginSlotHost } from "../extensions/plugin-slot-host";

interface RenderMetaBadge {
  plugin_id?: string;
  label: string;
  tone?: string;
  tooltip?: string;
}

interface RenderMetaBanner {
  plugin_id?: string;
  title?: string;
  message: string;
  tone?: string;
  action?: string;
}

interface RenderMetaResponse {
  badges?: RenderMetaBadge[];
  banners?: RenderMetaBanner[];
}

function mapRenderMetaToneToBadgeVariant(
  tone?: string,
): "default" | "secondary" | "destructive" | "outline" | "success" | "warning" {
  switch ((tone ?? "").toLowerCase()) {
    case "danger":
    case "error":
    case "destructive":
      return "destructive";
    case "warning":
    case "warn":
      return "warning";
    case "success":
    case "ok":
      return "success";
    default:
      return "secondary";
  }
}

function getRenderMetaBannerClasses(tone?: string): string {
  switch ((tone ?? "").toLowerCase()) {
    case "danger":
    case "error":
    case "destructive":
      return "bg-[var(--vellum-danger-fill)] border-[var(--vellum-danger-border)] text-[var(--vellum-danger-text)]";
    case "warning":
    case "warn":
      return "bg-[var(--vellum-warning-fill)] border-[var(--vellum-warning-border)] text-[var(--vellum-warning-text)]";
    case "success":
    case "ok":
      return "bg-[var(--vellum-success-fill)] border-[var(--vellum-success-border)] text-[var(--vellum-success-text)]";
    default:
      return "bg-[var(--vellum-surface)] border-[var(--vellum-border)] text-[var(--vellum-ink)]";
  }
}

interface WebmailReadingPaneProps {
  message: MessageDetail | null;
  folderEnc: string;
  readMarkDelay?: ReadMarkDelay;
  onVisibleRead?: (message: MessageDetail) => void;
  isLoading?: boolean;
  isError?: boolean;
  loadError?: Error | null;
  onRetry?: () => void;
  isGlobalRemoteImagesAllowed?: boolean;
  isManualRemoteImagesAllowed?: boolean;
  /** Loaded members of the selected thread (oldest→newest optional). */
  threadMembers?: MessageSummary[];
  /** Contract total for the stack count label (cross-box, all pages). */
  threadTotal?: number;
  /** Origin-folder unread count for the subject-bar badge (§11-1). */
  threadUnreadCount?: number;
  /** Composite identity (folder_enc:uid) of the expanded member (§11-5
   * same-uid cross-box safety); null falls back to uid matching. */
  threadExpandedKey?: string | null;
  /** §11-5 expansion relay: focus this card's header (composite key). */
  threadFocusKey?: string | null;
  /** Bumps on every relay so a repeated same-key target still re-focuses. */
  threadFocusNonce?: number;
  /** Sent folder name for the §11-4 cross-box badge. */
  threadSentFolderName?: string;
  threadFolderLabel?: (folder: string) => string;
  threadServerOrdered?: boolean;
  threadBounded?: boolean;
  /** total - loaded - newer; drives the giant-thread summary bar. */
  threadEarlierCount?: number;
  /** Unloaded newer members (deep anchor); renders the bottom entry. */
  threadNewerCount?: number;
  /** Undefined hides the summary bar entirely (no members API data). */
  threadSummaryState?: ThreadSummaryState;
  onLoadThreadEarlier?: () => void;
  onLoadThreadNewer?: () => void;
  onRetryThreadSummary?: () => void;
  onBack?: () => void;
  onReply?: (msg: MessageDetail) => void;
  onReplyAll?: (msg: MessageDetail) => void;
  onForward?: (msg: MessageDetail) => void;
  onDelete?: (uid: number, folderEnc?: string) => void;
  onToggleStar?: (uid: number, folderEnc?: string) => void;
  onLoadRemoteImages?: (uid: number) => void;
  onAlwaysTrustSender?: (senderEmail: string) => void;
  /** Switch the expanded stack card (loads that UID's detail). */
  onExpandThreadUid?: (uid: number, folderEnc?: string) => void;
  onMarkThreadRead?: () => void;
  onArchiveThread?: () => void;
  onDeleteThread?: () => void;
  onOpenAISettings?: () => void;
  mailPaperLight?: boolean;
  onToggleMailPaperLight?: () => void;
  labels?: MailboxLabel[];
  onToggleLabel?: (
    uid: number,
    keyword: string,
    active: boolean,
    folderEnc?: string,
  ) => void;
  onSnooze?: (uid: number, untilIso: string, folderEnc?: string) => void;
  onArchive?: (uid: number, folderEnc?: string) => void;
  onMoveToFolder?: (
    uid: number,
    targetFolderEnc: string,
    folderEnc?: string,
  ) => void;
  folders?: MailboxFolder[];
  onMarkUnread?: (uid: number, folderEnc?: string) => void;
  onReportSpam?: (uid: number, folderEnc?: string) => void;
  onCreateRuleFromMessage?: (msg: MessageDetail) => void;
  onOpenContacts?: (email?: string) => void;
  inlineReplySlot?: React.ReactNode;
  messageToolbarSlot?: React.ReactNode;
  messageBannerSlot?: React.ReactNode;
  sourceMessage?: MailSourceMessageDetail | null;
  sourceAccount?: MailSourceAccount | null;
  isSourceMessageLoading?: boolean;
  sourceMessageError?: Error | null;
  onRetrySourceMessage?: () => void;
  getSourceAttachmentUrl?: (
    accountId: string,
    msgId: string,
    partId: string,
  ) => string;
  onSourceToggleRead?: (msg: MailSourceMessageDetail) => void;
  onSourceToggleStar?: (msg: MailSourceMessageDetail) => void;
  onSourceDelete?: (msg: MailSourceMessageDetail) => void;
  onSourceReply?: (msg: MailSourceMessageDetail) => void;
  onSourceReplyAll?: (msg: MailSourceMessageDetail) => void;
  onSourceForward?: (msg: MailSourceMessageDetail) => void;
}

const FRAME_MIN_HEIGHT = 420;
// Generous ceiling against runaway measurement on pathological bodies;
// taller mail simply scrolls the pane instead of being clipped.
const FRAME_MAX_HEIGHT = 10000;

/**
 * Height of the frame's srcdoc content, measured from the parent side.
 * Requires sandbox="allow-same-origin" (no allow-scripts — the CSP meta
 * injected by the sanitizer keeps the body inert, so script execution is
 * impossible even though the document is same-origin).
 */
function measureFrameHeight(frame: HTMLIFrameElement): number {
  try {
    const doc = frame.contentDocument;
    if (!doc || !doc.body) return 0;
    const body = doc.body;
    const docEl = doc.documentElement;
    return Math.max(
      body ? body.scrollHeight : 0,
      docEl ? docEl.scrollHeight : 0,
      body ? body.offsetHeight : 0,
    );
  } catch {
    // Cross-origin or not yet loaded — keep the current height.
    return 0;
  }
}

function SanitizedHtmlFrame({
  title,
  html,
  paperLight = true,
  onReady,
}: {
  title: string;
  html: string | null;
  paperLight?: boolean;
  onReady?: () => void;
}) {
  const frameRef = useRef<HTMLIFrameElement | null>(null);
  const [frameHeight, setFrameHeight] = useState(FRAME_MIN_HEIGHT);
  const resizeDebounce = useRef<number | null>(null);

  const remeasure = useCallback(() => {
    const frame = frameRef.current;
    if (!frame) return;
    const height = measureFrameHeight(frame);
    if (height > 0) {
      setFrameHeight((prev) => {
        const next = Math.min(
          FRAME_MAX_HEIGHT,
          Math.max(FRAME_MIN_HEIGHT, Math.ceil(height)),
        );
        return Math.abs(prev - next) > 1 ? next : prev;
      });
    }
  }, []);

  // Re-measure once the srcdoc has parsed and again after its images
  // load — an <img> without intrinsic size collapses to ~0px, so the
  // first pass can undershoot.
  const onReadyRef = useRef(onReady);
  onReadyRef.current = onReady;
  const handleLoad = useCallback(() => {
    onReady?.();
    remeasure();
    const doc = frameRef.current?.contentDocument;
    if (!doc) return;
    const pendingImages = Array.from(doc.images).filter((img) => !img.complete);
    for (const img of pendingImages) {
      img.addEventListener("load", remeasure, { once: true });
      img.addEventListener("error", remeasure, { once: true });
    }
  }, [remeasure, onReady]);

  // Body content that resizes without a load event (fonts, reflow after
  // webfont swap) — watch it from the parent while the document persists.
  useEffect(() => {
    const frame = frameRef.current;
    if (!frame) return;
    let observer: ResizeObserver | null = null;
    const attach = () => {
      const body = frame.contentDocument?.body;
      if (body && typeof ResizeObserver !== "undefined") {
        observer?.disconnect();
        observer = new ResizeObserver(() => {
          if (resizeDebounce.current != null) {
            window.clearTimeout(resizeDebounce.current);
          }
          resizeDebounce.current = window.setTimeout(() => {
            if (typeof window.requestAnimationFrame === "function") {
              window.requestAnimationFrame(remeasure);
            } else {
              remeasure();
            }
          }, 80);
        });
        observer.observe(body);
      }
    };
    const signalInteractiveReady = () => {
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
      onReadyRef.current?.();
      return true;
    };
    let pollTimer: number | undefined;
    const stopPoll = () => {
      if (pollTimer !== undefined) {
        window.clearInterval(pollTimer);
        pollTimer = undefined;
      }
    };
    const handleFrameLoad = () => {
      stopPoll();
      attach();
    };
    if (!signalInteractiveReady()) {
      pollTimer = window.setInterval(() => {
        if (signalInteractiveReady()) {
          stopPoll();
        }
      }, 40);
      frame.addEventListener("load", handleFrameLoad, { once: true });
    }
    return () => {
      stopPoll();
      frame.removeEventListener("load", handleFrameLoad);
      observer?.disconnect();
      if (resizeDebounce.current != null) {
        window.clearTimeout(resizeDebounce.current);
        resizeDebounce.current = null;
      }
    };
  }, [html, remeasure]);

  // A new message must not inherit the previous mail's height.
  useEffect(() => {
    setFrameHeight(FRAME_MIN_HEIGHT);
  }, [html]);

  // F4: the debounced height write can still land in the same frame that
  // the observer fired in, which raises Chrome's benign "ResizeObserver
  // loop" notification on every message open. Suppress exactly that
  // notification (both historical wordings) while the pane is mounted.
  useEffect(() => {
    if (typeof window === "undefined") return;
    const isLoopNotice = (message: string) =>
      message ===
        "ResizeObserver loop completed with undelivered notifications." ||
      message === "ResizeObserver loop limit exceeded";
    const handleError = (event: ErrorEvent) => {
      if (isLoopNotice(event.message)) event.preventDefault();
    };
    window.addEventListener("error", handleError);
    return () => window.removeEventListener("error", handleError);
  }, []);

  if (html == null) {
    return (
      <div
        data-testid="mail-html-skeleton"
        aria-busy="true"
        className="vellum-skeleton-fade space-y-3"
      >
        <SkeletonBlock className="h-3 w-2/3" />
        <SkeletonBlock className="h-3 w-1/2" />
        <SkeletonBlock className="h-24 w-full" />
      </div>
    );
  }
  return (
    /* §11-6 mail-body-bucket: every HTML body renders on a defined white
       surface so mail-native dark backgrounds stay inside the bucket and
       never bleed onto the card (vellum) — plain-text path has no bucket. */
    <div
      data-testid="mail-body-bucket"
      data-mail-body-bucket="true"
      className={`rounded-lg p-3 sm:p-4 max-w-full ${
        paperLight ? "bg-white" : "bg-[var(--vellum-surface)]"
      }`}
    >
      <iframe
        ref={frameRef}
        data-testid="mail-html-frame"
        title={title}
        // allow-same-origin (alone, never with allow-scripts) so the parent
        // can measure the srcdoc body; the sanitizer-injected CSP meta keeps
        // the document inert, preserving the XSS defense line.
        // O1 privacy posture (interview 2026-11-26, SSR-RENDER-PLAN-V2 §3):
        // dual sanitization (server render-time + client worker pass) plus
        // this same-origin sandboxed iframe is the CONFIRMED terminal
        // design — keep both layers and this sandbox mode unless a new
        // decision supersedes them.
        sandbox="allow-same-origin"
        referrerPolicy="no-referrer"
        className="w-full rounded border-0 bg-transparent"
        style={{
          height: frameHeight,
          minHeight: FRAME_MIN_HEIGHT,
        }}
        onLoad={handleLoad}
        srcDoc={applyMailPaperSurface(html, paperLight)}
      />
    </div>
  );
}

export function WebmailReadingPane({
  message,
  folderEnc,
  readMarkDelay = "manual",
  onVisibleRead,
  isLoading = false,
  isError = false,
  loadError = null,
  onRetry,
  isGlobalRemoteImagesAllowed = false,
  isManualRemoteImagesAllowed = false,
  threadMembers,
  threadTotal,
  threadUnreadCount,
  threadExpandedKey,
  threadFocusKey,
  threadFocusNonce,
  threadSentFolderName,
  threadFolderLabel,
  threadServerOrdered,
  threadBounded,
  threadEarlierCount,
  threadNewerCount,
  threadSummaryState,
  onLoadThreadEarlier,
  onLoadThreadNewer,
  onRetryThreadSummary,
  onBack,
  onReply,
  onReplyAll,
  onForward,
  onDelete,
  onToggleStar,
  onLoadRemoteImages,
  onAlwaysTrustSender,
  onExpandThreadUid,
  onMarkThreadRead,
  onArchiveThread,
  onDeleteThread,
  onOpenAISettings,
  mailPaperLight = true,
  onToggleMailPaperLight,
  labels = [],
  onToggleLabel,
  onSnooze,
  onArchive,
  onMoveToFolder,
  folders = [],
  onMarkUnread,
  onReportSpam,
  onCreateRuleFromMessage,
  onOpenContacts,
  inlineReplySlot,
  messageToolbarSlot,
  messageBannerSlot,
  sourceMessage = null,
  sourceAccount = null,
  isSourceMessageLoading = false,
  sourceMessageError = null,
  onRetrySourceMessage,
  getSourceAttachmentUrl,
  onSourceToggleRead,
  onSourceToggleStar,
  onSourceDelete,
  onSourceReply,
  onSourceReplyAll,
  onSourceForward,
}: WebmailReadingPaneProps) {
  const { t } = useTranslation();
  const workspaceTheme = useWorkspaceTheme();
  const aiCaps = useMailboxAICapabilities();
  const contactApiError = useApiErrorMessage("contacts.err_create");
  const queryClient = useContext(QueryClientContext) ?? null;
  const navContext = useContext(UNSAFE_NavigationContext);
  const [bodyReady, setBodyReady] = useState(false);
  const [pluginSidebarOpen, setPluginSidebarOpen] = useState(true);
  const [renderMeta, setRenderMeta] = useState<RenderMetaResponse | null>(null);
  const hasReadingSidebar = Boolean(
    workspaceTheme?.uiSlots?.some(
      (s) => s.slot === "workspace.mail.reading.sidebar@1",
    ),
  );
  const hasRenderMetaPlugin = Boolean(
    (workspaceTheme?.capabilities?.["mail.message.render_meta@1"]?.length ??
      0) > 0 ||
      workspaceTheme?.uiSlots?.some(
        (s) => s.slot === "mail.message.render_meta@1",
      ),
  );
  const [allowRemoteForSourceId, setAllowRemoteForSourceId] = useState<
    string | null
  >(null);
  const onFrameReady = useCallback(() => setBodyReady(true), []);
  const onTextMounted = useCallback(
    (node: HTMLPreElement | null) => setBodyReady(Boolean(node)),
    [],
  );
  const readHandled = useRef(false);
  const seen = message?.flags?.includes("\\Seen");

  useEffect(() => {
    if (!hasRenderMetaPlugin || !message || message.uid <= 0) {
      setRenderMeta(null);
      return;
    }
    const controller = new AbortController();
    const qs = new URLSearchParams();
    if (folderEnc) qs.set("folder", folderEnc);
    qs.set("uid", String(message.uid));
    if (message.message_id) qs.set("message_id", message.message_id);
    const fromAddr = message.from?.[0]?.email;
    if (fromAddr) qs.set("from", fromAddr);
    if (message.subject) qs.set("subject", message.subject);

    void mailboxRequest<RenderMetaResponse>(
      `/api/v1/mailbox/plugins/render-meta?${qs.toString()}`,
      { signal: controller.signal },
    )
      .then((res) => {
        if (!controller.signal.aborted) {
          setRenderMeta(res ?? null);
        }
      })
      .catch(() => {
        if (!controller.signal.aborted) {
          setRenderMeta(null);
        }
      });

    return () => controller.abort();
  }, [
    hasRenderMetaPlugin,
    folderEnc,
    message?.uid,
    message?.message_id,
    message?.from,
    message?.subject,
  ]);
  const markVisible = useEffectEvent(() => {
    if (message && !readHandled.current && !document.hidden) {
      readHandled.current = true;
      onVisibleRead?.(message);
    }
  });
  useEffect(() => {
    if (seen) readHandled.current = true;
    if (
      !bodyReady ||
      readHandled.current ||
      readMarkDelay === "manual" ||
      isError
    )
      return;
    let timer: number | undefined;
    const schedule = () => {
      window.clearTimeout(timer);
      if (!document.hidden && !readHandled.current) {
        timer = window.setTimeout(
          () => markVisible(),
          readMarkDelay === "instant" ? 0 : 5000,
        );
      }
    };
    schedule();
    document.addEventListener("visibilitychange", schedule);
    return () => {
      window.clearTimeout(timer);
      document.removeEventListener("visibilitychange", schedule);
    };
    // Effect Events always see the latest callback without restarting the timer.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [seen, bodyReady, readMarkDelay, isError]);
  const [labelMenuOpen, setLabelMenuOpen] = useState(false);
  const [snoozeMenuOpen, setSnoozeMenuOpen] = useState(false);
  const [moveMenuOpen, setMoveMenuOpen] = useState(false);
  const [customSnoozeAt, setCustomSnoozeAt] = useState("");
  const labelMenuRef = useRef<HTMLDivElement>(null);
  const labelButtonRef = useRef<HTMLButtonElement>(null);
  const snoozeMenuRef = useRef<HTMLDivElement>(null);
  const snoozeButtonRef = useRef<HTMLButtonElement>(null);
  const moveMenuRef = useRef<HTMLDivElement>(null);
  const moveButtonRef = useRef<HTMLButtonElement>(null);
  useDismissable(
    labelMenuOpen,
    labelMenuRef,
    () => setLabelMenuOpen(false),
    labelButtonRef,
  );
  useDismissable(
    snoozeMenuOpen,
    snoozeMenuRef,
    () => setSnoozeMenuOpen(false),
    snoozeButtonRef,
  );
  useDismissable(
    moveMenuOpen,
    moveMenuRef,
    () => setMoveMenuOpen(false),
    moveButtonRef,
  );
  const [unsubscribing, setUnsubscribing] = useState(false);
  const [unsubscribedDone, setUnsubscribedDone] = useState(false);
  // B2-2 防闪：详情请求 in-flight >300ms 才渲染阅读区骨架。
  const showReadingSkeleton = useDelayedFlag(isLoading, 300);
  const [localManualGranted, setLocalManualGranted] = useState(false);
  const [isAddingContact, setIsAddingContact] = useState(false);
  const [contactAdded, setContactAdded] = useState(false);
  const [contactError, setContactError] = useState<string | null>(null);
  const [contactToastVisible, setContactToastVisible] = useState(false);
  const contactToastTimerRef = useRef<number | null>(null);
  const navigateToContacts = useCallback(
    (email?: string) => {
      setContactToastVisible(false);
      if (onOpenContacts) {
        onOpenContacts(email);
        return;
      }
      if (navContext?.navigator) {
        navContext.navigator.push("/workspace/contacts");
        return;
      }
      window.location.assign("/workspace/contacts");
    },
    [onOpenContacts, navContext],
  );

  // AI Summary & Security State
  const [summaryResponse, setSummaryResponse] =
    useState<MailboxAIAssistResponse | null>(null);
  const [summaryOp, setSummaryOp] = useState<
    "standard" | "shorter" | "todos" | "translate"
  >("standard");
  const [isGeneratingSummary, setIsGeneratingSummary] = useState(false);
  const [summaryError, setSummaryError] = useState<string | null>(null);
  const [isSummaryDismissed, setIsSummaryDismissed] = useState(false);
  const [showUnconfiguredModal, setShowUnconfiguredModal] = useState(false);
  const summaryAbortControllerRef = useRef<AbortController | null>(null);

  // On-demand phishing/safety check (assist op=phishing, two-step contract).
  const [phishingCheck, setPhishingCheck] = useState<{
    score?: number;
    risk_level?: "low" | "medium" | "high" | "critical";
    reasons?: string[];
    indicators?: MailboxAIIndicator[];
  } | null>(null);
  const [isRunningSecurityCheck, setIsRunningSecurityCheck] = useState(false);
  const [securityCheckNote, setSecurityCheckNote] = useState<string | null>(
    null,
  );
  const securityCheckAbortControllerRef = useRef<AbortController | null>(null);

  useEffect(() => {
    summaryAbortControllerRef.current?.abort();
    securityCheckAbortControllerRef.current?.abort();
    setSummaryResponse(null);
    setSummaryOp("standard");
    setIsGeneratingSummary(false);
    setSummaryError(null);
    setIsSummaryDismissed(false);
    setShowUnconfiguredModal(false);
    // Un-analyzed mail stays completely silent: drop any on-demand result.
    setPhishingCheck(null);
    setSecurityCheckNote(null);
    setIsRunningSecurityCheck(false);
  }, [message?.uid]);

  const handleGenerateSummary = async (options?: {
    lengthLimit?: number;
    operation?: "summarize" | "todos" | "translate";
    targetLang?: string;
  }) => {
    if (!message || !message.uid) return;
    summaryAbortControllerRef.current?.abort();
    const controller = new AbortController();
    summaryAbortControllerRef.current = controller;

    setIsGeneratingSummary(true);
    setSummaryError(null);

    const op = options?.operation || "summarize";
    const currentSummaryOp =
      options?.operation === "todos"
        ? "todos"
        : options?.operation === "translate"
          ? "translate"
          : options?.lengthLimit
            ? "shorter"
            : "standard";
    setSummaryOp(currentSummaryOp);
    const plainText =
      message.text ||
      (message.html ? message.html.replace(/<[^>]+>/g, " ").trim() : "");

    try {
      const target = await fetchMailboxAITarget(controller.signal);
      if (
        !target.enabled ||
        !target.allowed ||
        target.plugin_enabled === false
      ) {
        setShowUnconfiguredModal(true);
        return;
      }
      if (target.consent_required) {
        await grantMailboxAIConsent(true, controller.signal);
      }
      // selection means "the text the user actually selected": the server
      // requires it to be a literal substring of its own plain-text rendering
      // of the message, otherwise it rejects the call with AI_SOURCE_CHANGED.
      // Reading-pane operations act on the whole message, so selection stays
      // unset and the server derives the body from the live message itself.
      const resp = await runMailboxAI(
        {
          operation: op,
          folder_enc: folderEnc,
          uid: message.uid,
          uid_validity: message.uid_validity,
          body: plainText,
          subject: message.subject || "",
          length_limit: options?.lengthLimit,
          target_language: options?.targetLang || "zh-CN",
        },
        controller.signal,
      );

      if (!controller.signal.aborted) {
        if (op === "translate" && summaryResponse) {
          setSummaryResponse({
            ...summaryResponse,
            result: {
              ...summaryResponse.result,
              translated_text:
                resp.result.translated_text ||
                resp.result.text ||
                resp.result.summary,
            },
          });
        } else {
          setSummaryResponse(resp);
        }
      }
    } catch (err: unknown) {
      if (controller.signal.aborted) return;
      const apiErr = err as { code?: string; message?: string };
      if (
        apiErr?.code === "AI_UNCONFIGURED" ||
        apiErr?.code === "AI_DISABLED"
      ) {
        setShowUnconfiguredModal(true);
      } else {
        setSummaryError(
          t(`error.${apiErr?.code}`, {
            defaultValue: t("page.webmail.ai_failed"),
          }),
        );
      }
    } finally {
      if (!controller.signal.aborted) {
        setIsGeneratingSummary(false);
      }
    }
  };

  const isImageAllowed = Boolean(
    isGlobalRemoteImagesAllowed ||
    isManualRemoteImagesAllowed ||
    localManualGranted,
  );
  const useWorker = sanitizeWorkerAvailable();
  const [inlineImages, setInlineImages] =
    useState<Record<string, string>>(EMPTY_INLINE_IMAGES);
  const [workerHtml, setWorkerHtml] = useState<string | null>(() =>
    useWorker && message?.html
      ? getCachedSanitizedHtml(message.html, {
          allowRemoteImages: isImageAllowed,
          inlineImages: EMPTY_INLINE_IMAGES,
        })
      : null,
  );
  const lastSanitizedRef = useRef<{
    html: string;
    allowRemote: boolean;
    inlineImages: Record<string, string>;
  } | null>(null);

  useEffect(() => {
    // Reset on the FULL identity (folder+uid): switching between the same
    // numeric uid in two boxes must not carry the image grant over (QA).
    setLocalManualGranted(false);
    setContactAdded(false);
    setContactError(null);
    setContactToastVisible(false);
    if (contactToastTimerRef.current != null) {
      window.clearTimeout(contactToastTimerRef.current);
      contactToastTimerRef.current = null;
    }
    setInlineImages(EMPTY_INLINE_IMAGES);
    setLabelMenuOpen(false);
    setSnoozeMenuOpen(false);
    setUnsubscribing(false);
    setUnsubscribedDone(false);
  }, [message?.uid, folderEnc]);

  useEffect(() => {
    return () => {
      if (contactToastTimerRef.current != null) {
        window.clearTimeout(contactToastTimerRef.current);
      }
    };
  }, []);

  useEffect(() => {
    const email = message?.from?.[0]?.email?.trim() || "";
    setContactAdded(false);
    setContactError(null);
    if (!email) {
      return;
    }
    const targetLower = email.toLowerCase();
    const hasMatchInList = (list: PeopleContact[] | undefined) =>
      Boolean(
        list?.some((c) =>
          c.emails?.some(
            (e) => e.address?.trim().toLowerCase() === targetLower,
          ),
        ),
      );

    if (queryClient) {
      const cached = queryClient.getQueriesData<{
        pages?: { contacts?: PeopleContact[] }[];
        contacts?: PeopleContact[];
      }>({ queryKey: ["people-contacts"] });
      for (const [, data] of cached) {
        if (!data) continue;
        if (hasMatchInList(data.contacts)) {
          setContactAdded(true);
          return;
        }
        if (data.pages?.some((page) => hasMatchInList(page.contacts))) {
          setContactAdded(true);
          return;
        }
      }
    }

    const controller = new AbortController();
    void Promise.resolve(peopleContacts(0, controller.signal, { q: email }))
      .then((res) => {
        if (controller.signal.aborted) return;
        if (hasMatchInList(res?.contacts)) {
          setContactAdded(true);
        }
      })
      .catch(() => {
        // Ignore lookup errors so reading pane stays clean
      });

    return () => {
      controller.abort();
    };
  }, [message?.from, queryClient]);

  useEffect(() => {
    if (!message?.uid || !message?.html || !message.attachments?.length) {
      setInlineImages((prev) =>
        prev === EMPTY_INLINE_IMAGES ? prev : EMPTY_INLINE_IMAGES,
      );
      return;
    }
    const htmlLower = message.html.toLowerCase();
    if (!htmlLower.includes("cid:")) {
      setInlineImages((prev) =>
        prev === EMPTY_INLINE_IMAGES ? prev : EMPTY_INLINE_IMAGES,
      );
      return;
    }
    const cidParts = message.attachments.filter((att) => att.content_id);
    if (cidParts.length === 0) {
      setInlineImages((prev) =>
        prev === EMPTY_INLINE_IMAGES ? prev : EMPTY_INLINE_IMAGES,
      );
      return;
    }
    let cancelled = false;
    void Promise.all(
      cidParts.map(async (att) => {
        try {
          const blob = await fetchAttachmentBlob(
            folderEnc,
            message.uid,
            att.part_id,
            message.uid_validity,
          );
          const dataUrl = await new Promise<string>((resolve, reject) => {
            const reader = new FileReader();
            reader.onload = () => resolve(String(reader.result || ""));
            reader.onerror = () => reject(reader.error);
            reader.readAsDataURL(blob);
          });
          const cid = (att.content_id || "").replace(/^<|>$/g, "").trim();
          return cid && dataUrl ? ([cid, dataUrl] as const) : null;
        } catch {
          return null;
        }
      }),
    ).then((entries) => {
      if (cancelled) return;
      const map: Record<string, string> = {};
      for (const entry of entries) {
        if (!entry) continue;
        map[entry[0]] = entry[1];
        map[`cid:${entry[0]}`] = entry[1];
      }
      setInlineImages(Object.keys(map).length > 0 ? map : EMPTY_INLINE_IMAGES);
    });
    return () => {
      cancelled = true;
    };
  }, [
    message?.uid,
    message?.uid_validity,
    message?.html,
    message?.attachments,
    folderEnc,
  ]);

  useEffect(() => {
    if (!useWorker || !message?.html) {
      lastSanitizedRef.current = null;
      setWorkerHtml(null);
      return;
    }
    const cached = getCachedSanitizedHtml(message.html, {
      allowRemoteImages: isImageAllowed,
      inlineImages,
    });
    if (cached !== null) {
      lastSanitizedRef.current = {
        html: message.html,
        allowRemote: isImageAllowed,
        inlineImages,
      };
      setWorkerHtml(cached);
      return;
    }
    const prev = lastSanitizedRef.current;
    if (
      prev &&
      prev.html === message.html &&
      prev.allowRemote === isImageAllowed &&
      prev.inlineImages === inlineImages
    ) {
      return;
    }
    let cancelled = false;
    setWorkerHtml(null);
    void sanitizeHtmlMailAsync(message.html, {
      allowRemoteImages: isImageAllowed,
      inlineImages,
    }).then((html) => {
      if (!cancelled) {
        lastSanitizedRef.current = {
          html: message.html!,
          allowRemote: isImageAllowed,
          inlineImages,
        };
        setWorkerHtml(html);
      }
    });
    return () => {
      cancelled = true;
    };
  }, [useWorker, message?.html, isImageAllowed, inlineImages]);

  if (showReadingSkeleton) {
    return (
      <div
        key="reading-skeleton"
        data-testid="webmail-reading-pane"
        className="flex-1 h-full bg-[var(--vellum-ground)] p-6"
      >
        <ReadingSkeleton
          testId="reading-skeleton"
          label={t("webmail_next.loading_message")}
        />
      </div>
    );
  }

  if ((isError || loadError) && !message) {
    return (
      <div
        key="reading-error"
        data-testid="reading-load-error"
        role="alert"
        className="flex-1 h-full flex flex-col items-center justify-center gap-2 bg-[var(--vellum-ground)] text-xs text-[var(--vellum-ink-secondary)] px-6 text-center"
      >
        <div className="w-12 h-12 rounded-full bg-[var(--vellum-row-hover)] flex items-center justify-center mb-1">
          <Mail className="w-6 h-6 text-[var(--vellum-ink-secondary)]" />
        </div>
        <p>
          <span>
            {t("webmail_next.detail_load_failed", {
              defaultValue: "Couldn't load message.",
            })}
          </span>
        </p>
        {onRetry && (
          <Button
            type="button"
            variant="outline"
            size="sm"
            data-testid="reading-retry-button"
            onClick={onRetry}
            className="h-auto px-3 py-1 rounded border-[var(--vellum-border)] text-xs font-normal text-[var(--vellum-ink)] hover:bg-[var(--vellum-surface-muted)] transition-colors"
          >
            <span>{t("action.retry")}</span>
          </Button>
        )}
      </div>
    );
  }

  if (!message && !sourceMessage && isSourceMessageLoading) {
    return (
      <div
        key="source-loading"
        data-testid="webmail-reading-pane"
        className="flex-1 h-full flex flex-col bg-[var(--vellum-surface)] p-6 space-y-4 animate-pulse"
      >
        <div className="h-6 w-2/3 rounded bg-[var(--vellum-ground)]" />
        <div className="flex items-center gap-3">
          <div className="w-9 h-9 rounded-full bg-[var(--vellum-ground)]" />
          <div className="space-y-1.5 flex-1">
            <div className="h-3.5 w-48 rounded bg-[var(--vellum-ground)]" />
            <div className="h-3 w-32 rounded bg-[var(--vellum-ground)]" />
          </div>
        </div>
        <div className="pt-4 border-t border-[var(--vellum-border)] space-y-2.5">
          <div className="h-3.5 w-full rounded bg-[var(--vellum-ground)]" />
          <div className="h-3.5 w-11/12 rounded bg-[var(--vellum-ground)]" />
          <div className="h-3.5 w-4/5 rounded bg-[var(--vellum-ground)]" />
        </div>
      </div>
    );
  }

  if (!message && !sourceMessage && sourceMessageError) {
    return (
      <div
        key="source-error"
        data-testid="webmail-reading-pane"
        className="flex-1 h-full flex flex-col items-center justify-center bg-[var(--vellum-ground)] p-6 text-center space-y-3"
      >
        <p className="text-xs text-[var(--vellum-danger-text)] max-w-md">
          {sourceMessageError.message}
        </p>
        {onRetrySourceMessage && (
          <Button
            type="button"
            variant="outline"
            size="sm"
            data-testid="btn-ext-reading-retry"
            onClick={onRetrySourceMessage}
            className="h-auto px-3 py-1.5 rounded-md border-[var(--vellum-border-strong)] bg-[var(--vellum-surface)] text-xs font-medium text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)]"
          >
            {t("webmail_next.retry", "Retry")}
          </Button>
        )}
      </div>
    );
  }

  if (!message && sourceMessage) {
    const extSender = sourceMessage.from?.[0];
    const extSenderName = extSender?.name || extSender?.email || "—";
    const extSenderInitial = (extSenderName.trim()[0] || "?").toUpperCase();
    const extSenderLabel = extSender?.name
      ? `${extSender.name} <${extSender.email}>`
      : extSender?.email || "—";
    const extAcctId = sourceAccount?.id || sourceMessage.accountId || "";
    const extSourceEmail =
      sourceAccount?.email || sourceMessage.accountEmail || "";
    const extAccent = getAccountAccent(extSourceEmail || extAcctId);
    const extHasRemoteImages = Boolean(
      sourceMessage.htmlBody &&
      /<img\b[^>]*\bsrc=["']https?:/i.test(sourceMessage.htmlBody),
    );
    const extAllowRemote =
      isGlobalRemoteImagesAllowed ||
      allowRemoteForSourceId === sourceMessage.id;
    const sanitizedExtHtml = sourceMessage.htmlBody
      ? sanitizeHtmlMail(sourceMessage.htmlBody, {
          allowRemoteImages: extAllowRemote,
        })
      : "";
    const formatBytes = (bytes: number) => {
      if (!bytes || bytes <= 0) return "";
      if (bytes < 1024) return `${bytes} B`;
      if (bytes < 1024 * 1024) return `${Math.round(bytes / 1024)} KB`;
      return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
    };

    return (
      <div
        key={`src-${sourceMessage.id}`}
        data-testid="webmail-reading-pane"
        data-source-message-id={sourceMessage.id}
        className="flex-1 h-full flex flex-col bg-[var(--vellum-surface)] overflow-y-auto"
      >
        <div className="px-4 py-2 border-b border-[var(--vellum-border)] bg-[var(--vellum-surface)] flex flex-wrap items-center justify-between gap-2 shrink-0">
          <div className="flex items-center gap-1">
            {onBack && (
              <Button
                type="button"
                variant="ghost"
                size="icon"
                onClick={onBack}
                className="h-7 w-7 p-1.5 rounded hover:bg-[var(--vellum-row-hover)] text-[var(--vellum-ink-secondary)] md:hidden"
                aria-label={t("webmail_next.back", "Back")}
              >
                <ArrowLeft className="w-4 h-4" />
              </Button>
            )}
            {onSourceReply && (
              <Button
                type="button"
                variant="ghost"
                size="sm"
                data-testid="btn-ext-reply"
                onClick={() => onSourceReply(sourceMessage)}
                className="h-auto inline-flex items-center gap-1.5 px-2.5 py-1.5 rounded-md text-xs font-medium text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)]"
              >
                <Reply className="w-3.5 h-3.5" />
                <span>{t("webmail_next.reply", "Reply")}</span>
              </Button>
            )}
            {onSourceReplyAll && (
              <Button
                type="button"
                variant="ghost"
                size="sm"
                data-testid="btn-ext-reply-all"
                onClick={() => onSourceReplyAll(sourceMessage)}
                className="h-auto inline-flex items-center gap-1.5 px-2.5 py-1.5 rounded-md text-xs font-medium text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)]"
              >
                <ReplyAll className="w-3.5 h-3.5" />
                <span>{t("webmail_next.reply_all", "Reply All")}</span>
              </Button>
            )}
            {onSourceForward && (
              <Button
                type="button"
                variant="ghost"
                size="sm"
                data-testid="btn-ext-forward"
                onClick={() => onSourceForward(sourceMessage)}
                className="h-auto inline-flex items-center gap-1.5 px-2.5 py-1.5 rounded-md text-xs font-medium text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)]"
              >
                <Forward className="w-3.5 h-3.5" />
                <span>{t("webmail_next.forward", "Forward")}</span>
              </Button>
            )}
          </div>

          <div className="flex items-center gap-1 shrink-0">
            {onSourceToggleRead && (
              <Button
                type="button"
                variant="ghost"
                size="icon"
                data-testid="btn-ext-reading-read"
                onClick={() => onSourceToggleRead(sourceMessage)}
                className="h-7 w-7 p-1.5 rounded-md text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-row-hover)] hover:text-[var(--vellum-ink)]"
                title={
                  sourceMessage.read
                    ? t("webmail_next.mark_unread")
                    : t("webmail_next.mark_read")
                }
              >
                {sourceMessage.read ? (
                  <Mail className="w-4 h-4" />
                ) : (
                  <MailOpen className="w-4 h-4" />
                )}
              </Button>
            )}
            {onSourceToggleStar && (
              <Button
                type="button"
                variant="ghost"
                size="icon"
                data-testid="btn-ext-reading-star"
                onClick={() => onSourceToggleStar(sourceMessage)}
                className="h-7 w-7 p-1.5 rounded-md text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-row-hover)]"
                title={
                  sourceMessage.starred
                    ? t("webmail_next.starred")
                    : t("webmail_next.not_starred")
                }
              >
                <Star
                  className={`w-4 h-4 ${
                    sourceMessage.starred ? "fill-amber-400 text-amber-400" : ""
                  }`}
                />
              </Button>
            )}
            {onSourceDelete && (
              <Button
                type="button"
                variant="ghost"
                size="icon"
                data-testid="btn-ext-reading-delete"
                onClick={() => onSourceDelete(sourceMessage)}
                className="h-7 w-7 p-1.5 rounded-md text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-danger-text)] hover:bg-[var(--vellum-danger-fill)]"
                title={t("webmail_next.delete")}
              >
                <Trash2 className="w-4 h-4" />
              </Button>
            )}
          </div>
        </div>

        <div className="px-6 py-4 border-b border-[var(--vellum-border-subtle)] space-y-3 shrink-0">
          <div className="flex flex-wrap items-center gap-2">
            <h1 className="text-lg font-semibold tracking-tight text-[var(--vellum-ink)] break-words">
              {sourceMessage.subject ||
                t("webmail_next.no_subject", "(No subject)")}
            </h1>
            {extSourceEmail && (
              <span
                className={`inline-flex items-center gap-1.5 rounded-full px-2 py-0.5 text-[11px] font-medium border shrink-0 ${extAccent.pillClass}`}
              >
                <span
                  className={`w-1.5 h-1.5 rounded-full shrink-0 ${extAccent.dotClass}`}
                />
                <span>{extSourceEmail}</span>
              </span>
            )}
          </div>

          <div className="flex items-start gap-3">
            <div className="w-9 h-9 rounded-full bg-[var(--vellum-ground)] border border-[var(--vellum-border)] flex items-center justify-center text-xs font-semibold text-[var(--vellum-ink)] shrink-0">
              {extSenderInitial}
            </div>
            <div className="min-w-0 flex-1 text-xs text-[var(--vellum-ink-secondary)] space-y-1">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="font-semibold text-[var(--vellum-ink)]">
                  {extSenderLabel}
                </span>
                {sourceMessage.date && (
                  <span className="tabular-nums">
                    {formatFullDate(sourceMessage.date, i18n.language)}
                  </span>
                )}
              </div>
              {sourceMessage.to && sourceMessage.to.length > 0 && (
                <div className="truncate">
                  <span className="font-medium">
                    {t("webmail_next.to", "To")}:{" "}
                  </span>
                  {sourceMessage.to
                    .map((a) => (a.name ? `${a.name} <${a.email}>` : a.email))
                    .join(", ")}
                </div>
              )}
              {sourceMessage.cc && sourceMessage.cc.length > 0 && (
                <div className="truncate">
                  <span className="font-medium">
                    {t("webmail_next.reading.cc_label")}{" "}
                  </span>
                  {sourceMessage.cc
                    .map((a) => (a.name ? `${a.name} <${a.email}>` : a.email))
                    .join(", ")}
                </div>
              )}
            </div>
          </div>
        </div>

        {extHasRemoteImages && !extAllowRemote && (
          <div
            data-testid="ext-remote-images-banner"
            className="mx-6 mt-4 px-3 py-2 rounded-md border border-[var(--vellum-border)] bg-[var(--vellum-ground)] flex items-center justify-between gap-2 text-xs text-[var(--vellum-ink-secondary)]"
          >
            <div className="flex items-center gap-2 min-w-0">
              <ImageIcon className="w-3.5 h-3.5 shrink-0" />
              <span className="truncate">
                {t(
                  "webmail_next.remote_images_blocked",
                  "Remote images are hidden for your privacy.",
                )}
              </span>
            </div>
            <Button
              type="button"
              variant="outline"
              size="sm"
              data-testid="btn-ext-load-remote-images"
              onClick={() => setAllowRemoteForSourceId(sourceMessage.id)}
              className="h-auto px-2.5 py-1 rounded border-[var(--vellum-border-strong)] bg-[var(--vellum-surface)] text-xs text-[var(--vellum-ink)] font-medium hover:bg-[var(--vellum-row-hover)] shrink-0"
            >
              {t("webmail_next.load_remote_images", "Load images")}
            </Button>
          </div>
        )}

        <div className="flex-1 p-6 space-y-4">
          {sanitizedExtHtml ? (
            <div data-testid="source-message-html-body">
              <SanitizedHtmlFrame
                title={sourceMessage.subject || "Email Content"}
                paperLight={mailPaperLight}
                html={sanitizedExtHtml}
              />
            </div>
          ) : (
            <pre
              data-testid="source-message-text-body"
              className="whitespace-pre-wrap font-sans text-sm leading-relaxed text-[var(--vellum-ink)]"
            >
              {sourceMessage.textBody ||
                decodeHtmlEntities(sourceMessage.snippet) ||
                ""}
            </pre>
          )}

          {sourceMessage.attachments &&
            sourceMessage.attachments.length > 0 && (
              <div
                data-testid="source-attachments-container"
                className="pt-4 border-t border-[var(--vellum-border)] space-y-2"
              >
                <div className="text-xs font-semibold text-[var(--vellum-ink-secondary)] flex items-center gap-1.5">
                  <Paperclip className="w-3.5 h-3.5" />
                  <span>
                    {t("webmail_next.attachments_count", {
                      count: sourceMessage.attachments.length,
                    })}
                  </span>
                </div>
                <div className="flex flex-wrap gap-2">
                  {sourceMessage.attachments.map((att) => {
                    const sizeText = formatBytes(att.sizeBytes);
                    return (
                      <a
                        key={att.partId}
                        href={
                          getSourceAttachmentUrl
                            ? getSourceAttachmentUrl(
                                extAcctId,
                                sourceMessage.id,
                                att.partId,
                              )
                            : "#"
                        }
                        target="_blank"
                        rel="noopener noreferrer"
                        download={att.filename}
                        className="inline-flex items-center gap-2 rounded-md border border-[var(--vellum-border)] bg-[var(--vellum-ground)] px-3 py-2 text-xs text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)]"
                      >
                        <Download className="w-3.5 h-3.5 text-[var(--vellum-ink-secondary)]" />
                        <span className="font-medium truncate max-w-[180px]">
                          {att.filename}
                        </span>
                        {sizeText && (
                          <span className="text-[11px] text-[var(--vellum-ink-secondary)] tabular-nums">
                            {sizeText}
                          </span>
                        )}
                      </a>
                    );
                  })}
                </div>
              </div>
            )}
        </div>
      </div>
    );
  }

  if (!message) {
    return (
      <div
        key="reading-empty"
        data-testid="webmail-reading-pane"
        className="flex-1 h-full flex flex-col items-center justify-center bg-[var(--vellum-ground)] text-xs text-[var(--vellum-ink-secondary)]"
      >
        <div className="w-12 h-12 rounded-full bg-[var(--vellum-row-hover)] flex items-center justify-center mb-2">
          <Mail className="w-6 h-6 text-[var(--vellum-ink-secondary)]" />
        </div>
        <span className="text-sm font-semibold leading-[22px] text-[var(--vellum-ink)]">
          {t("webmail_next.empty_reading_title")}
        </span>
        <span className="mt-1 text-xs leading-4 text-[var(--vellum-ink-secondary)]">
          {t("webmail_next.empty_reading_body")}
        </span>
      </div>
    );
  }

  const sender = message.from?.[0];
  const senderEmail = sender?.email || "";
  const senderName = sender?.name || senderEmail;
  const isStarred = Boolean(
    Array.isArray(message.flags) && message.flags.includes("\\Flagged"),
  );

  // Server SanitizeHTML drops the <img> and emits note "remote_images_blocked".
  // It does not leave a remote src or inject data-blocked-src. HTML markers
  // remain only as a fallback if a body still contains them.
  const containsRemoteImages = Boolean(
    message.html &&
    (/<img\b[^>]*\bsrc\s*=\s*["']?https?:\/\//i.test(message.html) ||
      message.html.includes("data-blocked-src")),
  );
  const hasBlockedNote =
    Array.isArray(message.notes) &&
    message.notes.includes("remote_images_blocked");
  const hasBlockedImages =
    !isImageAllowed && (hasBlockedNote || containsRemoteImages);

  const handleShowImages = () => {
    setLocalManualGranted(true);
    if (message.uid) {
      onLoadRemoteImages?.(message.uid);
    }
  };

  const handleAlwaysTrust = () => {
    setLocalManualGranted(true);
    if (message.uid) {
      onLoadRemoteImages?.(message.uid);
    }
    onAlwaysTrustSender?.(senderEmail);
  };

  const handleAddContact = async () => {
    if (!senderEmail || contactAdded || isAddingContact) return;
    try {
      setIsAddingContact(true);
      setContactError(null);
      await savePeopleContact({
        display_name: senderName || senderEmail,
        given_name: "",
        family_name: "",
        emails: [{ address: senderEmail, label: "work" }],
        phones: [],
        note: "",
      });
      await queryClient?.invalidateQueries({ queryKey: ["people-contacts"] });
      setContactAdded(true);
      setContactToastVisible(true);
      if (contactToastTimerRef.current != null) {
        window.clearTimeout(contactToastTimerRef.current);
      }
      contactToastTimerRef.current = window.setTimeout(() => {
        setContactToastVisible(false);
      }, 5000);
    } catch (err) {
      setContactError(contactApiError(err));
    } finally {
      setIsAddingContact(false);
    }
  };

  // On-demand phishing/safety check for mails the server has not analysed.
  // Same two-step contract as every other assist call: preview_only first to
  // obtain content_digest, then one confirmed run with the same request_key;
  // a 409 consent-stale silently re-runs the pair once before surfacing.
  const handleRunSecurityCheck = async () => {
    if (!message || !message.uid || isRunningSecurityCheck) return;
    securityCheckAbortControllerRef.current?.abort();
    const controller = new AbortController();
    securityCheckAbortControllerRef.current = controller;

    setIsRunningSecurityCheck(true);
    setSecurityCheckNote(null);

    const plainText =
      message.text ||
      (message.html ? message.html.replace(/<[^>]+>/g, " ").trim() : "");

    try {
      const target = await fetchMailboxAITarget(controller.signal);
      if (
        !target.enabled ||
        !target.allowed ||
        target.plugin_enabled === false
      ) {
        setShowUnconfiguredModal(true);
        return;
      }
      if (target.consent_required) {
        await grantMailboxAIConsent(true, controller.signal);
      }

      const resp: MailboxAIAssistResponse = await runMailboxAI(
        {
          operation: "phishing",
          folder_enc: folderEnc,
          uid: message.uid,
          uid_validity: message.uid_validity,
          body: plainText,
          subject: message.subject || "",
        },
        controller.signal,
      );

      if (controller.signal.aborted) return;
      const checkScore = resp.result.score;
      const checkLevel = resp.result.risk_level;
      const checkHigh =
        checkScore !== undefined
          ? checkScore >= 0.6
          : checkLevel === "high" || checkLevel === "critical";
      setPhishingCheck({
        score: checkScore,
        risk_level: checkLevel,
        reasons: resp.result.reasons,
        indicators: resp.result.indicators,
      });
      // score < 0.6 stays silent (no red banner); leave a quiet one-line
      // acknowledgement next to the trigger so the click is not a no-op.
      // High-risk results speak through the red banner instead.
      setSecurityCheckNote(
        checkHigh ? null : t("webmail_next.security_check_clear"),
      );
    } catch (err: unknown) {
      if (controller.signal.aborted) return;
      const apiErr = err as {
        code?: string;
        error?: { code?: string };
      };
      const code = apiErr?.code || apiErr?.error?.code || "";
      if (code === "AI_UNCONFIGURED" || code === "AI_DISABLED") {
        setShowUnconfiguredModal(true);
      } else {
        setSecurityCheckNote(
          t(`error.${code}`, {
            defaultValue: t("page.webmail.ai_failed"),
          }),
        );
      }
    } finally {
      if (!controller.signal.aborted) {
        setIsRunningSecurityCheck(false);
      }
    }
  };

  // Red banner rule: score >= 0.6 renders, anything below stays silent.
  // On-demand check results take precedence over the persisted verdict in
  // message.phishing (Backend #87); when the score is absent the coarse
  // risk_level decides, and mail without a phishing key renders nothing.
  const activePhishing = phishingCheck ?? message.phishing;
  const activeRiskScore = activePhishing?.score;
  const activeRiskLevel = activePhishing?.risk_level ?? message.risk_level;
  const activeIndicators = activePhishing?.indicators ?? message.indicators;
  const activeReasons = activePhishing?.reasons;
  const isHighRisk = isHighPhishingRisk(activeRiskScore, activeRiskLevel);
  const primaryDateStr = usableMessageDate(message.date)
    ? formatFullDate(message.date, i18n.language)
    : "";
  const receivedDateStr = message.received_date
    ? formatFullDate(message.received_date, i18n.language)
    : "";
  const arrivalDateStr = message.internal_date
    ? formatFullDate(message.internal_date, i18n.language)
    : "";
  const showReceivedInline =
    Boolean(receivedDateStr) &&
    (!primaryDateStr || receivedDateStr !== primaryDateStr);
  const showArrivalInline =
    Boolean(arrivalDateStr) &&
    (!primaryDateStr ||
      (arrivalDateStr !== primaryDateStr &&
        arrivalDateStr !== receivedDateStr));
  const dateTitleParts = [
    primaryDateStr || t("webmail_next.date_missing"),
    receivedDateStr &&
      t("webmail_next.date_received_at", { value: receivedDateStr }),
    arrivalDateStr &&
      t("webmail_next.date_arrival_at", { value: arrivalDateStr }),
  ].filter(Boolean);
  const messageDates = (
    <div
      title={dateTitleParts.join("\n")}
      className="shrink-0 text-right text-xs text-[var(--vellum-ink-secondary)] tabular-nums"
    >
      <div className="whitespace-nowrap">
        {primaryDateStr || t("webmail_next.date_missing")}
      </div>
      {showReceivedInline && (
        <div className="whitespace-nowrap">
          {t("webmail_next.date_received_at", {
            value: receivedDateStr,
          })}
        </div>
      )}
      {showArrivalInline && (
        <div className="whitespace-nowrap">
          {t("webmail_next.date_arrival_at", {
            value: arrivalDateStr,
          })}
        </div>
      )}
    </div>
  );
  const securityDetails = (
    <MailboxSecurityDetails
      key={`${folderEnc}:${message.uid_validity}:${message.uid}`}
      authentication={message.authentication}
      score={activeRiskScore}
      riskLevel={activeRiskLevel}
      indicators={activeIndicators}
    />
  );

  const messageTextLength =
    (message.text?.length ?? 0) ||
    (message.html ? message.html.replace(/<[^>]+>/g, " ").length : 0);
  const isLongMail = messageTextLength > 1500;
  const shouldShowCueStrip =
    aiCaps.canReadAssist &&
    !isSummaryDismissed &&
    !summaryResponse &&
    !isGeneratingSummary &&
    (isLongMail ||
      Boolean(message.security_notes?.includes("foreign_language")));

  const aiSlot = (
    <>
      {aiCaps.canPhishingCheck && isHighRisk && (
        // Decision ①b: v1 is light-only, so the banner has no dark variants —
        // it must read var(--vellum-danger-fill)/var(--vellum-danger-border)/var(--vellum-danger-text) in every state.
        <div
          data-testid="phishing-warning-banner"
          className="mb-4 p-3 bg-[var(--vellum-danger-fill)] border border-[var(--vellum-danger-border)] rounded-lg text-xs text-[var(--vellum-danger-text)] flex items-start gap-2.5"
        >
          <ShieldAlert className="w-4 h-4 text-[var(--vellum-danger-strong)] shrink-0 mt-0.5" />
          <div className="space-y-1">
            <div className="font-semibold">
              {t("webmail_next.ai_phishing_high_risk")}
            </div>
            {activeRiskScore !== undefined && (
              <div className="opacity-80" data-testid="phishing-risk-score">
                {t("webmail_next.ai_phishing_score", {
                  score: activeRiskScore.toFixed(2),
                })}
              </div>
            )}
            {activeIndicators && activeIndicators.length > 0 && (
              <ul className="list-disc list-inside space-y-0.5 opacity-90">
                {activeIndicators.map((ind, i) => (
                  <li key={i}>
                    <span className="font-medium">{ind.type}</span>
                    {ind.evidence ? `: ${ind.evidence}` : ""}
                  </li>
                ))}
              </ul>
            )}
            {(!activeIndicators || activeIndicators.length === 0) &&
              activeReasons &&
              activeReasons.length > 0 && (
                <ul className="list-disc list-inside space-y-0.5 opacity-90">
                  {activeReasons.map((reason, i) => (
                    <li key={i}>{reason}</li>
                  ))}
                </ul>
              )}
          </div>
        </div>
      )}
      {shouldShowCueStrip && (
        <WebmailAICueStrip
          longMessage={isLongMail}
          onTriggerSummary={() => handleGenerateSummary()}
          isLoading={isGeneratingSummary}
        />
      )}
      {aiCaps.canReadAssist &&
        (summaryResponse || isGeneratingSummary || summaryError) &&
        !isSummaryDismissed && (
          <WebmailStructuredSummary
            response={summaryResponse}
            isLoading={isGeneratingSummary}
            error={summaryError}
            messageUid={message.uid}
            activeOperation={summaryOp}
            onDismiss={() => {
              summaryAbortControllerRef.current?.abort();
              setIsSummaryDismissed(true);
            }}
            onRetry={() => handleGenerateSummary()}
            onCancel={() => {
              summaryAbortControllerRef.current?.abort();
              setIsGeneratingSummary(false);
            }}
            onRefineStandard={() => handleGenerateSummary()}
            onRefineShorter={() => handleGenerateSummary({ lengthLimit: 100 })}
            onRefineTodos={() => handleGenerateSummary({ operation: "todos" })}
            onRefineTranslate={() =>
              handleGenerateSummary({ operation: "translate" })
            }
          />
        )}
    </>
  );

  const hasCalendarAttachment = Boolean(
    message.attachments?.some(
      (a) =>
        a.content_type?.toLowerCase().includes("calendar") ||
        a.filename?.toLowerCase().endsWith(".ics"),
    ),
  );

  const invitationSlot =
    hasCalendarAttachment &&
    folderEnc &&
    message.uid > 0 &&
    (message.uid_validity ?? 0) > 0 ? (
      <div data-testid="reading-ics-rsvp-card" className="empty:hidden mb-3">
        <MailboxInvitationPanel
          folderEnc={folderEnc}
          uid={message.uid}
          uidValidity={message.uid_validity!}
        />
      </div>
    ) : null;

  const renderMetaSlot =
    renderMeta &&
    ((renderMeta.badges?.length ?? 0) > 0 ||
      (renderMeta.banners?.length ?? 0) > 0) ? (
      <div className="mb-3 space-y-2" data-testid="plugin-render-meta">
        {renderMeta.badges && renderMeta.badges.length > 0 && (
          <div
            data-testid="plugin-render-meta-badges"
            className="flex flex-wrap items-center gap-1.5"
          >
            {renderMeta.badges.map((badge, idx) => (
              <Badge
                key={`${badge.plugin_id ?? "plugin"}-${idx}`}
                variant={mapRenderMetaToneToBadgeVariant(badge.tone)}
                title={badge.tooltip}
              >
                {badge.label}
              </Badge>
            ))}
          </div>
        )}
        {renderMeta.banners && renderMeta.banners.length > 0 && (
          <div
            data-testid="plugin-render-meta-banners"
            className="space-y-1.5"
          >
            {renderMeta.banners.map((banner, idx) => (
              <div
                key={`${banner.plugin_id ?? "plugin"}-${idx}`}
                className={`rounded-lg border px-3 py-2 text-xs ${getRenderMetaBannerClasses(banner.tone)}`}
              >
                {banner.title && (
                  <p className="font-semibold mb-0.5">{banner.title}</p>
                )}
                <p className="leading-relaxed">{banner.message}</p>
              </div>
            ))}
          </div>
        )}
      </div>
    ) : null;

  const readingPluginSidebar =
    hasReadingSidebar && pluginSidebarOpen ? (
      <aside
        data-testid="reading-plugin-sidebar"
        aria-label={t("webmail_next.plugin_sidebar_title")}
        className="hidden lg:flex w-72 shrink-0 flex-col border-l border-[var(--vellum-border)] bg-[var(--vellum-surface)] overflow-y-auto p-3 gap-3"
      >
        <PluginSlotHost
          slot="workspace.mail.reading.sidebar@1"
          layout="expanded"
          className="flex-col items-stretch gap-3 w-full"
          context={{
            folder: folderEnc,
            uid: message.uid,
            message_id: message.message_id,
            from: message.from?.[0]?.email,
            subject: message.subject,
          }}
        />
      </aside>
    ) : null;

  const bodySlot = (
    <>
      {invitationSlot}
      <details className="mb-2 text-xs text-[var(--vellum-ink-secondary)]">
        <summary className="cursor-pointer py-1">
          {t("page.webmail.message_actions")}
        </summary>
        <MailboxMessageTools folder={folderEnc} message={message} />
      </details>
      {renderMetaSlot}
      {messageBannerSlot}
      {aiSlot}
      {hasBlockedImages && (
        <div
          data-testid="remote-images-banner"
          className="mb-3 p-3 bg-[var(--vellum-warning-fill)] border border-[var(--vellum-warning-border)] rounded-lg flex flex-col sm:flex-row items-start sm:items-center justify-between gap-2.5 sm:gap-3 text-xs text-[var(--vellum-warning-text)]"
        >
          <div className="flex items-center gap-2 min-w-0">
            <ShieldAlert className="w-4 h-4 text-[var(--vellum-warning-strong)] shrink-0" />
            <span className="break-words leading-relaxed">
              {t("webmail_next.remote_images_blocked")}
            </span>
          </div>
          <div className="flex items-center gap-2 shrink-0 flex-wrap">
            <Button
              data-testid="show-images-button"
              type="button"
              variant="outline"
              size="sm"
              onClick={handleShowImages}
              className="h-auto px-2 py-1 bg-[var(--vellum-surface)] border-[var(--vellum-warning-strong)]/30 text-xs text-[var(--vellum-warning-text)] font-medium rounded hover:bg-[var(--vellum-warning-fill)] hover:text-[var(--vellum-warning-text)] transition-colors"
            >
              {t("webmail_next.show_images")}
            </Button>
            <Button
              data-testid="always-trust-button"
              type="button"
              variant="link"
              size="sm"
              onClick={handleAlwaysTrust}
              className="h-auto px-2 py-1 text-xs font-normal text-[var(--vellum-warning-text)] hover:underline transition-colors"
            >
              {t("webmail_next.always_trust_images")}
            </Button>
          </div>
        </div>
      )}
      <div
        data-testid="mail-body-container"
        className="select-text text-sm text-[var(--vellum-ink)] leading-relaxed min-h-[220px]"
      >
        {message.html ? (
          <SanitizedHtmlFrame
            title={message.subject || "Email Content"}
            onReady={onFrameReady}
            paperLight={mailPaperLight}
            html={
              useWorker
                ? workerHtml
                : sanitizeHtmlMail(message.html, {
                    allowRemoteImages: isImageAllowed,
                    inlineImages,
                  })
            }
          />
        ) : (
          <pre
            ref={onTextMounted}
            className="whitespace-pre-wrap font-sans text-sm leading-[22px] text-[var(--vellum-ink)] max-w-[65ch]"
          >
            {message.text || "(Empty message)"}
          </pre>
        )}
      </div>
      {message.attachments && message.attachments.length > 0 && (
        <div data-testid="attachments-container" className="pt-2">
          <div className="text-xs font-semibold text-[var(--vellum-ink-secondary)] mb-3 select-none">
            {t("webmail_next.attachments_count", {
              count: message.attachments.length,
            })}
          </div>
          <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-3">
            {message.attachments.map((att) => (
              <WebmailAttachmentCard
                key={att.part_id}
                attachment={att}
                folderEnc={folderEnc}
                uid={message.uid}
                uidValidity={message.uid_validity}
              />
            ))}
          </div>
        </div>
      )}
    </>
  );

  // Thread stack (VISUAL §3): when the loaded set has 2+ members of the
  // same thread, render the stacked cards instead of the single-message pane.
  const partialThreadNotice = threadBounded && (
    <p
      role="status"
      className="px-3 py-2 text-xs text-[var(--vellum-ink-secondary)]"
    >
      {t("webmail_next.thread_partial")}
    </p>
  );
  if (
    threadMembers &&
    (threadMembers.length > 1 ||
      (threadMembers.length && (threadEarlierCount || threadNewerCount))) &&
    message
  ) {
    return (
      <div
        data-testid="webmail-reading-pane"
        className="flex-1 h-full flex bg-[var(--vellum-ground)] overflow-hidden"
      >
        <div className="flex-1 min-w-0 h-full flex flex-col overflow-hidden">
        {(onBack || hasReadingSidebar) && (
          <div className="h-10 px-3 border-b border-[var(--vellum-border)] bg-[var(--vellum-surface)] flex items-center justify-between shrink-0">
            {onBack && (
              <Button
                data-testid="reading-back-button"
                type="button"
                variant="ghost"
                size="icon"
                onClick={onBack}
                className="h-7 w-7 md:hidden p-1.5 text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)] rounded"
                aria-label={t("webmail_next.back_to_list")}
              >
                <ArrowLeft className="w-4 h-4" />
              </Button>
            )}
            <div className="ml-auto flex items-center gap-1">
              {hasReadingSidebar && (
                <Button
                  data-testid="reading-plugin-sidebar-toggle"
                  type="button"
                  variant="ghost"
                  size="icon"
                  onClick={() => setPluginSidebarOpen((prev) => !prev)}
                  aria-expanded={pluginSidebarOpen}
                  aria-label={t("webmail_next.plugin_sidebar_toggle")}
                  title={t("webmail_next.plugin_sidebar_toggle")}
                  className="hidden lg:inline-flex h-7 w-7 p-1.5 text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)] rounded hover:bg-[var(--vellum-row-hover)]"
                >
                  <PanelRight className="w-4 h-4" />
                </Button>
              )}
              {onBack && (
                <Button
                  data-testid="reading-close-button"
                  type="button"
                  variant="ghost"
                  size="icon"
                  onClick={onBack}
                  className="hidden md:inline-flex h-7 w-7 p-1.5 text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)] rounded hover:bg-[var(--vellum-row-hover)]"
                  aria-label={t("webmail_next.close_reading_pane")}
                  title={t("webmail_next.close_reading_pane")}
                >
                  <X className="w-4 h-4" />
                </Button>
              )}
            </div>
          </div>
        )}
        {partialThreadNotice}
        {threadSummaryState != null &&
          ((threadEarlierCount ?? 0) > 0 || threadSummaryState === "error") && (
            <div className="px-3 sm:px-6 pt-3 shrink-0">
              <WebmailThreadSummaryBar
                earlierCount={threadEarlierCount ?? 0}
                state={threadSummaryState}
                step={THREAD_LOAD_STEP}
                onLoadEarlier={() => onLoadThreadEarlier?.()}
                onRetry={() => onRetryThreadSummary?.()}
              />
            </div>
          )}
        <WebmailThreadStack
          members={threadMembers}
          totalOverride={threadTotal}
          unreadCount={threadUnreadCount}
          expandedKey={threadExpandedKey}
          focusKey={threadFocusKey}
          focusNonce={threadFocusNonce}
          sentFolderName={threadSentFolderName}
          folderLabel={threadFolderLabel}
          serverOrdered={threadServerOrdered}
          expandedUid={message.uid}
          expandedDetail={message}
          isDetailLoading={isLoading}
          bodySlot={
            <>
              {messageDates}
              {securityDetails}
              {bodySlot}
            </>
          }
          onExpand={(uid, folderEnc) => onExpandThreadUid?.(uid, folderEnc)}
          onReply={(msg) => onReply?.(msg)}
          onReplyAll={(msg) => onReplyAll?.(msg)}
          onForward={(msg) => onForward?.(msg)}
          onToggleStar={(uid, folderEnc) => onToggleStar?.(uid, folderEnc)}
          onDelete={(uid, folderEnc) => onDelete?.(uid, folderEnc)}
          onMarkThreadRead={() => onMarkThreadRead?.()}
          onArchiveThread={() => onArchiveThread?.()}
          onDeleteThread={() => onDeleteThread?.()}
        />
        {(threadNewerCount ?? 0) > 0 && (
          <div className="px-3 sm:px-6 pb-3 shrink-0">
            <WebmailThreadNewerBar
              newerCount={threadNewerCount ?? 0}
              onLoadNewer={() => onLoadThreadNewer?.()}
            />
          </div>
        )}
        {inlineReplySlot && (
          <div className="px-3 sm:px-6 pb-4 shrink-0">{inlineReplySlot}</div>
        )}
        </div>
        {readingPluginSidebar}
      </div>
    );
  }

  return (
    <div
      data-testid="webmail-reading-pane"
      className="flex-1 h-full flex bg-[var(--vellum-ground)] overflow-hidden"
    >
      <div className="flex-1 min-w-0 h-full flex flex-col overflow-y-auto">
      {/* 1. Header Toolbar */}
      <div className="h-12 px-6 border-b border-[var(--vellum-border)] bg-[var(--vellum-surface)] flex items-center justify-between shrink-0">
        <div className="flex items-center gap-2">
          {onBack && (
            <Button
              data-testid="reading-back-button"
              type="button"
              variant="ghost"
              size="icon"
              onClick={onBack}
              className="h-7 w-7 md:hidden p-1.5 text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)] rounded hover:bg-[var(--vellum-row-hover)]"
              aria-label={t("webmail_next.back_to_list")}
              title={t("webmail_next.back_to_list")}
            >
              <ArrowLeft className="w-4 h-4" />
            </Button>
          )}
          <Button
            data-testid="reading-reply-button"
            type="button"
            variant="ghost"
            size="sm"
            onClick={() => onReply?.(message)}
            className="h-auto flex items-center gap-1.5 px-3 py-1.5 rounded-md text-xs font-medium text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)] transition-colors"
          >
            <Reply className="w-4 h-4" />
            <span>{t("webmail_next.reply")}</span>
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="sm"
            onClick={() => onReplyAll?.(message)}
            className="h-auto flex items-center gap-1.5 px-3 py-1.5 rounded-md text-xs font-medium text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)] transition-colors"
          >
            <ReplyAll className="w-4 h-4" />
            <span>{t("webmail_next.reply_all")}</span>
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="sm"
            onClick={() => onForward?.(message)}
            className="h-auto flex items-center gap-1.5 px-3 py-1.5 rounded-md text-xs font-medium text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)] transition-colors"
          >
            <Forward className="w-4 h-4" />
            <span>{t("webmail_next.forward")}</span>
          </Button>
          {onCreateRuleFromMessage && (
            <Button
              type="button"
              variant="ghost"
              size="sm"
              data-testid="reading-create-rule-button"
              onClick={() => onCreateRuleFromMessage(message)}
              className="h-auto flex items-center gap-1.5 px-2.5 py-1.5 rounded-md text-xs font-medium text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)] transition-colors"
            >
              <Filter className="w-3.5 h-3.5" />
              <span>{t("webmail_next.create_rule", "Create rule")}</span>
            </Button>
          )}
          <Button
            type="button"
            variant="ghost"
            size="sm"
            data-testid="reading-create-task-button"
            onClick={() => {
              const params = new URLSearchParams();
              params.set(
                "from_subject",
                message.subject || t("page.webmail.no_subject", "(No Subject)"),
              );
              params.set("from_folder", folderEnc);
              params.set("from_uid", String(message.uid));
              const url = `/workspace/tasks?${params.toString()}`;
              if (navContext?.navigator) {
                navContext.navigator.push(url);
              } else {
                window.location.assign(url);
              }
            }}
            className="h-auto flex items-center gap-1.5 px-2.5 py-1.5 rounded-md text-xs font-medium text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)] transition-colors"
          >
            <CheckSquare className="w-3.5 h-3.5" />
            <span>{t("workspace.tasks.action.create_from_mail")}</span>
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="sm"
            data-testid="reading-create-event-button"
            onClick={() => {
              const params = new URLSearchParams({ new: "1" });
              if (message.subject) {
                params.set("title", message.subject);
              }
              const url = `/workspace/calendar?${params.toString()}`;
              if (navContext?.navigator) {
                navContext.navigator.push(url);
              } else {
                window.location.assign(url);
              }
            }}
            className="h-auto flex items-center gap-1.5 px-2.5 py-1.5 rounded-md text-xs font-medium text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)] transition-colors"
          >
            <Calendar className="w-3.5 h-3.5" />
            <span>{t("webmail_next.create_event_from_mail")}</span>
          </Button>
          {messageToolbarSlot}
        </div>

        <div className="flex items-center gap-1.5 relative">
          {onArchive && (
            <Button
              type="button"
              variant="ghost"
              size="icon"
              data-testid="reading-archive-button"
              onClick={() => onArchive(message.uid, folderEnc)}
              className="h-7 w-7 p-1.5 rounded text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)] transition-colors"
              aria-label={t("webmail_next.archive", "Archive")}
              title={t("webmail_next.archive", "Archive")}
            >
              <Archive className="w-4 h-4" />
            </Button>
          )}
          {onMoveToFolder && folders.length > 0 && (
            <div className="relative" ref={moveMenuRef}>
              <button
                ref={moveButtonRef}
                type="button"
                data-testid="reading-move-button"
                onClick={() => {
                  setMoveMenuOpen((o) => !o);
                  setLabelMenuOpen(false);
                  setSnoozeMenuOpen(false);
                }}
                className="p-1.5 rounded text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)] transition-colors"
                aria-label={t("webmail_next.move_to", "Move to")}
                title={t("webmail_next.move_to", "Move to")}
              >
                <FolderInput className="w-4 h-4" />
              </button>
              {moveMenuOpen && (
                <div
                  data-testid="reading-move-menu"
                  className="absolute right-0 top-9 z-30 w-48 max-h-60 overflow-y-auto rounded-lg border border-[var(--vellum-border)] bg-[var(--vellum-surface)] shadow-xl py-1"
                >
                  {folders
                    .filter((f) => f.name_enc !== folderEnc)
                    .map((f) => (
                      <Button
                        key={f.name_enc}
                        type="button"
                        variant="ghost"
                        onClick={() => {
                          setMoveMenuOpen(false);
                          onMoveToFolder(message.uid, f.name_enc, folderEnc);
                        }}
                        className="w-full h-auto rounded-none justify-start font-normal text-left px-3 py-1.5 text-xs text-[var(--vellum-ink)] hover:bg-[var(--vellum-surface-muted)] truncate"
                      >
                        {f.name}
                      </Button>
                    ))}
                </div>
              )}
            </div>
          )}
          {onMarkUnread && (
            <Button
              type="button"
              variant="ghost"
              size="icon"
              data-testid="reading-mark-unread-button"
              onClick={() => onMarkUnread(message.uid, folderEnc)}
              className="h-7 w-7 p-1.5 rounded text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)] transition-colors"
              aria-label={t("webmail_next.mark_unread", "Mark as unread")}
              title={t("webmail_next.mark_unread", "Mark as unread")}
            >
              <Mail className="w-4 h-4" />
            </Button>
          )}
          {onReportSpam && (
            <Button
              type="button"
              variant="ghost"
              size="icon"
              data-testid="reading-spam-button"
              onClick={() => onReportSpam(message.uid, folderEnc)}
              className="h-7 w-7 p-1.5 rounded text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-danger-strong)] hover:bg-[var(--vellum-row-hover)] transition-colors"
              aria-label={t("webmail_next.report_spam", "Report spam")}
              title={t("webmail_next.report_spam", "Report spam")}
            >
              <OctagonAlert className="w-4 h-4" />
            </Button>
          )}
          <Button
            type="button"
            variant="ghost"
            size="icon"
            data-testid="reading-print-button"
            onClick={() => window.print()}
            className="hidden sm:inline-flex h-7 w-7 p-1.5 rounded text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)] transition-colors"
            aria-label={t("webmail_next.print", "Print")}
            title={t("webmail_next.print", "Print")}
          >
            <Printer className="w-4 h-4" />
          </Button>
          {labels.length > 0 && onToggleLabel && (
            <div className="relative" ref={labelMenuRef}>
              <button
                ref={labelButtonRef}
                type="button"
                data-testid="reading-labels-button"
                onClick={() => {
                  setLabelMenuOpen((o) => !o);
                  setSnoozeMenuOpen(false);
                  setMoveMenuOpen(false);
                }}
                className="p-1.5 rounded text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)] transition-colors"
                aria-label={t("webmail_next.labels_title", "Labels")}
                title={t("webmail_next.labels_title", "Labels")}
              >
                <Tag className="w-4 h-4" />
              </button>
              {labelMenuOpen && (
                <div
                  data-testid="reading-labels-menu"
                  className="absolute right-0 top-9 z-30 w-44 rounded-lg border border-[var(--vellum-border)] bg-[var(--vellum-surface)] shadow-xl py-1"
                >
                  {labels.map((lbl) => {
                    const active = (message.flags || []).includes(lbl.keyword);
                    return (
                      <Button
                        key={lbl.id}
                        type="button"
                        variant="ghost"
                        onClick={() => {
                          onToggleLabel(
                            message.uid,
                            lbl.keyword,
                            active,
                            folderEnc,
                          );
                          setLabelMenuOpen(false);
                        }}
                        className="w-full h-auto rounded-none font-normal px-3 py-1.5 text-xs flex items-center justify-between gap-2 text-[var(--vellum-ink)] hover:bg-[var(--vellum-surface-muted)]"
                      >
                        <span className="flex items-center gap-2 min-w-0">
                          <span
                            className={`w-2 h-2 rounded-full shrink-0 vellum-label-dot-${lbl.color_idx % 8}`}
                          />
                          <span className="truncate">{lbl.name}</span>
                        </span>
                        {active && <Check className="w-3.5 h-3.5 shrink-0" />}
                      </Button>
                    );
                  })}
                </div>
              )}
            </div>
          )}
          {onSnooze && (
            <div className="relative" ref={snoozeMenuRef}>
              <button
                ref={snoozeButtonRef}
                type="button"
                data-testid="reading-snooze-button"
                onClick={() => {
                  setSnoozeMenuOpen((o) => !o);
                  setLabelMenuOpen(false);
                  setMoveMenuOpen(false);
                }}
                className="p-1.5 rounded text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)] transition-colors"
                aria-label={t("webmail_next.snooze", "Snooze")}
                title={t("webmail_next.snooze", "Snooze")}
              >
                <AlarmClock className="w-4 h-4" />
              </button>
              {snoozeMenuOpen && (
                <div
                  data-testid="reading-snooze-menu"
                  className="absolute right-0 top-9 z-30 w-56 rounded-lg border border-[var(--vellum-border)] bg-[var(--vellum-surface)] shadow-xl py-1 text-xs"
                >
                  {[
                    {
                      label: t(
                        "webmail_next.snooze_later_today",
                        "Later today (+3h)",
                      ),
                      at: () => new Date(Date.now() + 3 * 3600 * 1000),
                    },
                    {
                      label: t(
                        "webmail_next.snooze_tomorrow",
                        "Tomorrow 09:00",
                      ),
                      at: () => {
                        const d = new Date();
                        d.setDate(d.getDate() + 1);
                        d.setHours(9, 0, 0, 0);
                        return d;
                      },
                    },
                    {
                      label: t(
                        "webmail_next.snooze_next_week",
                        "Next Monday 09:00",
                      ),
                      at: () => {
                        const d = new Date();
                        const delta = (8 - d.getDay()) % 7 || 7;
                        d.setDate(d.getDate() + delta);
                        d.setHours(9, 0, 0, 0);
                        return d;
                      },
                    },
                  ].map((opt) => (
                    <Button
                      key={opt.label}
                      type="button"
                      variant="ghost"
                      onClick={() => {
                        setSnoozeMenuOpen(false);
                        onSnooze(
                          message.uid,
                          opt.at().toISOString(),
                          folderEnc,
                        );
                      }}
                      className="w-full h-auto rounded-none justify-start font-normal text-left px-3 py-1.5 text-xs text-[var(--vellum-ink)] hover:bg-[var(--vellum-surface-muted)]"
                    >
                      {opt.label}
                    </Button>
                  ))}
                  <div className="mt-1 pt-1.5 px-2.5 pb-1.5 border-t border-[var(--vellum-border)] space-y-1.5">
                    <div className="text-[11px] font-medium text-[var(--vellum-ink-secondary)]">
                      {t(
                        "webmail_next.snooze_pick_datetime",
                        "Pick date & time",
                      )}
                    </div>
                    <Input
                      type="datetime-local"
                      data-testid="reading-snooze-custom-input"
                      min={new Date(Date.now() + 60_000)
                        .toISOString()
                        .slice(0, 16)}
                      value={customSnoozeAt}
                      onChange={(e) => setCustomSnoozeAt(e.target.value)}
                      className="w-full h-auto px-2 py-1 text-xs rounded border-[var(--vellum-border)] bg-[var(--vellum-surface)] text-[var(--vellum-ink)] shadow-none"
                    />
                    <Button
                      type="button"
                      size="sm"
                      data-testid="reading-snooze-custom-apply"
                      disabled={!customSnoozeAt}
                      onClick={() => {
                        if (!customSnoozeAt) return;
                        const parsed = new Date(customSnoozeAt);
                        if (Number.isNaN(parsed.getTime())) return;
                        setSnoozeMenuOpen(false);
                        setCustomSnoozeAt("");
                        onSnooze(message.uid, parsed.toISOString(), folderEnc);
                      }}
                      className="w-full h-auto px-2 py-1 rounded bg-[var(--vellum-cta)] hover:bg-[var(--vellum-cta-hover)] text-[var(--vellum-cta-foreground)] text-xs font-medium disabled:opacity-50"
                    >
                      {t("webmail_next.snooze_confirm", "Snooze")}
                    </Button>
                  </div>
                </div>
              )}
            </div>
          )}
          {message.html && onToggleMailPaperLight && (
            <Button
              data-testid="toggle-mail-paper-light"
              type="button"
              variant="ghost"
              size="sm"
              onClick={onToggleMailPaperLight}
              className="h-auto flex items-center gap-1 px-2 py-1 rounded text-xs font-normal text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)] transition-colors"
              title={
                mailPaperLight
                  ? t(
                      "webmail_next.mail_paper_follow_dark",
                      "Follow theme surface",
                    )
                  : t(
                      "webmail_next.mail_paper_light_guard",
                      "Original light paper",
                    )
              }
            >
              {mailPaperLight ? (
                <Sun className="w-3.5 h-3.5" />
              ) : (
                <Moon className="w-3.5 h-3.5" />
              )}
              <span>
                {mailPaperLight
                  ? t("webmail_next.mail_paper_light_short", "Light paper")
                  : t("webmail_next.mail_paper_dark_short", "Dark surface")}
              </span>
            </Button>
          )}
          <Button
            type="button"
            variant="ghost"
            size="icon"
            onClick={() => onToggleStar?.(message.uid)}
            className={`h-7 w-7 p-1.5 rounded hover:bg-[var(--vellum-row-hover)] transition-colors ${
              isStarred
                ? "text-[var(--vellum-star)]"
                : "text-[var(--vellum-ink-secondary)]"
            }`}
            aria-label={t("webmail_next.star")}
            title={t("webmail_next.star")}
          >
            <Star
              className={`w-4 h-4 ${isStarred ? "fill-[var(--vellum-star)]" : ""}`}
            />
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="icon"
            onClick={() => onDelete?.(message.uid)}
            className="h-7 w-7 p-1.5 rounded text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-danger-strong)] hover:bg-[var(--vellum-row-hover)] transition-colors"
            aria-label={t("webmail_next.delete")}
            title={t("webmail_next.delete")}
          >
            <Trash2 className="w-4 h-4" />
          </Button>
          {hasReadingSidebar && (
            <Button
              data-testid="reading-plugin-sidebar-toggle"
              type="button"
              variant="ghost"
              size="icon"
              onClick={() => setPluginSidebarOpen((prev) => !prev)}
              aria-expanded={pluginSidebarOpen}
              aria-label={t("webmail_next.plugin_sidebar_toggle")}
              title={t("webmail_next.plugin_sidebar_toggle")}
              className="hidden lg:inline-flex h-7 w-7 p-1.5 rounded text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)] transition-colors"
            >
              <PanelRight className="w-4 h-4" />
            </Button>
          )}
          {onBack && (
            <Button
              data-testid="reading-close-button"
              type="button"
              variant="ghost"
              size="icon"
              onClick={onBack}
              className="hidden md:inline-flex h-7 w-7 p-1.5 rounded text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)] transition-colors"
              aria-label={t("webmail_next.close_reading_pane")}
              title={t("webmail_next.close_reading_pane")}
            >
              <X className="w-4 h-4" />
            </Button>
          )}
        </div>
      </div>

      {/* 2. Message Detail Content — full width like Gmail/Outlook; the
          readable-measure cap applies to plain-text paragraphs only, never
          to the body container itself. */}
      <div className="px-3 sm:px-6 py-3 sm:py-4 w-full space-y-4">
        {/* Subject & Security */}
        <div>
          <h1 className="text-lg font-semibold tracking-tight text-[var(--vellum-ink)] break-words">
            {message.subject || t("webmail_next.no_subject", "(No subject)")}
          </h1>
          {labels.some((lbl) =>
            (message.flags || []).includes(lbl.keyword),
          ) && (
            <div className="flex flex-wrap gap-1.5 mt-2">
              {labels
                .filter((lbl) => (message.flags || []).includes(lbl.keyword))
                .map((lbl) => (
                  <span
                    key={lbl.id}
                    className={`px-2 py-0.5 rounded-full text-xs font-medium vellum-label-chip-${lbl.color_idx % 8}`}
                  >
                    {lbl.name}
                  </span>
                ))}
            </div>
          )}
          {message.list_unsubscribe &&
            (message.list_unsubscribe.url ||
              message.list_unsubscribe.mailto) && (
              <div
                data-testid="list-unsubscribe-banner"
                className="mt-2.5 px-3 py-2 rounded-lg border border-[var(--vellum-border)] bg-[var(--vellum-surface-muted)] flex items-center justify-between gap-2 text-xs"
              >
                <span className="flex items-center gap-2 text-[var(--vellum-ink-secondary)]">
                  <BellOff className="w-3.5 h-3.5 shrink-0" />
                  <span>
                    {unsubscribedDone
                      ? t(
                          "webmail_next.unsubscribed_done",
                          "Unsubscribe request sent.",
                        )
                      : t(
                          "webmail_next.unsubscribe_hint",
                          "This message is from a mailing list.",
                        )}
                  </span>
                </span>
                {!unsubscribedDone &&
                  (message.list_unsubscribe.url ||
                    message.list_unsubscribe.mailto) && (
                    <Button
                      type="button"
                      variant="outline"
                      size="sm"
                      disabled={unsubscribing}
                      onClick={() => {
                        const targetUrl = message.list_unsubscribe?.url;
                        const targetMailto = message.list_unsubscribe?.mailto;
                        if (targetUrl) {
                          setUnsubscribing(true);
                          void unsubscribeMessage(targetUrl)
                            .then(() => setUnsubscribedDone(true))
                            .catch(() => {
                              window.open(targetUrl, "_blank", "noopener");
                            })
                            .finally(() => setUnsubscribing(false));
                        } else if (targetMailto) {
                          const href = targetMailto.startsWith("mailto:")
                            ? targetMailto
                            : `mailto:${targetMailto}`;
                          window.open(href, "_blank", "noopener");
                          setUnsubscribedDone(true);
                        }
                      }}
                      className="h-auto px-2.5 py-1 rounded border-[var(--vellum-border-strong)] bg-[var(--vellum-surface)] text-xs font-medium text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)] disabled:opacity-50"
                    >
                      {t("webmail_next.unsubscribe_btn", "Unsubscribe")}
                    </Button>
                  )}
              </div>
            )}
          <div className="flex items-start justify-between gap-3 mt-3 pt-3 border-t border-[var(--vellum-border)]">
            <div className="flex min-w-0 flex-1 items-start gap-3">
              <div className="w-9 h-9 mt-0.5 rounded-full bg-[var(--vellum-surface-muted)] text-[var(--vellum-ink-secondary)] font-bold text-sm flex items-center justify-center shrink-0">
                {avatarInitial(senderName, senderEmail)}
              </div>
              <div className="min-w-0 flex-1 space-y-1">
                <div className="flex flex-wrap items-baseline gap-x-1.5 gap-y-0.5">
                  <span className="text-xs font-semibold text-[var(--vellum-ink)]">
                    {senderName}
                  </span>
                  <span className="break-all text-xs text-[var(--vellum-ink-secondary)]">
                    &lt;{senderEmail}&gt;
                  </span>
                </div>
                <div className="text-xs text-[var(--vellum-ink-secondary)]">
                  {message.to && message.to.length > 0
                    ? t("webmail_next.to_recipients", {
                        recipients: message.to
                          .map((recipient) => recipient.name || recipient.email)
                          .join(", "),
                      })
                    : t("webmail_next.to_me")}
                </div>
                {message.cc && message.cc.length > 0 && (
                  <div
                    data-testid="reading-cc-recipients"
                    className="text-xs text-[var(--vellum-ink-secondary)]"
                  >
                    {t("webmail_next.cc_recipients", {
                      defaultValue: "Cc: {{recipients}}",
                      recipients: message.cc
                        .map((recipient) => recipient.name || recipient.email)
                        .join(", "),
                    })}
                  </div>
                )}
                <div className="flex flex-wrap items-center gap-2 pt-0.5">
                  {securityDetails}
                  {/* On-demand phishing/safety check entry: shown when AI assistant capability phishing check is enabled */}
                  {aiCaps.canPhishingCheck && (
                    <Button
                      data-testid="btn-security-check"
                      type="button"
                      variant="ghost"
                      size="sm"
                      onClick={() => void handleRunSecurityCheck()}
                      disabled={isRunningSecurityCheck}
                      className="h-auto flex items-center gap-1 px-1.5 py-0.5 rounded text-xs font-normal text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)] hover:bg-[var(--vellum-border)] transition-colors disabled:opacity-50 select-none"
                      title={t("page.webmail.ai_quick_security")}
                      aria-label={t("page.webmail.ai_quick_security")}
                    >
                      {isRunningSecurityCheck ? (
                        <Loader2 className="w-3.5 h-3.5 animate-spin" />
                      ) : (
                        <ShieldCheck className="w-3.5 h-3.5" />
                      )}
                      <span className="hidden sm:inline">
                        {t("page.webmail.ai_quick_security")}
                      </span>
                    </Button>
                  )}
                  {securityCheckNote && (
                    <span
                      role="status"
                      data-testid="security-check-note"
                      className="text-xs text-[var(--vellum-ink-secondary)]"
                    >
                      {securityCheckNote}
                    </span>
                  )}
                  {contactAdded ? (
                    <Button
                      data-testid="btn-contact-saved-pill"
                      type="button"
                      variant="outline"
                      size="sm"
                      onClick={() => navigateToContacts(senderEmail)}
                      className="h-auto flex items-center gap-1 px-2 py-0.5 rounded-full text-xs font-normal border-[var(--vellum-success-border)] text-[var(--vellum-success-text)] bg-[var(--vellum-success-fill)] hover:bg-[var(--vellum-success-fill)] hover:text-[var(--vellum-success-text)] hover:brightness-95 transition-colors"
                      aria-label={t("webmail_next.contacts_already_saved")}
                      title={t("webmail_next.contacts_already_saved")}
                    >
                      <Check className="w-3 h-3" />
                      <span>{t("webmail_next.contacts_already_saved")}</span>
                    </Button>
                  ) : (
                    <Button
                      data-testid="btn-add-contact"
                      type="button"
                      variant="ghost"
                      size="sm"
                      onClick={handleAddContact}
                      disabled={!senderEmail || isAddingContact}
                      className="h-auto flex items-center gap-1 px-1.5 py-0.5 rounded text-xs font-normal text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)] hover:bg-[var(--vellum-border)] transition-colors disabled:opacity-50"
                      aria-label={t("webmail_next.add_contact")}
                      title={t("webmail_next.add_contact")}
                    >
                      <UserPlus className="w-3 h-3" />
                      <span>{t("webmail_next.add_contact")}</span>
                    </Button>
                  )}
                  {contactError && (
                    <span
                      role="alert"
                      data-testid="contact-save-error"
                      className="text-xs text-[var(--vellum-danger-text)]"
                    >
                      {contactError}
                    </span>
                  )}
                </div>
              </div>
            </div>

            {messageDates}
          </div>
        </div>

        {partialThreadNotice}
        {threadSummaryState === "error" && (
          <WebmailThreadSummaryBar
            earlierCount={0}
            state="error"
            step={THREAD_LOAD_STEP}
            onLoadEarlier={() => {}}
            onRetry={() => onRetryThreadSummary?.()}
          />
        )}

        {bodySlot}
        {inlineReplySlot}
      </div>
      </div>
      {readingPluginSidebar}

      {contactToastVisible && (
        <div
          data-testid="contact-saved-toast"
          role="status"
          className="fixed bottom-4 right-4 z-50 px-3.5 py-2.5 rounded-lg border border-[var(--vellum-border)] bg-[var(--vellum-surface)] shadow-lg flex items-center gap-3 text-xs text-[var(--vellum-ink)]"
        >
          <Check className="w-4 h-4 text-[var(--vellum-success-text)] shrink-0" />
          <span>{t("webmail_next.contacts_saved_edit")}</span>
          <Button
            type="button"
            variant="link"
            size="sm"
            data-testid="contact-saved-toast-link"
            onClick={() => navigateToContacts(senderEmail)}
            className="h-auto p-0 text-xs font-semibold text-[var(--vellum-ai-accent-strong)] hover:underline"
          >
            {t("contacts.title")}
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="icon"
            onClick={() => setContactToastVisible(false)}
            aria-label={t("action.close")}
            className="h-5 w-5 p-0.5 rounded text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)]"
          >
            <X className="w-3.5 h-3.5" />
          </Button>
        </div>
      )}

      {showUnconfiguredModal && (
        <div
          data-testid="ai-unconfigured-modal"
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/40 p-4"
        >
          <div className="bg-[var(--vellum-surface)] rounded-xl shadow-xl max-w-sm w-full p-5 space-y-4 border border-[var(--vellum-border)]">
            <div className="text-sm font-semibold text-[var(--vellum-ink)]">
              {t("page.webmail.ai_settings_title")}
            </div>
            <p className="text-xs text-[var(--vellum-ink-secondary)] leading-relaxed">
              {t("webmail_next.ai_unconfigured_prompt")}
            </p>
            <div className="flex justify-end gap-2 pt-2">
              <Button
                type="button"
                variant="ghost"
                size="sm"
                onClick={() => setShowUnconfiguredModal(false)}
                className="h-auto px-3 py-1.5 text-xs text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-row-hover)] rounded-md font-medium"
              >
                {t("page.webmail.ai_cancel")}
              </Button>
              <Button
                type="button"
                size="sm"
                onClick={() => {
                  setShowUnconfiguredModal(false);
                  onOpenAISettings?.();
                }}
                className="h-auto px-3 py-1.5 text-xs bg-[var(--vellum-cta)] hover:bg-[var(--vellum-cta-hover)] text-[var(--vellum-cta-foreground)] rounded-md font-semibold"
              >
                {t("webmail_next.ai_go_to_settings")}
              </Button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
