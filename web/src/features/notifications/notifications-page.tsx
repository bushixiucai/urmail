import { useState } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { type ColumnDef } from "@tanstack/react-table";
import { useTranslation } from "react-i18next";
import { Bell, Clock, ScrollText, Settings2 } from "lucide-react";
import { useOptionalAuth } from "@/app/auth-context";
import { request } from "@/lib/api/client";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { formatH23DateTime } from "@/lib/format-h23";
import { consoleQueryKeys } from "@/lib/query/keys";
import {
  ConsoleTabs,
  DataTable,
  InlineAlert,
  PageHeader,
  type ConsoleTabItem,
} from "@/components/console";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { NotificationAdmin } from "@/features/platform/notification-admin";
import { ReminderPolicy } from "@/features/platform/reminder-policy";

type Notice = {
  id: number;
  message_key: string;
  params: Record<string, unknown>;
  channel: string;
  state: string;
  created_at: string;
};

type NotificationsAuditSection = "notifications" | "audit";

export function NotificationsAuditTabs({
  active,
}: {
  active: NotificationsAuditSection;
}) {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const auth = useOptionalAuth();
  const canReadNotifications = auth
    ? auth.hasPermission("notifications:read") ||
      auth.hasPermission("notifications:manage")
    : true;
  const canReadAudit = auth
    ? auth.hasPermission("audit:read") || auth.hasPermission("audit:export")
    : true;

  const tabs: ConsoleTabItem<NotificationsAuditSection>[] = [
    {
      id: "notifications",
      label: t("nav.notifications", { defaultValue: "通知" }),
      icon: Bell,
      hidden: !canReadNotifications,
    },
    {
      id: "audit",
      label: t("nav.audit", { defaultValue: "审计日志" }),
      icon: ScrollText,
      hidden: !canReadAudit,
    },
  ];

  return (
    <ConsoleTabs
      tabs={tabs}
      value={active}
      onChange={(next) => {
        if (next !== active) {
          navigate(
            next === "audit" ? "/console/audit" : "/console/notifications",
          );
        }
      }}
      ariaLabel={t("nav.notifications", { defaultValue: "通知" })}
    />
  );
}

type NotifyTab = "logs" | "channels" | "reminders" | "member";

