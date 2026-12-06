import { useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { Edit3, Globe, Plus, RefreshCw, Search, Trash2 } from "lucide-react";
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
  type CaddySite,
} from "./caddy-acme-api";
import { CaddySiteWizard } from "./caddy-site-wizard";

export function CaddySitesPanel() {
  const { t } = useTranslation();
  const errorMessage = useApiErrorMessage();

  const [sites, setSites] = useState<CaddySite[]>([]);
  const [searchQuery, setSearchQuery] = useState("");
  const [debouncedQuery, setDebouncedQuery] = useState("");
  const [errorText, setErrorText] = useState<string | null>(null);
  const [wizardOpen, setWizardOpen] = useState(false);
  const [editing, setEditing] = useState<CaddySite | null>(null);

  const [deleteTarget, setDeleteTarget] = useState<CaddySite | null>(null);
  const [cleanupDNS, setCleanupDNS] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [checkingId, setCheckingId] = useState<number | null>(null);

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

  return (
    <div className="space-y-4">
      {errorText && (
        <div className="rounded-md border border-destructive/40 bg-destructive/10 px-4 py-2 text-sm text-destructive">
          {errorText}
        </div>
      )}

      <Card>
        <CardHeader className="flex flex-row items-center justify-between gap-4">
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
                  "直接复用占用 80/443 的系统 Caddy 托管静态网站、反向代理或混合路径站点，联动平台 DNS 与统一 ACME 证书。",
              })}
            </CardDescription>
          </div>
          <div className="flex items-center gap-2">
            <div className="relative w-60">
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
                  defaultValue: "搜索域名或别名...",
                })}
                className="h-9 pl-8"
              />
            </div>
            <Button
              size="sm"
              onClick={() => {
                setEditing(null);
                setWizardOpen(true);
              }}
            >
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
                  {t("caddy_sites.col_domain", { defaultValue: "域名" })}
                </TableHead>
                <TableHead>
                  {t("caddy_sites.col_mode", { defaultValue: "模式" })}
                </TableHead>
                <TableHead>
                  {t("caddy_sites.col_tls", { defaultValue: "TLS" })}
                </TableHead>
                <TableHead>
                  {t("caddy_sites.col_dns", { defaultValue: "DNS / 代理" })}
                </TableHead>
                <TableHead>
                  {t("caddy_sites.col_status", { defaultValue: "状态" })}
                </TableHead>
                <TableHead className="text-right">
                  {t("common.actions", { defaultValue: "操作" })}
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {sites.length === 0 ? (
                <TableRow>
                  <TableCell
                    colSpan={6}
                    className="text-center text-sm text-muted-foreground py-8"
                  >
                    {debouncedQuery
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
                sites.map((site) => {
                  const isMixed = site.routes && site.routes.length > 0;
                  return (
                    <TableRow key={site.id}>
                      <TableCell>
                        <div className="font-medium">{site.domain}</div>
                        {site.aliases && site.aliases.length > 0 && (
                          <div className="text-xs text-muted-foreground">
                            {site.aliases.join(", ")}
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
                              +{site.routes.length} 路由
                            </Badge>
                          )}
                        </div>
                      </TableCell>
                      <TableCell className="text-xs">{site.tls_mode}</TableCell>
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
                            {site.dns_health_status}
                          </Badge>
                          {site.cloudflare_proxied && (
                            <Badge variant="outline">CF Proxy</Badge>
                          )}
                        </div>
                      </TableCell>
                      <TableCell>
                        <Badge variant={site.enabled ? "default" : "secondary"}>
                          {site.enabled
                            ? t("caddy_sites.enabled", { defaultValue: "启用" })
                            : t("caddy_sites.disabled", {
                                defaultValue: "停用",
                              })}
                        </Badge>
                      </TableCell>
                      <TableCell className="text-right space-x-1">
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
                            setEditing(site);
                            setWizardOpen(true);
                          }}
                          title={t("common.edit", { defaultValue: "编辑" })}
                        >
                          <Edit3 className="h-4 w-4" />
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
        editing={editing}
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
