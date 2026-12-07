import { useState } from "react";
import { Link } from "react-router-dom";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  Activity,
  AlertTriangle,
  ArrowUpRight,
  CheckCircle2,
  Circle,
  Globe,
  HardDrive,
  HardDriveDownload,
  Mail,
  RefreshCw,
  ScrollText,
  SendHorizontal,
  ServerCog,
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

  const agentStatus = data?.platform?.agent?.status ?? "unknown";
  const agentBadgeVariant =
    agentStatus === "synced"
      ? "success"
      : agentStatus === "degraded"
        ? "destructive"
        : agentStatus === "pending"
          ? "warning"
          : "secondary";

  const deliveryRateText =
    data?.health?.delivery_24h?.acceptance_rate == null
      ? "—"
      : `${(data.health.delivery_24h.acceptance_rate * 100).toFixed(1)}%`;

  const certWarnings =
    (data?.health?.certificates?.error_count ?? 0) +
    (data?.health?.certificates?.expiring_30d ?? 0);

  return (
    <div className="space-y-6">
      <PageHeader
        title={t("page.dashboard.title", { defaultValue: "运维态势中心" })}
        description={t("page.dashboard.subtitle", {
          defaultValue:
            "实时掌握邮件平台服务健康、资产规模、投递态势与安全审计",
        })}
        badge={
          data?.platform?.version ? (
            <Badge variant="outline" className="font-mono text-xs">
              v{data.platform.version}
            </Badge>
          ) : undefined
        }
        actions={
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

      {/* Top Ops Health Strip */}
      <Card>
        <CardContent className="py-3.5 px-4">
          {isLoading ? (
            <div className="flex flex-wrap gap-4">
              <Skeleton className="h-5 w-36" />
              <Skeleton className="h-5 w-36" />
              <Skeleton className="h-5 w-36" />
            </div>
          ) : (
            <div className="flex flex-wrap items-center gap-x-6 gap-y-2 text-xs">
              <div className="flex items-center gap-2">
                <Activity className="h-3.5 w-3.5 text-muted-foreground" />
                <span className="text-muted-foreground">
                  {t("console.ops.agent", { defaultValue: "配置同步 (Agent)" })}
                  :
                </span>
                <Badge variant={agentBadgeVariant}>
                  {t(`console.ops.agent_${agentStatus}`, {
                    defaultValue: agentStatus,
                  })}
                </Badge>
                {data?.platform?.agent?.applied_generation && (
                  <span className="font-mono text-muted-foreground">
                    {data.platform.agent.applied_generation.slice(0, 8)}
                  </span>
                )}
              </div>

              {canDomains && (
                <Link
                  to="/console/domains"
                  className="flex items-center gap-1.5 hover:underline"
                >
                  <Globe className="h-3.5 w-3.5 text-muted-foreground" />
                  <span className="text-muted-foreground">
                    {t("console.ops.dns_health", { defaultValue: "DNS 状态" })}:
                  </span>
                  {(data?.assets?.domains_attention ?? 0) > 0 ? (
                    <Badge variant="warning">
                      {data?.assets?.domains_attention}{" "}
                      {t("console.ops.attention_needed", {
                        defaultValue: "项异常",
                      })}
                    </Badge>
                  ) : (
                    <Badge variant="success">
                      {t("console.ops.all_healthy", { defaultValue: "正常" })}
                    </Badge>
                  )}
                </Link>
              )}

              {canSystem && (
                <Link
                  to="/console/certificates"
                  className="flex items-center gap-1.5 hover:underline"
                >
                  <ShieldCheck className="h-3.5 w-3.5 text-muted-foreground" />
                  <span className="text-muted-foreground">
                    {t("console.ops.certs", { defaultValue: "TLS 证书" })}:
                  </span>
                  {certWarnings > 0 ? (
                    <Badge variant="warning">
                      {certWarnings}{" "}
                      {t("console.ops.expiring_or_error", {
                        defaultValue: "项预警",
                      })}
                    </Badge>
                  ) : (
                    <Badge variant="success">
                      {t("console.ops.all_healthy", { defaultValue: "正常" })}
                    </Badge>
                  )}
                </Link>
              )}

              {canDelivery && (
                <Link
                  to="/console/delivery"
                  className="flex items-center gap-1.5 hover:underline"
                >
                  <SendHorizontal className="h-3.5 w-3.5 text-muted-foreground" />
                  <span className="text-muted-foreground">
                    {t("console.ops.queue", { defaultValue: "投递队列" })}:
                  </span>
                  <Badge
                    variant={
                      (data?.health?.queue_depth ?? 0) > 20
                        ? "warning"
                        : "secondary"
                    }
                  >
                    {data?.health?.queue_depth ?? "—"}
                  </Badge>
                </Link>
              )}

              {canBackup && (
                <Link
                  to="/console/backup"
                  className="flex items-center gap-1.5 hover:underline"
                >
                  <HardDriveDownload className="h-3.5 w-3.5 text-muted-foreground" />
                  <span className="text-muted-foreground">
                    {t("console.ops.backup", { defaultValue: "最近备份" })}:
                  </span>
                  {data?.health?.last_backup ? (
                    <Badge
                      variant={
                        data.health.last_backup.state === "succeeded" ||
                        data.health.last_backup.state === "completed"
                          ? "success"
                          : data.health.last_backup.state === "failed"
                            ? "destructive"
                            : "secondary"
                      }
                    >
                      {data.health.last_backup.state}
                    </Badge>
                  ) : (
                    <span className="text-muted-foreground">—</span>
                  )}
                </Link>
              )}
            </div>
          )}
        </CardContent>
      </Card>

      {/* Primary Metrics Grid */}
      <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
        <StatCard
          title={t("page.dashboard.domains", { defaultValue: "绑定域名" })}
          value={isLoading ? "—" : (data?.assets?.domains_total ?? 0)}
          icon={Globe}
          to={canDomains ? "/console/domains" : undefined}
          hint={
            isLoading ? null : (
              <>
                <CheckCircle2 className="h-3 w-3 text-[var(--vellum-success-text)]" />
                <span>
                  {data?.assets?.domains_active ?? 0}{" "}
                  {t("status.active", { defaultValue: "活跃" })}
                </span>
                {(data?.assets?.domains_pending ?? 0) > 0 && (
                  <span>
                    · {data?.assets?.domains_pending}{" "}
                    {t("status.pending", { defaultValue: "待验证" })}
                  </span>
                )}
              </>
            )
          }
        />

        <StatCard
          title={t("page.dashboard.mailboxes", { defaultValue: "邮箱账号" })}
          value={isLoading ? "—" : (data?.assets.mailboxes_total ?? 0)}
          icon={Mail}
          to={canMailboxes ? "/console/mailboxes" : undefined}
          hint={
            isLoading ? null : (
              <span>
                {data?.assets.mailboxes_active ?? 0}{" "}
                {t("status.active", { defaultValue: "活跃" })} ·{" "}
                {data?.assets.aliases_total ?? 0}{" "}
                {t("layout.aliases", { defaultValue: "别名" })}
              </span>
            )
          }
        />

        {canDelivery ? (
          <StatCard
            title={t("console.ops.delivery_24h", {
              defaultValue: "24h 投递接受率",
            })}
            value={isLoading ? "—" : deliveryRateText}
            icon={SendHorizontal}
            to="/console/delivery"
            hint={
              isLoading ? null : (
                <span>
                  {data?.health.delivery_24h?.accepted_recipients ?? 0} /{" "}
                  {data?.health.delivery_24h?.terminal_recipients ?? 0}{" "}
                  {t("console.ops.recipients", { defaultValue: "封邮件" })}
                </span>
              )
            }
          />
        ) : (
          <StatCard
            title={t("page.usage.storage", { defaultValue: "存储占用" })}
            value={
              isLoading ? "—" : formatBytes(data?.assets.storage_bytes_used)
            }
            icon={HardDrive}
            hint={
              data?.assets.storage_measured_at
                ? formatH23DateTime(data.assets.storage_measured_at)
                : t("page.usage.unknown")
            }
          />
        )}

        {canReadAdmins ? (
          <StatCard
            title={t("nav.admins", { defaultValue: "管理员与权限" })}
            value={isLoading ? "—" : (data?.assets.admins_total ?? "—")}
            icon={Users}
            to="/console/admins"
            hint={
              <span>
                {t("page.usage.storage", { defaultValue: "磁盘已用" })}:{" "}
                {formatBytes(data?.assets.storage_bytes_used)}
              </span>
            }
          />
        ) : (
          <StatCard
            title={t("page.usage.storage", { defaultValue: "磁盘已用" })}
            value={
              isLoading ? "—" : formatBytes(data?.assets.storage_bytes_used)
            }
            icon={HardDrive}
            hint={
              data?.assets.storage_measured_at
                ? formatH23DateTime(data.assets.storage_measured_at)
                : t("page.usage.unknown")
            }
          />
        )}
      </div>

      {/* Onboarding / Setup Banner */}
      {data && data.needs_setup && (
        <Card className="border-primary/20 bg-primary/5">
          <CardHeader className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
            <div className="space-y-1">
              <CardTitle className="text-base flex items-center gap-2">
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
              </CardTitle>
              <CardDescription>
                {!setupSkipped
                  ? t("setup.wizard.banner_desc", {
                      defaultValue:
                        "检测到当前平台尚未完成邮件域名或首个邮箱配置，可通过向导快速完成预检与初始化。",
                    })
                  : t("page.dashboard.onboarding_desc", {
                      defaultValue: "完成以下步骤即可启用企业邮箱收发服务。",
                    })}
              </CardDescription>
            </div>
            <div className="flex flex-wrap items-center gap-2 shrink-0">
              <Button
                type="button"
                size="sm"
                onClick={() => setWizardOpen(true)}
              >
                <Sparkles className="h-3.5 w-3.5 mr-1.5" />
                {t("setup.wizard.launch", { defaultValue: "启动配置向导" })}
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
          </CardHeader>
          <CardContent className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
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
                to: "/webmail/inbox",
                external: true,
              },
            ].map((step) => {
              const cardClass =
                "flex items-center justify-between gap-2 rounded-md border bg-card p-3 text-sm font-medium hover:bg-muted/40 transition-colors";
              const inner = (
                <>
                  <span className="flex items-center gap-2 min-w-0">
                    {step.done ? (
                      <CheckCircle2 className="h-4 w-4 text-[var(--vellum-success-text)] shrink-0" />
                    ) : (
                      <Circle className="h-4 w-4 text-muted-foreground shrink-0" />
                    )}
                    <span className="truncate">{step.label}</span>
                  </span>
                  <ArrowUpRight className="h-3.5 w-3.5 text-muted-foreground shrink-0" />
                </>
              );
              return step.external ? (
                <a key={step.label} href={step.to} className={cardClass}>
                  {inner}
                </a>
              ) : (
                <Link key={step.label} to={step.to} className={cardClass}>
                  {inner}
                </Link>
              );
            })}
          </CardContent>
        </Card>
      )}

      {/* Attention / Quick Actions / Recent Audits */}
      <div className="grid gap-6 lg:grid-cols-3">
        <Card className="lg:col-span-1">
          <CardHeader>
            <CardTitle className="text-base">
              {t("page.dashboard.quick_actions", {
                defaultValue: "常用快捷入口",
              })}
            </CardTitle>
            <CardDescription>
              {t("page.dashboard.quick_actions_desc")}
            </CardDescription>
          </CardHeader>
          <CardContent className="flex flex-wrap gap-2">
            {canDomains && (
              <Button asChild size="sm">
                <Link to="/console/domains">
                  <Globe className="h-3.5 w-3.5 mr-1.5" />
                  {t("page.dashboard.add_domain")}
                </Link>
              </Button>
            )}
            {canMailboxes && (
              <Button asChild size="sm" variant="outline">
                <Link to="/console/mailboxes">
                  <Mail className="h-3.5 w-3.5 mr-1.5" />
                  {t("page.dashboard.create_mailbox")}
                </Link>
              </Button>
            )}
            {canAliases && (
              <Button asChild size="sm" variant="outline">
                <Link to="/console/aliases">{t("page.dashboard.aliases")}</Link>
              </Button>
            )}
            {canSystem && (
              <Button asChild size="sm" variant="outline">
                <Link to="/console/system">
                  <ServerCog className="h-3.5 w-3.5 mr-1.5" />
                  {t("nav.system", { defaultValue: "系统设置与诊断" })}
                </Link>
              </Button>
            )}
          </CardContent>
        </Card>

        {canReadAudit && (
          <Card className="lg:col-span-2">
            <CardHeader className="flex flex-row items-center justify-between space-y-0">
              <div>
                <CardTitle className="text-base flex items-center gap-2">
                  <ScrollText className="h-4 w-4 text-muted-foreground" />
                  {t("page.dashboard.recent_audit", {
                    defaultValue: "近期审计日志",
                  })}
                </CardTitle>
              </div>
              <Button asChild size="sm" variant="ghost">
                <Link to="/console/audit">
                  {t("action.view_all", { defaultValue: "查看全部" })}
                  <ArrowUpRight className="h-3.5 w-3.5 ml-1" />
                </Link>
              </Button>
            </CardHeader>
            <CardContent>
              {!data?.recent_audits || data.recent_audits.length === 0 ? (
                <p className="text-sm text-muted-foreground py-4">
                  {t("page.audit.empty", { defaultValue: "暂无审计记录" })}
                </p>
              ) : (
                <div className="divide-y">
                  {data.recent_audits.map((entry) => (
                    <div
                      key={entry.id}
                      className="py-2.5 flex flex-wrap items-center justify-between gap-2 text-xs"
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
                      <span className="text-muted-foreground tabular-nums">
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

      {(data?.assets?.domains_attention ?? 0) > 0 && canDomains && (
        <InlineAlert
          variant="warning"
          title={t("console.ops.attention_banner_title", {
            defaultValue: "存在需要处理的域名 DNS 异常",
          })}
          message={t("console.ops.attention_banner_desc", {
            count: data?.assets?.domains_attention ?? 0,
            defaultValue: `当前有 ${data?.assets?.domains_attention ?? 0} 个域名存在 DNS 漂移或配置警告，建议尽快核查。`,
          })}
          action={
            <Button asChild size="sm" variant="outline">
              <Link to="/console/domains">
                <AlertTriangle className="h-3.5 w-3.5 mr-1.5" />
                {t("page.domains.fix_dns", { defaultValue: "前往核查" })}
              </Link>
            </Button>
          }
        />
      )}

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
