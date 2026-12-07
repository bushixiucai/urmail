import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { ChevronDown, ChevronUp, Plus, Unlink, X } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { confirmTelegramAction, hapticSelection } from "./telegram-sdk";
import type { TgMailboxBinding, TgMailboxPreferences } from "./tg-app-api";
import type { TgAppPrefs } from "./tg-app-prefs";
import { formatFileSize } from "./tg-app-utils";

export interface TgSettingsViewProps {
  bindings: TgMailboxBinding[];
  activeBinding: TgMailboxBinding | null;
  mailboxPrefsById: Record<number, TgMailboxPreferences>;
  appPrefs: TgAppPrefs;
  onUpdateAppPrefs: (patch: Partial<TgAppPrefs>) => void;
  onUpdateMailboxPrefs: (
    mailboxId: number,
    patch: {
      allow_all_remote_images?: boolean;
      add_trusted_sender?: string;
      remove_trusted_sender?: string;
    },
  ) => Promise<void>;
  onUpdateBinding: (
    mailboxId: number,
    patch: {
      notify_enabled?: boolean;
      is_default?: boolean;
      auto_summary_on_match?: boolean;
      filters?: { senders: string[]; folders: string[] };
    },
  ) => Promise<void>;
  onUnbind: (mailboxId: number) => Promise<void>;
  onAddMailbox: () => void;
}