export function NotificationsPage() {
  const { t } = useTranslation();
  const [searchParams, setSearchParams] = useSearchParams();
  const errorMessage = useApiErrorMessage();
  const auth = useOptionalAuth();
  const canManage = auth ? auth.hasPermission("notifications:manage") : false;

  const canManageMember = Boolean(auth?.hasPermission("plugins:write"));
  const rawTab = searchParams.get("tab") as NotifyTab | null;
  const activeTab: NotifyTab =
    rawTab &&
    ((rawTab === "member" && canManageMember) ||
      ((rawTab === "channels" || rawTab === "reminders") && canManage))
      ? rawTab
      : "logs";

  const [before, setBefore] = useState(0);

  const { data, isLoading, isFetching, error, refetch } = useQuery({
    queryKey: consoleQueryKeys.notifications({ before }),
    queryFn: ({ signal }) =>
      request<{ notifications: Notice[] }>(
        `/api/v1/notifications${before ? `?before=${before}` : ""}`,
        { signal },
      ),
  });

  const rows = data?.notifications ?? [];
  const more = rows.length === 50;

  const tabs: ConsoleTabItem<NotifyTab>[] = [
    {
      id: "logs",
      label: t("notify.tab_logs", { defaultValue: "通知记录" }),
      icon: Bell,
    },
    {
      id: "channels",
      label: t("notify.tab_channels", { defaultValue: "告警与通知通道" }),
      icon: Settings2,
      hidden: !canManage,
    },
    {
      id: "reminders",
      label: t("notify.tab_reminders", { defaultValue: "提醒策略" }),
      icon: Clock,
      hidden: !canManage,
    },
    {
      id: "member",
      label: t("workspace.notifications.member_policy"),
      icon: Bell,
      hidden: !canManageMember,
    },
  ];

  const columns: ColumnDef<Notice, unknown>[] = [
    {
      id: "message",
      header: t("notify.col_message", { defaultValue: "通知内容" }),
      cell: ({ row }) => (
        <span className="text-sm">
          {t(row.original.message_key, row.original.params)}
        </span>
      ),
    },
    {
      id: "channel",
      header: t("notify.col_channel", { defaultValue: "通道" }),
      cell: ({ row }) => (
        <Badge variant="outline">
          {t(`notify.channel.${row.original.channel}`)}
        </Badge>
      ),
    },
    {
      id: "state",
      header: t("page.dashboard.status", { defaultValue: "状态" }),
      cell: ({ row }) => {
        const s = row.original.state;
        return (
          <Badge
            variant={
              s === "delivered" || s === "sent" ? "success" : "secondary"
            }
          >
            {t(`notify.state.${s}`)}
          </Badge>
        );
      },
    },
    {
      id: "created_at",
      header: t("common.created_at", { defaultValue: "时间" }),
      cell: ({ row }) => (
        <span className="text-xs text-muted-foreground tabular-nums">
          {formatH23DateTime(row.original.created_at)}
        </span>
      ),
    },
  ];

  return (
    <div className="space-y-6">
      <PageHeader
        title={t("notify.title")}
        description={t("notify.subtitle", {
          defaultValue: "系统告警记录、通知通道配置与到期提醒策略。",
        })}
      />

      <NotificationsAuditTabs active="notifications" />

      <ConsoleTabs
        tabs={tabs}
        value={activeTab}
        onChange={(next) => setSearchParams({ tab: next }, { replace: true })}
      />

      {activeTab === "logs" && (
        <div className="space-y-4">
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
            data={rows}
            getRowId={(n) => String(n.id)}
            loading={isLoading}
            emptyIcon={<Bell className="h-5 w-5" />}
            emptyTitle={t("notify.empty")}
          />

          <div className="flex gap-2">
            {before > 0 && (
              <Button
                size="sm"
                variant="outline"
                onClick={() => setBefore(0)}
                disabled={isFetching}
              >
                {t("notify.latest")}
              </Button>
            )}
            {more && (
              <Button
                size="sm"
                variant="outline"
                onClick={() => setBefore(rows[rows.length - 1].id)}
                disabled={isFetching}
              >
                {t("notify.older")}
              </Button>
            )}
          </div>
        </div>
      )}

      {activeTab === "member" && <MemberPolicy />}
      {activeTab === "channels" && canManage && <NotificationAdmin />}
      {activeTab === "reminders" && canManage && <ReminderPolicy />}
    </div>
  );
}

interface MemberPolicyRow {
  source_app: string;
  type_id: string;
  default_inapp: boolean;
  mandatory_inapp: boolean;
}
function MemberPolicy() {
  const { t } = useTranslation();
  const client = useQueryClient();
  const key = ["console", "member-notification-policy"];
  const path = "/api/v1/workspace/notification-policy";
  const policies = useQuery({
    queryKey: key,
    queryFn: () => request<{ policies: MemberPolicyRow[] }>(path),
  });
  const save = useMutation({
    mutationFn: (row: MemberPolicyRow) =>
      request(path, { method: "PUT", body: row }),
    onSuccess: () => client.invalidateQueries({ queryKey: key }),
  });
  return (
    <div className="space-y-3">
      {(policies.error || save.error) && (
        <p role="alert" className="text-sm text-destructive">
          {t("workspace.notifications.failed")}
        </p>
      )}
      {policies.data?.policies.map((row) => (
        <div
          key={row.source_app + row.type_id}
          className="flex flex-wrap items-center justify-between gap-3 border-b py-3"
        >
          <div>
            <p className="text-sm font-medium">
              {t("workspace.notifications." + row.type_id, {
                defaultValue: row.type_id,
              })}
            </p>
            <p className="text-xs text-muted-foreground">{row.source_app}</p>
          </div>
          <div className="flex flex-wrap gap-4 text-sm">
            <label>
              <input
                type="checkbox"
                checked={row.default_inapp || row.mandatory_inapp}
                disabled={row.mandatory_inapp || save.isPending}
                onChange={(e) =>
                  save.mutate({ ...row, default_inapp: e.target.checked })
                }
              />{" "}
              {t("workspace.notifications.default_inapp")}
            </label>
            {row.source_app === "core:security" &&
              row.type_id === "security.alert" && (
                <label>
                  <input
                    type="checkbox"
                    checked={row.mandatory_inapp}
                    disabled={save.isPending}
                    onChange={(e) =>
                      save.mutate({ ...row, mandatory_inapp: e.target.checked })
                    }
                  />{" "}
                  {t("workspace.notifications.mandatory")}
                </label>
              )}
          </div>
        </div>
      ))}
    </div>
  );
}
