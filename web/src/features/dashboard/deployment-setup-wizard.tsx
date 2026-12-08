import { useCallback, useEffect, useMemo, useState } from "react";
import { Link } from "react-router-dom";
import { useTranslation } from "react-i18next";
import {
  AlertCircle,
  ArrowUpRight,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Globe,
  Loader2,
  Mail,
  RefreshCw,
  Server,
  ShieldCheck,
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
  bindDomainDNSCredential,
  checkDomainDNS,
  confirmDNSPlan,
  createDomain,
  fetchDeploymentPreflight,
  fetchPlatformDNSCredentials,
  matchPlatformDNSZone,
  previewDNSPlan,
} from "@/features/domains/api";
import {
  CopyableRecordRow,
  DNSCheckStatusList,
  DNSGuidanceRecords,
  ProviderCredentialSelector,
  isRequiredMailDNSReady,
} from "@/features/domains/add-domain-wizard";
import type {
  DNSCheckResult,
  DNSGuidance,
  DNSPlan,
  DNSProviderCredentialsInput,
  DNSProviderType,
  DNSSetupMode,
  DeploymentPreflight,
  DomainItem,
  PlatformDNSCredential,
} from "@/features/domains/types";

const DNS_POLL_INTERVAL_MS = 12_000;

export interface DeploymentSetupWizardProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onCompleted?: () => void;
}

