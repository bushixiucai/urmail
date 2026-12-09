import { useCallback, useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  AlertCircle,
  Check,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Copy,
  Globe,
  Loader2,
  RefreshCw,
  Server,
  Sparkles,
} from "lucide-react";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import {
  bindDomainDNSCredential,
  checkDomainDNS,
  confirmDNSPlan,
  createDomain,
  fetchPlatformDNSCredentials,
  matchPlatformDNSZone,
  previewDNSPlan,
  verifyDomain,
} from "./api";
import type {
  DNSCheckResult,
  DNSGuidance,
  DNSPlan,
  DNSProviderCredentialsInput,
  DNSProviderType,
  DNSRecordCheck,
  DNSRecordCheckStatus,
  DNSSetupMode,
  DomainItem,
  PlatformDNSCredential,
} from "./types";

const DNS_POLL_INTERVAL_MS = 12_000;

export interface AddDomainWizardProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onSuccess?: (domain: DomainItem) => void;
}

export function isRequiredMailDNSReady(result: DNSCheckResult | null): boolean {
  if (!result || !result.records || result.records.length === 0) return false;
  const mxOk = result.records.some(
    (r) => r.type.toUpperCase() === "MX" && r.status === "ok",
  );
  const spfOk = result.records.some(
    (r) =>
      r.type.toUpperCase() === "TXT" &&
      (r.expected.toLowerCase().includes("v=spf1") ||
        r.name === "@" ||
        !r.name.includes("_")) &&
      r.status === "ok",
  );
  const dkimOk = result.records.some(
    (r) =>
      r.type.toUpperCase() === "TXT" &&
      r.name.toLowerCase().includes("_domainkey") &&
      r.status === "ok",
  );
  return mxOk && spfOk && dkimOk;
}

export function dnsCheckStatusVariant(
  status: DNSRecordCheckStatus,
): "success" | "warning" | "destructive" | "outline" {
  switch (status) {
    case "ok":
      return "success";
    case "mismatch":
    case "conflict":
      return "destructive";
    case "missing":
    default:
      return "warning";
  }
}

export function CopyableRecordRow({
  label,
  name,
  value,
  copiedKey,
  onCopy,
}: {
  label: string;
  name?: string;
  value: string;
  copiedKey: string | null;
  onCopy: (key: string, text: string) => void;
}) {
  const { t } = useTranslation();
  const rowKey = `${label}:${name ?? ""}`;
  const isCopied = copiedKey === rowKey;
  return (
    <div className="flex flex-col gap-1.5 rounded-md border bg-muted/30 p-2.5 text-xs sm:flex-row sm:items-center sm:justify-between">
      <div className="min-w-0 space-y-0.5">
        <div className="flex items-center gap-2">
          <Badge variant="outline" className="font-mono text-[11px]">
            {label}
          </Badge>
          {name && (
            <span className="font-mono text-muted-foreground truncate">
              {name}
            </span>
          )}
        </div>
        <p className="font-mono text-foreground break-all">{value}</p>
      </div>
      <Button
        type="button"
        size="sm"
        variant="ghost"
        className="shrink-0 self-end sm:self-center"
        onClick={() => onCopy(rowKey, value)}
      >
        {isCopied ? (
          <>
            <Check className="h-3.5 w-3.5 mr-1 text-emerald-600" />
            {t("action.copied", { defaultValue: "已复制" })}
          </>
        ) : (
          <>
            <Copy className="h-3.5 w-3.5 mr-1" />
            {t("action.copy", { defaultValue: "复制" })}
          </>
        )}
      </Button>
    </div>
  );
}

export function DNSGuidanceRecords({
  fqdn,
  guidance,
}: {
  fqdn: string;
  guidance: DNSGuidance;
}) {
  const { t } = useTranslation();
  const [copiedKey, setCopiedKey] = useState<string | null>(null);

  const handleCopy = useCallback((key: string, text: string) => {
    void navigator.clipboard?.writeText(text);
    setCopiedKey(key);
    window.setTimeout(() => {
      setCopiedKey((prev) => (prev === key ? null : prev));
    }, 1800);
  }, []);

  const rawRows: ({ label: string; name?: string; value?: string } | null)[] = [
    guidance.verification_value
      ? {
          label: t("domains.wizard.txt_verify"),
          name: guidance.verification_name ?? `_urmail-verify.${fqdn}`,
          value: guidance.verification_value,
        }
      : null,
    { label: "MX", name: fqdn, value: guidance.mx },
    { label: "TXT (SPF)", name: fqdn, value: guidance.spf },
    guidance.dkim
      ? {
          label: "TXT (DKIM)",
          name: `mail._domainkey.${fqdn}`,
          value: guidance.dkim,
        }
      : null,
    {
      label: "TXT (DMARC)",
      name: `_dmarc.${fqdn}`,
      value: guidance.dmarc,
    },
    guidance.autoconfig
      ? {
          label: "CNAME / SRV",
          name: `autoconfig.${fqdn}`,
          value: guidance.autoconfig,
        }
      : null,
    guidance.autodiscover
      ? {
          label: "SRV",
          name: `_autodiscover._tcp.${fqdn}`,
          value: guidance.autodiscover,
        }
      : null,
  ];
  const rows = rawRows.filter(
    (item): item is { label: string; name?: string; value: string } =>
      Boolean(item && item.value),
  );

  return (
    <div className="space-y-2 max-h-72 overflow-y-auto pr-1">
      <p className="text-xs text-muted-foreground">
        {t("domains.wizard.manual_hint", {
          defaultValue:
            "请在您的域名 DNS 服务商处添加以下解析记录（全部支持一键复制）：",
        })}
      </p>
      {rows.map((row) => (
        <CopyableRecordRow
          key={`${row.label}:${row.name ?? ""}`}
          label={row.label}
          name={row.name}
          value={row.value}
          copiedKey={copiedKey}
          onCopy={handleCopy}
        />
      ))}
    </div>
  );
}

