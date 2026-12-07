import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  Activity,
  Inbox,
  Mail,
  PenSquare,
  Settings,
  ShieldAlert,
} from "lucide-react";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import {
  getTelegramWebApp,
  hapticError,
  hapticSelection,
  hapticSuccess,
  loadTelegramSDK,
  subscribeTelegramEvents,
} from "./telegram-sdk";
import {
  authenticateMiniApp,
  batchTgMailAction,
  deleteTgBinding,
  getTgMailboxPreferences,
  listTgFolders,
  listTgMessages,
  listTgUnifiedMessages,
  moveTgMessage,
  performTgMailAction,
  readTgMessage,
  sendTgMail,
  setTgToken,
  summarizeTgMessage,
  TgContentPolicy,
  TgFolder,
  TgMailAction,
  TgMailboxBinding,
  TgMailboxPreferences,
  TgMessageDetail,
  TgMessageItem,
  tgPolicyAllows,
  updateTgBinding,
  updateTgMailboxPreferences,
} from "./tg-app-api";
import { TgBindView } from "./tg-bind-view";
import { ComposeSeed, PendingTgSend, TgComposeView } from "./tg-compose-view";
import { TgInboxView, UNIFIED_MAILBOX_ID } from "./tg-inbox-view";
import { TgMessageDetailView } from "./tg-message-detail";
import { TgOpsView } from "./tg-ops-view";
import { loadTgAppPrefs, useTgAppPrefs } from "./tg-app-prefs";
import { TgSettingsView } from "./tg-settings-view";
import {
  formatMailDetailDate,
  getFolderUnread,
  isArchiveFolder,
  isDraftsFolder,
  isSpamFolder,
  TG_SAFE_BOTTOM,
  TG_SAFE_TOP,
} from "./tg-app-utils";

type ActiveTab = "inbox" | "compose" | "ops" | "settings";

const PAGE_SIZE = 25;

