import { useState } from "react";
import { useTranslation } from "react-i18next";
import {
  AlertTriangle,
  Check,
  Copy,
  RefreshCw,
  ShieldAlert,
  Sparkles,
} from "lucide-react";
import { formatH23DateTime } from "@/lib/format-h23";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { toast } from "@/components/ui/toast";
import type {
  DNSCheckResult,
  DNSRecordCheck,
  DNSRecordCheckStatus,
  DNSSetupMode,
} from "./types";

export interface DNSRecordsTableProps {
  check: DNSCheckResult | null;
  checking: boolean;
  autoPoll: boolean;
  onToggleAutoPoll: () => void;
  onCheckNow: () => void;
  onResync?: () => void;
  canManage: boolean;
  setupMode?: DNSSetupMode | string;
}

type DNSCheckWithWarnings = DNSCheckResult & {
  advisory_warnings?: string[];
};

function recordStatusBadgeVariant(
  status: DNSRecordCheckStatus,
): "success" | "warning" | "destructive" | "secondary" {
  switch (status) {
    case "ok":
      return "success";
    case "mismatch":
      return "warning";
    case "missing":
    case "conflict":
      return "destructive";
    default:
      return "secondary";
  }
}

function recordStatusLabelKey(status: DNSRecordCheckStatus): string {
  switch (status) {
    case "ok":
      return "dns.check.status_ok";
    case "missing":
      return "dns.check.status_missing";
    case "mismatch":
      return "dns.check.status_mismatch";
    case "conflict":
      return "dns.check.status_conflict";
    default:
      return "dns.check.status_missing";
  }
}

/**
 * Displays live DNS verification records grouped into required and recommended
 * sections, with copy actions, auto-poll controls, and provider resync trigger.
 */