export function DNSCheckStatusList({
  result,
  polling,
  onCheckNow,
  checking,
}: {
  result: DNSCheckResult | null;
  polling: boolean;
  onCheckNow: () => void;
  checking: boolean;
}) {
  const { t } = useTranslation();

  const statusLabel = (status: DNSRecordCheckStatus) => {
    switch (status) {
      case "ok":
        return t("dns.check.status_ok", { defaultValue: "正常" });
      case "mismatch":
        return t("dns.check.status_mismatch", { defaultValue: "不匹配" });
      case "conflict":
        return t("dns.check.status_conflict", { defaultValue: "存在冲突" });
      case "missing":
      default:
        return t("dns.check.status_missing", { defaultValue: "缺失" });
    }
  };

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2 text-xs text-muted-foreground">
          {polling && (
            <>
              <Loader2 className="h-3.5 w-3.5 animate-spin text-primary" />
              <span>
                {t("dns.check.auto_poll", {
                  defaultValue: "每 12 秒自动检测中…",
                })}
              </span>
            </>
          )}
          {!polling && isRequiredMailDNSReady(result) && (
            <span className="flex items-center gap-1 text-emerald-600 font-medium">
              <CheckCircle2 className="h-4 w-4" />
              {t("domains.wizard.dns_ready", {
                defaultValue: "核心邮件 DNS（MX / SPF / DKIM）已全部生效！",
              })}
            </span>
          )}
        </div>
        <Button
          type="button"
          size="sm"
          variant="outline"
          onClick={onCheckNow}
          disabled={checking}
        >
          <RefreshCw
            className={`h-3.5 w-3.5 mr-1.5 ${checking ? "animate-spin" : ""}`}
          />
          {t("dns.check.now", { defaultValue: "立即检测" })}
        </Button>
      </div>

      {result && result.records.length > 0 ? (
        <div className="space-y-2 max-h-64 overflow-y-auto pr-1">
          {result.records.map((rec: DNSRecordCheck, idx: number) => (
            <div
              key={`${rec.type}:${rec.name}:${idx}`}
              className="flex items-start justify-between gap-3 rounded-md border p-2.5 text-xs"
            >
              <div className="min-w-0 space-y-0.5">
                <div className="flex items-center gap-2 flex-wrap">
                  <Badge variant="outline" className="font-mono text-[11px]">
                    {rec.type}
                  </Badge>
                  <span className="font-mono font-medium truncate">
                    {rec.name}
                  </span>
                  {!rec.required && (
                    <Badge variant="secondary" className="text-[10px]">
                      {t("domains.wizard.optional", { defaultValue: "可选" })}
                    </Badge>
                  )}
                </div>
                <p className="text-muted-foreground font-mono break-all">
                  {t("dns.check.expected", { defaultValue: "期望值" })}:{" "}
                  {rec.expected}
                </p>
                {rec.observed && rec.observed.length > 0 && (
                  <p className="text-muted-foreground font-mono break-all">
                    {t("dns.check.observed", { defaultValue: "当前值" })}:{" "}
                    {rec.observed.join(", ")}
                  </p>
                )}
              </div>
              <Badge
                variant={dnsCheckStatusVariant(rec.status)}
                className="shrink-0"
              >
                {statusLabel(rec.status)}
              </Badge>
            </div>
          ))}
        </div>
      ) : (
        <div className="rounded-md border border-dashed p-6 text-center text-xs text-muted-foreground">
          {checking
            ? t("state.loading", { defaultValue: "检测中…" })
            : t("domains.wizard.no_records_yet", {
                defaultValue: "点击“立即检测”获取最新 DNS 解析状态。",
              })}
        </div>
      )}
    </div>
  );
}

