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
                  ? "当前 Caddy 实例已启用 Coraza OWASP CRS 与 RateLimit 插件。"
                  : "提示：若当前运行的 caddy 未内置 Coraza 插件，系统会自动降级为原生恶意扫描路径拦截规则；构建 Dockerfile.caddy 后将自动启用完整 OWASP CRS。"}
              </CardDescription>
            </div>
            <div className="flex gap-2">
              <Badge variant={capabilities?.coraza ? "default" : "secondary"}>
                Coraza: {capabilities?.coraza ? "就绪" : "原生降级"}
              </Badge>
              <Badge
                variant={capabilities?.ratelimit ? "default" : "secondary"}
              >
                RateLimit: {capabilities?.ratelimit ? "就绪" : "未加载"}
              </Badge>
            </div>
          </div>
        </CardHeader>
        <CardContent className="space-y-5">
          <div className="grid gap-4 md:grid-cols-2">
            <div className="space-y-1.5">
              <label className="text-sm font-medium">WAF 防护模式</label>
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
                  <SelectItem value="off">关闭</SelectItem>
                  <SelectItem value="detection">
                    仅观察记录 (DetectionOnly)
                  </SelectItem>
                  <SelectItem value="blocking">实时拦截 (On)</SelectItem>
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
                加载 OWASP Core Rule Set (CRS)
              </label>
            </div>
          </div>

          <div className="space-y-2 rounded-md border p-4">
            <div className="text-sm font-medium">OWASP 规则组开关</div>
            <div className="grid gap-3 sm:grid-cols-3 text-sm">
              {(
                [
                  ["sqli", "SQL 注入防护 (SQLi)"],
                  ["xss", "跨站脚本防护 (XSS)"],
                  ["lfi", "本地文件包含 / 路径穿越 (LFI)"],
                  ["rce", "远程命令执行防护 (RCE)"],
                  ["scanner", "恶意扫描器拦截"],
                  ["protocol", "HTTP 协议异常合规检查"],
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
              规则白名单排除 ID（逗号分隔，例如误报规则号 942100）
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
              单 IP 速率限制 (CC 防护)
            </label>
            {waf.rate_limit.enabled && (
              <div className="grid gap-4 md:grid-cols-3">
                <div className="space-y-1">
                  <label className="text-xs font-medium">允许请求数</label>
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
                  <label className="text-xs font-medium">时间窗口 (秒)</label>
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
                  <label className="text-xs font-medium">突发容量</label>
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
          <CardTitle className="text-base">最近 WAF 拦截 / 审计日志</CardTitle>
          <Button
            variant="outline"
            size="sm"
            disabled={loadingLogs}
            onClick={() => void loadWafLogs()}
          >
            <RefreshCw className="mr-1.5 h-3.5 w-3.5" />
            刷新
          </Button>
        </CardHeader>
        <CardContent>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>时间</TableHead>
                <TableHead>客户端 IP</TableHead>
                <TableHead>请求</TableHead>
                <TableHead>命中规则 / 消息</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {wafLogs.length === 0 ? (
                <TableRow>
                  <TableCell
                    colSpan={4}
                    className="py-6 text-center text-sm text-muted-foreground"
                  >
                    暂无 WAF 拦截事件。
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
