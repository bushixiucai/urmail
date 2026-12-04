import { useCallback, useEffect, useState } from "react";
import { Link, useNavigate, useParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import {
  ArrowLeft,
  Check,
  CheckCircle,
  Copy,
  Globe,
  Power,
  RefreshCw,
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
import { ConfirmDialog } from "@/components/ui/notice-dialog";
import { Skeleton } from "@/components/ui/skeleton";
import { toast } from "@/components/ui/toast";
import { DomainAuthorityPanel } from "./domain-authority-panel";
import { DomainDNSPanel } from "./domain-dns-panel";
import { DomainTransportPanel } from "./domain-transport-panel";

export interface DomainItem {
  id: number;
  fqdn: string;
  mode: string;
  status: string;
  dkim_selector?: string;
  created_at: string;
  provisioning_state?: string;
}

export interface DNSGuidance {
  mx: string;
  spf: string;
  dkim?: string;
  dmarc: string;
  verification_name?: string;
  verification_value?: string;
}

const GUIDANCE_STORAGE_PREFIX = "urmail_domain_guidance_";

export function saveDomainGuidance(
  tenantId: number | undefined,
  domainId: number,
  guidance: DNSGuidance,
) {
  if (!tenantId || typeof window === "undefined" || !window.sessionStorage) {
    return;
  }
  try {
    window.sessionStorage.setItem(
      `${GUIDANCE_STORAGE_PREFIX}${tenantId}_${domainId}`,
      JSON.stringify(guidance),
    );
  } catch {
    // ignore storage errors
  }
}

export function loadDomainGuidance(
  tenantId: number | undefined,
  domainId: number,
): DNSGuidance | null {
  if (!tenantId || typeof window === "undefined" || !window.sessionStorage) {
    return null;
  }
  try {
    const raw = window.sessionStorage.getItem(
      `${GUIDANCE_STORAGE_PREFIX}${tenantId}_${domainId}`,
    );
    return raw ? (JSON.parse(raw) as DNSGuidance) : null;
  } catch {
    return null;
  }
}

export function domainStatusBadgeVariant(
  status: string,
): "success" | "warning" | "secondary" | "outline" {
  if (status === "active") return "success";
  if (status === "pending") return "warning";
  if (status === "disabled") return "secondary";
  return "outline";
}

type DetailTab = "overview" | "dns" | "authority" | "transport";

export function DomainDetailPage() {
  const { id } = useParams<{ id: string }>();
  const domainId = Number(id);
  const navigate = useNavigate();
  const { t } = useTranslation();
  const { currentTenant } = useAuth();
  const errorMessage = useApiErrorMessage();

  const canManage =
    currentTenant?.role === "owner" || currentTenant?.role === "admin";

  const [domain, setDomain] = useState<DomainItem | null>(null);
  const [guidance, setGuidance] = useState<DNSGuidance | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [activeTab, setActiveTab] = useState<DetailTab>("overview");
  const [copiedKey, setCopiedKey] = useState<string | null>(null);
  const [verifying, setVerifying] = useState(false);
  const [reissuing, setReissuing] = useState(false);
  const [deleteOpen, setDeleteOpen] = useState(false);

  const fetchDomain = useCallback(async () => {
    if (!currentTenant?.id || !Number.isFinite(domainId)) {
      setLoading(false);
      return;
    }
    setLoading(true);
    setError(null);
    try {
      const res = await request<{ domains: DomainItem[] }>("/api/v1/domains");
      const found = (res.domains ?? []).find((d) => d.id === domainId) ?? null;
      setDomain(found);
      if (!found) {
        setError(t("error.NOT_FOUND"));
      } else {
        setGuidance(loadDomainGuidance(currentTenant.id, found.id));
      }
    } catch (err: unknown) {
      setError(errorMessage(err));
    } finally {
      setLoading(false);
    }
  }, [currentTenant?.id, domainId, errorMessage, t]);

  useEffect(() => {
    void fetchDomain();
  }, [fetchDomain]);

  const copyToClipboard = (text: string, key: string) => {
    void navigator.clipboard.writeText(text);
    setCopiedKey(key);
    toast.success(t("common.copied", { defaultValue: "已复制" }));
    setTimeout(() => setCopiedKey(null), 2000);
  };

  const handleVerify = async () => {
    if (!domain) return;
    setVerifying(true);
    try {
      await request(`/api/v1/domains/${domain.id}/verify`, { method: "POST" });
      toast.success(t("page.domains.verify_success"));
      await fetchDomain();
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
      const res = await request<{
        verification_name: string;
        verification_value: string;
      }>(`/api/v1/domains/${domain.id}/challenge`, { method: "POST" });
      const next: DNSGuidance = {
        mx: guidance?.mx ?? `10 ${window.location.hostname}`,
        spf: guidance?.spf ?? "v=spf1 mx ~all",
        dmarc:
          guidance?.dmarc ??
          `v=DMARC1; p=quarantine; rua=mailto:postmaster@${domain.fqdn}`,
        dkim: guidance?.dkim,
        verification_name: res.verification_name,
        verification_value: res.verification_value,
      };
      saveDomainGuidance(currentTenant?.id, domain.id, next);
      setGuidance(next);
      toast.success(
        t("page.domains.challenge_reissued", {
          defaultValue: "已重新生成验证 TXT 记录",
        }),
      );
    } catch (err: unknown) {
      toast.error(errorMessage(err));
    } finally {
      setReissuing(false);
    }
  };

  const handleToggleStatus = async () => {
    if (!domain) return;
    try {
      await request(`/api/v1/domains/${domain.id}`, {
        method: "PATCH",
        body: { status: domain.status === "disabled" ? "active" : "disabled" },
      });
      await fetchDomain();
    } catch (err: unknown) {
      toast.error(errorMessage(err));
    }
  };

  const handleDelete = async () => {
    if (!domain) return;
    setDeleteOpen(false);
    try {
      await request(`/api/v1/domains/${domain.id}`, { method: "DELETE" });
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

  const dkimHost = `${domain.dkim_selector || "mail"}._domainkey.${domain.fqdn}`;
  const defaultMx =
    guidance?.mx || `10 ${window.location.hostname || "mail.example.com"}`;
  const defaultSpf = guidance?.spf || "v=spf1 mx ~all";
  const defaultDmarc =
    guidance?.dmarc ||
    `v=DMARC1; p=quarantine; rua=mailto:postmaster@${domain.fqdn}`;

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
              <Badge variant={domainStatusBadgeVariant(domain.status)}>
                {t(`status.${domain.status}`)}
              </Badge>
              <Badge variant="outline">{t(`status.${domain.mode}`)}</Badge>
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
          {domain.status !== "active" && (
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
          {(domain.status === "active" || domain.status === "disabled") && (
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
              variant={activeTab === tab.id ? "default" : "ghost"}
              onClick={() => setActiveTab(tab.id)}
            >
              {tab.label}
            </Button>
          ))}
      </div>

      {activeTab === "overview" && (
        <div className="space-y-4">
          <Card>
            <CardHeader>
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div>
                  <CardTitle className="text-base">
                    {t("page.domains.dns_title")}
                  </CardTitle>
                  <CardDescription>
                    {t("page.domains.dns_desc")}
                  </CardDescription>
                </div>
                {domain.status !== "active" && canManage && (
                  <Button
                    size="sm"
                    variant="outline"
                    disabled={reissuing}
                    onClick={() => void handleReissueChallenge()}
                  >
                    <RefreshCw className="h-3.5 w-3.5 mr-1.5" />
                    {t("page.domains.reissue_challenge", {
                      defaultValue: "重新获取验证 TXT",
                    })}
                  </Button>
                )}
              </div>
            </CardHeader>
            <CardContent className="space-y-3 font-mono text-xs">
              {domain.status !== "active" && (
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
              )}

              {[
                { key: "mx", label: "MX", value: defaultMx },
                { key: "spf", label: "SPF (TXT @)", value: defaultSpf },
                {
                  key: "dmarc",
                  label: "DMARC (TXT _dmarc)",
                  value: defaultDmarc,
                },
                ...(guidance?.dkim
                  ? [
                      {
                        key: "dkim",
                        label: `DKIM (TXT ${dkimHost})`,
                        value: guidance.dkim,
                      },
                    ]
                  : []),
              ].map((rec) => (
                <div
                  key={rec.key}
                  className="p-3 bg-card border rounded flex items-center justify-between gap-2"
                >
                  <div className="min-w-0 overflow-hidden">
                    <span className="font-bold text-foreground">
                      {rec.label}:{" "}
                    </span>
                    <span className="break-all">{rec.value}</span>
                  </div>
                  <Button
                    size="sm"
                    variant="ghost"
                    onClick={() => copyToClipboard(rec.value, rec.key)}
                  >
                    {copiedKey === rec.key ? (
                      <Check className="h-3.5 w-3.5" />
                    ) : (
                      <Copy className="h-3.5 w-3.5" />
                    )}
                  </Button>
                </div>
              ))}
            </CardContent>
          </Card>
        </div>
      )}

      {activeTab === "dns" && canManage && <DomainDNSPanel domain={domain} />}
      {activeTab === "authority" && canManage && (
        <DomainAuthorityPanel domain={domain} />
      )}
      {activeTab === "transport" && canManage && (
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
