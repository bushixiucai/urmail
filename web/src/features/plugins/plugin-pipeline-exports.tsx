import { useCallback, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Download, Plus, X } from "lucide-react";
import { request } from "@/lib/api/client";
import { formatH23DateTime } from "@/lib/format-h23";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { toast } from "@/components/ui/toast";
import {
  isStepUpCancelled,
  useStepUpRetry,
} from "@/features/openplatform/use-step-up-retry";
import {
  cancelArchiveExport,
  createArchiveExport,
  downloadArchiveExport,
  listArchiveExports,
  listExportTargets,
  type ArchiveExport,
  type ExportTarget,
} from "./pipeline-api";

interface MailboxOption {
  id: number;
  address: string;
}

/**
 * 归档导出（M4 archive.export）：租户管理员选择应用声明的目标 / 格式和邮箱范围，
 * 由后台作业执行；产物只能经受限下载接口取回（需要 Step-Up，写审计）。
 */
export function PluginPipelineExports({ pluginId }: { pluginId: string }) {
  const { t } = useTranslation();
  const errorMessage = useApiErrorMessage();
  const errorRef = useRef(errorMessage);
  errorRef.current = errorMessage;
  const { withStepUp, stepUpDialog } = useStepUpRetry();

  const [targets, setTargets] = useState<ExportTarget[]>([]);
  const [exports, setExports] = useState<ArchiveExport[]>([]);
  const [mailboxes, setMailboxes] = useState<MailboxOption[]>([]);
  const [error, setError] = useState<string | null>(null);
  const [creating, setCreating] = useState(false);
  const [targetId, setTargetId] = useState("");
  const [format, setFormat] = useState("");
  const [selected, setSelected] = useState<number[]>([]);
  const [includeAttachments, setIncludeAttachments] = useState(false);
  const [maxMessages, setMaxMessages] = useState(10000);
  const [busy, setBusy] = useState(false);

  const mine = targets.filter((x) => x.plugin_id === pluginId);
  const target = mine.find((x) => x.target === targetId) ?? mine[0];

  const load = useCallback(async () => {
    try {
      const [tg, ex] = await Promise.all([
        listExportTargets(),
        listArchiveExports(),
      ]);
      setTargets(tg);
      setExports(ex.filter((e) => e.plugin_id === pluginId));
      setError(null);
    } catch (err: unknown) {
      setError(errorRef.current(err));
    }
  }, [pluginId]);

  useEffect(() => {
    void load();
  }, [load]);

  useEffect(() => {
    if (!creating || mailboxes.length > 0) return;
    void request<{
      mailboxes?: Array<{ id: number; address?: string; email?: string }>;
    }>("/api/v1/mailboxes?page=1&page_size=100", { cache: "no-store" })
      .then((res) =>
        setMailboxes(
          (res?.mailboxes ?? []).map((m) => ({
            id: m.id,
            address: m.address || m.email || `#${m.id}`,
          })),
        ),
      )
      .catch(() => setMailboxes([]));
  }, [creating, mailboxes.length]);

  const submit = async () => {
    if (!target) return;
    setBusy(true);
    try {
      await withStepUp((token) =>
        createArchiveExport(
          {
            plugin_id: pluginId,
            target: target.target,
            format: format || target.formats[0],
            mailbox_ids: selected,
            include_attachments: includeAttachments,
            max_messages: maxMessages,
          },
          token,
        ),
      );
      toast.success(t("page.plugins.pipeline.export_created"));
      setCreating(false);
      setSelected([]);
      await load();
    } catch (err: unknown) {
      if (!isStepUpCancelled(err)) toast.error(errorRef.current(err));
    } finally {
      setBusy(false);
    }
  };

  const download = async (id: number) => {
    try {
      const { filename, blob } = await withStepUp((token) =>
        downloadArchiveExport(id, token),
      );
      const url = URL.createObjectURL(blob);
      const link = document.createElement("a");
      link.href = url;
      link.download = filename;
      link.click();
      URL.revokeObjectURL(url);
    } catch (err: unknown) {
      if (!isStepUpCancelled(err)) toast.error(errorRef.current(err));
    }
  };

  const cancel = async (id: number) => {
    try {
      await withStepUp((token) => cancelArchiveExport(id, token));
      await load();
    } catch (err: unknown) {
      if (!isStepUpCancelled(err)) toast.error(errorRef.current(err));
    }
  };

  const statusLabel = (e: ArchiveExport): string => {
    switch (e.status) {
      case "queued":
        return t("page.plugins.pipeline.export_status_queued");
      case "running":
        return t("page.plugins.pipeline.export_status_running");
      case "succeeded":
        return t("page.plugins.pipeline.export_status_succeeded");
      case "failed":
        return t("page.plugins.pipeline.export_status_failed");
      case "canceled":
        return t("page.plugins.pipeline.export_status_canceled");
      default:
        return t("page.plugins.pipeline.export_status_expired");
    }
  };

  return (
    <div className="space-y-3" data-testid="pipeline-exports">
      <div className="flex items-center justify-between gap-2">
        <div className="space-y-0.5">
          <h4 className="text-xs font-medium">
            {t("page.plugins.pipeline.exports")}
          </h4>
          <p className="text-[11px] text-muted-foreground">
            {t("page.plugins.pipeline.exports_hint")}
          </p>
        </div>
        {!creating && (
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={mine.length === 0}
            onClick={() => setCreating(true)}
            data-testid="pipeline-export-new"
          >
            <Plus className="mr-1 h-3.5 w-3.5" />
            {t("page.plugins.pipeline.export_new")}
          </Button>
        )}
      </div>

      {error && (
        <p role="alert" className="text-xs text-destructive">
          {error}
        </p>
      )}

      {creating && target && (
        <div
          className="space-y-3 rounded-md border border-border p-3"
          data-testid="pipeline-export-form"
        >
          <div className="grid gap-3 sm:grid-cols-2">
            <label className="space-y-1 text-xs">
              <span className="text-muted-foreground">
                {t("page.plugins.pipeline.export_target")}
              </span>
              <select
                className="h-9 w-full rounded-md border border-border bg-transparent px-2 text-sm"
                value={target.target}
                onChange={(e) => {
                  setTargetId(e.target.value);
                  setFormat("");
                }}
              >
                {mine.map((x) => (
                  <option key={x.target} value={x.target}>
                    {x.target}
                  </option>
                ))}
              </select>
            </label>
            <label className="space-y-1 text-xs">
              <span className="text-muted-foreground">
                {t("page.plugins.pipeline.export_format")}
              </span>
              <select
                className="h-9 w-full rounded-md border border-border bg-transparent px-2 text-sm"
                value={format || target.formats[0]}
                onChange={(e) => setFormat(e.target.value)}
              >
                {target.formats.map((f) => (
                  <option key={f} value={f}>
                    {f}
                  </option>
                ))}
              </select>
            </label>
          </div>

          <fieldset className="space-y-1.5">
            <legend className="text-xs text-muted-foreground">
              {t("page.plugins.pipeline.export_mailboxes")}
            </legend>
            <div className="grid max-h-40 gap-1.5 overflow-y-auto rounded-md border border-border p-2 sm:grid-cols-2">
              {mailboxes.map((m) => (
                <label
                  key={m.id}
                  className="flex cursor-pointer items-center gap-2 text-xs"
                >
                  <Checkbox
                    checked={selected.includes(m.id)}
                    onCheckedChange={() =>
                      setSelected((s) =>
                        s.includes(m.id)
                          ? s.filter((x) => x !== m.id)
                          : [...s, m.id],
                      )
                    }
                    data-testid={`pipeline-export-mailbox-${m.id}`}
                  />
                  <span className="truncate">{m.address}</span>
                </label>
              ))}
            </div>
          </fieldset>

          <div className="grid gap-3 sm:grid-cols-2">
            <label className="space-y-1 text-xs">
              <span className="text-muted-foreground">
                {t("page.plugins.pipeline.export_max_messages")}
              </span>
              <Input
                type="number"
                min={1}
                value={maxMessages}
                onChange={(e) =>
                  setMaxMessages(
                    Number.parseInt(e.target.value, 10) || maxMessages,
                  )
                }
              />
            </label>
            <label className="flex items-center gap-2 pt-5 text-xs">
              <Checkbox
                checked={includeAttachments}
                disabled={
                  !target.include_attachments || !target.content_granted
                }
                onCheckedChange={(v) => setIncludeAttachments(v === true)}
              />
              <span>{t("page.plugins.pipeline.export_attachments")}</span>
            </label>
          </div>

          <div className="flex justify-end gap-2">
            <Button
              type="button"
              size="sm"
              variant="outline"
              onClick={() => setCreating(false)}
            >
              {t("action.cancel")}
            </Button>
            <Button
              type="button"
              size="sm"
              disabled={busy || selected.length === 0}
              onClick={() => void submit()}
              data-testid="pipeline-export-submit"
            >
              {t("page.plugins.pipeline.export_start")}
            </Button>
          </div>
        </div>
      )}

      {exports.length > 0 && (
        <ul className="space-y-1.5">
          {exports.map((e) => (
            <li
              key={e.id}
              className="flex flex-wrap items-center gap-2 rounded-md border border-border px-3 py-1.5 text-xs"
              data-testid={`pipeline-export-${e.id}`}
            >
              <Badge
                variant={e.status === "failed" ? "destructive" : "secondary"}
              >
                {statusLabel(e)}
              </Badge>
              <span className="min-w-0 flex-1 truncate">
                {e.target} · {e.format} · {e.message_count}
              </span>
              <span className="text-muted-foreground">
                {formatH23DateTime(e.created_at)}
              </span>
              {e.status === "succeeded" && (
                <Button
                  type="button"
                  size="sm"
                  variant="ghost"
                  aria-label={t("page.plugins.pipeline.export_download")}
                  onClick={() => void download(e.id)}
                >
                  <Download className="h-3.5 w-3.5" />
                </Button>
              )}
              {(e.status === "queued" ||
                e.status === "running" ||
                e.status === "succeeded") && (
                <Button
                  type="button"
                  size="sm"
                  variant="ghost"
                  aria-label={t("page.plugins.pipeline.export_cancel")}
                  onClick={() => void cancel(e.id)}
                >
                  <X className="h-3.5 w-3.5" />
                </Button>
              )}
            </li>
          ))}
        </ul>
      )}
      {stepUpDialog}
    </div>
  );
}
