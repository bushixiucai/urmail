import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { Plus, Unlink } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { confirmTelegramAction, hapticSelection } from "./telegram-sdk";
import type { TgMailboxBinding } from "./tg-app-api";

export interface TgSettingsViewProps {
  bindings: TgMailboxBinding[];
  activeBinding: TgMailboxBinding | null;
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
  onUpdateBinding,
  onUnbind,
  onAddMailbox,
}: TgSettingsViewProps) {
  const { t } = useTranslation();
  const [sendersDraft, setSendersDraft] = useState("");
  const [foldersDraft, setFoldersDraft] = useState("");
  const [savingFilters, setSavingFilters] = useState(false);

  useEffect(() => {
    if (activeBinding) {
      setSendersDraft((activeBinding.filters?.senders ?? []).join(", "));
      setFoldersDraft((activeBinding.filters?.folders ?? []).join(", "));
    }
  }, [activeBinding]);

  const handleSaveFilters = async () => {
    if (!activeBinding) return;
    setSavingFilters(true);
    try {
      const senders = sendersDraft
        .split(/[,\n]/)
        .map((s) => s.trim())
        .filter(Boolean);
      const foldersList = foldersDraft
        .split(/[,\n]/)
        .map((s) => s.trim())
        .filter(Boolean);
      await onUpdateBinding(activeBinding.mailbox_id, {
        filters: { senders, folders: foldersList },
      });
    } finally {
      setSavingFilters(false);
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
    <div className="space-y-3 p-3 pb-6">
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

      {bindings.map((b) => (
        <div
          key={b.mailbox_id}
          className="space-y-3 rounded-2xl border border-border/60 bg-[var(--tg-theme-section-bg-color,hsl(var(--card)))] p-3.5 shadow-xs"
        >
          <div className="flex items-start justify-between gap-2">
            <div className="min-w-0">
              <div className="truncate text-sm font-semibold">{b.mailbox_address}</div>
              {b.is_default && (
                <Badge variant="secondary" className="mt-1 rounded-full text-[10px]">
                  {t("tg_app.default_badge", { defaultValue: "默认邮箱" })}
                </Badge>
              )}
            </div>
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

          <div className="space-y-2.5 border-t border-border/50 pt-2.5">
            <div className="flex items-center justify-between text-xs">
              <div>
                <div className="font-medium">
                  {t("tg_app.notify_toggle", { defaultValue: "接收新邮件推送" })}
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
                  void onUpdateBinding(b.mailbox_id, { notify_enabled: checked });
                }}
              />
            </div>

            <div className="flex items-center justify-between text-xs">
              <div>
                <div className="font-medium">
                  {t("tg_app.auto_summary_toggle", { defaultValue: "推送附带 AI 摘要" })}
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
                  void onUpdateBinding(b.mailbox_id, { auto_summary_on_match: checked });
                }}
              />
            </div>
          </div>
        </div>
      ))}

      {activeBinding && (
        <div className="space-y-3 rounded-2xl border border-border/60 bg-[var(--tg-theme-section-bg-color,hsl(var(--card)))] p-3.5 shadow-xs">
          <div>
            <h3 className="text-sm font-semibold">
              {t("tg_app.filter_rules", { defaultValue: "推送过滤规则" })}
            </h3>
            <p className="mt-0.5 text-[11px] text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
              {t("tg_app.filter_rules_desc", {
                address: activeBinding.mailbox_address,
                defaultValue: `作用于 ${activeBinding.mailbox_address}；留空表示接收所有收件箱邮件。`,
              })}
            </p>
          </div>
          <div className="space-y-1.5">
            <label className="text-xs text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
              {t("tg_app.filter_senders", { defaultValue: "仅通知指定发件人（逗号分隔）" })}
            </label>
            <Input
              value={sendersDraft}
              onChange={(e) => setSendersDraft(e.target.value)}
              placeholder="@github.com, billing@example.com"
              className="h-9 rounded-xl text-xs"
            />
          </div>
          <div className="space-y-1.5">
            <label className="text-xs text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
              {t("tg_app.filter_folders", { defaultValue: "仅通知指定文件夹（逗号分隔）" })}
            </label>
            <Input
              value={foldersDraft}
              onChange={(e) => setFoldersDraft(e.target.value)}
              placeholder="INBOX"
              className="h-9 rounded-xl text-xs"
            />
          </div>
          <Button
            type="button"
            size="sm"
            disabled={savingFilters}
            className="h-9 w-full rounded-xl text-xs"
            onClick={() => void handleSaveFilters()}
          >
            {savingFilters
              ? t("tg_app.saving", { defaultValue: "保存中..." })
              : t("tg_app.save_filters", { defaultValue: "保存过滤规则" })}
          </Button>
        </div>
      )}
    </div>
  );
}
