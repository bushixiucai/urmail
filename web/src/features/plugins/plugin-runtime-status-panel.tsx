import { useCallback, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Activity, RefreshCw } from "lucide-react";
import { InlineAlert, StatCard } from "@/components/console";
import { formatH23DateTime } from "@/lib/format-h23";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import {
  getRuntimeStats,
  type RuntimeActivityRow,
  type RuntimeStats,
} from "./app-platform-api";
import {
  getPluginId,
  type ExtendedPluginRecord,
  type ManifestPublishedEvent,
} from "./types";

/** 清单声明的自定义事件的完整 ID：plugin.<app_id>.<name>.v<N>（名字已是完整形式时原样返回）。 */
export function publishedEventId(
  pluginId: string,
  ev: ManifestPublishedEvent,
): string {
  if (ev.name.startsWith("plugin.")) return ev.name;
  return `plugin.${pluginId}.${ev.name}.v${ev.version && ev.version > 0 ? ev.version : 1}`;
}

function sumActivity(
  rows: RuntimeActivityRow[],
  kind: string,
): { total: number; failed: number } {
  return rows
    .filter((r) => r.kind === kind)
    .reduce(
      (acc, r) => ({
        total: acc.total + r.total,
        failed: acc.failed + r.failed,
      }),
      { total: 0, failed: 0 },
    );
}

/**
 * 运行状态（只读）：每应用 jobs 队列深度 / 失败数、近 24 小时事件与能力调用量，
 * 以及清单声明的自定义事件（发布 / 订阅）。只展示计数与稳定错误码，不含任何载荷内容。
 */
