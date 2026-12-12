import { useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { useParams, useSearchParams } from "react-router-dom";
import {
  Activity,
  CheckCircle2,
  Code2,
  ExternalLink,
  FolderOpen,
  Globe,
  Lock,
  Network,
  Save,
  Settings,
  Shield,
} from "lucide-react";
import { useConsoleBreadcrumb } from "@/app/console-context";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import {
  ConsoleTabs,
  InlineAlert,
  PageHeader,
  SettingsShell,
  type SettingsShellItem,
} from "@/components/console";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Switch } from "@/components/ui/switch";
import {
  getCaddyCapabilities,
  getCaddySite,
  previewCaddySite,
  toggleCaddySite,
  updateCaddySite,
  type CaddyCapabilities,
  type CaddySite,
  type CaddySiteInput,
} from "./caddy-acme-api";
import { siteToInput } from "./site-form-helpers";
import { SiteTabOverview } from "./site-tab-overview";
import { SiteTabRouting } from "./site-tab-routing";
import { SiteTabSSL } from "./site-tab-ssl";
import { SiteTabDNS } from "./site-tab-dns";
import { SiteTabFiles } from "./site-tab-files";
import { SiteTabSecurity } from "./site-tab-security";
import { SiteTabWAF } from "./site-tab-waf";
import { SiteTabLogs } from "./site-tab-logs";

type TabId =
  | "overview"
  | "routing"
  | "ssl"
  | "dns"
  | "files"
  | "security"
  | "waf"
  | "logs";

type SectionId = "overview" | "routing" | "ssl" | "security" | "logs";

function resolveSection(tab: string | null): SectionId {
  switch (tab) {
    case "routing":
    case "files":
      return "routing";
    case "ssl":
    case "dns":
      return "ssl";
    case "security":
    case "waf":
      return "security";
    case "logs":
      return "logs";
    default:
      return "overview";
  }
}

