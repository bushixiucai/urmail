import { useState } from "react";
import { Link, useNavigate } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { type ColumnDef } from "@tanstack/react-table";
import { useTranslation } from "react-i18next";
import {
  AlertTriangle,
  ChevronRight,
  Globe,
  KeyRound,
  MoreHorizontal,
  Plus,
  Power,
  Trash2,
  Wrench,
} from "lucide-react";
import { useOptionalAuth } from "@/app/auth-context";
import { request } from "@/lib/api/client";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { formatH23DateTime } from "@/lib/format-h23";
import { consoleQueryKeys } from "@/lib/query/keys";
import {
  DataTable,
  FilterBar,
  InlineAlert,
  PageHeader,
} from "@/components/console";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { ConfirmDialog } from "@/components/ui/notice-dialog";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { toast } from "@/components/ui/toast";
import { AddDomainWizard } from "./add-domain-wizard";
import { PlatformDNSCredentialsDialog } from "./platform-dns-credentials-dialog";
import { deleteDomain, updateDomain } from "./api";
import {
  domainLifecycleBadgeVariant,
  type DomainItem,
  type LifecycleState,
} from "./types";

const PAGE_SIZE = 20;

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

interface DomainListResponse {
  domains: DomainItem[];
  total?: number;
  page?: number;
  page_size?: number;
}

