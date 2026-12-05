import { useCallback, useEffect, useRef, useState } from "react";
import {
  Link,
  useNavigate,
  useParams,
  useSearchParams,
} from "react-router-dom";
import { useTranslation } from "react-i18next";
import {
  ArrowLeft,
  ArrowRight,
  Check,
  CheckCircle,
  Copy,
  Globe,
  Power,
  RefreshCw,
  Trash2,
} from "lucide-react";
import { useAuth, useOptionalAuth } from "@/app/auth-context";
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
import { ConfirmDialog } from "@/components/ui/notice-dialog";
import { Skeleton } from "@/components/ui/skeleton";
import { toast } from "@/components/ui/toast";
import {
  checkDomainDNS,
  deleteDomain,
  fetchDomainDetail,
  fetchDomainDNSStatus,
  reissueDomainChallenge,
  updateDomain,
  verifyDomain,
} from "./api";
import { DNSRecordsTable } from "./dns-records-table";
import { DomainAuthorityPanel } from "./domain-authority-panel";
import { DomainDNSPanel } from "./domain-dns-panel";
import { DomainTransportPanel } from "./domain-transport-panel";
import { QuickDNSSyncDialog } from "./quick-dns-sync-dialog";
import {
  domainLifecycleBadgeVariant,
  type DNSCheckResult,
  type DNSGuidance,
  type DomainItem,
} from "./types";

export type { DNSGuidance, DomainItem };

/**
 * Legacy no-op retained for compatibility with callers that previously cached
 * DNS guidance client-side; guidance is now fetched from the API.
 */
export function saveDomainGuidance(
  _tenantId: number | undefined,
  _domainId: number,
  _guidance: DNSGuidance,
) {
  // Guidance is now served directly by GET /api/v1/domains/:id.
}

/**
 * Legacy no-op retained for compatibility with callers that previously read
 * cached DNS guidance client-side.
 */
export function loadDomainGuidance(
  _tenantId: number | undefined,
  _domainId: number,
): DNSGuidance | null {
  return null;
}

export function domainStatusBadgeVariant(
  status: string,
): "success" | "warning" | "secondary" | "outline" {
  if (status === "active") return "success";
  if (status === "pending" || status === "pending_dns") return "warning";
  if (status === "disabled") return "secondary";
  return "outline";
}

type DetailTab = "overview" | "dns" | "authority" | "transport";

const VALID_TABS: ReadonlySet<DetailTab> = new Set([
  "overview",
  "dns",
  "authority",
  "transport",
]);

function parseTabParam(raw: string | null): DetailTab {
  if (raw && VALID_TABS.has(raw as DetailTab)) {
    return raw as DetailTab;
  }
  return "overview";
}

