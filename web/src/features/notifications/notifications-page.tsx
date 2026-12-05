import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { useOptionalAuth } from "@/app/auth-context";
import { request } from "@/lib/api/client";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { formatH23DateTime } from "@/lib/format-h23";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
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
export function NotificationsPage() {
  const { t } = useTranslation(),
    errorMessage = useApiErrorMessage();
  const auth = useOptionalAuth();
  const canManage = auth ? auth.hasPermission("notifications:manage") : false;
  const [rows, setRows] = useState<Notice[]>([]),
    [before, setBefore] = useState(0),
    [more, setMore] = useState(false),
    [busy, setBusy] = useState(true),
    [error, setError] = useState("");
  useEffect(() => {
    const controller = new AbortController();
    setBusy(true);
    void request<{ notifications: Notice[] }>(
      `/api/v1/notifications${before ? `?before=${before}` : ""}`,
      { signal: controller.signal },
    )
      .then((d) => {
        if (!controller.signal.aborted) {
          setRows(d.notifications ?? []);
          setMore((d.notifications ?? []).length === 50);
          setError("");
          setBusy(false);
        }
      })
      .catch((e: unknown) => {
        if (!controller.signal.aborted) {
          setError(errorMessage(e));
          setBusy(false);
        }
      });
    return () => controller.abort();
  }, [before, errorMessage]);
  return (
    <div className="space-y-6">
      <div>
        <h2 className="text-2xl font-bold tracking-tight">
          {t("notify.title")}
        </h2>
        <p className="text-sm text-muted-foreground">
          {t("notify.subtitle", {
            defaultValue: "系统告警与租户通知记录。",
          })}
        </p>
      </div>
      <Card>
        <CardHeader>
          <CardTitle className="text-base">{t("notify.title")}</CardTitle>
        </CardHeader>
        <CardContent className="space-y-4">
          {error && (
            <p role="alert" className="text-sm text-destructive">
              {error}
            </p>
          )}
          {busy ? (
            <p role="status" className="text-sm text-muted-foreground">
              {t("common.loading")}
            </p>
          ) : (
            <ul className="divide-y">
              {rows.map((n) => (
                <li key={n.id} className="space-y-1 py-3">
                  <p className="text-sm">{t(n.message_key, n.params)}</p>
                  <div className="text-xs text-muted-foreground flex flex-wrap items-center gap-2">
                    <Badge variant="outline">
                      {t(`notify.channel.${n.channel}`)}
                    </Badge>
                    <Badge
                      variant={
                        n.state === "delivered" || n.state === "sent"
                          ? "success"
                          : "secondary"
                      }
                    >
                      {t(`notify.state.${n.state}`)}
                    </Badge>
                    <time dateTime={n.created_at}>
                      {formatH23DateTime(n.created_at)}
                    </time>
                  </div>
                </li>
              ))}
            </ul>
          )}
          {!busy && !rows.length && (
            <p className="text-sm text-muted-foreground">{t("notify.empty")}</p>
          )}
          <div className="flex gap-2">
            {before > 0 && (
              <Button
                variant="outline"
                onClick={() => setBefore(0)}
                disabled={busy}
              >
                {t("notify.latest")}
              </Button>
            )}
            {more && (
              <Button
                variant="outline"
                onClick={() => setBefore(rows[rows.length - 1].id)}
                disabled={busy}
              >
                {t("notify.older")}
              </Button>
            )}
          </div>
        </CardContent>
      </Card>
      {canManage && (
        <div className="space-y-6">
          <NotificationAdmin />
          <ReminderPolicy />
        </div>
      )}
    </div>
  );
}