export function DomainListPage() {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const auth = useOptionalAuth();
  const canManage = auth ? auth.hasPermission("domains:write") : true;
  const canAddDomain =
    canManage && (auth ? auth.domainScope !== "selected" : true);

  const errorMessage = useApiErrorMessage();
  const [search, setSearch] = useState("");
  const [statusFilter, setStatusFilter] = useState<string>("all");
  const [page, setPage] = useState(1);
  const [wizardOpen, setWizardOpen] = useState(false);
  const [vaultOpen, setVaultOpen] = useState(false);
  const [deleteTarget, setDeleteTarget] = useState<DomainItem | null>(null);

  const queryParams = {
    q: search || undefined,
    lifecycle: statusFilter !== "all" ? statusFilter : undefined,
    page,
    page_size: PAGE_SIZE,
  };

  const { data, isLoading, isFetching, error, refetch } = useQuery({
    queryKey: consoleQueryKeys.domains(queryParams),
    queryFn: ({ signal }) => {
      const qs = new URLSearchParams();
      if (search) qs.set("q", search);
      if (statusFilter !== "all") qs.set("lifecycle", statusFilter);
      qs.set("page", String(page));
      qs.set("page_size", String(PAGE_SIZE));
      return request<DomainListResponse>(`/api/v1/domains?${qs.toString()}`, {
        signal,
      });
    },
  });

  const toggleMutation = useMutation({
    mutationFn: (domain: DomainItem) =>
      updateDomain(domain.id, {
        status: domain.status === "disabled" ? "active" : "disabled",
      }),
    onSuccess: () => {
      toast.success(t("page.settings.saved", { defaultValue: "已更新" }));
      void queryClient.invalidateQueries({ queryKey: ["console", "domains"] });
      void queryClient.invalidateQueries({
        queryKey: consoleQueryKeys.overview,
      });
    },
    onError: (err) => toast.error(errorMessage(err)),
  });

  const deleteMutation = useMutation({
    mutationFn: (domain: DomainItem) => deleteDomain(domain.id),
    onSuccess: () => {
      setDeleteTarget(null);
      toast.success(t("page.domains.deleted", { defaultValue: "域名已删除" }));
      void queryClient.invalidateQueries({ queryKey: ["console", "domains"] });
      void queryClient.invalidateQueries({
        queryKey: consoleQueryKeys.overview,
      });
    },
    onError: (err) => {
      setDeleteTarget(null);
      toast.error(`${t("page.domains.delete_failed")}: ${errorMessage(err)}`);
    },
  });

  const columns: ColumnDef<DomainItem, unknown>[] = [
    {
      id: "fqdn",
      header: t("page.domains.bound", { defaultValue: "域名" }),
      cell: ({ row }) => {
        const d = row.original;
        const health = d.dns_health_status;
        const showHealthAlert = health === "warning" || health === "drifted";
        return (
          <div className="min-w-0 space-y-1">
            <Link
              to={`/console/domains/${d.id}`}
              className="font-medium text-foreground hover:underline inline-flex items-center gap-2 break-all"
            >
              <Globe className="h-4 w-4 text-muted-foreground shrink-0" />
              <span>{d.display_fqdn || d.fqdn}</span>
            </Link>
            {showHealthAlert && (
              <div className="text-xs text-[var(--um-warning-text)] flex items-center gap-1">
                <AlertTriangle className="h-3 w-3 shrink-0" />
                <span>{t(`domain.health.${health}`)}</span>
              </div>
            )}
          </div>
        );
      },
    },
    {
      id: "lifecycle",
      header: t("page.dashboard.status", { defaultValue: "状态" }),
      cell: ({ row }) => {
        const lifecycle = resolveLifecycleState(row.original);
        return (
          <Badge variant={domainLifecycleBadgeVariant(lifecycle)}>
            {t(`domain.lifecycle.${lifecycle}`)}
          </Badge>
        );
      },
    },
    {
      id: "setup_mode",
      header: t("page.domains.setup_mode_col", { defaultValue: "接入方式" }),
      cell: ({ row }) => {
        const setupMode = row.original.dns_setup_mode ?? "manual";
        return (
          <Badge variant="outline">{t(`domain.setup_mode.${setupMode}`)}</Badge>
        );
      },
    },
    {
      id: "created_at",
      header: t("common.created_at", { defaultValue: "创建时间" }),
      cell: ({ row }) => (
        <span className="text-xs text-muted-foreground tabular-nums">
          {formatH23DateTime(row.original.created_at)}
        </span>
      ),
    },
    {
      id: "actions",
      header: () => (
        <span className="sr-only">
          {t("common.actions", { defaultValue: "操作" })}
        </span>
      ),
      cell: ({ row }) => {
        const d = row.original;
        const lifecycle = resolveLifecycleState(d);
        const canToggle =
          canManage && (d.status === "active" || d.status === "disabled");
        return (
          <div className="flex items-center justify-end gap-1.5">
            {lifecycle === "pending_dns" ? (
              <Button
                size="sm"
                variant="default"
                onClick={() => navigate(`/console/domains/${d.id}`)}
              >
                {t("page.domains.continue_setup", { defaultValue: "继续配置" })}
                <ChevronRight className="h-3.5 w-3.5 ml-1" />
              </Button>
            ) : lifecycle === "attention" ? (
              <Button
                size="sm"
                variant="destructive"
                onClick={() => navigate(`/console/domains/${d.id}?tab=dns`)}
              >
                <Wrench className="h-3.5 w-3.5 mr-1" />
                {t("page.domains.fix_dns", { defaultValue: "修复 DNS" })}
              </Button>
            ) : (
              <Button
                size="sm"
                variant="outline"
                onClick={() => navigate(`/console/domains/${d.id}`)}
              >
                {t("page.domains.manage", { defaultValue: "管理" })}
              </Button>
            )}
            {canManage && (
              <DropdownMenu>
                <DropdownMenuTrigger asChild>
                  <Button
                    size="sm"
                    variant="ghost"
                    className="h-8 w-8 p-0"
                    aria-label={t("common.actions", { defaultValue: "操作" })}
                  >
                    <MoreHorizontal className="h-4 w-4" />
                  </Button>
                </DropdownMenuTrigger>
                <DropdownMenuContent align="end">
                  {canToggle && (
                    <>
                      <DropdownMenuItem
                        disabled={toggleMutation.isPending}
                        onSelect={() => toggleMutation.mutate(d)}
                      >
                        <Power className="h-3.5 w-3.5" />
                        {d.status === "active"
                          ? t("page.domains.disable")
                          : t("page.domains.enable")}
                      </DropdownMenuItem>
                      <DropdownMenuSeparator />
                    </>
                  )}
                  <DropdownMenuItem
                    className="text-destructive focus:text-destructive"
                    onSelect={() => setDeleteTarget(d)}
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                    {t("action.delete")}
                  </DropdownMenuItem>
                </DropdownMenuContent>
              </DropdownMenu>
            )}
          </div>
        );
      },
    },
  ];

  const domains = data?.domains ?? [];
  const total = data?.total ?? domains.length;

  return (
    <div className="space-y-6">
      <PageHeader
        title={t("page.domains.title")}
        description={t("page.domains.subtitle")}
        actions={
          canAddDomain ? (
            <>
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => setVaultOpen(true)}
              >
                <KeyRound className="h-4 w-4 mr-1.5" />
                {t("dns.vault.title")}
              </Button>
              <Button size="sm" onClick={() => setWizardOpen(true)}>
                <Plus className="h-4 w-4 mr-1.5" />
                {t("page.domains.add")}
              </Button>
            </>
          ) : undefined
        }
      />

      <FilterBar
        search={search}
        onSearchChange={(val) => {
          setSearch(val);
          setPage(1);
        }}
        searchPlaceholder={t("action.search", { defaultValue: "搜索域名..." })}
        hasActiveFilters={Boolean(search || statusFilter !== "all")}
        onReset={() => {
          setSearch("");
          setStatusFilter("all");
          setPage(1);
        }}
        onRefresh={() => void refetch()}
        refreshing={isFetching}
        filters={
          <Select
            value={statusFilter}
            onValueChange={(v) => {
              setStatusFilter(v);
              setPage(1);
            }}
          >
            <SelectTrigger className="h-9 w-40 text-xs">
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
        }
      />

      {error && (
        <InlineAlert
          variant="destructive"
          message={errorMessage(error)}
          action={
            <Button size="sm" variant="outline" onClick={() => void refetch()}>
              {t("action.retry")}
            </Button>
          }
        />
      )}

      <DataTable
        columns={columns}
        data={domains}
        getRowId={(d) => String(d.id)}
        loading={isLoading}
        emptyIcon={<Globe className="h-5 w-5" />}
        emptyTitle={t("page.domains.empty")}
        pagination={{
          page,
          pageSize: PAGE_SIZE,
          total,
          onPageChange: setPage,
        }}
      />

      <AddDomainWizard
        open={wizardOpen}
        onOpenChange={setWizardOpen}
        onSuccess={(d: DomainItem) => {
          void queryClient.invalidateQueries({
            queryKey: ["console", "domains"],
          });
          navigate(`/console/domains/${d.id}`);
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
          deleteTarget
            ? deleteMutation.mutateAsync(deleteTarget)
            : Promise.resolve()
        }
      />
    </div>
  );
}
