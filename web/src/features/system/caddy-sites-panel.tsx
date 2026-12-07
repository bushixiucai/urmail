import { useCallback, useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router-dom";
import {
  ExternalLink,
  FolderOpen,
  Globe,
  Plus,
  RefreshCw,
  Search,
  Settings,
  Shield,
  Trash2,
} from "lucide-react";
import { request } from "@/lib/api/client";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Dialog,
  DialogContent,
  DialogFooter,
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
import { Switch } from "@/components/ui/switch";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import {
  checkCaddySiteDNS,
  deleteCaddySite,
  listCaddySites,
  toggleCaddySite,
  type CaddySite,
} from "./caddy-acme-api";
import { CaddySiteWizard } from "./caddy-site-wizard";
import { certDaysRemaining } from "./site-form-helpers";

export function CaddySitesPanel() {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const errorMessage = useApiErrorMessage();

  const [sites, setSites] = useState<CaddySite[]>([]);
  const [searchQuery, setSearchQuery] = useState("");
  const [debouncedQuery, setDebouncedQuery] = useState("");
  const [modeFilter, setModeFilter] = useState<
    "all" | "static" | "reverse_proxy"
  >("all");
  const [statusFilter, setStatusFilter] = useState<
    "all" | "enabled" | "disabled"
  >("all");
  const [errorText, setErrorText] = useState<string | null>(null);
  const [wizardOpen, setWizardOpen] = useState(false);

  const [deleteTarget, setDeleteTarget] = useState<CaddySite | null>(null);
  const [cleanupDNS, setCleanupDNS] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [checkingId, setCheckingId] = useState<number | null>(null);
  const [togglingId, setTogglingId] = useState<number | null>(null);

  useEffect(() => {
    const timer = window.setTimeout(() => {
      setDebouncedQuery(searchQuery.trim());
    }, 250);
    return () => window.clearTimeout(timer);
  }, [searchQuery]);

  const loadSites = useCallback(async () => {
    try {
      const resp = debouncedQuery
        ? await request<{ sites: CaddySite[] }>(
            `/api/v1/system/caddy-sites?q=${encodeURIComponent(debouncedQuery)}`,
          )
        : await listCaddySites();
      setSites(resp.sites ?? []);
    } catch (err) {
      setErrorText(errorMessage(err));
    }
  }, [debouncedQuery, errorMessage]);

  useEffect(() => {
    void loadSites();
  }, [loadSites]);

  const filteredSites = useMemo(() => {
    return sites.filter((s) => {
      if (modeFilter !== "all" && s.mode !== modeFilter) return false;
      if (statusFilter === "enabled" && !s.enabled) return false;
      if (statusFilter === "disabled" && s.enabled) return false;
      return true;
    });
  }, [sites, modeFilter, statusFilter]);

  const handleToggle = async (site: CaddySite, enabled: boolean) => {
    setTogglingId(site.id);
    setErrorText(null);
    try {
      await toggleCaddySite(site.id, enabled);
      await loadSites();
    } catch (err) {
      setErrorText(errorMessage(err));
    } finally {
      setTogglingId(null);
    }
  };

  const handleCheckDNS = async (id: number) => {
    setCheckingId(id);
    setErrorText(null);
    try {
      await checkCaddySiteDNS(id);
      await loadSites();
    } catch (err) {
      setErrorText(errorMessage(err));
    } finally {
      setCheckingId(null);
    }
  };

  const handleDelete = async () => {
    if (!deleteTarget) return;
    setDeleting(true);
    setErrorText(null);
    try {
      await deleteCaddySite(deleteTarget.id, cleanupDNS);
      setDeleteTarget(null);
      setCleanupDNS(false);
      await loadSites();
    } catch (err) {
      setErrorText(errorMessage(err));
    } finally {
      setDeleting(false);
    }
  };

  const renderSSLBadge = (site: CaddySite) => {
    if (site.tls_mode === "http_only") {
      return (
        <Badge variant="secondary">
          {t("caddy_sites.ssl_http_only", { defaultValue: "未部署 HTTPS" })}
        </Badge>
      );
    }
    const days = certDaysRemaining(site.cert_not_after);
    if (days !== null) {
      return (
        <Badge
          variant={
            days <= 7 ? "destructive" : days <= 30 ? "secondary" : "default"
          }
        >
          {t("caddy_sites.ssl_days", {
            defaultValue: `剩余 ${days} 天`,
            days,
          })}
        </Badge>
      );
    }
    return (
      <Badge variant="outline">
        {site.tls_mode === "mail_cert"
          ? t("caddy_sites.tls_mail_cert", { defaultValue: "邮件域证书" })
          : t("caddy_sites.tls_acme_auto", { defaultValue: "ACME 自动" })}
      </Badge>
    );
  };

  const renderWAFBadge = (site: CaddySite) => {
    const mode = site.waf_config?.mode ?? "off";
    if (mode === "blocking") {
      return (
        <Badge variant="default" className="gap-1">
          <Shield className="h-3 w-3" />
          {t("caddy_sites.waf_blocking", { defaultValue: "拦截" })}
        </Badge>
      );
    }
    if (mode === "detection") {
      return (
        <Badge variant="secondary" className="gap-1">
          <Shield className="h-3 w-3" />
          {t("caddy_sites.waf_detection", { defaultValue: "观察" })}
        </Badge>
      );
    }
    return (
      <span className="text-xs text-muted-foreground">
        {t("caddy_sites.waf_off", { defaultValue: "关闭" })}
      </span>
    );
  };

  return (
    <div className="space-y-4">
      {errorText && (
        <div className="rounded-md border border-destructive/40 bg-destructive/10 px-4 py-2 text-sm text-destructive">
          {errorText}
        </div>
      )}

      <Card>
        <CardHeader className="flex flex-col gap-4 lg:flex-row lg:items-center lg:justify-between">
          <div>
            <CardTitle className="flex items-center gap-2 text-base">
              <Globe className="h-4 w-4" />
              {t("caddy_sites.title", {
                defaultValue: "Web 站点托管（复用系统 Caddy）",
              })}
            </CardTitle>
            <CardDescription>
              {t("caddy_sites.description", {
                defaultValue:
                  "直接复用占用 80/443 的系统 Caddy 托管静态网站、反向代理或混合路径站点，联动平台 DNS、SSL、文件管理与 WAF。",
              })}
            </CardDescription>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <div className="relative w-56">
              <Search className="pointer-events-none absolute left-2.5 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-foreground" />
              <Input
                value={searchQuery}
                onChange={(e) => setSearchQuery(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === "Enter") {
                    setDebouncedQuery(searchQuery.trim());
                  }
                }}
                placeholder={t("caddy_sites.search_placeholder", {
                  defaultValue: "搜索域名或备注...",
                })}
                className="h-9 pl-8"
              />
            </div>
            <Select
              value={modeFilter}
              onValueChange={(v) => setModeFilter(v as typeof modeFilter)}
            >
              <SelectTrigger className="h-9 w-28">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="all">
                  {t("caddy_sites.filter_all_modes", {
                    defaultValue: "全部模式",
                  })}
                </SelectItem>
                <SelectItem value="static">
                  {t("caddy_sites.mode_static", { defaultValue: "静态网站" })}
                </SelectItem>
                <SelectItem value="reverse_proxy">
                  {t("caddy_sites.mode_proxy", { defaultValue: "反向代理" })}
                </SelectItem>
              </SelectContent>
            </Select>
            <Select
              value={statusFilter}
              onValueChange={(v) => setStatusFilter(v as typeof statusFilter)}
            >
              <SelectTrigger className="h-9 w-28">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="all">
                  {t("caddy_sites.filter_all_status", {
                    defaultValue: "全部状态",
                  })}
                </SelectItem>
                <SelectItem value="enabled">
                  {t("caddy_sites.enabled", { defaultValue: "运行中" })}
                </SelectItem>
                <SelectItem value="disabled">
                  {t("caddy_sites.disabled", { defaultValue: "已停用" })}
                </SelectItem>
              </SelectContent>
            </Select>
            <Button size="sm" onClick={() => setWizardOpen(true)}>
              <Plus className="mr-1.5 h-4 w-4" />
              {t("caddy_sites.create_btn", { defaultValue: "新建站点" })}
            </Button>
          </div>
        </CardHeader>
        <CardContent>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>
                  {t("caddy_sites.col_domain", { defaultValue: "站点域名" })}
                </TableHead>
                <TableHead>
                  {t("caddy_sites.col_mode", { defaultValue: "模式" })}
                </TableHead>
                <TableHead>
                  {t("caddy_sites.col_ssl", { defaultValue: "SSL 证书" })}
                </TableHead>
                <TableHead>
                  {t("caddy_sites.col_dns", { defaultValue: "DNS / 代理" })}
                </TableHead>
                <TableHead>
                  {t("caddy_sites.col_waf", { defaultValue: "WAF" })}
                </TableHead>
                <TableHead>
                  {t("caddy_sites.col_status", { defaultValue: "运行状态" })}
                </TableHead>
                <TableHead className="text-right">
                  {t("common.actions", { defaultValue: "操作" })}
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {filteredSites.length === 0 ? (
                <TableRow>
                  <TableCell
                    colSpan={7}
                    className="py-8 text-center text-sm text-muted-foreground"
                  >
                    {debouncedQuery ||
                    modeFilter !== "all" ||
                    statusFilter !== "all"
                      ? t("caddy_sites.search_empty", {
                          defaultValue: "未找到匹配的站点。",
                        })
                      : t("caddy_sites.empty", {
                          defaultValue:
                            "暂无附加站点，点击右上角「新建站点」开始配置。",
                        })}
                  </TableCell>
                </TableRow>
              ) : (
                filteredSites.map((site) => {
                  const isMixed = site.routes && site.routes.length > 0;
                  const scheme =
                    site.tls_mode === "http_only" ? "http" : "https";
                  return (
                    <TableRow key={site.id}>
                      <TableCell>
                        <div className="flex items-center gap-1.5">
                          <button
                            type="button"
                            className="font-medium text-left hover:underline"
                            onClick={() =>
                              navigate(`/console/sites/${site.id}`)
                            }
                          >
                            {site.domain}
                          </button>
                          <a
                            href={`${scheme}://${site.domain}`}
                            target="_blank"
                            rel="noopener noreferrer"
                            className="text-muted-foreground hover:text-foreground"
                            title={`${scheme}://${site.domain}`}
                          >
                            <ExternalLink className="h-3.5 w-3.5" />
                          </a>
                          {site.site_group && (
                            <Badge variant="outline" className="text-[11px]">
                              {site.site_group}
                            </Badge>
                          )}
                        </div>
                        {(site.aliases?.length > 0 || site.remark) && (
                          <div className="text-xs text-muted-foreground">
                            {site.aliases?.length > 0
                              ? site.aliases.join(", ")
                              : ""}
                            {site.aliases?.length > 0 && site.remark
                              ? " · "
                              : ""}
                            {site.remark}
                          </div>
                        )}
                      </TableCell>
                      <TableCell>
                        <div className="flex items-center gap-1.5">
                          <Badge variant="outline">
                            {site.mode === "static"
                              ? t("caddy_sites.mode_static", {
                                  defaultValue: "静态网站",
                                })
                              : t("caddy_sites.mode_proxy", {
                                  defaultValue: "反向代理",
                                })}
                          </Badge>
                          {isMixed && (
                            <Badge variant="secondary">
                              +{site.routes.length}
                            </Badge>
                          )}
                        </div>
                      </TableCell>
                      <TableCell>{renderSSLBadge(site)}</TableCell>
                      <TableCell>
                        <div className="flex items-center gap-1.5">
                          <Badge
                            variant={
                              site.dns_health_status === "healthy"
                                ? "default"
                                : site.dns_health_status === "drifted"
                                  ? "destructive"
                                  : "secondary"
                            }
                          >
                            {t(`domain.health.${site.dns_health_status}`, {
                              defaultValue: site.dns_health_status,
                            })}
                          </Badge>
                          {site.cloudflare_proxied && (
                            <Badge variant="outline">CF Proxy</Badge>
                          )}
                        </div>
                      </TableCell>
                      <TableCell>{renderWAFBadge(site)}</TableCell>
                      <TableCell>
                        <div className="flex items-center gap-2">
                          <Switch
                            checked={site.enabled}
                            disabled={togglingId === site.id}
                            onCheckedChange={(v) => void handleToggle(site, v)}
                            aria-label={site.domain}
                          />
                          <span className="text-xs text-muted-foreground">
                            {site.enabled
                              ? t("caddy_sites.running", {
                                  defaultValue: "运行中",
                                })
                              : site.disabled_behavior === "maintenance"
                                ? t("caddy_sites.maintenance", {
                                    defaultValue: "维护 503",
                                  })
                                : t("caddy_sites.disabled", {
                                    defaultValue: "已下线",
                                  })}
                          </span>
                        </div>
                      </TableCell>
                      <TableCell className="text-right space-x-1">
                        <Button
                          variant="outline"
                          size="sm"
                          onClick={() => navigate(`/console/sites/${site.id}`)}
                        >
                          <Settings className="mr-1 h-3.5 w-3.5" />
                          {t("caddy_sites.manage_btn", {
                            defaultValue: "设置",
                          })}
                        </Button>
                        <Button
                          variant="ghost"
                          size="sm"
                          onClick={() =>
                            navigate(`/console/sites/${site.id}?tab=files`)
                          }
                          title={t("caddy_sites.files_btn", {
                            defaultValue: "文件管理",
                          })}
                        >
                          <FolderOpen className="h-4 w-4" />
                        </Button>
                        <Button
                          variant="ghost"
                          size="sm"
                          disabled={checkingId === site.id}
                          onClick={() => handleCheckDNS(site.id)}
                          title={t("caddy_sites.check_dns", {
                            defaultValue: "检测 DNS",
                          })}
                        >
                          <RefreshCw className="h-4 w-4" />
                        </Button>
                        <Button
                          variant="ghost"
                          size="sm"
                          onClick={() => {
                            setDeleteTarget(site);
                            setCleanupDNS(false);
                          }}
                          title={t("common.delete", { defaultValue: "删除" })}
                        >
                          <Trash2 className="h-4 w-4 text-destructive" />
                        </Button>
                      </TableCell>
                    </TableRow>
                  );
                })
              )}
            </TableBody>
          </Table>
        </CardContent>
      </Card>

      <CaddySiteWizard
        open={wizardOpen}
        onOpenChange={setWizardOpen}
        editing={null}
        onSaved={() => void loadSites()}
      />

      <Dialog
        open={Boolean(deleteTarget)}
        onOpenChange={(v) => !v && setDeleteTarget(null)}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>
              {t("caddy_sites.delete_title", {
                defaultValue: `删除站点 ${deleteTarget?.domain ?? ""}`,
              })}
            </DialogTitle>
          </DialogHeader>
          <div className="space-y-3 text-sm">
            <p className="text-muted-foreground">
              {t("caddy_sites.delete_desc", {
                defaultValue:
                  "将移除该站点配置及静态文件目录（不影响邮件服务与主控制台）。",
              })}
            </p>
            {deleteTarget?.platform_credential_id && (
              <label className="flex items-center gap-2">
                <Checkbox
                  checked={cleanupDNS}
                  onCheckedChange={(v) => setCleanupDNS(Boolean(v))}
                />
                {t("caddy_sites.delete_cleanup_dns", {
                  defaultValue:
                    "同步清理本站点指向当前服务器的 A/AAAA/CNAME 记录（绝不触碰 MX/TXT 邮件记录）",
                })}
              </label>
            )}
          </div>
          <DialogFooter>
            <Button variant="outline" onClick={() => setDeleteTarget(null)}>
              {t("common.cancel", { defaultValue: "取消" })}
            </Button>
            <Button
              variant="destructive"
              onClick={handleDelete}
              disabled={deleting}
            >
              {deleting
                ? t("common.deleting", { defaultValue: "删除中..." })
                : t("common.delete", { defaultValue: "确认删除" })}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
