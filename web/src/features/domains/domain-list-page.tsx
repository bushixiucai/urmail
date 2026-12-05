import { useEffect, useState, useCallback, useRef } from "react";
import { Link, useNavigate } from "react-router-dom";
import { useTranslation } from "react-i18next";
import {
  AlertTriangle,
  ChevronRight,
  Globe,
  KeyRound,
  Plus,
  Power,
  Search,
  Trash2,
  Wrench,
} from "lucide-react";
import { useAuth, useOptionalAuth } from "@/app/auth-context";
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
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { AddDomainWizard } from "./add-domain-wizard";
import {
  deleteDomain,
  fetchDomains as fetchDomainsApi,
  updateDomain,
} from "./api";
import { PlatformDNSCredentialsDialog } from "./platform-dns-credentials-dialog";
import {
  domainLifecycleBadgeVariant,
  type DomainItem,
  type LifecycleState,
} from "./types";

const PAGE_SIZE = 10;

const LIFECYCLE_STATES: LifecycleState[] = [
  "pending_dns",
  "configuring",
  "ready",
  "attention",
  "disabled",
];

function resolveLifecycleState(d: DomainItem): LifecycleState {
  if (d.lifecycle_state) return d.lifecycle_state;
  if (d.status === "disabled") return "disabled";
  if (d.status === "active") return "ready";
  return "pending_dns";
}

export function DomainListPage() {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const { currentTenant } = useAuth();
  const auth = useOptionalAuth();
  const canManage = auth
    ? auth.hasPermission("domains:write")
    : currentTenant?.role === "owner" || currentTenant?.role === "admin";
  const canAddDomain =
    canManage && (auth ? auth.domainScope !== "selected" : true);

  const errorMessage = useApiErrorMessage();
  const domainFetch = useRef({ version: 0 });
  const [domains, setDomains] = useState<DomainItem[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [search, setSearch] = useState("");
  const [statusFilter, setStatusFilter] = useState<string>("all");
  const [page, setPage] = useState(1);
  const [wizardOpen, setWizardOpen] = useState(false);
  const [vaultOpen, setVaultOpen] = useState(false);
  const [deleteTarget, setDeleteTarget] = useState<DomainItem | null>(null);
  const [notice, setNotice] = useState<{
    variant: "error" | "info";
    message: string;
  } | null>(null);

  useEffect(() => {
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
    fetchDomainsApi()
      .then((list) => {
        if (version === domainFetch.current.version) {
          setDomains(list);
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

  const handleToggleStatus = async (domain: DomainItem) => {
    try {
      await updateDomain(domain.id, {
        status: domain.status === "disabled" ? "active" : "disabled",
      });
      fetchDomains();
    } catch (err: unknown) {
      setNotice({ variant: "error", message: errorMessage(err) });
    }
  };

  const handleDelete = async (domain: DomainItem) => {
    setDeleteTarget(null);
    try {
      await deleteDomain(domain.id);
      fetchDomains();
    } catch (err: unknown) {
      setNotice({
        variant: "error",
        message: `${t("page.domains.delete_failed")}: ${errorMessage(err)}`,
      });
    }
  };

  const filtered = domains.filter((d) => {
    const lifecycle = resolveLifecycleState(d);
    if (statusFilter !== "all" && lifecycle !== statusFilter) return false;
    if (search.trim()) {
      const q = search.trim().toLowerCase();
      const display = (d.display_fqdn || d.fqdn).toLowerCase();
      if (!display.includes(q) && !d.fqdn.toLowerCase().includes(q)) {
        return false;
      }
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
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 className="text-2xl font-bold tracking-tight">
            {t("page.domains.title")}
          </h2>
          <p className="text-sm text-muted-foreground">
            {t("page.domains.subtitle")}
          </p>
        </div>

        {canAddDomain && (
          <div className="flex flex-wrap items-center gap-2">
            <Button variant="outline" onClick={() => setVaultOpen(true)}>
              <KeyRound className="h-4 w-4 mr-1.5" />
              {t("dns.vault.title")}
            </Button>
            <Button onClick={() => setWizardOpen(true)}>
              <Plus className="h-4 w-4 mr-1.5" />
              {t("page.domains.add")}
            </Button>
          </div>
        )}
      </div>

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
                <SelectTrigger className="h-8 w-36 text-xs">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="all">
                    {t("filter.all_status", { defaultValue: "全部状态" })}
                  </SelectItem>
                  {LIFECYCLE_STATES.map((state) => (
                    <SelectItem key={state} value={state}>
                      {t(`domain.lifecycle.${state}`)}
                    </SelectItem>
                  ))}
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
              {pageItems.map((d) => {
                const lifecycle = resolveLifecycleState(d);
                const setupMode = d.dns_setup_mode ?? "manual";
                const health = d.dns_health_status;
                const showHealthAlert =
                  health === "warning" || health === "drifted";

                return (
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
                      <div className="min-w-0 space-y-1">
                        <div className="font-medium break-all group-hover:underline">
                          {d.display_fqdn || d.fqdn}
                        </div>
                        <div className="text-xs text-muted-foreground flex flex-wrap items-center gap-2">
                          <Badge
                            variant={domainLifecycleBadgeVariant(lifecycle)}
                          >
                            {t(`domain.lifecycle.${lifecycle}`)}
                          </Badge>
                          <Badge variant="outline">
                            {t(`domain.setup_mode.${setupMode}`)}
                          </Badge>
                          {showHealthAlert && (
                            <span
                              className={
                                health === "drifted"
                                  ? "inline-flex items-center gap-1 text-destructive font-medium"
                                  : "inline-flex items-center gap-1 text-amber-600 dark:text-amber-400 font-medium"
                              }
                            >
                              <AlertTriangle className="h-3.5 w-3.5" />
                              {t(`domain.health.${health}`)}
                            </span>
                          )}
                        </div>
                      </div>
                    </Link>

                    <div className="flex max-w-full flex-wrap items-center gap-2 lg:shrink-0">
                      {lifecycle === "pending_dns" && (
                        <Button
                          size="sm"
                          variant="default"
                          onClick={() => navigate(`/domains/${d.id}`)}
                        >
                          {t("page.domains.continue_setup", {
                            defaultValue: "继续配置",
                          })}
                          <ChevronRight className="h-3.5 w-3.5 ml-1" />
                        </Button>
                      )}
                      {lifecycle === "attention" && (
                        <Button
                          size="sm"
                          variant="destructive"
                          onClick={() => navigate(`/domains/${d.id}?tab=dns`)}
                        >
                          <Wrench className="h-3.5 w-3.5 mr-1" />
                          {t("page.domains.fix_dns", {
                            defaultValue: "修复 DNS",
                          })}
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
                );
              })}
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

      <AddDomainWizard
        open={wizardOpen}
        onOpenChange={setWizardOpen}
        onSuccess={(d: DomainItem) => {
          fetchDomains();
          navigate(`/domains/${d.id}`);
        }}
      />

      <PlatformDNSCredentialsDialog
        open={vaultOpen}
        onOpenChange={setVaultOpen}
      />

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
