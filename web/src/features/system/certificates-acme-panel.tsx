import { useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { Plus, RefreshCw, ShieldCheck, Trash2, Upload } from "lucide-react";
import { formatH23DateTime } from "@/lib/format-h23";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { fetchPlatformDNSCredentials } from "@/features/domains/api";
import type { PlatformDNSCredential } from "@/features/domains/types";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import {
  Dialog,
  DialogContent,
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
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import {
  deleteCertificate,
  getACMESettings,
  issueCertificate,
  listCertificates,
  renewCertificate,
  renewDomainCertificate,
  updateACMESettings,
  uploadCertificate,
  type ACMESettings,
  type TLSCertificate,
} from "./caddy-acme-api";

export function CertificatesAcmePanel() {
  const { t } = useTranslation();
  const errorMessage = useApiErrorMessage();

  const [settings, setSettings] = useState<ACMESettings>({
    ca_preset: "letsencrypt",
    directory_url: "",
    contact_email: "",
    eab_kid: "",
    has_eab_hmac: false,
    renew_before_days: 30,
    default_challenge: "auto",
  });
  const [eabHmac, setEabHmac] = useState("");
  const [savingSettings, setSavingSettings] = useState(false);

  const [certs, setCerts] = useState<TLSCertificate[]>([]);
  const [usageFilter, setUsageFilter] = useState<string>("");
  const [creds, setCreds] = useState<PlatformDNSCredential[]>([]);
  const [feedback, setFeedback] = useState<string | null>(null);
  const [errorText, setErrorText] = useState<string | null>(null);
  const [busyKey, setBusyKey] = useState<string | null>(null);

  const [issueOpen, setIssueOpen] = useState(false);
  const [issueDomain, setIssueDomain] = useState("");
  const [issueSans, setIssueSans] = useState("");
  const [issueUsage, setIssueUsage] = useState<"web" | "wildcard" | "custom">(
    "web",
  );
  const [issueChallenge, setIssueChallenge] = useState<"http01" | "dns01">(
    "http01",
  );
  const [issueCredId, setIssueCredId] = useState<string>("");
  const [issuing, setIssuing] = useState(false);

  const [uploadOpen, setUploadOpen] = useState(false);
  const [uploadName, setUploadName] = useState("");
  const [uploadUsage, setUploadUsage] = useState<"custom" | "web" | "wildcard">(
    "custom",
  );
  const [uploadCertPem, setUploadCertPem] = useState("");
  const [uploadKeyPem, setUploadKeyPem] = useState("");
  const [uploading, setUploading] = useState(false);

  const loadAll = useCallback(async () => {
    try {
      const [s, cList, credResp] = await Promise.all([
        getACMESettings(),
        listCertificates(usageFilter || undefined),
        fetchPlatformDNSCredentials().catch(
          () => [] as PlatformDNSCredential[],
        ),
      ]);
      setSettings(s);
      setCerts(cList.certificates ?? []);
      setCreds(Array.isArray(credResp) ? credResp : []);
    } catch (err) {
      setErrorText(errorMessage(err));
    }
  }, [usageFilter, errorMessage]);

  useEffect(() => {
    void loadAll();
  }, [loadAll]);

  const handleSaveSettings = async () => {
    setSavingSettings(true);
    setErrorText(null);
    setFeedback(null);
    try {
      const updated = await updateACMESettings({
        ca_preset: settings.ca_preset,
        directory_url: settings.directory_url,
        contact_email: settings.contact_email,
        eab_kid: settings.eab_kid,
        eab_hmac: eabHmac || undefined,
        renew_before_days: settings.renew_before_days,
        default_challenge: settings.default_challenge,
      });
      setSettings(updated);
      setEabHmac("");
      setFeedback(
        t("acme.settings_saved", { defaultValue: "ACME 全局配置已保存。" }),
      );
    } catch (err) {
      setErrorText(errorMessage(err));
    } finally {
      setSavingSettings(false);
    }
  };

  const handleIssue = async () => {
    setIssuing(true);
    setErrorText(null);
    try {
      const sans = issueSans
        .split(",")
        .map((s) => s.trim())
        .filter(Boolean);
      await issueCertificate({
        name: issueDomain.trim(),
        usage: issueUsage,
        primary_domain: issueDomain.trim(),
        sans,
        challenge: issueChallenge,
        platform_credential_id:
          issueChallenge === "dns01" && issueCredId
            ? Number(issueCredId)
            : null,
        auto_renew: true,
      });
      setIssueOpen(false);
      setIssueDomain("");
      setIssueSans("");
      setFeedback(
        t("certificates.issued_ok", { defaultValue: "证书已成功签发。" }),
      );
      await loadAll();
    } catch (err) {
      setErrorText(errorMessage(err));
    } finally {
      setIssuing(false);
    }
  };

  const handleUpload = async () => {
    setUploading(true);
    setErrorText(null);
    try {
      await uploadCertificate({
        name: uploadName.trim(),
        usage: uploadUsage,
        cert_pem: uploadCertPem,
        key_pem: uploadKeyPem,
      });
      setUploadOpen(false);
      setUploadName("");
      setUploadCertPem("");
      setUploadKeyPem("");
      setFeedback(
        t("certificates.uploaded_ok", {
          defaultValue: "自定义证书已上传并生效。",
        }),
      );
      await loadAll();
    } catch (err) {
      setErrorText(errorMessage(err));
    } finally {
      setUploading(false);
    }
  };

  const certRowKey = (cert: TLSCertificate) =>
    `${cert.managed_by ?? "db"}-${cert.id}-${cert.primary_domain}-${cert.usage}`;

  const handleRenew = async (cert: TLSCertificate) => {
    const key = certRowKey(cert);
    setBusyKey(key);
    setErrorText(null);
    try {
      if (cert.managed_by === "system" || cert.id <= 0) {
        await renewDomainCertificate(cert.primary_domain);
      } else {
        await renewCertificate(cert.id);
      }
      setFeedback(
        t("certificates.renewed_ok", { defaultValue: "证书续期成功。" }),
      );
      await loadAll();
    } catch (err) {
      setErrorText(errorMessage(err));
    } finally {
      setBusyKey(null);
    }
  };

  const handleDelete = async (cert: TLSCertificate) => {
    const key = certRowKey(cert);
    setBusyKey(key);
    setErrorText(null);
    try {
      await deleteCertificate(cert.id);
      setFeedback(
        t("certificates.deleted_ok", { defaultValue: "证书已删除。" }),
      );
      await loadAll();
    } catch (err) {
      setErrorText(errorMessage(err));
    } finally {
      setBusyKey(null);
    }
  };

  return (
    <div className="space-y-6">
      {errorText && (
        <div className="rounded-md border border-destructive/40 bg-destructive/10 px-4 py-2 text-sm text-destructive">
          {errorText}
        </div>
      )}
      {feedback && (
        <div className="rounded-md border border-emerald-500/40 bg-emerald-500/10 px-4 py-2 text-sm text-emerald-700 dark:text-emerald-300">
          {feedback}
        </div>
      )}

      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2 text-base">
            <ShieldCheck className="h-4 w-4" />
            {t("acme.title", { defaultValue: "统一 ACME 签发配置" })}
          </CardTitle>
          <CardDescription>
            {t("acme.description", {
              defaultValue:
                "Caddy 自动证书已统一关闭，所有控制台、邮件域与附加网站证书均由此引擎统一签发与续期，避免双 ACME 冲突。",
            })}
          </CardDescription>
        </CardHeader>
        <CardContent className="grid gap-4 md:grid-cols-2">
          <div className="space-y-1.5">
            <label className="text-sm font-medium">
              {t("acme.ca_preset", { defaultValue: "CA 服务商" })}
            </label>
            <Select
              value={settings.ca_preset}
              onValueChange={(value) =>
                setSettings((s) => ({
                  ...s,
                  ca_preset: value as ACMESettings["ca_preset"],
                }))
              }
            >
              <SelectTrigger>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="letsencrypt">
                  Let&apos;s Encrypt (Production)
                </SelectItem>
                <SelectItem value="letsencrypt_staging">
                  Let&apos;s Encrypt (Staging)
                </SelectItem>
                <SelectItem value="zerossl">ZeroSSL (EAB)</SelectItem>
                <SelectItem value="custom">
                  {t("acme.ca_custom", {
                    defaultValue: "自定义 ACME Directory",
                  })}
                </SelectItem>
              </SelectContent>
            </Select>
          </div>

          <div className="space-y-1.5">
            <label className="text-sm font-medium">
              {t("acme.contact_email", { defaultValue: "ACME 联系邮箱" })}
            </label>
            <Input
              value={settings.contact_email}
              onChange={(e) =>
                setSettings((s) => ({ ...s, contact_email: e.target.value }))
              }
              placeholder="hostmaster@example.com"
            />
          </div>

          {settings.ca_preset === "custom" && (
            <div className="space-y-1.5 md:col-span-2">
              <label className="text-sm font-medium">
                {t("acme.directory_url", { defaultValue: "Directory URL" })}
              </label>
              <Input
                value={settings.directory_url}
                onChange={(e) =>
                  setSettings((s) => ({ ...s, directory_url: e.target.value }))
                }
                placeholder="https://acme.example.com/directory"
              />
            </div>
          )}

          {(settings.ca_preset === "zerossl" ||
            settings.ca_preset === "custom") && (
            <>
              <div className="space-y-1.5">
                <label className="text-sm font-medium">EAB Key ID</label>
                <Input
                  value={settings.eab_kid}
                  onChange={(e) =>
                    setSettings((s) => ({ ...s, eab_kid: e.target.value }))
                  }
                  placeholder="eab-kid..."
                />
              </div>
              <div className="space-y-1.5">
                <label className="text-sm font-medium">
                  EAB HMAC Key{" "}
                  {settings.has_eab_hmac ? t("acme.eab_configured_hint") : ""}
                </label>
                <Input
                  type="password"
                  value={eabHmac}
                  onChange={(e) => setEabHmac(e.target.value)}
                  placeholder="••••••••"
                />
              </div>
            </>
          )}

          <div className="space-y-1.5">
            <label className="text-sm font-medium">
              {t("acme.renew_before_days", {
                defaultValue: "到期前自动续期天数",
              })}
            </label>
            <Input
              type="number"
              min={1}
              max={60}
              value={settings.renew_before_days}
              onChange={(e) =>
                setSettings((s) => ({
                  ...s,
                  renew_before_days: Number(e.target.value) || 30,
                }))
              }
            />
          </div>

          <div className="space-y-1.5">
            <label className="text-sm font-medium">
              {t("acme.default_challenge", { defaultValue: "默认验证方式" })}
            </label>
            <Select
              value={settings.default_challenge}
              onValueChange={(value) =>
                setSettings((s) => ({
                  ...s,
                  default_challenge: value as ACMESettings["default_challenge"],
                }))
              }
            >
              <SelectTrigger>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="auto">
                  {t("acme.challenge_auto", {
                    defaultValue: "自动（代理站优先 DNS-01）",
                  })}
                </SelectItem>
                <SelectItem value="http01">HTTP-01 (Webroot)</SelectItem>
                <SelectItem value="dns01">
                  {t("acme.challenge_dns01")}
                </SelectItem>
              </SelectContent>
            </Select>
          </div>

          <div className="md:col-span-2 flex justify-end">
            <Button onClick={handleSaveSettings} disabled={savingSettings}>
              {savingSettings
                ? t("common.saving", { defaultValue: "保存中..." })
                : t("acme.save_settings", { defaultValue: "保存 ACME 配置" })}
            </Button>
          </div>
        </CardContent>
      </Card>

      <Card>
        <CardHeader className="flex flex-row items-center justify-between gap-4">
          <div>
            <CardTitle className="text-base">
              {t("certificates.title", { defaultValue: "TLS 证书库存" })}
            </CardTitle>
            <CardDescription>
              {t("certificates.description", {
                defaultValue:
                  "支持 HTTP-01、DNS-01（含泛域名与 Cloudflare 代理后签发）以及自定义 PEM 上传。",
              })}
            </CardDescription>
          </div>
          <div className="flex items-center gap-2">
            <Select
              value={usageFilter || "__all__"}
              onValueChange={(value) =>
                setUsageFilter(value === "__all__" ? "" : value)
              }
            >
              <SelectTrigger className="w-[140px]">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="__all__">
                  {t("certificates.filter_all", { defaultValue: "全部用途" })}
                </SelectItem>
                <SelectItem value="web">Web</SelectItem>
                <SelectItem value="wildcard">Wildcard</SelectItem>
                <SelectItem value="mail">Mail</SelectItem>
                <SelectItem value="panel">Panel</SelectItem>
                <SelectItem value="custom">Custom</SelectItem>
              </SelectContent>
            </Select>
            <Button variant="outline" size="sm" onClick={() => void loadAll()}>
              <RefreshCw className="mr-1.5 h-4 w-4" />
              {t("common.refresh", { defaultValue: "刷新" })}
            </Button>
            <Button
              variant="outline"
              size="sm"
              onClick={() => setUploadOpen(true)}
            >
              <Upload className="mr-1.5 h-4 w-4" />
              {t("certificates.upload", { defaultValue: "上传 PEM" })}
            </Button>
            <Button size="sm" onClick={() => setIssueOpen(true)}>
              <Plus className="mr-1.5 h-4 w-4" />
              {t("certificates.issue", { defaultValue: "申请证书" })}
            </Button>
          </div>
        </CardHeader>
        <CardContent>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>
                  {t("certificates.col_domain", {
                    defaultValue: "主域名 / SAN",
                  })}
                </TableHead>
                <TableHead>
                  {t("certificates.col_usage", { defaultValue: "用途" })}
                </TableHead>
                <TableHead>
                  {t("certificates.col_source", { defaultValue: "签发方式" })}
                </TableHead>
                <TableHead>
                  {t("certificates.col_status", { defaultValue: "状态" })}
                </TableHead>
                <TableHead>
                  {t("certificates.col_expiry", { defaultValue: "到期时间" })}
                </TableHead>
                <TableHead className="text-right">
                  {t("common.actions", { defaultValue: "操作" })}
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {certs.length === 0 ? (
                <TableRow>
                  <TableCell
                    colSpan={6}
                    className="text-center text-sm text-muted-foreground py-8"
                  >
                    {t("certificates.empty", {
                      defaultValue: "暂无托管证书，可点击右上角申请或上传。",
                    })}
                  </TableCell>
                </TableRow>
              ) : (
                certs.map((cert) => {
                  const rowKey = certRowKey(cert);
                  return (
                    <TableRow key={rowKey}>
                      <TableCell>
                        <div className="font-medium">{cert.primary_domain}</div>
                        {cert.sans && cert.sans.length > 1 && (
                          <div className="text-xs text-muted-foreground">
                            {cert.sans.join(", ")}
                          </div>
                        )}
                        {cert.issuer && (
                          <div className="text-xs text-muted-foreground">
                            {cert.issuer}
                          </div>
                        )}
                        {cert.last_error && (
                          <div className="text-xs text-destructive mt-0.5">
                            {cert.last_error}
                          </div>
                        )}
                      </TableCell>
                      <TableCell>
                        <Badge variant="outline">{cert.usage}</Badge>
                      </TableCell>
                      <TableCell className="text-sm">{cert.source}</TableCell>
                      <TableCell>
                        <Badge
                          variant={
                            cert.status === "active"
                              ? "default"
                              : cert.status === "error" ||
                                  cert.status === "expired"
                                ? "destructive"
                                : "secondary"
                          }
                        >
                          {cert.status}
                        </Badge>
                      </TableCell>
                      <TableCell className="text-sm text-muted-foreground">
                        {cert.not_after
                          ? formatH23DateTime(cert.not_after)
                          : "-"}
                      </TableCell>
                      <TableCell className="text-right space-x-1">
                        {cert.source !== "uploaded" && (
                          <Button
                            variant="ghost"
                            size="sm"
                            disabled={busyKey === rowKey}
                            onClick={() => handleRenew(cert)}
                            title={t("certificates.renew", {
                              defaultValue: "立即续期",
                            })}
                          >
                            <RefreshCw className="h-4 w-4" />
                          </Button>
                        )}
                        {cert.managed_by !== "system" && cert.id > 0 && (
                          <Button
                            variant="ghost"
                            size="sm"
                            disabled={busyKey === rowKey}
                            onClick={() => handleDelete(cert)}
                            title={t("common.delete", { defaultValue: "删除" })}
                          >
                            <Trash2 className="h-4 w-4 text-destructive" />
                          </Button>
                        )}
                      </TableCell>
                    </TableRow>
                  );
                })
              )}
            </TableBody>
          </Table>
        </CardContent>
      </Card>

      <Dialog open={issueOpen} onOpenChange={setIssueOpen}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>
              {t("certificates.issue_title", {
                defaultValue: "申请 ACME 证书",
              })}
            </DialogTitle>
          </DialogHeader>
          <div className="space-y-3">
            <div className="space-y-1">
              <label className="text-sm font-medium">
                {t("certificates.primary_domain", {
                  defaultValue: "主域名（泛域名如 *.example.com）",
                })}
              </label>
              <Input
                value={issueDomain}
                onChange={(e) => setIssueDomain(e.target.value)}
                placeholder={t("certificates.issue_domain_ph")}
              />
            </div>
            <div className="space-y-1">
              <label className="text-sm font-medium">
                {t("certificates.extra_sans", {
                  defaultValue: "附加域名（逗号分隔，可选）",
                })}
              </label>
              <Input
                value={issueSans}
                onChange={(e) => setIssueSans(e.target.value)}
                placeholder="www.example.com"
              />
            </div>
            <div className="grid grid-cols-2 gap-3">
              <div className="space-y-1">
                <label className="text-sm font-medium">
                  {t("certificates.col_usage", { defaultValue: "用途" })}
                </label>
                <Select
                  value={issueUsage}
                  onValueChange={(value) =>
                    setIssueUsage(value as "web" | "wildcard" | "custom")
                  }
                >
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="web">Web</SelectItem>
                    <SelectItem value="wildcard">Wildcard</SelectItem>
                    <SelectItem value="custom">Custom</SelectItem>
                  </SelectContent>
                </Select>
              </div>
              <div className="space-y-1">
                <label className="text-sm font-medium">
                  {t("certificates.challenge", { defaultValue: "验证方式" })}
                </label>
                <Select
                  value={issueChallenge}
                  onValueChange={(value) =>
                    setIssueChallenge(value as "http01" | "dns01")
                  }
                >
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="http01">HTTP-01</SelectItem>
                    <SelectItem value="dns01">DNS-01</SelectItem>
                  </SelectContent>
                </Select>
              </div>
            </div>
            {issueChallenge === "dns01" && (
              <div className="space-y-1">
                <label className="text-sm font-medium">
                  {t("certificates.dns_credential", {
                    defaultValue: "平台 DNS 凭证",
                  })}
                </label>
                <Select
                  value={issueCredId || "__none__"}
                  onValueChange={(value) =>
                    setIssueCredId(value === "__none__" ? "" : value)
                  }
                >
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="__none__">
                      {t("common.select", { defaultValue: "请选择..." })}
                    </SelectItem>
                    {creds.map((cr) => (
                      <SelectItem key={cr.id} value={String(cr.id)}>
                        {cr.name} ({cr.provider})
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>
            )}
          </div>
          <DialogFooter>
            <Button variant="outline" onClick={() => setIssueOpen(false)}>
              {t("common.cancel", { defaultValue: "取消" })}
            </Button>
            <Button
              onClick={handleIssue}
              disabled={issuing || !issueDomain.trim()}
            >
              {issuing
                ? t("common.submitting", { defaultValue: "签发中..." })
                : t("certificates.submit_issue", { defaultValue: "立即签发" })}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <Dialog open={uploadOpen} onOpenChange={setUploadOpen}>
        <DialogContent className="max-w-lg">
          <DialogHeader>
            <DialogTitle>
              {t("certificates.upload_title", {
                defaultValue: "上传自定义 PEM 证书",
              })}
            </DialogTitle>
          </DialogHeader>
          <div className="space-y-3">
            <div className="grid grid-cols-2 gap-3">
              <div className="space-y-1">
                <label className="text-sm font-medium">
                  {t("certificates.name", { defaultValue: "名称" })}
                </label>
                <Input
                  value={uploadName}
                  onChange={(e) => setUploadName(e.target.value)}
                  placeholder="my-wildcard"
                />
              </div>
              <div className="space-y-1">
                <label className="text-sm font-medium">
                  {t("certificates.col_usage", { defaultValue: "用途" })}
                </label>
                <Select
                  value={uploadUsage}
                  onValueChange={(value) =>
                    setUploadUsage(value as "custom" | "web" | "wildcard")
                  }
                >
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="custom">Custom</SelectItem>
                    <SelectItem value="web">Web</SelectItem>
                    <SelectItem value="wildcard">Wildcard</SelectItem>
                  </SelectContent>
                </Select>
              </div>
            </div>
            <div className="space-y-1">
              <label className="text-sm font-medium">
                Certificate PEM (fullchain)
              </label>
              <textarea
                className="min-h-24 w-full rounded-md border bg-background px-3 py-2 font-mono text-xs"
                value={uploadCertPem}
                onChange={(e) => setUploadCertPem(e.target.value)}
                placeholder="-----BEGIN CERTIFICATE-----"
              />
            </div>
            <div className="space-y-1">
              <label className="text-sm font-medium">Private Key PEM</label>
              <textarea
                className="min-h-24 w-full rounded-md border bg-background px-3 py-2 font-mono text-xs"
                value={uploadKeyPem}
                onChange={(e) => setUploadKeyPem(e.target.value)}
                placeholder="-----BEGIN PRIVATE KEY-----"
              />
            </div>
          </div>
          <DialogFooter>
            <Button variant="outline" onClick={() => setUploadOpen(false)}>
              {t("common.cancel", { defaultValue: "取消" })}
            </Button>
            <Button
              onClick={handleUpload}
              disabled={
                uploading || !uploadCertPem.trim() || !uploadKeyPem.trim()
              }
            >
              {uploading
                ? t("common.saving", { defaultValue: "保存中..." })
                : t("certificates.submit_upload", {
                    defaultValue: "验证并上传",
                  })}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
