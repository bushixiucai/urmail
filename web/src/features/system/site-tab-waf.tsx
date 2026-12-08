import { useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { RefreshCw, Shield } from "lucide-react";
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
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import {
  querySiteLogs,
  type CaddyCapabilities,
  type CaddySiteInput,
  type SiteLogEntry,
  type SiteWAFConfig,
} from "./caddy-acme-api";
import { defaultWAFConfig } from "./site-form-helpers";

interface Props {
  siteId: number;
  draft: CaddySiteInput;
  capabilities: CaddyCapabilities | null;
  onChange: (updater: (prev: CaddySiteInput) => CaddySiteInput) => void;
}

export function SiteTabWAF({ siteId, draft, capabilities, onChange }: Props) {
  const { t } = useTranslation();
  const waf = defaultWAFConfig(draft.waf_config);

  const [wafLogs, setWafLogs] = useState<SiteLogEntry[]>([]);
  const [loadingLogs, setLoadingLogs] = useState(false);

  const patchWAF = (updater: (prev: SiteWAFConfig) => SiteWAFConfig) => {
    onChange((p) => ({
      ...p,
      waf_config: updater(defaultWAFConfig(p.waf_config)),
    }));
  };

  const loadWafLogs = useCallback(async () => {
    setLoadingLogs(true);
    try {
      const res = await querySiteLogs(siteId, { type: "waf", limit: 50 });
      setWafLogs(res.entries ?? []);
    } catch {
      setWafLogs([]);
    } finally {
      setLoadingLogs(false);
    }
  }, [siteId]);

  useEffect(() => {
    void loadWafLogs();
  }, [loadWafLogs]);

  return (
    <div className="space-y-4">
      <Card>
        <CardHeader>
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div>
              <CardTitle className="flex items-center gap-2 text-base">
                <Shield className="h-4 w-4" />
                {t("site_workbench.waf_title", {
                  defaultValue: "Web 应用防火墙 (Coraza OWASP CRS) 与 CC 限流",
                })}
              </CardTitle>
              <CardDescription>
                {capabilities?.coraza
                  ? t("site_workbench.waf_coraza_ready_desc")
                  : t("site_workbench.waf_coraza_fallback_desc")}
              </CardDescription>
            </div>
            <div className="flex gap-2">
              <Badge variant={capabilities?.coraza ? "default" : "secondary"}>
                Coraza:{" "}
                {capabilities?.coraza
                  ? t("site_workbench.waf_status_ready")
                  : t("site_workbench.waf_status_fallback")}
              </Badge>
              <Badge
                variant={capabilities?.ratelimit ? "default" : "secondary"}
              >
                RateLimit:{" "}
                {capabilities?.ratelimit
                  ? t("site_workbench.waf_status_ready")
                  : t("site_workbench.waf_status_unloaded")}
              </Badge>
            </div>
          </div>
        </CardHeader>
        <CardContent className="space-y-5">
          <div className="grid gap-4 md:grid-cols-2">
            <div className="space-y-1.5">
              <label className="text-sm font-medium">
                {t("site_workbench.waf_mode")}
              </label>
              <Select
                value={waf.mode}
                onValueChange={(v) =>
                  patchWAF((w) => ({
                    ...w,
                    mode: v as SiteWAFConfig["mode"],
                  }))
                }
              >
                <SelectTrigger>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="off">
                    {t("caddy_sites.waf_off")}
                  </SelectItem>
                  <SelectItem value="detection">
                    {t("site_workbench.waf_mode_detection")}
                  </SelectItem>
                  <SelectItem value="blocking">
                    {t("site_workbench.waf_mode_blocking")}
                  </SelectItem>
                </SelectContent>
              </Select>
            </div>
            <div className="flex items-end pb-2">
              <label className="flex items-center gap-2 text-sm">
                <Switch
                  checked={waf.crs_enabled}
                  onCheckedChange={(v) =>
                    patchWAF((w) => ({ ...w, crs_enabled: v }))
                  }
                />
                {t("site_workbench.waf_crs_enable")}
              </label>
            </div>
          </div>

          <div className="space-y-2 rounded-md border p-4">
            <div className="text-sm font-medium">
              {t("site_workbench.waf_rule_groups")}
            </div>
            <div className="grid gap-3 sm:grid-cols-3 text-sm">
              {(
                [
                  ["sqli", t("site_workbench.waf_group_sqli")],
                  ["xss", t("site_workbench.waf_group_xss")],
                  ["lfi", t("site_workbench.waf_group_lfi")],
                  ["rce", t("site_workbench.waf_group_rce")],
                  ["scanner", t("site_workbench.waf_group_scanner")],
                  ["protocol", t("site_workbench.waf_group_protocol")],
                ] as const
              ).map(([key, label]) => (
                <label key={key} className="flex items-center gap-2">
                  <Checkbox
                    checked={waf.rule_groups[key]}
                    onCheckedChange={(v) =>
                      patchWAF((w) => ({
                        ...w,
                        rule_groups: {
                          ...w.rule_groups,
                          [key]: Boolean(v),
                        },
                      }))
                    }
                  />
                  {label}
                </label>
              ))}
            </div>
          </div>

          <div className="space-y-1.5">
            <label className="text-sm font-medium">
              {t("site_workbench.waf_excluded_ids")}
            </label>
            <Input
              value={(waf.excluded_rule_ids ?? []).join(", ")}
              onChange={(e) =>
                patchWAF((w) => ({
                  ...w,
                  excluded_rule_ids: e.target.value
                    .split(",")
                    .map((s) => Number(s.trim()))
                    .filter((n) => Number.isInteger(n) && n > 0),
                }))
              }
              placeholder="942100, 941100"
            />
          </div>

          <div className="space-y-3 rounded-md border p-4">
            <label className="flex items-center gap-2 text-sm font-medium">
              <Switch
                checked={waf.rate_limit.enabled}
                onCheckedChange={(v) =>
                  patchWAF((w) => ({
                    ...w,
                    rate_limit: { ...w.rate_limit, enabled: v },
                  }))
                }
              />
              {t("site_workbench.waf_ratelimit_enable")}
            </label>
            {waf.rate_limit.enabled && (
              <div className="grid gap-4 md:grid-cols-3">
                <div className="space-y-1">
                  <label className="text-xs font-medium">
                    {t("site_workbench.waf_ratelimit_requests")}
                  </label>
                  <Input
                    type="number"
                    value={waf.rate_limit.requests}
                    onChange={(e) =>
                      patchWAF((w) => ({
                        ...w,
                        rate_limit: {
                          ...w.rate_limit,
                          requests: Number(e.target.value) || 120,
                        },
                      }))
                    }
                  />
                </div>
                <div className="space-y-1">
                  <label className="text-xs font-medium">
                    {t("site_workbench.waf_ratelimit_window")}
                  </label>
                  <Input
                    type="number"
                    value={waf.rate_limit.window_seconds}
                    onChange={(e) =>
                      patchWAF((w) => ({
                        ...w,
                        rate_limit: {
                          ...w.rate_limit,
                          window_seconds: Number(e.target.value) || 60,
                        },
                      }))
                    }
                  />
                </div>
                <div className="space-y-1">
                  <label className="text-xs font-medium">
                    {t("site_workbench.waf_ratelimit_burst")}
                  </label>
                  <Input
                    type="number"
                    value={waf.rate_limit.burst}
                    onChange={(e) =>
                      patchWAF((w) => ({
                        ...w,
                        rate_limit: {
                          ...w.rate_limit,
                          burst: Number(e.target.value) || 0,
                        },
                      }))
                    }
                  />
                </div>
              </div>
            )}
          </div>
        </CardContent>
      </Card>

      <Card>
        <CardHeader className="flex flex-row items-center justify-between">
          <CardTitle className="text-base">
            {t("site_workbench.waf_logs_title")}
          </CardTitle>
          <Button
            variant="outline"
            size="sm"
            disabled={loadingLogs}
            onClick={() => void loadWafLogs()}
          >
            <RefreshCw className="mr-1.5 h-3.5 w-3.5" />
            {t("action.refresh")}
          </Button>
        </CardHeader>
        <CardContent>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>{t("site_workbench.logs_col_time")}</TableHead>
                <TableHead>{t("site_workbench.logs_col_client_ip")}</TableHead>
                <TableHead>{t("site_workbench.waf_col_request")}</TableHead>
                <TableHead>{t("site_workbench.waf_col_rule_msg")}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {wafLogs.length === 0 ? (
                <TableRow>
                  <TableCell
                    colSpan={4}
                    className="py-6 text-center text-sm text-muted-foreground"
                  >
                    {t("site_workbench.waf_logs_empty")}
                  </TableCell>
                </TableRow>
              ) : (
                wafLogs.map((entry, idx) => (
                  <TableRow key={idx}>
                    <TableCell className="font-mono text-xs">
                      {formatH23DateTime(entry.timestamp)}
                    </TableCell>
                    <TableCell className="font-mono text-xs">
                      {entry.remote_ip}
                    </TableCell>
                    <TableCell className="font-mono text-xs">
                      {entry.method} {entry.path}
                    </TableCell>
                    <TableCell className="text-xs">
                      {entry.rule_id ? `[${entry.rule_id}] ` : ""}
                      {entry.message || "—"}
                    </TableCell>
                  </TableRow>
                ))
              )}
            </TableBody>
          </Table>
        </CardContent>
      </Card>
    </div>
  );
}