export function ProviderCredentialSelector({
  fqdn,
  platformCreds,
  loadingCreds,
  credSource,
  onCredSourceChange,
  selectedCredId,
  onSelectCredId,
  zoneName,
  onZoneNameChange,
  matchedZoneId,
  matchingZone,
  provider,
  onProviderChange,
  credentials,
  onCredentialsChange,
}: {
  fqdn: string;
  platformCreds: PlatformDNSCredential[];
  loadingCreds: boolean;
  credSource: "platform" | "custom";
  onCredSourceChange: (src: "platform" | "custom") => void;
  selectedCredId: number | null;
  onSelectCredId: (id: number) => void;
  zoneName: string;
  onZoneNameChange: (z: string) => void;
  matchedZoneId: string | null;
  matchingZone: boolean;
  provider: DNSProviderType;
  onProviderChange: (p: DNSProviderType) => void;
  credentials: DNSProviderCredentialsInput;
  onCredentialsChange: (c: DNSProviderCredentialsInput) => void;
}) {
  const { t } = useTranslation();

  if (loadingCreds) {
    return (
      <div className="flex items-center gap-2 py-4 text-sm text-muted-foreground">
        <Loader2 className="h-4 w-4 animate-spin" />
        {t("state.loading", { defaultValue: "正在加载平台 DNS 凭据…" })}
      </div>
    );
  }

  return (
    <div className="space-y-3">
      {platformCreds.length > 0 && (
        <div className="flex gap-2">
          <Button
            type="button"
            size="sm"
            variant={credSource === "platform" ? "default" : "outline"}
            onClick={() => onCredSourceChange("platform")}
          >
            {t("dns.vault.use_platform", {
              defaultValue: "从平台凭据库选择",
            })}
          </Button>
          <Button
            type="button"
            size="sm"
            variant={credSource === "custom" ? "default" : "outline"}
            onClick={() => onCredSourceChange("custom")}
          >
            {t("dns.vault.use_custom", { defaultValue: "使用自定义凭据" })}
          </Button>
        </div>
      )}

      {credSource === "platform" && platformCreds.length > 0 ? (
        <div className="space-y-3 rounded-md border p-3">
          <div className="space-y-1.5">
            <label className="text-xs font-medium">
              {t("dns.vault.title", { defaultValue: "平台 DNS 凭据" })}
            </label>
            <Select
              value={selectedCredId ? String(selectedCredId) : ""}
              onValueChange={(val) => onSelectCredId(Number(val))}
            >
              <SelectTrigger>
                <SelectValue
                  placeholder={t("domains.wizard.select_cred", {
                    defaultValue: "选择 DNS 凭据",
                  })}
                />
              </SelectTrigger>
              <SelectContent>
                {platformCreds.map((cred) => (
                  <SelectItem key={cred.id} value={String(cred.id)}>
                    {cred.name} ({cred.provider})
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>

          <div className="space-y-1.5">
            <label className="text-xs font-medium">
              {t("domains.wizard.zone_label", { defaultValue: "托管 Zone" })}
            </label>
            <div className="flex items-center gap-2">
              <Input
                value={zoneName}
                onChange={(e) => onZoneNameChange(e.target.value)}
                placeholder={fqdn || "example.com"}
              />
              {matchingZone && (
                <Loader2 className="h-4 w-4 animate-spin text-muted-foreground shrink-0" />
              )}
            </div>
            {matchedZoneId && (
              <p className="text-xs text-emerald-600 flex items-center gap-1">
                <CheckCircle2 className="h-3.5 w-3.5" />
                {t("dns.vault.matched_zone", {
                  zone: `${zoneName} (${matchedZoneId})`,
                  defaultValue: `已自动匹配 Zone：${zoneName} (${matchedZoneId})`,
                })}
              </p>
            )}
          </div>
        </div>
      ) : (
        <div className="space-y-3 rounded-md border p-3">
          <div className="grid gap-3 sm:grid-cols-2">
            <div className="space-y-1.5">
              <label className="text-xs font-medium">
                {t("dns.vault.provider", { defaultValue: "DNS 服务商" })}
              </label>
              <Select
                value={provider}
                onValueChange={(v) => onProviderChange(v as DNSProviderType)}
              >
                <SelectTrigger>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="cloudflare">Cloudflare</SelectItem>
                  <SelectItem value="aliyun">
                    {t("dns.provider.aliyun")}
                  </SelectItem>
                  <SelectItem value="dnspod">DNSPod</SelectItem>
                  <SelectItem value="tencent">
                    {t("dns.provider.tencent")}
                  </SelectItem>
                </SelectContent>
              </Select>
            </div>
            <div className="space-y-1.5">
              <label className="text-xs font-medium">
                {t("domains.wizard.zone_label", { defaultValue: "Zone 域名" })}
              </label>
              <Input
                value={zoneName}
                onChange={(e) => onZoneNameChange(e.target.value)}
                placeholder={fqdn || "example.com"}
              />
            </div>
          </div>

          {provider === "cloudflare" ? (
            <div className="space-y-1.5">
              <label className="text-xs font-medium">API Token</label>
              <Input
                type="password"
                value={credentials.api_token ?? ""}
                onChange={(e) =>
                  onCredentialsChange({
                    ...credentials,
                    api_token: e.target.value,
                  })
                }
                placeholder="Cloudflare API Token"
              />
            </div>
          ) : (
            <div className="grid gap-3 sm:grid-cols-2">
              <div className="space-y-1.5">
                <label className="text-xs font-medium">
                  AccessKey ID / SecretId
                </label>
                <Input
                  value={credentials.access_key_id ?? ""}
                  onChange={(e) =>
                    onCredentialsChange({
                      ...credentials,
                      access_key_id: e.target.value,
                    })
                  }
                  placeholder="AccessKey ID"
                />
              </div>
              <div className="space-y-1.5">
                <label className="text-xs font-medium">
                  AccessKey Secret / SecretKey
                </label>
                <Input
                  type="password"
                  value={credentials.access_key_secret ?? ""}
                  onChange={(e) =>
                    onCredentialsChange({
                      ...credentials,
                      access_key_secret: e.target.value,
                    })
                  }
                  placeholder="AccessKey Secret"
                />
              </div>
            </div>
          )}
        </div>
      )}
    </div>
  );
}

export function AddDomainWizard({
  open,
  onOpenChange,
  onSuccess,
}: AddDomainWizardProps) {
  const { t } = useTranslation();
  const errorMessage = useApiErrorMessage();

  const [step, setStep] = useState<1 | 2 | 3 | 4>(1);
  const [fqdn, setFqdn] = useState("");
  const [dnsMode, setDnsMode] = useState<DNSSetupMode>("provider");
  const [showAdvanced, setShowAdvanced] = useState(false);

  const [createdDomain, setCreatedDomain] = useState<DomainItem | null>(null);
  const [dnsGuidance, setDnsGuidance] = useState<DNSGuidance | null>(null);

  // Provider credential state
  const [platformCreds, setPlatformCreds] = useState<PlatformDNSCredential[]>(
    [],
  );
  const [loadingCreds, setLoadingCreds] = useState(false);
  const [credSource, setCredSource] = useState<"platform" | "custom">(
    "platform",
  );
  const [selectedCredId, setSelectedCredId] = useState<number | null>(null);
  const [zoneName, setZoneName] = useState("");
  const [matchedZoneId, setMatchedZoneId] = useState<string | null>(null);
  const [matchingZone, setMatchingZone] = useState(false);
  const [provider, setProvider] = useState<DNSProviderType>("cloudflare");
  const [credentials, setCredentials] = useState<DNSProviderCredentialsInput>(
    {},
  );

  // Step 3: plan / verify state
  const [plan, setPlan] = useState<DNSPlan | null>(null);
  const [loadingPlan, setLoadingPlan] = useState(false);
  const [verifyStatus, setVerifyStatus] = useState<string | null>(null);

  // Step 4: DNS check polling
  const [checkResult, setCheckResult] = useState<DNSCheckResult | null>(null);
  const [checkingDns, setCheckingDns] = useState(false);

  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [copiedKey, setCopiedKey] = useState<string | null>(null);

  const normalizedFqdn = useMemo(() => fqdn.trim().toLowerCase(), [fqdn]);

  const resetWizard = useCallback(() => {
    setStep(1);
    setFqdn("");
    setDnsMode("provider");
    setShowAdvanced(false);
    setCreatedDomain(null);
    setDnsGuidance(null);
    setPlatformCreds([]);
    setCredSource("platform");
    setSelectedCredId(null);
    setZoneName("");
    setMatchedZoneId(null);
    setProvider("cloudflare");
    setCredentials({});
    setPlan(null);
    setVerifyStatus(null);
    setCheckResult(null);
    setError(null);
    setSubmitting(false);
  }, []);

  useEffect(() => {
    if (!open) {
      resetWizard();
    }
  }, [open, resetWizard]);

  // Load platform credentials when entering step 2 in provider mode
  useEffect(() => {
    if (!open || step !== 2 || dnsMode !== "provider") return;
    let active = true;
    setLoadingCreds(true);
    fetchPlatformDNSCredentials()
      .then(async (creds) => {
        if (!active) return;
        setPlatformCreds(creds);
        if (creds.length > 0) {
          setCredSource("platform");
          if (normalizedFqdn) {
            const matches = await Promise.allSettled(
              creds.map(async (c) => ({
                id: c.id,
                res: await matchPlatformDNSZone(c.id, normalizedFqdn),
              })),
            );
            if (!active) return;
            const hit = matches.find(
              (m) => m.status === "fulfilled" && m.value.res.matched,
            );
            if (hit && hit.status === "fulfilled") {
              setSelectedCredId(hit.value.id);
              if (hit.value.res.zone_name) setZoneName(hit.value.res.zone_name);
              if (hit.value.res.zone_id)
                setMatchedZoneId(hit.value.res.zone_id);
              return;
            }
          }
          setSelectedCredId((prev) => prev ?? creds[0].id);
        } else {
          setCredSource("custom");
        }
      })
      .catch(() => {
        if (!active) return;
        setCredSource("custom");
      })
      .finally(() => {
        if (active) setLoadingCreds(false);
      });
    return () => {
      active = false;
    };
  }, [open, step, dnsMode]);

  // Auto-match zone when selecting a platform credential
  useEffect(() => {
    if (
      !open ||
      step !== 2 ||
      dnsMode !== "provider" ||
      credSource !== "platform" ||
      !selectedCredId ||
      !normalizedFqdn
    ) {
      return;
    }
    let active = true;
    setMatchingZone(true);
    setMatchedZoneId(null);
    matchPlatformDNSZone(selectedCredId, normalizedFqdn)
      .then((res) => {
        if (!active) return;
        if (res.matched && res.zone_name) {
          setZoneName(res.zone_name);
          setMatchedZoneId(res.zone_id ?? null);
        } else {
          setZoneName(normalizedFqdn);
        }
      })
      .catch(() => {
        if (!active) return;
        setZoneName(normalizedFqdn);
      })
      .finally(() => {
        if (active) setMatchingZone(false);
      });
    return () => {
      active = false;
    };
  }, [open, step, dnsMode, credSource, selectedCredId, normalizedFqdn]);

  const runDnsCheck = useCallback(
    async (domainId: number) => {
      setCheckingDns(true);
      try {
        const res = await checkDomainDNS(domainId);
        setCheckResult(res);
      } catch (err) {
        setError(errorMessage(err));
      } finally {
        setCheckingDns(false);
      }
    },
    [errorMessage],
  );

  // Step 4 polling every 12s until MX/SPF/DKIM are ok
  const allRequiredOk = isRequiredMailDNSReady(checkResult);
  useEffect(() => {
    if (!open || step !== 4 || !createdDomain || allRequiredOk) return;
    void runDnsCheck(createdDomain.id);
    const timer = window.setInterval(() => {
      void runDnsCheck(createdDomain.id);
    }, DNS_POLL_INTERVAL_MS);
    return () => window.clearInterval(timer);
  }, [open, step, createdDomain, allRequiredOk, runDnsCheck]);

  const handleCopy = useCallback((key: string, text: string) => {
    void navigator.clipboard?.writeText(text);
    setCopiedKey(key);
    window.setTimeout(() => {
      setCopiedKey((prev) => (prev === key ? null : prev));
    }, 1800);
  }, []);

  const ensureDomainCreated = useCallback(async (): Promise<DomainItem> => {
    if (createdDomain && createdDomain.fqdn === normalizedFqdn) {
      return createdDomain;
    }
    const res = await createDomain({
      fqdn: normalizedFqdn,
      mode: dnsMode === "managed" ? "managed" : "delegated",
      dns_setup_mode: dnsMode,
    });
    setCreatedDomain(res.domain);
    setDnsGuidance(res.dns_guidance);
    return res.domain;
  }, [createdDomain, normalizedFqdn, dnsMode]);

  const handleStep1Next = async () => {
    setError(null);
    if (!normalizedFqdn || !normalizedFqdn.includes(".")) {
      setError(
        t("domains.wizard.invalid_fqdn", {
          defaultValue: "请输入有效的域名，例如 example.com。",
        }),
      );
      return;
    }
    if (dnsMode === "provider") {
      setZoneName((prev) => prev || normalizedFqdn);
      setStep(2);
      return;
    }
    setSubmitting(true);
    try {
      await ensureDomainCreated();
      setStep(2);
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setSubmitting(false);
    }
  };

  const loadDNSPlanPreview = useCallback(
    async (domainId: number) => {
      setLoadingPlan(true);
      setError(null);
      try {
        const res = await previewDNSPlan(domainId, { kind: "provider" });
        setPlan(res.plan);
      } catch (err) {
        setError(errorMessage(err));
      } finally {
        setLoadingPlan(false);
      }
    },
    [errorMessage],
  );

  const handleBindProviderAndNext = async () => {
    setError(null);
    setSubmitting(true);
    try {
      const domain = await ensureDomainCreated();
      const payload =
        credSource === "platform" && selectedCredId
          ? {
              platform_credential_id: selectedCredId,
              zone: zoneName.trim() || normalizedFqdn,
              auto_verify: true,
            }
          : {
              provider,
              zone: zoneName.trim() || normalizedFqdn,
              credentials,
              auto_verify: true,
            };
      const bindRes = await bindDomainDNSCredential(domain.id, payload);
      if (bindRes?.domain) {
        setCreatedDomain(bindRes.domain);
      }
      setStep(3);
      await loadDNSPlanPreview(domain.id);
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setSubmitting(false);
    }
  };

  const handleConfirmPlan = async () => {
    if (!createdDomain || !plan) return;
    setError(null);
    setSubmitting(true);
    try {
      await confirmDNSPlan(createdDomain.id, plan.id, plan.source_digest);
      setStep(4);
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setSubmitting(false);
    }
  };

  const handleManualVerify = async () => {
    if (!createdDomain) return;
    setError(null);
    setSubmitting(true);
    try {
      const res = await verifyDomain(createdDomain.id);
      setVerifyStatus(res.status);
      const check = await checkDomainDNS(createdDomain.id);
      setCheckResult(check);
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setSubmitting(false);
    }
  };

  const handleFinishToDetail = () => {
    if (createdDomain) {
      onSuccess?.(createdDomain);
    }
    onOpenChange(false);
  };

  const stepLabels = [
    t("domains.wizard.step1", { defaultValue: "1. 域名与模式" }),
    t("domains.wizard.step2", { defaultValue: "2. 配置解析" }),
    t("domains.wizard.step3", { defaultValue: "3. 预览 / 验证" }),
    t("domains.wizard.step4", { defaultValue: "4. 实时检测" }),
  ];

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-w-2xl">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <Globe className="h-5 w-5 text-primary" />
            {t("domains.wizard.title", { defaultValue: "添加邮件域名向导" })}
          </DialogTitle>
          <DialogDescription>
            {t("domains.wizard.subtitle", {
              defaultValue:
                "按步骤绑定域名、配置 DNS 记录并验证邮件解析生效状态。",
            })}
          </DialogDescription>
        </DialogHeader>

        {/* Stepper */}
        <div className="grid grid-cols-4 gap-1.5 text-xs">
          {stepLabels.map((label, idx) => {
            const num = (idx + 1) as 1 | 2 | 3 | 4;
            const active = step === num;
            const done = step > num;
            return (
              <div
                key={label}
                className={`rounded-md border px-2 py-1.5 text-center font-medium truncate ${
                  active
                    ? "border-primary bg-primary/10 text-primary"
                    : done
                      ? "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-400"
                      : "text-muted-foreground"
                }`}
              >
                {label}
              </div>
            );
          })}
        </div>

        {error && (
          <div
            role="alert"
            className="flex items-center gap-2 rounded-md border border-destructive/40 bg-destructive/10 px-3 py-2 text-xs text-destructive"
          >
            <AlertCircle className="h-4 w-4 shrink-0" />
            <span>{error}</span>
          </div>
        )}

        {/* Step 1: Domain & Mode */}
        {step === 1 && (
          <div className="space-y-4">
            <div className="space-y-1.5">
              <label className="text-sm font-medium">
                {t("domains.wizard.fqdn_label", {
                  defaultValue: "域名 (FQDN)",
                })}
              </label>
              <Input
                value={fqdn}
                onChange={(e) => setFqdn(e.target.value)}
                placeholder="example.com"
                autoFocus
              />
            </div>

            <div className="space-y-2">
              <label className="text-sm font-medium">
                {t("domains.wizard.dns_mode_label", {
                  defaultValue: "DNS 解析方式",
                })}
              </label>

              <button
                type="button"
                onClick={() => setDnsMode("provider")}
                className={`w-full rounded-lg border p-3 text-left transition-colors ${
                  dnsMode === "provider"
                    ? "border-primary bg-primary/5"
                    : "hover:bg-muted/40"
                }`}
              >
                <div className="flex items-center justify-between">
                  <span className="font-medium text-sm flex items-center gap-1.5">
                    <Sparkles className="h-4 w-4 text-primary" />
                    {t("domains.wizard.mode_provider", {
                      defaultValue: "服务商 API 自动解析",
                    })}
                  </span>
                  <Badge variant="success">
                    {t("domains.wizard.recommended", { defaultValue: "推荐" })}
                  </Badge>
                </div>
                <p className="text-xs text-muted-foreground mt-1">
                  {t("domains.wizard.mode_provider_desc", {
                    defaultValue:
                      "支持 Cloudflare、阿里云、DNSPod、腾讯云，自动完成域名验证与 MX/SPF/DKIM/DMARC 记录下发。",
                  })}
                </p>
              </button>

              <button
                type="button"
                onClick={() => setDnsMode("manual")}
                className={`w-full rounded-lg border p-3 text-left transition-colors ${
                  dnsMode === "manual"
                    ? "border-primary bg-primary/5"
                    : "hover:bg-muted/40"
                }`}
              >
                <div className="font-medium text-sm">
                  {t("domains.wizard.mode_manual", {
                    defaultValue: "手动配置 DNS",
                  })}
                </div>
                <p className="text-xs text-muted-foreground mt-1">
                  {t("domains.wizard.mode_manual_desc", {
                    defaultValue:
                      "获取 TXT 验证记录与完整邮件解析指引，自行在域名服务商控制台添加。",
                  })}
                </p>
              </button>

              <div className="pt-1">
                <button
                  type="button"
                  onClick={() => setShowAdvanced((v) => !v)}
                  className="inline-flex items-center gap-1 text-xs text-muted-foreground hover:text-foreground"
                >
                  {showAdvanced ? (
                    <ChevronDown className="h-3.5 w-3.5" />
                  ) : (
                    <ChevronRight className="h-3.5 w-3.5" />
                  )}
                  {t("domains.wizard.advanced_options", {
                    defaultValue: "高级选项",
                  })}
                </button>

                {showAdvanced && (
                  <button
                    type="button"
                    onClick={() => setDnsMode("managed")}
                    className={`mt-2 w-full rounded-lg border p-3 text-left transition-colors ${
                      dnsMode === "managed"
                        ? "border-primary bg-primary/5"
                        : "hover:bg-muted/40"
                    }`}
                  >
                    <div className="font-medium text-sm flex items-center gap-1.5">
                      <Server className="h-4 w-4 text-muted-foreground" />
                      {t("domains.wizard.mode_managed", {
                        defaultValue: "本机 NSD 权威托管",
                      })}
                    </div>
                    <p className="text-xs text-muted-foreground mt-1">
                      {t("domains.wizard.mode_managed_desc", {
                        defaultValue:
                          "将域名 NS 服务器指向本机 NSD，由平台直接托管全部 DNS 记录。",
                      })}
                    </p>
                  </button>
                )}
              </div>
            </div>
          </div>
        )}

        {/* Step 2: Configure DNS */}
        {step === 2 && (
          <div className="space-y-4">
            {dnsMode === "provider" && (
              <ProviderCredentialSelector
                fqdn={normalizedFqdn}
                platformCreds={platformCreds}
                loadingCreds={loadingCreds}
                credSource={credSource}
                onCredSourceChange={setCredSource}
                selectedCredId={selectedCredId}
                onSelectCredId={setSelectedCredId}
                zoneName={zoneName}
                onZoneNameChange={setZoneName}
                matchedZoneId={matchedZoneId}
                matchingZone={matchingZone}
                provider={provider}
                onProviderChange={setProvider}
                credentials={credentials}
                onCredentialsChange={setCredentials}
              />
            )}

            {dnsMode === "manual" && dnsGuidance && (
              <DNSGuidanceRecords
                fqdn={normalizedFqdn}
                guidance={dnsGuidance}
              />
            )}

            {dnsMode === "managed" && (
              <div className="space-y-3">
                <p className="text-xs text-muted-foreground">
                  {t("domains.wizard.managed_ns_hint", {
                    defaultValue:
                      "请在您的域名注册商处将域名的权威名称服务器 (NS) 修改为以下地址：",
                  })}
                </p>
                <div className="space-y-2">
                  {(dnsGuidance?.nameservers ?? []).length > 0 ? (
                    (dnsGuidance?.nameservers ?? []).map((ns, idx) => (
                      <CopyableRecordRow
                        key={ns}
                        label={`NS ${idx + 1}`}
                        name={normalizedFqdn}
                        value={ns}
                        copiedKey={copiedKey}
                        onCopy={handleCopy}
                      />
                    ))
                  ) : (
                    <p className="text-xs text-muted-foreground rounded-md border p-3">
                      {t("domains.wizard.managed_ns_empty", {
                        defaultValue:
                          "域名已创建为本机 NSD 权威托管模式，请前往域名详情页查看与配置解析记录。",
                      })}
                    </p>
                  )}
                </div>
              </div>
            )}
          </div>
        )}

        {/* Step 3: Preview & Apply / Verify */}
        {step === 3 && (
          <div className="space-y-4">
            {dnsMode === "provider" && (
              <div className="space-y-3">
                {loadingPlan ? (
                  <div className="flex items-center gap-2 py-6 justify-center text-sm text-muted-foreground">
                    <Loader2 className="h-4 w-4 animate-spin" />
                    {t("domains.wizard.generating_plan", {
                      defaultValue: "正在生成 DNS 变更计划…",
                    })}
                  </div>
                ) : plan ? (
                  <>
                    <div className="flex items-center justify-between rounded-md border bg-muted/30 px-3 py-2 text-xs">
                      <span>
                        {t("domains.wizard.plan_summary", {
                          count: (plan.changes?.actions ?? []).length,
                          defaultValue: `预计执行 ${(plan.changes?.actions ?? []).length} 项 DNS 记录变更`,
                        })}
                      </span>
                      {(plan.changes?.conflicts ?? []).length > 0 && (
                        <Badge variant="warning">
                          {(plan.changes?.conflicts ?? []).length}{" "}
                          {t("domains.wizard.conflicts", {
                            defaultValue: "项冲突",
                          })}
                        </Badge>
                      )}
                    </div>
                    <div className="space-y-1.5 max-h-60 overflow-y-auto pr-1">
                      {(plan.changes?.actions ?? []).map((act, idx) => (
                        <div
                          key={`${act.kind}:${act.after.type}:${act.after.name}:${idx}`}
                          className="rounded-md border p-2 text-xs space-y-0.5"
                        >
                          <div className="flex items-center gap-2">
                            <Badge variant="outline" className="uppercase">
                              {act.kind}
                            </Badge>
                            <Badge variant="secondary" className="font-mono">
                              {act.after.type}
                            </Badge>
                            <span className="font-mono truncate">
                              {act.after.name}
                            </span>
                          </div>
                          <p className="font-mono text-muted-foreground break-all">
                            {act.after.value}
                          </p>
                        </div>
                      ))}
                    </div>
                  </>
                ) : (
                  <div className="text-center py-4">
                    <Button
                      type="button"
                      variant="outline"
                      size="sm"
                      onClick={() =>
                        createdDomain &&
                        void loadDNSPlanPreview(createdDomain.id)
                      }
                    >
                      <RefreshCw className="h-3.5 w-3.5 mr-1.5" />
                      {t("domains.wizard.retry_plan", {
                        defaultValue: "重新生成 DNS 计划",
                      })}
                    </Button>
                  </div>
                )}
              </div>
            )}

            {dnsMode === "manual" && (
              <div className="space-y-3">
                <div className="flex items-center justify-between gap-2 rounded-md border p-3">
                  <div className="text-xs text-muted-foreground">
                    {t("domains.wizard.manual_verify_desc", {
                      defaultValue:
                        "添加 TXT 验证记录与邮件解析记录后，点击右侧按钮立即验证。",
                    })}
                  </div>
                  <Button
                    type="button"
                    size="sm"
                    onClick={handleManualVerify}
                    disabled={submitting}
                  >
                    {submitting && (
                      <Loader2 className="h-3.5 w-3.5 mr-1.5 animate-spin" />
                    )}
                    {t("domains.wizard.verify_now_btn", {
                      defaultValue: "我已添加记录，立即验证",
                    })}
                  </Button>
                </div>

                {verifyStatus && (
                  <div className="flex items-center gap-2 text-xs">
                    <span>
                      {t("domains.wizard.verify_result", {
                        defaultValue: "验证状态：",
                      })}
                    </span>
                    <Badge
                      variant={
                        verifyStatus === "active" ? "success" : "warning"
                      }
                    >
                      {verifyStatus}
                    </Badge>
                  </div>
                )}

                {checkResult && (
                  <DNSCheckStatusList
                    result={checkResult}
                    polling={false}
                    onCheckNow={() =>
                      createdDomain && void runDnsCheck(createdDomain.id)
                    }
                    checking={checkingDns}
                  />
                )}
              </div>
            )}
          </div>
        )}

        {/* Step 4: Live Polling */}
        {step === 4 && createdDomain && (
          <DNSCheckStatusList
            result={checkResult}
            polling={!allRequiredOk}
            onCheckNow={() => void runDnsCheck(createdDomain.id)}
            checking={checkingDns}
          />
        )}

        <DialogFooter className="gap-2 sm:gap-0">
          {step > 1 && step < 4 && (
            <Button
              type="button"
              variant="outline"
              onClick={() =>
                setStep((s) => (s > 1 ? ((s - 1) as 1 | 2 | 3) : s))
              }
              disabled={submitting}
            >
              {t("action.back", { defaultValue: "上一步" })}
            </Button>
          )}

          {step === 1 && (
            <Button
              type="button"
              onClick={handleStep1Next}
              disabled={submitting}
            >
              {submitting && (
                <Loader2 className="h-4 w-4 mr-1.5 animate-spin" />
              )}
              {t("action.next", { defaultValue: "下一步" })}
            </Button>
          )}

          {step === 2 && dnsMode === "provider" && (
            <Button
              type="button"
              onClick={handleBindProviderAndNext}
              disabled={submitting || loadingCreds}
            >
              {submitting && (
                <Loader2 className="h-4 w-4 mr-1.5 animate-spin" />
              )}
              {t("domains.wizard.bind_and_preview", {
                defaultValue: "绑定凭据并预览计划",
              })}
            </Button>
          )}

          {step === 2 && dnsMode === "manual" && (
            <Button type="button" onClick={() => setStep(3)}>
              {t("action.next", { defaultValue: "下一步" })}
            </Button>
          )}

          {step === 2 && dnsMode === "managed" && (
            <>
              <Button
                type="button"
                variant="outline"
                onClick={() => setStep(4)}
              >
                {t("domains.wizard.go_live_check", {
                  defaultValue: "实时检测",
                })}
              </Button>
              <Button type="button" onClick={handleFinishToDetail}>
                {t("domains.wizard.goto_detail_configure", {
                  defaultValue: "前往域名详情配置记录",
                })}
              </Button>
            </>
          )}

          {step === 3 && dnsMode === "provider" && (
            <Button
              type="button"
              onClick={handleConfirmPlan}
              disabled={submitting || loadingPlan || !plan}
            >
              {submitting && (
                <Loader2 className="h-4 w-4 mr-1.5 animate-spin" />
              )}
              {t("domains.wizard.confirm_apply", {
                defaultValue: "确认并下发 DNS 记录",
              })}
            </Button>
          )}

          {step === 3 && dnsMode === "manual" && (
            <Button type="button" onClick={() => setStep(4)}>
              {t("domains.wizard.next_live_check", {
                defaultValue: "下一步：实时检测",
              })}
            </Button>
          )}

          {step === 4 && (
            <Button type="button" onClick={handleFinishToDetail}>
              {t("domains.wizard.enter_detail", {
                defaultValue: "进入域名详情",
              })}
            </Button>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
