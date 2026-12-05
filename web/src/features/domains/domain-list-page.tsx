import { useEffect, useState, useCallback, useRef, FormEvent } from "react";
import { Link, useNavigate } from "react-router-dom";
import { useTranslation } from "react-i18next";
import {
  Globe,
  Plus,
  Trash2,
  CheckCircle,
  Copy,
  Check,
  Power,
  Search,
  ChevronRight,
} from "lucide-react";
import { useAuth, useOptionalAuth } from "@/app/auth-context";
import { request } from "@/lib/api/client";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { EmptyState } from "@/components/ui/empty-state";
import { Input } from "@/components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import { ConfirmDialog, NoticeDialog } from "@/components/ui/notice-dialog";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import {
  domainStatusBadgeVariant,
  saveDomainGuidance,
  type DNSGuidance,
  type DomainItem,
} from "./domain-detail-page";

const PAGE_SIZE = 10;

export function DomainListPage() {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const { currentTenant } = useAuth();
  const auth = useOptionalAuth();
  const canManage = auth
    ? auth.hasPermission("domains:write")
    : currentTenant?.role === "owner" || currentTenant?.role === "admin";
  const canAddDomain = canManage && (auth ? auth.domainScope !== "selected" : true);
  const [mode, setMode] = useState("delegated");
  const errorMessage = useApiErrorMessage();
  const domainFetch = useRef({ version: 0 });
  const [domains, setDomains] = useState<DomainItem[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [search, setSearch] = useState("");
  const [statusFilter, setStatusFilter] = useState<string>("all");
  const [page, setPage] = useState(1);
  const [newFqdn, setNewFqdn] = useState("");
  const [dnsGuidance, setDnsGuidance] = useState<DNSGuidance | null>(null);
  const [copiedKey, setCopiedKey] = useState<string | null>(null);
  const [isAdding, setIsAdding] = useState(false);
  const [deleteTarget, setDeleteTarget] = useState<DomainItem | null>(null);
  const [notice, setNotice] = useState<{
    variant: "error" | "info";
    message: string;
  } | null>(null);

  useEffect(() => {
    setDnsGuidance(null);
    setDomains([]);
    setPage(1);
  }, [currentTenant?.id]);

  const fetchDomains = useCallback(() => {
    if (!currentTenant?.id) {
      setDomains([]);
      setLoading(false);
      return;
    }
    const version = ++domainFetch.current.version;
    setLoading(true);
    setLoadError(null);
    request<{ domains: DomainItem[] }>("/api/v1/domains")
      .then((res) => {
        if (version === domainFetch.current.version) {
          setDomains(res.domains || []);
        }
      })
      .catch((err: unknown) => {
        if (version === domainFetch.current.version) {
          setLoadError(errorMessage(err));
        }
      })
      .finally(() => {
        if (version === domainFetch.current.version) {
          setLoading(false);
        }
      });
  }, [currentTenant?.id, errorMessage]);

  useEffect(() => {
    const counter = domainFetch.current;
    fetchDomains();
    return () => {
      counter.version++;
    };
  }, [fetchDomains]);

  const handleAddDomain = async (e: FormEvent) => {
    e.preventDefault();
    if (!newFqdn.trim()) return;
    setIsAdding(true);

    try {
      const res = await request<{
        domain: DomainItem;
        dns_guidance: DNSGuidance;
      }>("/api/v1/domains", {
        method: "POST",
        body: { fqdn: newFqdn.trim(), mode },
      });
      setNewFqdn("");
      setDnsGuidance(res.dns_guidance);
      if (res.domain?.id && res.dns_guidance) {
        saveDomainGuidance(currentTenant?.id, res.domain.id, res.dns_guidance);
      }
      fetchDomains();
    } catch (err: unknown) {
      setNotice({
        variant: "error",
        message: `${t("page.domains.add_failed")}: ${errorMessage(err)}`,
      });
    } finally {
      setIsAdding(false);
    }
  };

  const handleVerify = async (domain: DomainItem) => {
    try {
      await request("/api/v1/domains/" + domain.id + "/verify", {
        method: "POST",
      });
      fetchDomains();
      setNotice({
        variant: "info",
        message: t("page.domains.verify_success"),
      });
    } catch (err: unknown) {
      setNotice({
        variant: "error",
        message: t("page.domains.verify_failed") + ": " + errorMessage(err),
      });
    }
  };

  const handleToggleStatus = async (domain: DomainItem) => {
    try {
      await request("/api/v1/domains/" + domain.id, {
        method: "PATCH",
        body: { status: domain.status === "disabled" ? "active" : "disabled" },
      });
      fetchDomains();
    } catch (err: unknown) {
      setNotice({ variant: "error", message: errorMessage(err) });
    }
  };

  const handleDelete = async (domain: DomainItem) => {
    setDeleteTarget(null);
    try {
      await request(`/api/v1/domains/${domain.id}`, { method: "DELETE" });
      fetchDomains();
    } catch (err: unknown) {
      setNotice({
        variant: "error",
        message: `${t("page.domains.delete_failed")}: ${errorMessage(err)}`,
      });
    }
  };

  const copyToClipboard = (text: string, key: string) => {
    void navigator.clipboard.writeText(text);
    setCopiedKey(key);
    setTimeout(() => setCopiedKey(null), 2000);
  };

  const filtered = domains.filter((d) => {
    if (statusFilter !== "all" && d.status !== statusFilter) return false;
    if (search.trim()) {
      const q = search.trim().toLowerCase();
      if (!d.fqdn.toLowerCase().includes(q)) return false;
    }
    return true;
  });

  const totalPages = Math.max(1, Math.ceil(filtered.length / PAGE_SIZE));
  const safePage = Math.min(page, totalPages);
  const pageItems = filtered.slice(
    (safePage - 1) * PAGE_SIZE,
    safePage * PAGE_SIZE,
  );

  return (
    <div className="space-y-6">
      <div className="flex items-center justify-between">
        <div>
          <h2 className="text-2xl font-bold tracking-tight">
            {t("page.domains.title")}
          </h2>
          <p className="text-sm text-muted-foreground">
            {t("page.domains.subtitle")}
          </p>
        </div>
      </div>

      {/* Add Domain Form */}
      {canAddDomain && (
        <Card>
          <CardHeader>
            <CardTitle className="text-base">
              {t("page.domains.add_title")}
            </CardTitle>
            <CardDescription>{t("page.domains.add_desc")}</CardDescription>
          </CardHeader>
          <CardContent>
            <form
              onSubmit={handleAddDomain}
              className="flex flex-wrap gap-3 max-w-xl"
            >
              <Input
                placeholder="example.com"
                value={newFqdn}
                onChange={(e) => setNewFqdn(e.target.value)}
                required
                className="flex-1 min-w-[200px]"
              />
              <Select value={mode} onValueChange={setMode}>
                <SelectTrigger className="w-40" aria-label={t("page.dns.mode")}>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="delegated">
                    {t("page.dns.delegated")}
                  </SelectItem>
                  <SelectItem value="managed">{t("page.dns.managed")}</SelectItem>
                </SelectContent>
              </Select>
              <Button type="submit" disabled={isAdding}>
                <Plus className="h-4 w-4 mr-1" />
                {isAdding ? t("page.domains.adding") : t("page.domains.add")}
              </Button>
            </form>
          </CardContent>
        </Card>
      )}

      {/* DNS Guidance Box (if present) */}
      {dnsGuidance && (
        <Card className="border-primary/20 bg-primary/5">
          <CardHeader>
            <div className="flex max-w-full flex-wrap items-center gap-2 lg:shrink-0">
              <CheckCircle className="h-5 w-5 text-emerald-500" />
              <CardTitle className="text-base">
                {t("page.domains.dns_title")}
              </CardTitle>
            </div>
            <CardDescription>{t("page.domains.dns_desc")}</CardDescription>
          </CardHeader>
          <CardContent className="space-y-3 font-mono text-xs">
            <div className="p-3 bg-card border rounded flex items-center justify-between">
              <div>
                <span className="font-bold text-foreground">MX: </span>
                <span>{dnsGuidance.mx}</span>
              </div>
              <Button
                size="sm"
                variant="ghost"
                onClick={() => copyToClipboard(dnsGuidance.mx, "mx")}
              >
                {copiedKey === "mx" ? (
                  <Check className="h-3 w-3" />
                ) : (
                  <Copy className="h-3 w-3" />
                )}
              </Button>
            </div>

            <div className="p-3 bg-card border rounded flex items-center justify-between">
              <div>
                <span className="font-bold text-foreground">SPF (TXT @): </span>
                <span>{dnsGuidance.spf}</span>
              </div>
              <Button
                size="sm"
                variant="ghost"
                onClick={() => copyToClipboard(dnsGuidance.spf, "spf")}
              >
                {copiedKey === "spf" ? (
                  <Check className="h-3 w-3" />
                ) : (
                  <Copy className="h-3 w-3" />
                )}
              </Button>
            </div>

            {dnsGuidance.dkim && (
              <div className="p-3 bg-card border rounded flex items-center justify-between">
                <div className="overflow-hidden">
                  <span className="font-bold text-foreground">
                    DKIM (TXT mail._domainkey):{" "}
                  </span>
                  <span className="truncate block max-w-xl">
                    {dnsGuidance.dkim}
                  </span>
                </div>
                <Button
                  size="sm"
                  variant="ghost"
                  onClick={() => copyToClipboard(dnsGuidance.dkim!, "dkim")}
                >
                  {copiedKey === "dkim" ? (
                    <Check className="h-3 w-3" />
                  ) : (
                    <Copy className="h-3 w-3" />
                  )}
                </Button>
              </div>
            )}

            {dnsGuidance.verification_name &&
              dnsGuidance.verification_value && (
                <div className="p-3 bg-card border rounded flex items-center justify-between">
                  <div className="overflow-hidden">
                    <span className="font-bold text-foreground">
                      {t("page.domains.verification_txt")}:{" "}
                    </span>
                    <span className="break-all">
                      {dnsGuidance.verification_name} ={" "}
                      {dnsGuidance.verification_value}
                    </span>
                  </div>
                  <Button
                    size="sm"
                    variant="ghost"
                    onClick={() =>
                      copyToClipboard(
                        dnsGuidance.verification_value!,
                        "verification",
                      )
                    }
                  >
                    {copiedKey === "verification" ? (
                      <Check className="h-3 w-3" />
                    ) : (
                      <Copy className="h-3 w-3" />
                    )}
                  </Button>
                </div>
              )}
          </CardContent>
        </Card>
      )}

      {/* Domain List */}
      <Card>
        <CardHeader className="space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <CardTitle className="text-base">
              {t("page.domains.bound")}
            </CardTitle>
            <div className="flex flex-wrap items-center gap-2">
              <div className="relative">
                <Search className="h-3.5 w-3.5 text-muted-foreground absolute left-2.5 top-2.5" />
                <Input
                  placeholder={t("action.search", {
                    defaultValue: "搜索域名...",
                  })}
                  value={search}
                  onChange={(e) => {
                    setSearch(e.target.value);
                    setPage(1);
                  }}
                  className="h-8 pl-8 w-48 text-xs"
                />
              </div>
              <Select
                value={statusFilter}
                onValueChange={(v) => {
                  setStatusFilter(v);
                  setPage(1);
                }}
              >
                <SelectTrigger className="h-8 w-32 text-xs">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="all">
                    {t("filter.all_status", { defaultValue: "全部状态" })}
                  </SelectItem>
                  <SelectItem value="active">{t("status.active")}</SelectItem>
                  <SelectItem value="pending">{t("status.pending")}</SelectItem>
                  <SelectItem value="disabled">
                    {t("status.disabled")}
                  </SelectItem>
                </SelectContent>
              </Select>
            </div>
          </div>
        </CardHeader>
        <CardContent className="space-y-3">
          {loadError && (
            <div
              role="alert"
              className="rounded-md border border-destructive/30 bg-destructive/10 p-3 text-sm text-destructive flex items-center justify-between gap-2"
            >
              <span>{loadError}</span>
              <Button size="sm" variant="outline" onClick={fetchDomains}>
                {t("action.retry")}
              </Button>
            </div>
          )}

          {loading ? (
            <div className="space-y-2">
              <Skeleton className="h-16 w-full" />
              <Skeleton className="h-16 w-full" />
            </div>
          ) : pageItems.length === 0 ? (
            <EmptyState
              icon={<Globe className="h-6 w-6" />}
              title={t("page.domains.empty")}
            />
          ) : (
            <div className="border rounded-md divide-y">
              {pageItems.map((d) => (
                <div
                  key={d.id}
                  data-testid={`domain-row-${d.id}`}
                  className="p-4 flex flex-col items-start gap-3 lg:flex-row lg:items-center lg:justify-between hover:bg-muted/30 transition-colors"
                >
                  <Link
                    to={`/domains/${d.id}`}
                    className="flex min-w-0 max-w-full items-center gap-3 flex-1 group"
                  >
                    <Globe className="h-5 w-5 text-muted-foreground shrink-0" />
                    <div className="min-w-0">
                      <div className="font-medium break-all group-hover:underline">
                        {d.fqdn}
                      </div>
                      <p className="text-xs text-muted-foreground">
                        {t(
                          `page.dns.provision.${d.provisioning_state ?? "unknown"}`,
                        )}
                      </p>
                      <div className="text-xs text-muted-foreground flex flex-wrap items-center gap-2 mt-1">
                        <Badge variant={domainStatusBadgeVariant(d.status)}>
                          {t(`status.${d.status}`)}
                        </Badge>
                        <span>
                          {t("page.domains.mode")}: {t(`status.${d.mode}`)}
                        </span>
                      </div>
                    </div>
                  </Link>

                  <div className="flex max-w-full flex-wrap items-center gap-2 lg:shrink-0">
                    {d.status !== "active" && (
                      <Button
                        size="sm"
                        variant="outline"
                        onClick={() => void handleVerify(d)}
                      >
                        <CheckCircle className="h-3.5 w-3.5 mr-1" />
                        {t("page.domains.verify")}
                      </Button>
                    )}
                    <Button
                      size="sm"
                      variant="outline"
                      onClick={() => navigate(`/domains/${d.id}`)}
                    >
                      {t("page.domains.manage", { defaultValue: "管理" })}
                      <ChevronRight className="h-3.5 w-3.5 ml-1" />
                    </Button>
                    {canManage &&
                      (d.status === "active" || d.status === "disabled") && (
                        <Button
                          size="sm"
                          variant="outline"
                          onClick={() => void handleToggleStatus(d)}
                        >
                          <Power className="h-3.5 w-3.5 mr-1" />
                          {d.status === "active"
                            ? t("page.domains.disable")
                            : t("page.domains.enable")}
                        </Button>
                      )}
                    {canManage && (
                      <Button
                        size="sm"
                        variant="ghost"
                        aria-label={t("action.delete")}
                        className="text-destructive hover:bg-destructive/10"
                        onClick={() => setDeleteTarget(d)}
                      >
                        <Trash2 className="h-4 w-4" />
                      </Button>
                    )}
                  </div>
                </div>
              ))}
            </div>
          )}

          {totalPages > 1 && (
            <div className="flex items-center justify-between pt-2 text-xs text-muted-foreground">
              <span>
                {safePage} / {totalPages} ({filtered.length})
              </span>
              <div className="flex gap-2">
                <Button
                  size="sm"
                  variant="outline"
                  disabled={safePage <= 1}
                  onClick={() => setPage((p) => Math.max(1, p - 1))}
                >
                  {t("pagination.prev", { defaultValue: "上一页" })}
                </Button>
                <Button
                  size="sm"
                  variant="outline"
                  disabled={safePage >= totalPages}
                  onClick={() => setPage((p) => Math.min(totalPages, p + 1))}
                >
                  {t("pagination.next", { defaultValue: "下一页" })}
                </Button>
              </div>
            </div>
          )}
        </CardContent>
      </Card>

      <ConfirmDialog
        open={deleteTarget !== null}
        onOpenChange={(open) => !open && setDeleteTarget(null)}
        title={t("page.domains.delete_confirm_title")}
        description={t("page.domains.delete_confirm")}
        confirmLabel={t("action.delete")}
        destructive
        onConfirm={() =>
          deleteTarget ? handleDelete(deleteTarget) : Promise.resolve()
        }
      />

      <NoticeDialog
        open={notice !== null}
        onOpenChange={(open) => !open && setNotice(null)}
        message={notice?.message ?? ""}
        variant={notice?.variant}
      />
    </div>
  );
}
