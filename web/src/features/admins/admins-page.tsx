import { useMemo, useState } from "react";
import { useSearchParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { type ColumnDef } from "@tanstack/react-table";
import { useTranslation } from "react-i18next";
import {
  KeyRound,
  LogOut,
  MoreHorizontal,
  Plus,
  RefreshCw,
  Shield,
  ShieldAlert,
  ShieldCheck,
  Trash2,
  UserCheck,
  Users,
} from "lucide-react";
import { useAuth, type AdminAccess } from "@/app/auth-context";
import { request } from "@/lib/api/client";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { consoleQueryKeys } from "@/lib/query/keys";
import {
  ConsoleTabs,
  type ConsoleTabItem,
  DataTable,
  FilterBar,
  InlineAlert,
  PageHeader,
  StatCard,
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
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { toast } from "@/components/ui/toast";
import { SsoSection } from "@/features/openplatform/sso-section";
import { AdminEditorDrawer } from "./admin-editor-drawer";
import { AdminSecurityDialogs } from "./admin-security-dialogs";

export interface AdminRecord {
  id: number;
  email: string;
  display_name: string;
  status: string;
  mfa_enabled: boolean;
  role_preset: AdminAccess["role_preset"];
  is_super_admin: boolean;
  permissions: string[];
  domain_scope: "all" | "selected";
  allowed_domain_ids: number[];
  created_at: string;
}

export interface PresetInfo {
  id: AdminAccess["role_preset"];
  is_super_admin?: boolean;
  permissions: string[];
}

export interface PermissionInfo {
  id: string;
  group: string;
  action?: string;
}

export interface AdminDomainOption {
  id: number;
  fqdn: string;
  status: string;
}

interface AdminsResponse {
  admins: AdminRecord[];
  total?: number;
  page?: number;
  page_size?: number;
  presets: PresetInfo[];
  permissions: (PermissionInfo | string)[];
  domains: AdminDomainOption[];
}

const DEFAULT_PERMISSION_GROUPS: { group: string; perms: string[] }[] = [
  { group: "domains", perms: ["domains:read", "domains:write"] },
  { group: "mailboxes", perms: ["mailboxes:read", "mailboxes:write"] },
  { group: "aliases", perms: ["aliases:read", "aliases:write"] },
  { group: "delivery", perms: ["delivery:read", "delivery:manage"] },
  { group: "archive", perms: ["archive:content"] },
  { group: "audit", perms: ["audit:read", "audit:export"] },
  { group: "open_api", perms: ["open_api:read", "open_api:write"] },
  { group: "plugins", perms: ["plugins:read", "plugins:write"] },
  { group: "appearance", perms: ["appearance:read", "appearance:write"] },
  { group: "sso", perms: ["sso:read", "sso:write"] },
  {
    group: "notifications",
    perms: ["notifications:read", "notifications:manage"],
  },
  { group: "system", perms: ["system:read", "system:manage"] },
  { group: "backup", perms: ["backup:read", "backup:manage"] },
  { group: "monitoring", perms: ["monitoring:read"] },
  { group: "admins", perms: ["admins:read", "admins:manage"] },
];

const ALL_PERMISSIONS = DEFAULT_PERMISSION_GROUPS.flatMap((g) => g.perms);
const PAGE_SIZE = 20;

type IdentityTab = "admins" | "sso";

export function AdminsPage() {
  const { t } = useTranslation();
  const { user, hasPermission } = useAuth();
  const [searchParams, setSearchParams] = useSearchParams();
  const queryClient = useQueryClient();
  const errorMessage = useApiErrorMessage();
  const canAdmins =
    hasPermission("admins:read") || hasPermission("admins:manage");
  const canManage = hasPermission("admins:manage");
  const canSso = hasPermission("sso:read") || hasPermission("sso:write");

  const tabs: ConsoleTabItem<IdentityTab>[] = [
    ...(canAdmins
      ? [
          {
            id: "admins" as const,
            label: t("admins.tab_admins", {
              defaultValue: "管理员与角色 (RBAC)",
            }),
            icon: Users,
          },
        ]
      : []),
    ...(canSso
      ? [
          {
            id: "sso" as const,
            label: t("admins.tab_sso", {
              defaultValue: "企业 SSO / LDAP",
            }),
            icon: Shield,
          },
        ]
      : []),
  ];

  const rawTab = searchParams.get("tab") as IdentityTab | null;
  const activeTab: IdentityTab =
    rawTab && tabs.some((tab) => tab.id === rawTab)
      ? rawTab
      : (tabs[0]?.id ?? "admins");

  const handleTabChange = (next: IdentityTab) => {
    setSearchParams(
      (prev) => {
        const updated = new URLSearchParams(prev);
        updated.set("tab", next);
        return updated;
      },
      { replace: false },
    );
  };

  const [search, setSearch] = useState("");
  const [statusFilter, setStatusFilter] = useState("all");
  const [page, setPage] = useState(1);

  const [editorOpen, setEditorOpen] = useState(false);
  const [editingAdmin, setEditingAdmin] = useState<AdminRecord | null>(null);
  const [passwordTarget, setPasswordTarget] = useState<AdminRecord | null>(
    null,
  );
  const [resetMfaTarget, setResetMfaTarget] = useState<AdminRecord | null>(
    null,
  );
  const [revokeTarget, setRevokeTarget] = useState<AdminRecord | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<AdminRecord | null>(null);

  const queryParams = {
    q: search || undefined,
    status: statusFilter !== "all" ? statusFilter : undefined,
    page,
    page_size: PAGE_SIZE,
  };

  const { data, isLoading, isFetching, error, refetch } = useQuery({
    queryKey: consoleQueryKeys.admins(queryParams),
    enabled: canAdmins && activeTab === "admins",
    queryFn: ({ signal }) => {
      const qs = new URLSearchParams();
      if (search) qs.set("q", search);
      if (statusFilter !== "all") qs.set("status", statusFilter);
      qs.set("page", String(page));
      qs.set("page_size", String(PAGE_SIZE));
      return request<AdminsResponse>(`/api/v1/admins?${qs.toString()}`, {
        signal,
      });
    },
  });

  const admins = useMemo(() => data?.admins ?? [], [data?.admins]);
  const presets = data?.presets ?? [];
  const domains = data?.domains ?? [];
  const total = data?.total ?? admins.length;
  const isPartialPage = total > admins.length;

  const permissionGroups = useMemo(() => {
    const permissionInfos = data?.permissions ?? [];
    if (!permissionInfos.length) return DEFAULT_PERMISSION_GROUPS;
    const grouped = new Map<string, string[]>();
    for (const info of permissionInfos) {
      const id = typeof info === "string" ? info : info?.id;
      if (!id) continue;
      const group =
        typeof info === "string"
          ? id.includes(":")
            ? id.split(":")[0]
            : "other"
          : info.group || (id.includes(":") ? id.split(":")[0] : "other");
      const list = grouped.get(group) ?? [];
      list.push(id);
      grouped.set(group, list);
    }
    return grouped.size > 0
      ? Array.from(grouped.entries()).map(([group, perms]) => ({
          group,
          perms,
        }))
      : DEFAULT_PERMISSION_GROUPS;
  }, [data?.permissions]);

  const superAdminCount = useMemo(
    () =>
      admins.filter((a) => a.is_super_admin && a.status === "active").length,
    [admins],
  );
  const activeCount = useMemo(
    () => admins.filter((a) => a.status === "active").length,
    [admins],
  );
  const mfaCount = useMemo(
    () => admins.filter((a) => a.mfa_enabled).length,
    [admins],
  );

  const invalidateAll = () => {
    void queryClient.invalidateQueries({ queryKey: ["console", "admins"] });
    void queryClient.invalidateQueries({ queryKey: consoleQueryKeys.overview });
  };

  const saveMutation = useMutation({
    mutationFn: async (payload: {
      editingId?: number;
      email: string;
      display_name: string;
      password?: string;
      role_preset: AdminAccess["role_preset"];
      is_super_admin: boolean;
      permissions: string[];
      domain_scope: "all" | "selected";
      allowed_domain_ids: number[];
      status?: string;
    }) => {
      if (payload.editingId) {
        return request(`/api/v1/admins/${payload.editingId}`, {
          method: "PATCH",
          body: {
            display_name: payload.display_name,
            status: payload.status,
            role_preset: payload.role_preset,
            is_super_admin: payload.is_super_admin,
            permissions: payload.permissions,
            domain_scope: payload.domain_scope,
            allowed_domain_ids: payload.allowed_domain_ids,
          },
        });
      }
      return request("/api/v1/admins", {
        method: "POST",
        body: {
          email: payload.email,
          display_name: payload.display_name,
          password: payload.password,
          role_preset: payload.role_preset,
          is_super_admin: payload.is_super_admin,
          permissions: payload.permissions,
          domain_scope: payload.domain_scope,
          allowed_domain_ids: payload.allowed_domain_ids,
        },
      });
    },
    onSuccess: () => {
      setEditorOpen(false);
      setEditingAdmin(null);
      toast.success(t("page.settings.saved", { defaultValue: "已保存" }));
      invalidateAll();
    },
    onError: (err) => toast.error(errorMessage(err)),
  });

  const actionMutation = useMutation({
    mutationFn: async (args: {
      url: string;
      method?: "POST" | "DELETE";
      body?: unknown;
    }) =>
      request(args.url, {
        method: args.method ?? "POST",
        body: args.body,
      }),
    onSuccess: () => {
      setPasswordTarget(null);
      setResetMfaTarget(null);
      setRevokeTarget(null);
      setDeleteTarget(null);
      toast.success(t("page.settings.saved", { defaultValue: "操作成功" }));
      invalidateAll();
    },
    onError: (err) => toast.error(errorMessage(err)),
  });

  const columns: ColumnDef<AdminRecord, unknown>[] = [
    {
      id: "admin",
      header: t("admins.col_admin", { defaultValue: "管理员" }),
      cell: ({ row }) => {
        const a = row.original;
        return (
          <div className="min-w-0">
            <div className="font-medium text-foreground break-all">
              {a.email}
            </div>
            {a.display_name && (
              <div className="text-xs text-muted-foreground truncate">
                {a.display_name}
              </div>
            )}
          </div>
        );
      },
    },
    {
      id: "role",
      header: t("admins.col_role", { defaultValue: "角色与域范围" }),
      cell: ({ row }) => {
        const a = row.original;
        return (
          <div className="flex flex-wrap items-center gap-1.5">
            <Badge variant={a.is_super_admin ? "default" : "secondary"}>
              {t(`admins.preset_${a.role_preset}`, {
                defaultValue: a.role_preset,
              })}
            </Badge>
            {a.domain_scope === "selected" && (
              <Badge variant="outline" className="text-[11px] tabular-nums">
                {t("admins.domain_scope_limited", {
                  count: a.allowed_domain_ids?.length ?? 0,
                  defaultValue: `限 ${a.allowed_domain_ids?.length ?? 0} 个域名`,
                })}
              </Badge>
            )}
          </div>
        );
      },
    },
    {
      id: "security",
      header: t("admins.col_security", { defaultValue: "安全与状态" }),
      cell: ({ row }) => {
        const a = row.original;
        return (
          <div className="flex flex-wrap items-center gap-1.5">
            <Badge variant={a.status === "active" ? "success" : "secondary"}>
              {t(`status.${a.status}`)}
            </Badge>
            <Badge variant={a.mfa_enabled ? "success" : "warning"}>
              {a.mfa_enabled
                ? t("admins.mfa_on", { defaultValue: "MFA 已启用" })
                : t("admins.mfa_off", { defaultValue: "未设 MFA" })}
            </Badge>
          </div>
        );
      },
    },
    {
      id: "actions",
      header: () => (
        <span className="sr-only">
          {t("common.actions", { defaultValue: "操作" })}
        </span>
      ),
      cell: ({ row }) => {
        if (!canManage) return null;
        const a = row.original;
        const isSelf = user?.id === a.id;
        return (
          <div className="flex items-center justify-end gap-1.5">
            <Button
              size="sm"
              variant="outline"
              onClick={() => {
                setEditingAdmin(a);
                setEditorOpen(true);
              }}
            >
              {t("action.edit")}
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
                <DropdownMenuItem onSelect={() => setPasswordTarget(a)}>
                  <KeyRound className="h-3.5 w-3.5" />
                  {t("admins.reset_password", { defaultValue: "重置密码" })}
                </DropdownMenuItem>
                {a.mfa_enabled && (
                  <DropdownMenuItem onSelect={() => setResetMfaTarget(a)}>
                    <RefreshCw className="h-3.5 w-3.5" />
                    {t("admins.reset_mfa", { defaultValue: "重置 MFA" })}
                  </DropdownMenuItem>
                )}
                <DropdownMenuItem onSelect={() => setRevokeTarget(a)}>
                  <LogOut className="h-3.5 w-3.5" />
                  {t("admins.revoke_sessions", { defaultValue: "吊销会话" })}
                </DropdownMenuItem>
                {!isSelf && (
                  <>
                    <DropdownMenuSeparator />
                    <DropdownMenuItem
                      className="text-destructive focus:text-destructive"
                      onSelect={() => setDeleteTarget(a)}
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                      {t("action.delete")}
                    </DropdownMenuItem>
                  </>
                )}
              </DropdownMenuContent>
            </DropdownMenu>
          </div>
        );
      },
    },
  ];

  return (
    <div className="space-y-6">
      <PageHeader
        title={t("admins.identity_title", { defaultValue: "身份与权限" })}
        description={t("admins.subtitle", {
          defaultValue: "管理控制台管理员账号、RBAC 细粒度权限与域名访问范围",
        })}
        actions={
          activeTab === "admins" && canManage ? (
            <Button
              size="sm"
              onClick={() => {
                setEditingAdmin(null);
                setEditorOpen(true);
              }}
            >
              <Plus className="h-4 w-4 mr-1.5" />
              {t("admins.create", { defaultValue: "新增管理员" })}
            </Button>
          ) : undefined
        }
      />

      {tabs.length > 0 && (
        <ConsoleTabs
          tabs={tabs}
          value={activeTab}
          onChange={handleTabChange}
          ariaLabel={t("admins.identity_title", { defaultValue: "身份与权限" })}
        />
      )}

      {activeTab === "admins" && canAdmins && (
        <>
          <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
            <StatCard
              title={t("admins.stat_total", { defaultValue: "管理员总数" })}
              value={isLoading ? "—" : total}
              icon={Users}
            />
            <StatCard
              title={t("admins.stat_active", { defaultValue: "活跃管理员" })}
              value={
                isLoading
                  ? "—"
                  : isPartialPage
                    ? `${activeCount} / ${admins.length}`
                    : activeCount
              }
              icon={Users}
              hint={
                isPartialPage
                  ? t("admins.stat_current_page", {
                      defaultValue: "当前页统计",
                    })
                  : undefined
              }
            />
            <StatCard
              title={t("admins.stat_super", { defaultValue: "超级管理员" })}
              value={
                isLoading
                  ? "—"
                  : isPartialPage
                    ? `${superAdminCount} / ${admins.length}`
                    : superAdminCount
              }
              icon={ShieldCheck}
              hint={
                isPartialPage ? (
                  t("admins.stat_current_page", { defaultValue: "当前页统计" })
                ) : superAdminCount <= 1 ? (
                  <span className="inline-flex items-center gap-1">
                    <ShieldAlert className="h-3 w-3" />
                    {t("admins.min_one_super", {
                      defaultValue: "至少保留 1 名活跃超管",
                    })}
                  </span>
                ) : undefined
              }
            />
            <StatCard
              title={t("admins.stat_mfa", { defaultValue: "已启用 MFA" })}
              value={
                isLoading
                  ? "—"
                  : isPartialPage
                    ? `${mfaCount} / ${admins.length}`
                    : mfaCount
              }
              icon={UserCheck}
              hint={
                isPartialPage
                  ? t("admins.stat_current_page", {
                      defaultValue: "当前页统计",
                    })
                  : undefined
              }
            />
          </div>

          <FilterBar
            search={search}
            onSearchChange={(val) => {
              setSearch(val);
              setPage(1);
            }}
            searchPlaceholder={t("action.search", {
              defaultValue: "搜索管理员邮箱或名称...",
            })}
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
                <SelectTrigger className="h-9 w-32 text-xs">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="all">
                    {t("filter.all_status", { defaultValue: "全部状态" })}
                  </SelectItem>
                  <SelectItem value="active">{t("status.active")}</SelectItem>
                  <SelectItem value="disabled">
                    {t("status.disabled")}
                  </SelectItem>
                </SelectContent>
              </Select>
            }
          />

          {error && (
            <InlineAlert
              variant="destructive"
              message={errorMessage(error)}
              action={
                <Button
                  size="sm"
                  variant="outline"
                  onClick={() => void refetch()}
                >
                  {t("action.retry")}
                </Button>
              }
            />
          )}

          <DataTable
            columns={columns}
            data={admins}
            getRowId={(a) => String(a.id)}
            loading={isLoading}
            emptyIcon={<Users className="h-5 w-5" />}
            emptyTitle={t("admins.empty", { defaultValue: "暂无管理员" })}
            pagination={{
              page,
              pageSize: PAGE_SIZE,
              total,
              onPageChange: setPage,
            }}
          />

          <AdminEditorDrawer
            open={editorOpen}
            onOpenChange={(open) => {
              setEditorOpen(open);
              if (!open) setEditingAdmin(null);
            }}
            editingAdmin={editingAdmin}
            presets={presets}
            permissionGroups={permissionGroups}
            allPermissions={ALL_PERMISSIONS}
            domains={domains}
            saving={saveMutation.isPending}
            onSave={(payload) =>
              saveMutation.mutateAsync(payload).then(() => undefined)
            }
          />

          <AdminSecurityDialogs
            passwordTarget={passwordTarget}
            onClosePassword={() => setPasswordTarget(null)}
            onResetPassword={(id, password) =>
              actionMutation
                .mutateAsync({
                  url: `/api/v1/admins/${id}/password`,
                  body: { password },
                })
                .then(() => undefined)
            }
            resetMfaTarget={resetMfaTarget}
            onCloseResetMfa={() => setResetMfaTarget(null)}
            onResetMfa={(id) =>
              actionMutation
                .mutateAsync({ url: `/api/v1/admins/${id}/reset-mfa` })
                .then(() => undefined)
            }
            revokeTarget={revokeTarget}
            onCloseRevoke={() => setRevokeTarget(null)}
            onRevokeSessions={(id) =>
              actionMutation
                .mutateAsync({ url: `/api/v1/admins/${id}/revoke-sessions` })
                .then(() => undefined)
            }
            deleteTarget={deleteTarget}
            onCloseDelete={() => setDeleteTarget(null)}
            onDeleteAdmin={(id) =>
              actionMutation
                .mutateAsync({ url: `/api/v1/admins/${id}`, method: "DELETE" })
                .then(() => undefined)
            }
            busy={actionMutation.isPending}
          />
        </>
      )}

      {activeTab === "sso" && canSso && <SsoSection />}
    </div>
  );
}
