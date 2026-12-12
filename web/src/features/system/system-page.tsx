import { useCallback, useEffect, useState } from "react";
import { useSearchParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { KeyRound, Plus, Settings, Stethoscope, X } from "lucide-react";
import { useAuth } from "@/app/auth-context";
import { request } from "@/lib/api/client";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import {
  InlineAlert,
  PageHeader,
  SettingsShell,
  type SettingsShellItem,
} from "@/components/console";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { toast } from "@/components/ui/toast";
import { SettingsEditor } from "@/features/auth/settings-editor";
import { SupportDiagnostics } from "@/features/support/support-diagnostics";
import { PlatformDNSCredentialsDialog } from "@/features/domains/platform-dns-credentials-dialog";

interface LocalizedText {
  "zh-CN"?: string;
  en?: string;
}

interface Announcement {
  id: number;
  brand_id?: number | null;
  title: LocalizedText;
  body: LocalizedText;
  state: string;
  published_at?: string | null;
  ends_at?: string | null;
}

type SystemTab = "settings" | "diagnostics";

const CONSOLE_CARD_CLASS =
  "border-[var(--console-border,var(--border))] bg-[var(--console-surface,var(--card))] shadow-[var(--console-shadow-card,none)]";

const textAreaClass =
  "min-h-24 w-full rounded-md border border-input bg-background px-3 py-2 text-sm focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring";

export function SystemPage() {
  const { t, i18n } = useTranslation();
  const [searchParams, setSearchParams] = useSearchParams();
  const { hasPermission } = useAuth();
  const errorMessage = useApiErrorMessage();

  const canManageSystem = hasPermission("system:manage");
  const [dnsVaultOpen, setDnsVaultOpen] = useState(false);

  const availableTabs: SettingsShellItem<SystemTab>[] = [
    {
      id: "settings",
      label: t("system.tab_settings", { defaultValue: "全局配置与公告" }),
      icon: Settings,
    },
    {
      id: "diagnostics",
      label: t("system.tab_diagnostics", { defaultValue: "系统诊断" }),
      icon: Stethoscope,
    },
  ];

  const requestedTab = searchParams.get("tab") as SystemTab | null;
  const activeTab: SystemTab =
    requestedTab &&
    availableTabs.some((item) => item.id === requestedTab && !item.hidden)
      ? requestedTab
      : "settings";

  const setActiveTab = (tab: SystemTab) => {
    setSearchParams({ tab }, { replace: true });
  };

  const [announcements, setAnnouncements] = useState<Announcement[]>([]);
  const [annError, setAnnError] = useState<unknown>(null);
  const [annFormOpen, setAnnFormOpen] = useState(false);
  const [annFormError, setAnnFormError] = useState<string | null>(null);
  const [annState, setAnnState] = useState("draft");
  const [annBusy, setAnnBusy] = useState(false);

  const localText = (v?: LocalizedText) =>
    (i18n.language === "en" ? v?.en || v?.["zh-CN"] : v?.["zh-CN"] || v?.en) ||
    "";

  const loadAnnouncements = useCallback(async () => {
    setAnnError(null);
    try {
      const res = await request<{ announcements: Announcement[] }>(
        "/api/v1/system/announcements",
      );
      setAnnouncements(res.announcements ?? []);
    } catch (err: unknown) {
      setAnnError(err);
    }
  }, []);

  useEffect(() => {
    void loadAnnouncements();
  }, [loadAnnouncements]);

  const runAnnouncementAction = async (fn: () => Promise<unknown>) => {
    setAnnBusy(true);
    try {
      await fn();
      await loadAnnouncements();
    } catch (err: unknown) {
      toast.error(errorMessage(err));
    } finally {
      setAnnBusy(false);
    }
  };

  return (
    <div className="space-y-6">
      <PageHeader
        title={t("system.title", { defaultValue: "系统设置与诊断" })}
        description={t("system.subtitle", {
          defaultValue: "管理全局系统设置、公告、DNS 凭据库与系统诊断",
        })}
      />

      <SettingsShell
        items={availableTabs}
        value={activeTab}
        onChange={setActiveTab}
        ariaLabel={t("system.title", { defaultValue: "系统设置与诊断" })}
      >
        {activeTab === "settings" && (
          <div className="space-y-6">
            <SettingsEditor platform />

            {canManageSystem && (
              <Card className={CONSOLE_CARD_CLASS}>
                <CardHeader className="flex flex-row items-center justify-between gap-4 space-y-0">
                  <div className="space-y-1">
                    <CardTitle className="text-[15px] font-semibold flex items-center gap-2">
                      <KeyRound className="h-4 w-4 text-primary" />
                      {t("dns.vault.title")}
                    </CardTitle>
                    <CardDescription>{t("dns.vault.desc")}</CardDescription>
                  </div>
                  <Button
                    variant="outline"
                    size="sm"
                    onClick={() => setDnsVaultOpen(true)}
                    className="shrink-0"
                  >
                    {t("dns.vault.title")}
                  </Button>
                </CardHeader>
              </Card>
            )}

            <Card className={CONSOLE_CARD_CLASS}>
              <CardHeader className="flex flex-row items-start justify-between gap-4 space-y-0">
                <div className="space-y-1">
                  <CardTitle className="text-[15px] font-semibold">
                    {t("support.announcements")}
                  </CardTitle>
                  <CardDescription>
                    {t("system.announcements_desc", {
                      defaultValue: "向 Webmail 用户发布系统维护或重要通知公告",
                    })}
                  </CardDescription>
                </div>
                {canManageSystem && (
                  <Button
                    type="button"
                    size="sm"
                    variant={annFormOpen ? "outline" : "default"}
                    className="shrink-0"
                    onClick={() => {
                      setAnnFormOpen((prev) => !prev);
                      setAnnFormError(null);
                    }}
                  >
                    {annFormOpen ? (
                      <>
                        <X className="h-3.5 w-3.5 mr-1.5" />
                        {t("action.cancel", { defaultValue: "取消" })}
                      </>
                    ) : (
                      <>
                        <Plus className="h-3.5 w-3.5 mr-1.5" />
                        {t("support.announcement.create")}
                      </>
                    )}
                  </Button>
                )}
              </CardHeader>
              <CardContent className="space-y-4">
                {annError !== null && (
                  <InlineAlert
                    variant="destructive"
                    message={errorMessage(annError)}
                    action={
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        onClick={() => void loadAnnouncements()}
                      >
                        {t("action.retry", { defaultValue: "重试" })}
                      </Button>
                    }
                  />
                )}

                {canManageSystem && annFormOpen && (
                  <form
                    className="grid gap-3 md:grid-cols-2 rounded-lg border border-[var(--console-border,var(--border))] bg-[var(--console-surface-subtle,transparent)] p-4"
                    onSubmit={(e) => {
                      e.preventDefault();
                      const form = e.currentTarget;
                      const formData = new FormData(form);
                      const titleZh = String(
                        formData.get("title_zh") ?? "",
                      ).trim();
                      const titleEn = String(
                        formData.get("title_en") ?? "",
                      ).trim();
                      const bodyZh = String(
                        formData.get("body_zh") ?? "",
                      ).trim();
                      const bodyEn = String(
                        formData.get("body_en") ?? "",
                      ).trim();

                      const hasZh = Boolean(titleZh && bodyZh);
                      const hasEn = Boolean(titleEn && bodyEn);
                      if (!hasZh && !hasEn) {
                        setAnnFormError(
                          t("system.announcement_one_lang_required", {
                            defaultValue:
                              "请至少完整填写中文或英文中的一种语言（标题与正文）。",
                          }),
                        );
                        return;
                      }
                      setAnnFormError(null);

                      const resolvedTitleZh = titleZh || titleEn;
                      const resolvedTitleEn = titleEn || titleZh;
                      const resolvedBodyZh = bodyZh || bodyEn;
                      const resolvedBodyEn = bodyEn || bodyZh;

                      void runAnnouncementAction(async () => {
                        await request("/api/v1/system/announcements", {
                          method: "POST",
                          body: {
                            brand_id: null,
                            title: {
                              "zh-CN": resolvedTitleZh,
                              en: resolvedTitleEn,
                            },
                            body: {
                              "zh-CN": resolvedBodyZh,
                              en: resolvedBodyEn,
                            },
                            state: annState,
                            published_at:
                              annState === "published"
                                ? new Date().toISOString()
                                : null,
                          },
                        });
                        form.reset();
                        setAnnFormOpen(false);
                        toast.success(
                          t("page.settings.saved", { defaultValue: "已保存" }),
                        );
                      });
                    }}
                  >
                    {annFormError && (
                      <div className="md:col-span-2">
                        <InlineAlert variant="warning" message={annFormError} />
                      </div>
                    )}
                    {["zh", "en"].map((lang) => (
                      <div key={lang} className="grid gap-3">
                        <label className="grid gap-1 text-sm">
                          {t(`support.announcement.title_${lang}`)}
                          <Input name={`title_${lang}`} maxLength={200} />
                        </label>
                        <label className="grid gap-1 text-sm">
                          {t(`support.announcement.body_${lang}`)}
                          <textarea
                            className={textAreaClass}
                            name={`body_${lang}`}
                            maxLength={60000}
                          />
                        </label>
                      </div>
                    ))}
                    <div className="grid gap-1 text-sm">
                      <span>{t("support.announcement.state")}</span>
                      <Select value={annState} onValueChange={setAnnState}>
                        <SelectTrigger>
                          <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                          <SelectItem value="draft">
                            {t("support.announcement.draft")}
                          </SelectItem>
                          <SelectItem value="published">
                            {t("support.announcement.published")}
                          </SelectItem>
                        </SelectContent>
                      </Select>
                    </div>
                    <div className="md:col-span-2 flex items-center gap-2">
                      <Button type="submit" disabled={annBusy}>
                        {t("support.announcement.create")}
                      </Button>
                      <Button
                        type="button"
                        variant="outline"
                        disabled={annBusy}
                        onClick={() => {
                          setAnnFormOpen(false);
                          setAnnFormError(null);
                        }}
                      >
                        {t("action.cancel", { defaultValue: "取消" })}
                      </Button>
                    </div>
                  </form>
                )}

                {!announcements.length && annError === null ? (
                  <p className="text-sm text-muted-foreground">
                    {t("support.no_announcements")}
                  </p>
                ) : (
                  <div className="space-y-3">
                    {announcements.map((a) => (
                      <article
                        className="rounded-lg border border-[var(--console-border,var(--border))] bg-[var(--console-surface-subtle,transparent)] p-4"
                        key={a.id}
                      >
                        <h3 className="font-medium break-words">
                          {localText(a.title)}
                        </h3>
                        <p className="mt-2 whitespace-pre-wrap break-words text-sm">
                          {localText(a.body)}
                        </p>
                        {canManageSystem && (
                          <div className="mt-3 flex flex-wrap items-center gap-2">
                            <span className="text-sm">
                              {t(`support.announcement.${a.state}`)}
                            </span>
                            {a.state === "draft" && (
                              <Button
                                variant="outline"
                                size="sm"
                                disabled={annBusy}
                                onClick={() =>
                                  void runAnnouncementAction(() =>
                                    request(
                                      `/api/v1/system/announcements/${a.id}`,
                                      {
                                        method: "PATCH",
                                        body: {
                                          ...a,
                                          state: "published",
                                          published_at:
                                            new Date().toISOString(),
                                        },
                                      },
                                    ),
                                  )
                                }
                              >
                                {t("support.publish")}
                              </Button>
                            )}
                            {a.state !== "withdrawn" && (
                              <Button
                                variant="outline"
                                size="sm"
                                disabled={annBusy}
                                onClick={() =>
                                  void runAnnouncementAction(() =>
                                    request(
                                      `/api/v1/system/announcements/${a.id}`,
                                      {
                                        method: "PATCH",
                                        body: { ...a, state: "withdrawn" },
                                      },
                                    ),
                                  )
                                }
                              >
                                {t("support.withdraw")}
                              </Button>
                            )}
                          </div>
                        )}
                      </article>
                    ))}
                  </div>
                )}
              </CardContent>
            </Card>
          </div>
        )}

        {activeTab === "diagnostics" && (
          <SupportDiagnostics
            disabled={!canManageSystem}
            onReceipt={(receipt) => toast.success(receipt)}
          />
        )}
      </SettingsShell>

      <PlatformDNSCredentialsDialog
        open={dnsVaultOpen}
        onOpenChange={setDnsVaultOpen}
      />
    </div>
  );
}
