import { useTranslation } from "react-i18next";
import { useAuth } from "@/app/auth-context";
import { PageHeader } from "@/components/console";
import { BackupOffsiteAdmin } from "@/features/platform/backup-offsite-admin";

export function BackupPage() {
  const { t } = useTranslation();
  const { hasPermission } = useAuth();
  const canManageBackup = hasPermission("backup:manage");
  return (
    <div className="space-y-6">
      <PageHeader
        title={t("system.tab_backup", { defaultValue: "备份与恢复" })}
        description={t("backup.subtitle", {
          defaultValue: "管理本地完整备份任务、历史记录与异地加密备份目标。",
        })}
      />
      <BackupOffsiteAdmin canManage={canManageBackup} />
    </div>
  );
}
