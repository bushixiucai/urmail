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
import { formatFileSize } from "./tg-app-utils";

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

  const localizeServiceName = (name: string) => {
    switch (name) {
      case "database":
        return t("tg_app.ops_svc_database", { defaultValue: "数据库" });
      case "domains":
        return t("tg_app.ops_svc_domains", { defaultValue: "域名服务" });
      case "mailboxes":
        return t("tg_app.ops_svc_mailboxes", { defaultValue: "邮箱服务" });
      case "outbox":
        return t("tg_app.ops_svc_outbox", { defaultValue: "异步事件队列" });
      case "postfix_queue":
        return t("tg_app.ops_svc_postfix_queue", {
          defaultValue: "Postfix 投递队列",
        });
      default:
        return name;
    }
  };

  const localizeServiceValue = (val: string) => {
    const trimmed = val.trim();
    const low = trimmed.toLowerCase();
    if (low === "ok") {
      return t("tg_app.ops_val_ok", { defaultValue: "正常" });
    }
    if (low === "healthy") {
      return t("tg_app.ops_val_healthy", { defaultValue: "健康" });
    }
    if (low === "degraded") {
      return t("tg_app.ops_val_degraded", { defaultValue: "异常" });
    }
    const activeMatch = trimmed.match(/^(\d+)\s+active$/i);
    if (activeMatch) {
      return t("tg_app.ops_val_active_count", {
        count: Number(activeMatch[1]),
        defaultValue: `${activeMatch[1]} 个活跃`,
      });
    }
    const outboxMatch = trimmed.match(/^(\d+)\s+failed,\s+(\d+)\s+pending$/i);
    if (outboxMatch) {
      return t("tg_app.ops_val_outbox_counts", {
        failed: Number(outboxMatch[1]),
        pending: Number(outboxMatch[2]),
        defaultValue: `${outboxMatch[1]} 失败 / ${outboxMatch[2]} 待处理`,
      });
    }
    return trimmed;
  };

  const localizeBackupState = (raw: string) => {
    const trimmed = (raw || "").trim();
    const low = trimmed.toLowerCase();
    if (!trimmed || low === "none") {
      return t("tg_app.ops_no_backup", { defaultValue: "暂无记录" });
    }
    const mapState = (s: string) => {
      switch (s.toLowerCase()) {
        case "success":
          return t("tg_app.ops_backup_success", { defaultValue: "成功" });
        case "failed":
        case "error":
          return t("tg_app.ops_backup_failed", { defaultValue: "失败" });
        case "running":
        case "in_progress":
          return t("tg_app.ops_backup_running", { defaultValue: "进行中" });
        case "uploaded":
          return t("tg_app.ops_backup_uploaded", {
            defaultValue: "已上传异地",
          });
        case "skipped":
          return t("tg_app.ops_backup_skipped", { defaultValue: "已跳过" });
        default:
          return s;
      }
    };
    const m = trimmed.match(/^([^(]+?)\s*\(([^)]+)\)$/);
    if (m) {
      return `${mapState(m[1].trim())}（${mapState(m[2].trim())}）`;
    }
    return mapState(trimmed);
  };

  const hasResources =
    status != null &&
    (typeof status.domains === "number" ||
      typeof status.mailboxes === "number" ||
      typeof status.aliases === "number" ||
      typeof status.admins === "number");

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

          {status.delivery_24h && (
            <div className="rounded-2xl border border-border/60 bg-[var(--tg-theme-section-bg-color,hsl(var(--card)))] p-3.5">
              <div className="mb-2 text-[11px] font-medium text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
                {t("tg_app.ops_delivery_24h", {
                  defaultValue: "24 小时投递统计",
                })}
              </div>
              <div className="grid grid-cols-3 gap-2 text-center">
                <div className="rounded-xl bg-muted/40 px-2 py-2">
                  <div className="text-[11px] text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
                    {t("tg_app.ops_delivery_sent", { defaultValue: "已投递" })}
                  </div>
                  <div className="mt-0.5 text-lg font-semibold tabular-nums text-emerald-600 dark:text-emerald-400">
                    {status.delivery_24h.sent}
                  </div>
                </div>
                <div className="rounded-xl bg-muted/40 px-2 py-2">
                  <div className="text-[11px] text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
                    {t("tg_app.ops_delivery_deferred", {
                      defaultValue: "延期重试",
                    })}
                  </div>
                  <div
                    className={`mt-0.5 text-lg font-semibold tabular-nums ${
                      status.delivery_24h.deferred > 0 ? "text-amber-500" : ""
                    }`}
                  >
                    {status.delivery_24h.deferred}
                  </div>
                </div>
                <div className="rounded-xl bg-muted/40 px-2 py-2">
                  <div className="text-[11px] text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
                    {t("tg_app.ops_delivery_bounced", {
                      defaultValue: "退信失败",
                    })}
                  </div>
                  <div
                    className={`mt-0.5 text-lg font-semibold tabular-nums ${
                      status.delivery_24h.bounced > 0 ? "text-destructive" : ""
                    }`}
                  >
                    {status.delivery_24h.bounced}
                  </div>
                </div>
              </div>
            </div>
          )}

          {hasResources && (
            <div className="rounded-2xl border border-border/60 bg-[var(--tg-theme-section-bg-color,hsl(var(--card)))] p-3.5">
              <div className="mb-2 text-[11px] font-medium text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
                {t("tg_app.ops_resources", { defaultValue: "平台资源概览" })}
              </div>
              <div className="grid grid-cols-2 gap-x-4 gap-y-2 text-xs">
                {typeof status.domains === "number" && (
                  <div className="flex items-center justify-between">
                    <span className="text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
                      {t("tg_app.ops_res_domains", { defaultValue: "域名" })}
                    </span>
                    <span className="font-semibold tabular-nums">
                      {status.domains}
                    </span>
                  </div>
                )}
                {typeof status.mailboxes === "number" && (
                  <div className="flex items-center justify-between">
                    <span className="text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
                      {t("tg_app.ops_res_mailboxes", {
                        defaultValue: "活跃邮箱",
                      })}
                    </span>
                    <span className="font-semibold tabular-nums">
                      {status.mailboxes}
                    </span>
                  </div>
                )}
                {typeof status.aliases === "number" && (
                  <div className="flex items-center justify-between">
                    <span className="text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
                      {t("tg_app.ops_res_aliases", { defaultValue: "别名" })}
                    </span>
                    <span className="font-semibold tabular-nums">
                      {status.aliases}
                    </span>
                  </div>
                )}
                {typeof status.admins === "number" && (
                  <div className="flex items-center justify-between">
                    <span className="text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
                      {t("tg_app.ops_res_admins", { defaultValue: "管理员" })}
                    </span>
                    <span className="font-semibold tabular-nums">
                      {status.admins}
                    </span>
                  </div>
                )}
                {typeof status.mailbox_storage_bytes === "number" && (
                  <div className="flex items-center justify-between">
                    <span className="text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
                      {t("tg_app.ops_res_storage", {
                        defaultValue: "邮箱已用空间",
                      })}
                    </span>
                    <span className="font-semibold tabular-nums">
                      {formatFileSize(status.mailbox_storage_bytes)}
                    </span>
                  </div>
                )}
                {typeof status.tg_bindings === "number" && (
                  <div className="flex items-center justify-between">
                    <span className="text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
                      {t("tg_app.ops_res_tg_bindings", {
                        defaultValue: "Telegram 绑定",
                      })}
                    </span>
                    <span className="font-semibold tabular-nums">
                      {status.tg_bindings}
                    </span>
                  </div>
                )}
              </div>
            </div>
          )}

          <div className="rounded-2xl border border-border/60 bg-[var(--tg-theme-section-bg-color,hsl(var(--card)))] p-3.5">
            <div className="text-[11px] text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
              {t("tg_app.ops_last_backup", { defaultValue: "最近备份状态" })}
            </div>
            <div className="mt-1 flex items-center justify-between gap-2">
              <span className="text-sm font-medium">
                {localizeBackupState(status.last_backup_status)}
              </span>
              {status.last_backup_at && (
                <span className="text-[11px] text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
                  {formatH23DateTime(status.last_backup_at)}
                </span>
              )}
            </div>
            {(typeof status.last_backup_bytes === "number" &&
              status.last_backup_bytes > 0) ||
            (typeof status.last_backup_duration_ms === "number" &&
              status.last_backup_duration_ms > 0) ? (
              <div className="mt-1.5 flex flex-wrap gap-3 text-[11px] text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
                {typeof status.last_backup_bytes === "number" &&
                  status.last_backup_bytes > 0 && (
                    <span>
                      {t("tg_app.ops_backup_size", {
                        size: formatFileSize(status.last_backup_bytes),
                        defaultValue: `大小 ${formatFileSize(status.last_backup_bytes)}`,
                      })}
                    </span>
                  )}
                {typeof status.last_backup_duration_ms === "number" &&
                  status.last_backup_duration_ms > 0 && (
                    <span>
                      {t("tg_app.ops_backup_duration", {
                        seconds: (
                          status.last_backup_duration_ms / 1000
                        ).toFixed(1),
                        defaultValue: `耗时 ${(status.last_backup_duration_ms / 1000).toFixed(1)}s`,
                      })}
                    </span>
                  )}
              </div>
            ) : null}
            {status.last_backup_error && (
              <div className="mt-1.5 text-[11px] text-destructive">
                {status.last_backup_error}
              </div>
            )}
          </div>

          {status.tls_certs && (
            <div className="rounded-2xl border border-border/60 bg-[var(--tg-theme-section-bg-color,hsl(var(--card)))] p-3.5">
              <div className="mb-2 text-[11px] font-medium text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
                {t("tg_app.ops_tls_certs", { defaultValue: "TLS 证书状态" })}
              </div>
              <div className="grid grid-cols-3 gap-2 text-center">
                <div className="rounded-xl bg-muted/40 px-2 py-2">
                  <div className="text-[11px] text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
                    {t("tg_app.ops_tls_total", { defaultValue: "证书总数" })}
                  </div>
                  <div className="mt-0.5 text-base font-semibold tabular-nums">
                    {status.tls_certs.total}
                  </div>
                </div>
                <div className="rounded-xl bg-muted/40 px-2 py-2">
                  <div className="text-[11px] text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
                    {t("tg_app.ops_tls_expiring", {
                      defaultValue: "14 天内到期",
                    })}
                  </div>
                  <div
                    className={`mt-0.5 text-base font-semibold tabular-nums ${
                      status.tls_certs.expiring_soon > 0 ? "text-amber-500" : ""
                    }`}
                  >
                    {status.tls_certs.expiring_soon}
                  </div>
                </div>
                <div className="rounded-xl bg-muted/40 px-2 py-2">
                  <div className="text-[11px] text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
                    {t("tg_app.ops_tls_errors", { defaultValue: "异常证书" })}
                  </div>
                  <div
                    className={`mt-0.5 text-base font-semibold tabular-nums ${
                      status.tls_certs.error_count > 0 ? "text-destructive" : ""
                    }`}
                  >
                    {status.tls_certs.error_count}
                  </div>
                </div>
              </div>
              {status.tls_certs.next_expiry_at && (
                <div className="mt-2 text-[11px] text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
                  {t("tg_app.ops_tls_next_expiry", {
                    date: formatH23DateTime(status.tls_certs.next_expiry_at),
                    defaultValue: `最近到期：${formatH23DateTime(status.tls_certs.next_expiry_at)}`,
                  })}
                </div>
              )}
            </div>
          )}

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
                      <span className="text-foreground/90">
                        {localizeServiceName(name)}
                      </span>
                      <Badge
                        variant={ok ? "secondary" : "destructive"}
                        className="gap-1 rounded-full px-2 py-0.5 text-[11px]"
                      >
                        {ok && (
                          <CheckCircle2 className="h-3 w-3 text-emerald-500" />
                        )}
                        {localizeServiceValue(val)}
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
