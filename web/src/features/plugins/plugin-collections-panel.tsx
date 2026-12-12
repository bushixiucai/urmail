import { useCallback, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Database, RefreshCw, Trash2 } from "lucide-react";
import { InlineAlert } from "@/components/console";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { toast } from "@/components/ui/toast";
import {
  isStepUpCancelled,
  useStepUpRetry,
} from "@/features/openplatform/use-step-up-retry";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import {
  listPluginCollections,
  purgeCollectionData,
  putCollectionQuota,
  type CollectionAdminInfo,
} from "./app-platform-api";
import {
  CollectionPurgeDialog,
  CollectionQuotaDialog,
  formatBytes,
  type PurgeTarget,
} from "./plugin-collection-dialogs";
import {
  usePluginLifecycleErrorMessage,
  usePluginSuperAdmin,
} from "./plugin-lifecycle";
import {
  getPluginId,
  type ExtendedPluginRecord,
  type ManifestCollection,
} from "./types";

/** 平台默认配额（与后端 collections.DefaultMax* 一致；清单未声明 quota 时展示）。 */
const DEFAULT_MAX_RECORDS = 100_000;
const DEFAULT_MAX_BYTES = 100 * 1024 * 1024;
const DEFAULT_SOFT_DELETE_DAYS = 30;

function percent(used: number, max: number): number {
  if (max <= 0) return used > 0 ? 100 : 0;
  return Math.min(100, Math.round((used / max) * 100));
}

/** 占用进度条：≥75% 警示色，≥90% 危险色（超限则封顶 100%）。 */
function UsageBar({
  label,
  used,
  max,
  text,
  testId,
}: {
  label: string;
  used: number;
  max: number;
  text: string;
  testId: string;
}) {
  const pct = percent(used, max);
  const tone =
    pct >= 90
      ? "bg-[var(--um-danger-text)]"
      : pct >= 75
        ? "bg-[var(--um-warning-text)]"
        : "bg-primary";
  return (
    <div className="min-w-[10rem] space-y-1" data-testid={testId}>
      <div className="flex items-center justify-between gap-2 text-[11px] text-muted-foreground">
        <span>{label}</span>
        <span className="tabular-nums">{text}</span>
      </div>
      <div
        role="progressbar"
        aria-label={label}
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={pct}
        className="h-1.5 overflow-hidden rounded-full bg-muted"
      >
        <div
          className={`h-full rounded-full ${tone}`}
          style={{ width: `${pct}%` }}
        />
      </div>
    </div>
  );
}

/**
 * 单个集合的配额占用、覆盖配额与清除入口。`info` 来自集合管理 API；
 * `canManage` 为假（非超级管理员）时只读：不渲染任何写操作按钮。
 */
export function CollectionDataManagement({
  collection,
  info,
  canManage = false,
  onOverrideQuota,
  onPurge,
}: {
  collection: Pick<ManifestCollection, "name">;
  info?: CollectionAdminInfo;
  canManage?: boolean;
  onOverrideQuota?: (collection: string) => void;
  onPurge?: (collection: string) => void;
}) {
  const { t } = useTranslation();
  return (
    <div
      className="flex flex-col items-end gap-2"
      data-testid={`collection-data-management-${collection.name}`}
    >
      {info ? (
        <div className="grid w-full gap-2">
          <UsageBar
            label={t("page.plugins.collections.usage_records")}
            used={info.record_count}
            max={info.max_records}
            text={`${info.record_count} / ${info.max_records}`}
            testId={`collection-usage-records-${collection.name}`}
          />
          <UsageBar
            label={t("page.plugins.collections.usage_bytes")}
            used={info.byte_count}
            max={info.max_bytes}
            text={`${formatBytes(info.byte_count)} / ${formatBytes(info.max_bytes)}`}
            testId={`collection-usage-bytes-${collection.name}`}
          />
        </div>
      ) : (
        <span className="text-xs text-muted-foreground">
          {t("page.plugins.collections.usage_pending")}
        </span>
      )}
      {canManage && info && (
        <div className="flex flex-wrap justify-end gap-2">
          <Button
            type="button"
            size="sm"
            variant="outline"
            onClick={() => onOverrideQuota?.(collection.name)}
            data-testid={`collection-quota-${collection.name}`}
          >
            {t("page.plugins.collections.override_quota")}
          </Button>
          <Button
            type="button"
            size="sm"
            variant="outline"
            onClick={() => onPurge?.(collection.name)}
            data-testid={`collection-purge-${collection.name}`}
          >
            {t("page.plugins.collections.purge")}
          </Button>
        </div>
      )}
    </div>
  );
}