export function TgSettingsView({
  bindings,
  activeBinding,
  mailboxPrefsById,
  appPrefs,
  onUpdateAppPrefs,
  onUpdateMailboxPrefs,
  onUpdateBinding,
  onUnbind,
  onAddMailbox,
}: TgSettingsViewProps) {
  const { t } = useTranslation();
  const [expandedId, setExpandedId] = useState<number>(
    () => activeBinding?.mailbox_id ?? bindings[0]?.mailbox_id ?? 0,
  );
  const [sendersDraftById, setSendersDraftById] = useState<
    Record<number, string>
  >({});
  const [foldersDraftById, setFoldersDraftById] = useState<
    Record<number, string>
  >({});
  const [savingFiltersId, setSavingFiltersId] = useState<number | null>(null);

  useEffect(() => {
    const nextSenders: Record<number, string> = {};
    const nextFolders: Record<number, string> = {};
    for (const b of bindings) {
      nextSenders[b.mailbox_id] = (b.filters?.senders ?? []).join(", ");
      nextFolders[b.mailbox_id] = (b.filters?.folders ?? []).join(", ");
    }
    setSendersDraftById(nextSenders);
    setFoldersDraftById(nextFolders);
  }, [bindings]);

  useEffect(() => {
    if (expandedId && bindings.some((b) => b.mailbox_id === expandedId)) return;
    const fallback = activeBinding?.mailbox_id ?? bindings[0]?.mailbox_id ?? 0;
    if (fallback) setExpandedId(fallback);
  }, [activeBinding, bindings, expandedId]);

  const handleSaveFilters = async (mailboxId: number) => {
    setSavingFiltersId(mailboxId);
    try {
      const senders = (sendersDraftById[mailboxId] ?? "")
        .split(/[,\n]/)
        .map((s) => s.trim())
        .filter(Boolean);
      const foldersList = (foldersDraftById[mailboxId] ?? "")
        .split(/[,\n]/)
        .map((s) => s.trim())
        .filter(Boolean);
      await onUpdateBinding(mailboxId, {
        filters: { senders, folders: foldersList },
      });
    } finally {
      setSavingFiltersId(null);
    }
  };

  const handleUnbindClick = async (b: TgMailboxBinding) => {
    const ok = await confirmTelegramAction(
      t("tg_app.confirm_unbind_msg", {
        address: b.mailbox_address,
        defaultValue: `确定解除绑定 ${b.mailbox_address} 吗？解除后将停止该邮箱的新邮件推送并吊销专用凭据。`,
      }),
    );
    if (!ok) return;
    await onUnbind(b.mailbox_id);
  };

  return (
    <div className="space-y-4 p-3 pb-6">
      <div className="flex items-center justify-between">
        <h2 className="text-sm font-semibold">
          {t("tg_app.bound_mailboxes", { defaultValue: "已绑定邮箱" })}
        </h2>
        <Button
          type="button"
          size="sm"
          variant="outline"
          className="h-8 rounded-lg text-xs"
          onClick={onAddMailbox}
        >
          <Plus className="mr-1 h-3.5 w-3.5" />
          {t("tg_app.add_mailbox", { defaultValue: "绑定新邮箱" })}
        </Button>
      </div>

      {bindings.map((b) => {
        const expanded = expandedId === b.mailbox_id;
        const mbPrefs = mailboxPrefsById[b.mailbox_id];
        const quotaUsed = mbPrefs?.quota_used_bytes ?? 0;
        const quotaLimit = mbPrefs?.quota_limit_bytes ?? 0;
        const quotaPct =
          quotaLimit > 0
            ? Math.min(100, Math.round((quotaUsed / quotaLimit) * 100))
            : 0;
        const trustedSenders = mbPrefs?.trusted_image_senders ?? [];

        return (
          <div
            key={b.mailbox_id}
            className="space-y-3 rounded-2xl border border-border/60 bg-[var(--tg-theme-section-bg-color,hsl(var(--card)))] p-3.5 shadow-xs"
          >
            <div className="flex items-start justify-between gap-2">
              <button
                type="button"
                onClick={() => {
                  hapticSelection();
                  setExpandedId(expanded ? 0 : b.mailbox_id);
                }}
                className="min-w-0 flex-1 text-left"
              >
                <div className="flex items-center gap-1.5">
                  <span className="truncate text-sm font-semibold">
                    {b.mailbox_address}
                  </span>
                  {expanded ? (
                    <ChevronUp className="h-4 w-4 shrink-0 text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]" />
                  ) : (
                    <ChevronDown className="h-4 w-4 shrink-0 text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]" />
                  )}
                </div>
                <div className="mt-1 flex flex-wrap items-center gap-1.5">
                  {b.is_default && (
                    <Badge
                      variant="secondary"
                      className="rounded-full text-[10px]"
                    >
                      {t("tg_app.default_badge", { defaultValue: "默认邮箱" })}
                    </Badge>
                  )}
                  {(quotaLimit > 0 || quotaUsed > 0) && (
                    <span className="text-[11px] text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
                      {quotaLimit > 0
                        ? `${formatFileSize(quotaUsed)} / ${formatFileSize(quotaLimit)} (${quotaPct}%)`
                        : formatFileSize(quotaUsed)}
                    </span>
                  )}
                </div>
              </button>

              <div className="flex shrink-0 items-center gap-1.5">
                {!b.is_default && (
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    className="h-7 rounded-lg px-2 text-xs"
                    onClick={() => {
                      hapticSelection();
                      void onUpdateBinding(b.mailbox_id, { is_default: true });
                    }}
                  >
                    {t("tg_app.set_default", { defaultValue: "设为默认" })}
                  </Button>
                )}
                <Button
                  type="button"
                  size="sm"
                  variant="ghost"
                  className="h-7 w-7 rounded-lg p-0 text-[var(--tg-theme-destructive-text-color,hsl(var(--destructive)))]"
                  aria-label={t("tg_app.unbind", { defaultValue: "解除绑定" })}
                  onClick={() => void handleUnbindClick(b)}
                >
                  <Unlink className="h-3.5 w-3.5" />
                </Button>
              </div>
            </div>

            {quotaLimit > 0 && (
              <div className="h-1.5 w-full overflow-hidden rounded-full bg-muted">
                <div
                  className={`h-full rounded-full transition-all ${
                    quotaPct >= 90 ? "bg-destructive" : "bg-primary"
                  }`}
                  style={{ width: `${quotaPct}%` }}
                />
              </div>
            )}

            {expanded && (
              <div className="space-y-3 border-t border-border/50 pt-3">
                <div className="flex items-center justify-between gap-3 text-xs">
                  <div>
                    <div className="font-medium">
                      {t("tg_app.notify_toggle", {
                        defaultValue: "接收新邮件推送",
                      })}
                    </div>
                    <div className="text-[11px] text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
                      {t("tg_app.notify_toggle_hint", {
                        defaultValue: "新邮件到达时通过 Bot 推送交互卡片",
                      })}
                    </div>
                  </div>
                  <Switch
                    checked={b.notify_enabled}
                    onCheckedChange={(checked) => {
                      hapticSelection();
                      void onUpdateBinding(b.mailbox_id, {
                        notify_enabled: checked,
                      });
                    }}
                  />
                </div>

                <div className="flex items-center justify-between gap-3 text-xs">
                  <div>
                    <div className="font-medium">
                      {t("tg_app.auto_summary_toggle", {
                        defaultValue: "推送附带 AI 摘要",
                      })}
                    </div>
                    <div className="text-[11px] text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
                      {t("tg_app.auto_summary_hint", {
                        defaultValue: "需平台策略允许 AI 摘要时生效",
                      })}
                    </div>
                  </div>
                  <Switch
                    checked={b.auto_summary_on_match}
                    onCheckedChange={(checked) => {
                      hapticSelection();
                      void onUpdateBinding(b.mailbox_id, {
                        auto_summary_on_match: checked,
                      });
                    }}
                  />
                </div>

                <div className="flex items-center justify-between gap-3 text-xs">
                  <div>
                    <div className="font-medium">
                      {t("tg_app.remote_images_auto_toggle", {
                        defaultValue: "默认自动加载远程图片",
                      })}
                    </div>
                    <div className="text-[11px] text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
                      {t("tg_app.remote_images_auto_hint", {
                        defaultValue:
                          "与 Webmail 双向同步，经服务端代理加载以隐藏 IP",
                      })}
                    </div>
                  </div>
                  <Switch
                    aria-label={t("tg_app.remote_images_auto_toggle", {
                      defaultValue: "默认自动加载远程图片",
                    })}
                    checked={Boolean(mbPrefs?.allow_all_remote_images)}
                    onCheckedChange={(checked) => {
                      hapticSelection();
                      void onUpdateMailboxPrefs(b.mailbox_id, {
                        allow_all_remote_images: checked,
                      });
                    }}
                  />
                </div>

                {trustedSenders.length > 0 && (
                  <div className="space-y-1.5 border-t border-border/40 pt-2.5">
                    <div className="text-[11px] font-medium text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
                      {t("tg_app.trusted_senders", {
                        defaultValue: "已信任自动加载图片的发件人",
                      })}
                    </div>
                    <div className="flex flex-wrap gap-1.5">
                      {trustedSenders.map((addr) => (
                        <span
                          key={addr}
                          className="inline-flex items-center gap-1 rounded-full bg-muted px-2.5 py-0.5 text-[11px]"
                        >
                          <span className="max-w-[200px] truncate">{addr}</span>
                          <button
                            type="button"
                            aria-label={t("tg_app.remove_trusted_sender", {
                              defaultValue: "移除信任发件人",
                            })}
                            onClick={() => {
                              hapticSelection();
                              void onUpdateMailboxPrefs(b.mailbox_id, {
                                remove_trusted_sender: addr,
                              });
                            }}
                            className="text-muted-foreground hover:text-destructive"
                          >
                            <X className="h-3 w-3" />
                          </button>
                        </span>
                      ))}
                    </div>
                  </div>
                )}

                <div className="space-y-2 border-t border-border/40 pt-2.5">
                  <div className="text-xs font-medium">
                    {t("tg_app.filter_rules", { defaultValue: "推送过滤规则" })}
                  </div>
                  <div className="space-y-1">
                    <label className="text-[11px] text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
                      {t("tg_app.filter_senders", {
                        defaultValue: "仅通知指定发件人（逗号分隔）",
                      })}
                    </label>
                    <Input
                      value={sendersDraftById[b.mailbox_id] ?? ""}
                      onChange={(e) =>
                        setSendersDraftById((prev) => ({
                          ...prev,
                          [b.mailbox_id]: e.target.value,
                        }))
                      }
                      placeholder="@github.com, billing@example.com"
                      className="h-9 rounded-xl text-xs"
                    />
                  </div>
                  <div className="space-y-1">
                    <label className="text-[11px] text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
                      {t("tg_app.filter_folders", {
                        defaultValue: "仅通知指定文件夹（逗号分隔）",
                      })}
                    </label>
                    <Input
                      value={foldersDraftById[b.mailbox_id] ?? ""}
                      onChange={(e) =>
                        setFoldersDraftById((prev) => ({
                          ...prev,
                          [b.mailbox_id]: e.target.value,
                        }))
                      }
                      placeholder="INBOX"
                      className="h-9 rounded-xl text-xs"
                    />
                  </div>
                  <Button
                    type="button"
                    size="sm"
                    disabled={savingFiltersId === b.mailbox_id}
                    className="h-8.5 w-full rounded-xl text-xs"
                    onClick={() => void handleSaveFilters(b.mailbox_id)}
                  >
                    {savingFiltersId === b.mailbox_id
                      ? t("tg_app.saving", { defaultValue: "保存中..." })
                      : t("tg_app.save_filters", {
                          defaultValue: "保存过滤规则",
                        })}
                  </Button>
                </div>
              </div>
            )}
          </div>
        );
      })}

      {/* General Mini App Reading & Interaction Preferences */}
      <div className="space-y-3 rounded-2xl border border-border/60 bg-[var(--tg-theme-section-bg-color,hsl(var(--card)))] p-3.5 shadow-xs">
        <h3 className="text-sm font-semibold">
          {t("tg_app.general_prefs", { defaultValue: "阅读与交互偏好" })}
        </h3>

        <div className="flex items-center justify-between gap-3 text-xs">
          <div>
            <div className="font-medium">
              {t("tg_app.pref_auto_mark_read", {
                defaultValue: "打开邮件自动标为已读",
              })}
            </div>
            <div className="text-[11px] text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
              {t("tg_app.pref_auto_mark_read_hint", {
                defaultValue: "关闭后需手动点击“标为已读”或左/右滑标记",
              })}
            </div>
          </div>
          <Switch
            aria-label={t("tg_app.pref_auto_mark_read", {
              defaultValue: "打开邮件自动标为已读",
            })}
            checked={appPrefs.autoMarkRead}
            onCheckedChange={(checked) => {
              hapticSelection();
              onUpdateAppPrefs({ autoMarkRead: checked });
            }}
          />
        </div>

        <div className="flex items-center justify-between gap-3 text-xs">
          <div>
            <div className="font-medium">
              {t("tg_app.pref_light_paper", {
                defaultValue: "暗黑模式邮件使用浅色纸面",
              })}
            </div>
            <div className="text-[11px] text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
              {t("tg_app.pref_light_paper_hint", {
                defaultValue: "避免深色主题下固定黑字 HTML 邮件看不清",
              })}
            </div>
          </div>
          <Switch
            aria-label={t("tg_app.pref_light_paper", {
              defaultValue: "暗黑模式邮件使用浅色纸面",
            })}
            checked={appPrefs.lightEmailPaperInDark}
            onCheckedChange={(checked) => {
              hapticSelection();
              onUpdateAppPrefs({ lightEmailPaperInDark: checked });
            }}
          />
        </div>

        <div className="flex items-center justify-between gap-3 text-xs">
          <div className="font-medium">
            {t("tg_app.pref_left_swipe", { defaultValue: "列表左滑手势" })}
          </div>
          <div className="inline-flex rounded-xl border border-border/60 p-0.5">
            {(["archive", "delete"] as const).map((act) => (
              <button
                key={act}
                type="button"
                onClick={() => {
                  hapticSelection();
                  onUpdateAppPrefs({ leftSwipeAction: act });
                }}
                className={`rounded-lg px-2.5 py-1 text-xs font-medium transition-colors ${
                  appPrefs.leftSwipeAction === act
                    ? "bg-primary text-primary-foreground"
                    : "text-muted-foreground"
                }`}
              >
                {act === "archive"
                  ? t("tg_app.archive", { defaultValue: "归档" })
                  : t("tg_app.delete", { defaultValue: "删除" })}
              </button>
            ))}
          </div>
        </div>

        {bindings.length > 1 && (
          <div className="flex items-center justify-between gap-3 text-xs">
            <div className="font-medium">
              {t("tg_app.pref_startup_view", { defaultValue: "默认启动视图" })}
            </div>
            <div className="inline-flex rounded-xl border border-border/60 p-0.5">
              {(["default_mailbox", "unified"] as const).map((view) => (
                <button
                  key={view}
                  type="button"
                  onClick={() => {
                    hapticSelection();
                    onUpdateAppPrefs({ defaultStartupView: view });
                  }}
                  className={`rounded-lg px-2.5 py-1 text-xs font-medium transition-colors ${
                    appPrefs.defaultStartupView === view
                      ? "bg-primary text-primary-foreground"
                      : "text-muted-foreground"
                  }`}
                >
                  {view === "default_mailbox"
                    ? t("tg_app.pref_startup_default", {
                        defaultValue: "默认邮箱",
                      })
                    : t("tg_app.pref_startup_unified", {
                        defaultValue: "全部邮箱",
                      })}
                </button>
              ))}
            </div>
          </div>
        )}
      </div>
    </div>
  );
}
