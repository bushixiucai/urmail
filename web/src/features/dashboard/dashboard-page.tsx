import { useEffect, useState } from "react";
import { Link } from "react-router-dom";
import { useTranslation } from "react-i18next";
import {
  Globe,
  Mail,
  Shield,
  CheckCircle2,
  Circle,
  ArrowUpRight,
  AlertCircle,
  Users,
  ScrollText,
  ServerCog,
  Sparkles,
} from "lucide-react";
import { useOptionalAuth } from "@/app/auth-context";
import { getApiErrorKey, request } from "@/lib/api/client";
import { formatH23DateTime } from "@/lib/format-h23";
import { fetchDeploymentPreflight } from "@/features/domains/api";
import type { DeploymentPreflight } from "@/features/domains/types";
import { Badge } from "@/components/ui/badge";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Button } from "@/components/ui/button";
import { DeploymentSetupWizard } from "./deployment-setup-wizard";

function formatBytes(bytes?: number | null): string {
  if (bytes == null || !Number.isFinite(bytes) || bytes < 0) return "—";
  if (bytes === 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let val = bytes;
  let idx = 0;
  while (val >= 1024 && idx < units.length - 1) {
    val /= 1024;
    idx++;
  }
  return `${val >= 100 || idx === 0 ? Math.round(val) : val.toFixed(1)} ${units[idx]}`;
}

interface TenantCurrentData {
  tenant: {
    id: number;
    name: string;
    slug: string;
    status: string;
    created_at: string;
  };
  settings: Record<string, unknown>;
  usage: {
    domains_used: number;
    domains_limit: number;
    mailboxes_used: number;
    mailboxes_limit: number;
    storage_bytes_limit: number;
    storage_bytes_used?: number | null;
    storage_bytes_allocated?: number;
    storage_measured_at?: string | null;
    storage_error?: string | null;
  };
  subscription: {
    plan_code: string;
    plan_name: Record<string, string>;
    status: string;
  };
}

interface AuditPreviewItem {
  id: number;
  action: string;
  actor_email?: string;
  created_at: string;
}

export function DashboardPage() {
  const { t } = useTranslation();
  const auth = useOptionalAuth();
  const canReadAdmins = auth
    ? auth.hasAnyPermission("admins:read", "admins:manage")
    : false;
  const canReadAudit = auth
    ? auth.hasAnyPermission("audit:read", "audit:export")
    : false;
  const canDomains = auth
    ? auth.hasAnyPermission("domains:read", "domains:write")
    : true;
  const canMailboxes = auth
    ? auth.hasAnyPermission("mailboxes:read", "mailboxes:write")
    : true;
  const canAliases = auth
    ? auth.hasAnyPermission("aliases:read", "aliases:write")
    : true;
  const canSystem = auth
    ? auth.hasAnyPermission("system:read", "system:manage")
    : false;

  const [data, setData] = useState<TenantCurrentData | null>(null);
  const [hasActiveDomain, setHasActiveDomain] = useState(false);
  const [preflight, setPreflight] = useState<DeploymentPreflight | null>(null);
  const [wizardOpen, setWizardOpen] = useState(false);
  const [setupSkipped, setSetupSkipped] = useState<boolean>(() => {
    try {
      return window.localStorage.getItem("urmail_setup_wizard_skipped") === "1";
    } catch {
      return false;
    }
  });
  const [refreshKey, setRefreshKey] = useState(0);
  const [adminCount, setAdminCount] = useState<number | null>(null);
  const [recentAudits, setRecentAudits] = useState<AuditPreviewItem[]>([]);
  const [loadError, setLoadError] = useState<string | null>(null);

  useEffect(() => {
    let active = true;
    setLoadError(null);
    Promise.all([
      request<TenantCurrentData>("/api/v1/tenants/current"),
      request<{ domains: { status: string }[] }>("/api/v1/domains").catch(
        () => null,
      ),
      fetchDeploymentPreflight().catch(() => null),
      canReadAdmins
        ? request<{ admins: { id: number }[] }>("/api/v1/admins").catch(
            () => null,
          )
        : Promise.resolve(null),
      canReadAudit
        ? request<{ logs: AuditPreviewItem[] }>(
            "/api/v1/audit/logs?limit=5",
          ).catch(() => null)
        : Promise.resolve(null),
    ])
      .then(([res, domRes, preflightRes, adminsRes, auditRes]) => {
        if (!active) return;
        setData(res);
        setHasActiveDomain(
          Boolean(domRes?.domains?.some((d) => d.status === "active")),
        );
        setPreflight(preflightRes);
        if (adminsRes?.admins) {
          setAdminCount(adminsRes.admins.length);
        }
        if (auditRes?.logs) {
          setRecentAudits(auditRes.logs.slice(0, 5));
        }
      })
      .catch((err: unknown) => {
        if (!active) return;
        const { key, params } = getApiErrorKey(err, "error.REQUEST_FAILED");
        setLoadError(t(key, params));
      });
    return () => {
      active = false;
    };
  }, [t, canReadAdmins, canReadAudit, refreshKey]);

  const handleSkipSetup = () => {
    try {
      window.localStorage.setItem("urmail_setup_wizard_skipped", "1");
    } catch {
      // ignore storage errors
    }
    setSetupSkipped(true);
  };

  const tenantStatus = data?.tenant?.status ?? data?.subscription?.status;

  return (
    <div className="space-y-6">
      <div>
        <h2 className="text-2xl font-bold tracking-tight">
          {t("page.dashboard.title")}
        </h2>
        <p className="text-sm text-muted-foreground">
          {t("page.dashboard.subtitle")}
        </p>
      </div>

      {loadError && (
        <div
          role="alert"
          className="flex items-center gap-2 rounded-lg border border-destructive/40 bg-destructive/10 px-4 py-3 text-sm text-destructive"
        >
          <AlertCircle className="h-4 w-4 shrink-0" />
          <span>{loadError}</span>
        </div>
      )}

      {/* Metrics Cards */}
      <div
        className={`grid gap-4 ${canReadAdmins ? "md:grid-cols-4" : "md:grid-cols-3"}`}
      >
        <Card>
          <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-2">
            <CardTitle className="text-sm font-medium">
              {t("page.dashboard.domains")}
            </CardTitle>
            <Globe className="h-4 w-4 text-muted-foreground" />
          </CardHeader>
          <CardContent>
            <div className="text-2xl font-bold">
              {data?.usage?.domains_used ?? "—"}
              <span className="text-sm font-normal text-muted-foreground ml-1">
                /{" "}
                {data
                  ? data.usage.domains_limit === -1
                    ? "∞"
                    : data.usage.domains_limit
                  : "—"}
              </span>
            </div>
            {(data?.usage?.domains_used ?? 0) > 0 ? (
              hasActiveDomain ? (
                <p className="text-xs text-muted-foreground mt-1 flex items-center gap-1">
                  <CheckCircle2 className="h-3 w-3 text-emerald-500" />
                  {t("page.dashboard.domains_ok")}
                </p>
              ) : (
                <p className="text-xs text-muted-foreground mt-1 flex items-center gap-1">
                  <AlertCircle className="h-3 w-3 text-amber-500" />
                  {t("status.pending")}
                </p>
              )
            ) : (
              <p className="text-xs text-muted-foreground mt-1 flex items-center gap-1">
                <AlertCircle className="h-3 w-3 text-amber-500" />
                {t("page.dashboard.domains_empty_hint", {
                  defaultValue: "尚未绑定域名",
                })}
              </p>
            )}
          </CardContent>
        </Card>

        <Card>
          <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-2">
            <CardTitle className="text-sm font-medium">
              {t("page.dashboard.mailboxes")}
            </CardTitle>
            <Mail className="h-4 w-4 text-muted-foreground" />
          </CardHeader>
          <CardContent>
            <div className="text-2xl font-bold">
              {data?.usage?.mailboxes_used ?? "—"}
              <span className="text-sm font-normal text-muted-foreground ml-1">
                /{" "}
                {data
                  ? data.usage.mailboxes_limit === -1
                    ? "∞"
                    : data.usage.mailboxes_limit
                  : "—"}
              </span>
            </div>
            <p className="text-xs text-muted-foreground mt-1">
              {t("page.dashboard.mailboxes_ok")}
            </p>
          </CardContent>
        </Card>

        <Card>
          <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-2">
            <CardTitle className="text-sm font-medium">
              {t("page.dashboard.plan")}
            </CardTitle>
            <Shield className="h-4 w-4 text-muted-foreground" />
          </CardHeader>
          <CardContent>
            <div className="text-2xl font-bold">
              {data
                ? data.usage.storage_bytes_limit === -1
                  ? "∞"
                  : formatBytes(data.usage.storage_bytes_limit)
                : "—"}
            </div>
            <div className="flex items-center gap-2 mt-1">
              <span className="text-xs text-muted-foreground">
                {t("page.dashboard.status")}:
              </span>
              <Badge
                variant={tenantStatus === "active" ? "success" : "secondary"}
              >
                {t(`status.${tenantStatus}`, {
                  defaultValue: "—",
                })}
              </Badge>
            </div>
          </CardContent>
        </Card>

        {canReadAdmins && (
          <Card>
            <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-2">
              <CardTitle className="text-sm font-medium">
                {t("nav.admins", { defaultValue: "管理员与权限" })}
              </CardTitle>
              <Users className="h-4 w-4 text-muted-foreground" />
            </CardHeader>
            <CardContent>
              <div className="text-2xl font-bold">{adminCount ?? "—"}</div>
              <Link
                to="/admins"
                className="text-xs text-primary hover:underline mt-1 inline-flex items-center gap-1"
              >
                {t("admins.manage_link", { defaultValue: "管理权限" })}
                <ArrowUpRight className="h-3 w-3" />
              </Link>
            </CardContent>
          </Card>
        )}
      </div>

      {data &&
        (data.usage.domains_used === 0 ||
          !hasActiveDomain ||
          data.usage.mailboxes_used === 0 ||
          preflight?.needs_setup) && (
          <Card className="border-primary/20 bg-primary/5">
            <CardHeader className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
              <div className="space-y-1">
                <CardTitle className="text-base flex items-center gap-2">
                  {(!hasActiveDomain || preflight?.needs_setup) &&
                  !setupSkipped ? (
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
                  {(!hasActiveDomain || preflight?.needs_setup) &&
                  !setupSkipped
                    ? t("setup.wizard.banner_desc", {
                        defaultValue:
                          "检测到当前平台尚未配置邮件域名。通过部署向导完成服务器网络预检、域名绑定与首个邮箱创建。",
                      })
                    : t("page.dashboard.onboarding_desc", {
                        defaultValue: "完成以下步骤即可启用企业邮箱收发服务。",
                      })}
                </CardDescription>
              </div>
              {(!hasActiveDomain || preflight?.needs_setup) && (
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
              )}
            </CardHeader>
            <CardContent className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
              {[
                {
                  done: data.usage.domains_used > 0,
                  label: t("page.dashboard.step_add_domain", {
                    defaultValue: "1. 添加域名",
                  }),
                  to: "/domains",
                },
                {
                  done: hasActiveDomain,
                  label: t("page.dashboard.step_verify_dns", {
                    defaultValue: "2. 验证 DNS 记录",
                  }),
                  to: "/domains",
                },
                {
                  done: data.usage.mailboxes_used > 0,
                  label: t("page.dashboard.step_create_mailbox", {
                    defaultValue: "3. 创建邮箱账号",
                  }),
                  to: "/mailboxes",
                },
                {
                  done: false,
                  label: t("page.dashboard.step_open_webmail", {
                    defaultValue: "4. 登录网页邮箱",
                  }),
                  to: "/webmail/inbox",
                },
              ].map((step) => (
                <Link
                  key={step.label}
                  to={step.to}
                  className="flex items-center justify-between gap-2 rounded-md border bg-card p-3 text-sm font-medium hover:bg-muted/40 transition-colors"
                >
                  <span className="flex items-center gap-2 min-w-0">
                    {step.done ? (
                      <CheckCircle2 className="h-4 w-4 text-emerald-600 shrink-0" />
                    ) : (
                      <Circle className="h-4 w-4 text-muted-foreground shrink-0" />
                    )}
                    <span className="truncate">{step.label}</span>
                  </span>
                  <ArrowUpRight className="h-3.5 w-3.5 text-muted-foreground shrink-0" />
                </Link>
              ))}
            </CardContent>
          </Card>
        )}

      <Card>
        <CardHeader>
          <CardTitle>{t("page.usage.storage")}</CardTitle>
        </CardHeader>
        <CardContent className="space-y-2 text-sm">
          <p>
            {t("page.usage.used")}:{" "}
            <span className="font-medium">
              {data?.usage.storage_bytes_used == null
                ? t("page.usage.unknown")
                : formatBytes(data.usage.storage_bytes_used)}
            </span>
          </p>
          <p>
            {t("page.usage.allocated")}:{" "}
            <span className="font-medium">
              {data?.usage.storage_bytes_allocated == null
                ? t("page.usage.unknown")
                : formatBytes(data.usage.storage_bytes_allocated)}
            </span>{" "}
            /{" "}
            <span className="font-medium">
              {data?.usage.storage_bytes_limit === -1
                ? "∞"
                : formatBytes(data?.usage.storage_bytes_limit)}
            </span>
          </p>
          <p className="text-xs text-muted-foreground">
            {t("page.usage.measured")}:{" "}
            {data?.usage.storage_measured_at
              ? formatH23DateTime(data.usage.storage_measured_at)
              : t("page.usage.unknown")}
          </p>
          {data?.usage.storage_error && (
            <p role="alert">{t("page.usage.unavailable")}</p>
          )}
        </CardContent>
      </Card>
      {/* Quick Actions */}
      <Card>
        <CardHeader>
          <CardTitle>{t("page.dashboard.quick_actions")}</CardTitle>
          <CardDescription>
            {t("page.dashboard.quick_actions_desc")}
          </CardDescription>
        </CardHeader>
        <CardContent className="flex flex-wrap gap-3">
          {canDomains && (
            <Button asChild>
              <Link to="/domains">
                <Globe className="h-4 w-4 mr-2" />
                {t("page.dashboard.add_domain")}
                <ArrowUpRight className="h-4 w-4 ml-1" />
              </Link>
            </Button>
          )}
          {canMailboxes && (
            <Button asChild variant="outline">
              <Link to="/mailboxes">
                <Mail className="h-4 w-4 mr-2" />
                {t("page.dashboard.create_mailbox")}
                <ArrowUpRight className="h-4 w-4 ml-1" />
              </Link>
            </Button>
          )}
          {canAliases && (
            <Button asChild variant="secondary">
              <Link to="/aliases">
                {t("page.dashboard.aliases")}
                <ArrowUpRight className="h-4 w-4 ml-1" />
              </Link>
            </Button>
          )}
          {canReadAdmins && (
            <Button asChild variant="outline">
              <Link to="/admins">
                <Users className="h-4 w-4 mr-2" />
                {t("nav.admins", { defaultValue: "管理员与权限" })}
                <ArrowUpRight className="h-4 w-4 ml-1" />
              </Link>
            </Button>
          )}
          {canSystem && (
            <Button asChild variant="outline">
              <Link to="/system">
                <ServerCog className="h-4 w-4 mr-2" />
                {t("nav.system", { defaultValue: "系统与运维" })}
                <ArrowUpRight className="h-4 w-4 ml-1" />
              </Link>
            </Button>
          )}
        </CardContent>
      </Card>

      {canReadAudit && recentAudits.length > 0 && (
        <Card>
          <CardHeader className="flex flex-row items-center justify-between">
            <div>
              <CardTitle className="text-base flex items-center gap-2">
                <ScrollText className="h-4 w-4 text-muted-foreground" />
                {t("page.dashboard.recent_audit", {
                  defaultValue: "近期审计日志",
                })}
              </CardTitle>
            </div>
            <Button asChild size="sm" variant="ghost">
              <Link to="/audit">
                {t("action.view_all", { defaultValue: "查看全部" })}
                <ArrowUpRight className="h-3.5 w-3.5 ml-1" />
              </Link>
            </Button>
          </CardHeader>
          <CardContent className="divide-y">
            {recentAudits.map((entry) => (
              <div
                key={entry.id}
                className="py-2 flex flex-wrap items-center justify-between gap-2 text-xs"
              >
                <div className="flex items-center gap-2 min-w-0">
                  <Badge variant="outline" className="font-mono">
                    {entry.action}
                  </Badge>
                  {entry.actor_email && (
                    <span className="text-muted-foreground truncate">
                      {entry.actor_email}
                    </span>
                  )}
                </div>
                <span className="text-muted-foreground">
                  {formatH23DateTime(entry.created_at)}
                </span>
              </div>
            ))}
          </CardContent>
        </Card>
      )}
      <DeploymentSetupWizard
        open={wizardOpen}
        onOpenChange={setWizardOpen}
        onCompleted={() => setRefreshKey((k) => k + 1)}
      />
    </div>
  );
}
