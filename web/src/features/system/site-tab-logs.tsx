import { useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { RefreshCw, Search } from "lucide-react";
import { formatBytes } from "@/lib/format-bytes";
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
  querySiteLogs,
  type CaddySiteInput,
  type SiteLogsResponse,
} from "./caddy-acme-api";

interface Props {
  siteId: number;
  draft: CaddySiteInput;
  onChange: (updater: (prev: CaddySiteInput) => CaddySiteInput) => void;
  onPreview: () => Promise<void>;
}

export function SiteTabLogs({ siteId, draft, onChange, onPreview }: Props) {
  const { t } = useTranslation();

  const [statusFilter, setStatusFilter] = useState("all");
  const [searchQuery, setSearchQuery] = useState("");
  const [logs, setLogs] = useState<SiteLogsResponse | null>(null);
  const [loading, setLoading] = useState(false);

  const loadLogs = useCallback(async () => {
    setLoading(true);
    try {
      const res = await querySiteLogs(siteId, {
        type: "access",
        status: statusFilter === "all" ? "" : statusFilter,
        q: searchQuery.trim(),
        limit: 150,
      });
      setLogs(res);
    } catch {
      setLogs(null);
    } finally {
      setLoading(false);
    }
  }, [siteId, statusFilter, searchQuery]);

  useEffect(() => {
    void loadLogs();
  }, [loadLogs]);

  const summary = logs?.summary;

  return (
    <div className="space-y-4">
      <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
        <Card>
          <CardHeader className="pb-2">
            <CardDescription>最近日志请求数</CardDescription>
            <CardTitle className="text-xl tabular-nums">
              {summary?.total_requests ?? 0}
            </CardTitle>
          </CardHeader>
        </Card>
        <Card>
          <CardHeader className="pb-2">
            <CardDescription>2xx / 3xx 正常响应</CardDescription>
            <CardTitle className="text-xl tabular-nums">
              {(summary?.status_2xx ?? 0) + (summary?.status_3xx ?? 0)}
            </CardTitle>
          </CardHeader>
        </Card>
        <Card>
          <CardHeader className="pb-2">
            <CardDescription>4xx / 5xx 异常状态</CardDescription>
            <CardTitle className="text-xl tabular-nums">
              {(summary?.status_4xx ?? 0) + (summary?.status_5xx ?? 0)}
            </CardTitle>
          </CardHeader>
        </Card>
        <Card>
          <CardHeader className="pb-2">
            <CardDescription>累计响应流量</CardDescription>
            <CardTitle className="text-xl tabular-nums">
              {formatBytes(summary?.total_bytes ?? 0)}
            </CardTitle>
          </CardHeader>
        </Card>
      </div>

      <Card>
        <CardHeader className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
          <div>
            <CardTitle className="text-base">
              实时访问日志 (Access Log)
            </CardTitle>
            <CardDescription>
              {logs?.log_file_present
                ? "直接读取按站自动轮转的 JSON 访问日志。"
                : "当前尚未产生站点访问日志文件（开启访问日志并有请求访问后自动生成）。"}
            </CardDescription>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <div className="relative w-48">
              <Search className="pointer-events-none absolute left-2.5 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-foreground" />
              <Input
                value={searchQuery}
                onChange={(e) => setSearchQuery(e.target.value)}
                placeholder="筛选 URI 或 IP..."
                className="h-9 pl-8"
              />
            </div>
            <Select value={statusFilter} onValueChange={setStatusFilter}>
              <SelectTrigger className="h-9 w-28">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="all">全部状态</SelectItem>
                <SelectItem value="2xx">2xx</SelectItem>
                <SelectItem value="3xx">3xx</SelectItem>
                <SelectItem value="4xx">4xx</SelectItem>
                <SelectItem value="5xx">5xx</SelectItem>
              </SelectContent>
            </Select>
            <Button
              variant="outline"
              size="sm"
              disabled={loading}
              onClick={() => void loadLogs()}
            >
              <RefreshCw className="mr-1.5 h-3.5 w-3.5" />
              刷新
            </Button>
          </div>
        </CardHeader>
        <CardContent>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>时间</TableHead>
                <TableHead>状态</TableHead>
                <TableHead>方法与 URI</TableHead>
                <TableHead>客户端 IP</TableHead>
                <TableHead className="text-right">耗时 / 大小</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {(logs?.entries ?? []).length === 0 ? (
                <TableRow>
                  <TableCell
                    colSpan={5}
                    className="py-6 text-center text-sm text-muted-foreground"
                  >
                    暂无匹配的访问日志记录。
                  </TableCell>
                </TableRow>
              ) : (
                (logs?.entries ?? []).map((e, i) => (
                  <TableRow key={i}>
                    <TableCell className="font-mono text-xs">
                      {formatH23DateTime(e.timestamp)}
                    </TableCell>
                    <TableCell>
                      <Badge
                        variant={
                          e.status >= 500
                            ? "destructive"
                            : e.status >= 400
                              ? "secondary"
                              : "outline"
                        }
                      >
                        {e.status}
                      </Badge>
                    </TableCell>
                    <TableCell className="font-mono text-xs max-w-md truncate">
                      {e.method} {e.path}
                    </TableCell>
                    <TableCell className="font-mono text-xs">
                      {e.remote_ip}
                    </TableCell>
                    <TableCell className="text-right font-mono text-xs">
                      {(e.duration * 1000).toFixed(1)} ms ·{" "}
                      {formatBytes(e.size)}
                    </TableCell>
                  </TableRow>
                ))
              )}
            </TableBody>
          </Table>
        </CardContent>
      </Card>

      <Card>
        <CardHeader className="flex flex-row items-center justify-between">
          <div>
            <CardTitle className="text-base">
              {t("caddy_sites.custom_directives", {
                defaultValue: "受控高级 Caddyfile 指令",
              })}
            </CardTitle>
            <CardDescription>
              禁止 import、admin、log 任意输出或越界 root
              路径；保存前可点击预览校验。
            </CardDescription>
          </div>
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={() => void onPreview()}
          >
            {t("caddy_sites.preview_validate", {
              defaultValue: "试渲染与预校验",
            })}
          </Button>
        </CardHeader>
        <CardContent>
          <textarea
            className="min-h-36 w-full rounded-md border bg-background px-3 py-2 font-mono text-xs"
            value={draft.custom_directives}
            onChange={(e) =>
              onChange((p) => ({ ...p, custom_directives: e.target.value }))
            }
            placeholder={'header {\n  X-Frame-Options "SAMEORIGIN"\n}'}
          />
        </CardContent>
      </Card>
    </div>
  );
}
