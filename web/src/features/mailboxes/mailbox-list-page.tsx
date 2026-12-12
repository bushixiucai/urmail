import { useEffect, useState, type FormEvent } from "react";
import { useSearchParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { type ColumnDef, type RowSelectionState } from "@tanstack/react-table";
import { useTranslation } from "react-i18next";
import {
  HardDrive,
  KeyRound,
  ListChecks,
  Mail,
  MoreHorizontal,
  Plus,
  Power,
  Trash2,
} from "lucide-react";
import { useOptionalAuth } from "@/app/auth-context";
import { useOptionalConsoleDomain } from "@/app/console-context";
import { request } from "@/lib/api/client";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { formatQuotaBytes } from "@/lib/format-bytes";
import { validNewPassword } from "@/lib/password-policy";
import { consoleQueryKeys } from "@/lib/query/keys";
import {
  DataTable,
  FilterBar,
  InlineAlert,
  PageHeader,
} from "@/components/console";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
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

interface MailboxItem {
  id: number;
  domain_id: number;
  local_part: string;
  address: string;
  display_name?: { String: string; Valid: boolean } | string | null;
  quota_bytes: number;
  status: string;
}

interface DomainItem {
  id: number;
  fqdn: string;
}

interface MailboxListResponse {
  mailboxes: MailboxItem[];
  total?: number;
  page?: number;
  page_size?: number;
}

const MB_BYTES = 1024 * 1024;
const GB_BYTES = 1024 * 1024 * 1024;
const PAGE_SIZE = 20;

function resolveDisplayName(dn: MailboxItem["display_name"]): string {
  if (!dn) return "";
  if (typeof dn === "string") return dn;
  return dn.Valid ? dn.String : "";
}

export function MailboxListPage() {
  const { t } = useTranslation();
  const [searchParams, setSearchParams] = useSearchParams();
  const queryClient = useQueryClient();
  const auth = useOptionalAuth();
  const consoleDomain = useOptionalConsoleDomain();
  const canWrite = auth ? auth.hasPermission("mailboxes:write") : true;
  const errorMessage = useApiErrorMessage();

  const [search, setSearch] = useState(() => searchParams.get("q") ?? "");
  const [domainFilter, setDomainFilter] = useState<string>(() =>
    consoleDomain?.selectedDomainId
      ? String(consoleDomain.selectedDomainId)
      : "all",
  );
  const [statusFilter, setStatusFilter] = useState<string>("all");
  const [page, setPage] = useState(1);
  const [batchMode, setBatchMode] = useState(false);
  const [rowSelection, setRowSelection] = useState<RowSelectionState>({});

  const toggleBatchMode = () => {
    if (batchMode) {
      setRowSelection({});
      setBatchMode(false);
    } else {
      setBatchMode(true);
    }
  };

  // Create dialog state
  const [createOpen, setCreateOpen] = useState(false);
  const [selectedDomainId, setSelectedDomainId] = useState<string>(() =>
    consoleDomain?.selectedDomainId
      ? String(consoleDomain.selectedDomainId)
      : "",
  );

  useEffect(() => {
    const nextFilter = consoleDomain?.selectedDomainId
      ? String(consoleDomain.selectedDomainId)
      : "all";
    setDomainFilter(nextFilter);
    setPage(1);
    setSelectedDomainId(
      consoleDomain?.selectedDomainId
        ? String(consoleDomain.selectedDomainId)
        : "",
    );
  }, [consoleDomain?.selectedDomainId]);
  const [localPart, setLocalPart] = useState("");
  const [displayName, setDisplayName] = useState("");
  const [password, setPassword] = useState("");

  // Password reset dialog
  const [resetTarget, setResetTarget] = useState<MailboxItem | null>(null);
  const [newPassword, setNewPassword] = useState("");

  // Quota edit dialog (single or batch)
  const [quotaTarget, setQuotaTarget] = useState<MailboxItem | null>(null);
  const [batchQuotaIds, setBatchQuotaIds] = useState<number[] | null>(null);
  const [quotaUnlimited, setQuotaUnlimited] = useState(false);
  const [quotaAmount, setQuotaAmount] = useState("");
  const [quotaUnit, setQuotaUnit] = useState<"MB" | "GB">("GB");

  // Delete confirm (single or batch)
  const [deleteTarget, setDeleteTarget] = useState<MailboxItem | null>(null);
  const [batchDeleteIds, setBatchDeleteIds] = useState<number[] | null>(null);

  const queryParams = {
    q: search || undefined,
    domain_id: domainFilter !== "all" ? domainFilter : undefined,
    status: statusFilter !== "all" ? statusFilter : undefined,
    page,
    page_size: PAGE_SIZE,
  };

  const { data: domainsData } = useQuery({
    queryKey: consoleQueryKeys.domains({ page_size: 100 }),
    queryFn: ({ signal }) =>
      request<{ domains: DomainItem[] }>("/api/v1/domains?page_size=100", {
        signal,
      }),
  });
  const domains = domainsData?.domains ?? [];

  const { data, isLoading, isFetching, error, refetch } = useQuery({
    queryKey: consoleQueryKeys.mailboxes(queryParams),
    queryFn: ({ signal }) => {
      const qs = new URLSearchParams();
      if (search) qs.set("q", search);
      if (domainFilter !== "all") qs.set("domain_id", domainFilter);
      if (statusFilter !== "all") qs.set("status", statusFilter);
      qs.set("page", String(page));
      qs.set("page_size", String(PAGE_SIZE));
      return request<MailboxListResponse>(
        `/api/v1/mailboxes?${qs.toString()}`,
        {
          signal,
        },
      );
    },
  });

  const invalidateAll = () => {
    void queryClient.invalidateQueries({ queryKey: ["console", "mailboxes"] });
    void queryClient.invalidateQueries({ queryKey: consoleQueryKeys.overview });
  };

  const createMutation = useMutation({
    mutationFn: (payload: {
      domain_id: number;
      local_part: string;
      password: string;
      display_name: string;
    }) => request("/api/v1/mailboxes", { method: "POST", body: payload }),
    onSuccess: () => {
      setCreateOpen(false);
      setLocalPart("");
      setPassword("");
      setDisplayName("");
      toast.success(
        t("page.mailboxes.created", { defaultValue: "邮箱创建成功" }),
      );
      invalidateAll();
    },
    onError: (err) =>
      toast.error(`${t("page.mailboxes.create_failed")}: ${errorMessage(err)}`),
  });

  const toggleMutation = useMutation({
    mutationFn: (m: MailboxItem) =>
      request(`/api/v1/mailboxes/${m.id}`, {
        method: "PATCH",
        body: { status: m.status === "active" ? "disabled" : "active" },
      }),
    onSuccess: () => {
      toast.success(t("page.settings.saved", { defaultValue: "已更新" }));
      invalidateAll();
    },
    onError: (err) => toast.error(errorMessage(err)),
  });

  const resetPasswordMutation = useMutation({
    mutationFn: (args: { id: number; password: string }) =>
      request(`/api/v1/mailboxes/${args.id}/password`, {
        method: "POST",
        body: { password: args.password },
      }),
    onSuccess: () => {
      setResetTarget(null);
      setNewPassword("");
      toast.success(t("page.mailboxes.reset_success"));
    },
    onError: (err) =>
      toast.error(`${t("page.mailboxes.reset_failed")}: ${errorMessage(err)}`),
  });

  const quotaMutation = useMutation({
    mutationFn: (args: { id: number; quota_bytes: number }) =>
      request(`/api/v1/mailboxes/${args.id}/quota`, {
        method: "POST",
        body: { quota_bytes: args.quota_bytes },
      }),
    onSuccess: () => {
      setQuotaTarget(null);
      setQuotaAmount("");
      toast.success(t("page.settings.saved", { defaultValue: "已更新" }));
      invalidateAll();
    },
    onError: (err) => toast.error(errorMessage(err)),
  });

  const deleteMutation = useMutation({
    mutationFn: (m: MailboxItem) =>
      request(`/api/v1/mailboxes/${m.id}`, { method: "DELETE" }),
    onSuccess: () => {
      setDeleteTarget(null);
      toast.success(
        t("page.mailboxes.deleted", { defaultValue: "邮箱已删除" }),
      );
      invalidateAll();
    },
    onError: (err) => {
      setDeleteTarget(null);
      toast.error(`${t("page.mailboxes.delete_failed")}: ${errorMessage(err)}`);
    },
  });

  const batchMutation = useMutation({
    mutationFn: (payload: {
      action: "enable" | "disable" | "set_quota" | "delete";
      ids: number[];
      quota_bytes?: number;
    }) =>
      request<{ affected: number; skipped_ids: number[] }>(
        "/api/v1/mailboxes/batch",
        {
          method: "POST",
          body: payload,
        },
      ),
    onSuccess: (res) => {
      setRowSelection({});
      setBatchMode(false);
      setBatchQuotaIds(null);
      setBatchDeleteIds(null);
      toast.success(
        t("console.batch.done", {
          count: res.affected,
          defaultValue: `已批量处理 ${res.affected} 项`,
        }),
      );
      invalidateAll();
    },
    onError: (err) => toast.error(errorMessage(err)),
  });

  const openCreateModal = () => {
    setSelectedDomainId(
      (prev) => prev || (domains.length > 0 ? String(domains[0].id) : ""),
    );
    setLocalPart("");
    setDisplayName("");
    setPassword("");
    setCreateOpen(true);
  };

  const openQuotaDialog = (m: MailboxItem) => {
    setBatchQuotaIds(null);
    setQuotaTarget(m);
    if (m.quota_bytes === -1) {
      setQuotaUnlimited(true);
      setQuotaAmount("");
      setQuotaUnit("GB");
    } else if (m.quota_bytes === 0) {
      setQuotaUnlimited(false);
      setQuotaAmount("0");
      setQuotaUnit("MB");
    } else if (m.quota_bytes >= GB_BYTES && m.quota_bytes % GB_BYTES === 0) {
      setQuotaUnlimited(false);
      setQuotaAmount(String(m.quota_bytes / GB_BYTES));
      setQuotaUnit("GB");
    } else {
      setQuotaUnlimited(false);
      setQuotaAmount(
        String(Math.round((m.quota_bytes / MB_BYTES) * 100) / 100),
      );
      setQuotaUnit("MB");
    }
  };

  const handleCreate = (e: FormEvent) => {
    e.preventDefault();
    const domId = Number(selectedDomainId || domains[0]?.id);
    if (!domId || !localPart.trim() || !password) return;
    if (!validNewPassword(password)) {
      toast.error(t("error.PASSWORD_POLICY_INVALID"));
      return;
    }
    createMutation.mutate({
      domain_id: domId,
      local_part: localPart.trim(),
      password,
      display_name: displayName.trim(),
    });
  };

  const handleResetPassword = (e: FormEvent) => {
    e.preventDefault();
    if (!resetTarget || !newPassword) return;
    if (!validNewPassword(newPassword)) {
      toast.error(t("error.PASSWORD_POLICY_INVALID"));
      return;
    }
    resetPasswordMutation.mutate({ id: resetTarget.id, password: newPassword });
  };

  const handleQuotaSubmit = (e: FormEvent) => {
    e.preventDefault();
    let bytes = 0;
    if (quotaUnlimited) {
      bytes = -1;
    } else {
      const value = Number(quotaAmount);
      if (!Number.isFinite(value) || value < 0) return;
      bytes =
        value === 0
          ? 0
          : Math.floor(value * (quotaUnit === "GB" ? GB_BYTES : MB_BYTES));
    }
    if (batchQuotaIds && batchQuotaIds.length > 0) {
      batchMutation.mutate({
        action: "set_quota",
        ids: batchQuotaIds,
        quota_bytes: bytes,
      });
      return;
    }
    if (quotaTarget) {
      quotaMutation.mutate({ id: quotaTarget.id, quota_bytes: bytes });
    }
  };

  const columns: ColumnDef<MailboxItem, unknown>[] = [
    {
      id: "address",
      header: t("page.mailboxes.field_address", { defaultValue: "邮箱地址" }),
      cell: ({ row }) => {
        const m = row.original;
        const dn = resolveDisplayName(m.display_name);
        return (
          <div className="min-w-0">
            <div className="font-medium text-foreground break-all">
              {m.address}
            </div>
            {dn && (
              <div className="text-xs text-muted-foreground truncate">{dn}</div>
            )}
          </div>
        );
      },
    },
    {
      id: "status",
      header: t("page.dashboard.status", { defaultValue: "状态" }),
      cell: ({ row }) => {
        const m = row.original;
        return (
          <Badge variant={m.status === "active" ? "success" : "secondary"}>
            {t(`status.${m.status}`)}
          </Badge>
        );
      },
    },
    {
      id: "quota",
      header: t("page.mailboxes.quota"),
      cell: ({ row }) => (
        <span className="text-sm tabular-nums text-muted-foreground">
          {formatQuotaBytes(row.original.quota_bytes, t)}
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
        if (!canWrite) return null;
        const m = row.original;
        return (
          <div className="flex items-center justify-end gap-1.5">
            <Button
              size="sm"
              variant="outline"
              onClick={() => {
                setResetTarget(m);
                setNewPassword("");
              }}
            >
              <KeyRound className="h-3.5 w-3.5 mr-1" />
              {t("page.mailboxes.change_password")}
            </Button>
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
                <DropdownMenuItem onSelect={() => openQuotaDialog(m)}>
                  <HardDrive className="h-3.5 w-3.5" />
                  {t("page.mailboxes.quota")}
                </DropdownMenuItem>
                <DropdownMenuItem
                  disabled={toggleMutation.isPending}
                  onSelect={() => toggleMutation.mutate(m)}
                >
                  <Power className="h-3.5 w-3.5" />
                  {m.status === "active"
                    ? t("page.mailboxes.disable")
                    : t("page.mailboxes.enable")}
                </DropdownMenuItem>
                <DropdownMenuSeparator />
                <DropdownMenuItem
                  className="text-destructive focus:text-destructive"
                  onSelect={() => setDeleteTarget(m)}
                >
                  <Trash2 className="h-3.5 w-3.5" />
                  {t("action.delete")}
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          </div>
        );
      },
    },
  ];

  const mailboxes = data?.mailboxes ?? [];
  const total = data?.total ?? mailboxes.length;

  return (
    <div className="space-y-6">
      <PageHeader
        title={t("page.mailboxes.title")}
        description={t("page.mailboxes.subtitle")}
        actions={
          canWrite ? (
            <Button
              size="sm"
              disabled={domains.length === 0}
              onClick={openCreateModal}
            >
              <Plus className="h-4 w-4 mr-1.5" />
              {t("page.mailboxes.create")}
            </Button>
          ) : undefined
        }
      />

      {domains.length === 0 && !isLoading && (
        <InlineAlert
          variant="info"
          message={t("page.mailboxes.create_desc_no_domain")}
        />
      )}

      <FilterBar
        search={search}
        onSearchChange={(val) => {
          setSearch(val);
          setPage(1);
          if (searchParams.has("q")) {
            setSearchParams({}, { replace: true });
          }
        }}
        searchPlaceholder={t("action.search", { defaultValue: "搜索邮箱..." })}
        hasActiveFilters={Boolean(
          search || domainFilter !== "all" || statusFilter !== "all",
        )}
        onReset={() => {
          setSearch("");
          setDomainFilter("all");
          setStatusFilter("all");
          setPage(1);
        }}
        onRefresh={() => void refetch()}
        refreshing={isFetching}
        actions={
          canWrite ? (
            <Button
              type="button"
              variant={batchMode ? "secondary" : "outline"}
              size="sm"
              className="h-9 shrink-0"
              onClick={toggleBatchMode}
            >
              <ListChecks className="h-3.5 w-3.5 mr-1.5" />
              {batchMode
                ? t("console.batch.exit", { defaultValue: "退出批量" })
                : t("console.batch.enter", { defaultValue: "批量选择" })}
            </Button>
          ) : undefined
        }
        filters={
          <>
            {domains.length > 1 && (
              <Select
                value={domainFilter}
                onValueChange={(v) => {
                  setDomainFilter(v);
                  setPage(1);
                }}
              >
                <SelectTrigger className="h-9 w-40 text-xs">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="all">
                    {t("filter.all_domains", { defaultValue: "全部域名" })}
                  </SelectItem>
                  {domains.map((d) => (
                    <SelectItem key={d.id} value={String(d.id)}>
                      @{d.fqdn}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            )}
            <Select
              value={statusFilter}
              onValueChange={(v) => {
                setStatusFilter(v);
                setPage(1);
              }}
            >
              <SelectTrigger className="h-9 w-32 text-xs">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="all">
                  {t("filter.all_status", { defaultValue: "全部状态" })}
                </SelectItem>
                <SelectItem value="active">{t("status.active")}</SelectItem>
                <SelectItem value="disabled">{t("status.disabled")}</SelectItem>
              </SelectContent>
            </Select>
          </>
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
        data={mailboxes}
        getRowId={(m) => String(m.id)}
        loading={isLoading}
        emptyIcon={<Mail className="h-5 w-5" />}
        emptyTitle={t("page.mailboxes.empty")}
        enableRowSelection={canWrite && batchMode}
        rowSelection={rowSelection}
        onRowSelectionChange={setRowSelection}
        bulkActions={(selected) => {
          const ids = selected.map((m) => m.id);
          return (
            <>
              <Button
                size="sm"
                variant="outline"
                disabled={batchMutation.isPending}
                onClick={() => batchMutation.mutate({ action: "enable", ids })}
              >
                {t("page.mailboxes.enable")}
              </Button>
              <Button
                size="sm"
                variant="outline"
                disabled={batchMutation.isPending}
                onClick={() => batchMutation.mutate({ action: "disable", ids })}
              >
                {t("page.mailboxes.disable")}
              </Button>
              <Button
                size="sm"
                variant="outline"
                disabled={batchMutation.isPending}
                onClick={() => {
                  setQuotaTarget(null);
                  setBatchQuotaIds(ids);
                  setQuotaUnlimited(false);
                  setQuotaAmount("5");
                  setQuotaUnit("GB");
                }}
              >
                {t("page.mailboxes.quota")}
              </Button>
              <Button
                size="sm"
                variant="destructive"
                disabled={batchMutation.isPending}
                onClick={() => setBatchDeleteIds(ids)}
              >
                {t("action.delete")}
              </Button>
            </>
          );
        }}
        pagination={{
          page,
          pageSize: PAGE_SIZE,
          total,
          onPageChange: setPage,
        }}
      />

      {/* Create Mailbox Dialog */}
      <Dialog open={createOpen} onOpenChange={setCreateOpen}>
        <DialogContent className="max-w-md">
          <DialogHeader>
            <DialogTitle>{t("page.mailboxes.create_title")}</DialogTitle>
            <DialogDescription>
              {t("page.mailboxes.create_desc")}
            </DialogDescription>
          </DialogHeader>
          <form onSubmit={handleCreate} className="space-y-4">
            <div className="space-y-1.5">
              <label className="text-xs font-medium text-muted-foreground">
                {t("page.mailboxes.field_domain")}
              </label>
              <Select
                value={selectedDomainId || String(domains[0]?.id ?? "")}
                onValueChange={setSelectedDomainId}
              >
                <SelectTrigger>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {domains.map((d) => (
                    <SelectItem key={d.id} value={String(d.id)}>
                      @{d.fqdn}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
            <div className="space-y-1.5">
              <label className="text-xs font-medium text-muted-foreground">
                {t("page.mailboxes.field_local_part")}
              </label>
              <Input
                placeholder="alice"
                value={localPart}
                onChange={(e) => setLocalPart(e.target.value)}
                required
              />
            </div>
            <div className="space-y-1.5">
              <label className="text-xs font-medium text-muted-foreground">
                {t("page.mailboxes.field_display_name", {
                  defaultValue: "显示名称",
                })}
              </label>
              <Input
                placeholder="Alice"
                value={displayName}
                onChange={(e) => setDisplayName(e.target.value)}
              />
            </div>
            <div className="space-y-1.5">
              <label className="text-xs font-medium text-muted-foreground">
                {t("page.mailboxes.field_password")}
              </label>
              <Input
                type="password"
                minLength={12}
                maxLength={256}
                placeholder={t("page.mailboxes.password_hint")}
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                required
              />
            </div>
            <DialogFooter className="gap-2">
              <Button
                type="button"
                variant="outline"
                onClick={() => setCreateOpen(false)}
              >
                {t("action.cancel")}
              </Button>
              <Button type="submit" disabled={createMutation.isPending}>
                {createMutation.isPending
                  ? t("page.mailboxes.creating")
                  : t("page.mailboxes.create")}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* Password Reset Dialog */}
      <Dialog
        open={resetTarget !== null}
        onOpenChange={(open) => !open && setResetTarget(null)}
      >
        <DialogContent className="max-w-sm">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              <KeyRound className="h-4 w-4" />
              {t("page.mailboxes.change_password")}
            </DialogTitle>
            <DialogDescription>{resetTarget?.address}</DialogDescription>
          </DialogHeader>
          <form onSubmit={handleResetPassword} className="space-y-4">
            <Input
              type="password"
              minLength={12}
              maxLength={256}
              placeholder={t("page.mailboxes.new_password_placeholder")}
              value={newPassword}
              onChange={(e) => setNewPassword(e.target.value)}
              required
              autoFocus
            />
            <DialogFooter className="gap-2">
              <Button
                type="button"
                variant="outline"
                onClick={() => setResetTarget(null)}
              >
                {t("action.cancel")}
              </Button>
              <Button type="submit" disabled={resetPasswordMutation.isPending}>
                {t("page.mailboxes.confirm_reset")}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* Quota Edit Dialog (Single or Batch) */}
      <Dialog
        open={quotaTarget !== null || batchQuotaIds !== null}
        onOpenChange={(open) => {
          if (!open) {
            setQuotaTarget(null);
            setBatchQuotaIds(null);
          }
        }}
      >
        <DialogContent className="max-w-sm">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              <HardDrive className="h-4 w-4" />
              {t("page.mailboxes.quota")}
            </DialogTitle>
            <DialogDescription>
              {batchQuotaIds
                ? t("console.table.selected_count", {
                    count: batchQuotaIds.length,
                    defaultValue: `已选 ${batchQuotaIds.length} 个邮箱`,
                  })
                : quotaTarget?.address}
            </DialogDescription>
          </DialogHeader>
          <form onSubmit={handleQuotaSubmit} className="space-y-4">
            <div className="flex items-center gap-2">
              <Checkbox
                id="quota-unlimited"
                checked={quotaUnlimited}
                onCheckedChange={(checked) =>
                  setQuotaUnlimited(checked === true)
                }
              />
              <label
                htmlFor="quota-unlimited"
                className="text-sm font-medium cursor-pointer"
              >
                {t("page.mailboxes.unlimited")}
              </label>
            </div>
            {!quotaUnlimited && (
              <div className="flex gap-2">
                <Input
                  type="number"
                  min="0"
                  step="any"
                  placeholder="0"
                  className="tabular-nums"
                  value={quotaAmount}
                  onChange={(e) => setQuotaAmount(e.target.value)}
                  required
                />
                <Select
                  value={quotaUnit}
                  onValueChange={(v: "MB" | "GB") => setQuotaUnit(v)}
                >
                  <SelectTrigger className="w-24">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="MB">MB</SelectItem>
                    <SelectItem value="GB">GB</SelectItem>
                  </SelectContent>
                </Select>
              </div>
            )}
            <p className="text-xs text-muted-foreground">
              {t("page.mailboxes.quota_inherit_hint", {
                defaultValue: "输入 0 表示继承平台默认配额。",
              })}
            </p>
            <DialogFooter className="gap-2">
              <Button
                type="button"
                variant="outline"
                onClick={() => {
                  setQuotaTarget(null);
                  setBatchQuotaIds(null);
                }}
              >
                {t("action.cancel")}
              </Button>
              <Button
                type="submit"
                disabled={quotaMutation.isPending || batchMutation.isPending}
              >
                {t("page.mailboxes.confirm_quota")}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      <ConfirmDialog
        open={deleteTarget !== null}
        onOpenChange={(open) => !open && setDeleteTarget(null)}
        title={t("page.mailboxes.delete_confirm_title")}
        description={t("page.mailboxes.delete_confirm")}
        confirmLabel={t("action.delete")}
        destructive
        onConfirm={() =>
          deleteTarget
            ? deleteMutation.mutateAsync(deleteTarget).then(() => undefined)
            : Promise.resolve()
        }
      />

      <ConfirmDialog
        open={batchDeleteIds !== null}
        onOpenChange={(open) => !open && setBatchDeleteIds(null)}
        title={t("page.mailboxes.delete_confirm_title")}
        description={t("console.batch.delete_confirm", {
          count: batchDeleteIds?.length ?? 0,
          defaultValue: `确定删除选中的 ${batchDeleteIds?.length ?? 0} 个邮箱吗？处于法律保留中的邮箱将被跳过。`,
        })}
        confirmLabel={t("action.delete")}
        destructive
        onConfirm={() =>
          batchDeleteIds
            ? batchMutation
                .mutateAsync({ action: "delete", ids: batchDeleteIds })
                .then(() => undefined)
            : Promise.resolve()
        }
      />
    </div>
  );
}