export function DeploymentSetupWizard({
  open,
  onOpenChange,
  onCompleted,
}: DeploymentSetupWizardProps) {
  const { t } = useTranslation();
  const errorMessage = useApiErrorMessage();

  const [step, setStep] = useState<1 | 2 | 3 | 4>(1);
  const [error, setError] = useState<string | null>(null);

  // Step 1: Preflight
  const [preflight, setPreflight] = useState<DeploymentPreflight | null>(null);
  const [loadingPreflight, setLoadingPreflight] = useState(false);

  // Step 2: First Domain
  const [fqdn, setFqdn] = useState("");
  const [dnsMode, setDnsMode] = useState<DNSSetupMode>("provider");
  const [showAdvanced, setShowAdvanced] = useState(false);
  const [createdDomain, setCreatedDomain] = useState<DomainItem | null>(null);
  const [dnsGuidance, setDnsGuidance] = useState<DNSGuidance | null>(null);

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
  const [plan, setPlan] = useState<DNSPlan | null>(null);
  const [planApplied, setPlanApplied] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [copiedKey, setCopiedKey] = useState<string | null>(null);

  // Step 3: Live DNS check
  const [checkResult, setCheckResult] = useState<DNSCheckResult | null>(null);
  const [checkingDns, setCheckingDns] = useState(false);

  const normalizedFqdn = useMemo(() => fqdn.trim().toLowerCase(), [fqdn]);

  const loadPreflight = useCallback(async () => {
    setLoadingPreflight(true);
    setError(null);
    try {
      const res = await fetchDeploymentPreflight();
      setPreflight(res);
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setLoadingPreflight(false);
    }
  }, [errorMessage]);

  useEffect(() => {
    if (open) {
      void loadPreflight();
    } else {
      setStep(1);
      setError(null);
      setFqdn("");
      setDnsMode("provider");
      setShowAdvanced(false);
      setCreatedDomain(null);
      setDnsGuidance(null);
      setPlan(null);
      setPlanApplied(false);
      setCheckResult(null);
      setSubmitting(false);
    }
  }, [open, loadPreflight]);

  // Load platform credentials when on Step 2 in provider mode
  useEffect(() => {
    if (!open || step !== 2 || dnsMode !== "provider") return;
    let active = true;
    setLoadingCreds(true);
    fetchPlatformDNSCredentials()
      .then((creds) => {
        if (!active) return;
        setPlatformCreds(creds);
        if (creds.length > 0) {
          setCredSource("platform");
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

  // Auto-match zone when fqdn or selectedCredId changes
  useEffect(() => {
    if (
      !open ||
      step !== 2 ||
      dnsMode !== "provider" ||
      credSource !== "platform" ||
      !selectedCredId ||
      !normalizedFqdn ||
      !normalizedFqdn.includes(".")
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

  // Step 3 polling every 12s
  const allRequiredOk = isRequiredMailDNSReady(checkResult);
  useEffect(() => {
    if (!open || step !== 3 || !createdDomain || allRequiredOk) return;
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

  const handleCreateAndConfigureDomain = async () => {
    setError(null);
    if (!normalizedFqdn || !normalizedFqdn.includes(".")) {
      setError(
        t("domains.wizard.invalid_fqdn", {
          defaultValue: "请输入有效的域名，例如 example.com。",
        }),
      );
      return;
    }

    setSubmitting(true);
    try {
      let domain = createdDomain;
      if (!domain || domain.fqdn !== normalizedFqdn) {
        const res = await createDomain({
          fqdn: normalizedFqdn,
          mode: dnsMode === "managed" ? "managed" : "delegated",
          dns_setup_mode: dnsMode,
        });
        domain = res.domain;
        setCreatedDomain(res.domain);
        setDnsGuidance(res.dns_guidance);
      }

      if (dnsMode === "provider") {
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
        if (bindRes.domain) {
          setCreatedDomain(bindRes.domain);
        }
        const planRes = await previewDNSPlan(domain.id, { kind: "provider" });
        setPlan(planRes.plan);
      }
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setSubmitting(false);
    }
  };

  const handleConfirmProviderPlan = async () => {
    if (!createdDomain || !plan) return;
    setError(null);
    setSubmitting(true);
    try {
      await confirmDNSPlan(createdDomain.id, plan.id, plan.source_digest);
      setPlanApplied(true);
      setStep(3);
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setSubmitting(false);
    }
  };

  const handleFinish = () => {
    onCompleted?.();
    onOpenChange(false);
  };

  const stepLabels = [
    t("setup.wizard.step_preflight", { defaultValue: "1. 服务器网络预检" }),
    t("setup.wizard.step_domain", { defaultValue: "2. 绑定主域名" }),
    t("setup.wizard.step_dns", { defaultValue: "3. DNS 实时检测" }),
    t("setup.wizard.step_mailbox", { defaultValue: "4. 创建首个邮箱" }),
  ];

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-w-2xl">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <ShieldCheck className="h-5 w-5 text-primary" />
            {t("setup.wizard.banner_title", {
              defaultValue: "新部署初始化向导",
            })}
          </DialogTitle>
          <DialogDescription>
            {t("setup.wizard.banner_desc", {
              defaultValue:
                "完成服务器网络预检、主域名绑定、DNS 生效检测与首个邮箱创建。",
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

        {/* Step 1: Server Preflight */}
        {step === 1 && (
          <div className="space-y-3">
            <div className="flex items-center justify-between">
              <span className="text-sm font-medium">
                {t("setup.wizard.step_preflight", {
                  defaultValue: "服务器环境预检",
                })}
              </span>
              <Button
                type="button"
                size="sm"
                variant="outline"
                onClick={() => void loadPreflight()}
                disabled={loadingPreflight}
              >
                <RefreshCw
                  className={`h-3.5 w-3.5 mr-1.5 ${loadingPreflight ? "animate-spin" : ""}`}
                />
                {t("setup.wizard.recheck", { defaultValue: "重新检测" })}
              </Button>
            </div>

            {loadingPreflight && !preflight ? (
              <div className="flex items-center gap-2 py-8 justify-center text-sm text-muted-foreground">
                <Loader2 className="h-4 w-4 animate-spin" />
                {t("state.loading", { defaultValue: "正在检测服务器环境…" })}
              </div>
            ) : preflight ? (
              <div className="space-y-2.5 text-sm">
                <div className="flex items-center justify-between rounded-md border p-3">
                  <div>
                    <div className="font-medium">
                      {t("setup.wizard.hostname_a", {
                        defaultValue: "主机名 A / AAAA 解析",
                      })}
                    </div>
                    <div className="text-xs text-muted-foreground font-mono mt-0.5">
                      {preflight.hostname}
                      {preflight.public_ip ? ` → ${preflight.public_ip}` : ""}
                      {preflight.ipv6 ? ` / ${preflight.ipv6}` : ""}
                    </div>
                  </div>
                  <Badge
                    variant={preflight.hostname_a_ok ? "success" : "warning"}
                  >
                    {preflight.hostname_a_ok
                      ? t("dns.check.status_ok", { defaultValue: "正常" })
                      : t("setup.wizard.not_ready", { defaultValue: "未就绪" })}
                  </Badge>
                </div>

                <div className="rounded-md border p-3 space-y-1.5">
                  <div className="flex items-center justify-between">
                    <span className="font-medium">
                      {t("setup.wizard.rdns", {
                        defaultValue: "反向解析 (rDNS / PTR)",
                      })}
                    </span>
                    <Badge variant={preflight.rdns_ok ? "success" : "warning"}>
                      {preflight.rdns_ok
                        ? t("dns.check.status_ok", { defaultValue: "正常" })
                        : t("setup.wizard.advisory", {
                            defaultValue: "建议配置",
                          })}
                    </Badge>
                  </div>
                  {!preflight.rdns_ok && (
                    <p className="text-xs text-muted-foreground">
                      {t("setup.wizard.rdns_hint", {
                        defaultValue:
                          "尚未检测到匹配的 PTR 反向解析记录。这不会阻塞后续配置，但建议您在云厂商控制台将服务器 IP 的 PTR 指向邮件主机名以提升外发投递率。",
                      })}
                    </p>
                  )}
                </div>

                <div className="flex items-center justify-between rounded-md border p-3">
                  <div className="font-medium">
                    {t("setup.wizard.tls_cert", {
                      defaultValue: "TLS 邮件主机证书",
                    })}
                  </div>
                  <Badge
                    variant={preflight.tls_cert_ok ? "success" : "warning"}
                  >
                    {preflight.tls_cert_ok
                      ? t("dns.check.status_ok", { defaultValue: "已就绪" })
                      : t("setup.wizard.pending_cert", {
                          defaultValue: "待签发",
                        })}
                  </Badge>
                </div>
              </div>
            ) : null}
          </div>
        )}

        {/* Step 2: Add First Domain */}
        {step === 2 && (
          <div className="space-y-4 max-h-[60vh] overflow-y-auto pr-1">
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
                disabled={Boolean(createdDomain)}
              />
            </div>

            {!createdDomain && (
              <div className="space-y-2">
                <label className="text-sm font-medium">
                  {t("domains.wizard.dns_mode_label", {
                    defaultValue: "DNS 解析方式",
                  })}
                </label>

                <div className="grid gap-2 sm:grid-cols-2">
                  <button
                    type="button"
                    onClick={() => setDnsMode("provider")}
                    className={`rounded-lg border p-2.5 text-left transition-colors ${
                      dnsMode === "provider"
                        ? "border-primary bg-primary/5"
                        : "hover:bg-muted/40"
                    }`}
                  >
                    <div className="flex items-center justify-between text-xs font-medium">
                      <span className="flex items-center gap-1">
                        <Sparkles className="h-3.5 w-3.5 text-primary" />
                        {t("domains.wizard.mode_provider", {
                          defaultValue: "服务商 API 自动解析",
                        })}
                      </span>
                      <Badge variant="success" className="text-[10px]">
                        {t("domains.wizard.recommended", {
                          defaultValue: "推荐",
                        })}
                      </Badge>
                    </div>
                  </button>

                  <button
                    type="button"
                    onClick={() => setDnsMode("manual")}
                    className={`rounded-lg border p-2.5 text-left transition-colors ${
                      dnsMode === "manual"
                        ? "border-primary bg-primary/5"
                        : "hover:bg-muted/40"
                    }`}
                  >
                    <div className="text-xs font-medium">
                      {t("domains.wizard.mode_manual", {
                        defaultValue: "手动配置 DNS",
                      })}
                    </div>
                  </button>
                </div>

                <div>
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
                      className={`mt-2 w-full rounded-lg border p-2.5 text-left text-xs transition-colors ${
                        dnsMode === "managed"
                          ? "border-primary bg-primary/5"
                          : "hover:bg-muted/40"
                      }`}
                    >
                      <span className="font-medium inline-flex items-center gap-1.5">
                        <Server className="h-3.5 w-3.5 text-muted-foreground" />
                        {t("domains.wizard.mode_managed", {
                          defaultValue: "本机 NSD 权威托管",
                        })}
                      </span>
                    </button>
                  )}
                </div>
              </div>
            )}

            {dnsMode === "provider" && !plan && (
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

            {dnsMode === "provider" && plan && (
              <div className="space-y-2 rounded-md border p-3">
                <div className="flex items-center justify-between text-xs">
                  <span className="font-medium">
                    {t("domains.wizard.plan_summary", {
                      count: (plan.changes?.actions ?? []).length,
                      defaultValue: `预计执行 ${(plan.changes?.actions ?? []).length} 项 DNS 记录变更`,
                    })}
                  </span>
                  {planApplied && (
                    <Badge variant="success">
                      {t("state.success", { defaultValue: "已下发" })}
                    </Badge>
                  )}
                </div>
                {!planApplied && (
                  <Button
                    type="button"
                    size="sm"
                    onClick={handleConfirmProviderPlan}
                    disabled={submitting}
                  >
                    {submitting && (
                      <Loader2 className="h-3.5 w-3.5 mr-1.5 animate-spin" />
                    )}
                    {t("domains.wizard.confirm_apply", {
                      defaultValue: "确认并下发 DNS 记录",
                    })}
                  </Button>
                )}
              </div>
            )}

            {dnsMode === "manual" && createdDomain && dnsGuidance && (
              <DNSGuidanceRecords
                fqdn={normalizedFqdn}
                guidance={dnsGuidance}
              />
            )}

            {dnsMode === "managed" && createdDomain && (
              <div className="space-y-2">
                {(dnsGuidance?.nameservers ?? []).map((ns, idx) => (
                  <CopyableRecordRow
                    key={ns}
                    label={`NS ${idx + 1}`}
                    name={normalizedFqdn}
                    value={ns}
                    copiedKey={copiedKey}
                    onCopy={handleCopy}
                  />
                ))}
              </div>
            )}

            {!createdDomain && (
              <Button
                type="button"
                onClick={handleCreateAndConfigureDomain}
                disabled={submitting}
              >
                {submitting && (
                  <Loader2 className="h-4 w-4 mr-1.5 animate-spin" />
                )}
                <Globe className="h-4 w-4 mr-1.5" />
                {dnsMode === "provider"
                  ? t("domains.wizard.bind_and_preview", {
                      defaultValue: "创建域名并生成 DNS 计划",
                    })
                  : t("domains.wizard.create_domain_btn", {
                      defaultValue: "创建域名并获取指引",
                    })}
              </Button>
            )}
          </div>
        )}

        {/* Step 3: Live DNS Detection */}
        {step === 3 && createdDomain && (
          <DNSCheckStatusList
            result={checkResult}
            polling={!allRequiredOk}
            onCheckNow={() => void runDnsCheck(createdDomain.id)}
            checking={checkingDns}
          />
        )}

        {/* Step 4: Create First Mailbox & Complete */}
        {step === 4 && (
          <div className="space-y-4 py-2">
            <div className="flex items-start gap-3 rounded-lg border border-emerald-500/30 bg-emerald-500/10 p-4">
              <CheckCircle2 className="h-5 w-5 text-emerald-600 shrink-0 mt-0.5" />
              <div className="space-y-1 text-sm">
                <div className="font-medium">
                  {t("setup.wizard.ready_title", {
                    defaultValue: "平台基础配置已完成",
                  })}
                </div>
                <p className="text-xs text-muted-foreground">
                  {t("setup.wizard.ready_desc", {
                    defaultValue:
                      "现在您可以前往创建首个邮箱账号，并使用网页邮箱开始收发邮件。",
                  })}
                </p>
              </div>
            </div>

            <div className="grid gap-3 sm:grid-cols-2">
              <Button asChild variant="default" onClick={handleFinish}>
                <Link to="/console/mailboxes">
                  <Mail className="h-4 w-4 mr-2" />
                  {t("page.dashboard.create_mailbox", {
                    defaultValue: "前往创建首个邮箱",
                  })}
                  <ArrowUpRight className="h-4 w-4 ml-1" />
                </Link>
              </Button>
              <Button asChild variant="outline" onClick={handleFinish}>
                <a href="/workspace/mail">
                  {t("page.dashboard.step_open_webmail", {
                    defaultValue: "打开网页邮箱",
                  })}
                  <ArrowUpRight className="h-4 w-4 ml-1" />
                </a>
              </Button>
            </div>
          </div>
        )}

        <DialogFooter className="gap-2 sm:gap-0">
          {step > 1 && (
            <Button
              type="button"
              variant="outline"
              onClick={() =>
                setStep((s) => (s > 1 ? ((s - 1) as 1 | 2 | 3 | 4) : s))
              }
              disabled={submitting}
            >
              {t("action.back", { defaultValue: "上一步" })}
            </Button>
          )}

          {step === 1 && (
            <Button type="button" onClick={() => setStep(2)}>
              {t("action.next", { defaultValue: "下一步" })}
            </Button>
          )}

          {step === 2 && (
            <Button
              type="button"
              onClick={() => setStep(3)}
              disabled={!createdDomain || submitting}
            >
              {t("domains.wizard.next_live_check", {
                defaultValue: "下一步：DNS 实时检测",
              })}
            </Button>
          )}

          {step === 3 && (
            <Button type="button" onClick={() => setStep(4)}>
              {t("action.next", { defaultValue: "下一步" })}
            </Button>
          )}

          {step === 4 && (
            <Button type="button" onClick={handleFinish}>
              {t("setup.wizard.finish", { defaultValue: "完成向导" })}
            </Button>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