/** 合并清单声明与服务端状态：清单顺序在前，仅存在于服务端（已退役 / 历史）的集合追加在后。 */
function mergeRows(
  declared: ManifestCollection[],
  infos: CollectionAdminInfo[],
): Array<{ collection: ManifestCollection; info?: CollectionAdminInfo }> {
  const byName = new Map(infos.map((i) => [i.name, i]));
  const rows = declared.map((c) => ({
    collection: c,
    info: byName.get(c.name),
  }));
  const known = new Set(declared.map((c) => c.name));
  for (const info of infos) {
    if (known.has(info.name)) continue;
    rows.push({
      collection: {
        name: info.name,
        schema_version: info.schema_version,
        visibility: info.visibility,
        retention: { soft_delete_days: info.soft_delete_days },
      },
      info,
    });
  }
  return rows;
}

/**
 * 应用集合：清单声明（只读）+ 集合管理 API 的配额占用。
 * 超级管理员可覆盖配额与清除数据（均需 Step-Up，清除需手输应用 ID 确认）；其他管理员只读。
 */
export function PluginCollectionsPanel({
  plugin,
}: {
  plugin: ExtendedPluginRecord;
}) {
  const { t } = useTranslation();
  const isSuperAdmin = usePluginSuperAdmin();
  const errorMessage = useApiErrorMessage();
  const lifecycleErrorMessage = usePluginLifecycleErrorMessage();
  const errorRef = useRef(errorMessage);
  errorRef.current = errorMessage;
  const { withStepUp, stepUpDialog } = useStepUpRetry();
  const pid = getPluginId(plugin);
  const declared = plugin.manifest?.collections ?? [];

  const [infos, setInfos] = useState<CollectionAdminInfo[]>([]);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [quotaTarget, setQuotaTarget] = useState<CollectionAdminInfo | null>(
    null,
  );
  const [purgeTarget, setPurgeTarget] = useState<PurgeTarget | null>(null);
  const [busy, setBusy] = useState(false);

  const load = useCallback(async () => {
    setLoadError(null);
    try {
      setInfos((await listPluginCollections(pid)).collections);
    } catch (err: unknown) {
      setLoadError(errorRef.current(err));
    }
  }, [pid]);

  useEffect(() => {
    void load();
  }, [load]);

  const rows = mergeRows(declared, infos);

  const visibilityLabel = (v: string): string => {
    switch (v) {
      case "owner":
        return t("page.plugins.collections.visibility_owner");
      case "app":
        return t("page.plugins.collections.visibility_app");
      case "scoped":
        return t("page.plugins.collections.visibility_scoped");
      default:
        return v;
    }
  };

  const statusLabel = (status: string): string => {
    switch (status) {
      case "active":
        return t("page.plugins.collections.status_active");
      case "readonly":
        return t("page.plugins.collections.status_readonly");
      case "retired":
        return t("page.plugins.collections.status_retired");
      default:
        return status;
    }
  };

  const handleQuota = async (
    name: string,
    quota: { max_records: number; max_bytes: number },
  ) => {
    // 先关对话框：Step-Up 对话框不能叠在它上面。
    setQuotaTarget(null);
    setBusy(true);
    try {
      const saved = await withStepUp((token) =>
        putCollectionQuota(pid, name, quota, token),
      );
      toast.success(t("page.plugins.collections.quota_saved"));
      if (saved) {
        setInfos((prev) => prev.map((i) => (i.name === name ? saved : i)));
      } else {
        await load();
      }
    } catch (err: unknown) {
      if (!isStepUpCancelled(err)) toast.error(lifecycleErrorMessage(err));
    } finally {
      setBusy(false);
    }
  };

  const handlePurge = async (target: PurgeTarget) => {
    setPurgeTarget(null);
    setBusy(true);
    try {
      const res = await withStepUp((token) =>
        purgeCollectionData(pid, target.collection, pid, token),
      );
      toast.success(
        t("page.plugins.collections.purge_done", {
          collections: res?.collections ?? 0,
          records: res?.records ?? 0,
        }),
      );
      await load();
    } catch (err: unknown) {
      if (!isStepUpCancelled(err)) toast.error(lifecycleErrorMessage(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <section
      className="space-y-4 rounded-lg border border-border bg-card p-5"
      data-testid="collections-panel"
    >
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="space-y-1">
          <h3 className="flex items-center gap-2 text-sm font-semibold">
            <Database className="h-4 w-4 text-muted-foreground" />
            {t("page.plugins.collections.title")}
          </h3>
          <p className="max-w-2xl text-xs text-muted-foreground">
            {t("page.plugins.collections.desc")}
          </p>
          {!isSuperAdmin && (
            <p
              className="text-xs text-muted-foreground"
              data-testid="collections-readonly-hint"
            >
              {t("page.plugins.collections.readonly_hint")}
            </p>
          )}
        </div>
        <div className="flex flex-wrap gap-2">
          <Button
            type="button"
            size="sm"
            variant="outline"
            onClick={() => void load()}
            data-testid="collections-refresh"
          >
            <RefreshCw className="h-3.5 w-3.5" />
            {t("action.refresh")}
          </Button>
          {isSuperAdmin && infos.length > 0 && (
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={busy}
              onClick={() => setPurgeTarget({ collection: null })}
              data-testid="collections-purge-all"
            >
              <Trash2 className="h-3.5 w-3.5" />
              {t("page.plugins.collections.purge_all")}
            </Button>
          )}
        </div>
      </div>

      {loadError && (
        <InlineAlert
          variant="destructive"
          title={t("page.plugins.collections.load_failed")}
          message={loadError}
        />
      )}

      {rows.length === 0 ? (
        <p
          className="rounded-md border border-dashed border-border p-4 text-center text-xs text-muted-foreground"
          data-testid="collections-empty"
        >
          {t("page.plugins.collections.empty")}
        </p>
      ) : (
        <div className="overflow-hidden rounded-md border border-border">
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>{t("page.plugins.collections.col_name")}</TableHead>
                <TableHead>
                  {t("page.plugins.collections.col_visibility")}
                </TableHead>
                <TableHead>
                  {t("page.plugins.collections.col_indexes")}
                </TableHead>
                <TableHead>{t("page.plugins.collections.col_quota")}</TableHead>
                <TableHead>
                  {t("page.plugins.collections.col_retention")}
                </TableHead>
                <TableHead className="text-right">
                  {t("page.plugins.collections.col_data")}
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {rows.map(({ collection: c, info }) => (
                <TableRow key={c.name} data-testid={`collection-row-${c.name}`}>
                  <TableCell className="text-xs">
                    <div className="font-mono font-medium">{c.name}</div>
                    <div className="text-muted-foreground">
                      {t("page.plugins.collections.schema_version", {
                        version: c.schema_version ?? 1,
                      })}
                    </div>
                    {info && info.status !== "active" && (
                      <Badge
                        variant="warning"
                        className="mt-1 text-[11px]"
                        data-testid={`collection-status-${c.name}`}
                      >
                        {statusLabel(info.status)}
                      </Badge>
                    )}
                  </TableCell>
                  <TableCell>
                    <div className="flex flex-wrap gap-1">
                      {(c.visibility && c.visibility.length > 0
                        ? c.visibility
                        : ["owner"]
                      ).map((v) => (
                        <Badge
                          key={v}
                          variant="secondary"
                          className="text-[11px]"
                        >
                          {visibilityLabel(v)}
                        </Badge>
                      ))}
                    </div>
                  </TableCell>
                  <TableCell className="text-xs">
                    {(c.indexes ?? []).length === 0 ? (
                      <span className="text-muted-foreground">
                        {t("common.none")}
                      </span>
                    ) : (
                      <div className="flex flex-wrap gap-1">
                        {(c.indexes ?? []).map((idx) => (
                          <Badge
                            key={idx.name}
                            variant="outline"
                            className="font-mono text-[11px]"
                            title={(idx.fields ?? []).join(", ")}
                          >
                            {idx.name}
                            {idx.unique ? " ·U" : ""}
                          </Badge>
                        ))}
                      </div>
                    )}
                  </TableCell>
                  <TableCell className="text-xs tabular-nums">
                    <div>
                      {t("page.plugins.collections.quota_value", {
                        records:
                          info?.max_records ??
                          c.quota?.max_records ??
                          DEFAULT_MAX_RECORDS,
                        bytes: formatBytes(
                          info?.max_bytes ??
                            c.quota?.max_bytes ??
                            DEFAULT_MAX_BYTES,
                        ),
                      })}
                    </div>
                    {info?.quota_overridden && (
                      <Badge
                        variant="outline"
                        className="mt-1 text-[11px]"
                        data-testid={`collection-overridden-${c.name}`}
                      >
                        {t("page.plugins.collections.quota_overridden")}
                      </Badge>
                    )}
                  </TableCell>
                  <TableCell className="text-xs tabular-nums">
                    {t("page.plugins.collections.retention_days", {
                      days:
                        info?.soft_delete_days ??
                        c.retention?.soft_delete_days ??
                        DEFAULT_SOFT_DELETE_DAYS,
                    })}
                  </TableCell>
                  <TableCell>
                    <CollectionDataManagement
                      collection={c}
                      info={info}
                      canManage={isSuperAdmin}
                      onOverrideQuota={() => info && setQuotaTarget(info)}
                      onPurge={(name) => setPurgeTarget({ collection: name })}
                    />
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </div>
      )}

      <CollectionQuotaDialog
        info={quotaTarget}
        busy={busy}
        onCancel={() => setQuotaTarget(null)}
        onSubmit={(name, quota) => void handleQuota(name, quota)}
      />
      <CollectionPurgeDialog
        target={purgeTarget}
        appId={pid}
        appEnabled={Boolean(plugin.enabled)}
        busy={busy}
        onCancel={() => setPurgeTarget(null)}
        onConfirm={(target) => void handlePurge(target)}
      />
      {stepUpDialog}
    </section>
  );
}
