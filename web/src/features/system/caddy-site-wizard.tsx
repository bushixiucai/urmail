import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  CheckCircle2,
  FolderOpen,
  Globe,
  Plus,
  RefreshCw,
  Trash2,
  Upload,
} from "lucide-react";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Badge } from "@/components/ui/badge";
import {
  checkCaddySiteDNS,
  clearCaddySiteFiles,
  createCaddySite,
  deployCaddySiteZip,
  listCaddySiteFiles,
  listCertificates,
  previewCaddySite,
  probeCaddySiteDNS,
  syncCaddySiteDNS,
  updateCaddySite,
  type CaddySite,
  type CaddySiteInput,
  type CaddySiteRoute,
  type DNSProbeResponse,
  type SiteFilesResponse,
  type TLSCertificate,
} from "./caddy-acme-api";

interface Props {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  editing: CaddySite | null;
  onSaved: () => void;
}

export function CaddySiteWizard({
  open,
  onOpenChange,
  editing,
  onSaved,
}: Props) {
  const { t } = useTranslation();
  const errorMessage = useApiErrorMessage();

  const [step, setStep] = useState<1 | 2 | 3>(1);
  const [siteId, setSiteId] = useState<number | null>(null);
  const [saving, setSaving] = useState(false);
  const [errorText, setErrorText] = useState<string | null>(null);
  const [feedback, setFeedback] = useState<string | null>(null);

  const [siteKey, setSiteKey] = useState("");
  const [domain, setDomain] = useState("");
  const [aliasesText, setAliasesText] = useState("");
  const [redirectAliases, setRedirectAliases] = useState(false);
  const [enabled, setEnabled] = useState(true);
  const [mode, setMode] = useState<"static" | "reverse_proxy">("static");
  const [spaFallback, setSpaFallback] = useState(false);
  const [staticBrowse, setStaticBrowse] = useState(false);
  const [upstreamUrl, setUpstreamUrl] = useState("");
  const [preserveHost, setPreserveHost] = useState(false);
  const [insecureSkipVerify, setInsecureSkipVerify] = useState(false);
  const [tlsMode, setTlsMode] = useState<
    "acme_auto" | "certificate" | "mail_cert" | "http_only"
  >("acme_auto");
  const [certificateId, setCertificateId] = useState<string>("");
  const [customDirectives, setCustomDirectives] = useState("");
  const [routes, setRoutes] = useState<CaddySiteRoute[]>([]);

  const [dnsMode, setDnsMode] = useState<"provider" | "manual" | "managed">(
    "manual",
  );
  const [dnsRecordType, setDnsRecordType] = useState<"a_aaaa" | "cname">(
    "a_aaaa",
  );
  const [cloudflareProxied, setCloudflareProxied] = useState(false);
  const [credId, setCredId] = useState<number | null>(null);
  const [zoneName, setZoneName] = useState("");
  const [zoneId, setZoneId] = useState("");

  const [certs, setCerts] = useState<TLSCertificate[]>([]);
  const [previewOutput, setPreviewOutput] = useState<{
    valid: boolean;
    rendered: string;
    error?: string;
  } | null>(null);
  const [dnsProbe, setDnsProbe] = useState<DNSProbeResponse | null>(null);
  const [dnsCheckResult, setDnsCheckResult] = useState<string | null>(null);
  const [siteFiles, setSiteFiles] = useState<SiteFilesResponse | null>(null);
  const [uploadingZip, setUploadingZip] = useState(false);

  useEffect(() => {
    if (!open) return;
    setStep(1);
    setErrorText(null);
    setFeedback(null);
    setPreviewOutput(null);
    setDnsProbe(null);
    setDnsCheckResult(null);
    void listCertificates()
      .then((res) => setCerts(res.certificates ?? []))
      .catch(() => {});

    if (editing) {
      setSiteId(editing.id);
      setSiteKey(editing.site_key);
      setDomain(editing.domain);
      setAliasesText((editing.aliases ?? []).join(", "));
      setRedirectAliases(editing.redirect_aliases);
      setEnabled(editing.enabled);
      setMode(editing.mode);
      setSpaFallback(editing.static_spa_fallback);
      setStaticBrowse(editing.static_browse);
      setUpstreamUrl(editing.upstream_url);
      setPreserveHost(editing.preserve_host);
      setInsecureSkipVerify(editing.insecure_skip_verify);
      setTlsMode(editing.tls_mode);
      setCertificateId(
        editing.certificate_id ? String(editing.certificate_id) : "",
      );
      setCustomDirectives(editing.custom_directives);
      setRoutes(editing.routes ?? []);
      setDnsMode(editing.dns_mode);
      setDnsRecordType(editing.dns_record_type);
      setCloudflareProxied(editing.cloudflare_proxied);
      setCredId(editing.platform_credential_id ?? null);
      setZoneName(editing.dns_zone_name);
      setZoneId(editing.dns_zone_id);
      void listCaddySiteFiles(editing.id)
        .then(setSiteFiles)
        .catch(() => {});
    } else {
      setSiteId(null);
      setSiteKey("");
      setDomain("");
      setAliasesText("");
      setRedirectAliases(false);
      setEnabled(true);
      setMode("static");
      setSpaFallback(false);
      setStaticBrowse(false);
      setUpstreamUrl("");
      setPreserveHost(false);
      setInsecureSkipVerify(false);
      setTlsMode("acme_auto");
      setCertificateId("");
      setCustomDirectives("");
      setRoutes([]);
      setDnsMode("manual");
      setDnsRecordType("a_aaaa");
      setCloudflareProxied(false);
      setCredId(null);
      setZoneName("");
      setZoneId("");
      setSiteFiles(null);
    }
  }, [open, editing]);

  const buildPayload = (): CaddySiteInput => {
    const aliases = aliasesText
      .split(",")
      .map((s) => s.trim())
      .filter(Boolean);
    return {
      site_key:
        siteKey.trim() ||
        domain
          .trim()
          .toLowerCase()
          .replace(/[^a-z0-9]+/g, "-")
          .slice(0, 63),
      domain: domain.trim(),
      aliases,
      redirect_aliases: redirectAliases,
      enabled,
      mode,
      static_spa_fallback: spaFallback,
      static_browse: staticBrowse,
      upstream_url: upstreamUrl.trim(),
      preserve_host: preserveHost,
      insecure_skip_verify: insecureSkipVerify,
      tls_mode: tlsMode,
      certificate_id: certificateId ? Number(certificateId) : null,
      custom_directives: customDirectives,
      dns_mode: dnsMode,
      dns_record_type: dnsRecordType,
      cloudflare_proxied: cloudflareProxied,
      platform_credential_id: credId,
      dns_zone_name: zoneName,
      dns_zone_id: zoneId,
      routes,
    };
  };

  const handlePreview = async () => {
    setErrorText(null);
    try {
      const res = await previewCaddySite(buildPayload());
      setPreviewOutput({
        valid: res.valid,
        rendered: res.rendered,
        error: res.error,
      });
    } catch (err) {
      setErrorText(errorMessage(err));
    }
  };

  const saveSite = async (): Promise<CaddySite | null> => {
    setSaving(true);
    setErrorText(null);
    try {
      const payload = buildPayload();
      const resp = siteId
        ? await updateCaddySite(siteId, payload)
        : await createCaddySite(payload);
      setSiteId(resp.site.id);
      setSiteKey(resp.site.site_key);
      onSaved();
      return resp.site;
    } catch (err) {
      setErrorText(errorMessage(err));
      return null;
    } finally {
      setSaving(false);
    }
  };

  const handleProbeDNS = async (overrideProxied?: boolean) => {
    setErrorText(null);
    try {
      const payload = buildPayload();
      const resp = await probeCaddySiteDNS({
        domain: payload.domain,
        aliases: payload.aliases,
        dns_record_type: payload.dns_record_type,
        cloudflare_proxied: overrideProxied ?? payload.cloudflare_proxied,
        platform_credential_id: payload.platform_credential_id,
      });
      setDnsProbe(resp);
      if (resp.matched_credential) {
        setDnsMode("provider");
        setCredId(resp.matched_credential.id);
        setZoneName(resp.matched_credential.zone_name);
        setZoneId(resp.matched_credential.zone_id);
      }
      if (!resp.proxy_allowed && cloudflareProxied) {
        setCloudflareProxied(false);
      }
    } catch (err) {
      setErrorText(errorMessage(err));
    }
  };

  const handleSyncDNS = async () => {
    setErrorText(null);
    setFeedback(null);
    const saved = await saveSite();
    if (!saved) return;
    try {
      const res = await syncCaddySiteDNS(saved.id);
      setFeedback(
        t("caddy_sites.dns_synced", {
          defaultValue: `已同步 ${res.synced} 条 DNS 记录（健康状态：${res.health_status}）。`,
        }),
      );
      onSaved();
    } catch (err) {
      setErrorText(errorMessage(err));
    }
  };

  const handleCheckDNS = async () => {
    if (!siteId) return;
    setErrorText(null);
    try {
      const res = await checkCaddySiteDNS(siteId);
      setDnsCheckResult(
        `${res.health_status}: ${res.checks.map((c) => `${c.host}=${c.status}`).join(", ")}`,
      );
      onSaved();
    } catch (err) {
      setErrorText(errorMessage(err));
    }
  };

  const handleZipUpload = async (file: File) => {
    if (!siteId) return;
    setUploadingZip(true);
    setErrorText(null);
    setFeedback(null);
    try {
      const res = await deployCaddySiteZip(siteId, file);
      setFeedback(
        t("caddy_sites.zip_deployed", {
          defaultValue: `静态包已部署（${res.result?.file_count ?? 0} 个文件）。`,
        }),
      );
      const listed = await listCaddySiteFiles(siteId);
      setSiteFiles(listed);
    } catch (err) {
      setErrorText(errorMessage(err));
    } finally {
      setUploadingZip(false);
    }
  };

  const handleClearFiles = async () => {
    if (!siteId) return;
    setErrorText(null);
    try {
      await clearCaddySiteFiles(siteId);
      setSiteFiles({
        site_key: siteKey,
        file_count: 0,
        total_bytes: 0,
        files: [],
      });
    } catch (err) {
      setErrorText(errorMessage(err));
    }
  };

  const addRoute = () => {
    setRoutes((prev) => [
      ...prev,
      {
        path_pattern: "/api/*",
        strip_prefix: true,
        route_type: "reverse_proxy",
        target: "http://127.0.0.1:9000",
      },
    ]);
  };

  const hasStaticTarget =
    mode === "static" || routes.some((r) => r.route_type === "static");

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-w-3xl max-h-[90vh] overflow-y-auto">
        <DialogHeader>
          <DialogTitle>
            {editing
              ? t("caddy_sites.edit_title", {
                  defaultValue: `编辑站点：${editing.domain}`,
                })
              : t("caddy_sites.create_title", {
                  defaultValue: "新建 Caddy 托管站点",
                })}
          </DialogTitle>
        </DialogHeader>

        <div className="flex items-center gap-2 border-b pb-3 text-sm">
          <Button
            variant={step === 1 ? "default" : "ghost"}
            size="sm"
            onClick={() => setStep(1)}
          >
            1. {t("caddy_sites.step_config", { defaultValue: "站点与路由" })}
          </Button>
          <Button
            variant={step === 2 ? "default" : "ghost"}
            size="sm"
            onClick={() => {
              setStep(2);
              if (domain.trim()) void handleProbeDNS();
            }}
          >
            2. {t("caddy_sites.step_dns", { defaultValue: "DNS 联动与代理" })}
          </Button>
          {hasStaticTarget && (
            <Button
              variant={step === 3 ? "default" : "ghost"}
              size="sm"
              disabled={!siteId}
              onClick={() => setStep(3)}
            >
              3. {t("caddy_sites.step_files", { defaultValue: "静态文件部署" })}
            </Button>
          )}
        </div>

        {errorText && (
          <div className="rounded-md border border-destructive/40 bg-destructive/10 px-3 py-2 text-sm text-destructive">
            {errorText}
          </div>
        )}
        {feedback && (
          <div className="rounded-md border border-emerald-500/40 bg-emerald-500/10 px-3 py-2 text-sm text-emerald-700 dark:text-emerald-300">
            {feedback}
          </div>
        )}

        {step === 1 && (
          <div className="space-y-4">
            <div className="grid gap-3 md:grid-cols-2">
              <div className="space-y-1">
                <label className="text-sm font-medium">
                  {t("caddy_sites.domain", { defaultValue: "主域名" })}
                </label>
                <Input
                  value={domain}
                  onChange={(e) => setDomain(e.target.value)}
                  placeholder="blog.example.com"
                />
              </div>
              <div className="space-y-1">
                <label className="text-sm font-medium">
                  {t("caddy_sites.site_key", {
                    defaultValue: "站点目录标识 (site_key)",
                  })}
                </label>
                <Input
                  value={siteKey}
                  disabled={Boolean(editing)}
                  onChange={(e) => setSiteKey(e.target.value)}
                  placeholder={t("caddy_sites.site_key_ph")}
                />
              </div>
            </div>

            <div className="grid gap-3 md:grid-cols-2">
              <div className="space-y-1">
                <label className="text-sm font-medium">
                  {t("caddy_sites.aliases", {
                    defaultValue: "别名域名（逗号分隔，可选）",
                  })}
                </label>
                <Input
                  value={aliasesText}
                  onChange={(e) => setAliasesText(e.target.value)}
                  placeholder="www.example.com"
                />
              </div>
              <div className="flex items-end gap-4 pb-2">
                <label className="flex items-center gap-2 text-sm">
                  <Checkbox
                    checked={redirectAliases}
                    onCheckedChange={(v) => setRedirectAliases(Boolean(v))}
                  />
                  {t("caddy_sites.redirect_aliases", {
                    defaultValue: "别名 301 重定向到主域名",
                  })}
                </label>
                <label className="flex items-center gap-2 text-sm">
                  <Checkbox
                    checked={enabled}
                    onCheckedChange={(v) => setEnabled(Boolean(v))}
                  />
                  {t("caddy_sites.enabled", { defaultValue: "启用" })}
                </label>
              </div>
            </div>

            <div className="grid gap-3 md:grid-cols-2">
              <div className="space-y-1">
                <label className="text-sm font-medium">
                  {t("caddy_sites.mode", { defaultValue: "主服务模式" })}
                </label>
                <Select
                  value={mode}
                  onValueChange={(value) =>
                    setMode(value as "static" | "reverse_proxy")
                  }
                >
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="static">
                      {t("caddy_sites.mode_static", {
                        defaultValue: "静态网站",
                      })}
                    </SelectItem>
                    <SelectItem value="reverse_proxy">
                      {t("caddy_sites.mode_proxy", {
                        defaultValue: "反向代理",
                      })}
                    </SelectItem>
                  </SelectContent>
                </Select>
              </div>
              <div className="space-y-1">
                <label className="text-sm font-medium">
                  {t("caddy_sites.tls_mode", {
                    defaultValue: "HTTPS 证书策略",
                  })}
                </label>
                <Select
                  value={tlsMode}
                  onValueChange={(value) => setTlsMode(value as typeof tlsMode)}
                >
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="acme_auto">
                      {t("caddy_sites.tls_acme_auto", {
                        defaultValue: "ACME 自动签发",
                      })}
                    </SelectItem>
                    <SelectItem value="certificate">
                      {t("caddy_sites.tls_certificate", {
                        defaultValue: "绑定托管证书（含泛域名/自定义）",
                      })}
                    </SelectItem>
                    <SelectItem value="mail_cert">
                      {t("caddy_sites.tls_mail_cert", {
                        defaultValue: "复用邮件域证书",
                      })}
                    </SelectItem>
                    <SelectItem value="http_only">
                      {t("caddy_sites.tls_http_only", {
                        defaultValue: "仅 HTTP（不启用 HTTPS）",
                      })}
                    </SelectItem>
                  </SelectContent>
                </Select>
              </div>
            </div>

            {tlsMode === "certificate" && (
              <div className="space-y-1">
                <label className="text-sm font-medium">
                  {t("caddy_sites.select_cert", { defaultValue: "选择证书" })}
                </label>
                <Select
                  value={certificateId || "__none__"}
                  onValueChange={(value) =>
                    setCertificateId(value === "__none__" ? "" : value)
                  }
                >
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="__none__">
                      {t("common.select", { defaultValue: "请选择..." })}
                    </SelectItem>
                    {certs.map((c) => (
                      <SelectItem key={c.id} value={String(c.id)}>
                        {c.primary_domain} ({c.usage} / {c.status})
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>
            )}

            {mode === "static" ? (
              <div className="flex flex-wrap gap-6 rounded-md border p-3 text-sm">
                <label className="flex items-center gap-2">
                  <Checkbox
                    checked={spaFallback}
                    onCheckedChange={(v) => setSpaFallback(Boolean(v))}
                  />
                  {t("caddy_sites.spa_fallback", {
                    defaultValue: "SPA 单页路由回退 (/index.html)",
                  })}
                </label>
                <label className="flex items-center gap-2">
                  <Checkbox
                    checked={staticBrowse}
                    onCheckedChange={(v) => setStaticBrowse(Boolean(v))}
                  />
                  {t("caddy_sites.static_browse", {
                    defaultValue: "允许目录浏览 (browse)",
                  })}
                </label>
              </div>
            ) : (
              <div className="space-y-3 rounded-md border p-3">
                <div className="space-y-1">
                  <label className="text-sm font-medium">
                    {t("caddy_sites.upstream_url", {
                      defaultValue: "上游地址 (Upstream URL)",
                    })}
                  </label>
                  <Input
                    value={upstreamUrl}
                    onChange={(e) => setUpstreamUrl(e.target.value)}
                    placeholder={t("caddy_sites.upstream_url_ph")}
                  />
                </div>
                <div className="flex flex-wrap gap-6 text-sm">
                  <label className="flex items-center gap-2">
                    <Checkbox
                      checked={preserveHost}
                      onCheckedChange={(v) => setPreserveHost(Boolean(v))}
                    />
                    {t("caddy_sites.preserve_host", {
                      defaultValue: "重写 Host 头为上游地址",
                    })}
                  </label>
                  <label className="flex items-center gap-2">
                    <Checkbox
                      checked={insecureSkipVerify}
                      onCheckedChange={(v) => setInsecureSkipVerify(Boolean(v))}
                    />
                    {t("caddy_sites.skip_tls_verify", {
                      defaultValue: "跳过上游自签证书校验",
                    })}
                  </label>
                </div>
              </div>
            )}

            <div className="space-y-2 rounded-md border p-3">
              <div className="flex items-center justify-between">
                <span className="text-sm font-medium">
                  {t("caddy_sites.extra_routes", {
                    defaultValue: "附加路径规则（如 /api/* 反代）",
                  })}
                </span>
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  onClick={addRoute}
                >
                  <Plus className="mr-1 h-3.5 w-3.5" />
                  {t("caddy_sites.add_route", { defaultValue: "添加规则" })}
                </Button>
              </div>
              {routes.map((rt, idx) => (
                <div
                  key={idx}
                  className="grid gap-2 md:grid-cols-12 items-center"
                >
                  <Input
                    className="md:col-span-3"
                    value={rt.path_pattern}
                    onChange={(e) =>
                      setRoutes((prev) =>
                        prev.map((x, i) =>
                          i === idx
                            ? { ...x, path_pattern: e.target.value }
                            : x,
                        ),
                      )
                    }
                    placeholder="/api/*"
                  />
                  <Select
                    value={rt.route_type}
                    onValueChange={(value) =>
                      setRoutes((prev) =>
                        prev.map((x, i) =>
                          i === idx
                            ? {
                                ...x,
                                route_type:
                                  value as CaddySiteRoute["route_type"],
                              }
                            : x,
                        ),
                      )
                    }
                  >
                    <SelectTrigger className="px-2 text-xs md:col-span-3">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="reverse_proxy">
                        reverse_proxy
                      </SelectItem>
                      <SelectItem value="static">static</SelectItem>
                      <SelectItem value="redirect">redirect</SelectItem>
                    </SelectContent>
                  </Select>
                  <Input
                    className="md:col-span-4"
                    value={rt.target}
                    onChange={(e) =>
                      setRoutes((prev) =>
                        prev.map((x, i) =>
                          i === idx ? { ...x, target: e.target.value } : x,
                        ),
                      )
                    }
                    placeholder="http://127.0.0.1:9000"
                  />
                  <label className="flex items-center gap-1 text-xs md:col-span-1">
                    <Checkbox
                      checked={rt.strip_prefix}
                      onCheckedChange={(v) =>
                        setRoutes((prev) =>
                          prev.map((x, i) =>
                            i === idx ? { ...x, strip_prefix: Boolean(v) } : x,
                          ),
                        )
                      }
                    />
                    {t("site_workbench.strip_prefix")}
                  </label>
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    className="md:col-span-1"
                    onClick={() =>
                      setRoutes((prev) => prev.filter((_, i) => i !== idx))
                    }
                  >
                    <Trash2 className="h-4 w-4 text-destructive" />
                  </Button>
                </div>
              ))}
            </div>

            <div className="space-y-1">
              <label className="text-sm font-medium">
                {t("caddy_sites.custom_directives", {
                  defaultValue:
                    "受控高级指令（可选，禁止 import / 越界 root / urMail 内部端口）",
                })}
              </label>
              <textarea
                className="min-h-20 w-full rounded-md border bg-background px-3 py-2 font-mono text-xs"
                value={customDirectives}
                onChange={(e) => setCustomDirectives(e.target.value)}
                placeholder={'header {\n  X-Frame-Options "SAMEORIGIN"\n}'}
              />
            </div>

            {previewOutput && (
              <div className="rounded-md border bg-muted/40 p-3 space-y-2">
                <div className="flex items-center gap-2 text-xs font-medium">
                  <CheckCircle2 className="h-4 w-4 text-emerald-600" />
                  {t("caddy_sites.preview_ok", {
                    defaultValue: "Caddy 配置渲染与语法校验通过",
                  })}
                </div>
                <pre className="max-h-40 overflow-auto text-xs font-mono">
                  {previewOutput.rendered}
                </pre>
              </div>
            )}

            <div className="flex justify-between pt-2">
              <Button type="button" variant="outline" onClick={handlePreview}>
                {t("caddy_sites.preview_validate", {
                  defaultValue: "试渲染与预校验",
                })}
              </Button>
              <div className="space-x-2">
                <Button
                  type="button"
                  variant="outline"
                  onClick={async () => {
                    const saved = await saveSite();
                    if (saved) setStep(2);
                  }}
                  disabled={saving || !domain.trim()}
                >
                  {t("caddy_sites.save_next", {
                    defaultValue: "保存并配置 DNS",
                  })}
                </Button>
                <Button
                  type="button"
                  onClick={async () => {
                    const saved = await saveSite();
                    if (saved && !hasStaticTarget) onOpenChange(false);
                    else if (saved && hasStaticTarget) setStep(3);
                  }}
                  disabled={saving || !domain.trim()}
                >
                  {saving
                    ? t("common.saving", { defaultValue: "保存中..." })
                    : t("common.save", { defaultValue: "保存" })}
                </Button>
              </div>
            </div>
          </div>
        )}

        {step === 2 && (
          <div className="space-y-4">
            <div className="grid gap-3 md:grid-cols-2">
              <div className="space-y-1">
                <label className="text-sm font-medium">
                  {t("caddy_sites.dns_record_type", {
                    defaultValue: "DNS 记录类型",
                  })}
                </label>
                <Select
                  value={dnsRecordType}
                  onValueChange={(value) =>
                    setDnsRecordType(value as "a_aaaa" | "cname")
                  }
                >
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="a_aaaa">
                      {t("caddy_sites.dns_a_aaaa")}
                    </SelectItem>
                    <SelectItem value="cname">
                      {t("caddy_sites.dns_cname")}
                    </SelectItem>
                  </SelectContent>
                </Select>
              </div>
              <div className="flex items-end pb-2">
                <label className="flex items-center gap-2 text-sm">
                  <Checkbox
                    checked={cloudflareProxied}
                    disabled={dnsProbe ? !dnsProbe.proxy_allowed : false}
                    onCheckedChange={(v) => setCloudflareProxied(Boolean(v))}
                  />
                  {t("caddy_sites.cloudflare_proxy", {
                    defaultValue:
                      "开启 Cloudflare 代理（橙云，仅网站类记录可选）",
                  })}
                </label>
              </div>
            </div>

            {dnsProbe && !dnsProbe.proxy_allowed && (
              <div className="rounded-md border border-amber-500/40 bg-amber-500/10 px-3 py-2 text-xs text-amber-800 dark:text-amber-300">
                {t("caddy_sites.mail_proxy_forbidden_note", {
                  defaultValue:
                    "检测到邮件相关主机名：邮件类记录严禁开启 Cloudflare 代理，已锁定为直连。",
                })}
              </div>
            )}

            {cloudflareProxied && (
              <div className="rounded-md border border-amber-500/40 bg-amber-500/10 px-3 py-2 text-xs text-amber-800 dark:text-amber-300">
                {t("caddy_sites.proxy_dns01_tip", {
                  defaultValue:
                    "已开启 Cloudflare 代理：建议在「证书与 ACME」中为该域名使用 DNS-01 签发证书，避免代理干扰 HTTP-01。",
                })}
              </div>
            )}

            <div className="flex items-center gap-2">
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => void handleProbeDNS()}
              >
                <Globe className="mr-1.5 h-4 w-4" />
                {t("caddy_sites.probe_dns", {
                  defaultValue: "匹配平台 DNS 凭证与预览 Diff",
                })}
              </Button>
              {siteId && (
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  onClick={handleCheckDNS}
                >
                  <RefreshCw className="mr-1.5 h-4 w-4" />
                  {t("caddy_sites.check_dns", { defaultValue: "立即检测生效" })}
                </Button>
              )}
            </div>

            {dnsProbe && (
              <div className="rounded-md border p-3 space-y-2 text-xs">
                <div>
                  {dnsProbe.matched_credential ? (
                    <Badge variant="default">
                      {t("caddy_sites.dns_matched_cred", {
                        name: dnsProbe.matched_credential.name,
                      })}{" "}
                      ({dnsProbe.matched_credential.provider} /{" "}
                      {dnsProbe.matched_credential.zone_name})
                    </Badge>
                  ) : (
                    <Badge variant="secondary">
                      {t("caddy_sites.dns_unmatched_cred")}
                    </Badge>
                  )}
                </div>
                <div className="space-y-1 font-mono">
                  {(dnsProbe.desired_records ?? []).map((r, i) => (
                    <div key={i}>
                      {r.type} {r.name} → {r.value}{" "}
                      {r.proxied ? "(Proxied)" : "(DNS Only)"}
                    </div>
                  ))}
                </div>
              </div>
            )}

            {dnsCheckResult && (
              <div className="rounded-md border bg-muted/40 px-3 py-2 text-xs font-mono">
                {dnsCheckResult}
              </div>
            )}

            <div className="flex justify-end gap-2 pt-2">
              {dnsProbe?.matched_credential && (
                <Button type="button" onClick={handleSyncDNS} disabled={saving}>
                  {t("caddy_sites.sync_dns_btn", {
                    defaultValue: "保存并一键同步 DNS",
                  })}
                </Button>
              )}
              {hasStaticTarget && siteId && (
                <Button
                  type="button"
                  variant="outline"
                  onClick={() => setStep(3)}
                >
                  {t("caddy_sites.next_files", {
                    defaultValue: "下一步：静态文件",
                  })}
                </Button>
              )}
            </div>
          </div>
        )}

        {step === 3 && siteId && (
          <div className="space-y-4">
            <div className="rounded-md border bg-muted/40 p-3 text-xs space-y-1">
              <div className="font-medium">
                {t("caddy_sites.host_path_hint", {
                  defaultValue: "宿主机同步目录（支持 SSH / rsync 直接部署）：",
                })}
              </div>
              <code className="block font-mono">
                ${"{URMAIL_DATA_ROOT:-./data}"}/sites/{siteKey}
              </code>
            </div>

            <div className="flex items-center gap-3">
              <label className="inline-flex cursor-pointer items-center gap-2 rounded-md border bg-background px-4 py-2 text-sm font-medium hover:bg-muted">
                <Upload className="h-4 w-4" />
                {uploadingZip
                  ? t("caddy_sites.uploading_zip", {
                      defaultValue: "部署中...",
                    })
                  : t("caddy_sites.upload_zip", {
                      defaultValue: "上传 .zip 一键原子部署",
                    })}
                <input
                  type="file"
                  accept=".zip,application/zip"
                  className="hidden"
                  disabled={uploadingZip}
                  onChange={(e) => {
                    const f = e.target.files?.[0];
                    if (f) void handleZipUpload(f);
                    e.target.value = "";
                  }}
                />
              </label>
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={handleClearFiles}
              >
                <Trash2 className="mr-1.5 h-4 w-4 text-destructive" />
                {t("caddy_sites.clear_files", { defaultValue: "清空站点文件" })}
              </Button>
            </div>

            {siteFiles && (
              <div className="rounded-md border p-3 space-y-2">
                <div className="flex items-center justify-between text-xs text-muted-foreground">
                  <span className="flex items-center gap-1.5 font-medium text-foreground">
                    <FolderOpen className="h-4 w-4" />
                    {t("caddy_sites.files_summary", {
                      defaultValue: `共 ${siteFiles.file_count} 个文件，总大小 ${(siteFiles.total_bytes / 1024).toFixed(1)} KB`,
                    })}
                  </span>
                </div>
                <div className="max-h-48 overflow-auto font-mono text-xs space-y-0.5">
                  {(siteFiles.files ?? []).length === 0 ? (
                    <div className="text-muted-foreground">
                      {t("caddy_sites.dir_empty")}
                    </div>
                  ) : (
                    (siteFiles.files ?? []).map((f) => (
                      <div key={f.path} className="flex justify-between">
                        <span>{f.path}</span>
                        <span className="text-muted-foreground">
                          {f.size} B
                        </span>
                      </div>
                    ))
                  )}
                </div>
              </div>
            )}
          </div>
        )}
      </DialogContent>
    </Dialog>
  );
}
