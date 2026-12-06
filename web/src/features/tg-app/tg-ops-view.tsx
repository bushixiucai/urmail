import { useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  Activity,
  CheckCircle2,
  Clock,
  MailPlus,
  RefreshCw,
  ShieldAlert,
} from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { formatH23DateTime, formatH23Time } from "@/lib/format-h23";
import { hapticImpact, hapticSuccess } from "./telegram-sdk";
import { getTgOpsStatus, TgOpsStatus } from "./tg-app-api";

export interface TgOpsViewProps {
  hasMailboxes: boolean;
  onBindMailbox: () => void;
}

export function TgOpsView({ hasMailboxes, onBindMailbox }: TgOpsViewProps) {
  const { t } = useTranslation();
  const errorMessage = useApiErrorMessage();

  const [status, setStatus] = useState<TgOpsStatus | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  const loadStatus = useCallback(
    async (withHaptic = false) => {
      setLoading(true);
      setError(null);
      try {
        const res = await getTgOpsStatus();
        setStatus(res);
        if (withHaptic) hapticSuccess();
      } catch (err: unknown) {
        setError(errorMessage(err));
      } finally {
        setLoading(false);
      }
    },
    [errorMessage],
  );

  useEffect(() => {
    void loadStatus(false);
  }, [loadStatus]);

  const services = Object.entries(status?.service_health ?? {}).sort(
    ([a], [b]) => a.localeCompare(b),
  );

  const isHealthyValue = (val: string) => {
    const low = val.toLowerCase();
    return low === "ok" || low.includes("active") || low === "healthy";
  };

  return (
    <div className="space-y-3 p-3 pb-6">
      <div className="flex items-center justify-between">
        <div className="flex items-center gap-2">
          <Activity className="h-4 w-4 text-[var(--tg-theme-link-color,hsl(var(--primary)))]" />
          <h2 className="text-sm font-semibold">
            {t("tg_app.ops_title", { defaultValue: "平台运维状态（只读）" })}
          </h2>
        </div>
        <Button
          type="button"
          size="sm"
          variant="outline"
          disabled={loading}
          className="h-8 rounded-lg text-xs"
          onClick={() => {
            hapticImpact("light");
            void loadStatus(true);
          }}
        >
          <RefreshCw
            className={`mr-1.5 h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`}
          />
          {t("tg_app.refresh", { defaultValue: "刷新" })}
        </Button>
      </div>

      {error && (
        <div className="flex items-center gap-2 rounded-2xl bg-destructive/10 p-3 text-xs text-destructive">
          <ShieldAlert className="h-4 w-4 shrink-0" />
          <span>{error}</span>
        </div>
      )}

      {loading && !status ? (
        <div className="grid grid-cols-2 gap-2.5">
          <div className="h-20 animate-pulse rounded-2xl bg-[var(--tg-theme-section-bg-color,hsl(var(--card)))]" />
          <div className="h-20 animate-pulse rounded-2xl bg-[var(--tg-theme-section-bg-color,hsl(var(--card)))]" />
        </div>
      ) : status ? (
        <>
          <div className="grid grid-cols-2 gap-2.5">
            <div className="rounded-2xl border border-border/60 bg-[var(--tg-theme-section-bg-color,hsl(var(--card)))] p-3.5">
              <div className="text-[11px] text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
                {t("tg_app.ops_queue_depth", { defaultValue: "邮件队列深度" })}
              </div>
              <div className="mt-1 text-2xl font-semibold tabular-nums">
                {status.queue_depth ?? 0}
              </div>
            </div>
            <div className="rounded-2xl border border-border/60 bg-[var(--tg-theme-section-bg-color,hsl(var(--card)))] p-3.5">
              <div className="text-[11px] text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
                {t("tg_app.ops_deferred", { defaultValue: "延迟投递" })}
              </div>
              <div
                className={`mt-1 text-2xl font-semibold tabular-nums ${
                  (status.deferred_count ?? 0) > 0 ? "text-amber-500" : ""
                }`}
              >
                {status.deferred_count ?? 0}
              </div>
            </div>
          </div>

          <div className="rounded-2xl border border-border/60 bg-[var(--tg-theme-section-bg-color,hsl(var(--card)))] p-3.5">
            <div className="text-[11px] text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
              {t("tg_app.ops_last_backup", { defaultValue: "最近备份状态" })}
            </div>
            <div className="mt-1 flex items-center justify-between gap-2">
              <span className="text-sm font-medium">
                {status.last_backup_status ||
                  t("tg_app.ops_no_backup", { defaultValue: "暂无记录" })}
              </span>
              {status.last_backup_at && (
                <span className="text-[11px] text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
                  {formatH23DateTime(status.last_backup_at)}
                </span>
              )}
            </div>
          </div>

          {services.length > 0 && (
            <div className="rounded-2xl border border-border/60 bg-[var(--tg-theme-section-bg-color,hsl(var(--card)))] p-3.5">
              <div className="mb-2 text-[11px] font-medium text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
                {t("tg_app.ops_services", { defaultValue: "核心服务健康" })}
              </div>
              <div className="divide-y divide-border/50">
                {services.map(([name, val]) => {
                  const ok = isHealthyValue(val);
                  return (
                    <div
                      key={name}
                      className="flex items-center justify-between py-2 text-xs"
                    >
                      <span className="font-mono text-foreground/90">
                        {name}
                      </span>
                      <Badge
                        variant={ok ? "secondary" : "destructive"}
                        className="gap-1 rounded-full px-2 py-0.5 text-[11px]"
                      >
                        {ok && (
                          <CheckCircle2 className="h-3 w-3 text-emerald-500" />
                        )}
                        {val}
                      </Badge>
                    </div>
                  );
                })}
              </div>
            </div>
          )}

          {status.checked_at && (
            <div className="flex items-center justify-center gap-1 text-[11px] text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
              <Clock className="h-3 w-3" />
              <span>
                {t("tg_app.ops_checked_at", {
                  time: formatH23Time(status.checked_at),
                  defaultValue: `更新于 ${formatH23Time(status.checked_at)}`,
                })}
              </span>
            </div>
          )}
        </>
      ) : null}

      {!hasMailboxes && (
        <div className="rounded-2xl border border-dashed border-border/80 bg-[var(--tg-theme-section-bg-color,hsl(var(--card)))] p-4">
          <div className="text-sm font-medium">
            {t("tg_app.ops_panel_only_title", {
              defaultValue: "当前为管理员运维会话",
            })}
          </div>
          <p className="mt-1 text-xs leading-relaxed text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
            {t("tg_app.ops_panel_only_desc", {
              defaultValue:
                "管理员面板身份与个人邮箱相互隔离。如需在 Mini App 中收发邮件，可另外绑定一个邮箱账号。",
            })}
          </p>
          <Button
            type="button"
            variant="outline"
            size="sm"
            className="mt-3 h-9 rounded-xl text-xs"
            onClick={onBindMailbox}
          >
            <MailPlus className="mr-1.5 h-3.5 w-3.5" />
            {t("tg_app.add_mailbox", { defaultValue: "绑定邮箱账号" })}
          </Button>
        </div>
      )}
    </div>
  );
}