export function PluginRuntimeStatusPanel({
  plugin,
}: {
  plugin: ExtendedPluginRecord;
}) {
  const { t } = useTranslation();
  const errorMessage = useApiErrorMessage();
  const errorRef = useRef(errorMessage);
  errorRef.current = errorMessage;
  const pid = getPluginId(plugin);

  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [stats, setStats] = useState<RuntimeStats | null>(null);

  const load = useCallback(async () => {
    setLoading(true);
    setLoadError(null);
    try {
      setStats(await getRuntimeStats(pid));
    } catch (err: unknown) {
      setLoadError(errorRef.current(err));
    } finally {
      setLoading(false);
    }
  }, [pid]);

  useEffect(() => {
    void load();
  }, [load]);

  const published = (plugin.manifest?.events_published ?? []).map((ev) => ({
    id: publishedEventId(pid, ev),
    subject: ev.subject,
  }));
  const subscribed = (plugin.manifest?.providers?.event_subscriptions ?? [])
    .map((s) => s.event)
    .filter((id) => id.startsWith("plugin."));

  const kindLabel = (kind: string): string => {
    switch (kind) {
      case "capability_call":
        return t("page.plugins.runtime.kind_capability_call");
      case "event_publish":
        return t("page.plugins.runtime.kind_event_publish");
      case "event_deliver":
        return t("page.plugins.runtime.kind_event_deliver");
      case "job_run":
        return t("page.plugins.runtime.kind_job_run");
      default:
        return kind;
    }
  };
  const directionLabel = (d: string): string =>
    d === "incoming"
      ? t("page.plugins.runtime.direction_incoming")
      : t("page.plugins.runtime.direction_outgoing");
  const subjectLabel = (s?: string): string =>
    s === "admin"
      ? t("page.plugins.runtime.subject_admin")
      : s === "mailbox"
        ? t("page.plugins.runtime.subject_mailbox")
        : "-";

  const jobs = stats?.jobs;
  const activity = stats?.activity ?? [];
  const calls = sumActivity(activity, "capability_call");
  const published24h = sumActivity(activity, "event_publish");
  const delivered24h = sumActivity(activity, "event_deliver");
  const windowHours = stats?.window_hours ?? 24;

  return (
    <section
      className="space-y-4 rounded-lg border border-border bg-card p-5"
      data-testid="runtime-status-panel"
    >
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="space-y-1">
          <h3 className="flex items-center gap-2 text-sm font-semibold">
            <Activity className="h-4 w-4 text-muted-foreground" />
            {t("page.plugins.runtime.title")}
          </h3>
          <p className="max-w-2xl text-xs text-muted-foreground">
            {t("page.plugins.runtime.desc")}
          </p>
        </div>
        <Button
          type="button"
          size="sm"
          variant="ghost"
          disabled={loading}
          onClick={() => void load()}
        >
          <RefreshCw className="mr-1 h-3.5 w-3.5" />
          {t("action.refresh")}
        </Button>
      </div>

      {loading && !stats ? (
        <div className="space-y-2" data-testid="runtime-status-loading">
          <Skeleton className="h-16 w-full" />
          <Skeleton className="h-16 w-full" />
        </div>
      ) : loadError ? (
        <InlineAlert
          variant="destructive"
          title={t("page.plugins.runtime.load_error")}
          message={loadError}
          action={
            <Button
              type="button"
              size="sm"
              variant="outline"
              onClick={() => void load()}
            >
              <RefreshCw className="mr-1 h-3.5 w-3.5" />
              {t("action.retry")}
            </Button>
          }
        />
      ) : (
        stats &&
        jobs && (
          <div className="space-y-5">
            <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
              <div data-testid="runtime-stat-queue">
                <StatCard
                  title={t("page.plugins.runtime.queue_depth")}
                  value={jobs.queued + jobs.running}
                  hint={t("page.plugins.runtime.queue_hint", {
                    queued: jobs.queued,
                    running: jobs.running,
                  })}
                  status={
                    jobs.queued + jobs.running > 0 ? "warning" : "neutral"
                  }
                />
              </div>
              <div data-testid="runtime-stat-failed">
                <StatCard
                  title={t("page.plugins.runtime.jobs_failed")}
                  value={jobs.failed}
                  hint={t("page.plugins.runtime.jobs_failed_hint", {
                    hours: windowHours,
                    n: jobs.failed_24h,
                  })}
                  status={jobs.failed > 0 ? "error" : "healthy"}
                />
              </div>
              <div data-testid="runtime-stat-calls">
                <StatCard
                  title={t("page.plugins.runtime.calls_24h", {
                    hours: windowHours,
                  })}
                  value={calls.total}
                  hint={t("page.plugins.runtime.failed_count", {
                    n: calls.failed,
                  })}
                  status={calls.failed > 0 ? "warning" : "neutral"}
                />
              </div>
              <div data-testid="runtime-stat-events">
                <StatCard
                  title={t("page.plugins.runtime.events_24h", {
                    hours: windowHours,
                  })}
                  value={published24h.total + delivered24h.total}
                  hint={t("page.plugins.runtime.events_hint", {
                    published: published24h.total,
                    delivered: delivered24h.total,
                  })}
                  status={
                    published24h.failed + delivered24h.failed > 0
                      ? "warning"
                      : "neutral"
                  }
                />
              </div>
            </div>

            {jobs.oldest_queued_at && (
              <p className="text-xs text-muted-foreground">
                {t("page.plugins.runtime.oldest_queued", {
                  time: formatH23DateTime(jobs.oldest_queued_at),
                })}
              </p>
            )}

            <div className="space-y-2">
              <h4 className="text-xs font-semibold">
                {t("page.plugins.runtime.activity_title", {
                  hours: windowHours,
                })}
              </h4>
              {activity.length === 0 ? (
                <p
                  className="rounded-md border border-dashed border-border p-3 text-center text-xs text-muted-foreground"
                  data-testid="runtime-activity-empty"
                >
                  {t("page.plugins.runtime.activity_empty")}
                </p>
              ) : (
                <div className="overflow-hidden rounded-md border border-border">
                  <Table>
                    <TableHeader>
                      <TableRow>
                        <TableHead>
                          {t("page.plugins.runtime.col_kind")}
                        </TableHead>
                        <TableHead>
                          {t("page.plugins.runtime.col_direction")}
                        </TableHead>
                        <TableHead className="text-right">
                          {t("page.plugins.runtime.col_total")}
                        </TableHead>
                        <TableHead className="text-right">
                          {t("page.plugins.runtime.col_failed")}
                        </TableHead>
                        <TableHead className="text-right">
                          {t("page.plugins.runtime.col_avg_ms")}
                        </TableHead>
                        <TableHead>
                          {t("page.plugins.runtime.col_last")}
                        </TableHead>
                      </TableRow>
                    </TableHeader>
                    <TableBody>
                      {activity.map((row) => (
                        <TableRow key={`${row.kind}|${row.direction}`}>
                          <TableCell className="text-xs">
                            {kindLabel(row.kind)}
                          </TableCell>
                          <TableCell className="text-xs">
                            {directionLabel(row.direction)}
                          </TableCell>
                          <TableCell className="text-right text-xs tabular-nums">
                            {row.total}
                          </TableCell>
                          <TableCell className="text-right text-xs tabular-nums">
                            {row.failed > 0 ? (
                              <Badge variant="destructive">{row.failed}</Badge>
                            ) : (
                              0
                            )}
                          </TableCell>
                          <TableCell className="text-right text-xs tabular-nums">
                            {row.avg_ms}
                          </TableCell>
                          <TableCell className="text-xs text-muted-foreground">
                            {row.last_at ? formatH23DateTime(row.last_at) : "-"}
                          </TableCell>
                        </TableRow>
                      ))}
                    </TableBody>
                  </Table>
                </div>
              )}
            </div>

            {jobs.recent_failures.length > 0 && (
              <div className="space-y-2" data-testid="runtime-job-failures">
                <h4 className="text-xs font-semibold">
                  {t("page.plugins.runtime.recent_failures")}
                </h4>
                <div className="overflow-hidden rounded-md border border-border">
                  <Table>
                    <TableHeader>
                      <TableRow>
                        <TableHead>
                          {t("page.plugins.runtime.col_handler")}
                        </TableHead>
                        <TableHead>
                          {t("page.plugins.runtime.col_attempts")}
                        </TableHead>
                        <TableHead>
                          {t("page.plugins.runtime.col_error_code")}
                        </TableHead>
                        <TableHead>
                          {t("page.plugins.runtime.col_finished")}
                        </TableHead>
                      </TableRow>
                    </TableHeader>
                    <TableBody>
                      {jobs.recent_failures.map((f) => (
                        <TableRow key={f.id}>
                          <TableCell className="font-mono text-xs">
                            {f.export}
                          </TableCell>
                          <TableCell className="text-xs tabular-nums">
                            {f.attempt}/{f.max_attempts}
                          </TableCell>
                          <TableCell className="font-mono text-xs">
                            {f.error_code || "-"}
                          </TableCell>
                          <TableCell className="text-xs text-muted-foreground">
                            {f.finished_at
                              ? formatH23DateTime(f.finished_at)
                              : "-"}
                          </TableCell>
                        </TableRow>
                      ))}
                    </TableBody>
                  </Table>
                </div>
              </div>
            )}
          </div>
        )
      )}

      <div className="grid gap-4 border-t border-border pt-4 sm:grid-cols-2">
        <div className="space-y-2" data-testid="runtime-events-published">
          <h4 className="text-xs font-semibold">
            {t("page.plugins.runtime.events_published")}
          </h4>
          {published.length === 0 ? (
            <p className="text-xs text-muted-foreground">{t("common.none")}</p>
          ) : (
            <ul className="space-y-1">
              {published.map((ev) => (
                <li
                  key={ev.id}
                  className="flex flex-wrap items-center gap-2 text-xs"
                >
                  <Badge variant="secondary" className="font-mono text-[11px]">
                    {ev.id}
                  </Badge>
                  <span className="text-muted-foreground">
                    {subjectLabel(ev.subject)}
                  </span>
                </li>
              ))}
            </ul>
          )}
        </div>
        <div className="space-y-2" data-testid="runtime-events-subscribed">
          <h4 className="text-xs font-semibold">
            {t("page.plugins.runtime.events_subscribed")}
          </h4>
          {subscribed.length === 0 ? (
            <p className="text-xs text-muted-foreground">{t("common.none")}</p>
          ) : (
            <div className="flex flex-wrap gap-1.5">
              {subscribed.map((id) => (
                <Badge
                  key={id}
                  variant="secondary"
                  className="font-mono text-[11px]"
                >
                  {id}
                </Badge>
              ))}
            </div>
          )}
        </div>
      </div>
    </section>
  );
}
