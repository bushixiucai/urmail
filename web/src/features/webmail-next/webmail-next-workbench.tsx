import { useState, useEffect, useMemo, useCallback, useRef } from "react";
import { useSearchParams as useRouterSearchParams } from "react-router-dom";
import {
  useInfiniteQuery,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import i18n from "i18next";
import { Palmtree, Pencil } from "lucide-react";
import { WebmailHeader } from "./components/webmail-header";
import {
  BrandAppearance,
  usePublicBrand,
} from "@/components/brand/public-brand";
import { formatFullDate } from "./lib/format-list-date";
import { WebmailNavigationRail } from "./components/webmail-navigation-rail";
import { WebmailMessageList } from "./components/webmail-message-list";
import { WebmailReadingPane } from "./components/webmail-reading-pane";
import { WebmailComposeDock } from "./components/webmail-compose-dock";
import { WebmailShortcutHelp } from "./components/webmail-shortcut-help";
import { WebmailMoveNotice } from "./components/webmail-move-notice";
import { useMailboxShortcuts } from "./hooks/use-mailbox-shortcuts";
import { useThreadMembers } from "./hooks/use-thread-members";
import { threadMemberKey } from "./lib/thread-members-api";
import {
  nextStackMemberAfterDelete,
  resolveStackMember,
} from "./lib/thread-relay";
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
import { decodeFolderName, getFolderDisplayName } from "./lib/folder-names";
import type { ShortcutAction } from "./lib/mailbox-shortcuts";
import {
  WebmailSettingsDrawer,
  type SettingsTab,
} from "./components/settings/webmail-settings-drawer";
import { REMOTE_IMAGES_PREFERENCE_CHANGED_EVENT } from "./components/settings/remote-images-section";
import type { AdvancedSearchParams } from "./components/search/webmail-advanced-search-popover";
import { WebmailSearchFilterChips } from "./components/search/webmail-search-filter-chips";
import { WebmailContactsModal } from "./components/contacts/webmail-contacts-modal";
import { WebmailCalendarWorkspace } from "./components/calendar/webmail-calendar-workspace";
import { WebmailContactsWorkspace } from "./components/contacts/webmail-contacts-workspace";
import { WebmailErrorBoundary } from "./components/webmail-error-boundary";
import {
  WebmailAppRail,
  type AppSuiteModule,
} from "./components/webmail-app-rail";
import { WebmailReauthModal } from "./components/webmail-reauth-modal";
import {
  WebmailInlineReply,
  type InlineReplyDraftTransfer,
} from "./components/webmail-inline-reply";
import { WebmailCommandPalette } from "./components/search/webmail-command-palette";
import { useWebmailPreferences } from "./use-webmail-preferences";
import { useIsMobileViewport } from "./hooks/use-is-mobile-viewport";
import {
  listFolders,
  listMessages,
  crossFolderSearch,
  getMessage,
  fetchAttachmentAsOutgoing,
  flagMessages,
  deleteMessages,
  moveMessages,
  createMailboxFolder,
  renameMailboxFolder,
  deleteMailboxFolder,
  getMailboxQuota,
  hasMailboxSession,
  deleteMailboxSession,
  clearMailboxSession,
  MAILBOX_SESSION_EXPIRED_EVENT,
  MAX_SEND_ATTACHMENT_BYTES,
  MAX_SEND_TOTAL_ATTACHMENT_BYTES,
  listScheduledSends,
  cancelScheduledSend,
  listMailboxLabels,
  createMailboxLabel,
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
  type MailboxSettingsView,
  type MessageDetail,
  type MessageSummary,
  type MailboxRulesView,
  type MailboxSortKey,
  type OutgoingAttachment,
} from "@/features/webmail/mailbox-api";
import type {
  RowContextMenuActionHandlers,
  ContextMenuFolder,
} from "./components/webmail-row-context-menu";
import "./theme-vellum.css";

interface WebmailNextWorkbenchProps {
  initialFolder?: string;
  initialModule?: AppSuiteModule;
  initialSettingsTab?: SettingsTab;
  initialOpenGuides?: boolean;
}

// Pure search query builder aligned with backend grammar (internal/webmail/search.go).
// Supported tokens: from:, to:, subject:, body:, text:, has:attachment, filename:, label:, since:, before:
export function buildSearchQuery(
  searchQuery: string,
  searchParams: AdvancedSearchParams,
): string {
  const parts: string[] = [];
  if (searchQuery.trim()) parts.push(searchQuery.trim());
  if (searchParams.from?.trim()) parts.push(`from:${searchParams.from.trim()}`);
  if (searchParams.to?.trim()) parts.push(`to:${searchParams.to.trim()}`);
  if (searchParams.subject?.trim())
    parts.push(`subject:${searchParams.subject.trim()}`);
  if (searchParams.body?.trim()) parts.push(`body:${searchParams.body.trim()}`);
  if (searchParams.hasAttachment) {
    parts.push("has:attachment");
  }
  if (searchParams.filenameExt?.trim()) {
    parts.push(`filename:${searchParams.filenameExt.trim()}`);
  }
  if (searchParams.dateRange === "7d") {
    const d = new Date(Date.now() - 7 * 86400000).toISOString().slice(0, 10);
    parts.push(`since:${d}`);
  } else if (searchParams.dateRange === "30d") {
    const d = new Date(Date.now() - 30 * 86400000).toISOString().slice(0, 10);
    parts.push(`since:${d}`);
  } else if (searchParams.dateRange === "1y") {
    const d = new Date(Date.now() - 365 * 86400000).toISOString().slice(0, 10);
    parts.push(`since:${d}`);
  } else if (searchParams.dateRange === "custom") {
    if (searchParams.dateFrom?.trim())
      parts.push(`since:${searchParams.dateFrom.trim()}`);
    if (searchParams.dateTo?.trim())
      parts.push(`before:${searchParams.dateTo.trim()}`);
  }
  return parts.join(" ");
}

export function WebmailNextWorkbench({
  initialFolder = "INBOX",
  initialModule = "mail",
  initialSettingsTab,
  initialOpenGuides = false,
}: WebmailNextWorkbenchProps) {
  const { t } = useTranslation();
  const [isRailCollapsed, setIsRailCollapsed] = useState(false);
  const [routeParams, setRouteParams] = useRouterSearchParams();
  const activeFolder = routeParams.get("folder") ?? initialFolder;
  const setActiveFolder = (folder: string) => {
    if (folder === activeFolder) return;
    setRouteParams((current) => {
      const next = new URLSearchParams(current);
      next.set("folder", folder);
      return next;
    });
  };
  const [searchDraft, setSearchDraft] = useState("");
  const [searchText, setSearchText] = useState("");
  const [debouncedText, setDebouncedText] = useState("");
  const [debouncedParams, setDebouncedParams] = useState<AdvancedSearchParams>(
    {},
  );
  const [searchPhase, setSearchPhase] = useState<"idle" | "pending" | "slow">(
    "idle",
  );
  const [selectedUid, setSelectedUid] = useState<number | null>(null);
  const [readingFolder, setReadingFolder] = useState(initialFolder);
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
  const [pendingPermanentUids, setPendingPermanentUids] = useState<
    number[] | null
  >(null);
  const selectionRef = useRef<SelectionApi | null>(null);
  const clearMoveNotice = useCallback(() => {
    setMoveNotice(null);
    setMoveUndo(null);
    setPendingSuggestRule(null);
  }, []);

  // Search & Filter popover state
  const [isAdvancedSearchOpen, setIsAdvancedSearchOpen] = useState(false);
  const [searchParams, setSearchParams] = useState<AdvancedSearchParams>({});

  // Contacts modal state
  const [isContactsOpen, setIsContactsOpen] = useState(false);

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
  const [activeModule, setActiveModule] =
    useState<AppSuiteModule>(initialModule);
  const [cachedAddress, setCachedAddress] = useState<string>(
    () => getMailboxAddress() || "",
  );
  const [isReauthOpen, setIsReauthOpen] = useState(false);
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
  const readMarkTimerRef = useRef<number | null>(null);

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
    undoSendDelay,
  } = useWebmailPreferences();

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

  useEffect(() => {
    const addr = getMailboxAddress();
    if (addr) setCachedAddress(addr);
    const onExpired = () => setIsReauthOpen(true);
    window.addEventListener(MAILBOX_SESSION_EXPIRED_EVENT, onExpired);
    return () =>
      window.removeEventListener(MAILBOX_SESSION_EXPIRED_EVENT, onExpired);
  }, []);

  useEffect(() => {
    return () => {
      if (readMarkTimerRef.current != null) {
        window.clearTimeout(readMarkTimerRef.current);
      }
    };
  }, []);
  // B2-3：移动端且用户从未显式选过密度时，默认抬到 comfortable（行高
  // 52px 触控达标 ≥44px）；显式设置优先于视口默认，桌面端不受影响。
  const isMobileViewport = useIsMobileViewport();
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

  // 1a. Fetch mailbox settings for account preferences (allow_all_remote_images)
  const { data: mailboxSettings, refetch: refetchSettings } = useQuery({
    queryKey: ["webmail", "settings"],
    queryFn: async () => {
      const generation = settingsGenerationRef.current;
      const data = await getMailboxSettings();
      // An older GET must not replace a newer confirmed preference.
      if (generation !== settingsGenerationRef.current) {
        const cached = queryClient.getQueryData<MailboxSettingsView>([
          "webmail",
          "settings",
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
        ["webmail", "settings"],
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
            ["webmail", "settings"],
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
    [refetchSettings, queryClient],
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
    queryKey: ["webmail", "folders"],
    queryFn: () => listFolders({ withCounts: true }),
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
  const folderDisplayName = getFolderDisplayName(activeFolder, folders, t);

  const { data: quotaData } = useQuery({
    queryKey: ["webmail", "quota"],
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
  useEffect(() => {
    const base = brand?.name || t("webmail_next.inbox");
    const title = inboxUnseen > 0 ? `(${inboxUnseen}) ${base}` : base;
    document.title = title;
  }, [inboxUnseen, t, brand]);

  const scheduledQuery = useQuery({
    queryKey: ["webmail", "scheduled"],
    queryFn: ({ signal }) => listScheduledSends(signal),
    enabled: isScheduledView,
    staleTime: 10_000,
  });

  const labelsQuery = useQuery({
    queryKey: ["webmail", "labels"],
    queryFn: ({ signal }) => listMailboxLabels(signal),
    enabled: hasMailboxSession(),
    retry: false,
    staleTime: 60_000,
  });
  const labels = labelsQuery.data?.labels ?? [];

  const snoozesQuery = useQuery({
    queryKey: ["webmail", "snoozes"],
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
      queryKey: ["webmail", "rules"],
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
      // ignore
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
    setSearchParams(params);
    if (params.folder) {
      setActiveFolder(params.folder);
    }
    if (buildSearchQuery(searchText, params)) setSearchPhase("pending");
  };

  const isCrossFolder = Boolean(activeQuery && !debouncedParams.folder);

  const {
    data: messagePages,
    isLoading: isListLoading,
    isFetching: isListFetching,
    isFetchingNextPage,
    hasNextPage,
    fetchNextPage,
    refetch: refetchMessages,
    isRefetching,
    error: listError,
  } = useInfiniteQuery({
    queryKey: [
      "webmail",
      "messages",
      isCrossFolder ? "cross-folder" : activeFolder,
      sortKey,
      sortOrder,
      activeQuery,
    ],
    initialPageParam: 0,
    enabled: !isScheduledView && !isSnoozedView,
    staleTime: 10_000,
    queryFn: async ({ pageParam, signal }) => {
      if (isCrossFolder) {
        const page = await crossFolderSearch(
          activeQuery,
          { limit: 100, includeSubfolders: true },
          signal,
        );
        return {
          messages: page.messages,
          total: page.total,
          uid_validity: undefined as number | undefined,
          next_cursor: 0,
        };
      }
      return listMessages(
        activeFolder,
        {
          limit: 50,
          cursor: pageParam > 0 ? pageParam : undefined,
          sort: sortKey,
          order: sortOrder,
          q: activeQuery,
          thread: true,
        },
        signal,
      );
    },
    refetchInterval: (query) =>
      !activeQuery && (query.state.data?.pages.length ?? 0) <= 1
        ? 30_000
        : false,
    getNextPageParam: (last) =>
      last.next_cursor && last.next_cursor > 0 ? last.next_cursor : undefined,
  });

  const messageListData = messagePages?.pages[0];
  const messages = useMemo(() => {
    // Composite dedupe (folder_enc:uid): cross-folder results can legally
    // carry INBOX 148 and Sent 148 — dropping by bare uid would erase the
    // INBOX row whenever the Sent copy is listed first (QA repro).
    const seen = new Set<string>();
    const out: MessageSummary[] = [];
    for (const page of messagePages?.pages ?? []) {
      for (const message of page.messages ?? []) {
        const key = `${message.folder_enc ?? ""}:${message.uid}`;
        if (seen.has(key)) continue;
        seen.add(key);
        out.push(message);
      }
    }
    return out;
  }, [messagePages]);
  const messageTotal = messageListData?.total ?? messages.length;
  const searchCapped =
    isCrossFolder && messageTotal > messages.length && !hasNextPage;

  useEffect(() => {
    if (searchPhase === "idle") return;
    if (committedQuery !== activeQuery) return;
    if (isListFetching) return;
    setSearchPhase("idle");
  }, [searchPhase, committedQuery, activeQuery, isListFetching]);

  const loadMore = useCallback(() => {
    if (!hasNextPage || isFetchingNextPage) return;
    void fetchNextPage();
  }, [hasNextPage, isFetchingNextPage, fetchNextPage]);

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
  ): Promise<OutgoingAttachment[]> => {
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
      outgoing.push(
        await fetchAttachmentAsOutgoing(
          folderEnc,
          uid,
          attachment.part_id,
          attachment.filename,
          attachment.content_type,
          uidValidity,
        ),
      );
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
    if (readMarkTimerRef.current != null) {
      window.clearTimeout(readMarkTimerRef.current);
      readMarkTimerRef.current = null;
    }
    const member = findStackMember(uid, folderEnc);
    const message =
      member ??
      messages.find(
        (item) =>
          item.uid === uid &&
          (item.folder_enc ?? activeFolder) === (folderEnc ?? activeFolder),
      );
    const targetFolder =
      member?.folder_enc || folderEnc || message?.folder_enc || activeFolder;

    // Resuming a draft from the Drafts folder opens the Compose Dock directly.
    if (userInitiated && draftsEnc && targetFolder === draftsEnc) {
      void (async () => {
        try {
          const detail = await getMessage(targetFolder, uid, {
            uidValidity: message?.uid_validity,
          });
          const outgoing = await attachmentsToOutgoing(
            targetFolder,
            uid,
            detail.uid_validity ?? message?.uid_validity,
            detail.attachments,
          );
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
        (m) => m.uid === uid && (m.folder_enc ?? activeFolder) === rowFolder,
      );
      if (listRow?.thread_id != null) {
        setStackOrigin({ uid, folder_enc: rowFolder, fromStack: false });
      } else {
        setStackOrigin(null);
      }
    }
    setCursorUid(uid);
    setReadingFolder(targetFolder);
    setSelectedUid(uid);
    setCursorUid(uid);
    setCursorFolderEnc(folderEnc ?? null);

    // Explicit user click auto-marks unread messages as \Seen after readMarkDelay.
    if (
      userInitiated &&
      readMarkDelay !== "manual" &&
      message &&
      message.uid_validity &&
      !message.flags.includes("\\Seen")
    ) {
      const delayMs = readMarkDelay === "instant" ? 0 : 800;
      const rowValidity = message.uid_validity;
      readMarkTimerRef.current = window.setTimeout(() => {
        readMarkTimerRef.current = null;
        void flagMessages(targetFolder, {
          uids: [uid],
          add: ["\\Seen"],
          remove: [],
          uid_validity: rowValidity,
        })
          .then(() => {
            refreshReadState(targetFolder, [uid]);
          })
          .catch(() => {
            // ignore background flag errors
          });
      }, delayMs);
    }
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
    ],
    queryFn: async () => {
      if (selectedUid === null) return null;
      const currentGen = policyGeneration;
      const currentSource = authSource;
      const currentUid = selectedUid;
      const folder = readingFolder;
      const msg = await getMessage(folder, currentUid, {
        loadImages: shouldRequestImages,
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
    enabled: selectedUid !== null,
    staleTime: 5_000,
  });

  // Stale response rejection: verify response generation and authorization source match current state
  const messageDetail = useMemo<MessageDetail | null>(() => {
    if (!detailResult || !detailResult.message) return null;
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

  // Automatically select the first message on wide screen if none selected
  useEffect(() => {
    if (
      messages.length > 0 &&
      selectedUid === null &&
      window.innerWidth >= 1024
    ) {
      // Auto-select skips unknown-provenance rows (cross-folder without
      // folder identity): refusing to open avoids a wrong same-uid detail
      // fetch (PM item 4).
      const firstKnown = messages.find((m) =>
        isCrossFolder ? m.folder_enc != null : true,
      );
      if (!firstKnown) return;
      setReadingFolder(firstKnown.folder_enc || activeFolder);
      // Verified auto-selected rows keep the thread context anchored even
      // if a later refresh removes the row (QA sequence ①); unverified
      // rows never anchor (gate stays closed). firstKnown fields drive
      // everything — unknown first rows are skipped above.
      if (firstKnown.thread_id != null) {
        setStackOrigin({
          uid: firstKnown.uid,
          folder_enc: firstKnown.folder_enc || activeFolder,
          fromStack: false,
        });
      } else {
        setStackOrigin(null);
      }
      setSelectedUid(firstKnown.uid);
    }
  }, [messages, selectedUid, activeFolder]);

  const toggleRail = () => setIsRailCollapsed((prev) => !prev);
  const listValidity = messageListData?.uid_validity;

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

  const undoMove = () => {
    const pending = moveUndo;
    if (!pending) return;
    const token = moveTokenRef.current;
    setMoveUndo(null);
    void moveMessages(pending.destinationEnc, {
      uids: pending.destinationUids,
      to: pending.sourceEnc,
      uid_validity: pending.destinationUidValidity,
    })
      .then(() => {
        if (moveTokenRef.current !== token) return;
        setMoveNotice(null);
        refetchMessages();
        refetchFolders();
        // Same-uid cross-box undo restores into the member's own folder —
        // the stack payload must be refetched too (UIUX review).
        threadApi.refetch();
      })
      .catch(() => {
        if (moveTokenRef.current !== token) return;
        setMoveUndo(pending);
      });
  };

  const refreshReadState = (folder: string, uids: number[]) => {
    void queryClient.invalidateQueries({ queryKey: ["webmail", "messages"] });
    void queryClient.invalidateQueries({ queryKey: ["webmail", "folders"] });
    for (const uid of uids) {
      void queryClient.invalidateQueries({
        queryKey: ["webmail", "detail", folder, uid],
      });
    }
    void threadApi.refetch();
  };

  const flagUids = async (uids: number[], add: string[], remove: string[]) => {
    if (uids.length === 0 || isScheduledView) return;
    // Stale-selection filter via the shared predicate: only uids still
    // present for the browsing folder may be flagged (no same-uid
    // cross-box writes).
    uids = uids.filter((uid) => currentFolderUidAllowed(uid, activeFolder));
    if (uids.length === 0) return;
    await flagMessages(activeFolder, {
      uids,
      add,
      remove,
      uid_validity: listValidity,
    });
    if (add.includes("\\Seen") || remove.includes("\\Seen")) {
      refreshReadState(activeFolder, uids);
    } else {
      refetchMessages();
      if (
        readingFolder === activeFolder &&
        selectedUid !== null &&
        uids.includes(selectedUid)
      )
        refetchDetail();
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
            m.uid === uid && (m.folder_enc ?? activeFolder) === activeFolder,
        );
      if (member.folder_enc == null && !isLoadedRow) return;
      const folderEnc = member.folder_enc ?? activeFolder;
      const isStarred = member.flags.includes("\\Flagged");
      await flagMessages(folderEnc, {
        uids: [uid],
        add: isStarred ? [] : ["\\Flagged"],
        remove: isStarred ? ["\\Flagged"] : [],
        uid_validity: member.uid_validity,
      });
      threadApi.refetch();
      if (folderEnc === activeFolder) {
        refetchMessages();
        if (selectedUid !== null && uid === selectedUid) refetchDetail();
      }
      return;
    }
    const msg = messages.find((m: MessageSummary) => m.uid === uid);
    if (!msg) return;
    const isStarred = msg.flags.includes("\\Flagged");
    await flagUids(
      [uid],
      isStarred ? [] : ["\\Flagged"],
      isStarred ? ["\\Flagged"] : [],
    );
  };

  const handleToggleRead = async (uid: number) => {
    const msg = messages.find((m: MessageSummary) => m.uid === uid);
    if (!msg) return;
    const isSeen = msg.flags.includes("\\Seen");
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

  const handleMoveSpecial = async (
    flag: "\\Archive" | "\\Trash",
    fallbackName: string,
    labelKey: string,
    explicit?: number[],
  ) => {
    let uids = targetUids(explicit);
    // Stale-selection filter: every uid must still exist in the current
    // list data for the browsing folder; vanished/unknown uids are dropped
    // so a background refresh can never re-enable a folder-scoped write
    // against a same-uid copy in another box (Backend audit).
    // Stale-selection filter via the shared predicate (Backend rec):
    // vanished/unknown uids are dropped before any folder-scoped write.
    uids = uids.filter((uid) => currentFolderUidAllowed(uid, activeFolder));
    if (uids.length === 0 || isScheduledView) return;
    if (flag === "\\Trash" && isTrashMailbox(folders, activeFolder)) {
      setPendingPermanentUids(uids);
      return;
    }
    const moved = await moveToSpecialFolder(
      folders,
      activeFolder,
      uids,
      listValidity,
      flag,
      fallbackName,
      {
        createFolder: (name) => createMailboxFolder(name),
        move: (source, body) => moveMessages(source, body),
        reloadFolders: async () => {
          const result = await refetchFolders();
          return result.data?.folders ?? folders;
        },
      },
    );
    if (!moved) return;
    selectionRef.current?.clear();
    refetchMessages();
    refetchFolders();
    showMoved(t(labelKey), moved.undo);
  };

  const confirmPermanentDelete = async () => {
    const uids = pendingPermanentUids ?? [];
    setPendingPermanentUids(null);
    if (uids.length === 0) return;
    await deleteMessages(activeFolder, {
      uids,
      uid_validity: listValidity,
    });
    selectionRef.current?.clear();
    refetchMessages();
    refetchFolders();
    if (selectedUid !== null && uids.includes(selectedUid)) {
      setSelectedUid(null);
    }
  };

  const handleDeleteMessage = (uid: number, folderEncHint?: string) => {
    if (derivedUnknown) return;
    // §11-5 stack scope: a member from another folder (Sent) is trashed
    // through its own folder+uid — the origin-folder move would 404 or,
    // with a same-numbered uid, hit the wrong message.
    const member = findStackMember(uid, folderEncHint);
    // Same write-safety rule as star: no folder, no write (unless the uid
    // resolves to a loaded row of the browsing folder).
    const fromApiMembers =
      useApiMembers && threadApi.members.some((m) => m.uid === uid);
    const isLoadedRow =
      !fromApiMembers &&
      messages.some(
        (m) => m.uid === uid && (m.folder_enc ?? activeFolder) === activeFolder,
      );
    if (member && member.folder_enc == null && !isLoadedRow) return;
    const folderEnc = member?.folder_enc ?? folderEncHint ?? activeFolder;
    void (async () => {
      if (folderEnc !== activeFolder) {
        if (isTrashMailbox(folders, folderEnc)) {
          setPendingPermanentUids([uid]);
          return;
        }
        const moved = await moveToSpecialFolder(
          folders,
          folderEnc,
          [uid],
          member?.uid_validity,
          "\\Trash",
          "webmail_next.folder_trash",
          {
            createFolder: (name) => createMailboxFolder(name),
            move: (source, body) => moveMessages(source, body),
            reloadFolders: async () => {
              const result = await refetchFolders();
              return result.data?.folders ?? folders;
            },
          },
        );
        if (!moved) return;
        refetchFolders();
        showMoved(t("webmail_next.folder_trash"), moved.undo);
        threadApi.refetch();
      } else {
        await handleMoveSpecial(
          "\\Trash",
          "Trash",
          "webmail_next.folder_trash",
          [uid],
        );
        threadApi.refetch();
      }
      // §11-5 expansion relay: deleting a stack card expands the next newer
      // member (else the previous one) and moves focus to its header.
      // Composite identity: a same-uid sibling in another folder is a
      // DIFFERENT card and must still be relayed to (QA blocker on #122).
      const deletedMember = member ?? { uid, folder_enc: undefined };
      // Only relay when the card removed is the one being READ (same uid
      // in another folder may be expanded simultaneously-feasible data).
      if (
        stackMembers.length > 1 &&
        selectedUid === uid &&
        readingFolder === folderEnc
      ) {
        const next = nextStackMemberAfterDelete(stackMembers, {
          uid,
          folder_enc: deletedMember.folder_enc,
        });
        if (next) {
          openMessage(next.uid, next.folder_enc, true);
          setThreadFocusKey(threadMemberKey(next));
          setThreadFocusNonce((n) => n + 1);
        }
      }
    })();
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
          m.uid === uid &&
          ((m as { folder_enc?: string }).folder_enc ?? activeFolder) ===
            folderEnc,
      );
    }
    return messages.find((m: MessageSummary) => m.uid === uid);
  };

  const contextHandlers: RowContextMenuActionHandlers = {
    onOpen: (uid, folderEnc) => {
      const msg = contextRow(uid, folderEnc);
      if (!msg) return;
      openMessage(uid, folderEnc);
    },
    onReply: (uid, folderEnc) => {
      const msg = contextRow(uid, folderEnc);
      if (msg) handleReply(msg);
    },
    onForward: (uid, folderEnc) => {
      const msg = contextRow(uid, folderEnc);
      if (msg) handleForward(msg);
    },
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
    if (enc !== activeFolder) return false; // writes are folder-scoped
    const rows = messages.filter((m) => m.uid === uid);
    if (rows.length === 0) return false;
    return rows.every((m) =>
      m.folder_enc != null ? m.folder_enc === enc : !isCrossFolder,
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
    if (source === folder.name_enc) return;
    if (
      isTrashMailbox(folders, source) &&
      isTrashMailbox(folders, folder.name_enc)
    )
      return;
    try {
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
      selectionRef.current?.clear();
      refetchMessages();
      refetchFolders();
      if (selectedUid !== null && targets.includes(selectedUid)) {
        setSelectedUid(null);
      }
      const targetMsg = messages.find((m: MessageSummary) =>
        targets.includes(m.uid),
      );
      const sender = targetMsg?.from?.[0]?.email || "";
      const ruleSuggestion = sender
        ? { sender, folder: decodeFolderName(folder.name) }
        : null;
      showMoved(decodeFolderName(folder.name), undo, ruleSuggestion);
    } catch {
      // Failure keeps the list untouched (rows return to their original place).
      refetchMessages();
    }
  };

  // --- P1-2: drop UIDs from the list onto a rail folder. ---
  const handleDropUids = async (folderEnc: string, uids: number[]) => {
    const folder = folders.find((f) => f.name_enc === folderEnc);
    if (!folder || uids.length === 0) return false;
    await handleMoveToFolder(folder, uids);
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
        list.find((f) => f.name_enc === created.name_enc) ??
        list.find((f) => f.name === (created.name ?? name)) ??
        null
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
      await renameMailboxFolder(nameEnc, name, validity);
      await refetchFolders();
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
      if (activeFolder === nameEnc) setActiveFolder(inboxEnc);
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

  const openInlineReply = (msg: ReplySource) => {
    void prepareReply(msg, false).then(setInlineReply);
  };

  const openInlineReplyAll = (msg: ReplySource) => {
    void prepareReply(msg, true).then(setInlineReply);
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
        add: active ? [] : [keyword],
        remove: active ? [keyword] : [],
      });
      refetchMessages();
      refetchDetail();
    } catch {
      // ignore flag errors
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
      if (selectedUid === uid) setSelectedUid(null);
      refetchMessages();
      void snoozesQuery.refetch();
      showMoved(t("webmail_next.folder_snoozed", "Snoozed"));
    } catch {
      // ignore snooze errors
    }
  };

  const buildReplyQuote = (msg: ReplySource) => {
    const from = msg.from?.[0]?.name
      ? `${msg.from[0].name} <${msg.from[0].email}>`
      : msg.from?.[0]?.email || "";
    // REVIEW-UIUX-014: same 24-hour clock as the list/reading panes.
    const dateStr = msg.date ? formatFullDate(msg.date, i18n.language) : "";
    const quoteHeader = `On ${dateStr}, ${from} wrote:`;
    const bodyHtml =
      msg.html || (msg.text ? `<p>${msg.text.replace(/\n/g, "<br>")}</p>` : "");
    const quotedHtml = `<p><br></p><div class="urmail-quoted-message"><p>${quoteHeader}</p><blockquote style="border-left: 2px solid #ccc; padding-left: 8px; margin-left: 8px;">${bodyHtml}</blockquote></div>`;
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
    void prepareReply(msg, replyAll).then((draft) => {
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
    const subject = msg.subject.toLowerCase().startsWith("fwd:")
      ? msg.subject
      : `Fwd: ${msg.subject}`;
    const { quotedHtml, quotedText } = buildReplyQuote(msg);
    if (msg.uid && msg.attachments && msg.attachments.length > 0) {
      void attachmentsToOutgoing(
        msg.folder_enc || readingFolder,
        msg.uid,
        msg.uid_validity,
        msg.attachments,
      )
        .then((outgoing) => {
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
        .catch(() =>
          setMoveNotice(t("page.webmail.forward_attachments_failed")),
        );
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
          (e.folder_enc ?? activeFolder) === readingFolder,
      );
      index = reading >= 0 ? reading : delta > 0 ? 0 : entries.length - 1;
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

  const onShortcut = useCallback(
    (action: ShortcutAction) => {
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
          );
        } else {
          // First-row fallback must also skip unknown-provenance rows:
          // they are refused and must not fetch a guessed same-uid detail.
          const first = loadedUids().find(
            (uid) =>
              !(
                isCrossFolder &&
                messages.some((m) => m.uid === uid && m.folder_enc == null)
              ),
          );
          if (first != null) openMessage(first);
        }
      } else if (action === "toggle-check") {
        const uid = cursorUid ?? loadedUids()[0];
        if (uid == null) return;
        // Folder-scoped selection: a foreign-box cursor row must not
        // toggle the browsing folder's same-numbered mail, and an unknown
        // provenance row must never enter the selection at all.
        if (cursorFolderEnc != null && cursorFolderEnc !== activeFolder) {
          return;
        }
        if (
          isCrossFolder &&
          messages.some((m) => m.uid === uid && m.folder_enc == null)
        ) {
          return;
        }
        selectionRef.current?.toggle(uid, false, false);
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
        setSelectedUid(null);
      } else if (action === "send") setSendNonce((nonce) => nonce + 1);
      else if (action === "close-compose") setIsComposeOpen(false);
      else if (action === "close-overlay") {
        if (isHelpOpen) setIsHelpOpen(false);
        else if (isSettingsOpen) setIsSettingsOpen(false);
        else if (isContactsOpen) setIsContactsOpen(false);
      }
    },
    // Handlers close over the latest list snapshot. Recreating the callback
    // is safe: the shortcut hook reads it from a ref.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [
      cursorUid,
      cursorFolderEnc,
      messageDetail,
      inboxEnc,
      isHelpOpen,
      isSettingsOpen,
      isContactsOpen,
      activeFolder,
      folders,
      listValidity,
      messages,
      selectedUid,
    ],
  );

  useMailboxShortcuts({
    composeOpen: isComposeOpen,
    overlayOpen: isHelpOpen || isSettingsOpen || isContactsOpen,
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
      (stackOrigin.folder_enc ?? activeFolder) === readingFolder
    )
      return false;
    const row =
      messages.find(
        (m) =>
          m.uid === selectedUid &&
          (m.folder_enc ?? activeFolder) === readingFolder,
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
          (m.folder_enc ?? activeFolder) === readingFolder,
      ) ??
      (readingFolder === activeFolder
        ? messages.find((m) => m.uid === selectedUid && m.folder_enc == null)
        : undefined);
    if (!selected?.thread_id) return selected ? [selected] : [];
    // §8 fallback stack is a SINGLE-BOX safety net only: a selected row
    // from another box (or mixed compat data) never spawns a stack from
    // the loaded list — the reading pane stays single-message instead of
    // reusing an untrusted thread context (QA compat probe).
    const selectedBox = selected.folder_enc ?? activeFolder;
    if (selectedBox !== activeFolder) {
      return [selected];
    }
    const siblings = messages.filter(
      (m) =>
        m.thread_id === selected.thread_id &&
        (m.folder_enc ?? activeFolder) === selectedBox,
    );
    return siblings.sort(
      (a, b) =>
        new Date(a.date || 0).getTime() - new Date(b.date || 0).getTime(),
    );
  }, [messages, derivedUnknown, selectedUid, readingFolder, activeFolder]);
  const threadMemberUids = useMemo(
    () => threadMembers.map((m) => m.uid),
    [threadMembers],
  );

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
        (m.folder_enc ?? activeFolder) === readingFolder,
    );
    if (exact) return { row: exact, anchoredByOrigin: false };
    // The stack origin wins over a same-uid row of ANOTHER box: opening
    // Sent 148 while the INBOX 148 row still exists must anchor on Sent.
    if (
      stackOrigin !== null &&
      stackOrigin.uid === selectedUid &&
      (stackOrigin.folder_enc ?? activeFolder) === readingFolder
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
    const legacy =
      readingFolder === activeFolder
        ? (messages.find(
            (m) => m.uid === selectedUid && m.folder_enc == null,
          ) ?? null)
        : null;
    return legacy ? { row: legacy, anchoredByOrigin: false } : null;
  }, [messages, stackOrigin, selectedUid, readingFolder, activeFolder]);
  const selectedRow = selectedRowInfo?.row ?? null;
  const selectedRowAnchoredByOrigin =
    selectedRowInfo?.anchoredByOrigin ?? false;
  const threadApi = useThreadMembers({
    originFolderEnc:
      selectedRow?.folder_enc ?? (selectedRow ? activeFolder : null),
    // Any known member anchors the thread query; list rows expose the
    // in-folder root as thread_id, stack-only members anchor on their uid.
    originUid: selectedRow?.thread_id ?? selectedRow?.uid ?? null,
    anchorUid: selectedRow?.uid ?? null,
    /* DEF-4 (产品决策 2): entry gates on thread_id presence for
       LIST rows (unverified rows omit it and must never fetch members).
       A stack-only member (not present in the loaded list) anchors the
       query via its own folder+uid — any known member is a valid origin
       (contract §1) — so the stack keeps working after the list row is
       gone (QA/UIUX review). */
    /* Gate on the CURRENT reading copy's thread_id only: after a refresh
     * that returns the row without thread_id (unverified) or removes it,
     * members must NOT re-fire via a historical origin (QA/PM ruling —
     * safe end is acceptable). stackOrigin now feeds only cursor/anchor
     * bookkeeping, not the gate. */
    /* Gate: enabled for the CURRENT copy with thread_id (verified list
     * rows), and for members opened FROM THE STACK (their own folder+uid
     * is a verifiable origin, contract §1). Historical origins must not
     * re-fire members: a refresh that returns the row without thread_id
     * (unverified) or removes it safely ENDS the query (QA/PM ruling —
     * safe end acceptable, no historical-origin re-fire). */
    /* Gate: current copy with thread_id (verified list rows), or a
     * STACK-ORIGIN open whose folder matches what is being read (the
     * member itself is a verifiable origin, contract §1). A refresh that
     * returns the row without thread_id (unverified) or removes it safely
     * ENDS the query — no historical list-origin re-fire (QA/PM ruling). */
    enabled: Boolean(
      !derivedUnknown &&
      selectedRow &&
      (selectedRow.thread_id != null ||
        (selectedRowAnchoredByOrigin &&
          stackOrigin?.fromStack === true &&
          stackOrigin.uid === selectedUid &&
          (stackOrigin.folder_enc ?? activeFolder) === readingFolder)),
    ),
  });
  const useApiMembers = !threadApi.isError && threadApi.members.length > 0;
  const stackMembers: MessageSummary[] = useApiMembers
    ? threadApi.members
    : threadMembers;
  // Thread-level bulk actions must stay within the origin folder scope —
  // cross-box members (Sent) are flagged through their own folders later.
  const actionableThreadUids = useApiMembers
    ? stackMembers
        .filter((m) => (m.folder ?? activeFolder) === activeFolder)
        .map((m) => m.uid)
    : threadMemberUids;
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
      m.uid === selectedUid && (m.folder_enc ?? activeFolder) === readingFolder,
  );
  const threadExpandedKey =
    expandedStackMember?.folder_enc != null
      ? threadMemberKey(expandedStackMember)
      : null;
  const sentFolderName = folders.find((f) => f.flags?.includes("\\Sent"))?.name;

  // §11-5 expansion relay focus target, composite keyed (cleared on
  // thread changes).
  const [threadFocusKey, setThreadFocusKey] = useState<string | null>(null);
  // A same-key re-relay must still move focus: the nonce forces the effect.
  const [threadFocusNonce, setThreadFocusNonce] = useState(0);
  useEffect(() => {
    setThreadFocusKey(null);
  }, [selectedRow?.thread_id, selectedRow?.folder_enc]);

  return (
    <div className="webmail-vellum-root min-h-screen h-screen flex flex-col bg-[var(--vellum-ground)] text-[var(--vellum-ink)] overflow-hidden">
      {/* FE-001 platform brand consumption: the title is unified by the effect above (unread prefix + brand name); theme and favicon inject via BrandAppearance. */}
      <BrandAppearance brand={brand} applyTitle={false} />
      {/* select-none stays on navigation, list rows and controls (they opt in
          individually); the reading-pane body must stay text-selectable for
          copy, so the workbench root must not disable selection globally. */}
      {/* 1. Global Header */}
      <WebmailHeader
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
        onOpenSettings={() => {
          setSettingsTab("account");
          setIsSettingsOpen(true);
        }}
        onOpenContacts={() => setIsContactsOpen(true)}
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
        searchParams={searchParams}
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

      {/* Vacation Active Top Banner */}
      {isVacationActive && (
        <div
          data-testid="vacation-active-banner"
          className="bg-[var(--vellum-warning-fill)] border-b border-[var(--vellum-warning-border)] text-[var(--vellum-warning-text)] px-4 py-2 text-xs flex items-center justify-between z-20 shrink-0"
        >
          <div
            className="flex items-center gap-2 cursor-pointer hover:underline"
            onClick={() => {
              setSettingsTab("vacation");
              setIsSettingsOpen(true);
            }}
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
      <div className="flex-1 flex overflow-hidden relative max-md:pb-12">
        <WebmailAppRail
          activeModule={activeModule}
          onSelectModule={(mod) => setActiveModule(mod)}
          onOpenSettings={() => {
            setSettingsTab("account");
            setIsSettingsOpen(true);
          }}
          onOpenHelp={() => setIsHelpOpen(true)}
          onLogout={() => {
            void deleteMailboxSession().finally(() => {
              clearMailboxSession();
              window.location.href = "/webmail/login";
            });
          }}
        />
        {activeModule === "calendar" ? (
          <WebmailCalendarWorkspace
            onBackToMail={() => setActiveModule("mail")}
          />
        ) : activeModule === "contacts" ? (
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
          />
        ) : (
          <>
            {/* Pane 1: Navigation Rail (220px or 64px collapsed; hidden on mobile 375px if message selected) */}
            <div
              className={`hidden md:flex h-full shrink-0 ${selectedUid ? "hidden lg:flex" : ""}`}
            >
              <WebmailNavigationRail
                isCollapsed={isRailCollapsed}
                activeFolder={activeFolder}
                onSelectFolder={(f) => {
                  // REVIEW-UIUX-004: navigating folders abandons any search —
                  // a failed search must never hijack the list area.
                  exitSearch();
                  setActiveFolder(f);
                  setSelectedUid(null);
                  setCursorUid(null);
                }}
                folders={folders}
                inboxUnread={inboxUnseen}
                quota={quota}
                onCompose={() => openCompose([], "")}
                onDropUids={handleDropUids}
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
                        className="p-3 rounded-lg border border-[var(--vellum-border)] bg-[var(--vellum-surface)] flex items-center justify-between gap-2"
                      >
                        <div className="min-w-0">
                          <div className="font-medium text-[var(--vellum-ink)] tabular-nums">
                            {formatFullDate(item.snooze_until, i18n.language)}
                          </div>
                          <div className="text-[var(--vellum-ink-secondary)] truncate">
                            {item.folder} #{item.uid}
                          </div>
                        </div>
                        <button
                          type="button"
                          onClick={() => {
                            void cancelMailboxSnooze(item.id).then(() => {
                              void snoozesQuery.refetch();
                              refetchMessages();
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
                        className="p-3 rounded-lg border border-[var(--vellum-border)] bg-[var(--vellum-surface)] flex items-center justify-between gap-2"
                      >
                        <div className="min-w-0">
                          <div className="font-medium text-[var(--vellum-ink)] tabular-nums">
                            {formatFullDate(item.send_at, i18n.language)}
                            <span className="sr-only">{item.send_at}</span>
                          </div>
                          <div className="text-[var(--vellum-ink-secondary)]">
                            {item.status}
                          </div>
                        </div>
                        {item.status === "pending" && (
                          <button
                            type="button"
                            onClick={() => {
                              void cancelScheduledSend(item.id).then(() => {
                                void scheduledQuery.refetch();
                              });
                            }}
                            className="px-2.5 py-1 rounded border border-[var(--vellum-border-strong)] text-xs text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)] shrink-0"
                          >
                            {t("common.cancel", "Cancel")}
                          </button>
                        )}
                      </div>
                    ))}
                  </div>
                ) : (
                  <WebmailMessageList
                    labels={labels}
                    folderName={folderDisplayName}
                    activeFolderEnc={activeFolder}
                    readingFolderEnc={readingFolder}
                    isCrossFolder={isCrossFolder}
                    messages={messages}
                    activeUid={selectedUid}
                    isSearchView={searchDraft.trim() !== ""}
                    onClearSearch={() => setSearchDraft("")}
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
                    totalCount={messageTotal}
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
                    moveFolders={folders.map((folder) => ({
                      name: folder.name,
                      name_enc: folder.name_enc,
                    }))}
                    onBulkArchive={(uids) =>
                      void handleMoveSpecial(
                        "\\Archive",
                        "Archive",
                        "webmail_next.folder_archive",
                        uids,
                      )
                    }
                    onBulkTrash={(uids) =>
                      void handleMoveSpecial(
                        "\\Trash",
                        "Trash",
                        "webmail_next.folder_trash",
                        uids,
                      )
                    }
                    onBulkRead={(uids) => void flagUids(uids, ["\\Seen"], [])}
                    onBulkUnread={(uids) => void flagUids(uids, [], ["\\Seen"])}
                    onBulkStar={(uids) =>
                      void flagUids(uids, ["\\Flagged"], [])
                    }
                    onBulkMove={(uids, folderName) => {
                      const destination = folders.find(
                        (folder) => folder.name === folderName,
                      );
                      if (!destination) return;
                      void handleMoveToFolder(destination, uids);
                    }}
                    onBindSelection={(api) => {
                      selectionRef.current = api;
                    }}
                    contextFolders={folders.map((folder) => ({
                      name: folder.name,
                      name_enc: folder.name_enc,
                    }))}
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
              className={`flex-1 h-full bg-[var(--vellum-ground)] flex flex-col overflow-y-auto ${
                selectedUid
                  ? "flex"
                  : desktopLayout === "list"
                    ? "hidden"
                    : "hidden md:flex"
              }`}
            >
              <WebmailErrorBoundary onReset={() => refetchDetail()}>
                <WebmailReadingPane
                  message={messageDetail || null}
                  folderEnc={readingFolder}
                  isLoading={isDetailLoading}
                  isError={isDetailError}
                  loadError={detailError instanceof Error ? detailError : null}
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
                  threadFocusKey={threadFocusKey}
                  threadFocusNonce={threadFocusNonce}
                  threadSentFolderName={sentFolderName}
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
                  onBack={() => setSelectedUid(null)}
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
                  onCreateRuleFromMessage={(msg) => {
                    const sender = msg.from?.[0]?.email || "";
                    setInitialRuleDraft({
                      from: sender || undefined,
                    });
                    setSettingsTab("rules");
                    setIsSettingsOpen(true);
                  }}
                  inlineReplySlot={
                    inlineReply ? (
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
                          refetchMessages();
                          threadApi.refetch();
                        }}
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
                            undefined,
                            undefined,
                            transferred.from,
                            transferred.bcc,
                          );
                        }}
                        onOpenAISettings={() => {
                          setSettingsTab("ai");
                          setIsSettingsOpen(true);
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
                  onOpenAISettings={() => {
                    setSettingsTab("ai");
                    setIsSettingsOpen(true);
                  }}
                  onMarkThreadRead={() => {
                    if (actionableThreadUids.length === 0) return;
                    void (async () => {
                      await flagMessages(activeFolder, {
                        uids: actionableThreadUids,
                        add: ["\\Seen"],
                        remove: [],
                      });
                      refetchMessages();
                      refetchDetail();
                    })();
                  }}
                  onArchiveThread={() =>
                    void handleMoveSpecial(
                      "\\Archive",
                      "Archive",
                      "webmail_next.folder_archive",
                      actionableThreadUids,
                    )
                  }
                  onDeleteThread={() =>
                    void handleMoveSpecial(
                      "\\Trash",
                      "Trash",
                      "webmail_next.folder_trash",
                      actionableThreadUids,
                    )
                  }
                />
              </WebmailErrorBoundary>
            </div>
          </>
        )}
      </div>

      {/* B2-3: mobile compose FAB (hidden when dock open; yields up when bulk bar active) */}
      {isMobileViewport && !isComposeOpen && (
        <button
          type="button"
          data-testid="mobile-compose-fab"
          aria-label={t("webmail_next.compose")}
          onClick={() => openCompose([], "")}
          className="fixed z-40 w-14 h-14 rounded-full flex items-center justify-center text-white hover:opacity-90 transition-opacity md:hidden"
          style={{
            right: "16px",
            bottom: `calc(${bulkActive ? 64 : 16}px + env(safe-area-inset-bottom))`,
            backgroundColor: "var(--vellum-cta)",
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
              className="h-9 px-3 rounded-t-lg bg-[var(--vellum-ink)] text-white text-xs font-medium shadow-lg max-w-[180px] truncate"
            >
              {md.subject || t("webmail_next.compose")}
            </button>
          ))}
        </div>
      )}

      {/* 3. Floating Compose Dock */}
      <WebmailComposeDock
        key={composeKey}
        isOpen={isComposeOpen}
        onClose={() => setIsComposeOpen(false)}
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
        onDraftDiscarded={() => refetchMessages()}
        onOpenAISettings={() => {
          setSettingsTab("ai");
          setIsSettingsOpen(true);
        }}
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
          setSelectedUid(null);
        }}
        onToggleTheme={() =>
          setThemeMode(themeMode === "dark" ? "light" : "dark")
        }
        onOpenSettings={() => {
          setSettingsTab("account");
          setIsSettingsOpen(true);
        }}
        onOpenCitationMessage={(fEnc, uid) => {
          openMessage(uid, fEnc, false, false, true);
        }}
      />
      <WebmailReauthModal
        open={isReauthOpen}
        address={cachedAddress}
        onUnlocked={() => {
          setIsReauthOpen(false);
          const addr = getMailboxAddress();
          if (addr) setCachedAddress(addr);
          void queryClient.invalidateQueries({ queryKey: ["webmail"] });
        }}
        onDismiss={() => setIsReauthOpen(false)}
      />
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
            setInitialRuleDraft({
              from: pendingSuggestRule.sender,
              folder: pendingSuggestRule.folder,
            });
            setSettingsTab("rules");
            setIsSettingsOpen(true);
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
      {pendingPermanentUids && (
        <div className="fixed inset-0 z-[70] flex items-center justify-center bg-black/30">
          <div
            role="dialog"
            data-testid="permanent-delete-dialog"
            className="bg-[var(--vellum-surface)] border border-[var(--vellum-border)] rounded-lg p-4 w-80"
          >
            <p className="text-sm text-[var(--vellum-ink)]">
              {t("webmail_next.permanent_delete_body")}
            </p>
            <div className="mt-4 flex justify-end gap-2">
              <button
                type="button"
                data-testid="permanent-delete-cancel"
                className="text-xs px-3 py-1.5"
                onClick={() => setPendingPermanentUids(null)}
              >
                {t("webmail_next.permanent_delete_cancel")}
              </button>
              <button
                type="button"
                data-testid="permanent-delete-confirm"
                className="text-xs px-3 py-1.5 bg-[var(--vellum-ink)] text-white rounded"
                onClick={() => void confirmPermanentDelete()}
              >
                {t("webmail_next.permanent_delete_confirm")}
              </button>
            </div>
          </div>
        </div>
      )}

      {/* 4. Immersive Settings Drawer (Layer 30, z-500) */}
      <WebmailErrorBoundary>
        <WebmailSettingsDrawer
          isOpen={isSettingsOpen}
          onClose={() => {
            setIsSettingsOpen(false);
            setInitialRuleDraft(undefined);
          }}
          initialTab={settingsTab}
          initialRuleDraft={initialRuleDraft}
          onVacationUpdated={refetchRules}
        />
      </WebmailErrorBoundary>

      {/* 5. Personal Contacts Modal */}
      <WebmailErrorBoundary>
        <WebmailContactsModal
          isOpen={isContactsOpen}
          onClose={() => setIsContactsOpen(false)}
          onComposeTo={(email) => {
            setComposeTo([email]);
            setIsComposeOpen(true);
          }}
        />
      </WebmailErrorBoundary>
    </div>
  );
}
