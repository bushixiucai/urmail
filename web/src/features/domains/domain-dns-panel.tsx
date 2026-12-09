import { useCallback, useEffect, useRef, useState } from "react";
import { Link } from "react-router-dom";
import { useTranslation } from "react-i18next";
import {
  AlertTriangle,
  ArrowRight,
  CheckCircle2,
  Cloud,
  FileText,
  KeyRound,
  Plus,
  RefreshCw,
  Search,
  Server,
  ShieldAlert,
  Trash2,
} from "lucide-react";
import { useAuth } from "@/app/auth-context";
import { request } from "@/lib/api/client";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { formatH23DateTime } from "@/lib/format-h23";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { ConfirmDialog } from "@/components/ui/notice-dialog";
import {
  bindDomainDNSCredential,
  cancelDNSPlan,
  confirmDNSPlan,
  discoverDomainDNS,
  fetchPlatformDNSCredentials,
  matchPlatformDNSZone,
  previewDNSPlan,
} from "./api";
import { formatOnboardingError } from "./types";
import type {
  DNSConflictAction,
  DNSCredential,
  DNSPlan,
  DNSProviderCredentialsInput,
  DNSSetupMode,
  DiscoveredRecord,
  DomainItem,
  PlatformDNSCredential,
  ZoneMatchResult,
} from "./types";

type Task = {
  id: number;
  domain_id: number;
  status: string;
  step: string;
  attempts: number;
  max_attempts: number;
  error_code?: string;
  next_attempt_at?: string;
};

type DomainProp = Pick<
  DomainItem,
  "id" | "fqdn" | "mode" | "provisioning_state" | "dns_setup_mode"
> & {
  status?: string;
};

type CredentialSource = "platform" | "custom";

type PlanActionIntent = {
  plan?: DNSPlan;
  action: "confirm" | "rollback" | "reconcile" | "abandon" | "revoke";
};

const selectClass =
  "h-9 w-full rounded-md border border-input bg-background px-3 text-sm";

const RECORD_TYPES = ["A", "AAAA", "CNAME", "MX", "TXT", "NS", "SRV", "CAA"];

