import { useCallback, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Mailbox, RefreshCw, RotateCcw, Save } from "lucide-react";
import { InlineAlert, StatCard } from "@/components/console";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { formatH23DateTime } from "@/lib/format-h23";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import { toast } from "@/components/ui/toast";
import {
  isStepUpCancelled,
  useStepUpRetry,
} from "@/features/openplatform/use-step-up-retry";
import {
  getPipeline,
  listScanFindings,
  putPipeline,
  requeuePipelineDead,
  type PipelineSettingsBody,
  type PipelineStage,
  type PipelineView,
  type ScanFinding,
} from "./pipeline-api";
import {
  useArchiveContentAccess,
  usePluginLifecycleErrorMessage,
  usePluginSuperAdmin,
} from "./plugin-lifecycle";
import { PluginPipelineExports } from "./plugin-pipeline-exports";
import { getPluginId, type ExtendedPluginRecord } from "./types";

/** 阶段名 → i18n 文案（字面量 key，便于 i18ncheck 静态发现）。 */
function useStageLabel() {
  const { t } = useTranslation();
  return (stage: PipelineStage): string => {
    switch (stage) {
      case "after_store":
        return t("page.plugins.pipeline.stage_after_store");
      case "rule_ext":
        return t("page.plugins.pipeline.stage_rule_ext");
      case "compose_template":
        return t("page.plugins.pipeline.stage_compose_template");
      case "attachment_scan":
        return t("page.plugins.pipeline.stage_attachment_scan");
      case "archive_export":
        return t("page.plugins.pipeline.stage_archive_export");
      default:
        return stage;
    }
  };
}

function useStageHint() {
  const { t } = useTranslation();
  return (stage: PipelineStage): string => {
    switch (stage) {
      case "after_store":
        return t("page.plugins.pipeline.hint_after_store");
      case "rule_ext":
        return t("page.plugins.pipeline.hint_rule_ext");
      case "compose_template":
        return t("page.plugins.pipeline.hint_compose_template");
      case "attachment_scan":
        return t("page.plugins.pipeline.hint_attachment_scan");
      case "archive_export":
        return t("page.plugins.pipeline.hint_archive_export");
      default:
        return "";
    }
  };
}

function toBody(view: PipelineView): PipelineSettingsBody {
  const s = view.settings;
  return {
    stages: s.stages ?? [],
    timeout_ms: s.timeout_ms,
    scan_fail_mode: s.scan_fail_mode,
    content_granted: s.content_granted,
    max_per_minute: s.max_per_minute,
    daily_budget: s.daily_budget,
  };
}

function toInt(raw: string, fallback: number): number {
  const n = Number.parseInt(raw, 10);
  return Number.isFinite(n) ? n : fallback;
}

/**
 * 应用「邮件管线」面板（M4）：该应用在清单里声明了哪些管线阶段、管理员启用了哪些、
 * 超时 / 失败策略 / 内容授权、最近 24 小时统计与扫描发现。只有超级管理员能修改（Step-Up）。
 * 应用没有声明任何管线阶段时不渲染。
 */
