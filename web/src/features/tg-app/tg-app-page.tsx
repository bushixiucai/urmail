import { FormEvent, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  Archive,
  ArrowLeft,
  CheckCircle2,
  Inbox,
  Mail,
  Paperclip,
  PenSquare,
  Plus,
  RefreshCw,
  Search,
  Send,
  Settings,
  ShieldAlert,
  Sparkles,
  Star,
  Trash2,
  Unlink,
} from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { getTelegramWebApp, hapticSuccess, loadTelegramSDK } from "./telegram-sdk";
import {
  authenticateMiniApp,
  confirmMailboxBind,
  deleteTgBinding,
  downloadTgAttachment,
  listTgFolders,
  listTgMessages,
  performTgMailAction,
  previewMailboxBind,
  readTgMessage,
  sendTgMail,
  setTgToken,
  summarizeTgMessage,
  TgBindPreviewResponse,
  TgFolder,
  TgMailboxBinding,
  TgMessageDetail,
  TgMessageItem,
  updateTgBinding,
} from "./tg-app-api";

type ActiveTab = "inbox" | "compose" | "settings";

export function TgAppPage() {
  const { t } = useTranslation();
  const errorMessage = useApiErrorMessage();
  const errorMessageRef = useRef(errorMessage);
  errorMessageRef.current = errorMessage;

  const [bootState, setBootState] = useState<"loading" | "ready" | "no_sdk" | "error">("loading");
  const [bootError, setBootError] = useState<string | null>(null);
  const [tgUsername, setTgUsername] = useState<string>("");
  const [bindings, setBindings] = useState<TgMailboxBinding[]>([]);
  const [activeMailboxId, setActiveMailboxId] = useState<number>(0);

  const [activeTab, setActiveTab] = useState<ActiveTab>("inbox");
  const [showBindForm, setShowBindForm] = useState(false);

  // Bind + confirm state
  const [bindEmail, setBindEmail] = useState("");
  const [bindPassword, setBindPassword] = useState("");
  const [bindTotp, setBindTotp] = useState("");
  const [needsTotp, setNeedsTotp] = useState(false);
  const [bindBusy, setBindBusy] = useState(false);
  const [bindError, setBindError] = useState<string | null>(null);
  const [bindPreview, setBindPreview] = useState<TgBindPreviewResponse | null>(null);

  // Inbox state
  const [folders, setFolders] = useState<TgFolder[]>([]);
  const [folder, setFolder] = useState("INBOX");
  const [unreadOnly, setUnreadOnly] = useState(false);
  const unreadOnlyRef = useRef(unreadOnly);
  unreadOnlyRef.current = unreadOnly;
  const [searchQuery, setSearchQuery] = useState("");
  const [messages, setMessages] = useState<TgMessageItem[]>([]);
  const [listLoading, setListLoading] = useState(false);
  const [listError, setListError] = useState<string | null>(null);

  // Detail state
  const [selectedUID, setSelectedUID] = useState<number | null>(null);
  const [detail, setDetail] = useState<TgMessageDetail | null>(null);
  const [detailLoading, setDetailLoading] = useState(false);
  const [summaryText, setSummaryText] = useState<string | null>(null);
  const [summaryLoading, setSummaryLoading] = useState(false);
  const [actionBusy, setActionBusy] = useState(false);

  // Compose state
  const [composeTo, setComposeTo] = useState("");
  const [composeCc, setComposeCc] = useState("");
  const [composeSubject, setComposeSubject] = useState("");
  const [composeBody, setComposeBody] = useState("");
  const [composeInReplyTo, setComposeInReplyTo] = useState("");
  const [sending, setSending] = useState(false);
  const [sendStatus, setSendStatus] = useState<string | null>(null);

  // Settings filters draft
  const [sendersDraft, setSendersDraft] = useState("");
  const [foldersDraft, setFoldersDraft] = useState("");

  const activeBinding = useMemo(
    () => bindings.find((b) => b.mailbox_id === activeMailboxId) ?? bindings[0] ?? null,
    [bindings, activeMailboxId],
  );

  useEffect(() => {
    if (activeBinding) {
      setSendersDraft((activeBinding.filters?.senders ?? []).join(", "));
      setFoldersDraft((activeBinding.filters?.folders ?? []).join(", "));
    }
  }, [activeBinding]);

  const loadInbox = useCallback(
    async (mbId: number, targetFolder: string, unread: boolean, q: string) => {
      if (!mbId) return;
      setListLoading(true);
      setListError(null);
      try {
        const res = await listTgMessages(mbId, {
          folder: targetFolder,
          unread_only: unread,
          q,
          limit: 30,
        });
        setMessages(res.messages ?? []);
      } catch (err: unknown) {
        setListError(errorMessageRef.current(err));
      } finally {
        setListLoading(false);
      }
    },
    [],
  );

  const openMessage = useCallback(
    async (mbId: number, targetFolder: string, uid: number) => {
      setSelectedUID(uid);
      setDetail(null);
      setSummaryText(null);
      setDetailLoading(true);
      try {
        const res = await readTgMessage(mbId, uid, targetFolder);
        setDetail(res);
        if (res.unread !== true) {
          let wasUnread = false;
          setMessages((prev) => {
            const target = prev.find((m) => m.uid === uid);
            if (target?.unread) {
              wasUnread = true;
            }
            if (unreadOnlyRef.current) {
              return prev.filter((m) => m.uid !== uid);
            }
            return prev.map((m) => (m.uid === uid ? { ...m, unread: false } : m));
          });
          if (wasUnread) {
            setFolders((prev) =>
              prev.map((f) =>
                f.name === targetFolder && typeof f.unread === "number" && f.unread > 0
                  ? { ...f, unread: f.unread - 1 }
                  : f,
              ),
            );
          }
        }
      } catch (err: unknown) {
        setListError(errorMessageRef.current(err));
      } finally {
        setDetailLoading(false);
      }
    },
    [],
  );

  useEffect(() => {
    let cancelled = false;
    async function boot() {
      const wa = await loadTelegramSDK();
      if (cancelled) return;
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
        const list = auth.bindings ?? [];
        setBindings(list);
        const def = list.find((b) => b.is_default) ?? list[0];
        if (def) {
          setActiveMailboxId(def.mailbox_id);
        }

        const sp = new URLSearchParams(window.location.search);
        const tabParam = sp.get("tab");
        if (tabParam === "compose") {
          setActiveTab("compose");
        }
        const mbParam = Number(sp.get("mb") ?? "0");
        const folderParam = sp.get("folder") ?? "INBOX";
        const uidParam = Number(sp.get("uid") ?? "0");
        const targetMb = mbParam > 0 ? mbParam : def?.mailbox_id ?? 0;
        if (mbParam > 0) {
          setActiveMailboxId(mbParam);
        }
        if (folderParam) {
          setFolder(folderParam);
        }
        setBootState("ready");

        if (targetMb > 0) {
          void listTgFolders(targetMb)
            .then((r) => setFolders(r.folders ?? []))
            .catch(() => {});
          void loadInbox(targetMb, folderParam, false, "");
          if (uidParam > 0) {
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
    };
  }, [loadInbox, openMessage]);

  // Sync Telegram native BackButton when viewing a message detail.
  useEffect(() => {
    const wa = getTelegramWebApp();
    if (!wa?.BackButton) return;
    if (selectedUID === null) {
      wa.BackButton.hide();
      return;
    }
    const onBack = () => {
      setSelectedUID(null);
      setDetail(null);
      setSummaryText(null);
    };
    wa.BackButton.show();
    wa.BackButton.onClick(onBack);
    return () => {
      wa.BackButton?.offClick(onBack);
      wa.BackButton?.hide();
    };
  }, [selectedUID]);

  const handleBindPreview = async (e: FormEvent) => {
    e.preventDefault();
    setBindBusy(true);
    setBindError(null);
    try {
      const prev = await previewMailboxBind({
        email: bindEmail.trim(),
        password: bindPassword,
        totp_code: needsTotp ? bindTotp.trim() : undefined,
      });
      setBindPreview(prev);
    } catch (err: unknown) {
      const msg = errorMessage(err);
      if (msg.includes("MFA") || (err as { code?: string })?.code === "MAILBOX_MFA_REQUIRED") {
        setNeedsTotp(true);
      }
      setBindError(msg);
    } finally {
      setBindBusy(false);
    }
  };

  const handleBindConfirm = async () => {
    if (!bindPreview?.confirm_token) return;
    setBindBusy(true);
    setBindError(null);
    try {
      const res = await confirmMailboxBind({ confirm_token: bindPreview.confirm_token });
      hapticSuccess();
      if (res.binding) {
        const nextList = [
          ...bindings.filter((b) => b.mailbox_id !== res.binding!.mailbox_id),
          res.binding,
        ];
        setBindings(nextList);
        setActiveMailboxId(res.binding.mailbox_id);
        void loadInbox(res.binding.mailbox_id, "INBOX", false, "");
      }
      setBindPreview(null);
      setBindEmail("");
      setBindPassword("");
      setBindTotp("");
      setNeedsTotp(false);
      setShowBindForm(false);
      setActiveTab("inbox");
    } catch (err: unknown) {
      setBindError(errorMessage(err));
    } finally {
      setBindBusy(false);
    }
  };

  const handleMailAction = async (
    action: "read" | "unread" | "star" | "unstar" | "archive" | "spam" | "delete",
  ) => {
    if (!activeBinding || !detail) return;
    setActionBusy(true);
    try {
      await performTgMailAction(activeBinding.mailbox_id, detail.uid, detail.folder, action);
      hapticSuccess();
      if (action === "archive" || action === "spam" || action === "delete") {
        setSelectedUID(null);
        setDetail(null);
      } else if (action === "unread" || action === "read") {
        const nextUnread = action === "unread";
        setDetail((prev) => (prev ? { ...prev, unread: nextUnread } : prev));
        setMessages((prev) =>
          prev.map((m) => (m.uid === detail.uid ? { ...m, unread: nextUnread } : m)),
        );
      } else if (action === "star" || action === "unstar") {
        const nextFlagged = action === "star";
        setDetail((prev) => (prev ? { ...prev, flagged: nextFlagged } : prev));
        setMessages((prev) =>
          prev.map((m) => (m.uid === detail.uid ? { ...m, flagged: nextFlagged } : m)),
        );
      }
      void loadInbox(activeBinding.mailbox_id, folder, unreadOnly, searchQuery);
    } catch (err: unknown) {
      setListError(errorMessage(err));
    } finally {
      setActionBusy(false);
    }
  };

  const handleSummarize = async () => {
    if (!activeBinding || !detail) return;
    setSummaryLoading(true);
    try {
      const res = await summarizeTgMessage(activeBinding.mailbox_id, detail.uid, detail.folder);
      setSummaryText(res.summary_text || JSON.stringify(res.summary));
    } catch (err: unknown) {
      setSummaryText(errorMessage(err));
    } finally {
      setSummaryLoading(false);
    }
  };

  const handleReplyFromDetail = () => {
    if (!detail) return;
    const replyTo = detail.from?.[0]?.email ?? "";
    const subj = detail.subject?.toLowerCase().startsWith("re:")
      ? detail.subject
      : `Re: ${detail.subject ?? ""}`;
    setComposeTo(replyTo);
    setComposeCc("");
    setComposeSubject(subj);
    setComposeBody("");
    setComposeInReplyTo(detail.message_id ?? "");
    setSelectedUID(null);
    setActiveTab("compose");
  };

  const handleSend = async (e: FormEvent) => {
    e.preventDefault();
    if (!activeBinding) return;
    const toList = composeTo
      .split(",")
      .map((s) => s.trim())
      .filter(Boolean);
    const ccList = composeCc
      .split(",")
      .map((s) => s.trim())
      .filter(Boolean);
    if (toList.length === 0) return;

    setSending(true);
    setSendStatus(null);
    try {
      await sendTgMail(activeBinding.mailbox_id, {
        to: toList,
        cc: ccList.length > 0 ? ccList : undefined,
        subject: composeSubject.trim(),
        body: composeBody,
        in_reply_to: composeInReplyTo || undefined,
      });
      hapticSuccess();
      setComposeTo("");
      setComposeCc("");
      setComposeSubject("");
      setComposeBody("");
      setComposeInReplyTo("");
      setSendStatus(t("tg_app.send_success", { defaultValue: "邮件已发送" }));
      setActiveTab("inbox");
    } catch (err: unknown) {
      setSendStatus(errorMessage(err));
    } finally {
      setSending(false);
    }
  };

  if (bootState === "loading") {
    return (
      <div className="min-h-screen flex items-center justify-center p-6 text-sm text-muted-foreground">
        {t("state.loading", { defaultValue: "加载中..." })}
      </div>
    );
  }

  if (bootState === "no_sdk") {
    return (
      <div className="min-h-screen flex items-center justify-center p-4 bg-background">
        <Card className="w-full max-w-md">
          <CardHeader>
            <CardTitle className="text-base">
              {t("tg_app.title", { defaultValue: "urMail Telegram 工作台" })}
            </CardTitle>
            <CardDescription>
              {t("tg_app.open_in_telegram", {
                defaultValue: "请在 Telegram 客户端内通过机器人菜单或按钮打开此 Mini App。",
              })}
            </CardDescription>
          </CardHeader>
        </Card>
      </div>
    );
  }

  if (bootState === "error") {
    return (
      <div className="min-h-screen flex items-center justify-center p-4 bg-background">
        <Card className="w-full max-w-md">
          <CardHeader>
            <CardTitle className="text-base text-destructive">
              {t("tg_app.auth_failed", { defaultValue: "Telegram 会话校验失败" })}
            </CardTitle>
            <CardDescription>{bootError}</CardDescription>
          </CardHeader>
        </Card>
      </div>
    );
  }

  // Unbound onboarding or explicit "add mailbox" flow with preview -> confirm step
  if (bindings.length === 0 || showBindForm) {
    return (
      <div className="min-h-screen bg-background p-4 max-w-lg mx-auto space-y-4">
        <div className="flex items-center justify-between">
          <h1 className="text-lg font-semibold">
            {t("tg_app.bind_title", { defaultValue: "绑定 urMail 邮箱" })}
          </h1>
          {bindings.length > 0 && (
            <Button size="sm" variant="ghost" onClick={() => setShowBindForm(false)}>
              {t("action.cancel", { defaultValue: "取消" })}
            </Button>
          )}
        </div>

        {bindError && (
          <div className="rounded-md border border-destructive/40 bg-destructive/10 p-3 text-xs text-destructive">
            {bindError}
          </div>
        )}

        {bindPreview ? (
          <Card>
            <CardHeader>
              <CardTitle className="text-base flex items-center gap-2">
                <CheckCircle2 className="h-4 w-4 text-primary" />
                {t("tg_app.confirm_bind_title", { defaultValue: "确认绑定以下账号" })}
              </CardTitle>
              <CardDescription>
                {t("tg_app.confirm_bind_desc", {
                  defaultValue: "确认后将开启实时新邮件通知，并允许在此 Mini App 中安全收发邮件。",
                })}
              </CardDescription>
            </CardHeader>
            <CardContent className="space-y-4">
              <div className="rounded-md border bg-muted/40 p-3 text-sm space-y-1">
                <div>
                  <span className="text-muted-foreground">
                    {t("tg_app.target_mailbox", { defaultValue: "目标邮箱：" })}
                  </span>
                  <span className="font-mono font-medium">{bindPreview.mailbox_address}</span>
                </div>
                {tgUsername && (
                  <div>
                    <span className="text-muted-foreground">Telegram：</span>
                    <span className="font-mono">@{tgUsername}</span>
                  </div>
                )}
              </div>
              <div className="flex gap-2">
                <Button
                  type="button"
                  variant="outline"
                  className="flex-1"
                  disabled={bindBusy}
                  onClick={() => setBindPreview(null)}
                >
                  {t("action.cancel", { defaultValue: "取消" })}
                </Button>
                <Button
                  type="button"
                  className="flex-1"
                  disabled={bindBusy}
                  onClick={() => void handleBindConfirm()}
                >
                  {t("tg_app.confirm_bind_btn", { defaultValue: "确认绑定" })}
                </Button>
              </div>
            </CardContent>
          </Card>
        ) : (
          <Card>
            <CardHeader>
              <CardTitle className="text-base">
                {t("tg_app.login_bind_title", { defaultValue: "登录您的邮箱账号" })}
              </CardTitle>
              <CardDescription>
                {t("tg_app.login_bind_desc", {
                  defaultValue: "凭据直连您的自托管 urMail 服务器验证，提交后将进入确认页面。",
                })}
              </CardDescription>
            </CardHeader>
            <CardContent>
              <form onSubmit={(e) => void handleBindPreview(e)} className="space-y-3">
                <label className="grid gap-1 text-xs">
                  <span>{t("tg_app.email_label", { defaultValue: "邮箱地址" })}</span>
                  <Input
                    type="email"
                    required
                    value={bindEmail}
                    onChange={(e) => setBindEmail(e.target.value)}
                    placeholder="you@urmail.cn"
                  />
                </label>
                <label className="grid gap-1 text-xs">
                  <span>{t("tg_app.password_label", { defaultValue: "邮箱密码" })}</span>
                  <Input
                    type="password"
                    required
                    value={bindPassword}
                    onChange={(e) => setBindPassword(e.target.value)}
                  />
                </label>
                {needsTotp && (
                  <label className="grid gap-1 text-xs">
                    <span>{t("tg_app.totp_label", { defaultValue: "两步验证码 (TOTP)" })}</span>
                    <Input
                      type="text"
                      inputMode="numeric"
                      value={bindTotp}
                      onChange={(e) => setBindTotp(e.target.value)}
                      placeholder="123456"
                    />
                  </label>
                )}
                <Button type="submit" className="w-full" disabled={bindBusy}>
                  {t("tg_app.next_confirm", { defaultValue: "下一步：预览并确认" })}
                </Button>
              </form>
            </CardContent>
          </Card>
        )}
      </div>
    );
  }

  return (
    <div className="min-h-screen bg-background pb-20 max-w-2xl mx-auto">
      {/* Top Bar */}
      <header className="sticky top-0 z-20 border-b bg-background/95 backdrop-blur px-3 py-2.5 flex items-center justify-between gap-2">
        {selectedUID !== null ? (
          <Button
            size="sm"
            variant="ghost"
            onClick={() => {
              setSelectedUID(null);
              setDetail(null);
              setSummaryText(null);
            }}
          >
            <ArrowLeft className="h-4 w-4 mr-1" />
            {t("action.back", { defaultValue: "返回" })}
          </Button>
        ) : (
          <div className="flex items-center gap-2 min-w-0">
            <Mail className="h-4 w-4 text-primary shrink-0" />
            <select
              aria-label={t("tg_app.select_mailbox", { defaultValue: "切换邮箱" })}
              className="text-sm font-medium bg-transparent truncate max-w-[200px] focus:outline-none"
              value={activeBinding?.mailbox_id ?? ""}
              onChange={(e) => {
                const nextId = Number(e.target.value);
                setActiveMailboxId(nextId);
                setSelectedUID(null);
                setFolder("INBOX");
                void listTgFolders(nextId).then((r) => setFolders(r.folders ?? [])).catch(() => {});
                void loadInbox(nextId, "INBOX", unreadOnly, searchQuery);
              }}
            >
              {bindings.map((b) => (
                <option key={b.mailbox_id} value={b.mailbox_id}>
                  {b.mailbox_address}
                </option>
              ))}
            </select>
          </div>
        )}
        <div className="flex items-center gap-1">
          {selectedUID === null && activeTab === "inbox" && activeBinding && (
            <Button
              size="icon"
              variant="ghost"
              aria-label={t("action.refresh", { defaultValue: "刷新" })}
              onClick={() => void loadInbox(activeBinding.mailbox_id, folder, unreadOnly, searchQuery)}
            >
              <RefreshCw className={`h-4 w-4 ${listLoading ? "animate-spin" : ""}`} />
            </Button>
          )}
        </div>
      </header>

      <main className="p-3 space-y-3">
        {sendStatus && (
          <div className="rounded-md border bg-muted/40 px-3 py-2 text-xs">{sendStatus}</div>
        )}

        {/* Message Detail View */}
        {selectedUID !== null ? (
          detailLoading || !detail ? (
            <div className="py-12 text-center text-sm text-muted-foreground">
              {t("state.loading", { defaultValue: "加载中..." })}
            </div>
          ) : (
            <div className="space-y-3">
              <div className="space-y-1">
                <h1 className="text-base font-semibold leading-snug">
                  {detail.subject || "(No Subject)"}
                </h1>
                <div className="text-xs text-muted-foreground">
                  {detail.from?.[0]?.name
                    ? `${detail.from[0].name} <${detail.from[0].email}>`
                    : detail.from?.[0]?.email}
                </div>
                {detail.date && (
                  <div className="text-[11px] text-muted-foreground">
                    {new Date(detail.date).toLocaleString()}
                  </div>
                )}
              </div>

              {/* Action bar */}
              <div className="flex flex-wrap gap-1.5">
                <Button size="sm" variant="outline" disabled={summaryLoading} onClick={() => void handleSummarize()}>
                  <Sparkles className="h-3.5 w-3.5 mr-1" />
                  {t("tg_app.ai_summary", { defaultValue: "AI 摘要" })}
                </Button>
                <Button
                  size="sm"
                  variant="outline"
                  disabled={actionBusy}
                  onClick={() => void handleMailAction(detail.unread ? "read" : "unread")}
                >
                  <Mail className="h-3.5 w-3.5 mr-1" />
                  {detail.unread
                    ? t("tg_app.mark_read", { defaultValue: "标为已读" })
                    : t("tg_app.mark_unread", { defaultValue: "标为未读" })}
                </Button>
                <Button
                  size="sm"
                  variant="outline"
                  disabled={actionBusy}
                  onClick={() => void handleMailAction(detail.flagged ? "unstar" : "star")}
                >
                  <Star className={`h-3.5 w-3.5 mr-1 ${detail.flagged ? "text-amber-500 fill-amber-500" : ""}`} />
                  {detail.flagged
                    ? t("tg_app.unstar", { defaultValue: "取消星标" })
                    : t("tg_app.star", { defaultValue: "星标" })}
                </Button>
                <Button size="sm" variant="outline" disabled={actionBusy} onClick={() => void handleMailAction("archive")}>
                  <Archive className="h-3.5 w-3.5 mr-1" />
                  {t("tg_app.archive", { defaultValue: "归档" })}
                </Button>
                <Button size="sm" variant="outline" disabled={actionBusy} onClick={() => void handleMailAction("spam")}>
                  <ShieldAlert className="h-3.5 w-3.5 mr-1" />
                  {t("tg_app.spam", { defaultValue: "垃圾" })}
                </Button>
                <Button size="sm" variant="outline" className="text-destructive" disabled={actionBusy} onClick={() => void handleMailAction("delete")}>
                  <Trash2 className="h-3.5 w-3.5 mr-1" />
                  {t("action.delete", { defaultValue: "删除" })}
                </Button>
              </div>

              {summaryText && (
                <Card className="border-primary/30 bg-primary/5">
                  <CardContent className="p-3 text-xs whitespace-pre-wrap">{summaryText}</CardContent>
                </Card>
              )}

              {detail.attachments && detail.attachments.length > 0 && (
                <div className="flex flex-wrap gap-2">
                  {detail.attachments.map((att, idx) => (
                    <Button
                      key={att.part_id || idx}
                      size="sm"
                      variant="secondary"
                      className="text-xs"
                      onClick={() => {
                        if (att.part_id && activeBinding) {
                          void downloadTgAttachment(
                            activeBinding.mailbox_id,
                            detail.uid,
                            detail.folder,
                            att.part_id,
                            att.filename,
                          );
                        }
                      }}
                    >
                      <Paperclip className="h-3 w-3 mr-1" />
                      {att.filename}
                    </Button>
                  ))}
                </div>
              )}

              {detail.html ? (
                <iframe
                  title="email-body"
                  sandbox="allow-popups allow-popups-to-escape-sandbox"
                  srcDoc={detail.html}
                  className="w-full min-h-[360px] rounded-md border bg-white"
                />
              ) : (
                <div className="rounded-md border p-3 text-sm whitespace-pre-wrap break-words">
                  {detail.text}
                </div>
              )}

              <Button className="w-full" onClick={handleReplyFromDetail}>
                <Send className="h-4 w-4 mr-1.5" />
                {t("tg_app.reply", { defaultValue: "回复" })}
              </Button>
            </div>
          )
        ) : activeTab === "inbox" && activeBinding ? (
          <div className="space-y-3">
            {/* Filters */}
            <div className="flex items-center gap-2">
              <select
                aria-label={t("tg_app.folder", { defaultValue: "文件夹" })}
                className="h-9 rounded-md border bg-background px-2 text-xs"
                value={folder}
                onChange={(e) => {
                  const next = e.target.value;
                  setFolder(next);
                  void loadInbox(activeBinding.mailbox_id, next, unreadOnly, searchQuery);
                }}
              >
                <option value="INBOX">INBOX</option>
                {folders
                  .filter((f) => f.name !== "INBOX")
                  .map((f) => (
                    <option key={f.name} value={f.name}>
                      {f.name}
                    </option>
                  ))}
              </select>
              <div className="relative flex-1">
                <Search className="h-3.5 w-3.5 absolute left-2.5 top-2.5 text-muted-foreground" />
                <Input
                  value={searchQuery}
                  onChange={(e) => setSearchQuery(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === "Enter") {
                      void loadInbox(activeBinding.mailbox_id, folder, unreadOnly, searchQuery);
                    }
                  }}
                  placeholder={t("tg_app.search_placeholder", { defaultValue: "搜索邮件..." })}
                  className="pl-8 h-9 text-xs"
                />
              </div>
              <Button
                size="sm"
                variant={unreadOnly ? "default" : "outline"}
                className="text-xs h-9"
                onClick={() => {
                  const next = !unreadOnly;
                  setUnreadOnly(next);
                  void loadInbox(activeBinding.mailbox_id, folder, next, searchQuery);
                }}
              >
                {t("tg_app.unread_only", { defaultValue: "未读" })}
              </Button>
            </div>

            {listError && (
              <div className="rounded-md border border-destructive/40 bg-destructive/10 p-2.5 text-xs text-destructive">
                {listError}
              </div>
            )}

            {messages.length === 0 && !listLoading ? (
              <div className="py-12 text-center text-sm text-muted-foreground">
                {t("tg_app.empty_inbox", { defaultValue: "暂无邮件" })}
              </div>
            ) : (
              <div className="divide-y rounded-lg border bg-card">
                {messages.map((m) => (
                  <button
                    key={m.uid}
                    type="button"
                    onClick={() => void openMessage(activeBinding.mailbox_id, folder, m.uid)}
                    className="w-full text-left p-3 hover:bg-muted/40 transition-colors flex flex-col gap-1"
                  >
                    <div className="flex items-center justify-between gap-2">
                      <span className={`text-xs truncate ${m.unread ? "font-semibold" : "text-muted-foreground"}`}>
                        {m.unread && <span className="inline-block w-2 h-2 rounded-full bg-primary mr-1.5" />}
                        {m.from || "-"}
                      </span>
                      <div className="flex items-center gap-1 shrink-0 text-[11px] text-muted-foreground">
                        {m.flagged && <Star className="h-3 w-3 text-amber-500 fill-amber-500" />}
                        {m.has_attachments && <Paperclip className="h-3 w-3" />}
                        {m.date && <span>{new Date(m.date).toLocaleDateString()}</span>}
                      </div>
                    </div>
                    <div className={`text-sm truncate ${m.unread ? "font-semibold" : ""}`}>
                      {m.subject || "(No Subject)"}
                    </div>
                    {m.snippet && (
                      <div className="text-xs text-muted-foreground truncate">{m.snippet}</div>
                    )}
                  </button>
                ))}
              </div>
            )}
          </div>
        ) : activeTab === "compose" && activeBinding ? (
          <Card>
            <CardHeader>
              <CardTitle className="text-base">
                {t("tg_app.compose_title", { defaultValue: "写邮件" })}
              </CardTitle>
              <CardDescription>{activeBinding.mailbox_address}</CardDescription>
            </CardHeader>
            <CardContent>
              <form onSubmit={(e) => void handleSend(e)} className="space-y-3">
                <label className="grid gap-1 text-xs">
                  <span>{t("tg_app.to", { defaultValue: "收件人（多个用逗号分隔）" })}</span>
                  <Input
                    required
                    value={composeTo}
                    onChange={(e) => setComposeTo(e.target.value)}
                    placeholder="user@example.com"
                  />
                </label>
                <label className="grid gap-1 text-xs">
                  <span>{t("tg_app.cc", { defaultValue: "抄送（可选）" })}</span>
                  <Input
                    value={composeCc}
                    onChange={(e) => setComposeCc(e.target.value)}
                    placeholder="cc@example.com"
                  />
                </label>
                <label className="grid gap-1 text-xs">
                  <span>{t("tg_app.subject", { defaultValue: "主题" })}</span>
                  <Input
                    required
                    value={composeSubject}
                    onChange={(e) => setComposeSubject(e.target.value)}
                  />
                </label>
                <label className="grid gap-1 text-xs">
                  <span>{t("tg_app.body", { defaultValue: "正文" })}</span>
                  <textarea
                    required
                    rows={8}
                    value={composeBody}
                    onChange={(e) => setComposeBody(e.target.value)}
                    className="w-full rounded-md border bg-background p-2.5 text-sm"
                  />
                </label>
                <Button type="submit" className="w-full" disabled={sending}>
                  <Send className="h-4 w-4 mr-1.5" />
                  {t("tg_app.send_btn", { defaultValue: "发送邮件" })}
                </Button>
              </form>
            </CardContent>
          </Card>
        ) : (
          <div className="space-y-3">
            <div className="flex items-center justify-between">
              <h2 className="text-sm font-semibold">
                {t("tg_app.bound_mailboxes", { defaultValue: "已绑定邮箱与通知偏好" })}
              </h2>
              <Button size="sm" variant="outline" onClick={() => setShowBindForm(true)}>
                <Plus className="h-3.5 w-3.5 mr-1" />
                {t("tg_app.add_mailbox", { defaultValue: "绑定新邮箱" })}
              </Button>
            </div>

            {bindings.map((b) => (
              <Card key={b.mailbox_id}>
                <CardContent className="p-3 space-y-3">
                  <div className="flex items-center justify-between gap-2">
                    <div className="font-mono text-sm font-medium truncate">
                      {b.mailbox_address}
                    </div>
                    <div className="flex items-center gap-1.5">
                      {b.is_default && (
                        <Badge variant="secondary">
                          {t("tg_app.default_badge", { defaultValue: "默认" })}
                        </Badge>
                      )}
                      <Button
                        size="sm"
                        variant="ghost"
                        className="text-destructive h-7 px-2"
                        onClick={() => {
                          void deleteTgBinding(b.mailbox_id).then(() => {
                            const next = bindings.filter((x) => x.mailbox_id !== b.mailbox_id);
                            setBindings(next);
                            if (activeMailboxId === b.mailbox_id) {
                              setActiveMailboxId(next[0]?.mailbox_id ?? 0);
                            }
                          });
                        }}
                      >
                        <Unlink className="h-3.5 w-3.5" />
                      </Button>
                    </div>
                  </div>

                  <div className="flex items-center justify-between text-xs">
                    <span>{t("page.webmail.telegram.notify_enabled", { defaultValue: "新邮件通知" })}</span>
                    <Switch
                      checked={b.notify_enabled}
                      onCheckedChange={(checked) => {
                        void updateTgBinding(b.mailbox_id, { notify_enabled: checked }).then((r) => {
                          setBindings((prev) =>
                            prev.map((x) => (x.mailbox_id === b.mailbox_id ? r.binding : x)),
                          );
                        });
                      }}
                    />
                  </div>
                  <div className="flex items-center justify-between text-xs">
                    <span>{t("page.webmail.telegram.auto_summary", { defaultValue: "匹配邮件自动摘要" })}</span>
                    <Switch
                      checked={b.auto_summary_on_match}
                      onCheckedChange={(checked) => {
                        void updateTgBinding(b.mailbox_id, { auto_summary_on_match: checked }).then((r) => {
                          setBindings((prev) =>
                            prev.map((x) => (x.mailbox_id === b.mailbox_id ? r.binding : x)),
                          );
                        });
                      }}
                    />
                  </div>
                  {!b.is_default && (
                    <Button
                      size="sm"
                      variant="outline"
                      className="w-full text-xs"
                      onClick={() => {
                        void updateTgBinding(b.mailbox_id, { is_default: true }).then(() => {
                          setBindings((prev) =>
                            prev.map((x) => ({
                              ...x,
                              is_default: x.mailbox_id === b.mailbox_id,
                            })),
                          );
                        });
                      }}
                    >
                      {t("tg_app.set_default", { defaultValue: "设为默认发件邮箱" })}
                    </Button>
                  )}
                </CardContent>
              </Card>
            ))}

            {activeBinding && (
              <Card>
                <CardHeader className="pb-2">
                  <CardTitle className="text-xs font-medium">
                    {t("tg_app.filters_title", { defaultValue: "当前邮箱通知过滤规则" })}
                  </CardTitle>
                </CardHeader>
                <CardContent className="space-y-2">
                  <Input
                    value={sendersDraft}
                    onChange={(e) => setSendersDraft(e.target.value)}
                    placeholder={t("page.webmail.telegram.filter_senders", { defaultValue: "发件人过滤（逗号分隔）" })}
                    className="text-xs"
                  />
                  <Input
                    value={foldersDraft}
                    onChange={(e) => setFoldersDraft(e.target.value)}
                    placeholder={t("page.webmail.telegram.filter_folders", { defaultValue: "文件夹过滤（逗号分隔）" })}
                    className="text-xs"
                  />
                  <Button
                    size="sm"
                    variant="outline"
                    className="w-full text-xs"
                    onClick={() => {
                      void updateTgBinding(activeBinding.mailbox_id, {
                        filters: {
                          senders: sendersDraft.split(",").map((s) => s.trim()).filter(Boolean),
                          folders: foldersDraft.split(",").map((s) => s.trim()).filter(Boolean),
                        },
                      }).then((r) => {
                        hapticSuccess();
                        setBindings((prev) =>
                          prev.map((x) => (x.mailbox_id === activeBinding.mailbox_id ? r.binding : x)),
                        );
                      });
                    }}
                  >
                    {t("page.webmail.telegram.save_filters", { defaultValue: "保存过滤规则" })}
                  </Button>
                </CardContent>
              </Card>
            )}
          </div>
        )}
      </main>

      {/* Bottom Tab Bar */}
      <nav className="fixed bottom-0 inset-x-0 z-20 border-t bg-background/95 backdrop-blur max-w-2xl mx-auto grid grid-cols-3 h-14">
        <button
          type="button"
          onClick={() => {
            setSelectedUID(null);
            setActiveTab("inbox");
          }}
          className={`flex flex-col items-center justify-center gap-0.5 text-[11px] ${
            activeTab === "inbox" ? "text-primary font-semibold" : "text-muted-foreground"
          }`}
        >
          <Inbox className="h-4 w-4" />
          <span>{t("tg_app.tab_inbox", { defaultValue: "收件箱" })}</span>
        </button>
        <button
          type="button"
          onClick={() => {
            setSelectedUID(null);
            setActiveTab("compose");
          }}
          className={`flex flex-col items-center justify-center gap-0.5 text-[11px] ${
            activeTab === "compose" ? "text-primary font-semibold" : "text-muted-foreground"
          }`}
        >
          <PenSquare className="h-4 w-4" />
          <span>{t("tg_app.tab_compose", { defaultValue: "写信" })}</span>
        </button>
        <button
          type="button"
          onClick={() => {
            setSelectedUID(null);
            setActiveTab("settings");
          }}
          className={`flex flex-col items-center justify-center gap-0.5 text-[11px] ${
            activeTab === "settings" ? "text-primary font-semibold" : "text-muted-foreground"
          }`}
        >
          <Settings className="h-4 w-4" />
          <span>{t("tg_app.tab_settings", { defaultValue: "设置" })}</span>
        </button>
      </nav>
    </div>
  );
}