export function TgAppPage() {
  const { t } = useTranslation();
  const errorMessage = useApiErrorMessage();
  const errorMessageRef = useRef(errorMessage);
  errorMessageRef.current = errorMessage;

  const [bootState, setBootState] = useState<
    "loading" | "ready" | "no_sdk" | "error"
  >("loading");
  const [bootError, setBootError] = useState<string | null>(null);
  const [dark, setDark] = useState<boolean>(false);
  const [tgUsername, setTgUsername] = useState("");
  const [opsAuthorized, setOpsAuthorized] = useState(false);
  const [contentPolicy, setContentPolicy] = useState<
    TgContentPolicy | undefined
  >(undefined);
  const [bindings, setBindings] = useState<TgMailboxBinding[]>([]);
  const [activeMailboxId, setActiveMailboxId] = useState<number>(0);

  const [activeTab, setActiveTab] = useState<ActiveTab>("inbox");
  const [showBindForm, setShowBindForm] = useState(false);
  const [initialBindToken, setInitialBindToken] = useState<string | undefined>(
    undefined,
  );
  const [toast, setToast] = useState<string | null>(null);

  // Inbox state
  const [folders, setFolders] = useState<TgFolder[]>([]);
  const [folder, setFolder] = useState("INBOX");
  const [unreadOnly, setUnreadOnly] = useState(false);
  const unreadOnlyRef = useRef(unreadOnly);
  unreadOnlyRef.current = unreadOnly;
  const [starredOnly, setStarredOnly] = useState(false);
  const [searchQuery, setSearchQuery] = useState("");
  const [messages, setMessages] = useState<TgMessageItem[]>([]);
  const [total, setTotal] = useState(0);
  const [hasMore, setHasMore] = useState(false);
  const [listLoading, setListLoading] = useState(false);
  const [loadingMore, setLoadingMore] = useState(false);
  const [listError, setListError] = useState<string | null>(null);

  // Message detail state
  const [selectedRef, setSelectedRef] = useState<{
    mailboxId: number;
    folder: string;
    uid: number;
  } | null>(null);
  const [detail, setDetail] = useState<TgMessageDetail | null>(null);
  const [detailLoading, setDetailLoading] = useState(false);
  const [imagesLoaded, setImagesLoaded] = useState(false);
  const [summaryText, setSummaryText] = useState<string | null>(null);
  const [summaryLoading, setSummaryLoading] = useState(false);
  const [actionBusy, setActionBusy] = useState(false);

  // Compose seed & preferences
  const [composeSeed, setComposeSeed] = useState<ComposeSeed | null>(null);
  const [appPrefs, updateAppPrefs] = useTgAppPrefs();
  const appPrefsRef = useRef(appPrefs);
  appPrefsRef.current = appPrefs;
  const [mailboxPrefsById, setMailboxPrefsById] = useState<
    Record<number, TgMailboxPreferences>
  >({});
  const [pendingSend, setPendingSend] = useState<PendingTgSend | null>(null);
  const undoTimerRef = useRef<number | null>(null);

  // Monotonic request IDs to prevent stale async responses from overwriting newer selections.
  const inboxReqRef = useRef(0);
  const foldersReqRef = useRef(0);
  const detailReqRef = useRef(0);

  const adjustFolderUnread = useCallback(
    (targetFolder: string, delta: number) => {
      if (!delta) return;
      const lowerTarget = targetFolder.toLowerCase().trim();
      setFolders((prev) =>
        prev.map((f) => {
          if (f.name.toLowerCase().trim() !== lowerTarget) return f;
          const cur = getFolderUnread(f);
          const next = Math.max(0, cur + delta);
          if (next === cur) return f;
          return { ...f, unread: next, unseen: next };
        }),
      );
    },
    [],
  );

  const loadFoldersForMailbox = useCallback((mbId: number) => {
    const reqId = ++foldersReqRef.current;
    if (mbId <= 0) {
      setFolders([]);
      return;
    }
    void listTgFolders(mbId)
      .then((r) => {
        if (reqId !== foldersReqRef.current) return;
        setFolders(r.folders ?? []);
      })
      .catch(() => {});
  }, []);

  const showToast = useCallback((text: string) => {
    setToast(text);
  }, []);

  useEffect(() => {
    if (!toast) return;
    const id = window.setTimeout(() => setToast(null), 2600);
    return () => window.clearTimeout(id);
  }, [toast]);

  const activeBinding = useMemo(() => {
    if (activeMailboxId > 0) {
      const found = bindings.find((b) => b.mailbox_id === activeMailboxId);
      if (found) return found;
    }
    return bindings.find((b) => b.is_default) ?? bindings[0] ?? null;
  }, [bindings, activeMailboxId]);

  const loadMailboxPreferences = useCallback((mailboxIds: number[]) => {
    for (const mbId of mailboxIds) {
      if (!mbId || mbId <= 0) continue;
      void getTgMailboxPreferences(mbId)
        .then((prefs) => {
          setMailboxPrefsById((prev) => ({ ...prev, [mbId]: prefs }));
        })
        .catch(() => {});
    }
  }, []);

  const loadInbox = useCallback(
    async (
      mbId: number,
      targetFolder: string,
      unread: boolean,
      starred: boolean,
      q: string,
      opts: { append?: boolean; offset?: number } = {},
    ) => {
      if (!mbId) return;
      const reqId = ++inboxReqRef.current;
      if (opts.append) setLoadingMore(true);
      else setListLoading(true);
      setListError(null);
      try {
        if (mbId === UNIFIED_MAILBOX_ID) {
          const limit = opts.append
            ? Math.min(50, (opts.offset ?? PAGE_SIZE) + PAGE_SIZE)
            : PAGE_SIZE;
          const res = await listTgUnifiedMessages({
            unread_only: unread,
            starred_only: starred,
            q,
            limit,
          });
          if (reqId !== inboxReqRef.current) return;
          setMessages(res.messages ?? []);
          setTotal(res.total ?? 0);
          setHasMore(Boolean(res.has_more) && limit < 50);
          return;
        }
        const res = await listTgMessages(mbId, {
          folder: targetFolder,
          unread_only: unread,
          starred_only: starred,
          q,
          limit: PAGE_SIZE,
          offset: opts.offset ?? 0,
        });
        if (reqId !== inboxReqRef.current) return;
        const nextItems = res.messages ?? [];
        setTotal(res.total ?? nextItems.length);
        setHasMore(Boolean(res.has_more));
        if (opts.append) {
          setMessages((prev) => {
            const seen = new Set(
              prev.map((m) => `${m.mailbox_id ?? mbId}:${m.uid}`),
            );
            const merged = [...prev];
            for (const item of nextItems) {
              const key = `${item.mailbox_id ?? mbId}:${item.uid}`;
              if (!seen.has(key)) merged.push(item);
            }
            return merged;
          });
        } else {
          setMessages(nextItems);
        }
      } catch (err: unknown) {
        if (reqId !== inboxReqRef.current) return;
        setListError(errorMessageRef.current(err));
      } finally {
        if (reqId === inboxReqRef.current) {
          setListLoading(false);
          setLoadingMore(false);
        }
      }
    },
    [],
  );

  const openMessage = useCallback(
    async (
      mbId: number,
      targetFolder: string,
      uid: number,
      forceLoadImages = false,
    ) => {
      const reqId = ++detailReqRef.current;
      setSelectedRef({ mailboxId: mbId, folder: targetFolder, uid });
      if (!forceLoadImages) {
        setDetail(null);
        setSummaryText(null);
        setImagesLoaded(false);
      }
      setDetailLoading(true);
      try {
        const wa = getTelegramWebApp();
        const isDark = wa?.colorScheme === "dark";
        const theme: "light" | "dark" =
          isDark && !appPrefsRef.current.lightEmailPaperInDark
            ? "dark"
            : "light";
        const res = await readTgMessage(mbId, uid, targetFolder, {
          loadImages: forceLoadImages ? true : undefined,
          markSeen: appPrefsRef.current.autoMarkRead,
          theme,
        });
        if (reqId !== detailReqRef.current) return;
        setDetail(res);
        setImagesLoaded(Boolean(res.remote_images_loaded || forceLoadImages));

        if (res.unread !== true) {
          let wasUnread = false;
          setMessages((prev) => {
            const target = prev.find(
              (m) =>
                m.uid === uid &&
                (m.mailbox_id === undefined || m.mailbox_id === mbId),
            );
            if (target?.unread) wasUnread = true;
            if (unreadOnlyRef.current) {
              return prev.filter(
                (m) =>
                  !(
                    m.uid === uid &&
                    (m.mailbox_id === undefined || m.mailbox_id === mbId)
                  ),
              );
            }
            return prev.map((m) =>
              m.uid === uid &&
              (m.mailbox_id === undefined || m.mailbox_id === mbId)
                ? { ...m, unread: false }
                : m,
            );
          });
          if (wasUnread) {
            adjustFolderUnread(targetFolder, -1);
            if (unreadOnlyRef.current) {
              setTotal((n) => Math.max(0, n - 1));
            }
          }
        }
      } catch (err: unknown) {
        if (reqId !== detailReqRef.current) return;
        if (!forceLoadImages) {
          setSelectedRef(null);
          setDetail(null);
          setSummaryText(null);
        }
        setListError(errorMessageRef.current(err));
      } finally {
        if (reqId === detailReqRef.current) {
          setDetailLoading(false);
        }
      }
    },
    [adjustFolderUnread],
  );

  // Boot Telegram SDK & authenticate
  useEffect(() => {
    let cancelled = false;
    let unsubscribe = () => {};

    async function boot() {
      const wa = await loadTelegramSDK();
      if (cancelled) return;
      if (wa) {
        setDark(wa.colorScheme === "dark");
        unsubscribe = subscribeTelegramEvents(wa, (scheme) =>
          setDark(scheme === "dark"),
        );
      }
      const initData = wa?.initData?.trim() ?? "";
      if (!initData) {
        setBootState("no_sdk");
        return;
      }
      try {
        const auth = await authenticateMiniApp(initData);
        if (cancelled) return;
        setTgToken(auth.token);
        setTgUsername(auth.telegram_user?.username ?? "");
        const isOps = Boolean(auth.ops_authorized);
        setOpsAuthorized(isOps);
        const list = auth.bindings ?? [];
        const resolvedPolicy =
          auth.content_policy ?? list[0]?.content_policy ?? undefined;
        setContentPolicy(resolvedPolicy);
        setBindings(list);

        const def = list.find((b) => b.is_default) ?? list[0];
        const sp = new URLSearchParams(window.location.search);
        const bindTok = sp.get("bind_token")?.trim();
        if (bindTok) {
          setInitialBindToken(bindTok);
          setShowBindForm(true);
        }

        const tabParam = sp.get("tab");
        if (
          tabParam === "compose" &&
          list.length > 0 &&
          tgPolicyAllows(resolvedPolicy, "send")
        ) {
          setActiveTab("compose");
        } else if (tabParam === "ops" && isOps) {
          setActiveTab("ops");
        } else if (list.length === 0 && isOps) {
          setActiveTab("ops");
        }

        const mbParam = Number(sp.get("mb") ?? "0");
        const folderParam = sp.get("folder") ?? "INBOX";
        const uidParam = Number(sp.get("uid") ?? "0");
        const initialPrefs = loadTgAppPrefs();
        const useUnifiedStart =
          mbParam <= 0 &&
          uidParam <= 0 &&
          list.length > 1 &&
          initialPrefs.defaultStartupView === "unified";
        const targetMb = useUnifiedStart
          ? UNIFIED_MAILBOX_ID
          : mbParam > 0
            ? mbParam
            : (def?.mailbox_id ?? 0);
        if (targetMb !== 0) setActiveMailboxId(targetMb);
        if (folderParam) setFolder(folderParam);

        setBootState("ready");

        if (list.length > 0) {
          loadMailboxPreferences(list.map((b) => b.mailbox_id));
        }
        if (targetMb !== 0) {
          if (targetMb > 0) {
            loadFoldersForMailbox(targetMb);
          }
          void loadInbox(targetMb, folderParam, false, false, "");
          if (uidParam > 0 && targetMb > 0) {
            void openMessage(targetMb, folderParam, uidParam);
          }
        }
      } catch (err: unknown) {
        if (!cancelled) {
          setBootError(errorMessageRef.current(err));
          setBootState("error");
        }
      }
    }

    void boot();
    return () => {
      cancelled = true;
      unsubscribe();
    };
  }, [loadFoldersForMailbox, loadInbox, loadMailboxPreferences, openMessage]);

  // Sync native Telegram BackButton for detail view or add-mailbox bind form
  useEffect(() => {
    const wa = getTelegramWebApp();
    if (!wa?.BackButton) return;
    const canGoBack =
      selectedRef !== null ||
      (showBindForm && (bindings.length > 0 || opsAuthorized));
    if (!canGoBack) {
      wa.BackButton.hide();
      return;
    }
    const onBack = () => {
      if (selectedRef !== null) {
        detailReqRef.current += 1;
        setSelectedRef(null);
        setDetail(null);
        setSummaryText(null);
      } else if (showBindForm) {
        setShowBindForm(false);
        setInitialBindToken(undefined);
      }
    };
    wa.BackButton.show();
    wa.BackButton.onClick(onBack);
    return () => {
      wa.BackButton?.offClick(onBack);
      wa.BackButton?.hide();
    };
  }, [selectedRef, showBindForm, bindings.length, opsAuthorized]);

  const handleBound = (binding?: TgMailboxBinding) => {
    setShowBindForm(false);
    setInitialBindToken(undefined);
    if (binding) {
      setBindings((prev) => {
        const filtered = prev.filter(
          (b) => b.mailbox_id !== binding.mailbox_id,
        );
        return [binding, ...filtered];
      });
      setActiveMailboxId(binding.mailbox_id);
      setFolder("INBOX");
      setActiveTab("inbox");
      loadFoldersForMailbox(binding.mailbox_id);
      loadMailboxPreferences([binding.mailbox_id]);
      void loadInbox(binding.mailbox_id, "INBOX", false, false, "");
    }
    showToast(t("tg_app.bind_success_toast", { defaultValue: "账号绑定成功" }));
  };

  const handleSelectMailbox = (nextMbId: number) => {
    detailReqRef.current += 1;
    setActiveMailboxId(nextMbId);
    setFolder("INBOX");
    setSelectedRef(null);
    setDetail(null);
    loadFoldersForMailbox(nextMbId);
    void loadInbox(nextMbId, "INBOX", unreadOnly, starredOnly, searchQuery);
  };

  const handleQuickAction = async (
    item: TgMessageItem,
    action: TgMailAction,
  ) => {
    const mbId = item.mailbox_id ?? activeMailboxId;
    const fld = item.folder ?? folder;
    if (!mbId || mbId === UNIFIED_MAILBOX_ID) return;
    try {
      await performTgMailAction(mbId, item.uid, fld, action);
      hapticSuccess();
      if (action === "archive" || action === "spam" || action === "delete") {
        setMessages((prev) =>
          prev.filter(
            (m) =>
              !(
                m.uid === item.uid &&
                (m.mailbox_id === undefined || m.mailbox_id === mbId)
              ),
          ),
        );
        setTotal((n) => Math.max(0, n - 1));
        if (item.unread && activeMailboxId === mbId) {
          adjustFolderUnread(fld, -1);
        }
      } else if (action === "read" || action === "unread") {
        const nextUnread = action === "unread";
        const delta = nextUnread ? (item.unread ? 0 : 1) : item.unread ? -1 : 0;
        if (delta !== 0 && activeMailboxId === mbId) {
          adjustFolderUnread(fld, delta);
        }
        setMessages((prev) => {
          if (unreadOnly && !nextUnread) {
            return prev.filter(
              (m) =>
                !(
                  m.uid === item.uid &&
                  (m.mailbox_id === undefined || m.mailbox_id === mbId)
                ),
            );
          }
          return prev.map((m) =>
            m.uid === item.uid &&
            (m.mailbox_id === undefined || m.mailbox_id === mbId)
              ? { ...m, unread: nextUnread }
              : m,
          );
        });
        if (unreadOnly && !nextUnread && item.unread) {
          setTotal((n) => Math.max(0, n - 1));
        }
      }
      showToast(
        action === "archive"
          ? t("tg_app.toast_archived", { defaultValue: "已归档" })
          : action === "read"
            ? t("tg_app.toast_marked_read", { defaultValue: "已标为已读" })
            : action === "unread"
              ? t("tg_app.toast_marked_unread", { defaultValue: "已标为未读" })
              : t("tg_app.toast_done", { defaultValue: "操作完成" }),
      );
    } catch (err: unknown) {
      hapticError();
      setListError(errorMessage(err));
    }
  };

  const handleBatchAction = async (
    items: TgMessageItem[],
    action: TgMailAction,
  ) => {
    // Group by (mailbox_id, folder) so batch works in both single and unified inbox!
    const groups = new Map<
      string,
      { mailboxId: number; folder: string; uids: number[] }
    >();
    for (const item of items) {
      const mbId = item.mailbox_id ?? activeMailboxId;
      const fld = item.folder ?? folder;
      if (!mbId || mbId === UNIFIED_MAILBOX_ID) continue;
      const k = `${mbId}:${fld}`;
      const existing = groups.get(k);
      if (existing) existing.uids.push(item.uid);
      else groups.set(k, { mailboxId: mbId, folder: fld, uids: [item.uid] });
    }
    try {
      for (const g of groups.values()) {
        await batchTgMailAction(g.mailboxId, g.folder, g.uids, action);
      }
      hapticSuccess();
      const affected = new Set(
        items.map((i) => `${i.mailbox_id ?? activeMailboxId}:${i.uid}`),
      );
      if (action === "archive" || action === "spam" || action === "delete") {
        setMessages((prev) =>
          prev.filter(
            (m) => !affected.has(`${m.mailbox_id ?? activeMailboxId}:${m.uid}`),
          ),
        );
        setTotal((n) => Math.max(0, n - items.length));
        if (activeMailboxId > 0) {
          const unreadDelta = items.filter(
            (i) =>
              i.unread && (i.mailbox_id ?? activeMailboxId) === activeMailboxId,
          ).length;
          if (unreadDelta > 0) adjustFolderUnread(folder, -unreadDelta);
        }
      } else if (action === "read" || action === "unread") {
        const nextUnread = action === "unread";
        if (activeMailboxId > 0) {
          const delta = items.reduce((acc, i) => {
            if ((i.mailbox_id ?? activeMailboxId) !== activeMailboxId)
              return acc;
            if (nextUnread) return acc + (i.unread ? 0 : 1);
            return acc + (i.unread ? -1 : 0);
          }, 0);
          if (delta !== 0) adjustFolderUnread(folder, delta);
        }
        setMessages((prev) => {
          if (unreadOnly && !nextUnread) {
            return prev.filter(
              (m) =>
                !affected.has(`${m.mailbox_id ?? activeMailboxId}:${m.uid}`),
            );
          }
          return prev.map((m) =>
            affected.has(`${m.mailbox_id ?? activeMailboxId}:${m.uid}`)
              ? { ...m, unread: nextUnread }
              : m,
          );
        });
        if (unreadOnly && !nextUnread) {
          const removedCount = items.filter((i) => i.unread).length;
          if (removedCount > 0) setTotal((n) => Math.max(0, n - removedCount));
        }
      }
      showToast(
        t("tg_app.toast_batch_done", {
          count: items.length,
          defaultValue: `已处理 ${items.length} 封邮件`,
        }),
      );
    } catch (err: unknown) {
      hapticError();
      setListError(errorMessage(err));
    }
  };

  const handleDetailAction = async (action: TgMailAction) => {
    if (!detail) return;
    setActionBusy(true);
    try {
      await performTgMailAction(
        detail.mailbox_id,
        detail.uid,
        detail.folder,
        action,
      );
      hapticSuccess();
      if (action === "archive" || action === "spam" || action === "delete") {
        setMessages((prev) =>
          prev.filter(
            (m) =>
              !(
                m.uid === detail.uid &&
                (m.mailbox_id === undefined ||
                  m.mailbox_id === detail.mailbox_id)
              ),
          ),
        );
        setTotal((n) => Math.max(0, n - 1));
        if (detail.unread && activeMailboxId === detail.mailbox_id) {
          adjustFolderUnread(detail.folder, -1);
        }
        detailReqRef.current += 1;
        setSelectedRef(null);
        setDetail(null);
        setSummaryText(null);
        showToast(
          action === "delete"
            ? t("tg_app.toast_deleted", { defaultValue: "已删除" })
            : action === "archive"
              ? t("tg_app.toast_archived", { defaultValue: "已归档" })
              : t("tg_app.toast_spam", { defaultValue: "已移至垃圾邮件" }),
        );
      } else if (action === "unread" || action === "read") {
        const nextUnread = action === "unread";
        const wasUnread = Boolean(detail.unread);
        const delta = nextUnread ? (wasUnread ? 0 : 1) : wasUnread ? -1 : 0;
        if (delta !== 0 && activeMailboxId === detail.mailbox_id) {
          adjustFolderUnread(detail.folder, delta);
        }
        setDetail((prev) => (prev ? { ...prev, unread: nextUnread } : prev));
        setMessages((prev) => {
          if (unreadOnlyRef.current && !nextUnread) {
            return prev.filter(
              (m) =>
                !(
                  m.uid === detail.uid &&
                  (m.mailbox_id === undefined ||
                    m.mailbox_id === detail.mailbox_id)
                ),
            );
          }
          return prev.map((m) =>
            m.uid === detail.uid &&
            (m.mailbox_id === undefined || m.mailbox_id === detail.mailbox_id)
              ? { ...m, unread: nextUnread }
              : m,
          );
        });
        if (unreadOnlyRef.current && !nextUnread && wasUnread) {
          setTotal((n) => Math.max(0, n - 1));
        }
      } else if (action === "star" || action === "unstar") {
        const nextFlagged = action === "star";
        setDetail((prev) => (prev ? { ...prev, flagged: nextFlagged } : prev));
        setMessages((prev) =>
          prev.map((m) =>
            m.uid === detail.uid &&
            (m.mailbox_id === undefined || m.mailbox_id === detail.mailbox_id)
              ? { ...m, flagged: nextFlagged }
              : m,
          ),
        );
      }
    } catch (err: unknown) {
      hapticError();
      setListError(errorMessage(err));
    } finally {
      setActionBusy(false);
    }
  };

  const effectivePolicy = activeBinding?.content_policy ?? contentPolicy;
  const canReadBody = tgPolicyAllows(effectivePolicy, "read");
  const canSummarize = tgPolicyAllows(effectivePolicy, "summarize");
  const canSendMail = tgPolicyAllows(effectivePolicy, "send");

  const handleSummarize = async () => {
    if (!detail || !canSummarize) return;
    setSummaryLoading(true);
    try {
      const res = await summarizeTgMessage(
        detail.mailbox_id,
        detail.uid,
        detail.folder,
      );
      setSummaryText(res.summary_text || JSON.stringify(res.summary ?? ""));
      hapticSuccess();
    } catch (err: unknown) {
      hapticError();
      setSummaryText(errorMessage(err));
    } finally {
      setSummaryLoading(false);
    }
  };

  const handleReplyFromDetail = (mode: "reply" | "reply_all" | "forward") => {
    if (!detail) return;
    const selfEmail = (
      bindings.find((b) => b.mailbox_id === detail.mailbox_id)
        ?.mailbox_address ?? ""
    ).toLowerCase();
    const senderEmail = detail.from?.[0]?.email ?? "";
    const replyTarget = detail.reply_to?.[0]?.email || senderEmail;
    const origDate = formatMailDetailDate(detail.date);
    const origText = (detail.text || "").slice(0, 4000);
    const quoteHeader = `--- ${senderEmail}${origDate ? ` (${origDate})` : ""} ---`;
    const quotedText = origText ? `${quoteHeader}\n${origText}` : "";

    let to = replyTarget;
    let cc = "";
    let subject = detail.subject || "";

    if (mode === "forward") {
      to = "";
      if (!/^fwd:/i.test(subject)) subject = `Fwd: ${subject}`;
    } else {
      if (!/^re:/i.test(subject)) subject = `Re: ${subject}`;
      if (mode === "reply_all") {
        const excluded = new Set([
          selfEmail,
          senderEmail.toLowerCase(),
          replyTarget.toLowerCase(),
        ]);
        const others = [
          ...(detail.to ?? []).map((a) => a.email),
          ...(detail.cc ?? []).map((a) => a.email),
        ].filter((addr) => {
          const low = addr.toLowerCase();
          return low && !excluded.has(low);
        });
        cc = Array.from(new Set(others)).join(", ");
      }
    }

    setComposeSeed({
      mailboxId: detail.mailbox_id,
      to,
      cc,
      subject,
      body: "",
      quotedText,
      inReplyTo: mode === "forward" ? "" : detail.message_id || "",
      references: mode === "forward" ? "" : detail.message_id || "",
      nonce: Date.now(),
    });
    detailReqRef.current += 1;
    setSelectedRef(null);
    setDetail(null);
    setActiveTab("compose");
  };

  const handleUpdateBinding = async (
    mailboxId: number,
    patch: {
      notify_enabled?: boolean;
      is_default?: boolean;
      auto_summary_on_match?: boolean;
      filters?: { senders: string[]; folders: string[] };
    },
  ) => {
    try {
      const res = await updateTgBinding(mailboxId, patch);
      setBindings((prev) =>
        prev.map((b) => {
          if (b.mailbox_id === mailboxId) return res.binding;
          if (patch.is_default) return { ...b, is_default: false };
          return b;
        }),
      );
      hapticSuccess();
      showToast(t("tg_app.toast_saved", { defaultValue: "设置已保存" }));
    } catch (err: unknown) {
      hapticError();
      setListError(errorMessage(err));
    }
  };

  const handleUnbind = async (mailboxId: number) => {
    try {
      await deleteTgBinding(mailboxId);
      const remaining = bindings.filter((b) => b.mailbox_id !== mailboxId);
      setBindings(remaining);
      hapticSuccess();
      showToast(t("tg_app.toast_unbound", { defaultValue: "已解除绑定" }));
      if (remaining.length === 0) {
        setActiveMailboxId(0);
        setMessages([]);
        if (opsAuthorized) setActiveTab("ops");
      } else if (
        activeMailboxId === mailboxId ||
        activeMailboxId === UNIFIED_MAILBOX_ID
      ) {
        const nextMb = remaining[0].mailbox_id;
        setActiveMailboxId(nextMb);
        void loadInbox(nextMb, "INBOX", false, false, "");
      }
    } catch (err: unknown) {
      hapticError();
      setListError(errorMessage(err));
    }
  };

  const handleUpdateMailboxPrefs = async (
    mailboxId: number,
    patch: {
      allow_all_remote_images?: boolean;
      add_trusted_sender?: string;
      remove_trusted_sender?: string;
    },
  ) => {
    try {
      const updated = await updateTgMailboxPreferences(mailboxId, patch);
      setMailboxPrefsById((prev) => ({ ...prev, [mailboxId]: updated }));
      hapticSuccess();
      showToast(t("tg_app.toast_saved", { defaultValue: "设置已保存" }));
    } catch (err: unknown) {
      hapticError();
      setListError(errorMessage(err));
    }
  };

  const handleTrustSender = async (email: string) => {
    if (!detail || !email) return;
    try {
      const updated = await updateTgMailboxPreferences(detail.mailbox_id, {
        add_trusted_sender: email,
      });
      setMailboxPrefsById((prev) => ({
        ...prev,
        [detail.mailbox_id]: updated,
      }));
      hapticSuccess();
      showToast(
        t("tg_app.toast_sender_trusted", { defaultValue: "已信任此发件人" }),
      );
      await openMessage(detail.mailbox_id, detail.folder, detail.uid, true);
    } catch (err: unknown) {
      hapticError();
      setListError(errorMessage(err));
    }
  };

  const handleMoveMessage = async (targetFolder: string) => {
    if (!detail) return;
    setActionBusy(true);
    try {
      await moveTgMessage(
        detail.mailbox_id,
        detail.uid,
        detail.folder,
        targetFolder,
      );
      hapticSuccess();
      setMessages((prev) =>
        prev.filter(
          (m) =>
            !(
              m.uid === detail.uid &&
              (m.mailbox_id === undefined || m.mailbox_id === detail.mailbox_id)
            ),
        ),
      );
      setTotal((n) => Math.max(0, n - 1));
      if (detail.unread && activeMailboxId === detail.mailbox_id) {
        adjustFolderUnread(detail.folder, -1);
        adjustFolderUnread(targetFolder, 1);
      }
      detailReqRef.current += 1;
      setSelectedRef(null);
      setDetail(null);
      setSummaryText(null);
      showToast(t("tg_app.toast_moved", { defaultValue: "已移动邮件" }));
    } catch (err: unknown) {
      hapticError();
      setListError(errorMessage(err));
    } finally {
      setActionBusy(false);
    }
  };

  const handleContinueDraft = () => {
    if (!detail) return;
    setComposeSeed({
      mailboxId: detail.mailbox_id,
      to: (detail.to ?? []).map((a) => a.email).join(", "),
      cc: (detail.cc ?? []).map((a) => a.email).join(", "),
      subject: detail.subject || "",
      body: detail.text || "",
      skipSignature: true,
      nonce: Date.now(),
    });
    detailReqRef.current += 1;
    setSelectedRef(null);
    setDetail(null);
    setActiveTab("compose");
  };

  const handleQueueSend = (pending: PendingTgSend) => {
    if (undoTimerRef.current !== null) {
      window.clearTimeout(undoTimerRef.current);
      undoTimerRef.current = null;
    }
    setPendingSend(pending);
    setComposeSeed(null);
    setActiveTab("inbox");
    undoTimerRef.current = window.setTimeout(() => {
      undoTimerRef.current = null;
      setPendingSend(null);
      void sendTgMail(pending.mailboxId, pending.payload)
        .then(() => {
          hapticSuccess();
          showToast(t("tg_app.sent_success", { defaultValue: "邮件已发送" }));
        })
        .catch((err: unknown) => {
          hapticError();
          setListError(errorMessageRef.current(err));
        });
    }, 5000);
  };

  const handleUndoSend = () => {
    if (!pendingSend) return;
    if (undoTimerRef.current !== null) {
      window.clearTimeout(undoTimerRef.current);
      undoTimerRef.current = null;
    }
    const restore = pendingSend.restoreSeed;
    setPendingSend(null);
    setComposeSeed({ ...restore, nonce: Date.now() });
    setActiveTab("compose");
    hapticSelection();
  };

  useEffect(() => {
    return () => {
      if (undoTimerRef.current !== null) {
        window.clearTimeout(undoTimerRef.current);
      }
    };
  }, []);

  // Loading state
  if (bootState === "loading") {
    return (
      <div
        className="flex min-h-screen items-center justify-center bg-[var(--tg-theme-bg-color,hsl(var(--background)))] p-6 text-sm text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]"
        style={{ paddingTop: TG_SAFE_TOP }}
      >
        <div className="flex flex-col items-center gap-3">
          <div
            className="flex h-11 w-11 items-center justify-center rounded-2xl text-white shadow-sm"
            style={{
              background: "var(--tg-theme-button-color, hsl(var(--primary)))",
            }}
          >
            <Mail className="h-5 w-5 animate-pulse" />
          </div>
          <span>
            {t("tg_app.loading", {
              defaultValue: "正在初始化 Telegram Mini App...",
            })}
          </span>
        </div>
      </div>
    );
  }

  // Opened outside Telegram
  if (bootState === "no_sdk") {
    return (
      <div
        className="mx-auto flex min-h-screen max-w-md items-center justify-center p-4"
        style={{ paddingTop: TG_SAFE_TOP }}
      >
        <Card className="w-full rounded-2xl">
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-base">
              <ShieldAlert className="h-5 w-5 text-amber-500" />
              {t("tg_app.open_in_telegram_title", {
                defaultValue: "请在 Telegram 中打开",
              })}
            </CardTitle>
            <CardDescription>
              {t("tg_app.open_in_telegram_desc", {
                defaultValue:
                  "此页面为 urMail.cn Telegram Mini App，需要从 Telegram Bot 的菜单按钮或邮件卡片内打开以完成安全签名校验。",
              })}
            </CardDescription>
          </CardHeader>
        </Card>
      </div>
    );
  }

  // Boot error
  if (bootState === "error") {
    return (
      <div
        className="mx-auto flex min-h-screen max-w-md items-center justify-center p-4"
        style={{ paddingTop: TG_SAFE_TOP }}
      >
        <Card className="w-full rounded-2xl">
          <CardHeader>
            <CardTitle className="text-base text-destructive">
              {t("tg_app.auth_failed", { defaultValue: "身份验证失败" })}
            </CardTitle>
            <CardDescription>{bootError}</CardDescription>
          </CardHeader>
          <CardContent className="text-xs text-muted-foreground">
            {t("tg_app.reopen_hint", {
              defaultValue: "请关闭后从 Telegram 聊天窗口重新打开 Mini App。",
            })}
          </CardContent>
        </Card>
      </div>
    );
  }

  // Unbound non-ops user OR explicit "Add Mailbox" flow
  const mustBind = bindings.length === 0 && !opsAuthorized;
  if (mustBind || showBindForm) {
    return (
      <div
        className="min-h-screen bg-[var(--tg-theme-bg-color,hsl(var(--background)))] text-[var(--tg-theme-text-color,hsl(var(--foreground)))]"
        style={{ paddingTop: TG_SAFE_TOP }}
      >
        <TgBindView
          tgUsername={tgUsername}
          hasExistingBindings={bindings.length > 0 || opsAuthorized}
          initialBindToken={initialBindToken}
          onCancel={
            !mustBind
              ? () => {
                  setShowBindForm(false);
                  setInitialBindToken(undefined);
                }
              : undefined
          }
          onBound={handleBound}
        />
      </div>
    );
  }

  const hasMailboxes = bindings.length > 0;
  const inDetailView =
    activeTab === "inbox" && hasMailboxes && selectedRef !== null;
  const hasNativeBackButton = Boolean(getTelegramWebApp()?.BackButton);
  const navCols =
    hasMailboxes && opsAuthorized
      ? "grid-cols-4"
      : hasMailboxes
        ? "grid-cols-3"
        : "grid-cols-1";

  return (
    <div
      className="mx-auto flex min-h-screen max-w-xl flex-col bg-[var(--tg-theme-bg-color,hsl(var(--background)))] text-[var(--tg-theme-text-color,hsl(var(--foreground)))]"
      style={{
        paddingTop: TG_SAFE_TOP,
        paddingBottom: inDetailView
          ? undefined
          : `calc(3.75rem + ${TG_SAFE_BOTTOM})`,
      }}
    >
      {/* Top safe-area backdrop in Telegram fullscreen mode */}
      <div
        aria-hidden="true"
        className="pointer-events-none fixed left-0 right-0 top-0 z-40 mx-auto max-w-xl bg-[var(--tg-theme-header-bg-color,hsl(var(--background)))]"
        style={{ height: TG_SAFE_TOP }}
      />

      {/* Undo send banner */}
      {pendingSend && (
        <div
          style={{ top: `calc(0.75rem + ${TG_SAFE_TOP})` }}
          className="fixed left-1/2 z-50 flex -translate-x-1/2 items-center gap-3 rounded-full bg-foreground/95 px-4 py-1.5 text-xs font-medium text-background shadow-md"
        >
          <span>
            {t("tg_app.undo_send_countdown", {
              defaultValue: "邮件将在 5 秒后发送",
            })}
          </span>
          <button
            type="button"
            onClick={handleUndoSend}
            className="rounded-full bg-primary px-2.5 py-0.5 text-[11px] font-semibold text-primary-foreground"
          >
            {t("tg_app.undo_send_btn", { defaultValue: "撤销" })}
          </button>
        </div>
      )}

      {/* Floating toast */}
      {toast && !pendingSend && (
        <div
          style={{ top: `calc(0.75rem + ${TG_SAFE_TOP})` }}
          className="pointer-events-none fixed left-1/2 z-50 -translate-x-1/2 rounded-full bg-foreground/90 px-4 py-1.5 text-xs font-medium text-background shadow-md"
        >
          {toast}
        </div>
      )}

      {/* Main Content */}
      {activeTab === "inbox" &&
        hasMailboxes &&
        (selectedRef !== null ? (
          !canReadBody ? (
            <div
              className="mx-auto max-w-xl p-4 space-y-4"
              data-testid="tg-policy-restricted"
            >
              <button
                type="button"
                className="text-sm text-primary underline"
                onClick={() => {
                  detailReqRef.current += 1;
                  setSelectedRef(null);
                  setDetail(null);
                  setSummaryText(null);
                }}
              >
                {t("tg_app.back", { defaultValue: "返回" })}
              </button>
              <Card>
                <CardHeader>
                  <CardTitle className="text-base">
                    {detail?.subject ||
                      t("tg_app.policy_restricted_title", {
                        defaultValue: "受策略限制的邮件视图",
                      })}
                  </CardTitle>
                  <CardDescription>
                    {t("tg_app.policy_restricted_desc", {
                      defaultValue:
                        "当前管理员内容策略不允许在 Telegram Mini App 中查看邮件全文。",
                    })}
                  </CardDescription>
                </CardHeader>
                <CardContent className="space-y-3">
                  {canSummarize && (
                    <div className="space-y-2">
                      <button
                        type="button"
                        disabled={summaryLoading}
                        onClick={() => {
                          setSummaryLoading(true);
                          void summarizeTgMessage(
                            selectedRef.mailboxId,
                            selectedRef.uid,
                            selectedRef.folder,
                          )
                            .then((res) => {
                              setSummaryText(
                                res.summary_text ||
                                  JSON.stringify(res.summary ?? ""),
                              );
                            })
                            .catch((err) => setSummaryText(errorMessage(err)))
                            .finally(() => setSummaryLoading(false));
                        }}
                        className="rounded-md bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground"
                      >
                        {summaryLoading
                          ? t("tg_app.summarizing", {
                              defaultValue: "生成摘要中...",
                            })
                          : t("tg_app.ai_summary", {
                              defaultValue: "生成 AI 摘要",
                            })}
                      </button>
                      {summaryText && (
                        <p className="rounded-md border border-border bg-muted/40 p-3 text-sm">
                          {summaryText}
                        </p>
                      )}
                    </div>
                  )}
                </CardContent>
              </Card>
            </div>
          ) : (
            <TgMessageDetailView
              detail={detail}
              loading={detailLoading}
              dark={dark}
              lightPaperInDark={appPrefs.lightEmailPaperInDark}
              imagesLoaded={imagesLoaded}
              hideBackButton={hasNativeBackButton}
              canArchive={
                !isArchiveFolder(detail?.folder ?? selectedRef.folder, folders)
              }
              canSpam={
                !isSpamFolder(detail?.folder ?? selectedRef.folder, folders)
              }
              isDraft={isDraftsFolder(
                detail?.folder ?? selectedRef.folder,
                folders,
              )}
              folders={folders}
              onLoadRemoteImages={() => {
                if (selectedRef) {
                  void openMessage(
                    selectedRef.mailboxId,
                    selectedRef.folder,
                    selectedRef.uid,
                    true,
                  );
                }
              }}
              onTrustSender={handleTrustSender}
              onMoveToFolder={handleMoveMessage}
              onContinueDraft={handleContinueDraft}
              summaryText={summaryText}
              summaryLoading={summaryLoading}
              actionBusy={actionBusy}
              onBack={() => {
                detailReqRef.current += 1;
                setSelectedRef(null);
                setDetail(null);
                setSummaryText(null);
              }}
              onSummarize={() => void handleSummarize()}
              onAction={handleDetailAction}
              onReply={handleReplyFromDetail}
              onError={(err) => setListError(errorMessage(err))}
            />
          )
        ) : (
          <TgInboxView
            bindings={bindings}
            activeMailboxId={activeMailboxId}
            onSelectMailbox={handleSelectMailbox}
            folders={folders}
            folder={folder}
            onSelectFolder={(nextFolder) => {
              setFolder(nextFolder);
              void loadInbox(
                activeMailboxId,
                nextFolder,
                unreadOnly,
                starredOnly,
                searchQuery,
              );
            }}
            unreadOnly={unreadOnly}
            onToggleUnreadOnly={() => {
              const next = !unreadOnly;
              setUnreadOnly(next);
              void loadInbox(
                activeMailboxId,
                folder,
                next,
                starredOnly,
                searchQuery,
              );
            }}
            starredOnly={starredOnly}
            onToggleStarredOnly={() => {
              const next = !starredOnly;
              setStarredOnly(next);
              void loadInbox(
                activeMailboxId,
                folder,
                unreadOnly,
                next,
                searchQuery,
              );
            }}
            leftSwipeAction={appPrefs.leftSwipeAction}
            searchQuery={searchQuery}
            onSearchQueryChange={setSearchQuery}
            onSearchSubmit={(overrideQuery) =>
              void loadInbox(
                activeMailboxId,
                folder,
                unreadOnly,
                starredOnly,
                overrideQuery ?? searchQuery,
              )
            }
            messages={messages}
            total={total}
            hasMore={hasMore}
            loading={listLoading}
            loadingMore={loadingMore}
            error={listError}
            onRefresh={() => {
              if (activeMailboxId > 0) {
                loadFoldersForMailbox(activeMailboxId);
              }
              void loadInbox(
                activeMailboxId,
                folder,
                unreadOnly,
                starredOnly,
                searchQuery,
              );
            }}
            onLoadMore={() =>
              void loadInbox(
                activeMailboxId,
                folder,
                unreadOnly,
                starredOnly,
                searchQuery,
                {
                  append: true,
                  offset: messages.length,
                },
              )
            }
            onOpenMessage={(item) => {
              const mbId = item.mailbox_id ?? activeMailboxId;
              const fld = item.folder ?? folder;
              if (mbId > 0) {
                void openMessage(mbId, fld, item.uid, false);
              }
            }}
            onQuickAction={handleQuickAction}
            onBatchAction={handleBatchAction}
          />
        ))}

      {activeTab === "compose" && hasMailboxes && canSendMail && (
        <TgComposeView
          bindings={bindings}
          defaultMailboxId={activeBinding?.mailbox_id ?? 0}
          signatureByMailbox={Object.fromEntries(
            Object.entries(mailboxPrefsById).map(([id, p]) => [
              Number(id),
              p.signature_text || "",
            ]),
          )}
          seed={composeSeed}
          onQueueSend={handleQueueSend}
          onSent={() => {
            showToast(t("tg_app.sent_success", { defaultValue: "邮件已发送" }));
            setComposeSeed(null);
            setActiveTab("inbox");
          }}
        />
      )}

      {activeTab === "ops" && opsAuthorized && (
        <TgOpsView
          hasMailboxes={hasMailboxes}
          onBindMailbox={() => setShowBindForm(true)}
        />
      )}

      {activeTab === "settings" && hasMailboxes && (
        <TgSettingsView
          bindings={bindings}
          activeBinding={activeBinding}
          mailboxPrefsById={mailboxPrefsById}
          appPrefs={appPrefs}
          onUpdateAppPrefs={updateAppPrefs}
          onUpdateMailboxPrefs={handleUpdateMailboxPrefs}
          onUpdateBinding={handleUpdateBinding}
          onUnbind={handleUnbind}
          onAddMailbox={() => setShowBindForm(true)}
        />
      )}

      {/* Bottom Tab Bar (hidden if panel-only ops admin has only 1 tab, or in detail view) */}
      {(hasMailboxes || opsAuthorized) && !inDetailView && (
        <nav
          aria-label="Mini App Navigation"
          style={{
            paddingBottom: TG_SAFE_BOTTOM,
          }}
          className={`fixed bottom-0 left-0 right-0 z-30 mx-auto grid max-w-xl border-t border-border/60 bg-[var(--tg-theme-header-bg-color,hsl(var(--background)))] ${navCols}`}
        >
          {hasMailboxes && (
            <button
              type="button"
              onClick={() => {
                hapticSelection();
                setActiveTab("inbox");
                setSelectedRef(null);
                setDetail(null);
              }}
              className={`flex h-14 flex-col items-center justify-center gap-0.5 text-[11px] font-medium transition-colors ${
                activeTab === "inbox"
                  ? "text-[var(--tg-theme-link-color,hsl(var(--primary)))]"
                  : "text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]"
              }`}
            >
              <Inbox className="h-4.5 w-4.5" />
              <span>{t("tg_app.tab_inbox", { defaultValue: "收件箱" })}</span>
            </button>
          )}
          {hasMailboxes && canSendMail && (
            <button
              type="button"
              onClick={() => {
                hapticSelection();
                setActiveTab("compose");
              }}
              className={`flex h-14 flex-col items-center justify-center gap-0.5 text-[11px] font-medium transition-colors ${
                activeTab === "compose"
                  ? "text-[var(--tg-theme-link-color,hsl(var(--primary)))]"
                  : "text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]"
              }`}
            >
              <PenSquare className="h-4.5 w-4.5" />
              <span>{t("tg_app.tab_compose", { defaultValue: "写邮件" })}</span>
            </button>
          )}
          {opsAuthorized && (
            <button
              type="button"
              onClick={() => {
                hapticSelection();
                setActiveTab("ops");
              }}
              className={`flex h-14 flex-col items-center justify-center gap-0.5 text-[11px] font-medium transition-colors ${
                activeTab === "ops"
                  ? "text-[var(--tg-theme-link-color,hsl(var(--primary)))]"
                  : "text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]"
              }`}
            >
              <Activity className="h-4.5 w-4.5" />
              <span>{t("tg_app.tab_ops", { defaultValue: "运维" })}</span>
            </button>
          )}
          {hasMailboxes && (
            <button
              type="button"
              onClick={() => {
                hapticSelection();
                setActiveTab("settings");
              }}
              className={`flex h-14 flex-col items-center justify-center gap-0.5 text-[11px] font-medium transition-colors ${
                activeTab === "settings"
                  ? "text-[var(--tg-theme-link-color,hsl(var(--primary)))]"
                  : "text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]"
              }`}
            >
              <Settings className="h-4.5 w-4.5" />
              <span>{t("tg_app.tab_settings", { defaultValue: "设置" })}</span>
            </button>
          )}
        </nav>
      )}
    </div>
  );
}
