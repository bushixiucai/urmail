import { useEffect, useMemo, useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";
import { validNewPassword } from "@/lib/password-policy";
import { DetailDrawer } from "@/components/console";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { toast } from "@/components/ui/toast";
import type { AdminAccess } from "@/app/auth-context";
import type { AdminDomainOption, AdminRecord, PresetInfo } from "./admins-page";

const PRESET_ORDER: AdminAccess["role_preset"][] = [
  "super_admin",
  "mail_admin",
  "ops_admin",
  "security_auditor",
  "marketing_admin",
  "custom",
];

interface AdminEditorDrawerProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  editingAdmin: AdminRecord | null;
  presets: PresetInfo[];
  permissionGroups: { group: string; perms: string[] }[];
  allPermissions: string[];
  domains: AdminDomainOption[];
  saving: boolean;
  onSave: (payload: {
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
  }) => Promise<void>;
}

export function AdminEditorDrawer({
  open,
  onOpenChange,
  editingAdmin,
  presets,
  permissionGroups,
  allPermissions,
  domains,
  saving,
  onSave,
}: AdminEditorDrawerProps) {
  const { t } = useTranslation();

  const [email, setEmail] = useState("");
  const [displayName, setDisplayName] = useState("");
  const [password, setPassword] = useState("");
  const [status, setStatus] = useState("active");
  const [preset, setPreset] =
    useState<AdminAccess["role_preset"]>("mail_admin");
  const [isSuperAdmin, setIsSuperAdmin] = useState(false);
  const [permissions, setPermissions] = useState<string[]>([]);
  const [domainScope, setDomainScope] = useState<"all" | "selected">("all");
  const [allowedDomainIds, setAllowedDomainIds] = useState<number[]>([]);

  useEffect(() => {
    if (!open) return;
    if (editingAdmin) {
      setEmail(editingAdmin.email);
      setDisplayName(editingAdmin.display_name ?? "");
      setPassword("");
      setStatus(editingAdmin.status || "active");
      setPreset(editingAdmin.role_preset);
      setIsSuperAdmin(editingAdmin.is_super_admin);
      setPermissions(
        editingAdmin.is_super_admin
          ? allPermissions
          : [...(editingAdmin.permissions ?? [])],
      );
      setDomainScope(editingAdmin.domain_scope ?? "all");
      setAllowedDomainIds([...(editingAdmin.allowed_domain_ids ?? [])]);
    } else {
      setEmail("");
      setDisplayName("");
      setPassword("");
      setStatus("active");
      setPreset("mail_admin");
      setIsSuperAdmin(false);
      const match = presets.find((p) => p.id === "mail_admin");
      setPermissions([...(match?.permissions ?? [])]);
      setDomainScope("all");
      setAllowedDomainIds([]);
    }
  }, [open, editingAdmin, presets, allPermissions]);

  const applyPreset = (presetId: AdminAccess["role_preset"]) => {
    setPreset(presetId);
    if (presetId === "super_admin") {
      setIsSuperAdmin(true);
      setPermissions(allPermissions);
      setDomainScope("all");
      return;
    }
    setIsSuperAdmin(false);
    const match = presets.find((p) => p.id === presetId);
    if (match) {
      setPermissions([...(match.permissions ?? [])]);
    }
  };

  const permSet = useMemo(() => new Set(permissions), [permissions]);

  const togglePerm = (perm: string, checked: boolean) => {
    setPreset("custom");
    setIsSuperAdmin(false);
    setPermissions((prev) =>
      checked
        ? Array.from(new Set([...prev, perm]))
        : prev.filter((p) => p !== perm),
    );
  };

  const toggleDomainId = (domainId: number, checked: boolean) => {
    setAllowedDomainIds((prev) =>
      checked
        ? Array.from(new Set([...prev, domainId]))
        : prev.filter((id) => id !== domainId),
    );
  };

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!editingAdmin) {
      if (!email.trim()) return;
      if (!validNewPassword(password)) {
        toast.error(t("error.PASSWORD_POLICY_INVALID"));
        return;
      }
    }
    void onSave({
      editingId: editingAdmin?.id,
      email: email.trim(),
      display_name: displayName.trim(),
      password: editingAdmin ? undefined : password,
      role_preset: preset,
      is_super_admin: isSuperAdmin,
      permissions: isSuperAdmin ? allPermissions : permissions,
      domain_scope: isSuperAdmin ? "all" : domainScope,
      allowed_domain_ids:
        isSuperAdmin || domainScope === "all" ? [] : allowedDomainIds,
      status: editingAdmin ? status : undefined,
    });
  };

  return (
    <DetailDrawer
      open={open}
      onOpenChange={onOpenChange}
      width="xl"
      title={
        editingAdmin
          ? t("admins.edit_title", { defaultValue: "编辑管理员与权限" })
          : t("admins.create_title", { defaultValue: "新增管理员" })
      }
      description={
        editingAdmin
          ? editingAdmin.email
          : t("admins.create_desc", {
              defaultValue: "配置管理员登录凭据、RBAC 权限矩阵与域名隔离范围",
            })
      }
      footer={
        <>
          <Button
            type="button"
            variant="outline"
            onClick={() => onOpenChange(false)}
          >
            {t("action.cancel")}
          </Button>
          <Button type="submit" form="admin-editor-form" disabled={saving}>
            {saving ? t("state.loading") : t("action.save")}
          </Button>
        </>
      }
    >
      <form
        id="admin-editor-form"
        onSubmit={handleSubmit}
        className="space-y-6"
      >
        <div className="grid gap-4 sm:grid-cols-2">
          <div className="space-y-1.5">
            <label className="text-xs font-medium text-muted-foreground">
              {t("admins.field_email", { defaultValue: "管理员邮箱" })}
            </label>
            <Input
              type="email"
              value={email}
              onChange={(e) => setEmail(e.target.value)}
              disabled={Boolean(editingAdmin)}
              required
              placeholder="ops@example.com"
            />
          </div>

          <div className="space-y-1.5">
            <label className="text-xs font-medium text-muted-foreground">
              {t("admins.field_display_name", { defaultValue: "显示名称" })}
            </label>
            <Input
              value={displayName}
              onChange={(e) => setDisplayName(e.target.value)}
              placeholder="Ops Admin"
            />
          </div>

          {!editingAdmin ? (
            <div className="space-y-1.5 sm:col-span-2">
              <label className="text-xs font-medium text-muted-foreground">
                {t("admins.field_password", { defaultValue: "初始密码" })}
              </label>
              <Input
                type="password"
                minLength={12}
                maxLength={256}
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                required
                placeholder={t("page.mailboxes.password_hint")}
              />
            </div>
          ) : (
            <div className="space-y-1.5">
              <label className="text-xs font-medium text-muted-foreground">
                {t("page.dashboard.status", { defaultValue: "状态" })}
              </label>
              <Select value={status} onValueChange={setStatus}>
                <SelectTrigger>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="active">{t("status.active")}</SelectItem>
                  <SelectItem value="disabled">
                    {t("status.disabled")}
                  </SelectItem>
                </SelectContent>
              </Select>
            </div>
          )}

          <div className="space-y-1.5">
            <label className="text-xs font-medium text-muted-foreground">
              {t("admins.field_preset", { defaultValue: "角色预设" })}
            </label>
            <Select
              value={preset}
              onValueChange={(v) =>
                applyPreset(v as AdminAccess["role_preset"])
              }
            >
              <SelectTrigger>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {PRESET_ORDER.map((id) => (
                  <SelectItem key={id} value={id}>
                    {t(`admins.preset_${id}`, { defaultValue: id })}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>
        </div>

        {/* Domain Scope */}
        {!isSuperAdmin && (
          <div className="space-y-3 rounded-lg border border-border p-4">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div>
                <h3 className="text-sm font-medium">
                  {t("admins.domain_scope_title", {
                    defaultValue: "域名访问范围",
                  })}
                </h3>
                <p className="text-xs text-muted-foreground">
                  {t("admins.domain_scope_desc", {
                    defaultValue: "限制该管理员仅可操作指定域名下的资产与队列",
                  })}
                </p>
              </div>
              <Select
                value={domainScope}
                onValueChange={(v) => setDomainScope(v as "all" | "selected")}
              >
                <SelectTrigger className="w-40 h-8 text-xs">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="all">
                    {t("admins.scope_all", { defaultValue: "全部域名" })}
                  </SelectItem>
                  <SelectItem value="selected">
                    {t("admins.scope_selected", { defaultValue: "仅授权域名" })}
                  </SelectItem>
                </SelectContent>
              </Select>
            </div>

            {domainScope === "selected" && (
              <div className="grid gap-2 sm:grid-cols-2 pt-2 border-t border-border">
                {domains.length === 0 ? (
                  <p className="text-xs text-muted-foreground">
                    {t("page.domains.empty")}
                  </p>
                ) : (
                  domains.map((d) => (
                    <label
                      key={d.id}
                      className="flex items-center gap-2 text-xs cursor-pointer"
                    >
                      <Checkbox
                        checked={allowedDomainIds.includes(d.id)}
                        onCheckedChange={(checked) =>
                          toggleDomainId(d.id, checked === true)
                        }
                      />
                      <span className="truncate font-mono">{d.fqdn}</span>
                    </label>
                  ))
                )}
              </div>
            )}
          </div>
        )}

        {/* Granular RBAC Matrix */}
        <div className="space-y-3">
          <div>
            <h3 className="text-sm font-medium">
              {t("admins.permissions_matrix", {
                defaultValue: "细粒度权限矩阵",
              })}
            </h3>
            <p className="text-xs text-muted-foreground">
              {isSuperAdmin
                ? t("admins.super_admin_all_perms", {
                    defaultValue: "超级管理员默认拥有全部权限。",
                  })
                : t("admins.permissions_hint", {
                    defaultValue: "勾选调整后将自动切换为自定义角色。",
                  })}
            </p>
          </div>

          <div className="grid gap-3 sm:grid-cols-2">
            {permissionGroups.map(({ group, perms }) => (
              <div
                key={group}
                className="rounded-lg border border-border p-3 space-y-2"
              >
                <div className="text-xs font-semibold text-foreground uppercase tracking-wide">
                  {t(`admins.perm_group_${group}`, { defaultValue: group })}
                </div>
                <div className="space-y-1.5">
                  {perms.map((perm) => (
                    <label
                      key={perm}
                      className="flex items-center gap-2 text-xs cursor-pointer"
                    >
                      <Checkbox
                        disabled={isSuperAdmin}
                        checked={isSuperAdmin || permSet.has(perm)}
                        onCheckedChange={(checked) =>
                          togglePerm(perm, checked === true)
                        }
                      />
                      <span className="font-mono text-muted-foreground">
                        {perm}
                      </span>
                    </label>
                  ))}
                </div>
              </div>
            ))}
          </div>
        </div>
      </form>
    </DetailDrawer>
  );
}