export function PluginPipelinePanel({
  plugin,
}: {
  plugin: ExtendedPluginRecord;
}) {
  const { t } = useTranslation();
  const isSuperAdmin = usePluginSuperAdmin();
  const archiveContentAccess = useArchiveContentAccess();
  const errorMessage = useApiErrorMessage();
  const lifecycleErrorMessage = usePluginLifecycleErrorMessage();
  const errorRef = useRef(errorMessage);
  errorRef.current = errorMessage;
  const { withStepUp, stepUpDialog } = useStepUpRetry();
  const stageLabel = useStageLabel();
  const stageHint = useStageHint();
  const pid = getPluginId(plugin);

  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [view, setView] = useState<PipelineView | null>(null);
  const [draft, setDraft] = useState<PipelineSettingsBody | null>(null);
  const [findings, setFindings] = useState<ScanFinding[]>([]);
  const [saving, setSaving] = useState(false);

  const load = useCallback(async () => {
    setLoading(true);
    setLoadError(null);
    try {
      const v = await getPipeline(pid);
      setView(v);
      setDraft(toBody(v));
      if (v.settings.stages?.includes("attachment_scan")) {
        setFindings(await listScanFindings(pid).catch(() => []));
      } else {
        setFindings([]);
      }
    } catch (err: unknown) {
      setLoadError(errorRef.current(err));
    } finally {
      setLoading(false);
    }
  }, [pid]);

  useEffect(() => {
    void load();
  }, [load]);

  const declared = view?.declared_stages ?? [];
  if (!loading && !loadError && declared.length === 0) return null;

  const dirty =
    view && draft
      ? JSON.stringify(toBody(view)) !== JSON.stringify(draft)
      : false;

  const toggleStage = (stage: PipelineStage) =>
    setDraft((d) => {
      if (!d) return d;
      const on = d.stages.includes(stage);
      return {
        ...d,
        stages: on ? d.stages.filter((s) => s !== stage) : [...d.stages, stage],
      };
    });

  const handleSave = async () => {
    if (!draft) return;
    setSaving(true);
    try {
      await withStepUp((token) => putPipeline(pid, draft, token));
      toast.success(t("page.plugins.pipeline.saved"));
      await load();
    } catch (err: unknown) {
      if (!isStepUpCancelled(err)) toast.error(lifecycleErrorMessage(err));
    } finally {
      setSaving(false);
    }
  };

  const handleRequeue = async () => {
    try {
      const n = await withStepUp((token) => requeuePipelineDead(pid, token));
      toast.success(t("page.plugins.pipeline.requeued", { count: n }));
      await load();
    } catch (err: unknown) {
      if (!isStepUpCancelled(err)) toast.error(lifecycleErrorMessage(err));
    }
  };

  const stats = view?.stats;
  const enabled = draft?.stages ?? [];
  const scanDeclared = declared.includes("attachment_scan");

  return (
    <section
      className="space-y-4 rounded-lg border border-border bg-card p-5"
      data-testid="pipeline-panel"
    >
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="space-y-1">
          <h3 className="flex items-center gap-2 text-sm font-semibold">
            <Mailbox className="h-4 w-4 text-muted-foreground" />
            {t("page.plugins.pipeline.title")}
          </h3>
          <p className="max-w-2xl text-xs text-muted-foreground">
            {t("page.plugins.pipeline.desc")}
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

      {loading && !view ? (
        <div className="space-y-2" data-testid="pipeline-loading">
          <Skeleton className="h-16 w-full" />
          <Skeleton className="h-16 w-full" />
        </div>
      ) : loadError ? (
        <InlineAlert
          variant="destructive"
          title={t("page.plugins.pipeline.load_error")}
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
        view &&
        draft &&
        stats && (
          <div className="space-y-5">
            <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
              <div data-testid="pipeline-stat-delivered">
                <StatCard
                  title={t("page.plugins.pipeline.stat_delivered")}
                  value={stats.after_store_delivered}
                  hint={t("page.plugins.pipeline.stat_delivered_hint", {
                    pending: stats.after_store_pending,
                  })}
                />
              </div>
              <div data-testid="pipeline-stat-dead">
                <StatCard
                  title={t("page.plugins.pipeline.stat_dead")}
                  value={stats.after_store_dead}
                  status={stats.after_store_dead > 0 ? "warning" : "neutral"}
                  hint={t("page.plugins.pipeline.stat_dead_hint")}
                />
              </div>
              <div data-testid="pipeline-stat-actions">
                <StatCard
                  title={t("page.plugins.pipeline.stat_actions")}
                  value={stats.rule_actions_applied}
                  hint={t("page.plugins.pipeline.stat_actions_hint", {
                    failed: stats.rule_actions_failed,
                  })}
                />
              </div>
              <div data-testid="pipeline-stat-scan">
                <StatCard
                  title={t("page.plugins.pipeline.stat_scan")}
                  value={stats.scan_findings}
                  hint={t("page.plugins.pipeline.stat_scan_hint", {
                    quarantined: stats.scan_quarantined,
                  })}
                />
              </div>
            </div>

            <fieldset className="space-y-2" data-testid="pipeline-stages">
              <legend className="text-xs font-medium">
                {t("page.plugins.pipeline.stages")}
              </legend>
              {declared.map((stage) => (
                <label
                  key={stage}
                  className="flex cursor-pointer items-start gap-2 rounded-md border border-border px-3 py-2 text-xs"
                >
                  <Checkbox
                    checked={enabled.includes(stage)}
                    disabled={!isSuperAdmin}
                    onCheckedChange={() => toggleStage(stage)}
                    data-testid={`pipeline-stage-${stage}`}
                  />
                  <span className="space-y-0.5">
                    <span className="block font-medium">
                      {stageLabel(stage)}
                    </span>
                    <span className="block text-muted-foreground">
                      {stageHint(stage)}
                    </span>
                  </span>
                </label>
              ))}
            </fieldset>

            <div className="grid gap-3 sm:grid-cols-3">
              <label className="space-y-1 text-xs">
                <span className="text-muted-foreground">
                  {t("page.plugins.pipeline.timeout_ms")}
                </span>
                <Input
                  type="number"
                  min={0}
                  value={draft.timeout_ms}
                  disabled={!isSuperAdmin}
                  data-testid="pipeline-timeout"
                  onChange={(e) =>
                    setDraft({
                      ...draft,
                      timeout_ms: toInt(e.target.value, draft.timeout_ms),
                    })
                  }
                />
                <span className="block text-[11px] text-muted-foreground">
                  {t("page.plugins.pipeline.timeout_hint")}
                </span>
              </label>
              <label className="space-y-1 text-xs">
                <span className="text-muted-foreground">
                  {t("page.plugins.pipeline.max_per_minute")}
                </span>
                <Input
                  type="number"
                  min={1}
                  value={draft.max_per_minute}
                  disabled={!isSuperAdmin}
                  onChange={(e) =>
                    setDraft({
                      ...draft,
                      max_per_minute: toInt(
                        e.target.value,
                        draft.max_per_minute,
                      ),
                    })
                  }
                />
              </label>
              <label className="space-y-1 text-xs">
                <span className="text-muted-foreground">
                  {t("page.plugins.pipeline.daily_budget")}
                </span>
                <Input
                  type="number"
                  min={1}
                  value={draft.daily_budget}
                  disabled={!isSuperAdmin}
                  onChange={(e) =>
                    setDraft({
                      ...draft,
                      daily_budget: toInt(e.target.value, draft.daily_budget),
                    })
                  }
                />
              </label>
            </div>

            {scanDeclared && (
              <div className="space-y-3" data-testid="pipeline-scan-settings">
                <label className="block space-y-1 text-xs">
                  <span className="text-muted-foreground">
                    {t("page.plugins.pipeline.scan_fail_mode")}
                  </span>
                  <select
                    className="h-9 w-full max-w-xs rounded-md border border-border bg-transparent px-2 text-sm"
                    value={draft.scan_fail_mode}
                    disabled={!isSuperAdmin}
                    data-testid="pipeline-fail-mode"
                    onChange={(e) =>
                      setDraft({
                        ...draft,
                        scan_fail_mode:
                          e.target.value === "closed" ? "closed" : "open",
                      })
                    }
                  >
                    <option value="open">
                      {t("page.plugins.pipeline.fail_open")}
                    </option>
                    <option value="closed">
                      {t("page.plugins.pipeline.fail_closed")}
                    </option>
                  </select>
                  <span className="block text-[11px] text-muted-foreground">
                    {draft.scan_fail_mode === "closed"
                      ? t("page.plugins.pipeline.fail_closed_hint")
                      : t("page.plugins.pipeline.fail_open_hint")}
                  </span>
                </label>
                <label className="flex cursor-pointer items-start gap-2 rounded-md border border-border px-3 py-2 text-xs">
                  <Checkbox
                    checked={draft.content_granted}
                    disabled={!isSuperAdmin || !view.scopes.content_approved}
                    onCheckedChange={(v) =>
                      setDraft({ ...draft, content_granted: v === true })
                    }
                    data-testid="pipeline-content-granted"
                  />
                  <span className="space-y-0.5">
                    <span className="block font-medium">
                      {t("page.plugins.pipeline.content_granted")}
                    </span>
                    <span className="block text-muted-foreground">
                      {view.scopes.content_approved
                        ? t("page.plugins.pipeline.content_granted_hint")
                        : t("page.plugins.pipeline.content_not_approved")}
                    </span>
                  </span>
                </label>
              </div>
            )}

            {isSuperAdmin ? (
              <div className="flex flex-wrap items-center justify-end gap-2">
                {stats.after_store_dead > 0 && (
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    onClick={() => void handleRequeue()}
                    data-testid="pipeline-requeue"
                  >
                    <RotateCcw className="mr-1.5 h-3.5 w-3.5" />
                    {t("page.plugins.pipeline.requeue")}
                  </Button>
                )}
                <Button
                  type="button"
                  size="sm"
                  disabled={!dirty || saving}
                  onClick={() => void handleSave()}
                  data-testid="pipeline-save"
                >
                  <Save className="mr-1.5 h-3.5 w-3.5" />
                  {t("page.plugins.pipeline.save")}
                </Button>
              </div>
            ) : (
              <InlineAlert
                variant="info"
                message={t("page.plugins.pipeline.super_admin_only")}
              />
            )}

            {findings.length > 0 && (
              <div className="space-y-2" data-testid="pipeline-findings">
                <h4 className="text-xs font-medium">
                  {t("page.plugins.pipeline.findings")}
                </h4>
                <ul className="space-y-1.5">
                  {findings.map((f) => (
                    <li
                      key={f.id}
                      className="flex flex-wrap items-center gap-2 rounded-md border border-border px-3 py-1.5 text-xs"
                    >
                      <Badge
                        variant={
                          f.verdict === "infected"
                            ? "destructive"
                            : f.verdict === "suspicious"
                              ? "warning"
                              : "secondary"
                        }
                      >
                        {f.verdict}
                      </Badge>
                      <span className="min-w-0 flex-1 truncate">
                        {f.filename}
                      </span>
                      <span className="text-muted-foreground">
                        {formatH23DateTime(f.created_at)}
                      </span>
                    </li>
                  ))}
                </ul>
              </div>
            )}

            {archiveContentAccess &&
              declared.includes("archive_export") &&
              view.settings.stages?.includes("archive_export") && (
                <PluginPipelineExports pluginId={pid} />
              )}
          </div>
        )
      )}
      {stepUpDialog}
    </section>
  );
}
