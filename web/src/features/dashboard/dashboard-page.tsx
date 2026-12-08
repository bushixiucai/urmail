import { useState } from "react";
import { Link } from "react-router-dom";
import { useQuery, useQueryClient } from "@tanstack/react-query";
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
  Palette,
  RefreshCw,
  ScrollText,
  SendHorizontal,
  ServerCog,
  ShieldAlert,
  ShieldCheck,
  Sparkles,
  Users,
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
import { DeploymentSetupWizard } from "./deployment-setup-wizard";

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
  healthy: "bg-[var(--vellum-success-text)]",
  warning: "bg-[var(--vellum-warning-text)]",
  critical: "bg-[var(--vellum-danger-text)]",
  neutral: "bg-muted-foreground/50",
};

const PILL_TONE_CLASS: Record<StatusTone, string> = {
  healthy: "border-[var(--console-border,var(--border))] bg-background/50",
  warning:
    "border-[var(--vellum-warning-border)] bg-[var(--vellum-warning-fill)] text-[var(--vellum-warning-text)]",
  critical:
    "border-[var(--vellum-danger-border)] bg-[var(--vellum-danger-fill)] text-[var(--vellum-danger-text)]",
  neutral: "border-[var(--console-border,var(--border))] bg-background/50",
};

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
  const queryClient = useQueryClient();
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
  const canReadAdmins = auth
    ? auth.hasAnyPermission("admins:read", "admins:manage")
    : false;
  const canReadAudit = auth
    ? auth.hasAnyPermission("audit:read", "audit:export")
    : false;
  const canAppearance = auth
    ? auth.hasAnyPermission("appearance:read", "appearance:write")
    : false;

  const [wizardOpen, setWizardOpen] = useState(false);
  const [setupSkipped, setSetupSkipped] = useState<boolean>(() => {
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

  const handleSkipSetup = () => {
    try {
      window.localStorage.setItem("urmail_setup_wizard_skipped", "1");
    } catch {
      // ignore storage errors
    }
    setSetupSkipped(true);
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
            <Badge variant="outline" className="font-mono text-xs">
              {formatPlatformVersion(data.platform.version)}
            </Badge>
          ) : undefined
        }
        actions={
          <>
            {data?.needs_setup && setupSkipped && (
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => setWizardOpen(true)}
              >
                <Sparkles className="h-3.5 w-3.5 mr-1.5" />
                {t("setup.wizard.launch", { defaultValue: "启动配置向导" })}
              </Button>
            )}
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={isFetching}
              onClick={() => void refetch()}
            >
              <RefreshCw
                className={`h-3.5 w-3.5 mr-1.5 ${isFetching ? "animate-spin" : ""}`}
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

      {/* Row 1: Compact System Health Strip */}
      <section
        aria-label={t("console.ops.health_strip", {
          defaultValue: "系统健康状态栏",
        })}
        className="rounded-lg border border-[var(--console-border,var(--border))] bg-[var(--console-surface,var(--card))] p-3"
      >
        {isLoading ? (
          <div className="grid grid-cols-2 gap-2 sm:grid-cols-3 lg:grid-cols-6">
            <Skeleton className="h-8 w-full" />
            <Skeleton className="h-8 w-full" />
            <Skeleton className="h-8 w-full" />
            <Skeleton className="h-8 w-full" />
          </div>
        ) : (
          <div className="flex flex-wrap items-center gap-2">
            {/* DB status */}
            <div
              className={cn(
                "flex items-center gap-2 rounded-md border px-2.5 py-1.5 text-xs",
                PILL_TONE_CLASS[dbTone],
              )}
            >
              <span
                className={cn(
                  "h-2 w-2 rounded-full shrink-0",
                  DOT_TONE_CLASS[dbTone],
                )}
              />
              <Database className="h-3.5 w-3.5 opacity-70 shrink-0" />
              <span className="text-muted-foreground">
                {t("console.ops.db", { defaultValue: "数据库" })}:
              </span>
              <span className="font-medium tabular-nums">
                {dbOk
                  ? t("console.ops.all_healthy", { defaultValue: "正常" })
                  : t("console.ops.unhealthy", { defaultValue: "异常" })}
              </span>
            </div>

            {/* Agent sync status */}
            <div
              className={cn(
                "flex items-center gap-2 rounded-md border px-2.5 py-1.5 text-xs",
                PILL_TONE_CLASS[agentTone],
              )}
            >
              <span
                className={cn(
                  "h-2 w-2 rounded-full shrink-0",
                  DOT_TONE_CLASS[agentTone],
                )}
              />
              <span className="text-muted-foreground">
                {t("console.ops.agent", { defaultValue: "配置同步 (Agent)" })}:
              </span>
              <span className="font-medium">
                {t(`console.ops.agent_${agentStatus}`, {
                  defaultValue: agentStatus,
                })}
              </span>
              {data?.platform?.agent?.applied_generation && (
                <span className="font-mono text-muted-foreground">
                  {data.platform.agent.applied_generation.slice(0, 8)}
                </span>
              )}
            </div>

            {/* 24h Delivery acceptance rate */}
            {canDelivery && (
              <Link
                to="/console/delivery"
                className={cn(
                  "flex items-center gap-2 rounded-md border px-2.5 py-1.5 text-xs transition-colors hover:border-foreground/30",
                  PILL_TONE_CLASS[deliveryTone],
                )}
              >
                <span
                  className={cn(
                    "h-2 w-2 rounded-full shrink-0",
                    DOT_TONE_CLASS[deliveryTone],
                  )}
                />
                <SendHorizontal className="h-3.5 w-3.5 opacity-70 shrink-0" />
                <span className="text-muted-foreground">
                  {t("console.ops.delivery_24h", {
                    defaultValue: "24h 投递接受率",
                  })}
                  :
                </span>
                <span className="font-medium tabular-nums">
                  {deliveryRateText}
                </span>
              </Link>
            )}

            {/* Mail Queue depth */}
            {canDelivery && (
              <Link
                to="/console/delivery"
                className={cn(
                  "flex items-center gap-2 rounded-md border px-2.5 py-1.5 text-xs transition-colors hover:border-foreground/30",
                  PILL_TONE_CLASS[queueTone],
                )}
              >
                <span
                  className={cn(
                    "h-2 w-2 rounded-full shrink-0",
                    DOT_TONE_CLASS[queueTone],
                  )}
                />
                <span className="text-muted-foreground">
                  {t("console.ops.queue", { defaultValue: "投递队列" })}:
                </span>
                <span className="font-medium tabular-nums">
                  {queueDepth ?? "—"}
                </span>
              </Link>
            )}

            {/* Certificates expiring in 30d / errors */}
            {canSystem && (
              <Link
                to="/console/certificates"
                className={cn(
                  "flex items-center gap-2 rounded-md border px-2.5 py-1.5 text-xs transition-colors hover:border-foreground/30",
                  PILL_TONE_CLASS[certTone],
                )}
              >
                <span
                  className={cn(
                    "h-2 w-2 rounded-full shrink-0",
                    DOT_TONE_CLASS[certTone],
                  )}
                />
                <ShieldCheck className="h-3.5 w-3.5 opacity-70 shrink-0" />
                <span className="text-muted-foreground">
                  {t("console.ops.certs", { defaultValue: "TLS 证书" })}:
                </span>
                <span className="font-medium tabular-nums">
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

            {/* Latest backup state */}
            {canBackup && (
              <Link
                to="/console/backup"
                className={cn(
                  "flex items-center gap-2 rounded-md border px-2.5 py-1.5 text-xs transition-colors hover:border-foreground/30",
                  PILL_TONE_CLASS[backupTone],
                )}
              >
                <span
                  className={cn(
                    "h-2 w-2 rounded-full shrink-0",
                    DOT_TONE_CLASS[backupTone],
                  )}
                />
                <HardDriveDownload className="h-3.5 w-3.5 opacity-70 shrink-0" />
                <span className="text-muted-foreground">
                  {t("console.ops.backup", { defaultValue: "最近备份" })}:
                </span>
                <span className="font-medium">
                  {backupState
                    ? t(`dashboard.backup_status.${backupState}`, {
                        defaultValue: backupState,
                      })
                    : "—"}
                </span>
              </Link>
            )}

            {/* DNS Health indicator when domains permission exists */}
            {canDomains && (
              <Link
                to="/console/domains"
                className={cn(
                  "flex items-center gap-2 rounded-md border px-2.5 py-1.5 text-xs transition-colors hover:border-foreground/30",
                  PILL_TONE_CLASS[
                    (data?.assets?.domains_attention ?? 0) > 0
                      ? "warning"
                      : "healthy"
                  ],
                )}
              >
                <span
                  className={cn(
                    "h-2 w-2 rounded-full shrink-0",
                    DOT_TONE_CLASS[
                      (data?.assets?.domains_attention ?? 0) > 0
                        ? "warning"
                        : "healthy"
                    ],
                  )}
                />
                <Globe className="h-3.5 w-3.5 opacity-70 shrink-0" />
                <span className="text-muted-foreground">
                  {t("console.ops.dns_health", { defaultValue: "DNS 状态" })}:
                </span>
                <span className="font-medium tabular-nums">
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
        )}
      </section>

      {/* Row 2: Primary-Secondary Split */}
      <div className="grid grid-cols-1 lg:grid-cols-12 gap-5">
        {/* Left 8 cols: Attention / Alerts + Recent Audits */}
        <div className="lg:col-span-8 space-y-5">
          {/* Attention / Alerts Card */}
          <Card className="bg-[var(--console-surface,var(--card))] border-[var(--console-border,var(--border))]">
            <CardHeader className="pb-3 flex flex-row items-center justify-between space-y-0">
              <div className="space-y-1">
                <CardTitle className="text-base flex items-center gap-2">
                  {attentionItems.length > 0 ? (
                    <ShieldAlert className="h-4 w-4 text-[var(--vellum-warning-text)]" />
                  ) : (
                    <CheckCircle2 className="h-4 w-4 text-[var(--vellum-success-text)]" />
                  )}
                  {t("console.ops.attention_card_title", {
                    defaultValue: "告警与待办事项",
                  })}
                </CardTitle>
                <CardDescription>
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
                <Badge variant="warning" className="tabular-nums">
                  {attentionItems.length}
                </Badge>
              )}
            </CardHeader>
            <CardContent className="space-y-3">
              {isLoading ? (
                <div className="space-y-2">
                  <Skeleton className="h-12 w-full" />
                  <Skeleton className="h-12 w-full" />
                </div>
              ) : attentionItems.length === 0 && !data?.needs_setup ? (
                <div className="flex items-center gap-3 rounded-md border border-[var(--vellum-success-border)] bg-[var(--vellum-success-fill)] px-3.5 py-3 text-sm text-[var(--vellum-success-text)]">
                  <CheckCircle2 className="h-4 w-4 shrink-0" />
                  <span>
                    {t("console.ops.all_clear_summary", {
                      defaultValue:
                        "系统运行正常，核心服务、证书与投递通道均处于健康状态。",
                    })}
                  </span>
                </div>
              ) : (
                <div className="space-y-2.5">
                  {attentionItems.map((item) => (
                    <div
                      key={item.id}
                      className={cn(
                        "flex flex-col gap-2 rounded-md border px-3.5 py-3 sm:flex-row sm:items-center sm:justify-between",
                        item.tone === "critical"
                          ? "border-[var(--vellum-danger-border)] bg-[var(--vellum-danger-fill)]"
                          : "border-[var(--vellum-warning-border)] bg-[var(--vellum-warning-fill)]",
                      )}
                    >
                      <div className="min-w-0 space-y-0.5">
                        <div
                          className={cn(
                            "text-sm font-medium flex items-center gap-1.5",
                            item.tone === "critical"
                              ? "text-[var(--vellum-danger-text)]"
                              : "text-[var(--vellum-warning-text)]",
                          )}
                        >
                          <AlertTriangle className="h-3.5 w-3.5 shrink-0" />
                          <span>{item.title}</span>
                        </div>
                        <p className="text-xs text-muted-foreground">
                          {item.description}
                        </p>
                      </div>
                      {item.to && item.actionLabel && (
                        <Button
                          asChild
                          size="sm"
                          variant="outline"
                          className="shrink-0"
                        >
                          <Link to={item.to}>
                            {item.actionLabel}
                            <ArrowUpRight className="h-3.5 w-3.5 ml-1" />
                          </Link>
                        </Button>
                      )}
                    </div>
                  ))}
                </div>
              )}

              {/* Onboarding / Setup Checklist when needs_setup */}
              {data?.needs_setup && (
                <div className="rounded-md border border-primary/20 bg-primary/5 p-3.5 space-y-3">
                  <div className="flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between">
                    <div className="space-y-0.5">
                      <div className="text-sm font-medium flex items-center gap-1.5">
                        {!setupSkipped ? (
                          <>
                            <Sparkles className="h-4 w-4 text-primary" />
                            {t("setup.wizard.banner_title", {
                              defaultValue: "新部署初始化向导",
                            })}
                          </>
                        ) : (
                          t("page.dashboard.onboarding_title", {
                            defaultValue: "快速开始指南",
                          })
                        )}
                      </div>
                      <p className="text-xs text-muted-foreground">
                        {!setupSkipped
                          ? t("setup.wizard.banner_desc", {
                              defaultValue:
                                "检测到当前平台尚未完成邮件域名或首个邮箱配置，可通过向导快速完成预检与初始化。",
                            })
                          : t("page.dashboard.onboarding_desc", {
                              defaultValue:
                                "完成以下步骤即可启用企业邮箱收发服务。",
                            })}
                      </p>
                    </div>
                    <div className="flex flex-wrap items-center gap-2 shrink-0">
                      <Button
                        type="button"
                        size="sm"
                        onClick={() => setWizardOpen(true)}
                      >
                        <Sparkles className="h-3.5 w-3.5 mr-1.5" />
                        {t("setup.wizard.launch", {
                          defaultValue: "启动配置向导",
                        })}
                      </Button>
                      {!setupSkipped && (
                        <Button
                          type="button"
                          size="sm"
                          variant="ghost"
                          onClick={handleSkipSetup}
                        >
                          {t("setup.wizard.skip", { defaultValue: "暂跳过" })}
                        </Button>
                      )}
                    </div>
                  </div>
                  <div className="grid gap-2 sm:grid-cols-2">
                    {[
                      {
                        done: (data?.assets?.domains_total ?? 0) > 0,
                        label: t("page.dashboard.step_add_domain", {
                          defaultValue: "1. 添加域名",
                        }),
                        to: "/console/domains",
                        external: false,
                      },
                      {
                        done: (data?.assets?.domains_active ?? 0) > 0,
                        label: t("page.dashboard.step_verify_dns", {
                          defaultValue: "2. 验证 DNS 记录",
                        }),
                        to: "/console/domains",
                        external: false,
                      },
                      {
                        done: (data?.assets?.mailboxes_total ?? 0) > 0,
                        label: t("page.dashboard.step_create_mailbox", {
                          defaultValue: "3. 创建邮箱账号",
                        }),
                        to: "/console/mailboxes",
                        external: false,
                      },
                      {
                        done: false,
                        label: t("page.dashboard.step_open_webmail", {
                          defaultValue: "4. 登录网页邮箱",
                        }),
                        to: "/workspace/mail",
                        external: true,
                      },
                    ].map((step) => {
                      const cardClass =
                        "flex items-center justify-between gap-2 rounded-md border bg-card px-3 py-2 text-xs font-medium hover:bg-muted/40 transition-colors";
                      const inner = (
                        <>
                          <span className="flex items-center gap-2 min-w-0">
                            {step.done ? (
                              <CheckCircle2 className="h-3.5 w-3.5 text-[var(--vellum-success-text)] shrink-0" />
                            ) : (
                              <Circle className="h-3.5 w-3.5 text-muted-foreground shrink-0" />
                            )}
                            <span className="truncate">{step.label}</span>
                          </span>
                          <ArrowUpRight className="h-3.5 w-3.5 text-muted-foreground shrink-0" />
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
            <Card className="bg-[var(--console-surface,var(--card))] border-[var(--console-border,var(--border))]">
              <CardHeader className="pb-3 flex flex-row items-center justify-between space-y-0">
                <CardTitle className="text-base flex items-center gap-2">
                  <ScrollText className="h-4 w-4 text-muted-foreground" />
                  {t("page.dashboard.recent_audit", {
                    defaultValue: "近期审计日志",
                  })}
                </CardTitle>
                <Button asChild size="sm" variant="ghost">
                  <Link to="/console/audit">
                    {t("action.view_all", { defaultValue: "查看全部" })}
                    <ArrowUpRight className="h-3.5 w-3.5 ml-1" />
                  </Link>
                </Button>
              </CardHeader>
              <CardContent>
                {isLoading ? (
                  <div className="space-y-2">
                    <Skeleton className="h-8 w-full" />
                    <Skeleton className="h-8 w-full" />
                    <Skeleton className="h-8 w-full" />
                  </div>
                ) : !data?.recent_audits || data.recent_audits.length === 0 ? (
                  <p className="text-sm text-muted-foreground py-4">
                    {t("page.audit.empty", { defaultValue: "暂无审计记录" })}
                  </p>
                ) : (
                  <div className="divide-y">
                    {data.recent_audits.map((entry) => (
                      <div
                        key={entry.id}
                        className="py-2 flex flex-wrap items-center justify-between gap-2 text-xs"
                      >
                        <div className="flex items-center gap-2 min-w-0">
                          <Badge variant="outline" className="font-mono">
                            {entry.action}
                          </Badge>
                          {entry.target_type && (
                            <span className="text-muted-foreground truncate">
                              {entry.target_type} {entry.target_id ?? ""}
                            </span>
                          )}
                        </div>
                        <span className="text-muted-foreground tabular-nums whitespace-nowrap shrink-0">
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
          <Card className="bg-[var(--console-surface,var(--card))] border-[var(--console-border,var(--border))]">
            <CardHeader className="pb-3">
              <CardTitle className="text-base">
                {t("page.dashboard.quick_actions", {
                  defaultValue: "常用快捷入口",
                })}
              </CardTitle>
              <CardDescription>
                {t("page.dashboard.quick_actions_desc", {
                  defaultValue: "快速前往高频管理与运维功能",
                })}
              </CardDescription>
            </CardHeader>
            <CardContent className="grid gap-2">
              {canDomains && (
                <Button
                  asChild
                  size="sm"
                  variant="outline"
                  className="justify-between"
                >
                  <Link to="/console/domains">
                    <span className="flex items-center gap-2">
                      <Globe className="h-3.5 w-3.5 text-muted-foreground" />
                      {t("page.dashboard.add_domain", {
                        defaultValue: "添加域名",
                      })}
                    </span>
                    <ArrowUpRight className="h-3.5 w-3.5 text-muted-foreground" />
                  </Link>
                </Button>
              )}
              {canMailboxes && (
                <Button
                  asChild
                  size="sm"
                  variant="outline"
                  className="justify-between"
                >
                  <Link to="/console/mailboxes">
                    <span className="flex items-center gap-2">
                      <Mail className="h-3.5 w-3.5 text-muted-foreground" />
                      {t("page.dashboard.create_mailbox", {
                        defaultValue: "创建邮箱",
                      })}
                    </span>
                    <ArrowUpRight className="h-3.5 w-3.5 text-muted-foreground" />
                  </Link>
                </Button>
              )}
              {canAppearance && (
                <Button
                  asChild
                  size="sm"
                  variant="outline"
                  className="justify-between"
                >
                  <Link to="/console/appearance/customize">
                    <span className="flex items-center gap-2">
                      <Palette className="h-3.5 w-3.5 text-muted-foreground" />
                      {t("page.dashboard.customize_appearance", {
                        defaultValue: "自定义外观",
                      })}
                    </span>
                    <ArrowUpRight className="h-3.5 w-3.5 text-muted-foreground" />
                  </Link>
                </Button>
              )}
              {canDelivery && (
                <Button
                  asChild
                  size="sm"
                  variant="outline"
                  className="justify-between"
                >
                  <Link to="/console/delivery">
                    <span className="flex items-center gap-2">
                      <SendHorizontal className="h-3.5 w-3.5 text-muted-foreground" />
                      {t("console.ops.queue", { defaultValue: "投递队列" })}
                    </span>
                    <ArrowUpRight className="h-3.5 w-3.5 text-muted-foreground" />
                  </Link>
                </Button>
              )}
              {canSystem && (
                <Button
                  asChild
                  size="sm"
                  variant="outline"
                  className="justify-between"
                >
                  <Link to="/console/system?tab=diagnostics">
                    <span className="flex items-center gap-2">
                      <ServerCog className="h-3.5 w-3.5 text-muted-foreground" />
                      {t("nav.system", { defaultValue: "系统设置与诊断" })}
                    </span>
                    <ArrowUpRight className="h-3.5 w-3.5 text-muted-foreground" />
                  </Link>
                </Button>
              )}
              {canReadAdmins && (
                <Button
                  asChild
                  size="sm"
                  variant="outline"
                  className="justify-between"
                >
                  <Link to="/console/admins">
                    <span className="flex items-center gap-2">
                      <Users className="h-3.5 w-3.5 text-muted-foreground" />
                      {t("nav.admins", { defaultValue: "管理员与权限" })}
                    </span>
                    <ArrowUpRight className="h-3.5 w-3.5 text-muted-foreground" />
                  </Link>
                </Button>
              )}
            </CardContent>
          </Card>
        </div>
      </div>

      <DeploymentSetupWizard
        open={wizardOpen}
        onOpenChange={setWizardOpen}
        onCompleted={() =>
          void queryClient.invalidateQueries({
            queryKey: consoleQueryKeys.overview,
          })
        }
      />
    </div>
  );
}
