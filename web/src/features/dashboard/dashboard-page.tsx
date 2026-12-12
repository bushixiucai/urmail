import { useState } from "react";
import { Link } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  AlertTriangle,
  ArrowUpRight,
  AtSign,
  CheckCircle2,
  Circle,
  Database,
  Globe,
  HardDrive,
  HardDriveDownload,
  Mail,
  RefreshCw,
  ScrollText,
  SendHorizontal,
  ServerCog,
  ShieldAlert,
  ShieldCheck,
  Sparkles,
} from "lucide-react";
import { useOptionalAuth } from "@/app/auth-context";
import { request } from "@/lib/api/client";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { formatBytes } from "@/lib/format-bytes";
import { formatH23DateTime } from "@/lib/format-h23";
import { consoleQueryKeys } from "@/lib/query/keys";
import { InlineAlert, PageHeader, StatCard } from "@/components/console";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";
import { cn } from "@/lib/utils";

interface ConsoleOverviewResponse {
  platform: {
    version: string;
    mode: string;
    quarantined: boolean;
    workers_held: boolean;
    db_ok: boolean;
    agent: {
      status: "synced" | "pending" | "degraded" | "unknown";
      desired_generation?: string;
      applied_generation?: string;
      ready: boolean;
      degraded: boolean;
      applied_at?: string;
    };
  };
  assets: {
    domains_total: number;
    domains_active: number;
    domains_pending: number;
    domains_attention: number;
    mailboxes_total: number;
    mailboxes_active: number;
    aliases_total: number;
    admins_total?: number | null;
    storage_bytes_used?: number | null;
    storage_bytes_allocated?: number;
    storage_measured_at?: string | null;
    storage_error?: string | null;
  };
  health: {
    delivery_24h?: {
      acceptance_rate: number | null;
      terminal_recipients: number;
      accepted_recipients: number;
    };
    queue_depth?: number | null;
    certificates?: {
      expiring_30d: number;
      error_count: number;
    };
    last_backup?: {
      state: string;
      started_at?: string;
      finished_at?: string;
      bytes?: number;
    } | null;
  };
  needs_setup: boolean;
  recent_audits?: Array<{
    id: number;
    action: string;
    target_type?: string;
    target_id?: string;
    created_at: string;
  }>;
}

type StatusTone = "healthy" | "warning" | "critical" | "neutral";

interface AttentionItem {
  id: string;
  tone: "warning" | "critical";
  title: string;
  description: string;
  to?: string;
  actionLabel?: string;
}

const DOT_TONE_CLASS: Record<StatusTone, string> = {
  healthy: "bg-[var(--um-success-text)]",
  warning: "bg-[var(--um-warning-text)]",
  critical: "bg-[var(--um-danger-text)]",
  neutral: "bg-muted-foreground/50",
};

const CELL_TONE_CLASS: Record<StatusTone, string> = {
  healthy:
    "border-[var(--console-border,var(--border))] bg-[var(--console-surface,var(--card))]",
  warning: "border-[var(--um-warning-border)] bg-[var(--um-warning-fill)]",
  critical: "border-[var(--um-danger-border)] bg-[var(--um-danger-fill)]",
  neutral:
    "border-[var(--console-border,var(--border))] bg-[var(--console-surface,var(--card))]",
};

const VALUE_TONE_CLASS: Record<StatusTone, string> = {
  healthy: "text-foreground",
  warning: "text-[var(--um-warning-text)]",
  critical: "text-[var(--um-danger-text)]",
  neutral: "text-muted-foreground",
};

const TONE_PRIORITY: Record<StatusTone, number> = {
  neutral: 0,
  healthy: 1,
  warning: 2,
  critical: 3,
};

function combineTones(...tones: StatusTone[]): StatusTone {
  return tones.reduce<StatusTone>(
    (worst, current) =>
      TONE_PRIORITY[current] > TONE_PRIORITY[worst] ? current : worst,
    "neutral",
  );
}

function formatPlatformVersion(version: string): string {
  const trimmed = version.trim();
  if (!trimmed) return "";
  if (/^v\d/i.test(trimmed)) return trimmed;
  if (/^\d+\.\d+(\.\d+)?([+-].*)?$/.test(trimmed)) {
    return `v${trimmed}`;
  }
  return trimmed;
}

