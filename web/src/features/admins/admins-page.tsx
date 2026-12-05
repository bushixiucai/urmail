import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  KeyRound,
  LogOut,
  Plus,
  RefreshCw,
  ShieldAlert,
  ShieldCheck,
  Trash2,
  UserCheck,
  Users,
} from "lucide-react";
import { useAuth, AdminAccess } from "@/app/auth-context";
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
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { ConfirmDialog, NoticeDialog } from "@/components/ui/notice-dialog";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";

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
  presets: PresetInfo[];
  permissions: (PermissionInfo | string)[];
  domains: AdminDomainOption[];
}

const DEFAULT_PERMISSION_GROUPS: { group: string; perms: string[] }[] = [
  { group: "domains", perms: ["domains:read", "domains:write"] },
  { group: "mailboxes", perms: ["mailboxes:read", "mailboxes:write"] },
  { group: "aliases", perms: ["aliases:read", "aliases:write"] },
  { group: "delivery", perms: ["delivery:read", "delivery:manage"] },
  {
    group: "archive",
    perms: ["archive:read", "archive:content", "archive:manage"],
  },
  { group: "marketing", perms: ["marketing:read", "marketing:write"] },
  { group: "audit", perms: ["audit:read", "audit:export"] },
  { group: "ai", perms: ["ai:read", "ai:manage"] },
  { group: "open_api", perms: ["open_api:read", "open_api:write"] },
  { group: "plugins", perms: ["plugins:read", "plugins:write"] },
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

const PRESET_ORDER: AdminAccess["role_preset"][] = [
  "super_admin",
  "mail_admin",
  "ops_admin",
  "security_auditor",
  "marketing_admin",
  "custom",
];

export function AdminsPage() {
  const { t } = useTranslation();
  const { user, hasPermission } = useAuth();
  const errorMessage = useApiErrorMessage();
  const errorMessageRef = useRef(errorMessage);
  errorMessageRef.current = errorMessage;
  const canManage = hasPermission("admins:manage");

  const [loading, setLoading] = useState(true);
  const [admins, setAdmins] = useState<AdminRecord[]>([]);
  const [presets, setPresets] = useState<PresetInfo[]>([]);
  const [permissionInfos, setPermissionInfos] = useState<
    (PermissionInfo | string)[]
  >([]);
  const [domains, setDomains] = useState<AdminDomainOption[]>([]);
  const [notice, setNotice] = useState<{
    variant: "success" | "error";
    message: string;
  } | null>(null);

  // Create / Edit modal state
  const [editorOpen, setEditorOpen] = useState(false);
  const [editingAdmin, setEditingAdmin] = useState<AdminRecord | null>(null);
  const [formEmail, setFormEmail] = useState("");
  const [formDisplayName, setFormDisplayName] = useState("");
  const [formPassword, setFormPassword] = useState("");
  const [formPreset, setFormPreset] =
    useState<AdminAccess["role_preset"]>("mail_admin");
  const [formSuperAdmin, setFormSuperAdmin] = useState(false);
  const [formPermissions, setFormPermissions] = useState<string[]>([]);
  const [formDomainScope, setFormDomainScope] = useState<"all" | "selected">(
    "all",
  );
  const [formAllowedDomainIds, setFormAllowedDomainIds] = useState<number[]>(
    [],
  );
  const [saving, setSaving] = useState(false);

  // Action dialogs
  const [passwordTarget, setPasswordTarget] = useState<AdminRecord | null>(
    null,
  );
  const [newPassword, setNewPassword] = useState("");
  const [resetMfaTarget, setResetMfaTarget] = useState<AdminRecord | null>(
    null,
  );
  const [revokeTarget, setRevokeTarget] = useState<AdminRecord | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<AdminRecord | null>(null);

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const res = await request<AdminsResponse>("/api/v1/admins");
      setAdmins(res.admins ?? []);
      setPresets(res.presets ?? []);
      setPermissionInfos(res.permissions ?? []);
      setDomains(res.domains ?? []);
    } catch (err: unknown) {
      setNotice({ variant: "error", message: errorMessageRef.current(err) });
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  const permissionGroups = useMemo(() => {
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
  }, [permissionInfos]);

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

  const applyPreset = (presetId: AdminAccess["role_preset"]) => {
    setFormPreset(presetId);
    if (presetId === "super_admin") {
      setFormSuperAdmin(true);
      setFormPermissions(ALL_PERMISSIONS);
      return;
    }
    setFormSuperAdmin(false);
    const match = presets.find((p) => p.id === presetId);
    if (match) {
      setFormSuperAdmin(Boolean(match.is_super_admin));
      setFormPermissions([...(match.permissions ?? [])]);
    }
  };

  const openCreateModal = () => {
    setEditingAdmin(null);
    setFormEmail("");
    setFormDisplayName("");
    setFormPassword("");
    setFormDomainScope("all");
    setFormAllowedDomainIds([]);
    const defaultPreset = presets.find((p) => p.id === "mail_admin");
    setFormPreset("mail_admin");
    setFormSuperAdmin(false);
    setFormPermissions(
      defaultPreset ? [...defaultPreset.permissions] : ["domains:read", "mailboxes:read", "aliases:read"],
    );
    setEditorOpen(true);
  };

  const openEditModal = (record: AdminRecord) => {
    setEditingAdmin(record);
    setFormEmail(record.email);
    setFormDisplayName(record.display_name);
    setFormPassword("");
    setFormPreset(record.role_preset);
    setFormSuperAdmin(record.is_super_admin);
    setFormPermissions(
      record.is_super_admin ? ALL_PERMISSIONS : [...(record.permissions ?? [])],
    );
    setFormDomainScope(record.domain_scope ?? "all");
    setFormAllowedDomainIds([...(record.allowed_domain_ids ?? [])]);
    setEditorOpen(true);
  };

  const togglePermission = (permId: string) => {
    if (formSuperAdmin) return;
    setFormPreset("custom");
    setFormPermissions((prev) =>
      prev.includes(permId)
        ? prev.filter((p) => p !== permId)
        : [...prev, permId],
    );
  };

  const toggleDomainId = (domainId: number) => {
    setFormAllowedDomainIds((prev) =>
      prev.includes(domainId)
        ? prev.filter((id) => id !== domainId)
        : [...prev, domainId],
    );
  };

  const handleSave = async (e: React.FormEvent) => {
    e.preventDefault();
    setSaving(true);
    try {
      const payload = {
        display_name: formDisplayName.trim(),
        role_preset: formPreset,
        is_super_admin: formSuperAdmin,
        permissions: formSuperAdmin ? ALL_PERMISSIONS : formPermissions,
        domain_scope: formSuperAdmin ? "all" : formDomainScope,
        allowed_domain_ids:
          formSuperAdmin || formDomainScope === "all"
            ? []
            : formAllowedDomainIds,
      };
      if (editingAdmin) {
        await request(`/api/v1/admins/${editingAdmin.id}`, {
          method: "PATCH",
          body: payload,
        });
      } else {
        await request("/api/v1/admins", {
          method: "POST",
          body: {
            email: formEmail.trim(),
            password: formPassword,
            ...payload,
          },
        });
      }
      setEditorOpen(false);
      setNotice({
        variant: "success",
        message: t("page.settings.saved", { defaultValue: "已保存" }),
      });
      await load();
    } catch (err: unknown) {
      setNotice({ variant: "error", message: errorMessage(err) });
    } finally {
      setSaving(false);
    }
  };

  const handleToggleStatus = async (record: AdminRecord) => {
    try {
      const nextStatus = record.status === "active" ? "disabled" : "active";
      await request(`/api/v1/admins/${record.id}`, {
        method: "PATCH",
        body: { status: nextStatus },
      });
      await load();
    } catch (err: unknown) {
      setNotice({ variant: "error", message: errorMessage(err) });
    }
  };

  const handleResetPassword = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!passwordTarget) return;
    try {
      await request(`/api/v1/admins/${passwordTarget.id}/password`, {
        method: "POST",
        body: { password: newPassword },
      });
      setPasswordTarget(null);
      setNewPassword("");
      setNotice({
        variant: "success",
        message: t("admins.password_updated", { defaultValue: "密码已重置" }),
      });
    } catch (err: unknown) {
      setNotice({ variant: "error", message: errorMessage(err) });
    }
  };

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-2xl font-bold tracking-tight">
            {t("admins.title", { defaultValue: "管理员与权限" })}
          </h1>
          <p className="text-sm text-muted-foreground mt-1">
            {t("admins.subtitle", {
              defaultValue: "管理控制台管理员账号、角色预设、细粒度权限及域名作用域",
            })}
          </p>
        </div>
        <div className="flex items-center gap-2">
          <Button
            variant="outline"
            size="sm"
            onClick={() => void load()}
            disabled={loading}
          >
            <RefreshCw className="h-4 w-4 mr-1.5" />
            {t("action.refresh", { defaultValue: "刷新" })}
          </Button>
          {canManage && (
            <Button size="sm" onClick={openCreateModal}>
              <Plus className="h-4 w-4 mr-1.5" />
              {t("admins.add_admin", { defaultValue: "新增管理员" })}
            </Button>
          )}
        </div>
      </div>

      {/* Summary Cards */}
      <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
        <Card>
          <CardHeader className="pb-2 flex flex-row items-center justify-between">
            <CardDescription>
              {t("admins.total_admins", { defaultValue: "管理员总数" })}
            </CardDescription>
            <Users className="h-4 w-4 text-muted-foreground" />
          </CardHeader>
          <CardContent>
            <div className="text-2xl font-bold">{admins.length}</div>
          </CardContent>
        </Card>
        <Card>
          <CardHeader className="pb-2 flex flex-row items-center justify-between">
            <CardDescription>
              {t("admins.super_admins", { defaultValue: "超级管理员" })}
            </CardDescription>
            <ShieldAlert className="h-4 w-4 text-amber-600" />
          </CardHeader>
          <CardContent>
            <div className="text-2xl font-bold">{superAdminCount}</div>
          </CardContent>
        </Card>
        <Card>
          <CardHeader className="pb-2 flex flex-row items-center justify-between">
            <CardDescription>
              {t("admins.active_admins", { defaultValue: "已启用账号" })}
            </CardDescription>
            <UserCheck className="h-4 w-4 text-emerald-600" />
          </CardHeader>
          <CardContent>
            <div className="text-2xl font-bold">{activeCount}</div>
          </CardContent>
        </Card>
        <Card>
          <CardHeader className="pb-2 flex flex-row items-center justify-between">
            <CardDescription>
              {t("admins.mfa_enabled_count", { defaultValue: "已开启 MFA" })}
            </CardDescription>
            <ShieldCheck className="h-4 w-4 text-primary" />
          </CardHeader>
          <CardContent>
            <div className="text-2xl font-bold">{mfaCount}</div>
          </CardContent>
        </Card>
      </div>

      {/* Admins Table */}
      <Card>
        <CardHeader>
          <CardTitle className="text-base">
            {t("admins.list_title", { defaultValue: "管理员列表" })}
          </CardTitle>
        </CardHeader>
        <CardContent>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>
                  {t("admins.col_account", { defaultValue: "账号" })}
                </TableHead>
                <TableHead>
                  {t("admins.col_role", { defaultValue: "角色预设" })}
                </TableHead>
                <TableHead>
                  {t("admins.col_scope", { defaultValue: "域名范围" })}
                </TableHead>
                <TableHead>
                  {t("admins.col_status", { defaultValue: "状态" })}
                </TableHead>
                <TableHead>
                  {t("admins.col_mfa", { defaultValue: "MFA" })}
                </TableHead>
                {canManage && (
                  <TableHead className="text-right">
                    {t("admins.col_actions", { defaultValue: "操作" })}
                  </TableHead>
                )}
              </TableRow>
            </TableHeader>
            <TableBody>
              {admins.length === 0 ? (
                <TableRow>
                  <TableCell
                    colSpan={canManage ? 6 : 5}
                    className="text-center text-muted-foreground py-8"
                  >
                    {loading
                      ? t("state.loading", { defaultValue: "加载中..." })
                      : t("admins.empty", { defaultValue: "暂无管理员记录" })}
                  </TableCell>
                </TableRow>
              ) : (
                admins.map((record) => {
                  const isSelf = user?.id === record.id;
                  const isLastSuperAdmin =
                    record.is_super_admin && superAdminCount <= 1;
                  const disableDelete = isSelf || isLastSuperAdmin;
                  return (
                    <TableRow key={record.id}>
                      <TableCell>
                        <div className="font-medium">
                          {record.display_name || record.email}
                        </div>
                        <div className="text-xs text-muted-foreground font-mono">
                          {record.email}
                          {isSelf && (
                            <Badge variant="outline" className="ml-2 text-[10px]">
                              {t("admins.self_badge", { defaultValue: "当前" })}
                            </Badge>
                          )}
                        </div>
                      </TableCell>
                      <TableCell>
                        <Badge
                          variant={
                            record.is_super_admin ? "default" : "secondary"
                          }
                        >
                          {t(`admins.preset_${record.role_preset}`, {
                            defaultValue: record.role_preset,
                          })}
                        </Badge>
                      </TableCell>
                      <TableCell className="text-xs">
                        {record.is_super_admin || record.domain_scope === "all"
                          ? t("admins.scope_all", { defaultValue: "全部域名" })
                          : t("admins.domain_scope_limited", {
                              count: record.allowed_domain_ids?.length ?? 0,
                              defaultValue: `限 ${record.allowed_domain_ids?.length ?? 0} 个域名`,
                            })}
                      </TableCell>
                      <TableCell>
                        <Badge
                          variant={
                            record.status === "active" ? "outline" : "destructive"
                          }
                        >
                          {t(`status.${record.status}`, {
                            defaultValue: record.status,
                          })}
                        </Badge>
                      </TableCell>
                      <TableCell>
                        <Badge
                          variant={record.mfa_enabled ? "outline" : "secondary"}
                        >
                          {record.mfa_enabled
                            ? t("admins.mfa_on", { defaultValue: "已开启" })
                            : t("admins.mfa_off", { defaultValue: "未开启" })}
                        </Badge>
                      </TableCell>
                      {canManage && (
                        <TableCell className="text-right">
                          <div className="flex items-center justify-end gap-1.5 flex-wrap">
                            <Button
                              size="sm"
                              variant="outline"
                              onClick={() => openEditModal(record)}
                            >
                              {t("action.edit", { defaultValue: "编辑" })}
                            </Button>
                            <Button
                              size="sm"
                              variant="outline"
                              onClick={() => {
                                setPasswordTarget(record);
                                setNewPassword("");
                              }}
                              title={t("admins.reset_password", {
                                defaultValue: "重置密码",
                              })}
                            >
                              <KeyRound className="h-3.5 w-3.5" />
                            </Button>
                            {record.mfa_enabled && (
                              <Button
                                size="sm"
                                variant="outline"
                                onClick={() => setResetMfaTarget(record)}
                                title={t("admins.reset_mfa", {
                                  defaultValue: "重置 MFA",
                                })}
                              >
                                <ShieldAlert className="h-3.5 w-3.5" />
                              </Button>
                            )}
                            <Button
                              size="sm"
                              variant="outline"
                              onClick={() => setRevokeTarget(record)}
                              title={t("admins.revoke_sessions", {
                                defaultValue: "吊销会话",
                              })}
                            >
                              <LogOut className="h-3.5 w-3.5" />
                            </Button>
                            <Button
                              size="sm"
                              variant="outline"
                              disabled={isSelf || isLastSuperAdmin}
                              onClick={() => void handleToggleStatus(record)}
                            >
                              {record.status === "active"
                                ? t("action.disable", { defaultValue: "停用" })
                                : t("action.enable", { defaultValue: "启用" })}
                            </Button>
                            <Button
                              size="sm"
                              variant="destructive"
                              disabled={disableDelete}
                              aria-label={t("action.delete", {
                                defaultValue: "删除",
                              })}
                              onClick={() => setDeleteTarget(record)}
                            >
                              <Trash2 className="h-3.5 w-3.5" />
                            </Button>
                          </div>
                        </TableCell>
                      )}
                    </TableRow>
                  );
                })
              )}
            </TableBody>
          </Table>
        </CardContent>
      </Card>

      {/* Create / Edit Modal */}
      <Dialog open={editorOpen} onOpenChange={setEditorOpen}>
        <DialogContent className="max-w-3xl max-h-[90vh] overflow-y-auto">
          <DialogHeader>
            <DialogTitle>
              {editingAdmin
                ? t("admins.edit_title", { defaultValue: "编辑管理员" })
                : t("admins.create_title", { defaultValue: "新增管理员" })}
            </DialogTitle>
            <DialogDescription>
              {t("admins.editor_desc", {
                defaultValue: "配置管理员角色预设、模块读写权限及可管理域名范围",
              })}
            </DialogDescription>
          </DialogHeader>

          <form onSubmit={handleSave} className="space-y-5">
            <div className="grid gap-3 sm:grid-cols-2">
              <label className="grid gap-1 text-sm">
                <span>{t("admins.field_email", { defaultValue: "邮箱" })}</span>
                <Input
                  type="email"
                  required
                  disabled={Boolean(editingAdmin)}
                  value={formEmail}
                  onChange={(e) => setFormEmail(e.target.value)}
                  placeholder="ops@example.com"
                />
              </label>
              <label className="grid gap-1 text-sm">
                <span>
                  {t("admins.field_display_name", { defaultValue: "显示名称" })}
                </span>
                <Input
                  required
                  value={formDisplayName}
                  onChange={(e) => setFormDisplayName(e.target.value)}
                  placeholder="Ops Admin"
                />
              </label>
              {!editingAdmin && (
                <label className="grid gap-1 text-sm sm:col-span-2">
                  <span>
                    {t("admins.field_password", { defaultValue: "初始密码" })}
                  </span>
                  <Input
                    type="password"
                    required
                    minLength={8}
                    value={formPassword}
                    onChange={(e) => setFormPassword(e.target.value)}
                  />
                </label>
              )}
            </div>

            <div className="grid gap-3 sm:grid-cols-2">
              <div className="grid gap-1 text-sm">
                <span>
                  {t("admins.field_preset", { defaultValue: "角色预设" })}
                </span>
                <Select
                  value={formPreset}
                  onValueChange={(v) =>
                    applyPreset(v as AdminAccess["role_preset"])
                  }
                >
                  <SelectTrigger aria-label={t("admins.field_preset", { defaultValue: "角色预设" })}>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {PRESET_ORDER.map((presetId) => (
                      <SelectItem key={presetId} value={presetId}>
                        {t(`admins.preset_${presetId}`, {
                          defaultValue: presetId,
                        })}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>

              <div className="grid gap-1 text-sm">
                <span>
                  {t("admins.field_domain_scope", { defaultValue: "域名作用域" })}
                </span>
                <Select
                  value={formSuperAdmin ? "all" : formDomainScope}
                  disabled={formSuperAdmin}
                  onValueChange={(v) =>
                    setFormDomainScope(v as "all" | "selected")
                  }
                >
                  <SelectTrigger aria-label={t("admins.field_domain_scope", { defaultValue: "域名作用域" })}>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="all">
                      {t("admins.scope_all", { defaultValue: "全部域名" })}
                    </SelectItem>
                    <SelectItem value="selected">
                      {t("admins.scope_selected", {
                        defaultValue: "指定域名",
                      })}
                    </SelectItem>
                  </SelectContent>
                </Select>
              </div>
            </div>

            {!formSuperAdmin && formDomainScope === "selected" && (
              <div className="rounded-md border p-3 space-y-2">
                <div className="text-xs font-medium text-muted-foreground">
                  {t("admins.select_domains", {
                    defaultValue: "选择允许管理的域名",
                  })}
                </div>
                {domains.length === 0 ? (
                  <p className="text-xs text-muted-foreground">
                    {t("admins.no_domains", { defaultValue: "暂无可选域名" })}
                  </p>
                ) : (
                  <div className="grid gap-2 sm:grid-cols-2 md:grid-cols-3">
                    {domains.map((domain) => (
                      <label
                        key={domain.id}
                        className="flex items-center gap-2 text-xs cursor-pointer"
                      >
                        <Checkbox
                          checked={formAllowedDomainIds.includes(domain.id)}
                          onCheckedChange={() => toggleDomainId(domain.id)}
                        />
                        <span className="font-mono truncate">{domain.fqdn}</span>
                      </label>
                    ))}
                  </div>
                )}
              </div>
            )}

            {/* 16-Module Permission Matrix */}
            <div className="rounded-md border p-3 space-y-3">
              <div className="flex items-center justify-between">
                <span className="text-sm font-medium">
                  {t("admins.permission_matrix", {
                    defaultValue: "模块权限矩阵",
                  })}
                </span>
                {formSuperAdmin && (
                  <Badge variant="default">
                    {t("admins.super_admin_all_perms", {
                      defaultValue: "超级管理员拥有全部权限",
                    })}
                  </Badge>
                )}
              </div>
              <div className="grid gap-2 sm:grid-cols-2">
                {permissionGroups.map(({ group, perms }) => (
                  <div
                    key={group}
                    className="rounded border bg-muted/20 p-2.5 space-y-1.5"
                  >
                    <div className="text-xs font-semibold">
                      {t(`admins.perm_group_${group}`, {
                        defaultValue: group,
                      })}
                    </div>
                    <div className="flex flex-wrap gap-3">
                      {perms.map((perm) => {
                        const checked =
                          formSuperAdmin || formPermissions.includes(perm);
                        return (
                          <label
                            key={perm}
                            className="flex items-center gap-1.5 text-xs cursor-pointer"
                          >
                            <Checkbox
                              checked={checked}
                              disabled={formSuperAdmin}
                              onCheckedChange={() => togglePermission(perm)}
                            />
                            <span>
                              {t(`admins.perm_${perm.replace(":", "_")}`, {
                                defaultValue: perm,
                              })}
                            </span>
                          </label>
                        );
                      })}
                    </div>
                  </div>
                ))}
              </div>
            </div>

            <DialogFooter>
              <Button
                type="button"
                variant="outline"
                onClick={() => setEditorOpen(false)}
              >
                {t("action.cancel", { defaultValue: "取消" })}
              </Button>
              <Button type="submit" disabled={saving}>
                {saving
                  ? t("state.saving", { defaultValue: "保存中..." })
                  : t("action.save", { defaultValue: "保存" })}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* Reset Password Dialog */}
      <Dialog
        open={passwordTarget !== null}
        onOpenChange={(open) => !open && setPasswordTarget(null)}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>
              {t("admins.reset_password", { defaultValue: "重置密码" })}
            </DialogTitle>
            <DialogDescription>{passwordTarget?.email}</DialogDescription>
          </DialogHeader>
          <form onSubmit={handleResetPassword} className="space-y-4">
            <Input
              type="password"
              required
              minLength={8}
              value={newPassword}
              onChange={(e) => setNewPassword(e.target.value)}
              placeholder={t("admins.new_password_placeholder", {
                defaultValue: "输入新密码（至少 8 位）",
              })}
            />
            <DialogFooter>
              <Button
                type="button"
                variant="outline"
                onClick={() => setPasswordTarget(null)}
              >
                {t("action.cancel", { defaultValue: "取消" })}
              </Button>
              <Button type="submit">
                {t("action.confirm", { defaultValue: "确认" })}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* Reset MFA Confirm */}
      <ConfirmDialog
        open={resetMfaTarget !== null}
        onOpenChange={(open) => !open && setResetMfaTarget(null)}
        title={t("admins.reset_mfa", { defaultValue: "重置 MFA" })}
        description={t("admins.reset_mfa_confirm", {
          email: resetMfaTarget?.email ?? "",
          defaultValue: `确定要清除 ${resetMfaTarget?.email ?? ""} 的 MFA 绑定吗？`,
        })}
        confirmLabel={t("action.confirm", { defaultValue: "确认" })}
        destructive
        onConfirm={async () => {
          if (!resetMfaTarget) return;
          const target = resetMfaTarget;
          setResetMfaTarget(null);
          try {
            await request(`/api/v1/admins/${target.id}/reset-mfa`, {
              method: "POST",
            });
            await load();
          } catch (err: unknown) {
            setNotice({ variant: "error", message: errorMessage(err) });
          }
        }}
      />

      {/* Revoke Sessions Confirm */}
      <ConfirmDialog
        open={revokeTarget !== null}
        onOpenChange={(open) => !open && setRevokeTarget(null)}
        title={t("admins.revoke_sessions", { defaultValue: "吊销会话" })}
        description={t("admins.revoke_sessions_confirm", {
          email: revokeTarget?.email ?? "",
          defaultValue: `确定要强制下线 ${revokeTarget?.email ?? ""} 的所有活跃会话吗？`,
        })}
        confirmLabel={t("action.confirm", { defaultValue: "确认" })}
        destructive
        onConfirm={async () => {
          if (!revokeTarget) return;
          const target = revokeTarget;
          setRevokeTarget(null);
          try {
            await request(`/api/v1/admins/${target.id}/revoke-sessions`, {
              method: "POST",
            });
            setNotice({
              variant: "success",
              message: t("admins.sessions_revoked", {
                defaultValue: "已吊销所有会话",
              }),
            });
          } catch (err: unknown) {
            setNotice({ variant: "error", message: errorMessage(err) });
          }
        }}
      />

      {/* Delete Confirm */}
      <ConfirmDialog
        open={deleteTarget !== null}
        onOpenChange={(open) => !open && setDeleteTarget(null)}
        title={t("admins.delete_title", { defaultValue: "删除管理员" })}
        description={t("admins.delete_confirm", {
          email: deleteTarget?.email ?? "",
          defaultValue: `确定要永久删除管理员 ${deleteTarget?.email ?? ""} 吗？此操作不可恢复。`,
        })}
        confirmLabel={t("action.delete", { defaultValue: "删除" })}
        destructive
        onConfirm={async () => {
          if (!deleteTarget) return;
          const target = deleteTarget;
          setDeleteTarget(null);
          try {
            await request(`/api/v1/admins/${target.id}`, {
              method: "DELETE",
            });
            await load();
          } catch (err: unknown) {
            setNotice({ variant: "error", message: errorMessage(err) });
          }
        }}
      />

      <NoticeDialog
        open={notice !== null}
        onOpenChange={(open) => !open && setNotice(null)}
        message={notice?.message ?? ""}
        variant={notice?.variant ?? "error"}
      />
    </div>
  );
}