export function DomainDNSPanel({
  domain,
  onSwitchToOverview,
}: {
  domain: DomainProp;
  onSwitchToOverview?: () => void;
}) {
  const { t } = useTranslation();
  const { hasPermission } = useAuth();
  const canWrite = hasPermission("domains:write");
  const errorMessage = useApiErrorMessage();
  const lifetime = useRef<{ active: boolean; controller: AbortController }>({
    active: true,
    controller: new AbortController(),
  });

  const initialMode: DNSSetupMode =
    domain.dns_setup_mode ??
    (domain.mode === "managed" ? "managed" : "provider");

  const [activeMode, setActiveMode] = useState<DNSSetupMode>(initialMode);
  const [credentials, setCredentials] = useState<DNSCredential[]>([]);
  const [platformCredentials, setPlatformCredentials] = useState<
    PlatformDNSCredential[]
  >([]);
  const [plans, setPlans] = useState<DNSPlan[]>([]);
  const [tasks, setTasks] = useState<Task[]>([]);

  // Provider credential binding state
  const [credSource, setCredSource] = useState<CredentialSource>("platform");
  const [selectedPlatformCredId, setSelectedPlatformCredId] =
    useState<string>("");
  const [zoneMatch, setZoneMatch] = useState<ZoneMatchResult | null>(null);
  const [matchingZone, setMatchingZone] = useState(false);

  const [provider, setProvider] = useState("cloudflare");
  const [zone, setZone] = useState(domain.fqdn);
  const [token, setToken] = useState("");
  const [keyID, setKeyID] = useState("");
  const [keySecret, setKeySecret] = useState("");

  // Provider plan preview options & conflict resolutions
  const [includeDmarc, setIncludeDmarc] = useState(true);
  const [includeAutoconfig, setIncludeAutoconfig] = useState(true);
  const [conflictResolutions, setConflictResolutions] = useState<
    Record<string, DNSConflictAction>
  >({});

  // Managed (NSD) editable table state
  const [managedRecords, setManagedRecords] = useState<DiscoveredRecord[]>([]);
  const [discovering, setDiscovering] = useState(false);
  const [reviewedWebsite, setReviewedWebsite] = useState(false);

  // Action & feedback state
  const [intent, setIntent] = useState<PlanActionIntent | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");

  const domainDisabled = domain.status === "disabled";
  const base = `/api/v1/domains/${domain.id}/dns`;

  const refresh = useCallback(async () => {
    const scope = lifetime.current;
    try {
      const [c, p, jobs, plat] = await Promise.all([
        request<{ credentials: DNSCredential[] }>(`${base}/credentials`, {
          signal: scope.controller.signal,
        }),
        request<{ plans: DNSPlan[] }>(`${base}/plans`, {
          signal: scope.controller.signal,
        }),
        request<{ tasks: Task[] }>("/api/v1/onboarding/tasks", {
          signal: scope.controller.signal,
        }),
        fetchPlatformDNSCredentials(scope.controller.signal).catch(() => []),
      ]);
      if (!scope.active) return;
      setCredentials(c.credentials ?? []);
      setPlans(p.plans ?? []);
      setTasks((jobs.tasks ?? []).filter((job) => job.domain_id === domain.id));
      setPlatformCredentials(plat);
      if (plat.length > 0) {
        setSelectedPlatformCredId((prev) => prev || String(plat[0].id));
      } else {
        setCredSource("custom");
      }
    } catch (err) {
      if (scope.active) setError(errorMessage(err));
    }
  }, [base, domain.id, errorMessage]);

  useEffect(() => {
    const scope = { active: true, controller: new AbortController() };
    lifetime.current = scope;
    void refresh();
    const timer = window.setInterval(() => void refresh(), 10000);
    return () => {
      scope.active = false;
      scope.controller.abort();
      window.clearInterval(timer);
    };
  }, [refresh]);

  const runAction = async (fn: () => Promise<void>, successMsg?: string) => {
    const scope = lifetime.current;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      await fn();
      if (!scope.active) return;
      setNotice(successMsg ?? t("page.dns.saved"));
      setIntent(null);
      await refresh();
    } catch (err) {
      if (scope.active) {
        setIntent(null);
        setError(errorMessage(err));
        await refresh();
      }
    } finally {
      if (scope.active) setBusy(false);
    }
  };

  const handleMatchZone = async () => {
    const credId = Number(selectedPlatformCredId);
    if (!Number.isFinite(credId) || credId <= 0) return;
    setMatchingZone(true);
    setError("");
    try {
      const res = await matchPlatformDNSZone(credId, domain.fqdn);
      setZoneMatch(res);
      if (res.matched && res.zone_name) {
        setZone(res.zone_name);
      }
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setMatchingZone(false);
    }
  };

  const handleBindPlatformCredential = async () => {
    const credId = Number(selectedPlatformCredId);
    if (!Number.isFinite(credId) || credId <= 0) return;
    await runAction(async () => {
      await bindDomainDNSCredential(domain.id, {
        platform_credential_id: credId,
        zone: zone || domain.fqdn,
        auto_verify: true,
      });
    });
  };

  const handleBindCustomCredential = async () => {
    const secret: DNSProviderCredentialsInput =
      provider === "cloudflare"
        ? { api_token: token, token }
        : provider === "dnspod"
          ? { token }
          : { access_key_id: keyID, access_key_secret: keySecret };
    setToken("");
    setKeyID("");
    setKeySecret("");
    await runAction(async () => {
      await bindDomainDNSCredential(domain.id, {
        provider,
        zone: zone || domain.fqdn,
        credentials: secret,
        auto_verify: true,
      });
    });
  };

  const handlePreviewProvider = async (
    overrides?: Record<string, DNSConflictAction>,
  ) => {
    const resolutions = overrides ?? conflictResolutions;
    await runAction(async () => {
      await previewDNSPlan(domain.id, {
        kind: "provider",
        options: {
          include_optional: {
            dmarc: includeDmarc,
            autoconfig: includeAutoconfig,
          },
          conflict_resolutions:
            Object.keys(resolutions).length > 0 ? resolutions : undefined,
        },
      });
    });
  };

  const handleDiscoverManaged = async () => {
    setDiscovering(true);
    setError("");
    try {
      const discovered = await discoverDomainDNS(domain.id);
      setManagedRecords(discovered);
      if (discovered.length === 0) {
        setNotice(t("dns.discover.empty"));
      }
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setDiscovering(false);
    }
  };

  const handleAddManagedRow = () => {
    setManagedRecords((prev) => [
      ...prev,
      { type: "A", name: "@", value: "", ttl: 300 },
    ]);
  };

  const handleUpdateManagedRow = (
    idx: number,
    patch: Partial<DiscoveredRecord>,
  ) => {
    setManagedRecords((prev) =>
      prev.map((row, i) => (i === idx ? { ...row, ...patch } : row)),
    );
  };

  const handleRemoveManagedRow = (idx: number) => {
    setManagedRecords((prev) => prev.filter((_, i) => i !== idx));
  };

  const handlePreviewManaged = async () => {
    await runAction(async () => {
      await previewDNSPlan(domain.id, {
        kind: "managed",
        imported_records: managedRecords,
        reviewed_website_records: reviewedWebsite,
      });
    });
  };

  const handleOneClickConfirm = async (plan: DNSPlan) => {
    await runAction(async () => {
      await confirmDNSPlan(domain.id, plan.id, plan.source_digest);
    });
  };

  const handleOneClickCancel = async (plan: DNSPlan) => {
    await runAction(async () => {
      await cancelDNSPlan(domain.id, plan.id);
    });
  };

  const handleOneClickRetry = async () => {
    await runAction(async () => {
      await request(`/api/v1/domains/${domain.id}/onboarding/retry`, {
        method: "POST",
        body: {},
        signal: lifetime.current.controller.signal,
      });
    });
  };

  const executeIntent = async () => {
    if (!intent) return;
    if (intent.action === "revoke") {
      await runAction(async () => {
        await request(`${base}/credentials`, {
          method: "DELETE",
          signal: lifetime.current.controller.signal,
        });
      });
      return;
    }
    if (!intent.plan) return;
    if (intent.action === "confirm") {
      await handleOneClickConfirm(intent.plan);
      return;
    }
    const targetPlan = intent.plan;
    await runAction(async () => {
      await request(`${base}/plans/${targetPlan.id}/${intent.action}`, {
        method: "POST",
        body: {
          source_digest: targetPlan.source_digest,
          confirm: true,
          confirm_observed: true,
          confirm_unresolved: true,
        },
        signal: lifetime.current.controller.signal,
      });
    });
  };

  const activeCredentials = credentials.filter((c) => c.enabled);

  const modeCards: {
    id: DNSSetupMode;
    title: string;
    desc: string;
    icon: typeof Cloud;
    advanced?: boolean;
  }[] = [
    {
      id: "provider",
      title: t("domain.setup_mode.provider"),
      desc: t("page.dns.delegated_notice"),
      icon: Cloud,
    },
    {
      id: "manual",
      title: t("domain.setup_mode.manual"),
      desc: t("page.dns.kind.manual"),
      icon: FileText,
    },
    {
      id: "managed",
      title: t("domain.setup_mode.managed"),
      desc: t("page.dns.managed_notice"),
      icon: Server,
      advanced: true,
    },
  ];

  const filteredPlans = plans.filter((p) => {
    if (activeMode === "provider") return p.kind === "provider";
    if (activeMode === "managed") return p.kind === "managed";
    return p.kind === "manual";
  });

  const renderPlanList = (list: DNSPlan[]) => (
    <section className="space-y-3" aria-label={t("page.dns.plans")}>
      <h4 className="text-sm font-semibold">{t("page.dns.plans")}</h4>
      {list.length === 0 ? (
        <p className="text-sm text-muted-foreground">
          {t("page.dns.no_plans")}
        </p>
      ) : (
        list.map((plan) => {
          const isExpired = Date.parse(plan.expires_at) <= Date.now();
          const hasUnresolvedConflicts = plan.changes.conflicts.length > 0;
          const conflictKeyOf = (conflict: string) =>
            conflict.trim().split(/\s+/).slice(0, 2).join(" ");
          const allConflictsSelected =
            plan.changes.conflicts.length > 0 &&
            plan.changes.conflicts.every((c) =>
              Boolean(conflictResolutions[conflictKeyOf(c)]),
            );

          const isHistorical = ["canceled", "failed", "rolled_back"].includes(
            plan.status,
          );

          const bodyContent = (
            <>
              {plan.last_error_code && (
                <p className="text-xs text-destructive break-all">
                  {formatOnboardingError(plan.last_error_code, t)}
                </p>
              )}

              {plan.changes.conflicts.length > 0 && (
                <div
                  role="alert"
                  className="rounded-md border border-destructive/30 bg-destructive/10 p-3 space-y-2.5"
                >
                  <div className="flex items-center gap-2 text-xs font-medium text-destructive">
                    <AlertTriangle className="h-4 w-4 shrink-0" />
                    <span>{t("page.dns.conflict")}</span>
                  </div>
                  <div className="space-y-2">
                    {plan.changes.conflicts.map((conflict) => {
                      const cKey = conflictKeyOf(conflict);
                      return (
                        <div
                          key={conflict}
                          className="flex flex-wrap items-center justify-between gap-2 rounded bg-background/80 p-2 text-xs"
                        >
                          <code className="break-all text-foreground">
                            {conflict}
                          </code>
                          {plan.status === "draft" && (
                            <div className="flex items-center gap-2">
                              <span className="text-muted-foreground">
                                {t("dns.conflict.action_label")}:
                              </span>
                              <select
                                className="h-8 rounded-md border border-input bg-background px-2 text-xs"
                                value={conflictResolutions[cKey] ?? ""}
                                onChange={(e) => {
                                  const val = e.target.value as
                                    DNSConflictAction | "";
                                  setConflictResolutions((prev) => {
                                    const next = { ...prev };
                                    if (val) {
                                      next[cKey] = val;
                                    } else {
                                      delete next[cKey];
                                    }
                                    return next;
                                  });
                                }}
                              >
                                <option value="">--</option>
                                <option value="overwrite">
                                  {t("dns.conflict.overwrite")}
                                </option>
                                <option value="merge">
                                  {t("dns.conflict.merge")}
                                </option>
                                <option value="skip">
                                  {t("dns.conflict.skip")}
                                </option>
                              </select>
                            </div>
                          )}
                        </div>
                      );
                    })}
                  </div>
                  {canWrite &&
                    plan.kind === "provider" &&
                    plan.status === "draft" && (
                      <Button
                        type="button"
                        size="sm"
                        variant={allConflictsSelected ? "default" : "outline"}
                        disabled={busy}
                        onClick={() => void handlePreviewProvider()}
                      >
                        <RefreshCw className="h-3.5 w-3.5 mr-1.5" />
                        {t("page.dns.preview_only")}
                      </Button>
                    )}
                </div>
              )}

              <div className="overflow-x-auto rounded border">
                <table className="w-full min-w-[36rem] text-left text-xs">
                  <thead>
                    <tr className="border-b bg-muted/40">
                      <th className="p-2">{t("page.dns.change")}</th>
                      <th className="p-2">{t("page.dns.record")}</th>
                      <th className="p-2">{t("page.dns.before")}</th>
                      <th className="p-2">{t("page.dns.after")}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {plan.changes.actions.length === 0 ? (
                      <tr>
                        <td
                          colSpan={4}
                          className="p-3 text-center text-muted-foreground"
                        >
                          {t("page.dns.no_plans")}
                        </td>
                      </tr>
                    ) : (
                      plan.changes.actions.map((action, index) => {
                        const recType =
                          action.kind === "delete"
                            ? action.before?.type
                            : action.after.type;
                        const recName =
                          action.kind === "delete"
                            ? action.before?.name
                            : action.after.name;
                        return (
                          <tr
                            className="border-b last:border-b-0"
                            key={`${recType}:${recName}:${index}`}
                          >
                            <td className="p-2">
                              <Badge
                                variant={
                                  action.kind === "delete"
                                    ? "destructive"
                                    : "outline"
                                }
                                className="text-[10px]"
                              >
                                {t(`page.dns.change.${action.kind}`, {
                                  defaultValue: action.kind,
                                })}
                              </Badge>
                            </td>
                            <td className="p-2 font-mono break-all">
                              {recType} {recName}
                            </td>
                            <td className="p-2 font-mono max-w-64 break-all text-muted-foreground">
                              {action.before?.value ?? t("page.dns.absent")}
                            </td>
                            <td className="p-2 font-mono max-w-64 break-all">
                              {action.kind === "delete"
                                ? t("page.dns.change.delete")
                                : action.after.value}
                            </td>
                          </tr>
                        );
                      })
                    )}
                  </tbody>
                </table>
              </div>

              {canWrite && (
                <div className="flex flex-wrap gap-2">
                  {plan.status === "draft" && (
                    <Button
                      type="button"
                      size="sm"
                      disabled={busy || isExpired || hasUnresolvedConflicts}
                      onClick={() => void handleOneClickConfirm(plan)}
                    >
                      <CheckCircle2 className="h-3.5 w-3.5 mr-1.5" />
                      {t("page.dns.confirm")}
                    </Button>
                  )}
                  {["draft", "confirmed"].includes(plan.status) && (
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      disabled={busy}
                      onClick={() => void handleOneClickCancel(plan)}
                    >
                      {t("action.cancel")}
                    </Button>
                  )}
                  {plan.status === "completed" && plan.kind !== "manual" && (
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      disabled={busy}
                      onClick={() => setIntent({ plan, action: "rollback" })}
                    >
                      {t("page.dns.rollback")}
                    </Button>
                  )}
                  {plan.status === "uncertain" && (
                    <>
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        disabled={busy}
                        onClick={() => setIntent({ plan, action: "reconcile" })}
                      >
                        {t("page.dns.reconcile")}
                      </Button>
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        disabled={busy}
                        onClick={() => setIntent({ plan, action: "abandon" })}
                      >
                        {t("page.dns.abandon")}
                      </Button>
                    </>
                  )}
                </div>
              )}
            </>
          );

          const headerSummary = (
            <div className="flex flex-wrap items-center justify-between gap-2 w-full">
              <div className="flex flex-wrap items-center gap-2">
                <Badge
                  variant={
                    plan.status === "completed"
                      ? "success"
                      : plan.status === "draft"
                        ? "warning"
                        : "secondary"
                  }
                >
                  {t(`page.dns.state.${plan.status}`)}
                </Badge>
                <span className="text-sm font-medium">
                  {t(`page.dns.kind.${plan.kind}`)}
                </span>
              </div>
              <span className="text-xs text-muted-foreground">
                {t("page.dns.expires", {
                  time: formatH23DateTime(plan.expires_at),
                })}
              </span>
            </div>
          );

          if (isHistorical) {
            return (
              <details
                key={plan.id}
                className="rounded-md border p-3 bg-muted/20 min-w-0"
              >
                <summary className="cursor-pointer list-none flex items-center justify-between gap-2">
                  {headerSummary}
                </summary>
                <div className="mt-3 space-y-3">{bodyContent}</div>
              </details>
            );
          }

          return (
            <div
              key={plan.id}
              className="rounded-md border p-4 space-y-3 bg-card min-w-0"
            >
              {headerSummary}
              {bodyContent}
            </div>
          );
        })
      )}
    </section>
  );

  return (
    <div className="space-y-6" data-testid="domain-dns-panel">
      {/* Onboarding Tasks Progress Card */}
      <Card>
        <CardHeader className="pb-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div>
              <CardTitle className="text-base">
                {t("page.dns.progress")}
              </CardTitle>
              <CardDescription>{t("page.dns.endpoint_notice")}</CardDescription>
              <p className="mt-1 text-xs text-amber-700 dark:text-amber-400">
                {t("page.dns.mail_proxy_forbidden_notice", {
                  defaultValue:
                    "邮箱类记录（MX / SPF / DKIM / DMARC / 邮件主机 / autoconfig / mta-sts）严禁开启 Cloudflare 代理（橙云），必须保持 DNS Only。",
                })}
              </p>
            </div>
            {canWrite && (
              <Button
                type="button"
                size="sm"
                variant="outline"
                disabled={busy}
                onClick={() => void handleOneClickRetry()}
              >
                <RefreshCw className="h-3.5 w-3.5 mr-1.5" />
                {t("page.dns.retry")}
              </Button>
            )}
          </div>
        </CardHeader>
        <CardContent className="space-y-3">
          {tasks.length === 0 ? (
            <p className="text-sm text-muted-foreground">
              {t("page.dns.no_tasks")}
            </p>
          ) : (
            <div className="grid gap-2 sm:grid-cols-2">
              {tasks.map((job) => (
                <div
                  key={job.id}
                  className="rounded-md border p-3 space-y-1 text-xs"
                >
                  <div className="flex items-center justify-between gap-2 font-medium">
                    <span>{t(`page.dns.step.${job.step}`)}</span>
                    <Badge
                      variant={
                        job.status === "completed"
                          ? "success"
                          : job.status === "blocked"
                            ? "destructive"
                            : "secondary"
                      }
                    >
                      {t(`page.dns.state.${job.status}`)}
                    </Badge>
                  </div>
                  <p className="text-muted-foreground">
                    {t("page.dns.attempts", {
                      used: job.attempts,
                      total: job.max_attempts,
                    })}
                  </p>
                  {job.error_code && (
                    <p className="text-destructive break-all">
                      {formatOnboardingError(job.error_code, t)}
                    </p>
                  )}
                  {job.next_attempt_at && job.status === "pending" && (
                    <time className="block text-muted-foreground">
                      {t("page.dns.next_attempt", {
                        time: formatH23DateTime(job.next_attempt_at),
                      })}
                    </time>
                  )}
                </div>
              ))}
            </div>
          )}
        </CardContent>
      </Card>

      {/* 3-Mode Workflow Card */}
      <Card>
        <CardHeader>
          <CardTitle className="text-base">
            {t("page.dns.title", { domain: domain.fqdn })}
          </CardTitle>
          <CardDescription>{t("page.dns.identity_notice")}</CardDescription>
        </CardHeader>
        <CardContent className="space-y-6 min-w-0">
          {error && (
            <p
              role="alert"
              className="rounded-md border border-destructive/30 bg-destructive/10 p-3 break-words text-sm text-destructive"
            >
              {error}
            </p>
          )}
          {notice && (
            <p
              role="status"
              className="rounded-md border bg-muted/40 p-3 text-sm text-foreground"
            >
              {notice}
            </p>
          )}

          {/* Mode Switcher Cards */}
          <div className="grid gap-3 md:grid-cols-3">
            {modeCards.map((m) => {
              const Icon = m.icon;
              const selected = activeMode === m.id;
              return (
                <button
                  key={m.id}
                  type="button"
                  onClick={() => setActiveMode(m.id)}
                  className={`text-left rounded-lg border p-3.5 transition-colors ${
                    selected
                      ? "border-primary bg-primary/5 ring-1 ring-primary"
                      : "border-border hover:bg-muted/40"
                  }`}
                >
                  <div className="flex items-center justify-between gap-2 mb-1">
                    <span className="inline-flex items-center gap-1.5 text-sm font-semibold">
                      <Icon className="h-4 w-4 text-primary" />
                      {m.title}
                    </span>
                    {m.advanced && (
                      <Badge variant="outline" className="text-[10px]">
                        {t("common.advanced", { defaultValue: "高级" })}
                      </Badge>
                    )}
                  </div>
                  <p className="text-xs text-muted-foreground line-clamp-2">
                    {m.desc}
                  </p>
                </button>
              );
            })}
          </div>

          {/* MODE 1: PROVIDER */}
          {activeMode === "provider" && (
            <div className="space-y-6">
              {/* Bound credentials summary */}
              <div className="space-y-3 rounded-lg border p-4">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex items-center gap-2">
                    <KeyRound className="h-4 w-4 text-muted-foreground" />
                    <h4 className="text-sm font-semibold">
                      {t("page.dns.credentials")}
                    </h4>
                  </div>
                  {canWrite && activeCredentials.length > 0 && (
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      disabled={busy}
                      onClick={() => setIntent({ action: "revoke" })}
                    >
                      {t("page.dns.revoke")}
                    </Button>
                  )}
                </div>

                {activeCredentials.length > 0 && (
                  <div className="flex flex-wrap gap-2">
                    {activeCredentials.map((cred) => (
                      <Badge key={cred.id} variant="secondary">
                        {t(`page.dns.provider.${cred.provider}`, {
                          defaultValue: cred.provider,
                        })}{" "}
                        · {cred.zone_name} ·{" "}
                        {t("page.dns.version", { version: cred.version })}
                      </Badge>
                    ))}
                  </div>
                )}

                {canWrite && (
                  <>
                    <div className="flex flex-wrap gap-2 pt-1">
                      <Button
                        type="button"
                        size="sm"
                        variant={
                          credSource === "platform" ? "default" : "outline"
                        }
                        disabled={platformCredentials.length === 0}
                        onClick={() => setCredSource("platform")}
                      >
                        {t("dns.vault.use_platform")}
                      </Button>
                      <Button
                        type="button"
                        size="sm"
                        variant={
                          credSource === "custom" ? "default" : "outline"
                        }
                        onClick={() => setCredSource("custom")}
                      >
                        {t("dns.vault.use_custom")}
                      </Button>
                    </div>

                    {credSource === "platform" &&
                    platformCredentials.length > 0 ? (
                      <div className="space-y-3 pt-2">
                        <div className="grid gap-3 sm:grid-cols-2">
                          <label className="text-xs space-y-1">
                            <span className="font-medium">
                              {t("dns.vault.title")}
                            </span>
                            <select
                              className={selectClass}
                              value={selectedPlatformCredId}
                              onChange={(e) => {
                                setSelectedPlatformCredId(e.target.value);
                                setZoneMatch(null);
                              }}
                            >
                              {platformCredentials.map((pc) => (
                                <option key={pc.id} value={String(pc.id)}>
                                  {pc.name} ({pc.provider})
                                </option>
                              ))}
                            </select>
                          </label>
                          <label className="text-xs space-y-1">
                            <span className="font-medium">
                              {t("page.dns.zone")}
                            </span>
                            <div className="flex gap-2">
                              <Input
                                className="h-9"
                                value={zone}
                                onChange={(e) => setZone(e.target.value)}
                                autoComplete="off"
                              />
                              <Button
                                type="button"
                                size="sm"
                                variant="outline"
                                disabled={
                                  matchingZone || !selectedPlatformCredId
                                }
                                onClick={() => void handleMatchZone()}
                              >
                                <Search className="h-3.5 w-3.5 mr-1" />
                                {t("dns.vault.match_zone", {
                                  defaultValue: "自动匹配 Zone",
                                })}
                              </Button>
                            </div>
                          </label>
                        </div>
                        {zoneMatch && (
                          <p className="text-xs text-muted-foreground">
                            {zoneMatch.matched && zoneMatch.zone_name
                              ? t("dns.vault.matched_zone", {
                                  zone: zoneMatch.zone_name,
                                })
                              : t("dns.vault.unmatched_zone", {
                                  defaultValue:
                                    "未匹配到托管 Zone，请手动确认 Zone 名称。",
                                })}
                          </p>
                        )}
                        <p className="text-xs text-muted-foreground">
                          {t("domain.wizard.auto_verify_note")}
                        </p>
                        <Button
                          type="button"
                          size="sm"
                          disabled={busy || !selectedPlatformCredId || !zone}
                          onClick={() => void handleBindPlatformCredential()}
                        >
                          {t("page.dns.probe_save")}
                        </Button>
                      </div>
                    ) : (
                      <div className="space-y-3 pt-2">
                        <div className="grid gap-3 sm:grid-cols-2">
                          <label className="text-xs space-y-1">
                            <span className="font-medium">
                              {t("page.dns.provider")}
                            </span>
                            <select
                              className={selectClass}
                              value={provider}
                              onChange={(e) => {
                                setProvider(e.target.value);
                                setToken("");
                                setKeyID("");
                                setKeySecret("");
                              }}
                            >
                              {[
                                "cloudflare",
                                "aliyun",
                                "dnspod",
                                "tencent",
                              ].map((value) => (
                                <option key={value} value={value}>
                                  {t(`page.dns.provider.${value}`)}
                                </option>
                              ))}
                            </select>
                          </label>
                          <label className="text-xs space-y-1">
                            <span className="font-medium">
                              {t("page.dns.zone")}
                            </span>
                            <Input
                              className="h-9"
                              value={zone}
                              onChange={(e) => setZone(e.target.value)}
                              autoComplete="off"
                            />
                          </label>
                        </div>
                        {provider === "cloudflare" || provider === "dnspod" ? (
                          <label className="block text-xs space-y-1">
                            <span className="font-medium">
                              {t(
                                provider === "dnspod"
                                  ? "page.dns.legacy_token"
                                  : "page.dns.token",
                              )}
                            </span>
                            <Input
                              className="h-9"
                              type="password"
                              value={token}
                              onChange={(e) => setToken(e.target.value)}
                              autoComplete="new-password"
                            />
                          </label>
                        ) : (
                          <div className="grid gap-3 sm:grid-cols-2">
                            <label className="text-xs space-y-1">
                              <span className="font-medium">
                                {t("page.dns.key_id")}
                              </span>
                              <Input
                                className="h-9"
                                value={keyID}
                                onChange={(e) => setKeyID(e.target.value)}
                                autoComplete="off"
                              />
                            </label>
                            <label className="text-xs space-y-1">
                              <span className="font-medium">
                                {t("page.dns.key_secret")}
                              </span>
                              <Input
                                className="h-9"
                                type="password"
                                value={keySecret}
                                onChange={(e) => setKeySecret(e.target.value)}
                                autoComplete="new-password"
                              />
                            </label>
                          </div>
                        )}
                        <Button
                          type="button"
                          size="sm"
                          disabled={
                            busy ||
                            !zone ||
                            (provider === "cloudflare" || provider === "dnspod"
                              ? !token
                              : !keyID || !keySecret)
                          }
                          onClick={() => void handleBindCustomCredential()}
                        >
                          {t("page.dns.probe_save")}
                        </Button>
                      </div>
                    )}
                  </>
                )}
              </div>

              {/* Step 1: Preview Diff */}
              {canWrite && (
                <div className="space-y-3 rounded-lg border p-4">
                  <h4 className="text-sm font-semibold">
                    {t("page.dns.preview")}
                  </h4>
                  <div className="flex flex-col gap-2 text-xs">
                    <label className="flex items-center gap-2">
                      <input
                        type="checkbox"
                        checked={includeDmarc}
                        onChange={(e) => setIncludeDmarc(e.target.checked)}
                      />
                      <span>{t("dns.optional.include_dmarc")}</span>
                    </label>
                    <label className="flex items-center gap-2">
                      <input
                        type="checkbox"
                        checked={includeAutoconfig}
                        onChange={(e) => setIncludeAutoconfig(e.target.checked)}
                      />
                      <span>{t("dns.optional.include_autoconfig")}</span>
                    </label>
                  </div>
                  <Button
                    type="button"
                    variant="outline"
                    disabled={busy || domainDisabled}
                    onClick={() => void handlePreviewProvider()}
                  >
                    <RefreshCw className="h-3.5 w-3.5 mr-1.5" />
                    {t("page.dns.preview_only")}
                  </Button>
                </div>
              )}

              {renderPlanList(filteredPlans)}
            </div>
          )}

          {/* MODE 2: MANUAL */}
          {activeMode === "manual" && (
            <div className="space-y-4 rounded-lg border p-4">
              <p className="text-sm text-muted-foreground">
                {t("page.dns.delegated_notice")}
              </p>
              <div className="flex flex-wrap gap-2">
                {onSwitchToOverview ? (
                  <Button
                    type="button"
                    variant="default"
                    size="sm"
                    onClick={onSwitchToOverview}
                  >
                    {t("page.domains.tab_overview", {
                      defaultValue: "概览与 DNS 记录",
                    })}
                    <ArrowRight className="h-3.5 w-3.5 ml-1.5" />
                  </Button>
                ) : (
                  <Button asChild variant="default" size="sm">
                    <Link to={`/console/domains/${domain.id}`}>
                      {t("page.domains.tab_overview", {
                        defaultValue: "概览与 DNS 记录",
                      })}
                      <ArrowRight className="h-3.5 w-3.5 ml-1.5" />
                    </Link>
                  </Button>
                )}
              </div>
            </div>
          )}

          {/* MODE 3: MANAGED (NSD) */}
          {activeMode === "managed" && (
            <div className="space-y-5">
              <div className="rounded-lg border p-4 space-y-4">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex items-center gap-2 text-xs text-muted-foreground">
                    <ShieldAlert className="h-4 w-4 shrink-0 text-amber-500" />
                    <span>{t("page.dns.managed_notice")}</span>
                  </div>
                  {canWrite && (
                    <div className="flex flex-wrap gap-2">
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        disabled={discovering}
                        onClick={() => void handleDiscoverManaged()}
                      >
                        <Search className="h-3.5 w-3.5 mr-1.5" />
                        {discovering
                          ? t("state.loading")
                          : t("dns.discover.button")}
                      </Button>
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        onClick={handleAddManagedRow}
                      >
                        <Plus className="h-3.5 w-3.5 mr-1.5" />
                        {t("dns.discover.add_row")}
                      </Button>
                    </div>
                  )}
                </div>

                {managedRecords.length > 0 && (
                  <div className="overflow-x-auto rounded border">
                    <table className="w-full min-w-[40rem] text-left text-xs">
                      <thead>
                        <tr className="border-b bg-muted/40">
                          <th className="p-2 w-24">{t("dns.col_type")}</th>
                          <th className="p-2 w-36">{t("dns.col_name")}</th>
                          <th className="p-2">{t("dns.col_value")}</th>
                          <th className="p-2 w-24">TTL</th>
                          <th className="p-2 w-24">{t("dns.col_priority")}</th>
                          <th className="p-2 w-12" />
                        </tr>
                      </thead>
                      <tbody>
                        {managedRecords.map((rec, idx) => (
                          <tr key={idx} className="border-b last:border-b-0">
                            <td className="p-1.5">
                              <select
                                className="h-8 w-full rounded border border-input bg-background px-1.5 text-xs"
                                value={rec.type}
                                onChange={(e) =>
                                  handleUpdateManagedRow(idx, {
                                    type: e.target.value,
                                  })
                                }
                              >
                                {RECORD_TYPES.map((rt) => (
                                  <option key={rt} value={rt}>
                                    {rt}
                                  </option>
                                ))}
                              </select>
                            </td>
                            <td className="p-1.5">
                              <Input
                                className="h-8 font-mono text-xs"
                                value={rec.name}
                                onChange={(e) =>
                                  handleUpdateManagedRow(idx, {
                                    name: e.target.value,
                                  })
                                }
                              />
                            </td>
                            <td className="p-1.5">
                              <Input
                                className="h-8 font-mono text-xs"
                                value={rec.value}
                                onChange={(e) =>
                                  handleUpdateManagedRow(idx, {
                                    value: e.target.value,
                                  })
                                }
                              />
                            </td>
                            <td className="p-1.5">
                              <Input
                                className="h-8 font-mono text-xs"
                                type="number"
                                value={rec.ttl ?? ""}
                                onChange={(e) =>
                                  handleUpdateManagedRow(idx, {
                                    ttl: e.target.value
                                      ? Number(e.target.value)
                                      : undefined,
                                  })
                                }
                              />
                            </td>
                            <td className="p-1.5">
                              <Input
                                className="h-8 font-mono text-xs"
                                type="number"
                                value={rec.priority ?? ""}
                                onChange={(e) =>
                                  handleUpdateManagedRow(idx, {
                                    priority: e.target.value
                                      ? Number(e.target.value)
                                      : undefined,
                                  })
                                }
                              />
                            </td>
                            <td className="p-1.5 text-right">
                              {canWrite && (
                                <Button
                                  type="button"
                                  size="icon"
                                  variant="ghost"
                                  className="h-7 w-7 text-destructive"
                                  onClick={() => handleRemoveManagedRow(idx)}
                                  aria-label={t("action.delete")}
                                >
                                  <Trash2 className="h-3.5 w-3.5" />
                                </Button>
                              )}
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                )}

                {canWrite && (
                  <>
                    <label className="flex items-start gap-2 text-xs">
                      <input
                        type="checkbox"
                        checked={reviewedWebsite}
                        onChange={(e) => setReviewedWebsite(e.target.checked)}
                        className="mt-0.5"
                      />
                      <span>{t("page.dns.website_confirm")}</span>
                    </label>

                    <Button
                      type="button"
                      variant="outline"
                      disabled={busy || domainDisabled || !reviewedWebsite}
                      onClick={() => void handlePreviewManaged()}
                    >
                      {t("page.dns.preview_only")}
                    </Button>
                  </>
                )}
              </div>

              {renderPlanList(filteredPlans)}
            </div>
          )}
        </CardContent>
      </Card>

      <ConfirmDialog
        open={intent !== null}
        onOpenChange={(open) => !open && setIntent(null)}
        title={t(`page.dns.intent.${intent?.action ?? "confirm"}`)}
        description={t(`page.dns.intent_desc.${intent?.action ?? "confirm"}`)}
        confirmLabel={t("action.confirm")}
        destructive={
          intent?.action === "rollback" ||
          intent?.action === "revoke" ||
          intent?.action === "abandon"
        }
        onConfirm={executeIntent}
      />
    </div>
  );
}
