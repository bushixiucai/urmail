import { useCallback, useEffect, useState } from "react";
import { useSearchParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { Globe, KeyRound, Settings, Stethoscope } from "lucide-react";
import { useAuth } from "@/app/auth-context";
import { request } from "@/lib/api/client";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import {
  ConsoleTabs,
  PageHeader,
  type ConsoleTabItem,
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
import { ConfirmDialog } from "@/components/ui/notice-dialog";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { toast } from "@/components/ui/toast";
import { SettingsEditor } from "@/features/auth/settings-editor";
import { BrandHostLifecycle } from "@/features/platform/brand-host-lifecycle";
import { SupportDiagnostics } from "@/features/support/support-diagnostics";
import { PlatformDNSCredentialsDialog } from "@/features/domains/platform-dns-credentials-dialog";

interface ManagedBrand {
  id: number;
  slug: string;
  name: string;
  status: string;
  logo_url?: string;
  favicon_url?: string;
  primary_color?: string;
}

interface BrandHost {
  hostname: string;
  brand_id: number;
}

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

type SystemTab = "branding" | "settings" | "dns-vault" | "diagnostics";

const DEFAULT_BRAND_COLOR = ["#", "2563eb"].join("");
const textAreaClass =
  "min-h-24 w-full rounded-md border bg-background px-3 py-2 text-sm";

export function SystemPage() {
  const { t, i18n } = useTranslation();
  const [searchParams, setSearchParams] = useSearchParams();
  const { hasPermission } = useAuth();
  const errorMessage = useApiErrorMessage();

  const canManageSystem = hasPermission("system:manage");
  const [dnsVaultOpen, setDnsVaultOpen] = useState(false);

  const availableTabs: ConsoleTabItem<SystemTab>[] = [
    {
      id: "branding",
      label: t("system.tab_branding", { defaultValue: "品牌与访问主机" }),
      icon: Globe,
    },
    {
      id: "settings",
      label: t("system.tab_settings", { defaultValue: "全局配置与公告" }),
      icon: Settings,
    },
    {
      id: "dns-vault",
      label: t("dns.vault.title", { defaultValue: "DNS 凭据库" }),
      icon: KeyRound,
      hidden: !canManageSystem,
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
      : "branding";

  const setActiveTab = (tab: SystemTab) => {
    setSearchParams({ tab }, { replace: true });
  };

  const [primaryBrand, setPrimaryBrand] = useState<ManagedBrand | null>(null);
  const [brandName, setBrandName] = useState("");
  const [logoURL, setLogoURL] = useState("");
  const [faviconURL, setFaviconURL] = useState("");
  const [primaryColor, setPrimaryColor] = useState(DEFAULT_BRAND_COLOR);
  const [hostItems, setHostItems] = useState<BrandHost[]>([]);
  const [newHost, setNewHost] = useState("");
  const [unbindHostTarget, setUnbindHostTarget] = useState<string | null>(null);

  const [announcements, setAnnouncements] = useState<Announcement[]>([]);
  const [annState, setAnnState] = useState("draft");
  const [annBusy, setAnnBusy] = useState(false);

  const localText = (v?: LocalizedText) =>
    (i18n.language === "en" ? v?.en || v?.["zh-CN"] : v?.["zh-CN"] || v?.en) ||
    "";

  const loadBranding = useCallback(async () => {
    try {
      const [brandsRes, hostsRes] = await Promise.all([
        request<{ brands: ManagedBrand[] }>("/api/v1/system/brands"),
        request<{ hosts: BrandHost[] }>("/api/v1/system/brand-hosts"),
      ]);
      const list = brandsRes.brands ?? [];
      const primary = list.find((b) => b.slug === "default") ?? list[0] ?? null;
      setPrimaryBrand(primary);
      if (primary) {
        setBrandName(primary.name ?? "");
        setLogoURL(primary.logo_url ?? "");
        setFaviconURL(primary.favicon_url ?? "");
        setPrimaryColor(primary.primary_color ?? DEFAULT_BRAND_COLOR);
      }
      setHostItems(hostsRes.hosts ?? []);
    } catch {
      // Ignore if endpoint unavailable for limited scope
    }
  }, []);

  const loadAnnouncements = useCallback(async () => {
    try {
      const res = await request<{ announcements: Announcement[] }>(
        "/api/v1/system/announcements",
      );
      setAnnouncements(res.announcements ?? []);
    } catch {
      // Ignore
    }
  }, []);

  useEffect(() => {
    void loadBranding();
    void loadAnnouncements();
  }, [loadBranding, loadAnnouncements]);

  const savePrimaryBrand = async (e: React.FormEvent) => {
    e.preventDefault();
    try {
      await request("/api/v1/system/brands", {
        method: "POST",
        body: {
          slug: primaryBrand?.slug ?? "default",
          name: brandName,
          logo_url: logoURL,
          favicon_url: faviconURL,
          primary_color: primaryColor,
        },
      });
      toast.success(t("page.settings.saved", { defaultValue: "已保存" }));
      await loadBranding();
    } catch (err: unknown) {
      toast.error(errorMessage(err));
    }
  };

  const addHost = async (e: React.FormEvent) => {
    e.preventDefault();
    try {
      await request("/api/v1/system/brand-hosts", {
        method: "POST",
        body: {
          brand_id: primaryBrand?.id ?? 1,
          hostname: newHost.trim(),
        },
      });
      setNewHost("");
      toast.success(t("page.settings.saved", { defaultValue: "已保存" }));
      await loadBranding();
    } catch (err: unknown) {
      toast.error(errorMessage(err));
    }
  };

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
          defaultValue:
            "管理平台品牌外观、访问主机名、全局系统设置、公告与诊断",
        })}
      />

      <ConsoleTabs
        tabs={availableTabs}
        value={activeTab}
        onChange={setActiveTab}
      />

      {activeTab === "branding" && (
        <div className="space-y-6">
          <Card>
            <CardHeader>
              <CardTitle className="text-base">
                {t("system.brand_editor_title", {
                  defaultValue: "平台品牌配置",
                })}
              </CardTitle>
              <CardDescription>
                {t("system.brand_editor_desc", {
                  defaultValue:
                    "配置默认登录页、Webmail 与控制台展示的品牌名称、图标与主题色",
                })}
              </CardDescription>
            </CardHeader>
            <CardContent>
              <form onSubmit={savePrimaryBrand} className="grid gap-3 max-w-xl">
                <label className="grid gap-1 text-xs">
                  <span>{t("page.platform.brand_name")}</span>
                  <Input
                    value={brandName}
                    onChange={(e) => setBrandName(e.target.value)}
                    disabled={!canManageSystem}
                  />
                </label>
                <div className="flex items-center gap-2">
                  <Input
                    type="color"
                    className="w-14 h-9 p-1 cursor-pointer"
                    value={primaryColor}
                    onChange={(e) => setPrimaryColor(e.target.value)}
                    disabled={!canManageSystem}
                  />
                  <span className="text-xs text-muted-foreground font-mono">
                    {primaryColor}
                  </span>
                </div>
                <label className="grid gap-1 text-xs">
                  <span>{t("page.platform.logo_url")}</span>
                  <Input
                    type="url"
                    value={logoURL}
                    onChange={(e) => setLogoURL(e.target.value)}
                    disabled={!canManageSystem}
                  />
                </label>
                <label className="grid gap-1 text-xs">
                  <span>{t("page.platform.favicon_url")}</span>
                  <Input
                    type="url"
                    value={faviconURL}
                    onChange={(e) => setFaviconURL(e.target.value)}
                    disabled={!canManageSystem}
                  />
                </label>
                {canManageSystem && (
                  <div className="flex flex-wrap gap-2">
                    <Button type="submit">
                      {t("page.platform.save_brand")}
                    </Button>
                    {primaryBrand && (
                      <Button
                        type="button"
                        variant="outline"
                        onClick={() => {
                          void request(
                            `/api/v1/system/brands/${primaryBrand.id}/reset-theme`,
                            { method: "POST" },
                          )
                            .then(() => {
                              toast.success(
                                t("page.settings.saved", {
                                  defaultValue: "已重置",
                                }),
                              );
                              return loadBranding();
                            })
                            .catch((err: unknown) =>
                              toast.error(errorMessage(err)),
                            );
                        }}
                      >
                        {t("page.settings.reset_theme")}
                      </Button>
                    )}
                  </div>
                )}
              </form>
            </CardContent>
          </Card>

          <Card>
            <CardHeader>
              <CardTitle className="text-base">
                {t("page.platform.brand_hosts")}
              </CardTitle>
              <CardDescription>
                {t("page.platform.brand_hosts_desc", {
                  defaultValue: "配置绑定的专用邮件访问域名",
                })}
              </CardDescription>
            </CardHeader>
            <CardContent className="space-y-4">
              {canManageSystem && (
                <form onSubmit={addHost} className="flex flex-wrap gap-2">
                  <Input
                    aria-label={t("page.platform.hostname")}
                    value={newHost}
                    onChange={(e) => setNewHost(e.target.value)}
                    placeholder="mail.example.com"
                    required
                    className="flex-1 min-w-[200px]"
                  />
                  <Button type="submit">{t("action.save")}</Button>
                </form>
              )}
              <div className="divide-y border rounded-lg overflow-hidden">
                {hostItems.length === 0 ? (
                  <div className="p-4 text-sm text-muted-foreground">
                    {t("system.no_hosts", { defaultValue: "暂无绑定主机名" })}
                  </div>
                ) : (
                  hostItems.map((host) => (
                    <div
                      key={host.hostname}
                      className="flex flex-wrap items-center justify-between gap-2 p-3 hover:bg-muted/30 transition-colors"
                    >
                      <span className="font-mono text-xs">{host.hostname}</span>
                      <div className="flex items-center gap-2">
                        <BrandHostLifecycle
                          hostname={host.hostname}
                          onChange={loadBranding}
                        />
                        {canManageSystem && (
                          <Button
                            variant="outline"
                            size="sm"
                            onClick={() => setUnbindHostTarget(host.hostname)}
                          >
                            {t("page.platform.unbind")}
                          </Button>
                        )}
                      </div>
                    </div>
                  ))
                )}
              </div>
            </CardContent>
          </Card>
        </div>
      )}

      {activeTab === "settings" && (
        <div className="space-y-6">
          <SettingsEditor platform />

          <Card>
            <CardHeader>
              <CardTitle className="text-base">
                {t("support.announcements")}
              </CardTitle>
              <CardDescription>
                {t("system.announcements_desc", {
                  defaultValue: "向 Webmail 用户发布系统维护或重要通知公告",
                })}
              </CardDescription>
            </CardHeader>
            <CardContent className="space-y-4">
              {!announcements.length ? (
                <p className="text-sm text-muted-foreground">
                  {t("support.no_announcements")}
                </p>
              ) : (
                <div className="space-y-3">
                  {announcements.map((a) => (
                    <article className="rounded-lg border p-4" key={a.id}>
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
                                        published_at: new Date().toISOString(),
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

              {canManageSystem && (
                <form
                  className="grid gap-3 md:grid-cols-2 border-t pt-4"
                  onSubmit={(e) => {
                    e.preventDefault();
                    const form = e.currentTarget;
                    const data = Object.fromEntries(new FormData(form));
                    void runAnnouncementAction(async () => {
                      await request("/api/v1/system/announcements", {
                        method: "POST",
                        body: {
                          brand_id: primaryBrand?.id ?? null,
                          title: { "zh-CN": data.title_zh, en: data.title_en },
                          body: { "zh-CN": data.body_zh, en: data.body_en },
                          state: annState,
                          published_at:
                            annState === "published"
                              ? new Date().toISOString()
                              : null,
                        },
                      });
                      form.reset();
                      toast.success(
                        t("page.settings.saved", { defaultValue: "已保存" }),
                      );
                    });
                  }}
                >
                  {["zh", "en"].map((lang) => (
                    <div key={lang} className="grid gap-3">
                      <label className="grid gap-1 text-sm">
                        {t(`support.announcement.title_${lang}`)}
                        <Input
                          required
                          name={`title_${lang}`}
                          maxLength={200}
                        />
                      </label>
                      <label className="grid gap-1 text-sm">
                        {t(`support.announcement.body_${lang}`)}
                        <textarea
                          className={textAreaClass}
                          required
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
                  <div className="md:col-span-2">
                    <Button type="submit" disabled={annBusy}>
                      {t("support.announcement.create")}
                    </Button>
                  </div>
                </form>
              )}
            </CardContent>
          </Card>
        </div>
      )}

      {activeTab === "dns-vault" && canManageSystem && (
        <Card>
          <CardHeader className="flex flex-row items-center justify-between gap-4 space-y-0">
            <div className="space-y-1">
              <CardTitle className="text-base flex items-center gap-2">
                <KeyRound className="h-4 w-4 text-primary" />
                {t("dns.vault.title")}
              </CardTitle>
              <CardDescription>{t("dns.vault.desc")}</CardDescription>
            </div>
            <Button
              variant="outline"
              onClick={() => setDnsVaultOpen(true)}
              className="shrink-0"
            >
              {t("dns.vault.title")}
            </Button>
          </CardHeader>
        </Card>
      )}

      {activeTab === "diagnostics" && (
        <SupportDiagnostics
          disabled={!canManageSystem}
          onReceipt={(receipt) => toast.success(receipt)}
        />
      )}

      <ConfirmDialog
        open={unbindHostTarget !== null}
        onOpenChange={(open) => !open && setUnbindHostTarget(null)}
        title={t("page.platform.unbind_confirm_title", {
          defaultValue: "确认解绑品牌域名",
        })}
        description={
          unbindHostTarget
            ? t("page.platform.unbind_confirm", {
                defaultValue: `确定要解绑域名 ${unbindHostTarget} 吗？`,
                hostname: unbindHostTarget,
              })
            : ""
        }
        confirmLabel={t("page.platform.unbind")}
        destructive
        onConfirm={async () => {
          if (!unbindHostTarget) return;
          const host = unbindHostTarget;
          setUnbindHostTarget(null);
          try {
            await request(
              `/api/v1/system/brand-hosts/${encodeURIComponent(host)}`,
              { method: "DELETE" },
            );
            toast.success(t("page.settings.saved", { defaultValue: "已解绑" }));
            await loadBranding();
          } catch (err: unknown) {
            toast.error(errorMessage(err));
          }
        }}
      />

      <PlatformDNSCredentialsDialog
        open={dnsVaultOpen}
        onOpenChange={setDnsVaultOpen}
      />
    </div>
  );
}