export function DashboardPage() {
  const { t } = useTranslation();
  const auth = useOptionalAuth();
  const errorMessage = useApiErrorMessage();

  const canDomains = auth
    ? auth.hasAnyPermission("domains:read", "domains:write")
    : true;
  const canMailboxes = auth
    ? auth.hasAnyPermission("mailboxes:read", "mailboxes:write")
    : true;
  const canAliases = auth
    ? auth.hasAnyPermission("aliases:read", "aliases:write")
    : true;
  const canDelivery = auth
    ? auth.hasAnyPermission("delivery:read", "delivery:manage")
    : false;
  const canSystem = auth
    ? auth.hasAnyPermission("system:read", "system:manage")
    : false;
  const canBackup = auth
    ? auth.hasAnyPermission("backup:read", "backup:manage")
    : false;
  const canReadAudit = auth
    ? auth.hasAnyPermission("audit:read", "audit:export")
    : false;

  const [setupDismissed, setSetupDismissed] = useState<boolean>(() => {
    try {
      return window.localStorage.getItem("urmail_setup_wizard_skipped") === "1";
    } catch {
      return false;
    }
  });

  const { data, isLoading, isFetching, error, refetch } = useQuery({
    queryKey: consoleQueryKeys.overview,
    queryFn: ({ signal }) =>
      request<ConsoleOverviewResponse>("/api/v1/console/overview", { signal }),
    staleTime: 30_000,
  });

  const handleDismissSetup = () => {
    try {
      window.localStorage.setItem("urmail_setup_wizard_skipped", "1");
    } catch {
      // ignore storage errors
    }
    setSetupDismissed(true);
  };

  const dbOk = data?.platform?.db_ok ?? true;
  const dbTone: StatusTone = !data ? "neutral" : dbOk ? "healthy" : "critical";

  const agentStatus = data?.platform?.agent?.status ?? "unknown";
  const agentDegraded =
    Boolean(data?.platform?.agent?.degraded) || agentStatus === "degraded";
  const agentTone: StatusTone = !data
    ? "neutral"
    : agentDegraded
      ? "critical"
      : agentStatus === "synced" && data.platform.agent.ready
        ? "healthy"
        : agentStatus === "pending" || !data.platform.agent.ready
          ? "warning"
          : "neutral";

  const acceptanceRate = data?.health?.delivery_24h?.acceptance_rate;
  const deliveryRateText =
    acceptanceRate == null ? "—" : `${(acceptanceRate * 100).toFixed(1)}%`;
  const deliveryTone: StatusTone =
    acceptanceRate == null
      ? "neutral"
      : acceptanceRate >= 0.95
        ? "healthy"
        : acceptanceRate >= 0.85
          ? "warning"
          : "critical";

  const queueDepth = data?.health?.queue_depth;
  const queueTone: StatusTone =
    queueDepth == null
      ? "neutral"
      : queueDepth === 0
        ? "healthy"
        : queueDepth > 20
          ? "critical"
          : "warning";

  const certErrors = data?.health?.certificates?.error_count ?? 0;
  const certExpiring = data?.health?.certificates?.expiring_30d ?? 0;
  const certWarnings = certErrors + certExpiring;
  const certTone: StatusTone = !data
    ? "neutral"
    : certErrors > 0
      ? "critical"
      : certExpiring > 0
        ? "warning"
        : "healthy";

  const backupState = data?.health?.last_backup?.state;
  const backupTone: StatusTone = !backupState
    ? "neutral"
    : backupState === "success" ||
        backupState === "succeeded" ||
        backupState === "completed"
      ? "healthy"
      : backupState === "failed"
        ? "critical"
        : "warning";

  const dnsTone: StatusTone = !data
    ? "neutral"
    : (data.assets?.domains_attention ?? 0) > 0
      ? "warning"
      : "healthy";

  const runtimeCellTone = combineTones(dbTone, agentTone);
  const mailFlowCellTone = combineTones(deliveryTone, queueTone);
  const securityCellTone = combineTones(
    ...(canSystem ? [certTone] : []),
    ...(canDomains ? [dnsTone] : []),
  );

  const attentionItems: AttentionItem[] = [];
  if (data) {
    if (!data.platform.db_ok) {
      attentionItems.push({
        id: "db-unhealthy",
        tone: "critical",
        title: t("console.ops.alert_db_title", {
          defaultValue: "数据库连接异常",
        }),
        description: t("console.ops.alert_db_desc", {
          defaultValue: "核心数据库健康检查未通过，请立即检查服务状态。",
        }),
        to: canSystem ? "/console/system?tab=diagnostics" : undefined,
        actionLabel: t("console.ops.open_diagnostics", {
          defaultValue: "查看诊断",
        }),
      });
    }
    if (data.platform.quarantined) {
      attentionItems.push({
        id: "quarantined",
        tone: "critical",
        title: t("console.ops.alert_quarantined_title", {
          defaultValue: "平台处于隔离保护模式",
        }),
        description: t("console.ops.alert_quarantined_desc", {
          defaultValue: "平台当前已触发安全隔离，部分投递或写入操作可能受限。",
        }),
        to: canSystem ? "/console/system?tab=diagnostics" : undefined,
        actionLabel: t("console.ops.open_diagnostics", {
          defaultValue: "查看诊断",
        }),
      });
    }
    if (data.platform.workers_held) {
      attentionItems.push({
        id: "workers-held",
        tone: "warning",
        title: t("console.ops.alert_workers_held_title", {
          defaultValue: "后台队列任务已暂停",
        }),
        description: t("console.ops.alert_workers_held_desc", {
          defaultValue: "后台 Worker 当前处于挂起状态，异步任务将延迟处理。",
        }),
        to: canSystem ? "/console/system?tab=diagnostics" : undefined,
        actionLabel: t("console.ops.open_diagnostics", {
          defaultValue: "查看诊断",
        }),
      });
    }
    if (agentDegraded) {
      attentionItems.push({
        id: "agent-degraded",
        tone: "critical",
        title: t("console.ops.alert_agent_title", {
          defaultValue: "系统 Agent 配置同步异常",
        }),
        description: t("console.ops.alert_agent_desc", {
          defaultValue:
            "urmail-agent 当前处于降级状态，系统配置与证书变更可能无法生效。",
        }),
        to: canSystem ? "/console/system?tab=diagnostics" : undefined,
        actionLabel: t("console.ops.open_diagnostics", {
          defaultValue: "查看诊断",
        }),
      });
    }
    if ((data.assets?.domains_attention ?? 0) > 0 && canDomains) {
      attentionItems.push({
        id: "domains-attention",
        tone: "warning",
        title: t("console.ops.attention_banner_title", {
          defaultValue: "存在需要处理的域名 DNS 异常",
        }),
        description: t("console.ops.attention_banner_desc", {
          count: data.assets.domains_attention,
          defaultValue: `当前有 ${data.assets.domains_attention} 个域名存在 DNS 漂移或配置警告，建议尽快核查。`,
        }),
        to: "/console/domains",
        actionLabel: t("page.domains.fix_dns", { defaultValue: "前往核查" }),
      });
    }
    if ((data.health?.queue_depth ?? 0) > 0 && canDelivery) {
      attentionItems.push({
        id: "queue-depth",
        tone: (data.health.queue_depth ?? 0) > 20 ? "critical" : "warning",
        title: t("console.ops.alert_queue_title", {
          defaultValue: "投递队列存在待处理邮件",
        }),
        description: t("console.ops.alert_queue_desc", {
          count: data.health.queue_depth ?? 0,
          defaultValue: `当前队列深度为 ${data.health.queue_depth ?? 0}，可前往投递队列排查延迟或退信原因。`,
        }),
        to: "/console/delivery",
        actionLabel: t("console.ops.view_queue", { defaultValue: "查看队列" }),
      });
    }
    if (certWarnings > 0 && canSystem) {
      attentionItems.push({
        id: "certificates",
        tone: certErrors > 0 ? "critical" : "warning",
        title: t("console.ops.alert_certs_title", {
          defaultValue: "TLS 证书存在到期或签发预警",
        }),
        description: t("console.ops.alert_certs_desc", {
          expiring: certExpiring,
          errors: certErrors,
          defaultValue: `有 ${certErrors} 个证书错误、${certExpiring} 个证书将在 30 天内到期。`,
        }),
        to: "/console/certificates",
        actionLabel: t("console.ops.view_certs", { defaultValue: "管理证书" }),
      });
    }
    if (data.assets?.storage_error) {
      attentionItems.push({
        id: "storage-error",
        tone: "warning",
        title: t("console.ops.alert_storage_title", {
          defaultValue: "存储用量统计异常",
        }),
        description: data.assets.storage_error,
        to: canSystem ? "/console/system?tab=diagnostics" : undefined,
        actionLabel: t("console.ops.open_diagnostics", {
          defaultValue: "查看诊断",
        }),
      });
    }
  }

  const domainsStatus =
    isLoading || !data
      ? "neutral"
      : (data.assets?.domains_attention ?? 0) > 0
        ? "warning"
        : (data.assets?.domains_active ?? 0) > 0
          ? "healthy"
          : "neutral";

  const mailboxesStatus =
    isLoading || !data
      ? "neutral"
      : (data.assets?.mailboxes_active ?? 0) > 0
        ? "healthy"
        : "neutral";

  const quickActionClass =
    "group flex items-center justify-between gap-2 rounded-md px-3 py-2 text-xs font-medium text-foreground/90 transition-colors hover:bg-muted/50 hover:text-foreground";

  return (
    <div className="space-y-5">
      <PageHeader
        title={t("page.dashboard.title", { defaultValue: "运维态势中心" })}
        description={t("page.dashboard.subtitle", {
          defaultValue:
            "实时掌握邮件平台服务健康、资产规模、投递态势与安全审计",
        })}
        badge={
          data?.platform?.version ? (
            <Badge
              variant="outline"
              className="font-mono text-[11px] font-normal tabular-nums border-[var(--console-border,var(--border))] bg-[var(--console-surface,var(--card))]"
            >
              {formatPlatformVersion(data.platform.version)}
            </Badge>
          ) : undefined
        }
        actions={
          <>
            {data?.needs_setup && setupDismissed && (
              <Button
                type="button"
                variant="outline"
                size="sm"
                className="h-8 text-xs"
                onClick={() => setSetupDismissed(false)}
              >
                <Sparkles className="h-3.5 w-3.5 mr-1.5" />
                {t("page.dashboard.onboarding_title", {
                  defaultValue: "开箱配置检查清单",
                })}
              </Button>
            )}
            <Button
              type="button"
              variant="outline"
              size="sm"
              className="h-8 px-2.5 text-xs"
              disabled={isFetching}
              onClick={() => void refetch()}
            >
              <RefreshCw
                className={cn(
                  "h-3.5 w-3.5 mr-1.5",
                  isFetching && "animate-spin",
                )}
              />
              {t("action.refresh", { defaultValue: "刷新" })}
            </Button>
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

      {/* Row 1: 4-Cell Structured Infrastructure Health Grid */}
      <section
        aria-label={t("console.ops.health_strip", {
          defaultValue: "系统健康状态栏",
        })}
      >
        {isLoading ? (
          <div className="grid grid-cols-1 sm:grid-cols-2 xl:grid-cols-4 gap-3">
            <Skeleton className="h-[88px] w-full rounded-lg" />
            <Skeleton className="h-[88px] w-full rounded-lg" />
            <Skeleton className="h-[88px] w-full rounded-lg" />
            <Skeleton className="h-[88px] w-full rounded-lg" />
          </div>
        ) : (
          <div className="grid grid-cols-1 sm:grid-cols-2 xl:grid-cols-4 gap-3">
            {/* Cell 1: Core Runtime (DB + Agent) */}
            <div
              className={cn(
                "rounded-lg border px-3.5 py-3 shadow-[var(--console-shadow-card,none)] flex flex-col justify-between gap-2",
                CELL_TONE_CLASS[runtimeCellTone],
              )}
            >
              <div className="flex items-center justify-between gap-2">
                <span className="inline-flex items-center gap-1.5 text-xs font-medium text-muted-foreground">
                  <Database className="h-3.5 w-3.5 shrink-0" />
                  {t("console.ops.group_runtime", {
                    defaultValue: "核心运行",
                  })}
                </span>
                <span
                  className={cn(
                    "h-2 w-2 rounded-full shrink-0",
                    DOT_TONE_CLASS[runtimeCellTone],
                  )}
                />
              </div>
              <div className="space-y-1.5 text-xs">
                <div className="flex items-center justify-between gap-2">
                  <span className="inline-flex items-center gap-1.5 text-muted-foreground">
                    <span
                      className={cn(
                        "h-1.5 w-1.5 rounded-full shrink-0",
                        DOT_TONE_CLASS[dbTone],
                      )}
                    />
                    {t("console.ops.db", { defaultValue: "数据库" })}
                  </span>
                  <span
                    className={cn(
                      "font-medium tabular-nums",
                      VALUE_TONE_CLASS[dbTone],
                    )}
                  >
                    {dbOk
                      ? t("console.ops.all_healthy", { defaultValue: "正常" })
                      : t("console.ops.unhealthy", { defaultValue: "异常" })}
                  </span>
                </div>
                <div className="flex items-center justify-between gap-2">
                  <span className="inline-flex items-center gap-1.5 text-muted-foreground truncate">
                    <span
                      className={cn(
                        "h-1.5 w-1.5 rounded-full shrink-0",
                        DOT_TONE_CLASS[agentTone],
                      )}
                    />
                    <span className="truncate">
                      {t("console.ops.agent", {
                        defaultValue: "配置同步 (Agent)",
                      })}
                    </span>
                  </span>
                  <span className="inline-flex items-center gap-1.5 shrink-0">
                    <span
                      className={cn(
                        "font-medium tabular-nums",
                        VALUE_TONE_CLASS[agentTone],
                      )}
                    >
                      {t(`console.ops.agent_${agentStatus}`, {
                        defaultValue: agentStatus,
                      })}
                    </span>
                    {data?.platform?.agent?.applied_generation && (
                      <span
                        title={data.platform.agent.applied_generation}
                        className="font-mono text-[11px] tabular-nums text-muted-foreground"
                      >
                        {data.platform.agent.applied_generation.slice(0, 8)}
                      </span>
                    )}
                  </span>
                </div>
              </div>
            </div>

            {/* Cell 2: Mail Flow (24h Rate + Queue) */}
            {canDelivery && (
              <div
                className={cn(
                  "rounded-lg border px-3.5 py-3 shadow-[var(--console-shadow-card,none)] flex flex-col justify-between gap-2",
                  CELL_TONE_CLASS[mailFlowCellTone],
                )}
              >
                <div className="flex items-center justify-between gap-2">
                  <span className="inline-flex items-center gap-1.5 text-xs font-medium text-muted-foreground">
                    <SendHorizontal className="h-3.5 w-3.5 shrink-0" />
                    {t("console.ops.group_mail_flow", {
                      defaultValue: "邮件投递",
                    })}
                  </span>
                  <span
                    className={cn(
                      "h-2 w-2 rounded-full shrink-0",
                      DOT_TONE_CLASS[mailFlowCellTone],
                    )}
                  />
                </div>
                <div className="space-y-1.5 text-xs">
                  <Link
                    to="/console/delivery"
                    className="group flex items-center justify-between gap-2 rounded-sm transition-colors hover:text-foreground"
                  >
                    <span className="inline-flex items-center gap-1.5 text-muted-foreground group-hover:text-foreground">
                      <span
                        className={cn(
                          "h-1.5 w-1.5 rounded-full shrink-0",
                          DOT_TONE_CLASS[deliveryTone],
                        )}
                      />
                      {t("console.ops.delivery_24h", {
                        defaultValue: "24h 投递接受率",
                      })}
                    </span>
                    <span
                      className={cn(
                        "font-medium tabular-nums",
                        VALUE_TONE_CLASS[deliveryTone],
                      )}
                    >
                      {deliveryRateText}
                    </span>
                  </Link>
                  <Link
                    to="/console/delivery"
                    className="group flex items-center justify-between gap-2 rounded-sm transition-colors hover:text-foreground"
                  >
                    <span className="inline-flex items-center gap-1.5 text-muted-foreground group-hover:text-foreground">
                      <span
                        className={cn(
                          "h-1.5 w-1.5 rounded-full shrink-0",
                          DOT_TONE_CLASS[queueTone],
                        )}
                      />
                      {t("console.ops.queue", { defaultValue: "投递队列" })}
                    </span>
                    <span
                      className={cn(
                        "font-medium tabular-nums",
                        VALUE_TONE_CLASS[queueTone],
                      )}
                    >
                      {queueDepth ?? "—"}
                    </span>
                  </Link>
                </div>
              </div>
            )}

            {/* Cell 3: Security (TLS + DNS) */}
            {(canSystem || canDomains) && (
              <div
                className={cn(
                  "rounded-lg border px-3.5 py-3 shadow-[var(--console-shadow-card,none)] flex flex-col justify-between gap-2",
                  CELL_TONE_CLASS[securityCellTone],
                )}
              >
                <div className="flex items-center justify-between gap-2">
                  <span className="inline-flex items-center gap-1.5 text-xs font-medium text-muted-foreground">
                    <ShieldCheck className="h-3.5 w-3.5 shrink-0" />
                    {t("console.ops.group_security", {
                      defaultValue: "安全与解析",
                    })}
                  </span>
                  <span
                    className={cn(
                      "h-2 w-2 rounded-full shrink-0",
                      DOT_TONE_CLASS[securityCellTone],
                    )}
                  />
                </div>
                <div className="space-y-1.5 text-xs">
                  {canSystem && (
                    <Link
                      to="/console/certificates"
                      className="group flex items-center justify-between gap-2 rounded-sm transition-colors hover:text-foreground"
                    >
                      <span className="inline-flex items-center gap-1.5 text-muted-foreground group-hover:text-foreground">
                        <span
                          className={cn(
                            "h-1.5 w-1.5 rounded-full shrink-0",
                            DOT_TONE_CLASS[certTone],
                          )}
                        />
                        {t("console.ops.certs", { defaultValue: "TLS 证书" })}
                      </span>
                      <span
                        className={cn(
                          "font-medium tabular-nums",
                          VALUE_TONE_CLASS[certTone],
                        )}
                      >
                        {certWarnings > 0 ? (
                          <>
                            {certWarnings}{" "}
                            {t("console.ops.expiring_or_error", {
                              defaultValue: "项预警",
                            })}
                          </>
                        ) : (
                          t("console.ops.all_healthy", { defaultValue: "正常" })
                        )}
                      </span>
                    </Link>
                  )}
                  {canDomains && (
                    <Link
                      to="/console/domains"
                      className="group flex items-center justify-between gap-2 rounded-sm transition-colors hover:text-foreground"
                    >
                      <span className="inline-flex items-center gap-1.5 text-muted-foreground group-hover:text-foreground">
                        <span
                          className={cn(
                            "h-1.5 w-1.5 rounded-full shrink-0",
                            DOT_TONE_CLASS[dnsTone],
                          )}
                        />
                        {t("console.ops.dns_health", {
                          defaultValue: "DNS 状态",
                        })}
                      </span>
                      <span
                        className={cn(
                          "font-medium tabular-nums",
                          VALUE_TONE_CLASS[dnsTone],
                        )}
                      >
                        {(data?.assets?.domains_attention ?? 0) > 0 ? (
                          <>
                            {data?.assets?.domains_attention}{" "}
                            {t("console.ops.attention_needed", {
                              defaultValue: "项异常",
                            })}
                          </>
                        ) : (
                          t("console.ops.all_healthy", { defaultValue: "正常" })
                        )}
                      </span>
                    </Link>
                  )}
                </div>
              </div>
            )}

            {/* Cell 4: Recovery (Backup) */}
            {canBackup && (
              <div
                className={cn(
                  "rounded-lg border px-3.5 py-3 shadow-[var(--console-shadow-card,none)] flex flex-col justify-between gap-2",
                  CELL_TONE_CLASS[backupTone],
                )}
              >
                <div className="flex items-center justify-between gap-2">
                  <span className="inline-flex items-center gap-1.5 text-xs font-medium text-muted-foreground">
                    <HardDriveDownload className="h-3.5 w-3.5 shrink-0" />
                    {t("console.ops.group_recovery", {
                      defaultValue: "容灾备份",
                    })}
                  </span>
                  <span
                    className={cn(
                      "h-2 w-2 rounded-full shrink-0",
                      DOT_TONE_CLASS[backupTone],
                    )}
                  />
                </div>
                <div className="space-y-1.5 text-xs">
                  <Link
                    to="/console/backup"
                    className="group flex items-center justify-between gap-2 rounded-sm transition-colors hover:text-foreground"
                  >
                    <span className="inline-flex items-center gap-1.5 text-muted-foreground group-hover:text-foreground">
                      <span
                        className={cn(
                          "h-1.5 w-1.5 rounded-full shrink-0",
                          DOT_TONE_CLASS[backupTone],
                        )}
                      />
                      {t("console.ops.backup", { defaultValue: "最近备份" })}
                    </span>
                    <span
                      className={cn(
                        "font-medium tabular-nums",
                        VALUE_TONE_CLASS[backupTone],
                      )}
                    >
                      {backupState
                        ? t(`dashboard.backup_status.${backupState}`, {
                            defaultValue: backupState,
                          })
                        : "—"}
                    </span>
                  </Link>
                  <div className="flex items-center justify-between gap-2 text-[11px] text-muted-foreground tabular-nums">
                    <span>
                      {data?.health?.last_backup?.finished_at
                        ? formatH23DateTime(data.health.last_backup.finished_at)
                        : data?.health?.last_backup?.started_at
                          ? formatH23DateTime(
                              data.health.last_backup.started_at,
                            )
                          : "—"}
                    </span>
                    {data?.health?.last_backup?.bytes != null && (
                      <span>{formatBytes(data.health.last_backup.bytes)}</span>
                    )}
                  </div>
                </div>
              </div>
            )}
          </div>
        )}
      </section>

      {/* Row 2: 8:4 Priority Grid */}
      <div className="grid grid-cols-1 lg:grid-cols-12 gap-5 items-start">
        {/* Left 8 cols: Needs Attention / Actionable Alerts + Recent Audit Activity */}
        <div className="lg:col-span-8 space-y-5">
          {/* Attention / Alerts Card */}
          <Card className="bg-[var(--console-surface,var(--card))] border-[var(--console-border,var(--border))] shadow-[var(--console-shadow-card,none)]">
            <CardHeader className="px-5 py-4 border-b border-[var(--console-border,var(--border))] flex flex-row items-center justify-between space-y-0">
              <div className="space-y-0.5">
                <CardTitle className="text-[15px] font-semibold tracking-tight flex items-center gap-2">
                  {attentionItems.length > 0 ? (
                    <ShieldAlert className="h-4 w-4 text-[var(--um-warning-text)]" />
                  ) : (
                    <CheckCircle2 className="h-4 w-4 text-[var(--um-success-text)]" />
                  )}
                  {t("console.ops.attention_card_title", {
                    defaultValue: "告警与待办事项",
                  })}
                </CardTitle>
                <CardDescription className="text-xs">
                  {attentionItems.length > 0
                    ? t("console.ops.attention_card_desc_issues", {
                        count: attentionItems.length,
                        defaultValue: `检测到 ${attentionItems.length} 项需要关注的运行状态或配置提醒`,
                      })
                    : t("console.ops.attention_card_desc_ok", {
                        defaultValue: "当前无未处理的系统告警或异常事件",
                      })}
                </CardDescription>
              </div>
              {attentionItems.length > 0 && (
                <Badge variant="warning" className="tabular-nums text-[11px]">
                  {attentionItems.length}
                </Badge>
              )}
            </CardHeader>
            <CardContent className="p-4 space-y-3">
              {isLoading ? (
                <div className="space-y-2">
                  <Skeleton className="h-12 w-full" />
                  <Skeleton className="h-12 w-full" />
                </div>
              ) : attentionItems.length === 0 && !data?.needs_setup ? (
                <div className="flex items-center gap-2.5 rounded-md border border-[var(--um-success-border)] bg-[var(--um-success-fill)] px-3.5 py-2.5 text-xs font-medium text-[var(--um-success-text)]">
                  <CheckCircle2 className="h-4 w-4 shrink-0" />
                  <span>
                    {t("console.ops.all_clear_summary", {
                      defaultValue:
                        "系统运行正常，核心服务、证书与投递通道均处于健康状态。",
                    })}
                  </span>
                </div>
              ) : (
                <div className="space-y-2">
                  {attentionItems.map((item) => (
                    <div
                      key={item.id}
                      className={cn(
                        "flex flex-col gap-2.5 rounded-md border px-3.5 py-3 sm:flex-row sm:items-center sm:justify-between",
                        item.tone === "critical"
                          ? "border-[var(--um-danger-border)] bg-[var(--um-danger-fill)]"
                          : "border-[var(--um-warning-border)] bg-[var(--um-warning-fill)]",
                      )}
                    >
                      <div className="min-w-0 space-y-0.5">
                        <div
                          className={cn(
                            "text-xs font-semibold flex items-center gap-1.5",
                            item.tone === "critical"
                              ? "text-[var(--um-danger-text)]"
                              : "text-[var(--um-warning-text)]",
                          )}
                        >
                          <AlertTriangle className="h-3.5 w-3.5 shrink-0" />
                          <span>{item.title}</span>
                        </div>
                        <p className="text-xs text-muted-foreground leading-relaxed">
                          {item.description}
                        </p>
                      </div>
                      {item.to && item.actionLabel && (
                        <Button
                          asChild
                          size="sm"
                          variant="outline"
                          className="group h-7 px-2.5 text-xs shrink-0 bg-[var(--console-surface,var(--background))]"
                        >
                          <Link to={item.to}>
                            {item.actionLabel}
                            <ArrowUpRight className="h-3.5 w-3.5 ml-1 transition-transform group-hover:translate-x-0.5 group-hover:-translate-y-0.5" />
                          </Link>
                        </Button>
                      )}
                    </div>
                  ))}
                </div>
              )}

              {/* Onboarding / Out-of-Box Checklist when needs_setup */}
              {data?.needs_setup && !setupDismissed && (
                <div className="rounded-md border border-[var(--console-border,var(--border))] bg-[var(--console-surface-subtle,var(--muted))] p-3.5 space-y-3">
                  <div className="flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between">
                    <div className="space-y-0.5">
                      <div className="text-xs font-semibold flex items-center gap-1.5 text-foreground">
                        <Sparkles className="h-3.5 w-3.5 text-primary" />
                        {t("page.dashboard.onboarding_title", {
                          defaultValue: "开箱配置检查清单",
                        })}
                      </div>
                      <p className="text-xs text-muted-foreground">
                        {t("page.dashboard.onboarding_desc", {
                          defaultValue:
                            "完成以下关键步骤即可启用企业邮箱收发与团队协作服务。",
                        })}
                      </p>
                    </div>
                    <div className="flex flex-wrap items-center gap-2 shrink-0">
                      <Button
                        type="button"
                        size="sm"
                        variant="ghost"
                        className="h-7 px-2 text-xs text-muted-foreground"
                        onClick={handleDismissSetup}
                      >
                        {t("setup.wizard.skip", { defaultValue: "暂隐藏" })}
                      </Button>
                    </div>
                  </div>
                  <div className="grid gap-2 sm:grid-cols-2">
                    {[
                      {
                        done: (data?.assets?.domains_total ?? 0) > 0,
                        label: t("page.dashboard.step_add_domain", {
                          defaultValue: "1. 绑定主域名",
                        }),
                        to: "/console/domains",
                        external: false,
                      },
                      {
                        done: (data?.assets?.domains_active ?? 0) > 0,
                        label: t("page.dashboard.step_verify_dns", {
                          defaultValue: "2. 完成 DNS 解析与开通",
                        }),
                        to: "/console/domains",
                        external: false,
                      },
                      {
                        done: (data?.assets?.mailboxes_total ?? 0) > 0,
                        label: t("page.dashboard.step_create_mailbox", {
                          defaultValue: "3. 创建团队成员邮箱",
                        }),
                        to: "/console/mailboxes",
                        external: false,
                      },
                      {
                        done: false,
                        label: t("page.dashboard.step_backup_and_plugins", {
                          defaultValue: "4. 配置备份与插件（可选）",
                        }),
                        to: "/console/backup",
                        external: false,
                      },
                    ].map((step) => {
                      const cardClass =
                        "group flex items-center justify-between gap-2 rounded-md border border-[var(--console-border,var(--border))] bg-[var(--console-surface,var(--card))] px-3 py-2 text-xs font-medium hover:border-foreground/25 transition-colors";
                      const inner = (
                        <>
                          <span className="flex items-center gap-2 min-w-0">
                            {step.done ? (
                              <CheckCircle2 className="h-3.5 w-3.5 text-[var(--um-success-text)] shrink-0" />
                            ) : (
                              <Circle className="h-3.5 w-3.5 text-muted-foreground/70 shrink-0" />
                            )}
                            <span className="truncate">{step.label}</span>
                          </span>
                          <ArrowUpRight className="h-3.5 w-3.5 text-muted-foreground shrink-0 transition-transform group-hover:translate-x-0.5 group-hover:-translate-y-0.5 group-hover:text-foreground" />
                        </>
                      );
                      return step.external ? (
                        <a
                          key={step.label}
                          href={step.to}
                          className={cardClass}
                        >
                          {inner}
                        </a>
                      ) : (
                        <Link
                          key={step.label}
                          to={step.to}
                          className={cardClass}
                        >
                          {inner}
                        </Link>
                      );
                    })}
                  </div>
                </div>
              )}
            </CardContent>
          </Card>

          {/* Recent Audits & Activity Feed Card */}
          {canReadAudit && (
            <Card className="bg-[var(--console-surface,var(--card))] border-[var(--console-border,var(--border))] shadow-[var(--console-shadow-card,none)]">
              <CardHeader className="px-5 py-3.5 border-b border-[var(--console-border,var(--border))] flex flex-row items-center justify-between space-y-0">
                <CardTitle className="text-[15px] font-semibold tracking-tight flex items-center gap-2">
                  <ScrollText className="h-4 w-4 text-muted-foreground" />
                  {t("page.dashboard.recent_audit", {
                    defaultValue: "近期审计日志",
                  })}
                </CardTitle>
                <Button
                  asChild
                  size="sm"
                  variant="ghost"
                  className="group h-7 px-2 text-xs text-muted-foreground hover:text-foreground"
                >
                  <Link to="/console/audit">
                    {t("action.view_all", { defaultValue: "查看全部" })}
                    <ArrowUpRight className="h-3.5 w-3.5 ml-1 transition-transform group-hover:translate-x-0.5 group-hover:-translate-y-0.5" />
                  </Link>
                </Button>
              </CardHeader>
              <CardContent className="p-0">
                {isLoading ? (
                  <div className="p-4 space-y-2">
                    <Skeleton className="h-8 w-full" />
                    <Skeleton className="h-8 w-full" />
                    <Skeleton className="h-8 w-full" />
                  </div>
                ) : !data?.recent_audits || data.recent_audits.length === 0 ? (
                  <p className="text-xs text-muted-foreground px-5 py-6 text-center">
                    {t("page.audit.empty", { defaultValue: "暂无审计记录" })}
                  </p>
                ) : (
                  <div className="divide-y divide-[var(--console-border,var(--border))]">
                    {data.recent_audits.map((entry) => (
                      <div
                        key={entry.id}
                        className="px-5 py-2.5 flex flex-wrap items-center justify-between gap-2 text-xs transition-colors hover:bg-muted/30"
                      >
                        <div className="flex items-center gap-2.5 min-w-0">
                          <Badge
                            variant="outline"
                            className="font-mono text-[11px] font-normal border-[var(--console-border,var(--border))] bg-[var(--console-surface-subtle,var(--background))]"
                          >
                            {entry.action}
                          </Badge>
                          {entry.target_type && (
                            <span className="text-muted-foreground truncate">
                              {entry.target_type} {entry.target_id ?? ""}
                            </span>
                          )}
                        </div>
                        <span className="text-[11px] text-muted-foreground tabular-nums whitespace-nowrap shrink-0">
                          {formatH23DateTime(entry.created_at)}
                        </span>
                      </div>
                    ))}
                  </div>
                )}
              </CardContent>
            </Card>
          )}
        </div>

        {/* Right 4 cols: Core Assets 2x2 Summary + Quick Actions Panel */}
        <div className="lg:col-span-4 space-y-5">
          {/* Core Assets 2x2 Summary */}
          <div className="grid grid-cols-2 gap-3">
            <StatCard
              title={t("page.dashboard.domains", { defaultValue: "绑定域名" })}
              value={
                isLoading
                  ? "—"
                  : `${data?.assets?.domains_active ?? 0} / ${data?.assets?.domains_total ?? 0}`
              }
              icon={Globe}
              status={domainsStatus}
              to={canDomains ? "/console/domains" : undefined}
              hint={
                isLoading ? null : (data?.assets?.domains_pending ?? 0) > 0 ? (
                  <span>
                    {data?.assets?.domains_pending}{" "}
                    {t("status.pending", { defaultValue: "待验证" })}
                  </span>
                ) : (
                  <span>
                    {t("console.ops.active_total", {
                      defaultValue: "活跃 / 总计",
                    })}
                  </span>
                )
              }
            />

            <StatCard
              title={t("page.dashboard.mailboxes", {
                defaultValue: "邮箱账号",
              })}
              value={
                isLoading
                  ? "—"
                  : `${data?.assets?.mailboxes_active ?? 0} / ${data?.assets?.mailboxes_total ?? 0}`
              }
              icon={Mail}
              status={mailboxesStatus}
              to={canMailboxes ? "/console/mailboxes" : undefined}
              hint={
                isLoading ? null : (
                  <span>
                    {t("console.ops.active_total", {
                      defaultValue: "活跃 / 总计",
                    })}
                  </span>
                )
              }
            />

            <StatCard
              title={t("layout.aliases", { defaultValue: "别名" })}
              value={isLoading ? "—" : (data?.assets?.aliases_total ?? 0)}
              icon={AtSign}
              to={canAliases ? "/console/aliases" : undefined}
              hint={
                isLoading ? null : (
                  <span>
                    {t("console.ops.aliases_hint", {
                      defaultValue: "邮件转发与别名",
                    })}
                  </span>
                )
              }
            />

            <StatCard
              title={t("page.usage.storage", { defaultValue: "存储占用" })}
              value={
                isLoading ? "—" : formatBytes(data?.assets?.storage_bytes_used)
              }
              icon={HardDrive}
              hint={
                data?.assets?.storage_measured_at
                  ? formatH23DateTime(data.assets.storage_measured_at)
                  : t("page.usage.unknown")
              }
            />
          </div>

          {/* Quick Actions Panel */}
          <Card className="bg-[var(--console-surface,var(--card))] border-[var(--console-border,var(--border))] shadow-[var(--console-shadow-card,none)]">
            <CardHeader className="px-4 py-3.5 border-b border-[var(--console-border,var(--border))] space-y-0.5">
              <CardTitle className="text-[15px] font-semibold tracking-tight">
                {t("page.dashboard.quick_actions", {
                  defaultValue: "常用快捷入口",
                })}
              </CardTitle>
              <CardDescription className="text-xs">
                {t("page.dashboard.quick_actions_desc", {
                  defaultValue: "快速前往高频管理与运维功能",
                })}
              </CardDescription>
            </CardHeader>
            <CardContent className="p-2 space-y-0.5">
              {canDomains && (
                <Link to="/console/domains" className={quickActionClass}>
                  <span className="flex items-center gap-2.5 min-w-0">
                    <Globe className="h-3.5 w-3.5 text-muted-foreground shrink-0" />
                    <span className="truncate">
                      {t("page.dashboard.add_domain", {
                        defaultValue: "添加域名",
                      })}
                    </span>
                  </span>
                  <ArrowUpRight className="h-3.5 w-3.5 text-muted-foreground/70 shrink-0 transition-transform group-hover:translate-x-0.5 group-hover:-translate-y-0.5 group-hover:text-foreground" />
                </Link>
              )}
              {canMailboxes && (
                <Link to="/console/mailboxes" className={quickActionClass}>
                  <span className="flex items-center gap-2.5 min-w-0">
                    <Mail className="h-3.5 w-3.5 text-muted-foreground shrink-0" />
                    <span className="truncate">
                      {t("page.dashboard.create_mailbox", {
                        defaultValue: "创建邮箱",
                      })}
                    </span>
                  </span>
                  <ArrowUpRight className="h-3.5 w-3.5 text-muted-foreground/70 shrink-0 transition-transform group-hover:translate-x-0.5 group-hover:-translate-y-0.5 group-hover:text-foreground" />
                </Link>
              )}
              {canDelivery && (
                <Link to="/console/delivery" className={quickActionClass}>
                  <span className="flex items-center gap-2.5 min-w-0">
                    <SendHorizontal className="h-3.5 w-3.5 text-muted-foreground shrink-0" />
                    <span className="truncate">
                      {t("console.ops.queue", { defaultValue: "投递队列" })}
                    </span>
                  </span>
                  <ArrowUpRight className="h-3.5 w-3.5 text-muted-foreground/70 shrink-0 transition-transform group-hover:translate-x-0.5 group-hover:-translate-y-0.5 group-hover:text-foreground" />
                </Link>
              )}
              {canSystem && (
                <Link
                  to="/console/system?tab=diagnostics"
                  className={quickActionClass}
                >
                  <span className="flex items-center gap-2.5 min-w-0">
                    <ServerCog className="h-3.5 w-3.5 text-muted-foreground shrink-0" />
                    <span className="truncate">
                      {t("nav.system", { defaultValue: "系统设置与诊断" })}
                    </span>
                  </span>
                  <ArrowUpRight className="h-3.5 w-3.5 text-muted-foreground/70 shrink-0 transition-transform group-hover:translate-x-0.5 group-hover:-translate-y-0.5 group-hover:text-foreground" />
                </Link>
              )}
            </CardContent>
          </Card>
        </div>
      </div>
    </div>
  );
}