export function DNSRecordsTable({
  check,
  checking,
  autoPoll,
  onToggleAutoPoll,
  onCheckNow,
  onResync,
  canManage,
  setupMode,
}: DNSRecordsTableProps) {
  const { t } = useTranslation();
  const [copiedKey, setCopiedKey] = useState<string | null>(null);
  const [expandedKeys, setExpandedKeys] = useState<Record<string, boolean>>({});

  const toggleExpanded = (key: string) => {
    setExpandedKeys((prev) => ({ ...prev, [key]: !prev[key] }));
  };

  const handleCopy = (value: string, key: string) => {
    void navigator.clipboard.writeText(value);
    setCopiedKey(key);
    toast.success(t("common.copied", { defaultValue: "已复制" }));
    window.setTimeout(() => setCopiedKey(null), 2000);
  };

  const records = check?.records ?? [];
  const requiredRecords = records.filter((r) => r.required === true);
  const recommendedRecords = records.filter((r) => r.required === false);

  const advisoryWarnings =
    (check as DNSCheckWithWarnings | null)?.advisory_warnings ?? [];
  const hasAdvisoryBanner =
    advisoryWarnings.length > 0 || Boolean(check?.advisory);

  const showResync = setupMode === "provider" && canManage && Boolean(onResync);

  const renderGroup = (
    title: string,
    items: DNSRecordCheck[],
    groupKey: string,
  ) => {
    if (items.length === 0) return null;
    return (
      <div className="space-y-2">
        <h4 className="text-xs font-semibold uppercase tracking-wider text-muted-foreground">
          {title}
        </h4>
        <div className="overflow-x-auto rounded-md border">
          <table className="w-full min-w-[40rem] text-left text-xs">
            <thead>
              <tr className="border-b bg-muted/40 text-muted-foreground">
                <th className="p-2.5 font-medium">{t("dns.check.record")}</th>
                <th className="p-2.5 font-medium">{t("dns.check.expected")}</th>
                <th className="p-2.5 font-medium">{t("dns.check.observed")}</th>
                <th className="p-2.5 font-medium w-28">
                  {t("dns.check.status")}
                </th>
              </tr>
            </thead>
            <tbody>
              {items.map((rec, idx) => {
                const rowKey = `${groupKey}:${rec.type}:${rec.name}:${idx}`;
                return (
                  <tr
                    key={rowKey}
                    className="border-b last:border-b-0 align-top"
                  >
                    <td className="p-2.5 font-mono whitespace-nowrap">
                      <span className="inline-flex items-center gap-1.5">
                        <Badge
                          variant="outline"
                          className="font-mono text-[10px]"
                        >
                          {rec.type}
                        </Badge>
                        <span className="break-all font-medium text-foreground">
                          {rec.name}
                        </span>
                      </span>
                    </td>
                    <td className="p-2.5 font-mono max-w-80">
                      {(() => {
                        const isLong = rec.expected.length > 80;
                        const isExpanded = Boolean(expandedKeys[rowKey]);
                        return (
                          <div className="space-y-1">
                            <div className="flex items-start justify-between gap-1.5">
                              <span
                                className={
                                  isLong && !isExpanded
                                    ? "truncate text-foreground"
                                    : "break-all text-foreground"
                                }
                                title={
                                  isLong && !isExpanded
                                    ? rec.expected
                                    : undefined
                                }
                              >
                                {rec.expected}
                              </span>
                              <Button
                                type="button"
                                size="icon"
                                variant="ghost"
                                className="h-6 w-6 shrink-0"
                                aria-label={t("action.copy", {
                                  defaultValue: "复制",
                                })}
                                onClick={() => handleCopy(rec.expected, rowKey)}
                              >
                                {copiedKey === rowKey ? (
                                  <Check className="h-3.5 w-3.5 text-emerald-600" />
                                ) : (
                                  <Copy className="h-3.5 w-3.5" />
                                )}
                              </Button>
                            </div>
                            {isLong && (
                              <button
                                type="button"
                                className="font-sans text-[11px] text-primary hover:underline"
                                onClick={() => toggleExpanded(rowKey)}
                              >
                                {isExpanded
                                  ? t("action.collapse", {
                                      defaultValue: "收起",
                                    })
                                  : t("action.expand", {
                                      defaultValue: "展开完整值",
                                    })}
                              </button>
                            )}
                          </div>
                        );
                      })()}
                    </td>
                    <td className="p-2.5 font-mono max-w-72">
                      {rec.observed && rec.observed.length > 0 ? (
                        <div className="space-y-1">
                          {rec.observed.map((obs, obsIdx) => (
                            <div
                              key={`${rowKey}:obs:${obsIdx}`}
                              className={
                                obs.length > 80 && !expandedKeys[rowKey]
                                  ? "truncate text-muted-foreground"
                                  : "break-all text-muted-foreground"
                              }
                            >
                              {obs}
                            </div>
                          ))}
                        </div>
                      ) : (
                        <span className="font-sans text-muted-foreground">
                          —
                        </span>
                      )}
                      {rec.message && (
                        <p className="mt-1 font-sans text-[11px] text-muted-foreground">
                          {rec.message}
                        </p>
                      )}
                    </td>
                    <td className="p-2.5 whitespace-nowrap">
                      <Badge variant={recordStatusBadgeVariant(rec.status)}>
                        {t(recordStatusLabelKey(rec.status))}
                      </Badge>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      </div>
    );
  };

  return (
    <Card>
      <CardHeader className="pb-3">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="space-y-1">
            <CardTitle className="text-base">{t("dns.check.title")}</CardTitle>
            {check?.checked_at && (
              <p className="text-xs text-muted-foreground">
                {t("dns.check.last_checked", {
                  time: formatH23DateTime(check.checked_at),
                })}
              </p>
            )}
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <Button
              type="button"
              size="sm"
              variant={autoPoll ? "secondary" : "outline"}
              onClick={onToggleAutoPoll}
              aria-pressed={autoPoll}
            >
              <span
                className={`mr-1.5 inline-block h-2 w-2 rounded-full ${
                  autoPoll
                    ? "bg-emerald-500 animate-pulse"
                    : "bg-muted-foreground/40"
                }`}
              />
              {t("dns.check.auto_poll")} (12s)
            </Button>
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={checking}
              onClick={onCheckNow}
            >
              <RefreshCw
                className={`h-3.5 w-3.5 mr-1.5 ${checking ? "animate-spin" : ""}`}
              />
              {t("dns.check.now")}
            </Button>
            {showResync && (
              <Button
                type="button"
                size="sm"
                variant="default"
                onClick={onResync}
              >
                <Sparkles className="h-3.5 w-3.5 mr-1.5" />
                {t("dns.check.resync")}
              </Button>
            )}
          </div>
        </div>
      </CardHeader>
      <CardContent className="space-y-4">
        {hasAdvisoryBanner && (
          <div
            role="status"
            className="flex items-start gap-2.5 rounded-md border border-amber-500/30 bg-amber-500/10 p-3 text-xs text-amber-900 dark:text-amber-200"
          >
            <AlertTriangle className="h-4 w-4 shrink-0 mt-0.5 text-amber-600 dark:text-amber-400" />
            <div className="space-y-1 min-w-0">
              <p className="font-medium">{t("dns.check.advisory_banner")}</p>
              {check?.summary && (
                <p className="text-muted-foreground">{check.summary}</p>
              )}
              {advisoryWarnings.length > 0 && (
                <ul className="list-disc pl-4 space-y-0.5">
                  {advisoryWarnings.map((warn, idx) => (
                    <li key={idx} className="break-words">
                      {warn}
                    </li>
                  ))}
                </ul>
              )}
            </div>
          </div>
        )}

        {records.length === 0 ? (
          <div className="flex items-center justify-between gap-3 rounded-md border border-dashed p-4 text-sm text-muted-foreground">
            <div className="flex items-center gap-2">
              <ShieldAlert className="h-4 w-4 shrink-0" />
              <span>
                {checking
                  ? t("state.loading")
                  : t("dns.check.empty", {
                      defaultValue:
                        "暂无实时解析检查结果，点击「立即检查 DNS」开始探测。",
                    })}
              </span>
            </div>
          </div>
        ) : (
          <div className="space-y-5">
            {renderGroup(
              t("dns.check.required_group"),
              requiredRecords,
              "required",
            )}
            {renderGroup(
              t("dns.check.recommended_group"),
              recommendedRecords,
              "recommended",
            )}
          </div>
        )}
      </CardContent>
    </Card>
  );
}
