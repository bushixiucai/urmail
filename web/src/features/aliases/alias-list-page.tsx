import { useEffect, useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { type ColumnDef, type RowSelectionState } from "@tanstack/react-table";
import { useTranslation } from "react-i18next";
import { ListChecks, Plus, Share2, Trash2 } from "lucide-react";
import { useOptionalAuth } from "@/app/auth-context";
import { useOptionalConsoleDomain } from "@/app/console-context";
import { request } from "@/lib/api/client";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { consoleQueryKeys } from "@/lib/query/keys";
import {
  DataTable,
  DetailDrawer,
  FilterBar,
  InlineAlert,
  PageHeader,
} from "@/components/console";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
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

interface AliasItem {
  id: number;
  domain_id: number;
  domain_fqdn: string;
  local_part: string;
  target: string;
  kind: string;
  active: boolean;
  sender_logins?: string[];
}

interface DomainItem {
  id: number;
  fqdn: string;
}

interface AliasListResponse {
  aliases: AliasItem[];
  total?: number;
  page?: number;
  page_size?: number;
}

const PAGE_SIZE = 20;

function parseSenderLogins(raw: string): string[] {
  const seen = new Set<string>();
  return raw
    .split(/[\s,;]+/)
    .map((s) => s.trim().toLowerCase())
    .filter((s) => {
      if (!s || seen.has(s)) return false;
      seen.add(s);
      return true;
    });
}

export function AliasListPage() {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const auth = useOptionalAuth();
  const consoleDomain = useOptionalConsoleDomain();
  const canWrite = auth ? auth.hasPermission("aliases:write") : true;
  const errorMessage = useApiErrorMessage();

  const [search, setSearch] = useState("");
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

  // Drawer state (create or edit)
  const [drawerOpen, setDrawerOpen] = useState(false);
  const [editing, setEditing] = useState<AliasItem | null>(null);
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
  const [target, setTarget] = useState("");
  const [senderLoginsInput, setSenderLoginsInput] = useState("");
  const [isCatchall, setIsCatchall] = useState(false);
  const [editActive, setEditActive] = useState(true);

  const [deleteTarget, setDeleteTarget] = useState<AliasItem | null>(null);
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
    queryKey: consoleQueryKeys.aliases(queryParams),
    queryFn: ({ signal }) => {
      const qs = new URLSearchParams();
      if (search) qs.set("q", search);
      if (domainFilter !== "all") qs.set("domain_id", domainFilter);
      if (statusFilter !== "all") qs.set("status", statusFilter);
      qs.set("page", String(page));
      qs.set("page_size", String(PAGE_SIZE));
      return request<AliasListResponse>(`/api/v1/aliases?${qs.toString()}`, {
        signal,
      });
    },
  });

  const invalidateAll = () => {
    void queryClient.invalidateQueries({ queryKey: ["console", "aliases"] });
    void queryClient.invalidateQueries({ queryKey: consoleQueryKeys.overview });
  };

  const createMutation = useMutation({
    mutationFn: (payload: {
      domain_id: number;
      local_part: string;
      target: string;
      kind: string;
      sender_logins: string[];
    }) => request("/api/v1/aliases", { method: "POST", body: payload }),
    onSuccess: () => {
      setDrawerOpen(false);
      toast.success(t("page.aliases.created", { defaultValue: "别名已创建" }));
      invalidateAll();
    },
    onError: (err) =>
      toast.error(`${t("page.aliases.create_failed")}: ${errorMessage(err)}`),
  });

  const updateMutation = useMutation({
    mutationFn: (args: {
      id: number;
      body: {
        target: string;
        active: boolean;
        kind: string;
        local_part: string;
        sender_logins: string[];
      };
    }) =>
      request(`/api/v1/aliases/${args.id}`, {
        method: "PATCH",
        body: args.body,
      }),
    onSuccess: () => {
      setDrawerOpen(false);
      setEditing(null);
      toast.success(t("page.settings.saved", { defaultValue: "已保存" }));
      invalidateAll();
    },
    onError: (err) => toast.error(errorMessage(err)),
  });

  const deleteMutation = useMutation({
    mutationFn: (alias: AliasItem) =>
      request(`/api/v1/aliases/${alias.id}`, { method: "DELETE" }),
    onSuccess: () => {
      setDeleteTarget(null);
      toast.success(t("page.aliases.deleted", { defaultValue: "别名已删除" }));
      invalidateAll();
    },
    onError: (err) => {
      setDeleteTarget(null);
      toast.error(`${t("page.aliases.delete_failed")}: ${errorMessage(err)}`);
    },
  });

  const batchMutation = useMutation({
    mutationFn: (payload: {
      action: "enable" | "disable" | "delete";
      ids: number[];
    }) =>
      request<{ affected: number; skipped_ids: number[] }>(
        "/api/v1/aliases/batch",
        {
          method: "POST",
          body: payload,
        },
      ),
    onSuccess: (res) => {
      setRowSelection({});
      setBatchMode(false);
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

  const openCreateDrawer = () => {
    setEditing(null);
    setSelectedDomainId(
      (prev) => prev || (domains.length > 0 ? String(domains[0].id) : ""),
    );
    setLocalPart("");
    setTarget("");
    setSenderLoginsInput("");
    setIsCatchall(false);
    setEditActive(true);
    setDrawerOpen(true);
  };

  const openEditDrawer = (a: AliasItem) => {
    setEditing(a);
    setSelectedDomainId(String(a.domain_id));
    setLocalPart(a.local_part);
    setTarget(a.target);
    setSenderLoginsInput((a.sender_logins || []).join(", "));
    setIsCatchall(a.kind === "catchall");
    setEditActive(a.active);
    setDrawerOpen(true);
  };

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!target.trim()) return;
    if (editing) {
      updateMutation.mutate({
        id: editing.id,
        body: {
          target: target.trim(),
          active: editActive,
          kind: editing.kind,
          local_part: editing.local_part,
          sender_logins:
            editing.kind === "catchall"
              ? []
              : parseSenderLogins(senderLoginsInput),
        },
      });
      return;
    }
    const domId = Number(selectedDomainId || domains[0]?.id);
    if (!domId) return;
    if (!isCatchall && !localPart.trim()) return;
    createMutation.mutate({
      domain_id: domId,
      local_part: isCatchall ? "" : localPart.trim(),
      target: target.trim(),
      kind: isCatchall ? "catchall" : "alias",
      sender_logins: isCatchall ? [] : parseSenderLogins(senderLoginsInput),
    });
  };

  const columns: ColumnDef<AliasItem, unknown>[] = [
    {
      id: "source",
      header: t("page.aliases.field_source", { defaultValue: "别名地址" }),
      cell: ({ row }) => {
        const a = row.original;
        return (
          <div className="min-w-0 space-y-1">
            <div className="font-medium text-foreground break-all">
              {a.local_part
                ? `${a.local_part}@${a.domain_fqdn}`
                : `@${a.domain_fqdn} (Catchall)`}
            </div>
            {!!a.sender_logins?.length && (
              <div className="text-xs text-muted-foreground break-all">
                {t("page.aliases.sender_logins", {
                  logins: a.sender_logins.join(", "),
                })}
              </div>
            )}
          </div>
        );
      },
    },
    {
      id: "target",
      header: t("page.aliases.field_target"),
      cell: ({ row }) => (
        <span className="text-sm font-medium text-foreground break-all">
          {row.original.target}
        </span>
      ),
    },
    {
      id: "kind",
      header: t("page.aliases.field_kind", { defaultValue: "类型" }),
      cell: ({ row }) => (
        <Badge variant="outline">
          {t(`alias.kind.${row.original.kind}`, {
            defaultValue: row.original.kind,
          })}
        </Badge>
      ),
    },
    {
      id: "status",
      header: t("page.dashboard.status", { defaultValue: "状态" }),
      cell: ({ row }) => (
        <Badge variant={row.original.active ? "success" : "secondary"}>
          {row.original.active ? t("status.active") : t("status.disabled")}
        </Badge>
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
        const a = row.original;
        return (
          <div className="flex items-center justify-end gap-1.5">
            <Button
              size="sm"
              variant="outline"
              onClick={() => openEditDrawer(a)}
            >
              {t("action.edit")}
            </Button>
            <Button
              aria-label={t("action.delete")}
              size="sm"
              variant="ghost"
              className="text-destructive hover:bg-destructive/10"
              onClick={() => setDeleteTarget(a)}
            >
              <Trash2 className="h-4 w-4" />
            </Button>
          </div>
        );
      },
    },
  ];

  const aliases = data?.aliases ?? [];
  const total = data?.total ?? aliases.length;

  return (
    <div className="space-y-6">
      <PageHeader
        title={t("page.aliases.title")}
        description={t("page.aliases.subtitle")}
        actions={
          canWrite ? (
            <Button
              size="sm"
              disabled={domains.length === 0}
              onClick={openCreateDrawer}
            >
              <Plus className="h-4 w-4 mr-1.5" />
              {t("page.aliases.add")}
            </Button>
          ) : undefined
        }
      />

      <FilterBar
        search={search}
        onSearchChange={(val) => {
          setSearch(val);
          setPage(1);
        }}
        searchPlaceholder={t("action.search", {
          defaultValue: "搜索别名或目标...",
        })}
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
        data={aliases}
        getRowId={(a) => String(a.id)}
        loading={isLoading}
        emptyIcon={<Share2 className="h-5 w-5" />}
        emptyTitle={t("page.aliases.empty")}
        enableRowSelection={canWrite && batchMode}
        rowSelection={rowSelection}
        onRowSelectionChange={setRowSelection}
        bulkActions={(selected) => {
          const ids = selected.map((a) => a.id);
          return (
            <>
              <Button
                size="sm"
                variant="outline"
                disabled={batchMutation.isPending}
                onClick={() => batchMutation.mutate({ action: "enable", ids })}
              >
                {t("page.domains.enable", { defaultValue: "启用" })}
              </Button>
              <Button
                size="sm"
                variant="outline"
                disabled={batchMutation.isPending}
                onClick={() => batchMutation.mutate({ action: "disable", ids })}
              >
                {t("page.domains.disable", { defaultValue: "禁用" })}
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

      {/* Create / Edit Alias Drawer */}
      <DetailDrawer
        open={drawerOpen}
        onOpenChange={(open) => {
          setDrawerOpen(open);
          if (!open) setEditing(null);
        }}
        title={
          editing
            ? t("page.aliases.edit_title")
            : t("page.aliases.create_title")
        }
        description={
          editing
            ? editing.local_part
              ? `${editing.local_part}@${editing.domain_fqdn}`
              : `@${editing.domain_fqdn} (Catchall)`
            : t("page.aliases.create_desc")
        }
        footer={
          <>
            <Button
              type="button"
              variant="outline"
              onClick={() => setDrawerOpen(false)}
            >
              {t("action.cancel")}
            </Button>
            <Button
              type="submit"
              form="alias-drawer-form"
              disabled={createMutation.isPending || updateMutation.isPending}
            >
              {editing ? t("action.save") : t("page.aliases.add")}
            </Button>
          </>
        }
      >
        <form
          id="alias-drawer-form"
          onSubmit={handleSubmit}
          className="space-y-4"
        >
          {!editing && (
            <>
              <div className="space-y-1.5">
                <label className="text-xs font-medium text-muted-foreground">
                  {t("page.aliases.field_domain")}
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

              <div className="flex items-center gap-2">
                <Checkbox
                  id="alias-catchall-checkbox"
                  checked={isCatchall}
                  onCheckedChange={(checked) => {
                    const next = checked === true;
                    setIsCatchall(next);
                    if (next) setSenderLoginsInput("");
                  }}
                />
                <label
                  htmlFor="alias-catchall-checkbox"
                  className="text-sm cursor-pointer"
                >
                  {t("page.aliases.catchall")}
                </label>
              </div>

              <div className="space-y-1.5">
                <label className="text-xs font-medium text-muted-foreground">
                  {t("page.aliases.field_local_part")}
                </label>
                <Input
                  placeholder={
                    isCatchall
                      ? t("page.aliases.catchall_placeholder")
                      : "contact"
                  }
                  value={isCatchall ? "" : localPart}
                  onChange={(e) => setLocalPart(e.target.value)}
                  disabled={isCatchall}
                  required={!isCatchall}
                />
              </div>
            </>
          )}

          {editing &&
            !!editing.sender_logins?.length &&
            target.trim().toLowerCase() !== editing.target && (
              <InlineAlert
                variant="warning"
                message={t("page.aliases.sender_grants_revoked_on_edit")}
              />
            )}

          <div className="space-y-1.5">
            <label
              htmlFor="alias-drawer-target"
              className="text-xs font-medium text-muted-foreground"
            >
              {t("page.aliases.field_target")}
            </label>
            <Input
              id="alias-drawer-target"
              placeholder="target@example.com, other@example.com"
              value={target}
              onChange={(e) => {
                const next = e.target.value;
                if (
                  editing &&
                  next.trim().toLowerCase() !== target.trim().toLowerCase()
                ) {
                  setSenderLoginsInput("");
                }
                setTarget(next);
              }}
              required
            />
          </div>

          <div className="space-y-1.5">
            <label
              htmlFor="alias-drawer-senders"
              className="text-xs font-medium text-muted-foreground"
            >
              {t("page.aliases.field_sender_logins")}
            </label>
            <Input
              id="alias-drawer-senders"
              placeholder="alice@example.com, bob@example.com"
              disabled={isCatchall}
              value={senderLoginsInput}
              onChange={(e) => setSenderLoginsInput(e.target.value)}
            />
          </div>

          {editing && (
            <div className="flex items-center gap-2">
              <Checkbox
                id="alias-drawer-active"
                checked={editActive}
                onCheckedChange={(checked) => setEditActive(checked === true)}
              />
              <label
                htmlFor="alias-drawer-active"
                className="text-sm cursor-pointer"
              >
                {t("state.active")}
              </label>
            </div>
          )}
        </form>
      </DetailDrawer>

      <ConfirmDialog
        open={deleteTarget !== null}
        onOpenChange={(open) => !open && setDeleteTarget(null)}
        title={t("page.aliases.delete_confirm_title")}
        description={t("page.aliases.delete_confirm")}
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
        title={t("page.aliases.delete_confirm_title")}
        description={t("console.batch.delete_confirm", {
          count: batchDeleteIds?.length ?? 0,
          defaultValue: `确定删除选中的 ${batchDeleteIds?.length ?? 0} 条别名规则吗？`,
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
