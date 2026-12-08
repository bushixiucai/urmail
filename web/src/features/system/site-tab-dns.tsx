import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { Globe, RefreshCw } from "lucide-react";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import {
  checkCaddySiteDNS,
  probeCaddySiteDNS,
  syncCaddySiteDNS,
  type CaddySite,
  type CaddySiteInput,
  type DNSProbeResponse,
} from "./caddy-acme-api";

interface Props {
  site: CaddySite;
  draft: CaddySiteInput;
  onChange: (updater: (prev: CaddySiteInput) => CaddySiteInput) => void;
  onSaveFirst: () => Promise<void>;
  onReloadSite: () => Promise<void>;
}

export function SiteTabDNS({
  site,
  draft,
  onChange,
  onSaveFirst,
  onReloadSite,
}: Props) {
  const { t } = useTranslation();
  const errorMessage = useApiErrorMessage();

  const [probe, setProbe] = useState<DNSProbeResponse | null>(null);
  const [checkMsg, setCheckMsg] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [errorText, setErrorText] = useState<string | null>(null);

  useEffect(() => {
    let active = true;
    void probeCaddySiteDNS({
      domain: site.domain,
      aliases: site.aliases,
      dns_record_type: site.dns_record_type,
      cloudflare_proxied: site.cloudflare_proxied,
      platform_credential_id: site.platform_credential_id,
    })
      .then((resp) => {
        if (!active) return;
        setProbe(resp);
        if (resp.matched_credential && !site.platform_credential_id) {
          onChange((p) => ({
            ...p,
            dns_mode: "provider",
            platform_credential_id: resp.matched_credential!.id,
            dns_zone_name: resp.matched_credential!.zone_name,
            dns_zone_id: resp.matched_credential!.zone_id,
          }));
        }
      })
      .catch(() => {});

    void checkCaddySiteDNS(site.id)
      .then((res) => {
        if (!active) return;
        setCheckMsg(
          `${res.health_status}: ${res.checks.map((c) => `${c.host}=${c.status}`).join(", ")}`,
        );
      })
      .catch(() => {});

    return () => {
      active = false;
    };
  }, [
    site.id,
    site.domain,
    site.aliases,
    site.dns_record_type,
    site.cloudflare_proxied,
    site.platform_credential_id,
    onChange,
  ]);

  const handleProbe = async () => {
    setBusy(true);
    setErrorText(null);
    try {
      const resp = await probeCaddySiteDNS({
        domain: draft.domain,
        aliases: draft.aliases,
        dns_record_type: draft.dns_record_type,
        cloudflare_proxied: draft.cloudflare_proxied,
        platform_credential_id: draft.platform_credential_id,
      });
      setProbe(resp);
      if (resp.matched_credential) {
        onChange((p) => ({
          ...p,
          dns_mode: "provider",
          platform_credential_id: resp.matched_credential!.id,
          dns_zone_name: resp.matched_credential!.zone_name,
          dns_zone_id: resp.matched_credential!.zone_id,
        }));
      }
      if (!resp.proxy_allowed && draft.cloudflare_proxied) {
        onChange((p) => ({ ...p, cloudflare_proxied: false }));
      }
    } catch (err) {
      setErrorText(errorMessage(err));
    } finally {
      setBusy(false);
    }
  };

  const handleSync = async () => {
    setBusy(true);
    setErrorText(null);
    try {
      await onSaveFirst();
      const res = await syncCaddySiteDNS(site.id);
      setCheckMsg(
        t("site_workbench.dns_synced_msg", {
          count: res.synced,
          status: res.health_status,
        }),
      );
      await onReloadSite();
    } catch (err) {
      setErrorText(errorMessage(err));
    } finally {
      setBusy(false);
    }
  };

  const handleCheck = async () => {
    setBusy(true);
    setErrorText(null);
    try {
      const res = await checkCaddySiteDNS(site.id);
      setCheckMsg(
        `${res.health_status}: ${res.checks.map((c) => `${c.host}=${c.status}`).join(", ")}`,
      );
      await onReloadSite();
    } catch (err) {
      setErrorText(errorMessage(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Card>
      <CardHeader>
        <CardTitle className="text-base">
          {t("site_workbench.dns_title", {
            defaultValue: "DNS 联动同步与 Cloudflare 代理",
          })}
        </CardTitle>
        <CardDescription>
          {t("site_workbench.dns_desc", {
            defaultValue:
              "匹配平台 DNS 凭证并一键推送 A/AAAA/CNAME 记录；邮件域名自动禁止开启代理。",
          })}
        </CardDescription>
      </CardHeader>
      <CardContent className="space-y-4">
        {errorText && (
          <div className="rounded-md border border-destructive/40 bg-destructive/10 px-3 py-2 text-sm text-destructive">
            {errorText}
          </div>
        )}

        <div className="grid gap-4 md:grid-cols-2">
          <div className="space-y-1.5">
            <label className="text-sm font-medium">
              {t("caddy_sites.dns_record_type", {
                defaultValue: "DNS 记录类型",
              })}
            </label>
            <Select
              value={draft.dns_record_type}
              onValueChange={(v) =>
                onChange((p) => ({
                  ...p,
                  dns_record_type: v as "a_aaaa" | "cname",
                }))
              }
            >
              <SelectTrigger>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="a_aaaa">
                  {t("caddy_sites.dns_a_aaaa")}
                </SelectItem>
                <SelectItem value="cname">
                  {t("caddy_sites.dns_cname")}
                </SelectItem>
              </SelectContent>
            </Select>
          </div>
          <div className="flex items-end pb-2">
            <label className="flex items-center gap-2 text-sm">
              <Checkbox
                checked={draft.cloudflare_proxied}
                disabled={probe ? !probe.proxy_allowed : false}
                onCheckedChange={(v) =>
                  onChange((p) => ({ ...p, cloudflare_proxied: Boolean(v) }))
                }
              />
              {t("caddy_sites.cloudflare_proxy", {
                defaultValue: "开启 Cloudflare 代理（橙云，仅网站记录）",
              })}
            </label>
          </div>
        </div>

        <div className="flex flex-wrap gap-2">
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={busy}
            onClick={() => void handleProbe()}
          >
            <Globe className="mr-1.5 h-4 w-4" />
            {t("site_workbench.dns_probe_btn")}
          </Button>
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={busy}
            onClick={() => void handleCheck()}
          >
            <RefreshCw className="mr-1.5 h-4 w-4" />
            {t("caddy_sites.check_dns")}
          </Button>
          {probe?.matched_credential && (
            <Button
              type="button"
              size="sm"
              disabled={busy}
              onClick={() => void handleSync()}
            >
              {t("site_workbench.dns_sync_btn")}
            </Button>
          )}
        </div>

        {probe && (
          <div className="rounded-md border p-3 space-y-2 text-xs">
            {probe.matched_credential ? (
              <Badge>
                {t("caddy_sites.dns_matched_cred", {
                  name: probe.matched_credential.name,
                })}{" "}
                ({probe.matched_credential.provider} /{" "}
                {probe.matched_credential.zone_name})
              </Badge>
            ) : (
              <Badge variant="secondary">
                {t("caddy_sites.dns_unmatched_cred_short")}
              </Badge>
            )}
            <div className="space-y-1 font-mono">
              {(probe.desired_records ?? []).map((r, i) => (
                <div key={i}>
                  {r.type} {r.name} → {r.value}{" "}
                  {r.proxied ? "(Proxied)" : "(DNS Only)"}
                </div>
              ))}
            </div>
          </div>
        )}

        {checkMsg && (
          <div className="rounded-md border bg-muted/40 px-3 py-2 font-mono text-xs">
            {checkMsg}
          </div>
        )}
      </CardContent>
    </Card>
  );
}
