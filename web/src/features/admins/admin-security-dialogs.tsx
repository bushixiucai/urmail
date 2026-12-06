import { useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";
import { KeyRound } from "lucide-react";
import { validNewPassword } from "@/lib/password-policy";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { ConfirmDialog } from "@/components/ui/notice-dialog";
import { toast } from "@/components/ui/toast";
import type { AdminRecord } from "./admins-page";

interface AdminSecurityDialogsProps {
  passwordTarget: AdminRecord | null;
  onClosePassword: () => void;
  onResetPassword: (id: number, password: string) => Promise<void>;
  resetMfaTarget: AdminRecord | null;
  onCloseResetMfa: () => void;
  onResetMfa: (id: number) => Promise<void>;
  revokeTarget: AdminRecord | null;
  onCloseRevoke: () => void;
  onRevokeSessions: (id: number) => Promise<void>;
  deleteTarget: AdminRecord | null;
  onCloseDelete: () => void;
  onDeleteAdmin: (id: number) => Promise<void>;
  busy?: boolean;
}

export function AdminSecurityDialogs({
  passwordTarget,
  onClosePassword,
  onResetPassword,
  resetMfaTarget,
  onCloseResetMfa,
  onResetMfa,
  revokeTarget,
  onCloseRevoke,
  onRevokeSessions,
  deleteTarget,
  onCloseDelete,
  onDeleteAdmin,
  busy = false,
}: AdminSecurityDialogsProps) {
  const { t } = useTranslation();
  const [newPassword, setNewPassword] = useState("");

  const handlePasswordSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!passwordTarget) return;
    if (!validNewPassword(newPassword)) {
      toast.error(t("error.PASSWORD_POLICY_INVALID"));
      return;
    }
    void onResetPassword(passwordTarget.id, newPassword).then(() =>
      setNewPassword(""),
    );
  };

  return (
    <>
      <Dialog
        open={passwordTarget !== null}
        onOpenChange={(open) => {
          if (!open) {
            setNewPassword("");
            onClosePassword();
          }
        }}
      >
        <DialogContent className="max-w-sm">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              <KeyRound className="h-4 w-4" />
              {t("admins.reset_password", { defaultValue: "重置管理员密码" })}
            </DialogTitle>
            <DialogDescription>{passwordTarget?.email}</DialogDescription>
          </DialogHeader>
          <form onSubmit={handlePasswordSubmit} className="space-y-4">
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
                onClick={() => {
                  setNewPassword("");
                  onClosePassword();
                }}
              >
                {t("action.cancel")}
              </Button>
              <Button type="submit" disabled={busy}>
                {t("action.confirm", { defaultValue: "确认" })}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      <ConfirmDialog
        open={resetMfaTarget !== null}
        onOpenChange={(open) => !open && onCloseResetMfa()}
        title={t("admins.reset_mfa_title", {
          defaultValue: "重置双因素认证 (MFA)",
        })}
        description={t("admins.reset_mfa_desc", {
          email: resetMfaTarget?.email ?? "",
          defaultValue: `确定清除 ${resetMfaTarget?.email ?? ""} 的 TOTP 与恢复码吗？`,
        })}
        confirmLabel={t("admins.reset_mfa", { defaultValue: "重置 MFA" })}
        destructive
        onConfirm={() =>
          resetMfaTarget ? onResetMfa(resetMfaTarget.id) : Promise.resolve()
        }
      />

      <ConfirmDialog
        open={revokeTarget !== null}
        onOpenChange={(open) => !open && onCloseRevoke()}
        title={t("admins.revoke_sessions_title", {
          defaultValue: "吊销全部活跃会话",
        })}
        description={t("admins.revoke_sessions_desc", {
          email: revokeTarget?.email ?? "",
          defaultValue: `确定强制下线 ${revokeTarget?.email ?? ""} 的所有已登录控制台会话吗？`,
        })}
        confirmLabel={t("admins.revoke_sessions", {
          defaultValue: "吊销会话",
        })}
        destructive
        onConfirm={() =>
          revokeTarget ? onRevokeSessions(revokeTarget.id) : Promise.resolve()
        }
      />

      <ConfirmDialog
        open={deleteTarget !== null}
        onOpenChange={(open) => !open && onCloseDelete()}
        title={t("admins.delete_title", { defaultValue: "移除管理员" })}
        description={t("admins.delete_desc", {
          email: deleteTarget?.email ?? "",
          defaultValue: `确定移除管理员 ${deleteTarget?.email ?? ""} 吗？系统至少保留 1 名活跃超级管理员。`,
        })}
        confirmLabel={t("action.delete")}
        destructive
        onConfirm={() =>
          deleteTarget ? onDeleteAdmin(deleteTarget.id) : Promise.resolve()
        }
      />
    </>
  );
}