export function SiteDetailPage() {
  const { t } = useTranslation();
  const { id } = useParams<{ id: string }>();
  const [searchParams, setSearchParams] = useSearchParams();
  const errorMessage = useApiErrorMessage();

  const siteId = Number(id);
  const rawTab = searchParams.get("tab");
  const activeSection = resolveSection(rawTab);
  const activeRoutingSubTab: "routing" | "files" =
    rawTab === "files" ? "files" : "routing";
  const activeSslSubTab: "ssl" | "dns" = rawTab === "dns" ? "dns" : "ssl";
  const activeSecuritySubTab: "security" | "waf" =
    rawTab === "waf" ? "waf" : "security";

  const [site, setSite] = useState<CaddySite | null>(null);
  useConsoleBreadcrumb(site?.domain ?? null);
  const [draft, setDraft] = useState<CaddySiteInput | null>(null);
  const [capabilities, setCapabilities] = useState<CaddyCapabilities | null>(
    null,
  );
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [dirty, setDirty] = useState(false);
  const [errorText, setErrorText] = useState<string | null>(null);
  const [feedback, setFeedback] = useState<string | null>(null);
  const [previewOpen, setPreviewOpen] = useState(false);
  const [previewResult, setPreviewResult] = useState<{
    valid: boolean;
    rendered: string;
    error?: string;
  } | null>(null);

  const loadSite = useCallback(async () => {
    if (!Number.isFinite(siteId) || siteId <= 0) {
      setErrorText(t("error.NOT_FOUND", { defaultValue: "无效的站点 ID" }));
      setLoading(false);
      return;
    }
    setLoading(true);
    setErrorText(null);
    try {
      const [siteRes, capRes] = await Promise.all([
        getCaddySite(siteId),
        getCaddyCapabilities().catch(() => null),
      ]);
      setSite(siteRes.site);
      setDraft(siteToInput(siteRes.site));
      setCapabilities(capRes);
      setDirty(false);
    } catch (err) {
      setErrorText(errorMessage(err));
    } finally {
      setLoading(false);
    }
  }, [siteId, errorMessage, t]);

  useEffect(() => {
    void loadSite();
  }, [loadSite]);

  const setTab = (tab: TabId) => {
    setSearchParams({ tab }, { replace: true });
  };

  const patchDraft = (updater: (prev: CaddySiteInput) => CaddySiteInput) => {
    setDraft((prev) => (prev ? updater(prev) : prev));
    setDirty(true);
    setFeedback(null);
  };

  const handleSave = async () => {
    if (!draft || !site) return;
    setSaving(true);
    setErrorText(null);
    setFeedback(null);
    try {
      const res = await updateCaddySite(site.id, draft);
      setSite(res.site);
      setDraft(siteToInput(res.site));
      setDirty(false);
      setFeedback(
        t("site_workbench.saved_reconciled", {
          defaultValue: "配置已保存并触发 Caddy 重载。",
        }),
      );
    } catch (err) {
      setErrorText(errorMessage(err));
    } finally {
      setSaving(false);
    }
  };

  const handleToggle = async (enabled: boolean) => {
    if (!site) return;
    setErrorText(null);
    try {
      const res = await toggleCaddySite(site.id, enabled);
      setSite(res.site);
      setDraft((prev) =>
        prev ? { ...prev, enabled: res.site.enabled } : prev,
      );
    } catch (err) {
      setErrorText(errorMessage(err));
    }
  };

  const handlePreview = async () => {
    if (!draft) return;
    setErrorText(null);
    try {
      const res = await previewCaddySite(draft);
      setPreviewResult({
        valid: res.valid,
        rendered: res.rendered,
        error: res.error,
      });
      setPreviewOpen(true);
    } catch (err) {
      setErrorText(errorMessage(err));
    }
  };

  const sectionItems: SettingsShellItem<SectionId>[] = [
    {
      id: "overview",
      label: t("site_workbench.tab_overview", { defaultValue: "基本与状态" }),
      icon: Settings,
    },
    {
      id: "routing",
      label: t("site_workbench.section_routing_files", {
        defaultValue: "路由与文件",
      }),
      icon: Network,
    },
    {
      id: "ssl",
      label: t("site_workbench.section_ssl_dns", {
        defaultValue: "SSL 与 DNS",
      }),
      icon: Lock,
    },
    {
      id: "security",
      label: t("site_workbench.section_security_waf", {
        defaultValue: "安全与 WAF",
      }),
      icon: Shield,
    },
    {
      id: "logs",
      label: t("site_workbench.tab_logs", { defaultValue: "日志与指令" }),
      icon: Activity,
    },
  ];

  if (loading && !site) {
    return (
      <div className="py-12 text-center text-sm text-muted-foreground">
        {t("common.loading", { defaultValue: "加载中..." })}
      </div>
    );
  }

  if (!site || !draft) {
    return (
      <div className="space-y-4">
        <PageHeader
          title={t("site_workbench.not_found_title", {
            defaultValue: "站点详情",
          })}
          backTo="/console/sites"
          backLabel={t("site_workbench.back_to_list", {
            defaultValue: "返回站点列表",
          })}
        />
        {errorText && <InlineAlert variant="destructive" message={errorText} />}
      </div>
    );
  }

  const scheme = site.tls_mode === "http_only" ? "http" : "https";

  return (
    <div className="space-y-6">
      <PageHeader
        title={site.domain}
        description={site.remark || undefined}
        backTo="/console/sites"
        backLabel={t("site_workbench.back_to_list", {
          defaultValue: "返回站点列表",
        })}
        badge={
          <div className="flex flex-wrap items-center gap-2">
            <a
              href={`${scheme}://${site.domain}`}
              target="_blank"
              rel="noopener noreferrer"
              aria-label={site.domain}
              className="text-muted-foreground hover:text-foreground transition-colors"
            >
              <ExternalLink className="h-4 w-4" />
            </a>
            <Badge variant="outline">{site.site_key}</Badge>
            {dirty && (
              <Badge variant="secondary">
                {t("site_workbench.unsaved", {
                  defaultValue: "有未保存更改",
                })}
              </Badge>
            )}
          </div>
        }
        actions={
          <>
            <div className="flex items-center gap-2 rounded-md border border-[var(--console-border,var(--border))] bg-[var(--console-surface,var(--card))] px-3 py-1.5 text-sm">
              <Switch
                checked={site.enabled}
                onCheckedChange={(v) => void handleToggle(v)}
              />
              <span>
                {site.enabled
                  ? t("caddy_sites.running", { defaultValue: "运行中" })
                  : t("caddy_sites.disabled", { defaultValue: "已停用" })}
              </span>
            </div>
            <Button variant="outline" size="sm" onClick={handlePreview}>
              <Code2 className="mr-1.5 h-4 w-4" />
              {t("caddy_sites.preview_validate", {
                defaultValue: "试渲染与预校验",
              })}
            </Button>
            <Button size="sm" disabled={saving} onClick={handleSave}>
              <Save className="mr-1.5 h-4 w-4" />
              {saving
                ? t("common.saving", { defaultValue: "保存中..." })
                : t("site_workbench.save_apply", {
                    defaultValue: "保存并重载 Caddy",
                  })}
            </Button>
          </>
        }
      />

      {errorText && <InlineAlert variant="destructive" message={errorText} />}
      {feedback && <InlineAlert variant="success" message={feedback} />}

      <SettingsShell
        items={sectionItems}
        value={activeSection}
        onChange={(next) => setTab(next)}
        wide
        ariaLabel={site.domain}
      >
        {activeSection === "overview" && (
          <SiteTabOverview draft={draft} onChange={patchDraft} />
        )}

        {activeSection === "routing" && (
          <div className="space-y-4">
            <ConsoleTabs<"routing" | "files">
              tabs={[
                {
                  id: "routing",
                  label: t("site_workbench.tab_routing", {
                    defaultValue: "反代与路由规则",
                  }),
                  icon: Network,
                },
                {
                  id: "files",
                  label: t("site_workbench.tab_files", {
                    defaultValue: "站点文件",
                  }),
                  icon: FolderOpen,
                },
              ]}
              value={activeRoutingSubTab}
              onChange={(next) => setTab(next)}
              ariaLabel={t("site_workbench.section_routing_files", {
                defaultValue: "路由与文件",
              })}
            />
            {activeRoutingSubTab === "routing" ? (
              <SiteTabRouting draft={draft} onChange={patchDraft} />
            ) : (
              <SiteTabFiles siteId={site.id} siteKey={site.site_key} />
            )}
          </div>
        )}

        {activeSection === "ssl" && (
          <div className="space-y-4">
            <ConsoleTabs<"ssl" | "dns">
              tabs={[
                {
                  id: "ssl",
                  label: t("site_workbench.tab_ssl", {
                    defaultValue: "SSL / HTTPS",
                  }),
                  icon: Lock,
                },
                {
                  id: "dns",
                  label: t("site_workbench.tab_dns", {
                    defaultValue: "DNS 与代理",
                  }),
                  icon: Globe,
                },
              ]}
              value={activeSslSubTab}
              onChange={(next) => setTab(next)}
              ariaLabel={t("site_workbench.section_ssl_dns", {
                defaultValue: "SSL 与 DNS",
              })}
            />
            {activeSslSubTab === "ssl" ? (
              <SiteTabSSL
                site={site}
                draft={draft}
                onChange={patchDraft}
                onReloadSite={loadSite}
              />
            ) : (
              <SiteTabDNS
                site={site}
                draft={draft}
                onChange={patchDraft}
                onSaveFirst={handleSave}
                onReloadSite={loadSite}
              />
            )}
          </div>
        )}

        {activeSection === "security" && (
          <div className="space-y-4">
            <ConsoleTabs<"security" | "waf">
              tabs={[
                {
                  id: "security",
                  label: t("site_workbench.tab_security", {
                    defaultValue: "访问安全与缓存",
                  }),
                  icon: Shield,
                },
                {
                  id: "waf",
                  label: t("site_workbench.tab_waf", {
                    defaultValue: "WAF 与限流",
                  }),
                  icon: Shield,
                },
              ]}
              value={activeSecuritySubTab}
              onChange={(next) => setTab(next)}
              ariaLabel={t("site_workbench.section_security_waf", {
                defaultValue: "安全与 WAF",
              })}
            />
            {activeSecuritySubTab === "security" ? (
              <SiteTabSecurity
                draft={draft}
                domain={site.domain}
                onChange={patchDraft}
              />
            ) : (
              <SiteTabWAF
                siteId={site.id}
                draft={draft}
                capabilities={capabilities}
                onChange={patchDraft}
              />
            )}
          </div>
        )}

        {activeSection === "logs" && (
          <SiteTabLogs
            siteId={site.id}
            draft={draft}
            onChange={patchDraft}
            onPreview={handlePreview}
          />
        )}
      </SettingsShell>

      <Dialog open={previewOpen} onOpenChange={setPreviewOpen}>
        <DialogContent className="max-w-3xl">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              <CheckCircle2 className="h-4 w-4 text-emerald-600" />
              {t("caddy_sites.preview_ok", {
                defaultValue: "Caddy 配置渲染与语法校验",
              })}
            </DialogTitle>
          </DialogHeader>
          <pre className="max-h-[60vh] overflow-auto rounded-md border bg-muted/40 p-4 font-mono text-xs">
            {previewResult?.rendered ?? ""}
          </pre>
        </DialogContent>
      </Dialog>
    </div>
  );
}