export function DomainDetailPage() {
  const { id } = useParams<{ id: string }>();
  const domainId = Number(id);
  const navigate = useNavigate();
  const [searchParams, setSearchParams] = useSearchParams();
  const { t } = useTranslation();
  const { currentTenant } = useAuth();
  const auth = useOptionalAuth();
  const errorMessage = useApiErrorMessage();

  const canManage = auth
    ? auth.hasPermission("domains:write")
    : currentTenant?.role === "owner" || currentTenant?.role === "admin";

  const activeTab = parseTabParam(searchParams.get("tab"));

  const handleTabChange = (tab: DetailTab) => {
    const next = new URLSearchParams(searchParams);
    if (tab === "overview") {
      next.delete("tab");
    } else {
      next.set("tab", tab);
    }
    setSearchParams(next, { replace: true });
  };

  const [domain, setDomain] = useState<DomainItem | null>(null);
  const [guidance, setGuidance] = useState<DNSGuidance | null>(null);
  const [dnsCheck, setDnsCheck] = useState<DNSCheckResult | null>(null);
  const [loading, setLoading] = useState(true);
  const [checkingDNS, setCheckingDNS] = useState(false);
  const [autoPoll, setAutoPoll] = useState(false);
  const autoPollInitialized = useRef(false);
  const [error, setError] = useState<string | null>(null);
  const [copiedKey, setCopiedKey] = useState<string | null>(null);
  const [verifying, setVerifying] = useState(false);
  const [reissuing, setReissuing] = useState(false);
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [quickSyncOpen, setQuickSyncOpen] = useState(false);

  const loadDomain = useCallback(
    async (signal?: AbortSignal) => {
      if (!Number.isFinite(domainId) || domainId <= 0) {
        setLoading(false);
        setError(t("error.NOT_FOUND"));
        return;
      }
      setLoading(true);
      setError(null);
      try {
        const [detailRes, statusRes] = await Promise.allSettled([
          fetchDomainDetail(domainId, signal),
          fetchDomainDNSStatus(domainId, signal),
        ]);
        if (signal?.aborted) return;

        if (detailRes.status === "rejected") {
          setError(errorMessage(detailRes.reason));
          setDomain(null);
          return;
        }

        const fetchedDomain = detailRes.value.domain;
        setDomain(fetchedDomain);
        setGuidance(detailRes.value.dns_guidance ?? null);

        if (statusRes.status === "fulfilled") {
          setDnsCheck(statusRes.value);
        } else if (
          fetchedDomain.dns_health_detail &&
          typeof fetchedDomain.dns_health_detail === "object" &&
          "records" in fetchedDomain.dns_health_detail
        ) {
          setDnsCheck(fetchedDomain.dns_health_detail as DNSCheckResult);
        }

        if (!autoPollInitialized.current) {
          autoPollInitialized.current = true;
          const lc = fetchedDomain.lifecycle_state;
          if (lc === "pending_dns" || lc === "configuring") {
            setAutoPoll(true);
          }
        }
      } catch (err: unknown) {
        if (!signal?.aborted) {
          setError(errorMessage(err));
        }
      } finally {
        if (!signal?.aborted) {
          setLoading(false);
        }
      }
    },
    [domainId, errorMessage, t],
  );

  useEffect(() => {
    autoPollInitialized.current = false;
    const controller = new AbortController();
    void loadDomain(controller.signal);
    return () => controller.abort();
  }, [loadDomain]);

  const handleCheckDNS = useCallback(
    async (silent = false) => {
      if (!Number.isFinite(domainId) || domainId <= 0) return;
      setCheckingDNS(true);
      try {
        const result = await checkDomainDNS(domainId);
        setDnsCheck(result);
        const detail = await fetchDomainDetail(domainId).catch(() => null);
        if (detail) {
          setDomain(detail.domain);
          setGuidance(detail.dns_guidance ?? null);
          const lc = detail.domain.lifecycle_state;
          if (lc && lc !== "pending_dns" && lc !== "configuring") {
            setAutoPoll(false);
          }
        } else if (result.health_status === "healthy") {
          setAutoPoll(false);
        }
      } catch (err: unknown) {
        if (!silent) {
          toast.error(errorMessage(err));
        }
      } finally {
        setCheckingDNS(false);
      }
    },
    [domainId, errorMessage],
  );

  useEffect(() => {
    if (!autoPoll || !domain) return;
    const timer = window.setInterval(() => {
      void handleCheckDNS(true);
    }, 12000);
    return () => window.clearInterval(timer);
  }, [autoPoll, domain, handleCheckDNS]);

  const copyToClipboard = (text: string, key: string) => {
    void navigator.clipboard.writeText(text);
    setCopiedKey(key);
    toast.success(t("common.copied", { defaultValue: "已复制" }));
    window.setTimeout(() => setCopiedKey(null), 2000);
  };

  const handleVerify = async () => {
    if (!domain) return;
    setVerifying(true);
    try {
      await verifyDomain(domain.id);
      toast.success(t("page.domains.verify_success"));
      await loadDomain();
    } catch (err: unknown) {
      toast.error(`${t("page.domains.verify_failed")}: ${errorMessage(err)}`);
    } finally {
      setVerifying(false);
    }
  };

  const handleReissueChallenge = async () => {
    if (!domain) return;
    setReissuing(true);
    try {
      const res = await reissueDomainChallenge(domain.id);
      setGuidance((prev) => ({
        mx: prev?.mx ?? `10 ${window.location.hostname}`,
        spf: prev?.spf ?? "v=spf1 mx ~all",
        dmarc:
          prev?.dmarc ??
          `v=DMARC1; p=quarantine; rua=mailto:postmaster@${domain.fqdn}`,
        dkim: prev?.dkim,
        autoconfig: prev?.autoconfig,
        autodiscover: prev?.autodiscover,
        nameservers: prev?.nameservers,
        verification_name: res.verification_name,
        verification_value: res.verification_value,
      }));
      toast.success(
        t("page.domains.challenge_reissued", {
          defaultValue: "已重新生成验证 TXT 记录",
        }),
      );
      await handleCheckDNS(true);
    } catch (err: unknown) {
      toast.error(errorMessage(err));
    } finally {
      setReissuing(false);
    }
  };

  const handleToggleStatus = async () => {
    if (!domain) return;
    try {
      await updateDomain(domain.id, {
        status: domain.status === "disabled" ? "active" : "disabled",
      });
      await loadDomain();
    } catch (err: unknown) {
      toast.error(errorMessage(err));
    }
  };

  const handleDelete = async () => {
    if (!domain) return;
    setDeleteOpen(false);
    try {
      await deleteDomain(domain.id);
      toast.success(t("page.domains.deleted", { defaultValue: "域名已删除" }));
      navigate("/domains");
    } catch (err: unknown) {
      toast.error(`${t("page.domains.delete_failed")}: ${errorMessage(err)}`);
    }
  };

  if (loading) {
    return (
      <div className="space-y-4">
        <Skeleton className="h-8 w-48" />
        <Skeleton className="h-40 w-full" />
      </div>
    );
  }

  if (error || !domain) {
    return (
      <div className="space-y-4">
        <Button asChild variant="ghost" size="sm">
          <Link to="/domains">
            <ArrowLeft className="h-4 w-4 mr-1.5" />
            {t("action.back", { defaultValue: "返回" })}
          </Link>
        </Button>
        <div
          role="alert"
          className="rounded-md border border-destructive/30 bg-destructive/10 p-4 text-sm text-destructive"
        >
          {error ?? t("error.NOT_FOUND")}
        </div>
      </div>
    );
  }

  const lifecycleState = domain.lifecycle_state ?? domain.status;
  const setupMode =
    domain.dns_setup_mode ??
    (domain.mode === "managed" ? "managed" : "manual");
  const isPendingDNS =
    domain.lifecycle_state === "pending_dns" ||
    domain.status === "pending_dns" ||
    domain.status === "pending";

  const tabs: { id: DetailTab; label: string; hidden?: boolean }[] = [
    {
      id: "overview",
      label: t("page.domains.tab_overview", {
        defaultValue: "概览与 DNS 记录",
      }),
    },
    {
      id: "dns",
      label: t("page.domains.tab_dns_plans", {
        defaultValue: "自动化与变更计划",
      }),
      hidden: !canManage,
    },
    {
      id: "authority",
      label: t("page.domains.tab_authority", { defaultValue: "DNSSEC 权威" }),
      hidden: !canManage,
    },
    {
      id: "transport",
      label: t("page.domains.tab_transport", {
        defaultValue: "MTA-STS 传输安全",
      }),
      hidden: !canManage,
    },
  ];

  const effectiveTab =
    tabs.find((tab) => tab.id === activeTab && !tab.hidden)?.id ?? "overview";

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div className="flex items-center gap-3 min-w-0">
          <Button
            asChild
            variant="ghost"
            size="icon"
            aria-label={t("action.back", { defaultValue: "返回" })}
          >
            <Link to="/domains">
              <ArrowLeft className="h-4 w-4" />
            </Link>
          </Button>
          <div className="min-w-0">
            <div className="flex flex-wrap items-center gap-2">
              <Globe className="h-5 w-5 text-muted-foreground shrink-0" />
              <h2 className="text-2xl font-bold tracking-tight break-all">
                {domain.fqdn}
              </h2>
              <Badge variant={domainLifecycleBadgeVariant(lifecycleState)}>
                {domain.lifecycle_state
                  ? t(`domain.lifecycle.${domain.lifecycle_state}`)
                  : t(`status.${domain.status}`)}
              </Badge>
              <Badge variant="outline">
                {domain.dns_setup_mode
                  ? t(`domain.setup_mode.${domain.dns_setup_mode}`)
                  : t(`status.${domain.mode}`)}
              </Badge>
            </div>
            <p className="text-xs text-muted-foreground mt-1">
              {t(
                `page.dns.provision.${domain.provisioning_state ?? "unknown"}`,
              )}{" "}
              · {formatH23DateTime(domain.created_at)}
            </p>
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {isPendingDNS && canManage && (
            <Button
              size="sm"
              variant="default"
              disabled={verifying}
              onClick={() => void handleVerify()}
            >
              <CheckCircle className="h-3.5 w-3.5 mr-1.5" />
              {verifying ? t("state.loading") : t("page.domains.verify")}
            </Button>
          )}
          {(domain.status === "active" || domain.status === "disabled") &&
            canManage && (
              <Button
                size="sm"
                variant="outline"
                onClick={() => void handleToggleStatus()}
              >
                <Power className="h-3.5 w-3.5 mr-1.5" />
                {domain.status === "active"
                  ? t("page.domains.disable")
                  : t("page.domains.enable")}
              </Button>
            )}
          {canManage && (
            <Button
              size="sm"
              variant="ghost"
              className="text-destructive hover:bg-destructive/10"
              onClick={() => setDeleteOpen(true)}
            >
              <Trash2 className="h-4 w-4 mr-1" />
              {t("action.delete")}
            </Button>
          )}
        </div>
      </div>

      <div className="flex flex-wrap gap-2 border-b pb-3">
        {tabs
          .filter((tab) => !tab.hidden)
          .map((tab) => (
            <Button
              key={tab.id}
              type="button"
              size="sm"
              variant={effectiveTab === tab.id ? "default" : "ghost"}
              onClick={() => handleTabChange(tab.id)}
            >
              {tab.label}
            </Button>
          ))}
      </div>

      {effectiveTab === "overview" && (
        <div className="space-y-4">
          {isPendingDNS && (
            <Card>
              <CardHeader className="pb-3">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div>
                    <CardTitle className="text-base">
                      {t("page.domains.verification_txt")}
                    </CardTitle>
                    <CardDescription>
                      {t("page.domains.dns_desc")}
                    </CardDescription>
                  </div>
                  <div className="flex flex-wrap items-center gap-2">
                    {canManage && (
                      <Button
                        size="sm"
                        variant="outline"
                        disabled={reissuing}
                        onClick={() => void handleReissueChallenge()}
                      >
                        <RefreshCw
                          className={`h-3.5 w-3.5 mr-1.5 ${
                            reissuing ? "animate-spin" : ""
                          }`}
                        />
                        {t("page.domains.reissue_challenge", {
                          defaultValue: "重新获取验证 TXT",
                        })}
                      </Button>
                    )}
                    {canManage && (
                      <Button
                        size="sm"
                        variant="secondary"
                        onClick={() => handleTabChange("dns")}
                      >
                        {t("page.domains.tab_dns_plans", {
                          defaultValue: "自动化与变更计划",
                        })}
                        <ArrowRight className="h-3.5 w-3.5 ml-1.5" />
                      </Button>
                    )}
                  </div>
                </div>
              </CardHeader>
              <CardContent className="font-mono text-xs">
                <div className="p-3 bg-muted/40 border rounded flex items-center justify-between gap-2">
                  <div className="min-w-0 overflow-hidden">
                    <span className="font-bold text-foreground">
                      {t("page.domains.verification_txt")}:{" "}
                    </span>
                    {guidance?.verification_name &&
                    guidance?.verification_value ? (
                      <span className="break-all">
                        {guidance.verification_name} ={" "}
                        {guidance.verification_value}
                      </span>
                    ) : (
                      <span className="text-muted-foreground font-sans">
                        {t("page.domains.verification_missing", {
                          defaultValue:
                            "点击右上角「重新获取验证 TXT」生成当前域名所有权验证记录。",
                        })}
                      </span>
                    )}
                  </div>
                  {guidance?.verification_value && (
                    <Button
                      size="sm"
                      variant="ghost"
                      onClick={() =>
                        copyToClipboard(
                          guidance.verification_value!,
                          "verification",
                        )
                      }
                    >
                      {copiedKey === "verification" ? (
                        <Check className="h-3.5 w-3.5" />
                      ) : (
                        <Copy className="h-3.5 w-3.5" />
                      )}
                    </Button>
                  )}
                </div>
              </CardContent>
            </Card>
          )}

          {canManage &&
            !isPendingDNS &&
            dnsCheck?.health_status === "drifted" && (
              <div className="flex flex-wrap items-center justify-between gap-3 rounded-md border border-amber-500/30 bg-amber-500/10 p-3 text-sm">
                <span>{t("dns.check.advisory_banner")}</span>
                <Button
                  size="sm"
                  variant="outline"
                  onClick={() => handleTabChange("dns")}
                >
                  {t("page.domains.tab_dns_plans", {
                    defaultValue: "自动化与变更计划",
                  })}
                  <ArrowRight className="h-3.5 w-3.5 ml-1.5" />
                </Button>
              </div>
            )}

          <DNSRecordsTable
            check={dnsCheck}
            checking={checkingDNS}
            autoPoll={autoPoll}
            onToggleAutoPoll={() => setAutoPoll((prev) => !prev)}
            onCheckNow={() => void handleCheckDNS(false)}
            onResync={
              setupMode === "provider" && canManage
                ? () => setQuickSyncOpen(true)
                : undefined
            }
            canManage={canManage}
            setupMode={setupMode}
          />
          {setupMode === "provider" && canManage && (
            <QuickDNSSyncDialog
              open={quickSyncOpen}
              onOpenChange={setQuickSyncOpen}
              domain={domain}
              onSynced={() => void handleCheckDNS(false)}
            />
          )}
        </div>
      )}

      {effectiveTab === "dns" && canManage && (
        <DomainDNSPanel
          domain={domain}
          onSwitchToOverview={() => handleTabChange("overview")}
        />
      )}
      {effectiveTab === "authority" && canManage && (
        <DomainAuthorityPanel domain={domain} />
      )}
      {effectiveTab === "transport" && canManage && (
        <DomainTransportPanel domain={domain} />
      )}

      <ConfirmDialog
        open={deleteOpen}
        onOpenChange={setDeleteOpen}
        title={t("page.domains.delete_confirm_title")}
        description={t("page.domains.delete_confirm")}
        confirmLabel={t("action.delete")}
        destructive
        onConfirm={() => void handleDelete()}
      />
    </div>
  );
}
