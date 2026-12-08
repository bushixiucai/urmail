import {
  lazy,
  Suspense,
  useState,
  useEffect,
  useMemo,
  useCallback,
  useRef,
  useSyncExternalStore,
} from "react";
import {
  useLocation,
  useNavigate,
  useSearchParams as useRouterSearchParams,
} from "react-router-dom";
import {
  type InfiniteData,
  useInfiniteQuery,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import i18n from "i18next";
import { Palmtree, Pencil } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { toast } from "@/components/ui/toast";
import { WebmailHeader } from "./components/webmail-header";
import {
  BrandAppearance,
  usePublicBrand,
} from "@/components/brand/public-brand";
import { formatFullDate } from "./lib/format-list-date";
import { classifyMailSourceFolder } from "./lib/mail-source-display";
import { WebmailNavigationRail } from "./components/webmail-navigation-rail";
import {
  useMailboxBulkActions,
  type BatchTarget,
  type BulkAction,
} from "./hooks/use-mailbox-bulk-actions";
import {
  WebmailMessageList,
  ExternalMailListView,
  type UnifiedOrExternalItem,
  type UnifiedFilterChip,
} from "./components/webmail-message-list";
import { useActiveWebmailExtensions } from "./extensions/registry";
import { PluginSlotHost } from "./extensions/plugin-slot-host";
import {
  PluginConsentDialog,
  extractPluginConsentRequired,
  type PluginConsentRequest,
} from "@/features/workspace/apps/plugin-consent-dialog";
import { useWorkspaceTheme } from "@/features/workspace/workspace-shell";
import { workspaceKeys } from "@/lib/query/workspace-keys";
import { useWebmailMailSources } from "./extensions/use-mail-sources";
import { UNIFIED_INBOX_VIEW, parseSourceFolderKey } from "./extensions/types";
import { WebmailReadingPane } from "./components/webmail-reading-pane";
const WebmailComposeDock = lazy(() =>
  import("./components/webmail-compose-dock").then((m) => ({
    default: m.WebmailComposeDock,
  })),
);
import { WebmailShortcutHelp } from "./components/webmail-shortcut-help";
import { WebmailMoveNotice } from "./components/webmail-move-notice";
import { useMailboxShortcuts } from "./hooks/use-mailbox-shortcuts";
import { useThreadMembers } from "./hooks/use-thread-members";
import {
  threadMemberKey,
  type ThreadMembersResponse,
} from "./lib/thread-members-api";
import { resolveStackMember } from "./lib/thread-relay";
import type { ThreadSummaryState } from "./components/webmail-thread-summary-bar";
import type { SelectionApi } from "./components/webmail-message-list";
import {
  moveToSpecialFolder,
  moveUndoFromResponse,
  type MoveUndo,
} from "./lib/move-mail";
import {
  isTrashMailbox,
  resolveSpecialFolder,
  SCHEDULED_VIEW,
  SNOOZED_VIEW,
} from "./lib/special-folders";
import {
  decodeFolderName,
  getFolderDisplayName,
  mailboxKey,
  sameMailbox,
} from "./lib/folder-names";
import type { ShortcutAction } from "./lib/mailbox-shortcuts";
import type { SettingsTab } from "./components/settings/webmail-settings-drawer";
const WebmailSettingsDrawer = lazy(() =>
  import("./components/settings/webmail-settings-drawer").then((m) => ({
    default: m.WebmailSettingsDrawer,
  })),
);
import { REMOTE_IMAGES_PREFERENCE_CHANGED_EVENT } from "./components/settings/remote-images-section";
import type { AdvancedSearchParams } from "./components/search/webmail-advanced-search-popover";
import { WebmailSearchFilterChips } from "./components/search/webmail-search-filter-chips";
import { WebmailCalendarWorkspace } from "./components/calendar/webmail-calendar-workspace";
const WebmailContactsWorkspace = lazy(() =>
  import("./components/contacts/webmail-contacts-workspace").then((m) => ({
    default: m.WebmailContactsWorkspace,
  })),
);
import { WebmailErrorBoundary } from "./components/webmail-error-boundary";
import {
  WebmailAppRail,
  type AppSuiteModule,
} from "./components/webmail-app-rail";
import { WebmailReauthModal } from "./components/webmail-reauth-modal";
import type { InlineReplyDraftTransfer } from "./components/webmail-inline-reply";
const WebmailInlineReply = lazy(() =>
  import("./components/webmail-inline-reply").then((m) => ({
    default: m.WebmailInlineReply,
  })),
);
import { WebmailCommandPalette } from "./components/search/webmail-command-palette";
import {
  useWebmailPreferences,
  type UserAppearanceSyncPayload,
} from "./use-webmail-preferences";
import { useIsMobileViewport } from "./hooks/use-is-mobile-viewport";
import { clearStoredDraftForUids } from "./hooks/use-debounced-draft";
import {
  listFolders,
  listMessages,
  crossFolderSearch,
  getMessage,
  fetchAttachmentAsOutgoing,
  flagMessages,
  deleteMessages,
  moveMessages,
  mailboxTransfer,
  createMailboxFolder,
  renameMailboxFolder,
  deleteMailboxFolder,
  getMailboxQuota,
  hasMailboxSession,
  deleteMailboxSession,
  clearMailboxSession,
  getExpiredMailboxSession,
  subscribeMailboxSession,
  MAX_SEND_ATTACHMENT_BYTES,
  MAX_SEND_ATTACHMENTS,
  assertAttachmentTotal,
  MAX_SEND_TOTAL_ATTACHMENT_BYTES,
  listScheduledSends,
  cancelScheduledSend,
  rescheduleScheduledSend,
  listMailboxLabels,
  createMailboxLabel,
  updateMailboxLabel,
  deleteMailboxLabel,
  listMailboxSnoozes,
  createMailboxSnooze,
  cancelMailboxSnooze,
  getMailboxAddress,
  getMailboxRules,
  saveMailboxRules,
  getMailboxSettings,
  listMailboxIdentities,
  type AttachmentMeta,
  type MailboxFolder,
  type MailboxSettingsView,
  type MessageDetail,
  type MessageSummary,
  type MailboxListResponse,
  type MailboxRulesView,
  type MailboxSortKey,
  type OutgoingAttachment,
} from "@/features/webmail/mailbox-api";
import type {
  RowContextMenuActionHandlers,
  ContextMenuFolder,
} from "./components/webmail-row-context-menu";
import { ApiRequestError } from "@/lib/api/client";
import type {
  ThemeBootstrapIdentity,
  ThemeBootstrapOptions,
  ThemeUserChoice,
} from "./theme-tokens";
import "./theme-vellum.css";

interface WebmailNextWorkbenchProps {
  embeddedInWorkspace?: boolean;
  initialFolder?: string;
  initialModule?: AppSuiteModule;
  initialSettingsTab?: SettingsTab;
  initialOpenGuides?: boolean;
  themeOptions?: ThemeBootstrapOptions;
  themeIdentity?: ThemeBootstrapIdentity;
  userChoice?: ThemeUserChoice;
  userPreferences?: UserAppearanceSyncPayload;
  reloadThemeBootstrap?: () => void;
}

// Pure search query builder aligned with backend grammar (internal/webmail/search.go).
// Supported tokens: from:, to:, subject:, body:, text:, has:attachment, filename:, label:, since:, before:
export function buildSearchQuery(
  searchQuery: string,
  searchParams: AdvancedSearchParams,
): string {
  const parts: string[] = [];
  const field = (key: string, input?: string) => {
    const value = input?.trim();
    if (value)
      parts.push(
        key + ":" + (/["\s\\]/.test(value) ? JSON.stringify(value) : value),
      );
  };

  if (searchQuery.trim()) parts.push(searchQuery.trim());
  field("from", searchParams.from);
  field("to", searchParams.to);
  field("subject", searchParams.subject);
  field("body", searchParams.body);
  if (searchParams.undated) parts.push("is:undated");
  if (searchParams.isUnread) parts.push("is:unread");
  if (searchParams.isFlagged) parts.push("is:flagged");
  field("label", searchParams.label);
  if (searchParams.hasAttachment) {
    parts.push("has:attachment");
  }
  field("filename", searchParams.filenameExt);
  const localDate = (value: Date) =>
    [
      value.getFullYear(),
      String(value.getMonth() + 1).padStart(2, "0"),
      String(value.getDate()).padStart(2, "0"),
    ].join("-");
  if (
    searchParams.dateRange &&
    ["7d", "30d", "1y"].includes(searchParams.dateRange)
  ) {
    const start = new Date();
    if (searchParams.dateRange === "1y")
      start.setFullYear(start.getFullYear() - 1);
    else
      start.setDate(
        start.getDate() - (searchParams.dateRange === "7d" ? 6 : 29),
      );
    parts.push(`since:${localDate(start)}`);
  } else if (searchParams.dateRange === "custom") {
    if (searchParams.dateFrom) parts.push(`since:${searchParams.dateFrom}`);
    if (searchParams.dateTo) {
      // The date picker includes the selected final day. IMAP BEFORE excludes it.
      const end = new Date(searchParams.dateTo + "T12:00:00");
      if (Number.isFinite(end.getTime())) {
        end.setDate(end.getDate() + 1);
        parts.push(`before:${localDate(end)}`);
      }
    }
  }
  return parts.join(" ");
}

function conversationCatchupDelay(error: unknown) {
  return error instanceof ApiRequestError &&
    error.status === 409 &&
    error.code === "FOLDER_CONFLICT"
    ? error.retryAfterMs
    : undefined;
}

function folderAccessLost(error: unknown) {
  return (
    error instanceof ApiRequestError &&
    (error.status === 403 ||
      (error.status === 404 && error.code === "MESSAGE_NOT_FOUND"))
  );
}

export function WebmailNextWorkbench({
  embeddedInWorkspace = false,
  initialFolder = "INBOX",
  initialModule = "mail",
  initialSettingsTab,
  initialOpenGuides = false,
  themeOptions,
  themeIdentity,
  userChoice,
  userPreferences,
  reloadThemeBootstrap,
}: WebmailNextWorkbenchProps) {
  const { t } = useTranslation();
  const [isRailCollapsed, setIsRailCollapsed] = useState(false);
  const [routeParams, setRouteParams] = useRouterSearchParams();
  const activeFolder = routeParams.get("folder") ?? initialFolder;
  const setActiveFolder = useCallback(
    (folder: string) => {
      if (folder === activeFolder) return;
      setRouteParams((current) => {
        const next = new URLSearchParams(current);
        next.set("folder", folder);
        return next;
      });
    },
    [activeFolder, setRouteParams],
  );
  const initialSearchQuery = routeParams.get("q")?.trim() ?? "";
  const [searchDraft, setSearchDraft] = useState(initialSearchQuery);
  const [searchText, setSearchText] = useState(initialSearchQuery);
  const [debouncedText, setDebouncedText] = useState(initialSearchQuery);
  const [debouncedParams, setDebouncedParams] = useState<AdvancedSearchParams>(
    {},
  );
  const [searchPhase, setSearchPhase] = useState<"idle" | "pending" | "slow">(
    initialSearchQuery ? "pending" : "idle",
  );
  const [opened, setOpened] = useState<{
    scope: string;
    folder: string;
    uid: number;
    validity?: number;
    conversationAnchor?: {
      id: string;
      folder: string;
      uid: number;
      validity: number;
      revision?: number;
    };
  } | null>(null);
  const pendingComposeSource = useRef<AbortController | null>(null);
  const beginComposeSource = () => {
    pendingComposeSource.current?.abort();
    const controller = new AbortController();
    pendingComposeSource.current = controller;
    return controller.signal;
  };
  const clearReading = () => {
    pendingComposeSource.current?.abort();
    setOpened(null);
  };
  const selectedUid = opened?.scope === activeFolder ? opened.uid : null;
  const readingFolder = opened?.folder ?? activeFolder;
  useEffect(() => {
    setOpened((current) => (current?.scope === activeFolder ? current : null));
  }, [activeFolder]);
  const loadedUidsRef = useRef<number[]>([]);
  const [cursorUid, setCursorUid] = useState<number | null>(null);
  // Composite cursor identity: numeric uid is per-folder and cross-folder
  // results can hold the same uid from two boxes (QA sequence: j must be
  // able to walk past the first same-uid copy to reach later rows).
  const [cursorFolderEnc, setCursorFolderEnc] = useState<string | null>(null);
  // Cross-folder row without its own folder identity: unknown provenance.
  // Never infer the browsing box for it (gate/fallback/members).
  const [isHelpOpen, setIsHelpOpen] = useState(initialOpenGuides);
  const [moveNotice, setMoveNotice] = useState<string | null>(null);
  const [moveNoticeToken, setMoveNoticeToken] = useState(0);
  const [moveUndo, setMoveUndo] = useState<MoveUndo | null>(null);
  const moveTokenRef = useRef(0);
  const [sendNonce, setSendNonce] = useState(0);
  const [composeCc, setComposeCc] = useState<string[]>([]);
  const [composeBcc, setComposeBcc] = useState<string[]>([]);
  const [pendingPermanent, setPendingPermanent] = useState<{
    folder: string;
    validity: number;
    uids: number[];
  } | null>(null);
  const selectionRef = useRef<SelectionApi | null>(null);
  const clearMoveNotice = useCallback(() => {
    setMoveNotice(null);
    setMoveUndo(null);
    setPendingSuggestRule(null);
  }, []);

  // Search & Filter popover state
  const [isAdvancedSearchOpen, setIsAdvancedSearchOpen] = useState(false);
  const [searchParams, setSearchParams] = useState<AdvancedSearchParams>({});

  // Sorting state
  const [sortKey, setSortKey] = useState<MailboxSortKey>("date");
  const [sortOrder, setSortOrder] = useState<"asc" | "desc">("desc");

  // Compose dock state
  const [isComposeOpen, setIsComposeOpen] = useState(false);
  const [composeTo, setComposeTo] = useState<string[]>([]);
  const [composeSubject, setComposeSubject] = useState("");
  const [composeInReplyTo, setComposeInReplyTo] = useState<string | undefined>(
    undefined,
  );
  const [composeHtml, setComposeHtml] = useState("");
  const [composeText, setComposeText] = useState("");
  const [composeFrom, setComposeFrom] = useState<string>("");
  const [composeAttachments, setComposeAttachments] = useState<
    OutgoingAttachment[]
  >([]);
  const [composeUid, setComposeUid] = useState<number | undefined>(undefined);
  const [composeUidValidity, setComposeUidValidity] = useState<
    number | undefined
  >(undefined);
  const [composeKey, setComposeKey] = useState(0);

  // Suite module, session reauth, inline reply, command palette & minimized drafts
  const navigate = useNavigate();
  const location = useLocation();
  const moduleParam = routeParams.get("module");
  const activeModule =
    location.pathname.endsWith("/contacts") ||
    location.pathname.startsWith("/workspace/contacts")
      ? "contacts"
      : location.pathname.endsWith("/calendar") ||
          location.pathname.startsWith("/workspace/calendar")
        ? "calendar"
        : moduleParam === "contacts" || moduleParam === "calendar"
          ? moduleParam
          : initialModule;
  const setActiveModule = (mod: AppSuiteModule) => {
    if (mod === activeModule) return;
    clearReading();
    if (embeddedInWorkspace) {
      navigate(
        mod === "calendar"
          ? "/workspace/calendar"
          : mod === "contacts"
            ? "/workspace/contacts"
            : "/workspace/mail",
      );
      return;
    }
    const next = new URLSearchParams(routeParams);
    next.delete("module");
    next.delete("settings");
    next.delete("guides");
    next.set("folder", activeFolder);
    navigate({
      pathname: mod === "mail" ? "/webmail/inbox" : "/webmail/" + mod,
      search: next.toString(),
    });
  };
  useEffect(
    () => () => pendingComposeSource.current?.abort(),
    [activeFolder, activeModule],
  );
  const expiredSession = useSyncExternalStore(
    subscribeMailboxSession,
    getExpiredMailboxSession,
    () => null,
  );
  const [dismissedSession, setDismissedSession] =
    useState<typeof expiredSession>(null);
  const isReauthOpen = !!expiredSession && expiredSession !== dismissedSession;
  const workspaceTheme = useWorkspaceTheme();
  const aiPluginId =
    workspaceTheme?.capabilities?.["ai.assistant@1"]?.[0] || "";
  const [consentPrompt, setConsentPrompt] =
    useState<PluginConsentRequest | null>(null);
  const [consentRetry, setConsentRetry] = useState<
    (() => void | Promise<void>) | undefined
  >(undefined);
  const [isCommandPaletteOpen, setIsCommandPaletteOpen] = useState(false);
  const [inlineReply, setInlineReply] =
    useState<InlineReplyDraftTransfer | null>(null);
  const [minimizedDrafts, setMinimizedDrafts] = useState<
    Array<{
      id: string;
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
    }>
  >([]);

  const queryClient = useQueryClient();
  // Folder deep-link / share / back-navigation (REVIEW-UIUX-017).

  // Remote images dual authorization model:
  // 1. Account-level confirmed global preference
  // 2. Monotonic policy generation counter
  // 3. Explicit per-message manual consent (cleared on UID change)
  const [policyGeneration, setPolicyGeneration] = useState(1);
  // Composite (folder:uid) — the same numeric uid may be read from two
  // boxes in one thread; a bare-uid grant would leak across copies.
  const [manualAuthorizedKey, setManualAuthorizedKey] = useState<string | null>(
    null,
  );
  const currentReadKey =
    selectedUid === null ? null : `${readingFolder}:${selectedUid}`;

  // Origin of the last opened stack member that is not a loaded list row
  // (keeps the members query anchored; contract §1 any-member origin).
  const [stackOrigin, setStackOrigin] = useState<{
    uid: number;
    folder_enc: string;
    fromStack: boolean;
  } | null>(null);
  // Null until a successful preference event. The event value is applied
  // synchronously; a later settings GET may confirm it only for this generation.
  const [confirmedGlobalAllow, setConfirmedGlobalAllow] = useState<
    boolean | null
  >(null);
  const settingsGenerationRef = useRef(0);
  const policyGenerationRef = useRef(policyGeneration);
  const globalAllowedRef = useRef(false);
  policyGenerationRef.current = policyGeneration;

  // Settings drawer state
  const [isSettingsOpen, setIsSettingsOpen] = useState(
    Boolean(initialSettingsTab),
  );
  const [settingsTab, setSettingsTab] = useState<SettingsTab>(
    initialSettingsTab ?? "account",
  );
  const [pendingSuggestRule, setPendingSuggestRule] = useState<{
    sender: string;
    folder: string;
  } | null>(null);
  const [initialRuleDraft, setInitialRuleDraft] = useState<
    { from?: string; folder?: string } | undefined
  >(undefined);

  const openSettingsTab = useCallback(
    (tab: SettingsTab, ruleDraft?: { from?: string; folder?: string }) => {
      if (embeddedInWorkspace) {
        const qs = new URLSearchParams({ tab: String(tab) });
        if (ruleDraft?.from) qs.set("rule_from", ruleDraft.from);
        if (ruleDraft?.folder) qs.set("rule_folder", ruleDraft.folder);
        navigate(`/workspace/settings?${qs.toString()}`);
        return;
      }
      if (ruleDraft) {
        setInitialRuleDraft(ruleDraft);
      }
      setSettingsTab(tab);
      setIsSettingsOpen(true);
    },
    [embeddedInWorkspace, navigate],
  );

  const {
    density,
    setDensity,
    hasExplicitDensity,
    themeMode,
    setThemeMode,
    mailPaperLight,
    setMailPaperLight,
    desktopLayout,
    setDesktopLayout,
    listWidth,
    setListWidth,
    readMarkDelay,
    setReadMarkDelay,
    undoSendDelay,
    selectedThemeId,
    setSelectedThemeId,
  } = useWebmailPreferences({
    serverPreferences: userPreferences,
    colorModeLocked: themeOptions?.color_mode_locked,
    colorModeDefault: themeOptions?.color_mode_default,
  });

  const handleSelectTheme = useCallback(
    (themeId: string | null) => {
      void setSelectedThemeId(themeId).finally(() => {
        reloadThemeBootstrap?.();
      });
    },
    [setSelectedThemeId, reloadThemeBootstrap],
  );

  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") {
        e.preventDefault();
        setIsCommandPaletteOpen((o) => !o);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, []);

  const previouslyExpired = useRef(expiredSession);
  useEffect(() => {
    const recovered = previouslyExpired.current && !expiredSession;
    previouslyExpired.current = expiredSession;
    if (!recovered) return;
    // Cancel reads started under the old token before retrying active views.
    const reads = {
      predicate: (query: { queryKey: readonly unknown[] }) =>
        query.queryKey[0] === "webmail" ||
        query.queryKey[0] === "thread-members",
    };
    void queryClient
      .cancelQueries(reads)
      .then(() => queryClient.invalidateQueries(reads));
  }, [expiredSession, queryClient]);

  // B2-3：移动端且用户从未显式选过密度时，默认抬到 comfortable（行高
  // 52px 触控达标 ≥44px）；显式设置优先于视口默认，桌面端不受影响。
  const isMobileViewport = useIsMobileViewport();
  const [isCompactRailViewport, setIsCompactRailViewport] = useState(() => {
    if (typeof window === "undefined" || !window.matchMedia) return false;
    return window.matchMedia("(max-width: 1023px)").matches;
  });
  useEffect(() => {
    if (typeof window === "undefined" || !window.matchMedia) return;
    const media = window.matchMedia("(max-width: 1023px)");
    const apply = () => setIsCompactRailViewport(media.matches);
    apply();
    media.addEventListener("change", apply);
    return () => media.removeEventListener("change", apply);
  }, []);
  const effectiveDensity =
    isMobileViewport && !hasExplicitDensity ? "comfortable" : density;
  // B2-3: keep the <html> density class in sync with the effective density
  // (global CSS row heights in theme-vellum.css key off this class, and the
  // per-row Tailwind heights lose to it on specificity).
  useEffect(() => {
    const root = document.documentElement;
    root.classList.remove(
      "density-compact",
      "density-comfortable",
      "density-list_only",
    );
    root.classList.add(`density-${effectiveDensity}`);
  }, [effectiveDensity]);
  // B2-3：列表批量条激活时写信 FAB 上移让位（批量条 <md 固定底部）。
  const [bulkActive, setBulkActive] = useState(false);

  const mailboxScope = (getMailboxAddress() || "").toLowerCase();

  // 1a. Fetch mailbox settings for account preferences (allow_all_remote_images)
  const { data: mailboxSettings, refetch: refetchSettings } = useQuery({
    queryKey: ["webmail", "settings", mailboxScope],
    queryFn: async () => {
      const generation = settingsGenerationRef.current;
      const data = await getMailboxSettings();
      // An older GET must not replace a newer confirmed preference.
      if (generation !== settingsGenerationRef.current) {
        const cached = queryClient.getQueryData<MailboxSettingsView>([
          "webmail",
          "settings",
          mailboxScope,
        ]);
        if (cached) return cached;
      }
      return data;
    },
    staleTime: 60_000,
  });

  const persistedGlobalAllow =
    mailboxSettings?.preferences?.allow_all_remote_images === true;
  const isGlobalImagesAllowed =
    confirmedGlobalAllow !== null ? confirmedGlobalAllow : persistedGlobalAllow;
  globalAllowedRef.current = isGlobalImagesAllowed;

  const handleRemoteImagesPreferenceChanged = useCallback(
    (allowAll?: boolean) => {
      // PUT already succeeded. Revoke or grant before any settings refetch,
      // so a stale allow=true cache cannot keep authSource=global.
      const next = allowAll === true;
      settingsGenerationRef.current += 1;
      const generation = settingsGenerationRef.current;
      const nextPolicyGeneration = policyGenerationRef.current + 1;
      policyGenerationRef.current = nextPolicyGeneration;
      globalAllowedRef.current = next;
      setConfirmedGlobalAllow(next);
      setPolicyGeneration(nextPolicyGeneration);
      queryClient.setQueryData<MailboxSettingsView | undefined>(
        ["webmail", "settings", mailboxScope],
        (current) => {
          if (!current) return current;
          return {
            ...current,
            preferences: {
              ...(current.preferences ?? {}),
              allow_all_remote_images: next,
            },
          };
        },
      );
      if (!next) {
        queryClient.removeQueries({
          predicate: (query) => {
            const key = query.queryKey;
            return (
              Array.isArray(key) &&
              key[0] === "webmail" &&
              key[1] === "detail" &&
              key[4] === "global"
            );
          },
        });
      }
      void refetchSettings().then((result) => {
        if (settingsGenerationRef.current !== generation) return;
        const persisted =
          result.data?.preferences?.allow_all_remote_images === true;
        // Same-generation confirmation must not widen the event. A stale
        // GET that still says true cannot reopen a grant this event closed.
        // A true event stays true only when the GET is strictly true.
        const confirmed = next && persisted;
        globalAllowedRef.current = confirmed;
        setConfirmedGlobalAllow(confirmed);
        if (!confirmed) {
          queryClient.setQueryData<MailboxSettingsView | undefined>(
            ["webmail", "settings", mailboxScope],
            (current) => {
              if (!current) return current;
              return {
                ...current,
                preferences: {
                  ...(current.preferences ?? {}),
                  allow_all_remote_images: false,
                },
              };
            },
          );
          queryClient.removeQueries({
            predicate: (query) => {
              const key = query.queryKey;
              return (
                Array.isArray(key) &&
                key[0] === "webmail" &&
                key[1] === "detail" &&
                key[4] === "global"
              );
            },
          });
        }
      });
    },
    [refetchSettings, queryClient, mailboxScope],
  );

  useEffect(() => {
    const handler = (e: Event) => {
      const customEvent = e as CustomEvent<{ allowAll: boolean }>;
      handleRemoteImagesPreferenceChanged(customEvent.detail?.allowAll);
    };
    window.addEventListener(REMOTE_IMAGES_PREFERENCE_CHANGED_EVENT, handler);
    return () =>
      window.removeEventListener(
        REMOTE_IMAGES_PREFERENCE_CHANGED_EVENT,
        handler,
      );
  }, [handleRemoteImagesPreferenceChanged]);

  // 1b. Fetch folders
  const { data: folderData, refetch: refetchFolders } = useQuery({
    queryKey: workspaceKeys.folders(mailboxScope),
    queryFn: () => listFolders({ withCounts: true }),
    retry: (count, error) => {
      if (error instanceof ApiRequestError && error.status === 401) {
        return false;
      }
      return count < 1;
    },
    staleTime: 10_000,
    refetchInterval: 30_000,
  });

  const folders = folderData?.folders || [
    { name: "Inbox", name_enc: "INBOX", delimiter: "/" },
  ];
  const inboxFolder = resolveSpecialFolder(folders, "\\Inbox", "INBOX");
  const inboxEnc = inboxFolder?.name_enc ?? "INBOX";
  const isScheduledView = activeFolder === SCHEDULED_VIEW;
  const isSnoozedView = activeFolder === SNOOZED_VIEW;

  const { extensions: activeExtensions } =
    useActiveWebmailExtensions(hasMailboxSession());
  const mailSourcesState = useWebmailMailSources(activeExtensions);
  const {
    mailSources,
    accounts: mailSourceAccounts,
    canAddAccount: mailSourceCanAdd,
    firstSettingsTabId: mailSourceSettingsTabId,
    foldersByAccount: mailSourceFoldersByAccount,
    refreshAccounts: refreshMailSourceAccounts,
    loadFolders: handleLoadMailSourceFolders,
  } = mailSourcesState;
  const mailSourcePluginId =
    workspaceTheme?.capabilities?.["mail.source@1"]?.[0] ||
    mailSources[0]?.id ||
    "";

  const userNavigatedFolderRef = useRef(false);
  const [unifiedFilter, setUnifiedFilter] = useState<string>("all");
  const [extUnreadOnly, setExtUnreadOnly] = useState(false);
  const [extStarredOnly, setExtStarredOnly] = useState(false);
  const [syncingMailSourceKeys, setSyncingMailSourceKeys] = useState<
    Record<string, boolean>
  >({});
  const [selectedSourceMsg, setSelectedSourceMsg] = useState<{
    sourceId: string;
    accountId: string;
    msgId: string;
  } | null>(null);
  const [composeMailSourceKey, setComposeMailSourceKey] = useState<
    string | undefined
  >(undefined);

  const isUnifiedInboxView =
    mailSources.length > 0 &&
    mailSourceAccounts.length > 0 &&
    activeFolder === UNIFIED_INBOX_VIEW;
  const activeSourceFolder =
    mailSources.length > 0 ? parseSourceFolderKey(activeFolder) : null;
  const activeMailSource = activeSourceFolder
    ? (mailSources.find((s) => s.id === activeSourceFolder.sourceId) ?? null)
    : null;

  useEffect(() => {
    if (
      activeModule === "mail" &&
      mailSources.length > 0 &&
      mailSourceAccounts.length > 0 &&
      !routeParams.has("folder") &&
      !userNavigatedFolderRef.current &&
      activeFolder === initialFolder
    ) {
      setRouteParams(
        (current) => {
          const next = new URLSearchParams(current);
          next.set("folder", UNIFIED_INBOX_VIEW);
          return next;
        },
        { replace: true },
      );
    }
  }, [
    activeModule,
    mailSources.length,
    mailSourceAccounts.length,
    routeParams,
    activeFolder,
    initialFolder,
    setRouteParams,
  ]);

  useEffect(() => {
    const isViewingSource =
      activeFolder === UNIFIED_INBOX_VIEW ||
      parseSourceFolderKey(activeFolder) !== null;
    if (!isViewingSource) return;
    if (
      mailSources.length === 0 ||
      (activeFolder === UNIFIED_INBOX_VIEW && mailSourceAccounts.length === 0)
    ) {
      setSelectedSourceMsg(null);
      setActiveFolder(inboxEnc);
    }
  }, [
    activeFolder,
    mailSources.length,
    mailSourceAccounts.length,
    inboxEnc,
    setActiveFolder,
  ]);

  const folderDisplayName = isUnifiedInboxView
    ? t("webmail_next.unified_inbox", "All Inboxes")
    : activeSourceFolder
      ? (() => {
          const acctComposite = `${activeSourceFolder.sourceId}:${activeSourceFolder.accountId}`;
          const acct = mailSourceAccounts.find(
            (a) =>
              a.sourceId === activeSourceFolder.sourceId &&
              a.id === activeSourceFolder.accountId,
          );
          const folderObj = (
            mailSourceFoldersByAccount[acctComposite] ?? []
          ).find((f) => f.id === activeSourceFolder.folderId) ?? {
            id: activeSourceFolder.folderId,
            name: activeSourceFolder.folderId,
            unreadCount: 0,
            totalCount: 0,
          };
          const localized = classifyMailSourceFolder(folderObj, (k, fallback) =>
            t(k, fallback),
          ).displayName;
          return acct?.email ? `${acct.email} · ${localized}` : localized;
        })()
      : getFolderDisplayName(activeFolder, folders, t);

  const { data: quotaData } = useQuery({
    queryKey: ["webmail", "quota", mailboxScope],
    queryFn: () => getMailboxQuota(),
    retry: false,
    staleTime: 60_000,
  });
  const quota =
    typeof quotaData?.used_bytes === "number" &&
    typeof quotaData?.quota_bytes === "number"
      ? { used_bytes: quotaData.used_bytes, quota_bytes: quotaData.quota_bytes }
      : null;

  const inboxUnseen = inboxFolder?.unseen ?? 0;

  const brand = usePublicBrand();
  const effectiveBrand = useMemo(() => {
    if (!brand || (!themeIdentity?.site_name && !themeIdentity?.logo_url)) {
      return brand;
    }
    return {
      ...brand,
      ...(themeIdentity.site_name ? { name: themeIdentity.site_name } : {}),
      ...(themeIdentity.logo_url ? { logo_url: themeIdentity.logo_url } : {}),
    };
  }, [brand, themeIdentity]);
  useEffect(() => {
    if (embeddedInWorkspace) return;
    const base =
      themeIdentity?.site_name ||
      effectiveBrand?.name ||
      t("webmail_next.inbox");
    const title = inboxUnseen > 0 ? `(${inboxUnseen}) ${base}` : base;
    document.title = title;
  }, [
    embeddedInWorkspace,
    inboxUnseen,
    t,
    effectiveBrand,
    themeIdentity?.site_name,
  ]);

  useEffect(() => {
    if (
      themeOptions?.color_mode_locked &&
      (themeOptions.color_mode_default === "light" ||
        themeOptions.color_mode_default === "dark") &&
      themeMode !== themeOptions.color_mode_default
    ) {
      setThemeMode(themeOptions.color_mode_default);
    }
  }, [
    themeOptions?.color_mode_locked,
    themeOptions?.color_mode_default,
    themeMode,
    setThemeMode,
  ]);

  const scheduledQuery = useQuery({
    queryKey: ["webmail", "scheduled", mailboxScope],
    queryFn: ({ signal }) => listScheduledSends(signal),
    enabled: isScheduledView,
    staleTime: 10_000,
  });

  const unifiedExternalQuery = useQuery({
    queryKey: [
      "webmail",
      "mail-sources",
      "unified-inbox",
      mailboxScope,
      mailSources.map((s) => s.id),
      debouncedText,
      extUnreadOnly,
      extStarredOnly,
    ],
    queryFn: async () => {
      const results = await Promise.all(
        mailSources.map((src) =>
          src.getUnifiedMessages
            ? src
                .getUnifiedMessages({
                  q: debouncedText || undefined,
                  unreadOnly: extUnreadOnly || undefined,
                  starredOnly: extStarredOnly || undefined,
                  limit: 50,
                })
                .then((r) => r.messages)
            : Promise.resolve([]),
        ),
      );
      return results.flat();
    },
    enabled: hasMailboxSession() && isUnifiedInboxView,
    staleTime: 15_000,
  });

  const unifiedNativeInboxQuery = useQuery({
    queryKey: [
      "webmail",
      "mail-sources",
      "native-inbox",
      mailboxScope,
      inboxEnc,
      debouncedText,
    ],
    queryFn: ({ signal }) =>
      listMessages(
        inboxEnc,
        {
          q: debouncedText || undefined,
          limit: 50,
          sort: "date",
          order: "desc",
          conversations: false,
        },
        signal,
      ),
    enabled: hasMailboxSession() && isUnifiedInboxView,
    staleTime: 15_000,
  });

  const externalFolderMessagesQuery = useInfiniteQuery({
    queryKey: [
      "webmail",
      "mail-sources",
      "messages",
      mailboxScope,
      activeSourceFolder?.sourceId ?? "",
      activeSourceFolder?.accountId ?? "",
      activeSourceFolder?.folderId ?? "",
      debouncedText,
    ],
    initialPageParam: undefined as string | undefined,
    queryFn: ({ pageParam }) =>
      activeMailSource!.listMessages(activeSourceFolder!.accountId, {
        folder: activeSourceFolder!.folderId,
        q: debouncedText || undefined,
        cursor: pageParam,
        limit: 50,
      }),
    getNextPageParam: (lastPage) =>
      lastPage.nextCursor ? lastPage.nextCursor : undefined,
    enabled:
      hasMailboxSession() &&
      activeSourceFolder !== null &&
      activeMailSource !== null,
    staleTime: 15_000,
  });

  const selectedDetailSource = selectedSourceMsg
    ? (mailSources.find((s) => s.id === selectedSourceMsg.sourceId) ?? null)
    : null;

  const externalMessageDetailQuery = useQuery({
    queryKey: [
      "webmail",
      "mail-sources",
      "detail",
      selectedSourceMsg?.sourceId ?? "",
      selectedSourceMsg?.accountId ?? "",
      selectedSourceMsg?.msgId ?? "",
    ],
    queryFn: () =>
      selectedDetailSource!.getMessage(
        selectedSourceMsg!.accountId,
        selectedSourceMsg!.msgId,
      ),
    enabled:
      hasMailboxSession() &&
      selectedSourceMsg !== null &&
      selectedDetailSource !== null,
    staleTime: 30_000,
  });

  useEffect(() => {
    const err =
      externalMessageDetailQuery.error ??
      externalFolderMessagesQuery.error ??
      unifiedExternalQuery.error;
    if (!err) return;
    const consent = extractPluginConsentRequired(err, {
      pluginId: mailSourcePluginId || undefined,
    });
    if (consent) {
      setConsentPrompt(consent);
      setConsentRetry(() => async () => {
        await queryClient.invalidateQueries();
      });
    }
  }, [
    externalMessageDetailQuery.error,
    externalFolderMessagesQuery.error,
    unifiedExternalQuery.error,
    mailSourcePluginId,
    queryClient,
  ]);

  const unifiedFilterChips = useMemo<UnifiedFilterChip[]>(() => {
    if (!isUnifiedInboxView) return [];
    return [
      {
        id: "all",
        label: t("webmail_next.unified_filter_all", "All"),
        active: unifiedFilter === "all",
        onClick: () => setUnifiedFilter("all"),
      },
      {
        id: "native",
        label: t("webmail_next.unified_filter_native", "Local Mailbox"),
        active: unifiedFilter === "native",
        onClick: () => setUnifiedFilter("native"),
      },
      ...mailSourceAccounts.map((acct) => {
        const chipId = `${acct.sourceId}:${acct.id}`;
        return {
          id: chipId,
          label: acct.displayName || acct.email,
          active: unifiedFilter === chipId,
          onClick: () => setUnifiedFilter(chipId),
        };
      }),
    ];
  }, [isUnifiedInboxView, unifiedFilter, mailSourceAccounts, t]);

  const authWarningAccounts = useMemo(
    () => mailSourceAccounts.filter((a) => a.authStatus !== "ok"),
    [mailSourceAccounts],
  );

  const prefetchExternalItem = useCallback(
    (item: UnifiedOrExternalItem) => {
      if (
        item.kind !== "external" ||
        !item.sourceId ||
        !item.accountId ||
        !item.providerNativeId
      ) {
        return;
      }
      const src = mailSources.find((s) => s.id === item.sourceId);
      if (!src) return;
      const acctId = item.accountId;
      const msgId = item.providerNativeId;
      void queryClient.prefetchQuery({
        queryKey: [
          "webmail",
          "mail-sources",
          "detail",
          item.sourceId,
          acctId,
          msgId,
        ],
        queryFn: () => src.getMessage(acctId, msgId),
        staleTime: 60_000,
      });
    },
    [mailSources, queryClient],
  );

  const handleSyncMailSourceAccount = useCallback(
    async (sourceId: string, accountId: string) => {
      const src = mailSources.find((s) => s.id === sourceId);
      if (!src?.syncAccount) return;
      const key = `${sourceId}:${accountId}`;
      setSyncingMailSourceKeys((prev) => ({ ...prev, [key]: true }));
      try {
        const res = await src.syncAccount(accountId);
        await Promise.all([
          refreshMailSourceAccounts(),
          handleLoadMailSourceFolders(sourceId, accountId),
          queryClient.invalidateQueries({
            queryKey: ["webmail", "mail-sources"],
          }),
        ]);
        if (res.ok) {
          toast.success(
            t("webmail_next.external_mail.sync_done", {
              count: res.synced ?? 0,
              defaultValue: `Synced ${res.synced ?? 0} messages`,
            }),
          );
        } else if (res.error) {
          toast.error(res.error);
        }
      } catch (err) {
        toast.error(
          err instanceof Error
            ? err.message
            : t("webmail_next.external_mail.sync_failed", "Sync failed"),
        );
      } finally {
        setSyncingMailSourceKeys((prev) => ({ ...prev, [key]: false }));
      }
    },
    [
      mailSources,
      refreshMailSourceAccounts,
      handleLoadMailSourceFolders,
      queryClient,
      t,
    ],
  );

  const unifiedOrExternalItems = useMemo<UnifiedOrExternalItem[]>(() => {
    if (activeSourceFolder) {
      const acct = mailSourceAccounts.find(
        (a) =>
          a.sourceId === activeSourceFolder.sourceId &&
          a.id === activeSourceFolder.accountId,
      );
      const flatMessages = (
        externalFolderMessagesQuery.data?.pages ?? []
      ).flatMap((p) => p.messages);
      const mapped = flatMessages.map((m) => {
        const sender = m.from?.[0];
        return {
          key: `ext:${m.sourceId}:${activeSourceFolder.accountId}:${m.id}`,
          kind: "external" as const,
          sourceId: m.sourceId,
          accountId: activeSourceFolder.accountId,
          providerNativeId: m.id,
          sourceLabel: acct?.displayName || acct?.email,
          senderName: sender?.name || sender?.email || "",
          senderEmail: sender?.email || "",
          subject: m.subject,
          snippet: m.snippet,
          date: m.date,
          sortUnix: m.sortUnix ?? 0,
          isUnread: !m.read,
          isStarred: Boolean(m.starred),
          hasAttachments: Boolean(m.hasAttachments),
        };
      });
      return mapped.filter((item) => {
        if (extUnreadOnly && !item.isUnread) return false;
        if (extStarredOnly && !item.isStarred) return false;
        return true;
      });
    }

    if (!isUnifiedInboxView) return [];

    const items: UnifiedOrExternalItem[] = [];
    if (unifiedFilter === "all" || unifiedFilter === "native") {
      const nativeLabel = t(
        "webmail_next.unified_filter_native",
        "Local Mailbox",
      );
      for (const m of unifiedNativeInboxQuery.data?.messages ?? []) {
        const isUnread = !m.flags?.includes("\\Seen");
        const isStarred = Boolean(m.flags?.includes("\\Flagged"));
        if (extUnreadOnly && !isUnread) continue;
        if (extStarredOnly && !isStarred) continue;
        const sender = m.from?.[0];
        const dateStr = m.date || m.internal_date;
        const parsed = dateStr ? Date.parse(dateStr) : 0;
        items.push({
          key: `native:${inboxEnc}:${m.uid}`,
          kind: "native",
          uid: m.uid,
          folderEnc: m.folder_enc ?? inboxEnc,
          sourceLabel: nativeLabel,
          senderName: sender?.name || sender?.email || "",
          senderEmail: sender?.email || "",
          subject: m.subject,
          snippet: m.preview,
          date: dateStr,
          sortUnix: Number.isFinite(parsed) ? parsed : 0,
          isUnread,
          isStarred,
          hasAttachments: Boolean(m.has_attachments),
        });
      }
    }

    if (unifiedFilter === "all" || unifiedFilter !== "native") {
      for (const m of unifiedExternalQuery.data ?? []) {
        const chipId = `${m.sourceId}:${m.accountId}`;
        if (unifiedFilter !== "all" && chipId !== unifiedFilter) {
          continue;
        }
        const isUnread = !m.read;
        const isStarred = Boolean(m.starred);
        if (extUnreadOnly && !isUnread) continue;
        if (extStarredOnly && !isStarred) continue;
        const sender = m.from?.[0];
        items.push({
          key: `ext:${m.sourceId}:${m.accountId}:${m.id}`,
          kind: "external",
          sourceId: m.sourceId,
          accountId: m.accountId,
          providerNativeId: m.id,
          sourceLabel: m.accountEmail,
          senderName: sender?.name || sender?.email || "",
          senderEmail: sender?.email || "",
          subject: m.subject,
          snippet: m.snippet,
          date: m.date,
          sortUnix: m.sortUnix ?? 0,
          isUnread,
          isStarred,
          hasAttachments: Boolean(m.hasAttachments),
        });
      }
    }

    items.sort((a, b) => b.sortUnix - a.sortUnix);
    return items;
  }, [
    activeSourceFolder,
    mailSourceAccounts,
    externalFolderMessagesQuery.data,
    isUnifiedInboxView,
    unifiedFilter,
    extUnreadOnly,
    extStarredOnly,
    unifiedNativeInboxQuery.data,
    unifiedExternalQuery.data,
    inboxEnc,
    t,
  ]);

  useEffect(() => {
    if (!isUnifiedInboxView && !activeSourceFolder) return;
    let count = 0;
    for (const item of unifiedOrExternalItems) {
      if (item.kind === "external") {
        prefetchExternalItem(item);
        count++;
        if (count >= 2) break;
      }
    }
  }, [
    isUnifiedInboxView,
    activeSourceFolder,
    unifiedOrExternalItems,
    prefetchExternalItem,
  ]);

  const labelsQuery = useQuery({
    queryKey: ["webmail", "labels", mailboxScope],
    queryFn: ({ signal }) => listMailboxLabels(signal),
    enabled: hasMailboxSession(),
    retry: false,
    staleTime: 60_000,
  });
  const labels = labelsQuery.data?.labels ?? [];

  const snoozesQuery = useQuery({
    queryKey: ["webmail", "snoozes", mailboxScope],
    queryFn: ({ signal }) => listMailboxSnoozes(signal),
    enabled: isSnoozedView && hasMailboxSession(),
    retry: false,
    staleTime: 10_000,
  });

  // 2. Fetch rules for vacation autoresponder status.
  // REVIEW-UIUX-018: never probe when logged out and never retry a 503 —
  // the gated endpoint otherwise fires 1-2 diagnostics per page load.
  const { data: rulesData, refetch: refetchRules } = useQuery<MailboxRulesView>(
    {
      queryKey: ["webmail", "rules", mailboxScope],
      queryFn: () => getMailboxRules(),
      enabled: hasMailboxSession(),
      retry: false,
      staleTime: 60_000,
    },
  );

  const vacation = rulesData?.rules?.vacation;
  const isVacationActive = Boolean(vacation?.enabled);
  const vacationFromStr = vacation?.from ? vacation.from.slice(0, 10) : "";
  const vacationUntilStr = vacation?.until ? vacation.until.slice(0, 10) : "";

  const handleQuickDisableVacation = async () => {
    if (!rulesData) return;
    try {
      await saveMailboxRules({
        rules: {
          ...rulesData.rules,
          vacation: {
            ...rulesData.rules.vacation,
            enabled: false,
          },
        },
        confirmed: true,
        expected_version: rulesData.version,
      });
      refetchRules();
    } catch {
      setMoveNotice(t("settings.vacation.err_save"));
    }
  };

  const committedQuery = useMemo(
    () => buildSearchQuery(searchText, searchParams),
    [searchText, searchParams],
  );
  const activeQuery = useMemo(
    () => buildSearchQuery(debouncedText, debouncedParams),
    [debouncedText, debouncedParams],
  );

  useEffect(() => {
    if (!committedQuery) {
      setDebouncedText(searchText);
      setDebouncedParams(searchParams);
      return;
    }
    const timer = window.setTimeout(() => {
      setDebouncedText(searchText);
      setDebouncedParams(searchParams);
    }, 250);
    return () => window.clearTimeout(timer);
  }, [committedQuery, searchText, searchParams]);

  useEffect(() => {
    if (searchPhase !== "pending") return;
    const timer = window.setTimeout(() => setSearchPhase("slow"), 3000);
    return () => window.clearTimeout(timer);
  }, [searchPhase, searchText, searchParams]);

  const submitSearch = () => {
    const text = searchDraft.trim();
    setSearchText(text);
    if (buildSearchQuery(text, searchParams)) setSearchPhase("pending");
    else setSearchPhase("idle");
  };

  const handleRemoveFilterChip = (key: keyof AdvancedSearchParams) => {
    setSearchParams((prev) => {
      const copy = { ...prev };
      delete copy[key];
      if (key === "hasAttachment") {
        delete copy.filenameExt;
      }
      return copy;
    });
    setSearchPhase("pending");
  };

  const handleClearAllFilters = () => {
    setSearchParams({});
    setSearchDraft("");
    setSearchText("");
    setSearchPhase("idle");
  };

  const handleApplyAdvancedSearch = (params: AdvancedSearchParams) => {
    clearReading();
    setSearchParams(params);
    setSearchText(searchDraft.trim());
    setDebouncedText(searchDraft.trim());
    setDebouncedParams(params);
    if (params.folder) {
      setActiveFolder(params.folder);
    }
    if (buildSearchQuery(searchDraft, params)) setSearchPhase("pending");
  };

  const isCrossFolder = Boolean(
    activeQuery &&
    !debouncedParams.folder &&
    (debouncedParams.allFolders ||
      !Object.values(debouncedParams).some(Boolean)),
  );
  const messageListKey = useMemo(
    () => [
      "webmail",
      "messages",
      isCrossFolder ? "cross-folder" : activeFolder,
      sortKey,
      sortOrder,
      activeQuery,
      isCrossFolder,
      mailboxScope,
    ],
    [
      isCrossFolder,
      activeFolder,
      sortKey,
      sortOrder,
      activeQuery,
      mailboxScope,
    ],
  );

  const {
    data: messagePages,
    isLoading: isListLoading,
    isFetching: isListFetching,
    isFetchingNextPage,
    isFetchNextPageError,
    hasNextPage,
    fetchNextPage,
    refetch: refetchMessages,
    isRefetching,
    error: listError,
  } = useInfiniteQuery({
    queryKey: messageListKey,
    retry: (count, error) => {
      if (error instanceof ApiRequestError && error.status === 401) {
        return false;
      }
      if (folderAccessLost(error)) return false;
      const delay = conversationCatchupDelay(error);
      if (delay != null) return delay <= 30_000 && count < 3;
      const retry = queryClient.getDefaultOptions().queries?.retry ?? 3;
      return typeof retry === "function"
        ? retry(count, error)
        : typeof retry === "number"
          ? count < retry
          : retry;
    },
    retryDelay: (count, error) =>
      conversationCatchupDelay(error) ?? Math.min(1000 * 2 ** count, 30_000),
    initialPageParam: 0 as number | string,
    enabled:
      activeModule === "mail" &&
      !isScheduledView &&
      !isSnoozedView &&
      !isUnifiedInboxView &&
      !activeSourceFolder,
    staleTime: 10_000,
    queryFn: async ({ pageParam, signal }): Promise<MailboxListResponse> => {
      if (isCrossFolder) {
        const page = await crossFolderSearch(
          activeQuery,
          {
            limit: 100,
            includeSubfolders: true,
            ...(sortKey !== "date" || sortOrder !== "desc"
              ? { sort: sortKey, order: sortOrder }
              : {}),
          },
          signal,
        );
        return {
          messages: page.messages,
          total: page.total,
          limit: 100,
          offset: 0,
          truncated: page.truncated,
          uid_validity: undefined as number | undefined,
          next_cursor: 0,
          cursor_reset: false,
        };
      }
      return listMessages(
        activeFolder,
        {
          limit: 50,
          cursor:
            typeof pageParam === "number" && pageParam > 0
              ? pageParam
              : undefined,
          ...(typeof pageParam === "string" && { pageToken: pageParam }),
          conversations: true,
          sort: sortKey,
          order: sortOrder,
          q: activeQuery,
          thread: true,
        },
        signal,
      );
    },
    refetchInterval: (query) =>
      !folderAccessLost(query.state.error) &&
      conversationCatchupDelay(query.state.error) == null &&
      !activeQuery &&
      (query.state.data?.pages.length ?? 0) <= 1
        ? 30_000
        : false,
    getNextPageParam: (last, _pages, _param, params) => {
      const next = last.next_page_token || last.next_cursor;
      return next && !params.includes(next) ? next : undefined;
    },
  });

  const folderUnavailable = !isCrossFolder && folderAccessLost(listError);
  const pages = folderUnavailable ? undefined : messagePages?.pages;
  useEffect(() => {
    if (!folderUnavailable) return;
    pendingComposeSource.current?.abort();
    setOpened(null);
    setCursorUid(null);
    setCursorFolderEnc(null);
    queryClient.removeQueries({
      queryKey: ["webmail", "detail"],
      predicate: ({ queryKey }) =>
        typeof queryKey[2] === "string" &&
        sameMailbox(queryKey[2], activeFolder),
    });
    const containsFolder = (data: unknown) =>
      (
        data as InfiniteData<{ messages: MessageSummary[] }> | undefined
      )?.pages.some((page) =>
        (page.messages ?? []).some(
          (message) =>
            !!message.folder_enc &&
            sameMailbox(message.folder_enc, activeFolder),
        ),
      ) ?? false;
    queryClient.removeQueries({
      queryKey: ["thread-members"],
      predicate: ({ queryKey, state }) =>
        (typeof queryKey[1] === "string" &&
          sameMailbox(queryKey[1], activeFolder)) ||
        containsFolder(state.data),
    });
    queryClient.removeQueries({
      queryKey: ["webmail", "messages"],
      type: "inactive",
      predicate: ({ queryKey, state }) =>
        typeof queryKey[2] === "string" &&
        (sameMailbox(queryKey[2], activeFolder) ||
          (queryKey[2] === "cross-folder" && containsFolder(state.data))),
    });
    void queryClient.invalidateQueries({ queryKey: workspaceKeys.foldersAll });
    if (messagePages?.pages.length) {
      // Discard cached pages of this active observer before retrying its first page.
      void queryClient.resetQueries({ queryKey: messageListKey, exact: true });
    }
  }, [
    folderUnavailable,
    queryClient,
    activeFolder,
    messagePages,
    messageListKey,
  ]);
  const firstPage = pages?.[0];
  const restartedAt =
    pages?.findIndex(
      (page, i) =>
        i > 0 &&
        (page.cursor_reset ||
          page.conversation_mode !== firstPage?.conversation_mode ||
          page.snapshot_revision !== firstPage?.snapshot_revision ||
          (page.uid_validity &&
            firstPage?.uid_validity &&
            page.uid_validity !== firstPage.uid_validity)),
    ) ?? -1;
  const restartPage = restartedAt > 0 ? pages?.[restartedAt] : undefined;
  useEffect(() => {
    if (!restartPage) return;
    if (restartPage.cursor_reset) {
      queryClient.setQueryData(messageListKey, {
        pages: [restartPage],
        pageParams: [0],
      });
    } else {
      void queryClient.resetQueries({ queryKey: messageListKey, exact: true });
    }
  }, [queryClient, messageListKey, restartPage]);
  const messageListData = restartPage
    ? restartPage.cursor_reset
      ? restartPage
      : undefined
    : firstPage;
  const messages = useMemo(() => {
    // Composite dedupe (folder_enc:uid): cross-folder results can legally
    // carry INBOX 148 and Sent 148 — dropping by bare uid would erase the
    // INBOX row whenever the Sent copy is listed first (QA repro).
    const seen = new Set<string>();
    const out: MessageSummary[] = [];
    for (const page of restartPage
      ? restartPage.cursor_reset
        ? [restartPage]
        : []
      : (pages ?? [])) {
      for (const message of page.messages ?? []) {
        const key =
          message.conversation_id ??
          JSON.stringify([
            mailboxKey(message.folder_enc ?? activeFolder),
            message.uid_validity ?? page.uid_validity,
            message.uid,
          ]);
        if (seen.has(key)) continue;
        seen.add(key);
        out.push(
          page.conversation_mode === "indexed"
            ? { ...message, conversation_revision: page.conversation_revision }
            : message,
        );
      }
    }
    return out;
  }, [pages, restartPage, activeFolder]);
  const messageTotal = messageListData?.total ?? messages.length;
  const searchCapped =
    isCrossFolder &&
    (Boolean(messageListData?.truncated) ||
      (messageTotal > messages.length && !hasNextPage));

  useEffect(() => {
    if (searchPhase === "idle") return;
    if (committedQuery !== activeQuery) return;
    if (isListFetching) return;
    setSearchPhase("idle");
  }, [searchPhase, committedQuery, activeQuery, isListFetching]);

  const loadMore = useCallback(() => {
    if (!hasNextPage || isListFetching) return;
    void fetchNextPage();
  }, [hasNextPage, isListFetching, fetchNextPage]);

  const rememberLoadedUids = useCallback((uids: number[]) => {
    loadedUidsRef.current = uids;
  }, []);

  // Search-503 recovery (REVIEW-UIUX-004): any of the three exits — sidebar
  // folder click, clearing the query, closing the advanced panel — fully
  // abandons the search (committed text, advanced params, phase, in-flight
  // queries) and restores the plain folder list.
  const exitSearch = useCallback(() => {
    void queryClient.cancelQueries({ queryKey: ["webmail", "messages"] });
    setSearchDraft("");
    setSearchText("");
    setDebouncedText("");
    setDebouncedParams({});
    setSearchParams({});
    setSearchPhase("idle");
  }, [queryClient]);

  const cancelSearch = exitSearch;

  // Clearing the search box abandons the committed TEXT search immediately
  // (REVIEW-UIUX-004 清词 exit). Advanced-param searches legitimately keep
  // an empty box, so this only fires on the non-empty → empty transition;
  // with advanced params present only the text part is dropped.
  const searchDraftRef = useRef("");
  useEffect(() => {
    const was = searchDraftRef.current;
    searchDraftRef.current = searchDraft;
    if (searchDraft.trim() !== "" || was.trim() === "") return;
    if (!searchText && searchPhase === "idle") return;
    if (Object.keys(searchParams).length === 0) {
      exitSearch();
      return;
    }
    setSearchText("");
    setDebouncedText("");
  }, [searchDraft, searchText, searchPhase, searchParams, exitSearch]);

  // Exact composite lookup: numeric uids are per-folder and the same
  // thread may legally contain INBOX 148 AND Sent 148 — resolving only by
  // uid can pick the wrong member. Stack callers pass folderEnc.
  const findStackMember = (uid: number, folderEnc?: string) =>
    resolveStackMember(stackMembers, uid, folderEnc, activeFolder);
  const attachmentsToOutgoing = async (
    folderEnc: string,
    uid: number,
    uidValidity: number | undefined,
    attachments: AttachmentMeta[] = [],
    signal?: AbortSignal,
    capped?: boolean,
  ): Promise<OutgoingAttachment[]> => {
    if (capped || attachments.length > MAX_SEND_ATTACHMENTS)
      throw new Error("Incomplete attachment set");
    if (
      attachments.reduce((total, item) => total + item.size, 0) >
      MAX_SEND_TOTAL_ATTACHMENT_BYTES
    ) {
      throw new Error("ATTACHMENT_TOO_LARGE");
    }
    const outgoing: OutgoingAttachment[] = [];
    for (const attachment of attachments) {
      if (attachment.size > MAX_SEND_ATTACHMENT_BYTES)
        throw new Error("ATTACHMENT_TOO_LARGE");
      const file = await fetchAttachmentAsOutgoing(
        folderEnc,
        uid,
        attachment.part_id,
        attachment.filename,
        attachment.content_type,
        uidValidity,
        signal,
      );
      outgoing.push({
        ...file,
        content_id: attachment.content_id,
        inline: attachment.inline,
      });
      assertAttachmentTotal(outgoing);
    }
    return outgoing;
  };

  const draftsEnc = resolveSpecialFolder(
    folders,
    "\\Drafts",
    "Drafts",
  )?.name_enc;

  const openMessage = (
    uid: number,
    folderEnc?: string,
    fromStack = false,
    unknownProvenance = false,
    userInitiated = false,
  ) => {
    // Fail-closed FIRST, before any state change: an unknown-provenance
    // row (cross-folder, no folder identity) cannot be safely resolved to
    // a mailbox copy — refuse to open it without polluting the previous
    // reading session (QA probe: star pollution confirmed on 11090cde).
    if (unknownProvenance) {
      return;
    }
    const signal = beginComposeSource();
    const member = fromStack ? findStackMember(uid, folderEnc) : undefined;
    const message =
      member ??
      messages.find(
        (item) =>
          item.uid === uid &&
          sameMailbox(
            item.folder_enc ?? activeFolder,
            folderEnc ?? activeFolder,
          ),
      );
    const targetFolder =
      member?.folder_enc || folderEnc || message?.folder_enc || activeFolder;

    // Resuming a draft from the Drafts folder opens the Compose Dock directly.
    if (userInitiated && draftsEnc && sameMailbox(targetFolder, draftsEnc)) {
      void (async () => {
        try {
          const validity =
            message?.uid_validity ??
            (sameMailbox(targetFolder, activeFolder)
              ? messageListData?.uid_validity
              : undefined);
          if (!validity) throw new Error("Missing draft identity");
          const detail = await getMessage(targetFolder, uid, {
            uidValidity: validity,
            signal,
          });
          if (signal.aborted) return;
          if (detail.uid !== uid || detail.uid_validity !== validity)
            throw new Error("Draft identity changed");
          const outgoing = await attachmentsToOutgoing(
            targetFolder,
            uid,
            detail.uid_validity ?? message?.uid_validity,
            detail.attachments,
            signal,
            detail.attachments_capped,
          );
          if (signal.aborted) return;
          openCompose(
            (detail.to ?? []).map((a) => a.email).filter(Boolean),
            detail.subject || "",
            (detail.cc ?? []).map((a) => a.email).filter(Boolean),
            detail.html || "",
            detail.text || "",
            detail.in_reply_to,
            outgoing,
            detail.uid,
            detail.uid_validity ?? message?.uid_validity,
            detail.from?.[0]?.email,
            (detail.bcc ?? []).map((entry) => entry.email).filter(Boolean),
          );
        } catch {
          if (!signal.aborted)
            setMoveNotice(t("page.webmail.compose_draft_restore_failed"));
        }
      })();
      return;
    }

    // Remember folder-anchored origins so the members query stays anchored
    // even if the list row is refreshed away (UIUX review). List opens
    // anchor only for VERIFIED rows (thread_id) so a refresh that removes
    // the row keeps the thread context; unverified rows never anchor and
    // never open the members gate (QA sequence ①).
    if (fromStack && folderEnc != null) {
      setStackOrigin({ uid, folder_enc: folderEnc, fromStack: true });
    } else {
      const rowFolder = folderEnc ?? activeFolder;
      const listRow = messages.find(
        (m) =>
          m.uid === uid && sameMailbox(m.folder_enc ?? activeFolder, rowFolder),
      );
      if (listRow?.thread_id != null) {
        setStackOrigin({ uid, folder_enc: rowFolder, fromStack: false });
      } else {
        setStackOrigin(null);
      }
    }
    setOpened({
      scope: activeFolder,
      conversationAnchor: fromStack
        ? opened?.conversationAnchor
        : message?.conversation_id && (message.uid_validity || listValidity)
          ? {
              id: message.conversation_id,
              folder: targetFolder,
              uid,
              revision: message.conversation_revision,
              validity: (message.uid_validity || listValidity)!,
            }
          : undefined,
      folder: targetFolder,
      uid,
      validity:
        message?.uid_validity ??
        (sameMailbox(targetFolder, activeFolder)
          ? messageListData?.uid_validity
          : undefined),
    });
    setCursorUid(uid);
    setCursorFolderEnc(folderEnc ?? null);
  };

  // Derive authorization source for currently selected message:
  // Decoupled dual authorization model:
  // - "manual" if user explicitly granted consent for this UID
  // - "global" if account settings have allow_all_remote_images === true
  // - "none" otherwise (fail-closed default)
  const isCurrentManualGranted = Boolean(
    currentReadKey !== null && manualAuthorizedKey === currentReadKey,
  );

  const authSource: "global" | "manual" | "none" = isCurrentManualGranted
    ? "manual"
    : isGlobalImagesAllowed
      ? "global"
      : "none";

  const shouldRequestImages = authSource !== "none";

  interface MessageDetailResult {
    message: MessageDetail;
    authSource: "global" | "manual" | "none";
    policyGeneration: number;
    uid: number;
  }

  // 3. Fetch selected message details with isolated cache key and generation tracking
  const {
    data: detailResult,
    isLoading: isDetailLoading,
    isError: isDetailError,
    error: detailError,
    refetch: refetchDetail,
  } = useQuery<MessageDetailResult | null>({
    queryKey: [
      "webmail",
      "detail",
      readingFolder,
      selectedUid,
      authSource,
      policyGeneration,
      opened?.validity,
      mailboxScope,
    ],
    queryFn: async ({ signal }) => {
      if (selectedUid === null) return null;
      const currentGen = policyGeneration;
      const currentSource = authSource;
      const currentUid = selectedUid;
      const folder = readingFolder;
      const msg = await getMessage(folder, currentUid, {
        loadImages: shouldRequestImages,
        uidValidity: opened?.validity,
        signal,
      });
      // Drop a late response that missed a newer policy generation or a
      // global grant that has already been revoked.
      if (
        currentGen !== policyGenerationRef.current ||
        (currentSource === "global" && !globalAllowedRef.current)
      ) {
        return null;
      }
      return {
        message: msg,
        authSource: currentSource,
        policyGeneration: currentGen,
        uid: currentUid,
      };
    },
    enabled:
      activeModule === "mail" && selectedUid !== null && !folderUnavailable,
    staleTime: 5_000,
  });

  // Stale response rejection: verify response generation and authorization source match current state
  const messageDetail = useMemo<MessageDetail | null>(() => {
    if (folderUnavailable || !detailResult || !detailResult.message)
      return null;
    // A cached or late body may be shown only for the current UID, policy
    // generation, and authorization source. A global/manual payload must not
    // cross into a later "none" policy.
    if (
      detailResult.uid !== selectedUid ||
      detailResult.policyGeneration !== policyGeneration ||
      detailResult.authSource !== authSource
    ) {
      return null;
    }
    if (detailResult.authSource === "global" && !isGlobalImagesAllowed) {
      return null;
    }
    if (
      detailResult.authSource === "manual" &&
      manualAuthorizedKey !==
        (selectedUid === null ? null : `${readingFolder}:${selectedUid}`)
    ) {
      return null;
    }
    return detailResult.message;
  }, [
    detailResult,
    folderUnavailable,
    selectedUid,
    authSource,
    isGlobalImagesAllowed,
    policyGeneration,
    manualAuthorizedKey,
    readingFolder,
  ]);

  // Closing the pane or switching folders ends the previous thread
  // context; a stale origin must never authorize members for an unrelated
  // (possibly unverified) row of the same numeric uid (QA sequence ②).
  useEffect(() => {
    if (selectedUid === null) setStackOrigin(null);
  }, [selectedUid]);
  useEffect(() => {
    setStackOrigin(null);
  }, [activeFolder]);

  // Reset manual authorization & inline reply on message/folder change
  useEffect(() => {
    setManualAuthorizedKey(null);
    setInlineReply(null);
  }, [selectedUid, readingFolder]);

  const [mobileFoldersOpen, setMobileFoldersOpen] = useState(false);
  const toggleRail = () =>
    isCompactRailViewport
      ? setMobileFoldersOpen((previous) => !previous)
      : setIsRailCollapsed((previous) => !previous);
  const listValidity = messageListData?.uid_validity;
  useEffect(() => {
    if (isCrossFolder || !listValidity) return;
    setOpened((previous) =>
      previous?.validity &&
      sameMailbox(previous.folder, activeFolder) &&
      previous.validity !== listValidity
        ? null
        : previous,
    );
  }, [isCrossFolder, listValidity, activeFolder]);

  const openCompose = (
    to: string[],
    subject: string,
    cc: string[] = [],
    initialHtml = "",
    initialText = "",
    inReplyTo?: string,
    attachments: OutgoingAttachment[] = [],
    uid?: number,
    uidValidity?: number,
    from = "",
    bcc: string[] = [],
  ) => {
    pendingComposeSource.current?.abort();
    setComposeFrom(from);
    setComposeBcc(bcc);
    setComposeTo(to);
    setComposeCc(cc);
    setComposeSubject(subject);
    setComposeHtml(initialHtml);
    setComposeText(initialText);
    setComposeAttachments(attachments);
    setComposeUid(uid);
    setComposeUidValidity(uidValidity);
    // Only reply/forward flows pass the original Message-ID; the send request
    // then carries it as in_reply_to so the reply threads into the original
    // conversation (backend validates and writes In-Reply-To/References).
    setComposeInReplyTo(inReplyTo);
    setComposeMailSourceKey(undefined);
    setComposeKey((key) => key + 1);
    setIsComposeOpen(true);
  };

  const showMoved = (
    folderLabel: string,
    undo: MoveUndo | null = null,
    suggestRule: { sender: string; folder: string } | null = null,
  ) => {
    moveTokenRef.current += 1;
    setMoveUndo(undo);
    setPendingSuggestRule(suggestRule);
    setMoveNotice(t("webmail_next.moved_to", { folder: folderLabel }));
    setMoveNoticeToken(moveTokenRef.current);
  };

  const currentView = useRef({ activeFolder, opened, messages });
  currentView.current = { activeFolder, opened, messages };

  const invalidateMailAfterMutation = () => {
    void queryClient.invalidateQueries({ queryKey: ["webmail", "messages"] });
    void queryClient.invalidateQueries({ queryKey: workspaceKeys.foldersAll });
    void queryClient.invalidateQueries({ queryKey: ["thread-members"] });
  };

  const finishRemoval = (source: string, uids: number[], validity?: number) => {
    const removed = new Set(uids);
    queryClient.removeQueries({
      queryKey: ["webmail", "detail"],
      predicate: ({ queryKey }) =>
        typeof queryKey[2] === "string" &&
        sameMailbox(queryKey[2], source) &&
        typeof queryKey[3] === "number" &&
        removed.has(queryKey[3]),
    });
    if (sameMailbox(source, draftsEnc)) {
      clearStoredDraftForUids(getMailboxAddress(), uids, validity);
      if (
        isComposeOpen &&
        composeUid != null &&
        removed.has(composeUid) &&
        (!validity || !composeUidValidity || composeUidValidity === validity)
      ) {
        setIsComposeOpen(false);
        setComposeUid(undefined);
        setComposeUidValidity(undefined);
      }
      if (validity) {
        setMinimizedDrafts((previous) =>
          previous.filter(
            (draft) =>
              draft.uidValidity !== validity ||
              !draft.uid ||
              !uids.includes(draft.uid),
          ),
        );
      }
    }
    queryClient.setQueriesData<InfiniteData<MailboxListResponse>>(
      { queryKey: ["webmail", "messages"] },
      (data) => {
        if (!data?.pages?.length) return data;
        let changed = false;
        const pages = data.pages.map((page) => {
          if (page.conversation_mode === "indexed") return page;
          if (validity && page.uid_validity && page.uid_validity !== validity) {
            return page;
          }
          const pageMessages = page.messages ?? [];
          const filtered = pageMessages.filter((item) => {
            const itemFolder = item.folder_enc ?? activeFolder;
            if (!sameMailbox(itemFolder, source)) return true;
            return !removed.has(item.uid);
          });
          if (filtered.length === pageMessages.length) return page;
          changed = true;
          const delta = pageMessages.length - filtered.length;
          return {
            ...page,
            messages: filtered,
            total: Math.max(0, page.total - delta),
          };
        });
        return changed ? { ...data, pages } : data;
      },
    );
    const view = currentView.current;
    const read = view.opened;
    if (
      !read ||
      !sameMailbox(read.scope, view.activeFolder) ||
      !sameMailbox(read.folder, source) ||
      !uids.includes(read.uid) ||
      (validity && read.validity && read.validity !== validity)
    )
      return;
    clearReading();
    const index = view.messages.findIndex(
      (m) =>
        m.uid === read.uid &&
        sameMailbox(m.folder_enc ?? view.activeFolder, source),
    );
    const next =
      index < 0
        ? undefined
        : view.messages
            .slice(index + 1)
            .find(
              (m) =>
                !(
                  sameMailbox(m.folder_enc ?? view.activeFolder, source) &&
                  uids.includes(m.uid)
                ),
            );
    setCursorUid(next?.uid ?? null);
    setCursorFolderEnc(next?.folder_enc ?? null);
    requestAnimationFrame(() => {
      if (
        !sameMailbox(currentView.current.activeFolder, view.activeFolder) ||
        currentView.current.opened
      )
        return;
      const row =
        next &&
        Array.from(
          document.querySelectorAll<HTMLElement>(
            `[data-testid="mail-row-${next.uid}"]`,
          ),
        ).find((el) =>
          sameMailbox(
            el.dataset.folderEnc ?? view.activeFolder,
            next.folder_enc ?? view.activeFolder,
          ),
        );
      const list = document.querySelector<HTMLElement>(
        '[data-testid="webmail-message-list"]',
      );
      if (!row && list) list.tabIndex = -1;
      (row || list)?.focus();
    });
  };

  const reportMutationError = (error?: unknown) => {
    setMoveUndo(null);
    setPendingSuggestRule(null);
    const key =
      error instanceof ApiRequestError
        ? `error.${error.code}`
        : "page.webmail.action_failed";
    setMoveNotice(t(key, { defaultValue: t("page.webmail.action_failed") }));
    setMoveNoticeToken(++moveTokenRef.current);
  };

  const transfer = async (
    source: string,
    uids: number[],
    validity: number,
    action: "trash" | "restore",
    to?: string,
  ) => {
    const result = await mailboxTransfer(source, action, {
      uids,
      uid_validity: validity,
      ...(to && { to }),
    });
    const successes = (result.results ?? []).filter(
      (row) => row.status === "success" && uids.includes(row.uid),
    );
    finishRemoval(
      source,
      successes.map((row) => row.uid),
      validity,
    );
    invalidateMailAfterMutation();
    if (result.uncertain || successes.length !== uids.length) {
      setMoveUndo(null);
      setPendingSuggestRule(null);
      const uncertain =
        result.uncertain ||
        (result.results ?? []).some((row) => row.status === "unknown");
      setMoveNotice(
        t(
          uncertain
            ? "page.webmail.transfer_uncertain"
            : "page.webmail.transfer_failed",
        ),
      );
      setMoveNoticeToken(++moveTokenRef.current);
      return false;
    }
    const destination = result.name_enc ?? to ?? "";
    const undo = moveUndoFromResponse(source, destination, uids, {
      destination_uid_validity: result.uid_validity,
      destination_uids: successes.flatMap((row) =>
        row.destination_uid ? [row.destination_uid] : [],
      ),
    });
    showMoved(
      action === "trash"
        ? t("webmail_next.folder_trash")
        : getFolderDisplayName(destination, folders, t),
      undo && { ...undo, fromTrash: action === "trash" },
    );
    return true;
  };

  const undoMove = async () => {
    const pending = moveUndo;
    if (!pending) return;
    setMoveUndo(null);
    try {
      if (
        pending.fromTrash ||
        isTrashMailbox(folders, pending.destinationEnc)
      ) {
        if (
          !(await transfer(
            pending.destinationEnc,
            pending.destinationUids,
            pending.destinationUidValidity,
            "restore",
            pending.sourceEnc,
          ))
        )
          return;
      } else {
        await moveMessages(pending.destinationEnc, {
          uids: pending.destinationUids,
          to: pending.sourceEnc,
          uid_validity: pending.destinationUidValidity,
        });
        finishRemoval(
          pending.destinationEnc,
          pending.destinationUids,
          pending.destinationUidValidity,
        );
        invalidateMailAfterMutation();
      }
      clearMoveNotice();
    } catch (error) {
      invalidateMailAfterMutation();
      reportMutationError(error);
    }
  };

  const applyOptimisticSeenState = (
    folder: string,
    uids: number[],
    seen: boolean,
    conversationId?: string,
  ) => {
    const uidSet = new Set(uids);
    if (uidSet.size === 0) return;

    const withSeenFlag = (existingFlags: string[] | undefined) => {
      const base = existingFlags || [];
      const hasSeen = base.includes("\\Seen");
      if (seen === hasSeen) return null;
      return seen ? [...base, "\\Seen"] : base.filter((f) => f !== "\\Seen");
    };

    const knownSeenByUid = new Map<number, boolean>();
    const recordKnownFlags = (uid: number, flags: string[] | undefined) => {
      if (!uidSet.has(uid) || knownSeenByUid.has(uid)) return;
      knownSeenByUid.set(uid, (flags || []).includes("\\Seen"));
    };

    const detailEntries =
      queryClient.getQueriesData<MessageDetailResult | null>({
        queryKey: ["webmail", "detail", folder],
      });
    for (const [, current] of detailEntries) {
      if (current?.message) {
        recordKnownFlags(current.message.uid, current.message.flags);
      }
    }

    const listEntries = queryClient.getQueriesData<
      InfiniteData<MailboxListResponse>
    >({ queryKey: ["webmail", "messages"] });
    for (const [, data] of listEntries) {
      for (const page of data?.pages ?? []) {
        for (const item of page.messages) {
          if (!sameMailbox(item.folder_enc ?? activeFolder, folder)) continue;
          recordKnownFlags(item.uid, item.flags);
        }
      }
    }

    const threadEntries = queryClient.getQueriesData<
      InfiniteData<ThreadMembersResponse>
    >({ queryKey: ["thread-members"] });
    for (const [, data] of threadEntries) {
      for (const page of data?.pages ?? []) {
        for (const member of page.messages) {
          if (!sameMailbox(member.folder_enc, folder)) continue;
          recordKnownFlags(member.uid, member.flags);
        }
      }
    }

    let toggledCount = 0;
    for (const uid of uidSet) {
      const prevSeen = knownSeenByUid.get(uid);
      if (prevSeen !== undefined && prevSeen !== seen) {
        toggledCount += 1;
      }
    }

    queryClient.setQueriesData<MessageDetailResult | null>(
      { queryKey: ["webmail", "detail", folder] },
      (current) => {
        if (!current?.message || !uidSet.has(current.message.uid)) {
          return current;
        }
        const nextFlags = withSeenFlag(current.message.flags);
        return nextFlags
          ? { ...current, message: { ...current.message, flags: nextFlags } }
          : current;
      },
    );

    queryClient.setQueriesData<InfiniteData<MailboxListResponse>>(
      { queryKey: ["webmail", "messages"] },
      (data) => {
        if (!data?.pages?.length) return data;
        let changed = false;
        const pages = data.pages.map((page) => {
          let pageChanged = false;
          const messages = (page.messages ?? []).map((item) => {
            if (!sameMailbox(item.folder_enc ?? activeFolder, folder)) {
              return item;
            }
            const uidMatch = uidSet.has(item.uid);
            const convMatch = Boolean(
              conversationId && item.conversation_id === conversationId,
            );
            if (!uidMatch && !convMatch) return item;

            const nextFlags = uidMatch ? withSeenFlag(item.flags) : null;
            let nextUnread = item.conversation_unread;
            if (nextUnread != null && toggledCount > 0) {
              const adjusted = seen
                ? Math.max(0, nextUnread - toggledCount)
                : nextUnread + toggledCount;
              if (adjusted !== nextUnread) {
                nextUnread = adjusted;
              }
            }
            if (!nextFlags && nextUnread === item.conversation_unread) {
              return item;
            }
            pageChanged = true;
            return {
              ...item,
              ...(nextFlags ? { flags: nextFlags } : {}),
              ...(nextUnread !== item.conversation_unread
                ? { conversation_unread: nextUnread }
                : {}),
            };
          });
          if (!pageChanged) return page;
          changed = true;
          return { ...page, messages };
        });
        return changed ? { ...data, pages } : data;
      },
    );

    queryClient.setQueriesData<InfiniteData<ThreadMembersResponse>>(
      { queryKey: ["thread-members"] },
      (data) => {
        if (!data?.pages?.length) return data;
        let changed = false;
        const pages = data.pages.map((page) => {
          let pageChanged = false;
          let pageUnreadDelta = 0;
          const messages = (page.messages ?? []).map((member) => {
            if (!sameMailbox(member.folder_enc, folder)) return member;
            if (!uidSet.has(member.uid)) return member;
            const nextFlags = withSeenFlag(member.flags);
            if (!nextFlags) return member;
            pageChanged = true;
            pageUnreadDelta += seen ? -1 : 1;
            return { ...member, flags: nextFlags };
          });
          if (!pageChanged) return page;
          changed = true;
          return {
            ...page,
            messages,
            unread_count: Math.max(0, page.unread_count + pageUnreadDelta),
          };
        });
        return changed ? { ...data, pages } : data;
      },
    );

    if (toggledCount > 0) {
      queryClient.setQueryData<{ folders: MailboxFolder[] }>(
        workspaceKeys.folders(mailboxScope),
        (current) => {
          if (!current?.folders?.length) return current;
          let changed = false;
          const foldersNext = current.folders.map((f) => {
            if (
              !sameMailbox(f.name_enc, folder) &&
              !sameMailbox(f.name, folder)
            ) {
              return f;
            }
            if (f.unseen == null) return f;
            const nextUnseen = Math.max(
              0,
              f.unseen + (seen ? -toggledCount : toggledCount),
            );
            if (nextUnseen === f.unseen) return f;
            changed = true;
            return { ...f, unseen: nextUnseen };
          });
          return changed ? { ...current, folders: foldersNext } : current;
        },
      );
    }
  };

  const invalidateReadState = (folder: string) => {
    void queryClient.invalidateQueries({ queryKey: ["webmail", "messages"] });
    void queryClient.invalidateQueries({ queryKey: workspaceKeys.foldersAll });
    void queryClient.invalidateQueries({
      queryKey: ["webmail", "detail", folder],
    });
    void threadApi.refetch();
  };

  const applyOptimisticFlaggedState = (
    folder: string,
    uids: number[],
    flagged: boolean,
  ) => {
    const uidSet = new Set(uids);
    if (uidSet.size === 0) return;

    const withFlagged = (existingFlags: string[] | undefined) => {
      const base = existingFlags || [];
      const hasFlag = base.includes("\\Flagged");
      if (flagged === hasFlag) return null;
      return flagged
        ? [...base, "\\Flagged"]
        : base.filter((f) => f !== "\\Flagged");
    };

    queryClient.setQueriesData<MessageDetailResult | null>(
      { queryKey: ["webmail", "detail", folder] },
      (current) => {
        if (!current?.message || !uidSet.has(current.message.uid)) {
          return current;
        }
        const nextFlags = withFlagged(current.message.flags);
        return nextFlags
          ? { ...current, message: { ...current.message, flags: nextFlags } }
          : current;
      },
    );

    queryClient.setQueriesData<InfiniteData<MailboxListResponse>>(
      { queryKey: ["webmail", "messages"] },
      (data) => {
        if (!data?.pages?.length) return data;
        let changed = false;
        const pages = data.pages.map((page) => {
          let pageChanged = false;
          const messages = (page.messages ?? []).map((item) => {
            if (!sameMailbox(item.folder_enc ?? activeFolder, folder)) {
              return item;
            }
            if (!uidSet.has(item.uid)) return item;
            const nextFlags = withFlagged(item.flags);
            if (!nextFlags) return item;
            pageChanged = true;
            return { ...item, flags: nextFlags };
          });
          if (!pageChanged) return page;
          changed = true;
          return { ...page, messages };
        });
        return changed ? { ...data, pages } : data;
      },
    );

    queryClient.setQueriesData<InfiniteData<ThreadMembersResponse>>(
      { queryKey: ["thread-members"] },
      (data) => {
        if (!data?.pages?.length) return data;
        let changed = false;
        const pages = data.pages.map((page) => {
          let pageChanged = false;
          const messages = (page.messages ?? []).map((member) => {
            if (!sameMailbox(member.folder_enc, folder)) return member;
            if (!uidSet.has(member.uid)) return member;
            const nextFlags = withFlagged(member.flags);
            if (!nextFlags) return member;
            pageChanged = true;
            return { ...member, flags: nextFlags };
          });
          if (!pageChanged) return page;
          changed = true;
          return { ...page, messages };
        });
        return changed ? { ...data, pages } : data;
      },
    );
  };

  const flagUids = async (uids: number[], add: string[], remove: string[]) => {
    if (uids.length === 0 || isScheduledView) return;
    // Stale-selection filter via the shared predicate: only uids still
    // present for the browsing folder may be flagged (no same-uid
    // cross-box writes).
    uids = uids.filter((uid) => currentFolderUidAllowed(uid, activeFolder));
    if (uids.length === 0) return;
    const togglingSeen = add.includes("\\Seen") || remove.includes("\\Seen");
    const togglingFlagged =
      add.includes("\\Flagged") || remove.includes("\\Flagged");
    if (togglingSeen) {
      applyOptimisticSeenState(activeFolder, uids, add.includes("\\Seen"));
    }
    if (togglingFlagged) {
      applyOptimisticFlaggedState(
        activeFolder,
        uids,
        add.includes("\\Flagged"),
      );
    }
    try {
      await flagMessages(activeFolder, {
        uids,
        add,
        remove,
        uid_validity: listValidity,
      });
    } finally {
      if (togglingSeen) {
        invalidateReadState(activeFolder);
      } else {
        refetchMessages();
        if (
          sameMailbox(readingFolder, activeFolder) &&
          selectedUid !== null &&
          uids.includes(selectedUid)
        )
          refetchDetail();
      }
    }
  };

  const handleToggleStar = async (uid: number, folderEncHint?: string) => {
    // Unknown provenance: no folder to address a write to (Backend audit).
    if (derivedUnknown) return;
    // §11-5 stack scope: resolve only by the full (folder, uid) identity
    // so a same-numbered uid in another folder can never be mis-targeted;
    // cross-box members (Sent) are flagged through their own folder.
    const member = findStackMember(uid, folderEncHint);
    if (member) {
      // Write safety: a member whose folder is unknown (malformed/legacy
      // members payload, no list row) must never default to the origin
      // box — refuse instead of risking the wrong copy (Backend audit).
      // API members without a folder never inherit the browsing box just
      // because a same-numbered list row exists (PM provenance rule).
      const fromApiMembers =
        useApiMembers && threadApi.members.some((m) => m.uid === uid);
      const isLoadedRow =
        !fromApiMembers &&
        messages.some(
          (m) =>
            m.uid === uid &&
            sameMailbox(m.folder_enc ?? activeFolder, activeFolder),
        );
      if (member.folder_enc == null && !isLoadedRow) return;
      const folderEnc = member.folder_enc ?? activeFolder;
      const detailMatches =
        selectedUid !== null &&
        uid === selectedUid &&
        sameMailbox(readingFolder, folderEnc) &&
        messageDetail != null;
      const isStarred = (
        (detailMatches ? messageDetail.flags : member.flags) ?? []
      ).includes("\\Flagged");
      applyOptimisticFlaggedState(folderEnc, [uid], !isStarred);
      await flagMessages(folderEnc, {
        uids: [uid],
        add: isStarred ? [] : ["\\Flagged"],
        remove: isStarred ? ["\\Flagged"] : [],
        uid_validity: member.uid_validity,
      });
      threadApi.refetch();
      if (sameMailbox(folderEnc, activeFolder)) {
        refetchMessages();
        if (selectedUid !== null && uid === selectedUid) refetchDetail();
      }
      return;
    }
    const msg = messages.find((m: MessageSummary) => m.uid === uid);
    const detailMatches =
      selectedUid !== null &&
      uid === selectedUid &&
      sameMailbox(readingFolder, activeFolder) &&
      messageDetail != null;
    if (!msg && !detailMatches) return;
    const isStarred = (
      (detailMatches ? messageDetail.flags : msg?.flags) ?? []
    ).includes("\\Flagged");
    await flagUids(
      [uid],
      isStarred ? [] : ["\\Flagged"],
      isStarred ? ["\\Flagged"] : [],
    );
  };

  const handleToggleRead = async (uid: number) => {
    const msg = messages.find((m: MessageSummary) => m.uid === uid);
    if (!msg) return;
    const isSeen = (msg.flags ?? []).includes("\\Seen");
    await flagUids([uid], isSeen ? [] : ["\\Seen"], isSeen ? ["\\Seen"] : []);
  };

  const targetUids = (explicit?: number[]) => {
    if (explicit && explicit.length > 0) return explicit;
    const checked = selectionRef.current?.selected() ?? [];
    if (checked.length > 0) return checked;
    if (cursorUid !== null) return [cursorUid];
    if (selectedUid !== null) return [selectedUid];
    return [];
  };

  const moveSpecialFrom = async (
    source: string,
    uids: number[],
    validity: number | undefined,
    flag: "\\Archive" | "\\Trash",
    fallbackName: string,
    labelKey: string,
  ) => {
    if (!uids.length || !validity) return false;
    if (flag === "\\Trash" && isTrashMailbox(folders, source)) {
      setPendingPermanent({ folder: source, validity, uids });
      return false;
    }
    try {
      if (flag === "\\Trash")
        return await transfer(source, uids, validity, "trash");
      const moved = await moveToSpecialFolder(
        folders,
        source,
        uids,
        validity,
        flag,
        fallbackName,
        {
          createFolder: createMailboxFolder,
          move: moveMessages,
          reloadFolders: async () =>
            (await refetchFolders()).data?.folders ?? folders,
        },
      );
      if (!moved) throw new Error("Move was not confirmed");
      finishRemoval(source, uids, validity);
      invalidateMailAfterMutation();
      showMoved(t(labelKey), moved.undo);
      return true;
    } catch (error) {
      invalidateMailAfterMutation();
      reportMutationError(error);
      return false;
    }
  };

  const handleMoveSpecial = async (
    flag: "\\Archive" | "\\Trash",
    fallbackName: string,
    labelKey: string,
    explicit?: number[],
  ) => {
    if (isScheduledView) return;
    const uids = targetUids(explicit).filter((uid) =>
      currentFolderUidAllowed(uid, activeFolder),
    );
    return moveSpecialFrom(
      activeFolder,
      uids,
      listValidity,
      flag,
      fallbackName,
      labelKey,
    );
  };

  const confirmPermanentDelete = async () => {
    const target = pendingPermanent;
    setPendingPermanent(null);
    if (!target) return;
    try {
      const result = await deleteMessages(target.folder, {
        uids: target.uids,
        uid_validity: target.validity,
        expunge: true,
      });
      if (!result.expunged) throw new Error("Expunge was not confirmed");
      finishRemoval(target.folder, target.uids, target.validity);
    } catch (error) {
      reportMutationError(error);
    } finally {
      invalidateMailAfterMutation();
    }
  };

  const handleDeleteMessage = (uid: number, folderEncHint?: string) => {
    if (derivedUnknown) return;
    const member = findStackMember(uid, folderEncHint);
    const source = member?.folder_enc ?? folderEncHint ?? activeFolder;
    if (!member?.folder_enc && !currentFolderUidAllowed(uid, source)) return;
    void moveSpecialFrom(
      source,
      [uid],
      member?.uid_validity ??
        (sameMailbox(source, activeFolder) ? listValidity : undefined),
      "\\Trash",
      "Trash",
      "webmail_next.folder_trash",
    );
  };

  // --- P1-1: row context menu — reuses the P0 semantic handlers. ---
  // Composite resolution anchored on the RIGHT-CLICKED row's own folder —
  // never on the box being read (UIUX: reading Sent then right-clicking
  // INBOX must reply to the INBOX copy).
  const contextRow = (uid: number, folderEnc?: string) => {
    if (folderEnc != null) {
      // Known target box: exact match or NOTHING — never substitute a
      // same-uid copy from another box (UIUX release blocker).
      return messages.find(
        (m: MessageSummary) =>
          m.uid === uid && sameMailbox(m.folder_enc ?? activeFolder, folderEnc),
      );
    }
    return messages.find((m: MessageSummary) => m.uid === uid);
  };

  const composeFromRow = async (
    uid: number,
    folderEnc: string | undefined,
    action: "reply" | "forward",
  ) => {
    const row = contextRow(uid, folderEnc);
    if (!row || (isCrossFolder && !row.folder_enc)) return;
    const source = row.folder_enc ?? activeFolder;
    const validity =
      row.uid_validity ??
      (sameMailbox(source, activeFolder) ? listValidity : undefined);
    if (!validity) return reportMutationError();
    const signal = beginComposeSource();
    try {
      const detail = await getMessage(source, uid, {
        uidValidity: validity,
        signal,
      });
      if (signal.aborted) return;
      if (detail.uid !== uid || detail.uid_validity !== validity)
        throw new Error("Message identity changed");
      if (action === "reply") handleReply(detail);
      else handleForward({ ...detail, folder_enc: source });
    } catch (error) {
      if (!signal.aborted) reportMutationError(error);
    }
  };

  const contextHandlers: RowContextMenuActionHandlers = {
    onOpen: (uid, folderEnc) => {
      const msg = contextRow(uid, folderEnc);
      if (!msg) return;
      openMessage(uid, folderEnc, false, false, true);
    },
    onReply: (uid, folderEnc) => void composeFromRow(uid, folderEnc, "reply"),
    onForward: (uid, folderEnc) =>
      void composeFromRow(uid, folderEnc, "forward"),
    // Folder-scoped write guards: the menu captured the right-clicked
    // row's folder at open time; at CLICK time every target must still
    // resolve exact-or-nothing in the BROWSING folder. A background
    // refresh that removed the row (leaving another box's same-uid copy)
    // must turn these into no-ops (Backend audit).
    onArchive: (uids, folderEnc) => {
      if (!contextWritesAllowed(uids, folderEnc)) return;
      void handleMoveSpecial(
        "\\Archive",
        "Archive",
        "webmail_next.folder_archive",
        uids,
      );
    },
    onDelete: (uids, folderEnc) => {
      if (!contextWritesAllowed(uids, folderEnc)) return;
      void handleMoveSpecial(
        "\\Trash",
        "Trash",
        "webmail_next.folder_trash",
        uids,
      );
    },
    onToggleRead: (uid, folderEnc) => {
      if (!contextWritesAllowed([uid], folderEnc)) return;
      void handleToggleRead(uid);
    },
    onMoveTo: (uids, folder, folderEnc) => {
      if (!contextWritesAllowed(uids, folderEnc)) return;
      void handleMoveToFolder(folder, uids);
    },
  };

  /** Exact-or-nothing validation for folder-scoped menu writes. */
  /** Shared single-uid provenance predicate (Backend rec): a uid passes
   * only if it still resolves to the browsing folder in CURRENT data, its
   * folder is known (cross-folder rows without folder_enc are unknown and
   * rejected), and no conflicting same-uid copy exists in another box. */
  const currentFolderUidAllowed = (
    uid: number,
    sourceFolderEnc?: string,
  ): boolean => {
    const enc = sourceFolderEnc ?? activeFolder;
    if (!sameMailbox(enc, activeFolder)) return false; // writes are folder-scoped
    const rows = messages.filter((m) => m.uid === uid);
    if (rows.length === 0) return false;
    return rows.every((m) =>
      m.folder_enc != null ? sameMailbox(m.folder_enc, enc) : !isCrossFolder,
    );
  };

  const contextWritesAllowed = (uids: number[], folderEnc?: string) => {
    const sourceFolderEnc = folderEnc ?? activeFolder;
    return uids.every((uid) => currentFolderUidAllowed(uid, sourceFolderEnc));
  };

  /** Move UIDs to an arbitrary folder by enc; same pipeline as bulk move. */
  const handleMoveToFolder = async (
    folder: ContextMenuFolder | { name: string; name_enc: string },
    uids?: number[],
  ) => {
    let targets = uids ?? targetUids();
    // Stale-selection filter via the shared predicate (drag/drop + move
    // end): vanished/unknown uids are dropped before the request.
    targets = targets.filter((uid) =>
      currentFolderUidAllowed(uid, activeFolder),
    );
    // Restore original early-exit guards (empty/scheduled/no validity).
    if (targets.length === 0 || isScheduledView || !listValidity) return;
    const source = activeFolder;
    if (sameMailbox(source, folder.name_enc)) return;
    if (
      isTrashMailbox(folders, source) &&
      isTrashMailbox(folders, folder.name_enc)
    )
      return;
    try {
      if (isTrashMailbox(folders, source)) {
        return await transfer(
          source,
          targets,
          listValidity,
          "restore",
          folder.name_enc,
        );
      }
      if (isTrashMailbox(folders, folder.name_enc)) {
        return await transfer(source, targets, listValidity, "trash");
      }
      const response = await moveMessages(source, {
        uids: targets,
        to: folder.name,
        uid_validity: listValidity,
      });
      const undo = moveUndoFromResponse(
        source,
        folder.name_enc,
        targets,
        response,
      );
      finishRemoval(source, targets, listValidity);
      invalidateMailAfterMutation();
      const targetMsg = messages.find((m: MessageSummary) =>
        targets.includes(m.uid),
      );
      const sender = targetMsg?.from?.[0]?.email || "";
      const ruleSuggestion = sender
        ? { sender, folder: decodeFolderName(folder.name) }
        : null;
      showMoved(decodeFolderName(folder.name), undo, ruleSuggestion);
      return true;
    } catch (error) {
      invalidateMailAfterMutation();
      reportMutationError(error);
      return false;
    }
  };

  // --- P1-2: drop UIDs from the list onto a rail folder. ---
  const dragTarget = useRef<BatchTarget | null>(null);
  const handleDropUids = async (folderEnc: string) => {
    const target = dragTarget.current;
    dragTarget.current = null;
    if (
      !target ||
      sameMailbox(target.conversationScope?.folder, folderEnc) ||
      (!target.snapshot &&
        target.refs?.every((ref) => sameMailbox(ref.folder_enc, folderEnc)))
    )
      return false;
    await bulk.execute(
      "move",
      target,
      folderEnc,
      getFolderDisplayName(folderEnc, folders, t),
    );
    return true;
  };

  // --- P1-7: folder management. ---
  const [folderActionError, setFolderActionError] = useState(false);

  const noteFolderActionError = () => {
    setFolderActionError(true);
    window.setTimeout(() => setFolderActionError(false), 4000);
  };

  const handleCreateFolder = async (name: string) => {
    try {
      const created = await createMailboxFolder(name);
      const refreshed = await refetchFolders();
      const list = refreshed.data?.folders ?? [];
      return (
        list.find(
          (f) =>
            f.name_enc === created.name_enc ||
            f.name === (created.name ?? name),
        ) ??
        created.folder ??
        (created.name_enc
          ? {
              name: created.name ?? name,
              name_enc: created.name_enc,
              delimiter: "/",
            }
          : null)
      );
    } catch {
      noteFolderActionError();
      return null;
    }
  };

  /** Rename/delete require the folder's uid_validity, which LIST does not
   * carry; a one-message probe retrieves the authoritative generation. */
  const probeFolderValidity = async (nameEnc: string): Promise<number> => {
    const page = await listMessages(nameEnc, { limit: 1 });
    return page.uid_validity ?? 0;
  };

  const handleRenameFolder = async (nameEnc: string, name: string) => {
    try {
      const validity = await probeFolderValidity(nameEnc);
      if (!validity) throw new Error("NO_VALIDITY");
      const renamed = await renameMailboxFolder(nameEnc, name, validity);
      await refetchFolders();
      if (sameMailbox(currentView.current.activeFolder, nameEnc)) {
        setActiveFolder(renamed.name_enc ?? renamed.folder?.name_enc ?? name);
      }
      return true;
    } catch {
      noteFolderActionError();
      return false;
    }
  };

  const handleDeleteFolder = async (nameEnc: string) => {
    try {
      const validity = await probeFolderValidity(nameEnc);
      if (!validity) throw new Error("NO_VALIDITY");
      await deleteMailboxFolder(nameEnc, validity);
      await refetchFolders();
      if (sameMailbox(currentView.current.activeFolder, nameEnc))
        setActiveFolder(inboxEnc);
      return true;
    } catch {
      noteFolderActionError();
      return false;
    }
  };

  /** Delete confirmation: states the server contract — the folder moves to a
   * recoverable namespace and must be empty (FOLDER_NOT_EMPTY otherwise). */
  const renderFolderDeleteConfirm = ({
    open,
    folderName,
    onCancel,
    onConfirm,
  }: {
    open: boolean;
    folderName: string;
    onCancel: () => void;
    onConfirm: () => void;
  }) => {
    if (!open) return null;
    return (
      <div className="fixed inset-0 z-[70] flex items-center justify-center bg-black/30">
        <div
          role="dialog"
          aria-modal="true"
          data-testid="folder-delete-dialog"
          className="bg-[var(--vellum-surface,var(--vellum-surface))] border border-[var(--vellum-border,var(--vellum-border))] rounded-lg p-4 w-80"
        >
          <p className="text-sm text-[var(--vellum-ink)]">
            {t("webmail_next.folder_delete_body", {
              folder: decodeFolderName(folderName),
            })}
          </p>
          <p className="mt-2 text-xs text-[var(--vellum-ink-secondary)]">
            {t("webmail_next.folder_delete_note")}
          </p>
          <div className="mt-4 flex justify-end gap-2">
            <button
              type="button"
              data-testid="folder-delete-cancel"
              className="text-xs px-3 py-1.5 rounded border border-[var(--vellum-border,var(--vellum-border))]"
              onClick={onCancel}
            >
              {t("webmail_next.permanent_delete_cancel")}
            </button>
            <button
              type="button"
              data-testid="folder-delete-confirm"
              className="text-xs px-3 py-1.5 bg-[var(--vellum-danger-strong)] text-white rounded"
              onClick={onConfirm}
            >
              {t("webmail_next.delete_folder")}
            </button>
          </div>
        </div>
      </div>
    );
  };

  const replySubject = (subject: string) =>
    subject.toLowerCase().startsWith("re:") ? subject : `Re: ${subject}`;

  const prepareReply = async (msg: ReplySource, replyAll: boolean) => {
    const identities = await Promise.resolve()
      .then(() => listMailboxIdentities())
      .then((result) => result.identities ?? [])
      .catch(() => []);
    const own = new Set(
      [getMailboxAddress(), ...identities.map((identity) => identity.address)]
        .filter(Boolean)
        .map((address) => address?.toLowerCase()),
    );
    const seen = new Set(own);
    const collect = (addresses?: ReplySource["from"]) =>
      (addresses ?? []).flatMap(({ email }) => {
        const key = email?.trim().toLowerCase();
        if (!key || seen.has(key)) return [];
        seen.add(key);
        return [email.trim()];
      });
    const authors = msg.reply_to?.length ? msg.reply_to : msg.from;
    const to = collect(authors);
    if (replyAll && to.length === 0) to.push(...collect(msg.to));
    const cc = replyAll ? collect([...(msg.to ?? []), ...(msg.cc ?? [])]) : [];
    const preferences = mailboxSettings?.preferences;
    const matched =
      preferences?.reply_identity === "default"
        ? undefined
        : [...(msg.to ?? []), ...(msg.cc ?? []), ...(msg.from ?? [])].find(
            ({ email }) => own.has(email?.toLowerCase()),
          )?.email;
    const preferred = preferences?.default_from;
    const from =
      matched ||
      (typeof preferred === "string" && own.has(preferred.toLowerCase())
        ? preferred
        : undefined);
    const { quotedHtml: html, quotedText: text } = buildReplyQuote(msg);
    return {
      from,
      to,
      cc,
      bcc: [],
      subject: replySubject(msg.subject),
      html,
      text,
      inReplyTo: msg.message_id,
    };
  };

  const openInlineReply = (msg: ReplySource, all = false) => {
    const signal = beginComposeSource();
    void prepareReply(msg, all).then((draft) => {
      if (!signal.aborted) setInlineReply(draft);
    });
  };

  const openInlineReplyAll = (msg: ReplySource) => openInlineReply(msg, true);

  const [reschedulingId, setReschedulingId] = useState<number | null>(null);
  const [rescheduleValue, setRescheduleValue] = useState("");

  const handleBulkLabel = async (uids: number[], keyword: string) => {
    if (uids.length === 0 || !listValidity) return;
    try {
      await flagMessages(activeFolder, {
        uids,
        uid_validity: listValidity,
        add: [keyword],
        remove: [],
      });
      refetchMessages();
      refetchDetail();
    } catch {
      setMoveNotice(t("error.INTERNAL"));
    }
  };

  const handleBulkSnooze = async (uids: number[], untilIso: string) => {
    if (uids.length === 0) return;
    try {
      await Promise.all(
        uids.map((uid) =>
          createMailboxSnooze({
            folder_enc: activeFolder,
            uid,
            snooze_until: untilIso,
          }),
        ),
      );
      if (selectedUid !== null && uids.includes(selectedUid)) clearReading();
      invalidateMailAfterMutation();
      void snoozesQuery.refetch();
      showMoved(t("webmail_next.folder_snoozed", "Snoozed"));
    } catch {
      setMoveNotice(t("error.INTERNAL"));
    }
  };

  const handleToggleLabel = async (
    uid: number,
    keyword: string,
    active: boolean,
    folderEncHint?: string,
  ) => {
    const targetFolder = folderEncHint || readingFolder || activeFolder;
    try {
      await flagMessages(targetFolder, {
        uids: [uid],
        uid_validity: messageDetail?.uid_validity ?? opened?.validity,
        add: active ? [] : [keyword],
        remove: active ? [keyword] : [],
      });
      refetchMessages();
      refetchDetail();
    } catch {
      setMoveNotice(t("error.INTERNAL"));
    }
  };

  const handleSnoozeMessage = async (
    uid: number,
    untilIso: string,
    folderEncHint?: string,
  ) => {
    const targetFolder = folderEncHint || readingFolder || activeFolder;
    try {
      await createMailboxSnooze({
        folder_enc: targetFolder,
        uid,
        snooze_until: untilIso,
      });
      if (selectedUid === uid) clearReading();
      invalidateMailAfterMutation();
      void snoozesQuery.refetch();
      showMoved(t("webmail_next.folder_snoozed", "Snoozed"));
    } catch {
      setMoveNotice(t("error.INTERNAL"));
    }
  };

  const buildReplyQuote = (msg: ReplySource) => {
    const from = msg.from?.[0]?.name
      ? `${msg.from[0].name} <${msg.from[0].email}>`
      : msg.from?.[0]?.email || "";
    // REVIEW-UIUX-014: same 24-hour clock as the list/reading panes.
    const dateStr = msg.date ? formatFullDate(msg.date, i18n.language) : "";
    const quoteHeader = `On ${dateStr}, ${from} wrote:`;
    const escapeText = (text: string) =>
      text.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
    const bodyHtml =
      msg.html ||
      (msg.text ? `<p>${escapeText(msg.text).replace(/\n/g, "<br>")}</p>` : "");
    const quotedHtml = `<p><br></p><div class="urmail-quoted-message"><p>${escapeText(quoteHeader)}</p><blockquote style="border-left: 2px solid #ccc; padding-left: 8px; margin-left: 8px;">${bodyHtml}</blockquote></div>`;
    const quotedText = msg.text
      ? `\n\n---\n${from}\n\n${msg.text.replace(/^/gm, "> ")}`
      : "";
    return { quotedHtml, quotedText };
  };

  type ReplySource = Pick<
    MessageDetail,
    | "from"
    | "reply_to"
    | "to"
    | "cc"
    | "subject"
    | "date"
    | "text"
    | "html"
    | "message_id"
  >;

  const openReplyDock = (msg: ReplySource, replyAll: boolean) => {
    const signal = beginComposeSource();
    void prepareReply(msg, replyAll).then((draft) => {
      if (signal.aborted) return;
      openCompose(
        draft.to,
        draft.subject,
        draft.cc,
        draft.html,
        draft.text,
        draft.inReplyTo,
        [],
        undefined,
        undefined,
        draft.from,
      );
    });
  };

  const handleReply = (msg: ReplySource) => openReplyDock(msg, false);
  const handleReplyAll = (msg: ReplySource) => openReplyDock(msg, true);

  // Forward intentionally opens a fresh thread: per product decision (PM,
  // 2026-11-17) the forwarded copy must NOT carry in_reply_to, so it stays
  // out of the original conversation stack — matching mainstream clients.
  const handleForward = (msg: ReplySource & Partial<MessageDetail>) => {
    const signal = beginComposeSource();
    const subject = msg.subject.toLowerCase().startsWith("fwd:")
      ? msg.subject
      : `Fwd: ${msg.subject}`;
    const { quotedHtml, quotedText } = buildReplyQuote(msg);
    if (msg.uid && (msg.attachments?.length || msg.attachments_capped)) {
      void attachmentsToOutgoing(
        msg.folder_enc || readingFolder,
        msg.uid,
        msg.uid_validity,
        msg.attachments,
        signal,
        msg.attachments_capped,
      )
        .then((outgoing) => {
          if (signal.aborted) return;
          openCompose(
            [],
            subject,
            [],
            quotedHtml,
            quotedText,
            undefined,
            outgoing,
          );
        })
        .catch(() => {
          if (!signal.aborted)
            setMoveNotice(t("page.webmail.forward_attachments_failed"));
        });
      return;
    }
    openCompose([], subject, [], quotedHtml, quotedText);
  };

  const loadedUids = () =>
    loadedUidsRef.current.length > 0
      ? loadedUidsRef.current
      : messages.map((message) => message.uid);

  const moveCursor = (delta: number) => {
    // Entry-based navigation: cross-folder results can hold the same
    // numeric uid from two boxes, and a bare-uid indexOf would stick on
    // the first copy, making j unable to advance past it (QA/UIUX).
    const entries = messages.map((message) => ({
      uid: message.uid,
      folder_enc: message.folder_enc,
    }));
    if (entries.length === 0) return;
    const currentKey = `${cursorFolderEnc ?? ""}:${cursorUid ?? ""}`;
    let index = entries.findIndex(
      (e) => `${e.folder_enc ?? ""}:${e.uid}` === currentKey,
    );
    if (index < 0) {
      // Prefer the entry of the folder being read when the cursor identity
      // is unset; an unset cursor starts just outside the list edge.
      const reading = entries.findIndex(
        (e) =>
          e.uid === cursorUid &&
          sameMailbox(e.folder_enc ?? activeFolder, readingFolder),
      );
      index = reading >= 0 ? reading : delta > 0 ? -1 : entries.length;
    }
    const next =
      entries[Math.min(entries.length - 1, Math.max(0, index + delta))];
    setCursorUid(next.uid);
    setCursorFolderEnc(
      next.folder_enc ?? (isCrossFolder ? null : activeFolder),
    );
  };

  const focusSearch = () => {
    document
      .querySelector<HTMLInputElement>('[data-testid="webmail-search-input"]')
      ?.focus();
  };

  const menuFolders = folders.map((folder) => ({
    name: folder.name,
    name_enc: folder.name_enc,
    displayName: getFolderDisplayName(folder.name_enc, folders, t),
  }));
  const bulk = useMailboxBulkActions({
    probe:
      opened?.validity && selectedUid
        ? {
            folder_enc: readingFolder,
            uid: selectedUid,
            uid_validity: opened.validity,
          }
        : undefined,
    onSettled: () => {
      invalidateMailAfterMutation();
      void queryClient.invalidateQueries({
        queryKey: ["webmail", "detail"],
        refetchType: "active",
      });
    },
    archive: resolveSpecialFolder(folders, "\\Archive", "Archive")?.name_enc,
    onApplied: (action, refs, destination) => {
      selectionRef.current?.remove(refs);
      const moved = ["archive", "trash", "move", "expunge"].includes(action);
      const groups = new Map<string, number[]>();
      for (const ref of refs) {
        if (moved && sameMailbox(ref.folder_enc, destination)) continue;
        const key = JSON.stringify([ref.folder_enc, ref.uid_validity]);
        const group = groups.get(key) ?? [];
        group.push(ref.uid);
        groups.set(key, group);
      }
      for (const [key, uids] of groups) {
        const [folder, validity] = JSON.parse(key) as [string, number];
        if (moved) finishRemoval(folder, uids, validity);
        else
          for (const uid of uids)
            void queryClient.invalidateQueries({
              queryKey: ["webmail", "detail", folder, uid],
            });
      }
    },
  });

  const onShortcut = useCallback(
    (action: ShortcutAction) => {
      const batchShortcut: Partial<Record<ShortcutAction, BulkAction>> = {
        archive: "archive",
        trash: "trash",
        "toggle-star": "star",
        "mark-read": "read",
        "mark-unread": "unread",
      };
      const batchAction = batchShortcut[action];
      if (batchAction && selectionRef.current?.run(batchAction)) return;
      if (
        batchAction &&
        messageListData?.conversation_mode === "indexed" &&
        cursorUid !== null
      ) {
        const source = cursorFolderEnc ?? activeFolder;
        const onCard =
          opened?.uid === cursorUid &&
          sameMailbox(opened.folder, source) &&
          (Boolean(
            document.activeElement?.closest(
              '[data-testid="webmail-reading-pane"]',
            ),
          ) ||
            !sameMailbox(source, activeFolder));
        if (onCard && opened?.validity) {
          const star = action === "toggle-star";
          if (star && !messageDetail) return;
          void bulk.execute(
            star && (messageDetail?.flags ?? []).includes("\\Flagged")
              ? "unstar"
              : batchAction,
            {
              refs: [
                {
                  folder_enc: opened.folder,
                  uid: opened.uid,
                  uid_validity: opened.validity,
                },
              ],
              label: getFolderDisplayName(opened.folder, folders, t),
            },
          );
          return;
        }
        if (
          selectionRef.current?.runRow(
            cursorUid,
            source,
            batchAction,
            action === "toggle-star",
          )
        )
          return;
      }
      if (action === "cursor-next") moveCursor(1);
      else if (action === "cursor-prev") moveCursor(-1);
      else if (action === "open") {
        if (cursorUid != null) {
          // Unknown-provenance cursor rows (cross-folder, no folder) are
          // refused by openMessage itself; pass the flag through.
          openMessage(
            cursorUid,
            cursorFolderEnc ?? undefined,
            false,
            isCrossFolder && cursorFolderEnc == null,
            true,
          );
        } else {
          // First-row fallback must also skip unknown-provenance rows:
          // they are refused and must not fetch a guessed same-uid detail.
          const first = messages.find(
            (m) => !isCrossFolder || m.folder_enc != null,
          );
          if (first)
            openMessage(first.uid, first.folder_enc, false, false, true);
        }
      } else if (action === "toggle-check") {
        const uid = cursorUid ?? loadedUids()[0];
        if (uid == null) return;
        const folder =
          cursorUid != null
            ? cursorFolderEnc
            : (messages[0]?.folder_enc ??
              (isCrossFolder ? null : activeFolder));
        if (isCrossFolder && !folder) return;
        selectionRef.current?.toggle(uid, false, false, folder ?? undefined);
      } else if (action === "archive") {
        // Shortcut writes resolve their targets through the SAME folder
        // validation as menu writes: an unknown/foreign cursor or stale
        // selection must not fall back to the browsing box (Backend audit).
        if (!contextWritesAllowed(targetUids())) return;
        void handleMoveSpecial(
          "\\Archive",
          "Archive",
          "webmail_next.folder_archive",
        );
      } else if (action === "trash") {
        if (!contextWritesAllowed(targetUids())) return;
        void handleMoveSpecial("\\Trash", "Trash", "webmail_next.folder_trash");
      } else if (action === "toggle-star") {
        const uids = targetUids();
        if (!contextWritesAllowed(uids)) return;
        if (uids.length === 1) void handleToggleStar(uids[0]);
        else void flagUids(uids, ["\\Flagged"], []);
      } else if (action === "mark-read") {
        if (!contextWritesAllowed(targetUids())) return;
        void flagUids(targetUids(), ["\\Seen"], []);
      } else if (action === "mark-unread") {
        if (!contextWritesAllowed(targetUids())) return;
        void flagUids(targetUids(), [], ["\\Seen"]);
      } else if (action === "reply" && messageDetail)
        handleReply(messageDetail);
      else if (action === "reply-all" && messageDetail)
        handleReplyAll(messageDetail);
      else if (action === "forward" && messageDetail)
        handleForward(messageDetail);
      else if (action === "compose") openCompose([], "");
      else if (action === "focus-search") focusSearch();
      else if (action === "help") setIsHelpOpen(true);
      else if (action === "go-inbox") {
        setActiveFolder(inboxEnc);
        clearReading();
      } else if (action === "send") setSendNonce((nonce) => nonce + 1);
      else if (action === "close-compose") setIsComposeOpen(false);
      else if (action === "close-overlay") {
        if (isHelpOpen) setIsHelpOpen(false);
        else if (isSettingsOpen) setIsSettingsOpen(false);
        else if (selectedUid !== null) clearReading();
      } else if (action === "close-reading" && selectedUid !== null) {
        clearReading();
      }
    },
    // Handlers close over the latest list snapshot. Recreating the callback
    // is safe: the shortcut hook reads it from a ref.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [
      cursorUid,
      cursorFolderEnc,
      opened,
      messageListData?.conversation_mode,
      messageDetail,
      inboxEnc,
      isHelpOpen,
      isSettingsOpen,
      activeFolder,
      folders,
      listValidity,
      messages,
      selectedUid,
    ],
  );

  useMailboxShortcuts({
    composeOpen: isComposeOpen || activeModule !== "mail",
    overlayOpen: isHelpOpen || isSettingsOpen,
    onAction: onShortcut,
  });

  // Members of the selected message's thread that are present in the
  // currently loaded list pages (oldest → newest). Used by the reading
  // pane stack; count may be < server thread_count until PR-6 lands.
  // Data-derived provenance protection: keyboard reopen/auto-select/pill/
  // refresh can lose the openMessage flag, so the unknown state is ALSO
  // derived from CURRENT data (folderless row + cross-folder context).
  const derivedUnknown = useMemo(() => {
    if (selectedUid === null || !isCrossFolder) return false;
    // A trusted STACK origin (fromStack, folder matches what is being
    // read) legitimizes the copy even without folder_enc — a folderless
    // same-uid row must never disable legal stack-only navigation
    // (Backend contract §1).
    if (
      stackOrigin?.fromStack === true &&
      stackOrigin.uid === selectedUid &&
      sameMailbox(stackOrigin.folder_enc ?? activeFolder, readingFolder)
    )
      return false;
    const row =
      messages.find(
        (m) =>
          m.uid === selectedUid &&
          sameMailbox(m.folder_enc ?? activeFolder, readingFolder),
      ) ?? messages.find((m) => m.uid === selectedUid);
    return row != null && row.folder_enc == null;
  }, [
    messages,
    stackOrigin,
    selectedUid,
    readingFolder,
    activeFolder,
    isCrossFolder,
  ]);

  const threadMembers = useMemo(() => {
    if (selectedUid === null) return [] as MessageSummary[];
    if (derivedUnknown) {
      // Unknown provenance (derived): no fallback stack at all.
      return [] as MessageSummary[];
    }
    // STRICT composite selection: (readingFolder, uid) only; a folder-less
    // row is accepted solely in the single-box case (reading the browsing
    // folder). Substituting another box's same-uid row here would build
    // the §8 fallback stack from an unverified thread (Backend audit).
    const selected =
      messages.find(
        (m) =>
          m.uid === selectedUid &&
          sameMailbox(m.folder_enc ?? activeFolder, readingFolder),
      ) ??
      (sameMailbox(readingFolder, activeFolder)
        ? messages.find((m) => m.uid === selectedUid && m.folder_enc == null)
        : undefined);
    if (messageListData?.conversation_mode || !selected?.thread_id)
      return selected ? [selected] : [];
    // §8 fallback stack is a SINGLE-BOX safety net only: a selected row
    // from another box (or mixed compat data) never spawns a stack from
    // the loaded list — the reading pane stays single-message instead of
    // reusing an untrusted thread context (QA compat probe).
    const selectedBox = selected.folder_enc ?? activeFolder;
    if (!sameMailbox(selectedBox, activeFolder)) {
      return [selected];
    }
    const siblings = messages.filter(
      (m) =>
        m.thread_id === selected.thread_id &&
        sameMailbox(m.folder_enc ?? activeFolder, selectedBox),
    );
    return siblings.sort(
      (a, b) =>
        new Date(a.date || 0).getTime() - new Date(b.date || 0).getTime(),
    );
  }, [
    messages,
    derivedUnknown,
    selectedUid,
    readingFolder,
    activeFolder,
    messageListData?.conversation_mode,
  ]);

  // C1: cross-folder thread members (THREAD-MEMBERS-API-CONTRACT v1).
  // Anchored on the selected row's root; on error the stack falls back to
  // the loaded-page members above (§8), never going blank.
  const selectedRowInfo = useMemo(() => {
    if (selectedUid === null) return null;
    // Cross-folder search can hold the same numeric uid from two boxes —
    // anchor on the row whose folder matches the one being read. A stack
    // member that is NOT in the loaded list still anchors the members
    // query via stackOrigin: any known member (folder+uid) is a valid
    // origin (contract §1), so the stack survives opening a Sent-only
    // member (QA review).
    const exact = messages.find(
      (m) =>
        m.uid === selectedUid &&
        sameMailbox(m.folder_enc ?? activeFolder, readingFolder),
    );
    if (exact) return { row: exact, anchoredByOrigin: false };
    // The stack origin wins over a same-uid row of ANOTHER box: opening
    // Sent 148 while the INBOX 148 row still exists must anchor on Sent.
    if (
      stackOrigin !== null &&
      stackOrigin.uid === selectedUid &&
      sameMailbox(stackOrigin.folder_enc ?? activeFolder, readingFolder)
    ) {
      return {
        row: {
          uid: stackOrigin.uid,
          folder_enc: stackOrigin.folder_enc,
        } as MessageSummary,
        anchoredByOrigin: true,
      };
    }
    // Bare-uid fallback only for LEGACY rows without any folder identity
    // (single-box compat). A row that carries folder_enc is a different
    // box's copy when it did not match exactly — substituting it would send
    // the members query to the wrong box (UIUX precise sequence).
    const legacy = sameMailbox(readingFolder, activeFolder)
      ? (messages.find((m) => m.uid === selectedUid && m.folder_enc == null) ??
        null)
      : null;
    return legacy ? { row: legacy, anchoredByOrigin: false } : null;
  }, [messages, stackOrigin, selectedUid, readingFolder, activeFolder]);
  const selectedRow = selectedRowInfo?.row ?? null;
  const selectedRowAnchoredByOrigin =
    selectedRowInfo?.anchoredByOrigin ?? false;
  const conversation =
    selectedUid !== null &&
    messageListData?.conversation_mode === "indexed" &&
    opened?.conversationAnchor?.validity === listValidity
      ? opened?.conversationAnchor
      : undefined;
  const threadApi = useThreadMembers({
    conversationId: conversation?.id,
    uidValidity: conversation?.validity,
    originFolderEnc:
      conversation?.folder ??
      selectedRow?.folder_enc ??
      (selectedRow ? activeFolder : null),
    // Any known member anchors the thread query; list rows expose the
    // in-folder root as thread_id, stack-only members anchor on their uid.
    originUid:
      conversation?.uid ?? selectedRow?.thread_id ?? selectedRow?.uid ?? null,
    anchorUid: conversation?.uid ?? selectedRow?.uid ?? null,
    enabled: Boolean(
      !activeSourceFolder &&
      (conversation ||
        (!messageListData?.conversation_mode &&
          !opened?.conversationAnchor &&
          !derivedUnknown &&
          selectedRow &&
          (selectedRow.thread_id != null ||
            (selectedRowAnchoredByOrigin && stackOrigin?.fromStack)))),
    ),
  });
  const useApiMembers = threadApi.members.length > 0;
  const stackMembers: MessageSummary[] = useApiMembers
    ? threadApi.members
    : threadMembers;
  const runThreadAction = (action: "read" | "archive" | "trash") => {
    const label = activeQuery
      ? t("webmail_next.search_scope", {
          folder: folderDisplayName,
          query: activeQuery,
        })
      : folderDisplayName;
    if (conversation) {
      if (!conversation.revision) {
        setMoveNotice(t("webmail_next.conversation_scope_changed"));
        return;
      }
      void bulk.execute(action, {
        label,
        conversationScope: {
          folder: activeFolder,
          uid_validity: conversation.validity,
          conversation_revision: conversation.revision,
          q: activeQuery || undefined,
          conversation_ids: [threadApi.conversationId ?? conversation.id],
        },
      });
      return;
    }
    // Older servers can only safely apply a legacy thread action once its full scope is known.
    if (
      threadApi.isError ||
      !useApiMembers ||
      threadApi.bounded ||
      threadApi.hasMoreOlder ||
      threadApi.hasMoreNewer ||
      isCrossFolder ||
      activeQuery
    ) {
      setMoveNotice(t("webmail_next.conversation_scope_changed"));
      return;
    }
    const members = stackMembers.filter((m) =>
      sameMailbox(m.folder_enc ?? m.folder, activeFolder),
    );
    if (!members.length || members.some((m) => !m.uid_validity)) {
      reportMutationError();
      return;
    }
    void bulk.execute(action, {
      label,
      refs: members.map((m) => ({
        uid: m.uid,
        folder_enc: m.folder_enc ?? activeFolder,
        uid_validity: m.uid_validity!,
      })),
    });
  };
  const threadSummaryState: ThreadSummaryState = threadApi.isError
    ? "error"
    : threadApi.isLoadingEarlier
      ? "loading"
      : !threadApi.hasMoreOlder
        ? "done"
        : "idle";
  // §11-1 unread badge: server count when available, loaded members otherwise.
  const threadUnreadCount = useApiMembers
    ? threadApi.unreadCount
    : stackMembers.filter((m) => !(m.flags || []).includes("\\Seen")).length;
  // Composite identity of the expanded member (null → uid fallback).
  const expandedStackMember = stackMembers.find(
    (m) =>
      m.uid === selectedUid &&
      sameMailbox(m.folder_enc ?? activeFolder, readingFolder),
  );
  const threadExpandedKey =
    expandedStackMember?.folder_enc != null
      ? threadMemberKey(expandedStackMember)
      : null;
  const sentFolderName = folders.find((f) => f.flags?.includes("\\Sent"))?.name;

  const logout = () => {
    void deleteMailboxSession().finally(() => {
      clearMailboxSession();
      window.location.href = "/webmail/login";
    });
  };
  const radiusOption = themeOptions?.radius ?? "standard";
  const fontStackOption = themeOptions?.font_stack ?? "system";
  const sidebarLayoutOption = themeOptions?.layout?.sidebar ?? "full";
  const listRowLayoutOption = themeOptions?.layout?.list_row ?? "two_line";
  const readingPaneLayoutOption = themeOptions?.layout?.reading_pane ?? "flat";
  const topbarLayoutOption = themeOptions?.layout?.topbar ?? "standalone";
  const composeLayoutOption = themeOptions?.layout?.compose ?? "dock";

  return (
    <div
      className={
        embeddedInWorkspace
          ? "webmail-vellum-root h-full w-full min-w-0 flex-1 flex flex-col bg-[var(--vellum-ground)] text-[var(--vellum-ink)] overflow-hidden"
          : "webmail-vellum-root min-h-screen h-screen flex flex-col bg-[var(--vellum-ground)] text-[var(--vellum-ink)] overflow-hidden"
      }
      data-radius={radiusOption}
      data-font-stack={fontStackOption}
      data-layout-sidebar={sidebarLayoutOption}
      data-layout-list-row={listRowLayoutOption}
      data-layout-reading-pane={readingPaneLayoutOption}
      data-layout-topbar={topbarLayoutOption}
      data-layout-compose={composeLayoutOption}
    >
      {/* FE-001 platform brand consumption: the title is unified by the effect above (unread prefix + brand name); theme and favicon inject via BrandAppearance. */}
      {!embeddedInWorkspace && (
        <BrandAppearance brand={effectiveBrand} applyTitle={false} />
      )}
      {/* select-none stays on navigation, list rows and controls (they opt in
          individually); the reading-pane body must stay text-selectable for
          copy, so the workbench root must not disable selection globally. */}
      {/* 1. Global Header */}
      {!(embeddedInWorkspace && activeModule !== "mail") && (
        <WebmailHeader
          embeddedInWorkspace={embeddedInWorkspace}
          onLogout={logout}
          onOpenCommands={() => setIsCommandPaletteOpen(true)}
          onToggleRail={toggleRail}
          onRefresh={() => {
            refetchFolders();
            refetchMessages();
            refetchRules();
          }}
          searchQuery={searchDraft}
          onSearchChange={setSearchDraft}
          onSubmitSearch={submitSearch}
          density={effectiveDensity}
          onSetDensity={setDensity}
          isRefreshing={isRefetching}
          onOpenSettings={() => openSettingsTab("account")}
          onOpenContacts={() => setActiveModule("contacts")}
          onOpenCalendar={() => setActiveModule("calendar")}
          isAdvancedSearchOpen={isAdvancedSearchOpen}
          onOpenAdvancedSearch={() => setIsAdvancedSearchOpen((prev) => !prev)}
          onCloseAdvancedSearch={() => {
            setIsAdvancedSearchOpen(false);
            // REVIEW-UIUX-004: closing the panel over a failed search must not
            // leave the error state hosing the list; a healthy search keeps
            // its results.
            if (listError && searchPhase !== "idle") exitSearch();
          }}
          folders={folders}
          labels={labels}
          searchParams={searchParams}
          defaultFilterFolder={
            isScheduledView || isSnoozedView
              ? undefined
              : (folders.find((folder) =>
                  sameMailbox(folder.name_enc, activeFolder),
                )?.name_enc ?? activeFolder)
          }
          onApplyAdvancedSearch={handleApplyAdvancedSearch}
          themeMode={themeMode}
          onToggleTheme={() =>
            setThemeMode(themeMode === "dark" ? "light" : "dark")
          }
          desktopLayout={desktopLayout}
          onToggleDesktopLayout={() =>
            setDesktopLayout(desktopLayout === "split" ? "list" : "split")
          }
        />
      )}

      {bulk.feedback}
      {/* Vacation Active Top Banner */}
      {isVacationActive && (
        <div
          data-testid="vacation-active-banner"
          className="bg-[var(--vellum-warning-fill)] border-b border-[var(--vellum-warning-border)] text-[var(--vellum-warning-text)] px-4 py-2 text-xs flex items-center justify-between z-20 shrink-0"
        >
          <div
            className="flex items-center gap-2 cursor-pointer hover:underline"
            onClick={() => openSettingsTab("vacation")}
          >
            <Palmtree className="w-4 h-4 text-[var(--vellum-warning-strong)] shrink-0" />
            <span>
              {t(
                "webmail_next.vacation_banner_active",
                "Vacation autoresponder is currently active ({{from}} to {{until}})",
                {
                  from:
                    vacationFromStr ||
                    t("webmail_next.vacation_from_default", "today"),
                  until:
                    vacationUntilStr ||
                    t("webmail_next.vacation_until_default", "indefinite"),
                },
              )}
            </span>
          </div>
          <button
            data-testid="btn-quick-dismiss-vacation"
            type="button"
            onClick={handleQuickDisableVacation}
            className="text-xs font-semibold text-[var(--vellum-warning-text-strong)] hover:text-[var(--vellum-warning-text-deep)] underline ml-4 shrink-0"
          >
            {t("webmail_next.vacation_quick_disable", "Turn off")}
          </button>
        </div>
      )}

      {/* 2. Main Workbench Area: App Rail + 3-pane responsive layout */}
      <div
        className={`flex-1 flex overflow-hidden relative ${
          !embeddedInWorkspace ? "pb-14 md:pb-0" : ""
        }`}
      >
        {!embeddedInWorkspace && (
          <WebmailAppRail
            activeModule={activeModule}
            onSelectModule={(mod) => setActiveModule(mod)}
            onOpenSettings={() => openSettingsTab("account")}
            onOpenHelp={() => setIsHelpOpen(true)}
            onLogout={logout}
          />
        )}
        {activeModule === "calendar" ? (
          <WebmailCalendarWorkspace
            onBackToMail={() => setActiveModule("mail")}
            hideBackToMail={embeddedInWorkspace}
          />
        ) : activeModule === "contacts" ? (
          <Suspense fallback={null}>
            <WebmailContactsWorkspace
              onBackToMail={() => setActiveModule("mail")}
              onComposeTo={(addr) => {
                setActiveModule("mail");
                setComposeTo([addr]);
                setComposeCc([]);
                setComposeSubject("");
                setComposeInReplyTo(undefined);
                setComposeHtml("");
                setComposeText("");
                setComposeAttachments([]);
                setComposeUid(undefined);
                setComposeUidValidity(undefined);
                setComposeKey((k) => k + 1);
                setIsComposeOpen(true);
              }}
              onComposeMany={(addrs) => {
                setActiveModule("mail");
                setComposeTo(addrs);
                setComposeCc([]);
                setComposeSubject("");
                setComposeInReplyTo(undefined);
                setComposeHtml("");
                setComposeText("");
                setComposeAttachments([]);
                setComposeUid(undefined);
                setComposeUidValidity(undefined);
                setComposeKey((k) => k + 1);
                setIsComposeOpen(true);
              }}
              onViewCorrespondence={(email) => {
                setActiveModule("mail");
                clearReading();
                setSearchParams({});
                setSearchDraft(email);
                setSearchText(email);
                setDebouncedText(email);
                setDebouncedParams({});
                setSearchPhase("pending");
              }}
            />
          </Suspense>
        ) : (
          <>
            {mobileFoldersOpen && isCompactRailViewport && (
              <button
                type="button"
                aria-label={t("action.close")}
                onClick={() => setMobileFoldersOpen(false)}
                className="absolute inset-0 z-30 bg-black/20 lg:hidden"
              />
            )}
            {/* Pane 1: Navigation Rail (220px or 64px collapsed; drawer on < lg, persistent on >= lg) */}
            <div
              className={
                mobileFoldersOpen && isCompactRailViewport
                  ? "absolute left-0 inset-y-0 z-40 flex overflow-y-auto"
                  : "hidden lg:flex h-full shrink-0"
              }
            >
              <WebmailNavigationRail
                isCollapsed={!isCompactRailViewport && isRailCollapsed}
                activeFolder={activeFolder}
                onSelectFolder={(f) => {
                  userNavigatedFolderRef.current = true;
                  setMobileFoldersOpen(false);
                  // REVIEW-UIUX-004: navigating folders abandons any search —
                  // a failed search must never hijack the list area.
                  exitSearch();
                  setActiveFolder(f);
                  clearReading();
                  setSelectedSourceMsg(null);
                  setCursorUid(null);
                }}
                mailSourcesEnabled={mailSources.length > 0}
                mailSourceCanAdd={mailSourceCanAdd}
                mailSourceAccounts={mailSourceAccounts}
                mailSourceFoldersByAccount={mailSourceFoldersByAccount}
                mailSourceSectionLabel={
                  mailSources[0]
                    ? t(
                        mailSources[0].labelKey,
                        mailSources[0].fallbackLabel ?? "",
                      )
                    : undefined
                }
                onLoadMailSourceFolders={(sourceId, acctId) =>
                  void handleLoadMailSourceFolders(sourceId, acctId)
                }
                onSyncMailSourceAccount={(sourceId, acctId) =>
                  void handleSyncMailSourceAccount(sourceId, acctId)
                }
                syncingMailSourceKeys={syncingMailSourceKeys}
                onOpenMailSourceSettings={() => {
                  openSettingsTab(
                    embeddedInWorkspace
                      ? mailSourcePluginId
                        ? `plugin:${mailSourcePluginId}`
                        : "account"
                      : mailSourceSettingsTabId || "account",
                  );
                }}
                folders={folders}
                inboxUnread={inboxUnseen}
                quota={quota}
                onCompose={() => openCompose([], "")}
                onDropUids={handleDropUids}
                onFolderAction={(action, folder) => {
                  setMobileFoldersOpen(false);
                  void bulk.execute(action, {
                    folder: folder.nameEnc,
                    label: folder.name,
                  });
                }}
                onCreateFolder={handleCreateFolder}
                onRenameFolder={handleRenameFolder}
                onDeleteFolder={handleDeleteFolder}
                deleteConfirmSlot={renderFolderDeleteConfirm}
                labels={labels}
                activeLabelKeyword={
                  searchText.startsWith("label:")
                    ? searchText.slice("label:".length)
                    : null
                }
                onSelectLabel={(keyword) => {
                  const q = `label:${keyword}`;
                  setSearchDraft(q);
                  setSearchText(q);
                  setDebouncedText(q);
                  setSearchPhase("pending");
                }}
                onCreateLabel={async (name, colorIdx) => {
                  await createMailboxLabel({ name, color_idx: colorIdx });
                  void labelsQuery.refetch();
                }}
                onUpdateLabel={async (id, patch) => {
                  await updateMailboxLabel(id, patch);
                  void labelsQuery.refetch();
                }}
                onDeleteLabel={async (id) => {
                  await deleteMailboxLabel(id);
                  void labelsQuery.refetch();
                }}
              />
            </div>

            {/* Pane 2: Message List (resizable in split mode; full width in list mode or mobile) */}
            <div
              data-testid="webmail-message-list-pane"
              style={
                !isMobileViewport && desktopLayout === "split"
                  ? { width: `${listWidth}px` }
                  : undefined
              }
              className={`h-full min-w-0 border-r border-[var(--vellum-border)] bg-[var(--vellum-surface)] flex flex-col transition-all md:shrink-0 ${
                selectedUid
                  ? desktopLayout === "list"
                    ? "hidden"
                    : "hidden md:flex"
                  : desktopLayout === "list"
                    ? "flex-1"
                    : "flex-1 md:flex-none"
              }`}
            >
              {/* Active Filter Chips Bar */}
              <WebmailSearchFilterChips
                folders={folders}
                params={searchParams}
                onRemoveParam={handleRemoveFilterChip}
                onClearAll={handleClearAllFilters}
              />

              {searchPhase !== "idle" && (
                <div
                  data-testid="webmail-search-status"
                  role="status"
                  className="px-3 py-1.5 text-xs border-b border-[var(--vellum-border)] bg-[var(--vellum-surface-muted)] text-[var(--vellum-ink)] flex items-center justify-between"
                >
                  <span>
                    {searchPhase === "slow"
                      ? t("webmail_next.still_searching")
                      : t("webmail_next.searching")}
                  </span>
                  {searchPhase === "slow" && (
                    <button
                      type="button"
                      data-testid="webmail-search-cancel"
                      className="underline"
                      onClick={cancelSearch}
                    >
                      {t("webmail_next.cancel_search")}
                    </button>
                  )}
                </div>
              )}
              {searchCapped && (
                <div
                  data-testid="webmail-search-capped"
                  role="status"
                  className="px-3 py-1 text-xs text-[var(--vellum-ink-secondary)]"
                >
                  {t("webmail_next.search_capped", { count: messages.length })}
                </div>
              )}

              <WebmailErrorBoundary onReset={() => refetchMessages()}>
                {isSnoozedView ? (
                  <div
                    data-testid="webmail-snoozed-list"
                    className="p-4 space-y-2 text-xs text-[var(--vellum-ink-secondary)] overflow-y-auto"
                  >
                    {snoozesQuery.isPending && (
                      <span role="status">{t("state.loading")}</span>
                    )}
                    {snoozesQuery.isSuccess &&
                      (snoozesQuery.data.snoozes?.length ?? 0) === 0 && (
                        <div>
                          {t(
                            "webmail_next.snoozed_empty",
                            "No snoozed messages",
                          )}
                        </div>
                      )}
                    {(snoozesQuery.data?.snoozes ?? []).map((item) => (
                      <div
                        key={item.id}
                        data-testid={`snoozed-row-${item.id}`}
                        role="button"
                        tabIndex={0}
                        onClick={() => {
                          const targetFolder =
                            item.folder_enc || item.folder || "INBOX";
                          setActiveFolder(targetFolder);
                          openMessage(
                            item.uid,
                            targetFolder,
                            false,
                            false,
                            true,
                          );
                        }}
                        onKeyDown={(e) => {
                          if (e.key === "Enter" || e.key === " ") {
                            e.preventDefault();
                            const targetFolder =
                              item.folder_enc || item.folder || "INBOX";
                            setActiveFolder(targetFolder);
                            openMessage(
                              item.uid,
                              targetFolder,
                              false,
                              false,
                              true,
                            );
                          }
                        }}
                        className="p-3 rounded-lg border border-[var(--vellum-border)] bg-[var(--vellum-surface)] hover:bg-[var(--vellum-row-hover)] cursor-pointer flex items-center justify-between gap-2 transition-colors"
                      >
                        <div className="min-w-0 space-y-0.5">
                          <div className="flex items-center gap-2">
                            <span className="font-medium text-[var(--vellum-ink)] truncate">
                              {item.subject ||
                                t("webmail_next.no_subject", "(No subject)")}
                            </span>
                            <Badge
                              variant="secondary"
                              className="text-[10px] shrink-0"
                            >
                              {t(
                                `webmail_next.snooze_status_${item.status}`,
                                item.status,
                              )}
                            </Badge>
                          </div>
                          {(item.from_name || item.from_email) && (
                            <div className="text-[var(--vellum-ink-secondary)] truncate">
                              {item.from_name || item.from_email}
                            </div>
                          )}
                          <div className="text-[var(--vellum-ink-secondary)] tabular-nums truncate">
                            {formatFullDate(item.snooze_until, i18n.language)} ·{" "}
                            {item.folder} #{item.uid}
                          </div>
                        </div>
                        <button
                          type="button"
                          onClick={(e) => {
                            e.stopPropagation();
                            void cancelMailboxSnooze(item.id).then(() => {
                              void snoozesQuery.refetch();
                              invalidateMailAfterMutation();
                            });
                          }}
                          className="px-2.5 py-1 rounded border border-[var(--vellum-border-strong)] text-xs text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)] shrink-0"
                        >
                          {t("webmail_next.snooze_wake_now", "Wake now")}
                        </button>
                      </div>
                    ))}
                  </div>
                ) : isScheduledView ? (
                  <div
                    data-testid="webmail-scheduled-list"
                    className="p-4 space-y-2 text-xs text-[var(--vellum-ink-secondary)] overflow-y-auto"
                  >
                    {scheduledQuery.isError && (
                      <div role="alert" className="flex items-center gap-2">
                        {t("page.webmail.scheduled_list_failed")}
                        <button
                          type="button"
                          className="underline"
                          disabled={scheduledQuery.isFetching}
                          onClick={() => void scheduledQuery.refetch()}
                        >
                          {t("action.retry")}
                        </button>
                      </div>
                    )}
                    {scheduledQuery.isPending && (
                      <span role="status">{t("state.loading")}</span>
                    )}
                    {scheduledQuery.isSuccess &&
                      scheduledQuery.data.items.length === 0 &&
                      t("webmail_next.scheduled_empty")}
                    {scheduledQuery.data?.items.map((item) => (
                      <div
                        key={item.id}
                        data-testid={`scheduled-row-${item.id}`}
                        className="p-3 rounded-lg border border-[var(--vellum-border)] bg-[var(--vellum-surface)] space-y-2"
                      >
                        <div className="flex items-center justify-between gap-2">
                          <div className="min-w-0 space-y-0.5">
                            <div className="flex items-center gap-2">
                              <span className="font-medium text-[var(--vellum-ink)] truncate">
                                {item.subject ||
                                  t("webmail_next.no_subject", "(No subject)")}
                              </span>
                              <Badge
                                variant="secondary"
                                className="text-[10px] shrink-0"
                              >
                                {t(
                                  `webmail_next.scheduled_status_${item.status}`,
                                  item.status,
                                )}
                              </Badge>
                            </div>
                            {item.to_addrs && item.to_addrs.length > 0 && (
                              <div className="text-[var(--vellum-ink-secondary)] truncate">
                                {t("webmail_next.to_recipients", {
                                  recipients: item.to_addrs.join(", "),
                                })}
                              </div>
                            )}
                            <div className="text-[var(--vellum-ink-secondary)] tabular-nums">
                              {formatFullDate(item.send_at, i18n.language)}
                              <span className="sr-only">{item.send_at}</span>
                            </div>
                          </div>
                          {item.status === "pending" && (
                            <div className="flex items-center gap-1.5 shrink-0">
                              <button
                                type="button"
                                data-testid={`scheduled-reschedule-${item.id}`}
                                onClick={() => {
                                  if (reschedulingId === item.id) {
                                    setReschedulingId(null);
                                  } else {
                                    setReschedulingId(item.id);
                                    const dt = new Date(item.send_at);
                                    if (Number.isNaN(dt.getTime())) {
                                      setRescheduleValue(
                                        item.send_at.slice(0, 16),
                                      );
                                    } else {
                                      const pad = (n: number) =>
                                        String(n).padStart(2, "0");
                                      setRescheduleValue(
                                        `${dt.getFullYear()}-${pad(dt.getMonth() + 1)}-${pad(dt.getDate())}T${pad(dt.getHours())}:${pad(dt.getMinutes())}`,
                                      );
                                    }
                                  }
                                }}
                                className="px-2.5 py-1 rounded border border-[var(--vellum-border-strong)] text-xs text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)]"
                              >
                                {t("webmail_next.reschedule", "Reschedule")}
                              </button>
                              <button
                                type="button"
                                onClick={() => {
                                  void cancelScheduledSend(item.id).then(() => {
                                    void scheduledQuery.refetch();
                                  });
                                }}
                                className="px-2.5 py-1 rounded border border-[var(--vellum-border-strong)] text-xs text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)]"
                              >
                                {t("common.cancel", "Cancel")}
                              </button>
                            </div>
                          )}
                        </div>
                        {reschedulingId === item.id && (
                          <div className="flex items-center gap-2 pt-2 border-t border-[var(--vellum-border)]">
                            <input
                              type="datetime-local"
                              data-testid={`scheduled-reschedule-input-${item.id}`}
                              min={(() => {
                                const minDt = new Date(Date.now() + 60_000);
                                const pad = (n: number) =>
                                  String(n).padStart(2, "0");
                                return `${minDt.getFullYear()}-${pad(minDt.getMonth() + 1)}-${pad(minDt.getDate())}T${pad(minDt.getHours())}:${pad(minDt.getMinutes())}`;
                              })()}
                              value={rescheduleValue}
                              onChange={(e) =>
                                setRescheduleValue(e.target.value)
                              }
                              className="h-7 px-2 rounded border border-[var(--vellum-border)] bg-[var(--vellum-ground)] text-xs text-[var(--vellum-ink)]"
                            />
                            <button
                              type="button"
                              data-testid={`scheduled-reschedule-save-${item.id}`}
                              disabled={!rescheduleValue}
                              onClick={() => {
                                const parsed = new Date(rescheduleValue);
                                if (Number.isNaN(parsed.getTime())) return;
                                void rescheduleScheduledSend(
                                  item.id,
                                  parsed.toISOString(),
                                ).then(() => {
                                  setReschedulingId(null);
                                  void scheduledQuery.refetch();
                                });
                              }}
                              className="px-2.5 h-7 rounded bg-[var(--vellum-cta)] text-[var(--vellum-cta-foreground)] text-xs font-medium disabled:opacity-50"
                            >
                              {t("action.save", "Save")}
                            </button>
                          </div>
                        )}
                      </div>
                    ))}
                  </div>
                ) : isUnifiedInboxView || activeSourceFolder ? (
                  <ExternalMailListView
                    title={folderDisplayName}
                    filterChips={unifiedFilterChips}
                    items={unifiedOrExternalItems}
                    density={effectiveDensity}
                    showSourceBadge={isUnifiedInboxView}
                    unreadOnly={extUnreadOnly}
                    onToggleUnreadOnly={() => setExtUnreadOnly((v) => !v)}
                    starredOnly={extStarredOnly}
                    onToggleStarredOnly={() => setExtStarredOnly((v) => !v)}
                    hasMore={
                      activeSourceFolder
                        ? Boolean(externalFolderMessagesQuery.hasNextPage)
                        : false
                    }
                    isLoadingMore={
                      activeSourceFolder
                        ? externalFolderMessagesQuery.isFetchingNextPage
                        : false
                    }
                    onLoadMore={
                      activeSourceFolder
                        ? () => void externalFolderMessagesQuery.fetchNextPage()
                        : undefined
                    }
                    authWarningAccounts={authWarningAccounts}
                    onOpenMailSourceSettings={() => {
                      openSettingsTab(
                        embeddedInWorkspace
                          ? mailSourcePluginId
                            ? `plugin:${mailSourcePluginId}`
                            : "account"
                          : mailSourceSettingsTabId || "account",
                      );
                    }}
                    searchQuery={debouncedText}
                    activeItemKey={
                      selectedSourceMsg
                        ? `ext:${selectedSourceMsg.sourceId}:${selectedSourceMsg.accountId}:${selectedSourceMsg.msgId}`
                        : selectedUid != null
                          ? `native:${readingFolder}:${selectedUid}`
                          : null
                    }
                    isLoading={
                      isUnifiedInboxView
                        ? unifiedExternalQuery.isLoading &&
                          unifiedNativeInboxQuery.isLoading
                        : externalFolderMessagesQuery.isLoading
                    }
                    isRefreshing={
                      isUnifiedInboxView
                        ? unifiedExternalQuery.isFetching ||
                          unifiedNativeInboxQuery.isFetching
                        : externalFolderMessagesQuery.isFetching
                    }
                    loadError={
                      activeSourceFolder &&
                      externalFolderMessagesQuery.error instanceof Error
                        ? externalFolderMessagesQuery.error
                        : null
                    }
                    onRefresh={() => {
                      if (isUnifiedInboxView) {
                        void unifiedExternalQuery.refetch();
                        void unifiedNativeInboxQuery.refetch();
                      } else if (activeSourceFolder && activeMailSource) {
                        void activeMailSource
                          .listMessages(activeSourceFolder.accountId, {
                            folder: activeSourceFolder.folderId,
                            q: debouncedText || undefined,
                            limit: 50,
                            refresh: true,
                          })
                          .then((firstPage) => {
                            queryClient.setQueryData(
                              [
                                "webmail",
                                "mail-sources",
                                "messages",
                                activeSourceFolder.sourceId,
                                activeSourceFolder.accountId,
                                activeSourceFolder.folderId,
                                debouncedText,
                              ],
                              {
                                pages: [firstPage],
                                pageParams: [undefined],
                              },
                            );
                          })
                          .catch(() => {
                            void externalFolderMessagesQuery.refetch();
                          });
                      } else {
                        void externalFolderMessagesQuery.refetch();
                      }
                    }}
                    totalCount={
                      activeSourceFolder
                        ? (externalFolderMessagesQuery.data?.pages[0]?.total ??
                          (
                            mailSourceFoldersByAccount[
                              `${activeSourceFolder.sourceId}:${activeSourceFolder.accountId}`
                            ] ?? []
                          ).find((f) => f.id === activeSourceFolder.folderId)
                            ?.totalCount)
                        : undefined
                    }
                    isSyncing={
                      activeSourceFolder
                        ? Boolean(
                            syncingMailSourceKeys[
                              `${activeSourceFolder.sourceId}:${activeSourceFolder.accountId}`
                            ],
                          )
                        : false
                    }
                    lastSyncUnix={
                      activeSourceFolder
                        ? mailSourceAccounts.find(
                            (a) =>
                              a.sourceId === activeSourceFolder.sourceId &&
                              a.id === activeSourceFolder.accountId,
                          )?.lastSyncUnix
                        : undefined
                    }
                    onSync={
                      activeSourceFolder
                        ? () =>
                            void handleSyncMailSourceAccount(
                              activeSourceFolder.sourceId,
                              activeSourceFolder.accountId,
                            )
                        : undefined
                    }
                    onPrefetchItem={prefetchExternalItem}
                    onBatchRead={(selected, read) => {
                      const nativeUids = selected
                        .filter((i) => i.kind === "native" && i.uid != null)
                        .map((i) => i.uid!);
                      if (nativeUids.length > 0) {
                        const nativeValidity =
                          unifiedNativeInboxQuery.data?.uid_validity ?? 0;
                        void bulk.execute(read ? "read" : "unread", {
                          refs: nativeUids.map((uid) => ({
                            folder_enc: inboxEnc,
                            uid,
                            uid_validity: nativeValidity,
                          })),
                          label: t("webmail_next.folder_inbox", "Inbox"),
                        });
                      }
                      const byAccount = new Map<
                        string,
                        { sourceId: string; accountId: string; ids: string[] }
                      >();
                      for (const i of selected) {
                        if (
                          i.kind === "external" &&
                          i.sourceId &&
                          i.accountId &&
                          i.providerNativeId
                        ) {
                          const k = `${i.sourceId}:${i.accountId}`;
                          const entry = byAccount.get(k) ?? {
                            sourceId: i.sourceId,
                            accountId: i.accountId,
                            ids: [],
                          };
                          entry.ids.push(i.providerNativeId);
                          byAccount.set(k, entry);
                        }
                      }
                      for (const group of byAccount.values()) {
                        const src = mailSources.find(
                          (s) => s.id === group.sourceId,
                        );
                        if (src) {
                          void src
                            .markRead(group.accountId, group.ids, read)
                            .then(() => {
                              void unifiedExternalQuery.refetch();
                              void externalFolderMessagesQuery.refetch();
                            });
                        }
                      }
                    }}
                    onBatchStar={(selected, starred) => {
                      for (const i of selected) {
                        if (i.kind === "native" && i.uid != null) {
                          void handleToggleStar(i.uid, i.folderEnc);
                        }
                      }
                      const byAccount = new Map<
                        string,
                        { sourceId: string; accountId: string; ids: string[] }
                      >();
                      for (const i of selected) {
                        if (
                          i.kind === "external" &&
                          i.sourceId &&
                          i.accountId &&
                          i.providerNativeId
                        ) {
                          const k = `${i.sourceId}:${i.accountId}`;
                          const entry = byAccount.get(k) ?? {
                            sourceId: i.sourceId,
                            accountId: i.accountId,
                            ids: [],
                          };
                          entry.ids.push(i.providerNativeId);
                          byAccount.set(k, entry);
                        }
                      }
                      for (const group of byAccount.values()) {
                        const src = mailSources.find(
                          (s) => s.id === group.sourceId,
                        );
                        if (src) {
                          void src
                            .markStarred(group.accountId, group.ids, starred)
                            .then(() => {
                              void unifiedExternalQuery.refetch();
                              void externalFolderMessagesQuery.refetch();
                            });
                        }
                      }
                    }}
                    onBatchDelete={(selected) => {
                      const nativeUids = selected
                        .filter((i) => i.kind === "native" && i.uid != null)
                        .map((i) => i.uid!);
                      if (nativeUids.length > 0) {
                        const nativeValidity =
                          unifiedNativeInboxQuery.data?.uid_validity ?? 0;
                        void bulk.execute("trash", {
                          refs: nativeUids.map((uid) => ({
                            folder_enc: inboxEnc,
                            uid,
                            uid_validity: nativeValidity,
                          })),
                          label: t("webmail_next.folder_inbox", "Inbox"),
                        });
                      }
                      const byAccount = new Map<
                        string,
                        { sourceId: string; accountId: string; ids: string[] }
                      >();
                      for (const i of selected) {
                        if (
                          i.kind === "external" &&
                          i.sourceId &&
                          i.accountId &&
                          i.providerNativeId
                        ) {
                          const k = `${i.sourceId}:${i.accountId}`;
                          const entry = byAccount.get(k) ?? {
                            sourceId: i.sourceId,
                            accountId: i.accountId,
                            ids: [],
                          };
                          entry.ids.push(i.providerNativeId);
                          byAccount.set(k, entry);
                        }
                      }
                      for (const group of byAccount.values()) {
                        const src = mailSources.find(
                          (s) => s.id === group.sourceId,
                        );
                        if (src) {
                          void src
                            .deleteMessages(group.accountId, group.ids)
                            .then(() => {
                              void unifiedExternalQuery.refetch();
                              void externalFolderMessagesQuery.refetch();
                            });
                        }
                      }
                    }}
                    onSelectItem={(item) => {
                      if (item.kind === "native" && item.uid != null) {
                        setSelectedSourceMsg(null);
                        openMessage(
                          item.uid,
                          item.folderEnc ?? inboxEnc,
                          false,
                          false,
                          true,
                        );
                      } else if (
                        item.kind === "external" &&
                        item.sourceId &&
                        item.accountId &&
                        item.providerNativeId
                      ) {
                        clearReading();
                        setSelectedSourceMsg({
                          sourceId: item.sourceId,
                          accountId: item.accountId,
                          msgId: item.providerNativeId,
                        });
                        const src = mailSources.find(
                          (s) => s.id === item.sourceId,
                        );
                        if (item.isUnread && src) {
                          void src
                            .markRead(
                              item.accountId,
                              [item.providerNativeId],
                              true,
                            )
                            .then(() => {
                              void unifiedExternalQuery.refetch();
                              void externalFolderMessagesQuery.refetch();
                            });
                        }
                      }
                    }}
                    onToggleRead={(item) => {
                      if (item.kind === "native" && item.uid != null) {
                        void handleToggleRead(item.uid);
                      } else if (
                        item.kind === "external" &&
                        item.sourceId &&
                        item.accountId &&
                        item.providerNativeId
                      ) {
                        const src = mailSources.find(
                          (s) => s.id === item.sourceId,
                        );
                        if (!src) return;
                        void src
                          .markRead(
                            item.accountId,
                            [item.providerNativeId],
                            item.isUnread,
                          )
                          .then(() => {
                            void unifiedExternalQuery.refetch();
                            void externalFolderMessagesQuery.refetch();
                            void externalMessageDetailQuery.refetch();
                          });
                      }
                    }}
                    onToggleStar={(item) => {
                      if (item.kind === "native" && item.uid != null) {
                        void handleToggleStar(item.uid, item.folderEnc);
                      } else if (
                        item.kind === "external" &&
                        item.sourceId &&
                        item.accountId &&
                        item.providerNativeId
                      ) {
                        const src = mailSources.find(
                          (s) => s.id === item.sourceId,
                        );
                        if (!src) return;
                        void src
                          .markStarred(
                            item.accountId,
                            [item.providerNativeId],
                            !item.isStarred,
                          )
                          .then(() => {
                            void unifiedExternalQuery.refetch();
                            void externalFolderMessagesQuery.refetch();
                            void externalMessageDetailQuery.refetch();
                          });
                      }
                    }}
                    onDeleteItem={(item) => {
                      if (item.kind === "native" && item.uid != null) {
                        void handleDeleteMessage(item.uid, item.folderEnc);
                      } else if (
                        item.kind === "external" &&
                        item.sourceId &&
                        item.accountId &&
                        item.providerNativeId
                      ) {
                        const src = mailSources.find(
                          (s) => s.id === item.sourceId,
                        );
                        if (!src) return;
                        void src
                          .deleteMessages(item.accountId, [
                            item.providerNativeId,
                          ])
                          .then(() => {
                            if (
                              selectedSourceMsg?.sourceId === item.sourceId &&
                              selectedSourceMsg?.accountId === item.accountId &&
                              selectedSourceMsg?.msgId === item.providerNativeId
                            ) {
                              setSelectedSourceMsg(null);
                            }
                            void unifiedExternalQuery.refetch();
                            void externalFolderMessagesQuery.refetch();
                          });
                      }
                    }}
                  />
                ) : (
                  <WebmailMessageList
                    key={JSON.stringify([
                      activeFolder,
                      activeQuery,
                      isCrossFolder,
                      sortKey,
                      sortOrder,
                      listValidity,
                      messageListData?.conversation_mode,
                    ])}
                    uidValidity={listValidity}
                    bulkBusy={bulk.busy}
                    scopeLabel={
                      activeQuery
                        ? t("webmail_next.search_scope", {
                            query: activeQuery,
                            folder: isCrossFolder
                              ? t("webmail_next.all_folders")
                              : folderDisplayName,
                          })
                        : folderDisplayName
                    }
                    onSelectMatching={() =>
                      bulk.selectMatching({
                        folder: isCrossFolder ? undefined : activeFolder,
                        q: activeQuery || undefined,
                        include_subfolders: isCrossFolder || undefined,
                      })
                    }
                    onBatch={bulk.execute}
                    onDragTarget={(target) => {
                      dragTarget.current = target;
                    }}
                    draftsEnc={draftsEnc}
                    trashEnc={
                      resolveSpecialFolder(folders, "\\Trash", "Trash")
                        ?.name_enc
                    }
                    labels={labels}
                    folderName={
                      isCrossFolder
                        ? t("webmail_next.all_folders")
                        : folderDisplayName
                    }
                    activeFolderEnc={activeFolder}
                    readingFolderEnc={readingFolder}
                    isCrossFolder={isCrossFolder}
                    messages={messages}
                    activeUid={selectedUid}
                    isSearchView={Boolean(activeQuery)}
                    onClearSearch={exitSearch}
                    onOpenFilters={() => setIsAdvancedSearchOpen(true)}
                    onCompose={() => openCompose([], "")}
                    cursorUid={cursorUid}
                    cursorFolderEnc={cursorFolderEnc}
                    onSelectMessage={(uid, folderEnc, unknownProvenance) =>
                      openMessage(
                        uid,
                        folderEnc,
                        false,
                        unknownProvenance,
                        true,
                      )
                    }
                    partialSearch={searchCapped}
                    totalCount={messageTotal}
                    conversationRevision={
                      messageListData?.conversation_revision
                    }
                    totalMessages={messageListData?.total_messages}
                    conversationMode={messageListData?.conversation_mode}
                    query={activeQuery || undefined}
                    hasMore={hasNextPage}
                    nextPageFailed={isFetchNextPageError}
                    folderUnavailable={folderUnavailable}
                    catchupFailed={conversationCatchupDelay(listError) != null}
                    cursorReset={messageListData?.cursor_reset}
                    isLoadingMore={isFetchingNextPage}
                    isInitialLoading={isListLoading}
                    loadError={listError instanceof Error ? listError : null}
                    onNearEnd={loadMore}
                    onLoadedUids={rememberLoadedUids}
                    density={effectiveDensity}
                    onSelectionCountChange={(count) => setBulkActive(count > 0)}
                    sort={sortKey}
                    order={sortOrder}
                    onSortChange={(key, ord) => {
                      setSortKey(key);
                      setSortOrder(ord);
                    }}
                    onRefresh={() => refetchMessages()}
                    isRefreshing={
                      (isRefetching && !isFetchingNextPage) || isListLoading
                    }
                    onToggleStar={handleToggleStar}
                    onDeleteMessage={handleDeleteMessage}
                    onToggleRead={handleToggleRead}
                    onBulkLabel={handleBulkLabel}
                    onBulkSnooze={handleBulkSnooze}
                    onSnoozeRow={(uid, untilIso, fEnc) =>
                      void handleSnoozeMessage(uid, untilIso, fEnc)
                    }
                    onToggleRowLabel={(uid, keyword, active, fEnc) =>
                      void handleToggleLabel(uid, keyword, active, fEnc)
                    }
                    moveFolders={menuFolders}
                    onBindSelection={(api) => {
                      selectionRef.current = api;
                    }}
                    contextFolders={menuFolders}
                    contextHandlers={contextHandlers}
                  />
                )}
              </WebmailErrorBoundary>
            </div>

            {/* Pane 2/3 Resize Handle (split mode on desktop) */}
            {!isMobileViewport && desktopLayout === "split" && (
              <div
                role="separator"
                aria-orientation="vertical"
                aria-label={t(
                  "webmail_next.resize_list_pane",
                  "Resize list pane",
                )}
                onMouseDown={(e) => {
                  e.preventDefault();
                  const startX = e.clientX;
                  const startWidth = listWidth;
                  const onMove = (ev: MouseEvent) => {
                    setListWidth(startWidth + (ev.clientX - startX));
                  };
                  const onUp = () => {
                    window.removeEventListener("mousemove", onMove);
                    window.removeEventListener("mouseup", onUp);
                  };
                  window.addEventListener("mousemove", onMove);
                  window.addEventListener("mouseup", onUp);
                }}
                className="hidden md:block w-1 h-full cursor-col-resize hover:bg-[var(--vellum-border-strong)] transition-colors shrink-0"
              />
            )}

            {/* Pane 3: Reading Pane (Adaptive flex-1; full width on mobile or list mode when selected) */}
            <div
              data-testid="webmail-reading-pane-wrapper"
              className={`vellum-reading-pane flex-1 min-w-0 h-full bg-[var(--vellum-ground)] flex flex-col overflow-y-auto ${
                selectedUid || selectedSourceMsg
                  ? "flex"
                  : desktopLayout === "list"
                    ? "hidden"
                    : "hidden md:flex"
              }`}
            >
              <WebmailErrorBoundary
                key={JSON.stringify([
                  readingFolder,
                  selectedUid,
                  opened?.validity,
                  selectedSourceMsg?.sourceId,
                  selectedSourceMsg?.accountId,
                  selectedSourceMsg?.msgId,
                ])}
                onReset={() => {
                  if (selectedUid != null) void refetchDetail();
                  if (selectedSourceMsg != null) {
                    void externalMessageDetailQuery.refetch();
                  }
                }}
              >
                <WebmailReadingPane
                  message={messageDetail || null}
                  folderEnc={readingFolder}
                  sourceMessage={
                    selectedSourceMsg
                      ? (externalMessageDetailQuery.data ?? null)
                      : null
                  }
                  isSourceMessageLoading={
                    selectedSourceMsg !== null &&
                    externalMessageDetailQuery.isLoading
                  }
                  sourceMessageError={
                    selectedSourceMsg !== null &&
                    externalMessageDetailQuery.error instanceof Error
                      ? externalMessageDetailQuery.error
                      : null
                  }
                  onRetrySourceMessage={() => {
                    void externalMessageDetailQuery.refetch();
                  }}
                  sourceAccount={
                    selectedSourceMsg
                      ? (mailSourceAccounts.find(
                          (a) =>
                            a.sourceId === selectedSourceMsg.sourceId &&
                            a.id === selectedSourceMsg.accountId,
                        ) ?? null)
                      : null
                  }
                  getSourceAttachmentUrl={
                    selectedDetailSource
                      ? selectedDetailSource.getAttachmentUrl
                      : undefined
                  }
                  onSourceToggleRead={(extMsg) => {
                    const src = mailSources.find(
                      (s) => s.id === extMsg.sourceId,
                    );
                    if (!src) return;
                    void src
                      .markRead(extMsg.accountId, [extMsg.id], !extMsg.read)
                      .then(() => {
                        void externalMessageDetailQuery.refetch();
                        void unifiedExternalQuery.refetch();
                        void externalFolderMessagesQuery.refetch();
                      });
                  }}
                  onSourceToggleStar={(extMsg) => {
                    const src = mailSources.find(
                      (s) => s.id === extMsg.sourceId,
                    );
                    if (!src) return;
                    void src
                      .markStarred(
                        extMsg.accountId,
                        [extMsg.id],
                        !extMsg.starred,
                      )
                      .then(() => {
                        void externalMessageDetailQuery.refetch();
                        void unifiedExternalQuery.refetch();
                        void externalFolderMessagesQuery.refetch();
                      });
                  }}
                  onSourceDelete={(extMsg) => {
                    const src = mailSources.find(
                      (s) => s.id === extMsg.sourceId,
                    );
                    if (!src) return;
                    void src
                      .deleteMessages(extMsg.accountId, [extMsg.id])
                      .then(() => {
                        setSelectedSourceMsg(null);
                        void unifiedExternalQuery.refetch();
                        void externalFolderMessagesQuery.refetch();
                      });
                  }}
                  onSourceReply={(extMsg) => {
                    const senderEmail = extMsg.from?.[0]?.email;
                    openCompose(
                      senderEmail ? [senderEmail] : [],
                      extMsg.subject?.toLowerCase().startsWith("re:")
                        ? extMsg.subject
                        : `Re: ${extMsg.subject || ""}`,
                      [],
                      "",
                      extMsg.textBody
                        ? `\n\n> ${extMsg.textBody.split("\n").join("\n> ")}`
                        : "",
                      extMsg.messageId,
                    );
                    setComposeMailSourceKey(
                      `${extMsg.sourceId}:${extMsg.accountId}`,
                    );
                  }}
                  onSourceReplyAll={(extMsg) => {
                    const ownEmail = (
                      mailSourceAccounts.find(
                        (a) =>
                          a.sourceId === extMsg.sourceId &&
                          a.id === extMsg.accountId,
                      )?.email ?? ""
                    ).toLowerCase();
                    const toList = Array.from(
                      new Set(
                        [
                          ...(extMsg.from ?? []).map((a) => a.email),
                          ...(extMsg.to ?? []).map((a) => a.email),
                        ].filter((e) => e && e.toLowerCase() !== ownEmail),
                      ),
                    );
                    const ccList = Array.from(
                      new Set(
                        (extMsg.cc ?? [])
                          .map((a) => a.email)
                          .filter((e) => e && e.toLowerCase() !== ownEmail),
                      ),
                    );
                    openCompose(
                      toList,
                      extMsg.subject?.toLowerCase().startsWith("re:")
                        ? extMsg.subject
                        : `Re: ${extMsg.subject || ""}`,
                      ccList,
                      "",
                      extMsg.textBody
                        ? `\n\n> ${extMsg.textBody.split("\n").join("\n> ")}`
                        : "",
                      extMsg.messageId,
                    );
                    setComposeMailSourceKey(
                      `${extMsg.sourceId}:${extMsg.accountId}`,
                    );
                  }}
                  onSourceForward={(extMsg) => {
                    openCompose(
                      [],
                      extMsg.subject?.toLowerCase().startsWith("fwd:")
                        ? extMsg.subject
                        : `Fwd: ${extMsg.subject || ""}`,
                      [],
                      extMsg.htmlBody || "",
                      extMsg.textBody || "",
                    );
                    setComposeMailSourceKey(
                      `${extMsg.sourceId}:${extMsg.accountId}`,
                    );
                  }}
                  readMarkDelay={
                    isSettingsOpen ||
                    isHelpOpen ||
                    isComposeOpen ||
                    isReauthOpen ||
                    isCommandPaletteOpen ||
                    isAdvancedSearchOpen
                      ? "manual"
                      : readMarkDelay
                  }
                  onVisibleRead={async (msg) => {
                    const validity = msg.uid_validity ?? opened?.validity;
                    if (!validity) return;
                    applyOptimisticSeenState(
                      readingFolder,
                      [msg.uid],
                      true,
                      msg.conversation_id,
                    );
                    try {
                      await flagMessages(readingFolder, {
                        uids: [msg.uid],
                        uid_validity: validity,
                        add: ["\\Seen"],
                        remove: [],
                      });
                    } catch {
                      setMoveNotice(t("error.INTERNAL"));
                    } finally {
                      invalidateReadState(readingFolder);
                    }
                  }}
                  isLoading={selectedUid !== null && isDetailLoading}
                  isError={selectedUid !== null && isDetailError}
                  loadError={
                    selectedUid !== null && detailError instanceof Error
                      ? detailError
                      : null
                  }
                  onRetry={() => refetchDetail()}
                  isGlobalRemoteImagesAllowed={isGlobalImagesAllowed}
                  isManualRemoteImagesAllowed={isCurrentManualGranted}
                  mailPaperLight={mailPaperLight}
                  onToggleMailPaperLight={() =>
                    setMailPaperLight(!mailPaperLight)
                  }
                  threadMembers={stackMembers}
                  threadTotal={useApiMembers ? threadApi.total : undefined}
                  threadUnreadCount={threadUnreadCount}
                  threadExpandedKey={threadExpandedKey}
                  threadSentFolderName={sentFolderName}
                  threadFolderLabel={(f) => getFolderDisplayName(f, folders, t)}
                  threadServerOrdered={useApiMembers}
                  threadBounded={threadApi.bounded && Boolean(conversation)}
                  threadEarlierCount={
                    useApiMembers ? threadApi.earlierCount : 0
                  }
                  threadNewerCount={useApiMembers ? threadApi.newerCount : 0}
                  threadSummaryState={
                    threadApi.isError
                      ? "error"
                      : useApiMembers
                        ? threadSummaryState
                        : undefined
                  }
                  onLoadThreadEarlier={threadApi.loadEarlier}
                  onLoadThreadNewer={threadApi.loadNewer}
                  onRetryThreadSummary={threadApi.refetch}
                  onBack={() => clearReading()}
                  onReply={openInlineReply}
                  onReplyAll={openInlineReplyAll}
                  onForward={handleForward}
                  labels={labels}
                  onToggleLabel={(uid, keyword, active, fEnc) =>
                    void handleToggleLabel(uid, keyword, active, fEnc)
                  }
                  onSnooze={(uid, untilIso, fEnc) =>
                    void handleSnoozeMessage(uid, untilIso, fEnc)
                  }
                  onArchive={(uid) =>
                    void handleMoveSpecial(
                      "\\Archive",
                      "Archive",
                      "webmail_next.folder_archive",
                      [uid],
                    )
                  }
                  onMoveToFolder={(uid, targetFolderEnc) => {
                    const dest = folders.find(
                      (f) => f.name_enc === targetFolderEnc,
                    );
                    if (dest) void handleMoveToFolder(dest, [uid]);
                  }}
                  folders={folders}
                  onMarkUnread={(uid) => {
                    void flagMessages(readingFolder, {
                      uids: [uid],
                      uid_validity:
                        messageDetail?.uid_validity ?? opened?.validity,
                      add: [],
                      remove: ["\\Seen"],
                    }).then(() => {
                      invalidateReadState(readingFolder);
                      clearReading();
                    });
                  }}
                  onReportSpam={(uid) => {
                    const junk = resolveSpecialFolder(
                      folders,
                      "\\Junk",
                      "Junk",
                    );
                    if (junk) void handleMoveToFolder(junk, [uid]);
                  }}
                  onCreateRuleFromMessage={(msg) => {
                    const sender = msg.from?.[0]?.email || "";
                    openSettingsTab("rules", {
                      from: sender || undefined,
                    });
                  }}
                  inlineReplySlot={
                    inlineReply ? (
                      <Suspense fallback={null}>
                        <WebmailInlineReply
                          key={inlineReply.inReplyTo ?? inlineReply.subject}
                          initialFrom={inlineReply.from}
                          initialTo={inlineReply.to}
                          initialCc={inlineReply.cc}
                          initialSubject={inlineReply.subject}
                          initialHtml={inlineReply.html}
                          initialText={inlineReply.text}
                          inReplyTo={inlineReply.inReplyTo}
                          undoDelaySeconds={undoSendDelay}
                          onSent={() => {
                            setInlineReply(null);
                            invalidateMailAfterMutation();
                          }}
                          onTrashSaved={(source) =>
                            transfer(
                              source.folder_enc,
                              [source.uid],
                              source.uid_validity,
                              "trash",
                            )
                          }
                          onDiscard={() => setInlineReply(null)}
                          onPopOutDock={(transferred) => {
                            setInlineReply(null);
                            openCompose(
                              transferred.to,
                              transferred.subject,
                              transferred.cc,
                              transferred.html,
                              transferred.text,
                              transferred.inReplyTo,
                              [],
                              transferred.draftSource?.uid,
                              transferred.draftSource?.uid_validity,
                              transferred.from,
                              transferred.bcc,
                            );
                          }}
                          onOpenAISettings={() =>
                            openSettingsTab(
                              embeddedInWorkspace
                                ? aiPluginId
                                  ? `plugin:${aiPluginId}`
                                  : "ai"
                                : "ai",
                            )
                          }
                        />
                      </Suspense>
                    ) : null
                  }
                  messageToolbarSlot={
                    messageDetail ? (
                      <PluginSlotHost
                        slot="workspace.mail.message.toolbar@1"
                        excludeCapabilities={["ai.assistant@1", "mail.source@1"]}
                        context={{
                          folder: readingFolder,
                          uid: messageDetail.uid,
                          subject: messageDetail.subject,
                        }}
                      />
                    ) : null
                  }
                  messageBannerSlot={
                    messageDetail ? (
                      <PluginSlotHost
                        slot="workspace.mail.message.banner@1"
                        excludeCapabilities={["ai.assistant@1", "mail.source@1"]}
                        context={{
                          folder: readingFolder,
                          uid: messageDetail.uid,
                          subject: messageDetail.subject,
                        }}
                      />
                    ) : null
                  }
                  onDelete={handleDeleteMessage}
                  onToggleStar={handleToggleStar}
                  onLoadRemoteImages={(uid) =>
                    setManualAuthorizedKey(`${readingFolder}:${uid}`)
                  }
                  onExpandThreadUid={(uid, folderEnc) =>
                    openMessage(uid, folderEnc, true)
                  }
                  onOpenAISettings={() =>
                    openSettingsTab(
                      embeddedInWorkspace
                        ? aiPluginId
                          ? `plugin:${aiPluginId}`
                          : "ai"
                        : "ai",
                    )
                  }
                  onMarkThreadRead={() => runThreadAction("read")}
                  onArchiveThread={() => runThreadAction("archive")}
                  onDeleteThread={() => runThreadAction("trash")}
                />
              </WebmailErrorBoundary>
            </div>
          </>
        )}
      </div>

      {/* B2-3: mobile compose FAB (hidden when dock open or non-mail module; yields up when bulk bar active) */}
      {isMobileViewport && !isComposeOpen && activeModule === "mail" && (
        <button
          type="button"
          data-testid="mobile-compose-fab"
          aria-label={t("webmail_next.compose")}
          onClick={() => openCompose([], "")}
          className="fixed bottom-16 right-4 z-40 w-14 h-14 rounded-full flex items-center justify-center bg-[var(--vellum-cta)] text-[var(--vellum-cta-foreground)] hover:opacity-90 transition-opacity md:hidden"
          style={{
            bottom: `calc(${bulkActive ? 112 : 64}px + env(safe-area-inset-bottom))`,
            boxShadow: "var(--elev-toast)",
          }}
        >
          <Pencil className="w-6 h-6" />
        </button>
      )}

      {/* Minimized Multi-Draft Tray */}
      {minimizedDrafts.length > 0 && (
        <div className="fixed bottom-0 right-8 z-40 flex items-center gap-2">
          {minimizedDrafts.map((md) => (
            <button
              key={md.id}
              type="button"
              onClick={() => {
                setMinimizedDrafts((prev) =>
                  prev.filter((item) => item.id !== md.id),
                );
                openCompose(
                  md.to,
                  md.subject,
                  md.cc,
                  md.html,
                  md.text,
                  md.inReplyTo,
                  md.attachments,
                  md.uid,
                  md.uidValidity,
                  md.from,
                  md.bcc,
                );
              }}
              className="h-9 px-3 rounded-t-lg bg-[var(--vellum-ink)] text-[var(--vellum-cta-foreground)] text-xs font-medium shadow-lg max-w-[180px] truncate"
            >
              {md.subject || t("webmail_next.compose")}
            </button>
          ))}
        </div>
      )}

      {/* 3. Floating Compose Dock */}
      {isComposeOpen && (
        <Suspense fallback={null}>
          <WebmailComposeDock
            key={composeKey}
            isOpen={isComposeOpen}
            onClose={() => {
              setIsComposeOpen(false);
              setComposeMailSourceKey(undefined);
            }}
            mailSourceAccounts={mailSourceAccounts}
            initialMailSourceKey={composeMailSourceKey}
            onSendMailSource={async (sourceId, accountId, payload) => {
              const src = mailSources.find((s) => s.id === sourceId);
              if (!src) throw new Error("Mail source unavailable");
              await src.sendMessage(accountId, payload);
            }}
            initialFrom={composeFrom}
            initialTo={composeTo}
            initialCc={composeCc}
            initialBcc={composeBcc}
            initialSubject={composeSubject}
            initialHtml={composeHtml}
            initialText={composeText}
            initialAttachments={composeAttachments}
            initialUid={composeUid}
            initialUidValidity={composeUidValidity}
            draftFolderEnc={draftsEnc}
            onMailChanged={invalidateMailAfterMutation}
            inReplyTo={composeInReplyTo}
            sendNonce={sendNonce}
            undoDelaySeconds={undoSendDelay}
            serverManagedUndo={hasMailboxSession()}
            onMinimizeToTray={(draftState) => {
              setMinimizedDrafts((prev) => [
                ...prev,
                { id: crypto.randomUUID(), ...draftState },
              ]);
              setIsComposeOpen(false);
            }}
            onTrashDraft={async (uid, validity) => {
              const source =
                draftsEnc ??
                resolveSpecialFolder(
                  (await refetchFolders()).data?.folders ?? [],
                  "\\Drafts",
                  "Drafts",
                )?.name_enc;
              if (!source) throw new Error("Draft folder unavailable");
              return transfer(source, [uid], validity, "trash");
            }}
            composeToolbarSlot={
              <PluginSlotHost
                slot="workspace.mail.compose.toolbar@1"
                excludeCapabilities={["ai.assistant@1", "mail.source@1"]}
                context={{
                  to: composeTo,
                  subject: composeSubject,
                }}
              />
            }
            onOpenAISettings={() =>
              openSettingsTab(
                embeddedInWorkspace
                  ? aiPluginId
                    ? `plugin:${aiPluginId}`
                    : "ai"
                  : "ai",
              )
            }
          />
        </Suspense>
      )}
      <PluginConsentDialog
        request={consentPrompt}
        onClose={() => {
          setConsentPrompt(null);
          setConsentRetry(undefined);
        }}
        onGranted={consentRetry}
      />
      <WebmailCommandPalette
        open={isCommandPaletteOpen}
        onClose={() => setIsCommandPaletteOpen(false)}
        labels={labels}
        isDark={themeMode === "dark"}
        onApplySearch={(q) => {
          setSearchDraft(q);
          setSearchText(q);
          setDebouncedText(q);
          setSearchPhase("pending");
        }}
        onCompose={() => openCompose([], "")}
        onNavigateFolder={(f) => {
          exitSearch();
          setActiveFolder(f);
          clearReading();
        }}
        onToggleTheme={() =>
          setThemeMode(themeMode === "dark" ? "light" : "dark")
        }
        onOpenSettings={() => openSettingsTab("account")}
        onOpenCitationMessage={(fEnc, uid) => {
          openMessage(uid, fEnc, false, false, true);
        }}
      />
      {isReauthOpen && (
        <WebmailReauthModal
          open={isReauthOpen}
          address={expiredSession.address}
          onDismiss={() => setDismissedSession(expiredSession)}
        />
      )}
      <WebmailShortcutHelp
        isOpen={isHelpOpen}
        onClose={() => setIsHelpOpen(false)}
      />
      <WebmailMoveNotice
        message={moveNotice}
        token={moveNoticeToken}
        onDone={clearMoveNotice}
        onUndo={moveUndo ? undoMove : undefined}
        suggestRule={pendingSuggestRule}
        onSuggestRule={() => {
          if (pendingSuggestRule) {
            openSettingsTab("rules", {
              from: pendingSuggestRule.sender,
              folder: pendingSuggestRule.folder,
            });
            clearMoveNotice();
          }
        }}
      />
      {folderActionError && (
        <div
          role="alert"
          data-testid="folder-action-error"
          className="fixed bottom-16 left-1/2 -translate-x-1/2 z-50 px-4 py-2 rounded-lg bg-[var(--vellum-danger-strong)] text-white text-xs shadow-lg"
        >
          {t("webmail_next.folder_action_failed")}
        </div>
      )}
      {pendingPermanent && (
        <div className="fixed inset-0 z-[70] flex items-center justify-center bg-black/30">
          <div
            role="dialog"
            data-testid="permanent-delete-dialog"
            className="bg-[var(--vellum-surface)] border border-[var(--vellum-border)] rounded-lg p-4 w-80"
          >
            <p className="text-sm text-[var(--vellum-ink)]">
              {t("webmail_next.permanent_delete_scoped", {
                count: pendingPermanent.uids.length,
                folder: getFolderDisplayName(
                  pendingPermanent.folder,
                  folders,
                  t,
                ),
              })}
            </p>
            <div className="mt-4 flex justify-end gap-2">
              <button
                type="button"
                data-testid="permanent-delete-cancel"
                className="text-xs px-3 py-1.5"
                onClick={() => setPendingPermanent(null)}
              >
                {t("webmail_next.permanent_delete_cancel")}
              </button>
              <button
                type="button"
                data-testid="permanent-delete-confirm"
                className="text-xs px-3 py-1.5 bg-[var(--vellum-ink)] text-[var(--vellum-cta-foreground)] rounded"
                onClick={() => void confirmPermanentDelete()}
              >
                {t("webmail_next.permanent_delete_confirm")}
              </button>
            </div>
          </div>
        </div>
      )}

      {/* 4. Immersive Settings Drawer (Layer 30, z-500) */}
      {isSettingsOpen && (
        <WebmailErrorBoundary>
          <Suspense fallback={null}>
            <WebmailSettingsDrawer
              isOpen={isSettingsOpen}
              onClose={() => {
                setIsSettingsOpen(false);
                setInitialRuleDraft(undefined);
              }}
              readMarkDelay={readMarkDelay}
              onReadMarkDelayChange={setReadMarkDelay}
              initialTab={settingsTab}
              initialRuleDraft={initialRuleDraft}
              onVacationUpdated={refetchRules}
              activeExtensions={activeExtensions}
              colorModeLocked={themeOptions?.color_mode_locked}
              colorModeDefault={themeOptions?.color_mode_default}
              userChoice={userChoice}
              selectedThemeId={
                selectedThemeId ?? userChoice?.selected_theme_id ?? null
              }
              onSelectTheme={handleSelectTheme}
            />
          </Suspense>
        </WebmailErrorBoundary>
      )}
    </div>
  );
}
