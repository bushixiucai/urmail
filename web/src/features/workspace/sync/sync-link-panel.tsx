import { formatH23DateTime } from "@/lib/format-h23";
import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { AlertTriangle, Check, Circle, Minus, X } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { davSourcesKey, type DAVSource } from "../dav-sources";
import { SyncConsentDialog } from "./sync-consent-dialog";
import {
  buildSyncConsent,
  patchSourceSync,
  pauseSourceSync,
  resumeSourceSync,
  runSourceSync,
} from "./sync-api";
import { blockedReasonKey, syncHintKey, syncReasonKey } from "./sync-labels";
import { SyncStatusBadge, sourceDisplayState } from "./sync-status-badge";
import type {
  SyncConflictPolicy,
  SyncDeletePolicy,
  SyncDirection,
} from "./sync-types";

type LayerKey = "instance" | "tenant" | "app" | "member";
type LayerStatus = "ok" | "blocked" | "pending" | "na";

const LAYERS: LayerKey[] = ["instance", "tenant", "app", "member"];

const LAYER_LABEL_KEYS: Record<LayerKey, string> = {
  instance: "workspace.sync.layer.instance",
  tenant: "workspace.sync.layer.tenant",
  app: "workspace.sync.layer.app",
  member: "workspace.sync.layer.member",
};

const LAYER_STATUS_KEYS: Record<LayerStatus, string> = {
  ok: "workspace.sync.layer.status_ok",
  blocked: "workspace.sync.layer.status_blocked",
  pending: "workspace.sync.layer.status_pending",
  na: "workspace.sync.layer.status_na",
};

/** 写回被拒原因 → 被拒的是哪一层（四层 AND：实例 / 租户 / 应用写 scope / 成员同意）。 */
const BLOCKING_LAYER: Record<string, number> = {
  INSTANCE: 0,
  CONTACTS_DISABLED: 0,
  TENANT: 1,
  HOST_NOT_ALLOWED: 1,
  SCOPE: 2,
  CONSENT: 3,
};

/** 由 `writable_blocked_reason` 推出四层授权的呈现状态（仅展示；强制在服务端与数据库）。 */
export function deriveLayerStatuses(
  source: DAVSource,
): Record<LayerKey, LayerStatus> {
  const reason = source.sync?.writable_blocked_reason ?? "";
  const blockIndex = reason in BLOCKING_LAYER ? BLOCKING_LAYER[reason] : -1;
  const direct = !source.endpoint.startsWith("provider://");
  const out = {} as Record<LayerKey, LayerStatus>;
  LAYERS.forEach((layer, index) => {
    if (layer === "app" && direct && blockIndex !== 2) {
      out[layer] = "na";
    } else if (blockIndex === -1 || index < blockIndex) {
      out[layer] = "ok";
    } else if (index === blockIndex) {
      out[layer] = "blocked";
    } else {
      out[layer] = "pending";
    }
  });
  // 后端用「假设已同意」的探针计算阻塞原因，所以第四层以方向为准：仍是只读镜像 = 尚未同意。
  if (out.member === "ok" && source.sync?.direction === "pull") {
    out.member = "pending";
  }
  return out;
}

function LayerIcon({ status }: { status: LayerStatus }) {
  const cls = "h-3.5 w-3.5 shrink-0";
  switch (status) {
    case "ok":
      return (
        <Check
          className={`${cls} text-[var(--um-success-text)]`}
          aria-hidden="true"
        />
      );
    case "blocked":
      return (
        <X
          className={`${cls} text-[var(--um-danger-text)]`}
          aria-hidden="true"
        />
      );
    case "na":
      return (
        <Minus
          className={`${cls} text-[var(--um-ink-muted)]`}
          aria-hidden="true"
        />
      );
    default:
      return (
        <Circle
          className={`${cls} text-[var(--um-ink-muted)]`}
          aria-hidden="true"
        />
      );
  }
}

const selectCls =
  "h-8 rounded-md border border-[var(--um-border-strong)] bg-[var(--um-surface)] px-2 text-xs text-[var(--um-ink)]";

const DIRECTION_KEYS: Record<Exclude<SyncDirection, "pull">, string> = {
  both: "workspace.sync.advanced.direction_both",
  push: "workspace.sync.advanced.direction_push",
};
const CONFLICT_KEYS: Record<SyncConflictPolicy, string> = {
  lww: "workspace.sync.advanced.conflict_lww",
  remote_wins: "workspace.sync.advanced.conflict_remote_wins",
  local_wins: "workspace.sync.advanced.conflict_local_wins",
};
const DELETE_KEYS: Record<SyncDeletePolicy, string> = {
  propagate: "workspace.sync.advanced.delete_propagate",
  local_only: "workspace.sync.advanced.delete_local_only",
};

/**
 * 来源卡片里的「同步」区：状态与计数、四层授权、「允许回写」开关（成员同意）、
 * 立即同步 / 暂停 / 恢复、冲突与删除策略（高级）、「需处理」引导。
 * 管理员不能代成员开启：本组件只有成员自己的会话才能调用这些接口。
 */
export function SyncLinkPanel({
  source,
  safeMode = false,
}: {
  source: DAVSource;
  safeMode?: boolean;
}) {
  const { t } = useTranslation();
  const apiError = useApiErrorMessage();
  const queryClient = useQueryClient();
  const [consentOpen, setConsentOpen] = useState(false);
  const [message, setMessage] = useState<{
    kind: "error" | "ok";
    text: string;
  } | null>(null);
  const sync = source.sync;

  const reload = () =>
    queryClient.invalidateQueries({ queryKey: davSourcesKey() });

  const patch = useMutation({
    mutationFn: (body: Parameters<typeof patchSourceSync>[1]) =>
      patchSourceSync(source.id, body),
    onSuccess: () => {
      setConsentOpen(false);
      setMessage(null);
    },
    onError: (err) => setMessage({ kind: "error", text: apiError(err) }),
    onSettled: reload,
  });
  const action = useMutation({
    mutationFn: (kind: "run" | "pause" | "resume") =>
      kind === "run"
        ? runSourceSync(source.id)
        : kind === "pause"
          ? pauseSourceSync(source.id)
          : resumeSourceSync(source.id),
    onSuccess: (_data, kind) =>
      setMessage(
        kind === "run"
          ? { kind: "ok", text: t("workspace.sync.action.run_started") }
          : null,
      ),
    onError: (err) => setMessage({ kind: "error", text: apiError(err) }),
    onSettled: reload,
  });

  if (!sync) {
    // 旧后端 / 来源未暴露同步块：保持只读镜像呈现。
    return null;
  }

  const enabled = sync.direction !== "pull";
  const blocked = sync.writable_blocked_reason ?? "";
  // 只缺成员同意时仍可开启（弹出同意对话框）；其余层未满足时灰显并说明原因。
  const canToggleOn = blocked === "" || blocked === "CONSENT";
  const switchDisabled =
    safeMode || patch.isPending || (!enabled && !canToggleOn);
  const layers = deriveLayerStatuses(source);
  const state = sourceDisplayState(source);
  const paused = sync.state === "paused";
  const needsAttention =
    sync.state === "needs_attention" || sync.state === "suspended";
  const switchId = `sync-writable-${source.id}`;
  const busy = patch.isPending || action.isPending;

  return (
    <div
      className="space-y-3 border-t border-dashed border-[var(--um-border)] pt-3"
      data-testid={`sync-panel-${source.id}`}
    >
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex flex-wrap items-center gap-2">
          <SyncStatusBadge source={source} showCounts />
          {(sync.counts?.held ?? 0) > 0 && (
            <span className="text-xs text-[var(--um-warning-text)]">
              {t("workspace.sync.counts.held", {
                count: sync.counts?.held ?? 0,
              })}
            </span>
          )}
          {(sync.counts?.conflicts ?? 0) > 0 && (
            <span className="text-xs text-[var(--um-warning-text)]">
              {t("workspace.sync.counts.conflicts", {
                count: sync.counts?.conflicts ?? 0,
              })}
            </span>
          )}
          {sync.last_pull_at && (
            <span className="text-xs text-[var(--um-ink-muted)]">
              {t("workspace.sync.last_pull", {
                time: formatH23DateTime(sync.last_pull_at),
              })}
            </span>
          )}
          {sync.last_push_at && enabled && (
            <span className="text-xs text-[var(--um-ink-muted)]">
              {t("workspace.sync.last_push", {
                time: formatH23DateTime(sync.last_push_at),
              })}
            </span>
          )}
        </div>
        {enabled && (
          <div className="flex flex-wrap gap-2">
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={busy || safeMode || sync.state === "suspended"}
              onClick={() => action.mutate("run")}
              data-testid={`sync-run-${source.id}`}
            >
              {t("workspace.sync.action.run")}
            </Button>
            {paused ? (
              <Button
                type="button"
                size="sm"
                variant="outline"
                disabled={busy || safeMode}
                onClick={() => action.mutate("resume")}
              >
                {t("workspace.sync.action.resume")}
              </Button>
            ) : (
              <Button
                type="button"
                size="sm"
                variant="ghost"
                disabled={busy || safeMode || sync.state === "suspended"}
                onClick={() => action.mutate("pause")}
              >
                {t("workspace.sync.action.pause")}
              </Button>
            )}
          </div>
        )}
      </div>

      {needsAttention && enabled && (
        <div
          role="alert"
          data-testid={`sync-attention-${source.id}`}
          className="flex items-start gap-2 rounded-lg border border-[var(--um-warning-border)] bg-[var(--um-warning-fill)] px-3 py-2 text-xs text-[var(--um-warning-text)]"
        >
          <AlertTriangle
            className="mt-0.5 h-3.5 w-3.5 shrink-0"
            aria-hidden="true"
          />
          <div className="space-y-0.5">
            <p className="font-medium">{t(syncReasonKey(sync.state_reason))}</p>
            <p>{t(syncHintKey(sync.state_reason))}</p>
          </div>
        </div>
      )}
      {!needsAttention && paused && sync.state_reason && (
        <p className="text-xs text-[var(--um-ink-muted)]">
          {t(syncReasonKey(sync.state_reason))}
        </p>
      )}

      <div className="flex items-start gap-3">
        <Switch
          id={switchId}
          checked={enabled}
          disabled={switchDisabled}
          aria-describedby={`${switchId}-help`}
          onCheckedChange={(next) => {
            setMessage(null);
            if (next) setConsentOpen(true);
            else patch.mutate({ direction: "pull" });
          }}
        />
        <div className="space-y-0.5">
          <Label
            htmlFor={switchId}
            className="text-[13px] font-medium text-[var(--um-ink)]"
          >
            {t("workspace.sync.writable.label")}
          </Label>
          <p
            id={`${switchId}-help`}
            className="text-xs text-[var(--um-ink-muted)]"
            data-testid={`sync-writable-help-${source.id}`}
          >
            {safeMode
              ? t("workspace.sync.writable.safe_mode")
              : !enabled && blocked && blocked !== "CONSENT"
                ? t(blockedReasonKey(blocked))
                : enabled
                  ? t("workspace.sync.writable.on_help")
                  : t("workspace.sync.writable.off_help")}
          </p>
        </div>
      </div>

      <ol
        aria-label={t("workspace.sync.layer.heading")}
        className="grid gap-1 sm:grid-cols-2"
        data-testid={`sync-layers-${source.id}`}
      >
        {LAYERS.map((layer) => (
          <li
            key={layer}
            className="flex items-center gap-2 text-xs text-[var(--um-ink-secondary)]"
          >
            <LayerIcon status={layers[layer]} />
            <span>
              {t(LAYER_LABEL_KEYS[layer])}
              {" · "}
              {t(LAYER_STATUS_KEYS[layers[layer]])}
            </span>
          </li>
        ))}
      </ol>
      <p className="text-xs text-[var(--um-ink-muted)]">
        {t("workspace.sync.layer.admin_note")}
      </p>

      {enabled && state !== "readonly" && (
        <details className="text-xs text-[var(--um-ink-secondary)]">
          <summary className="cursor-pointer select-none font-medium">
            {t("workspace.sync.advanced.summary")}
          </summary>
          <div className="mt-2 grid gap-3 sm:grid-cols-3">
            <label className="grid gap-1">
              {t("workspace.sync.advanced.direction")}
              <select
                className={selectCls}
                value={sync.direction}
                disabled={busy}
                onChange={(event) =>
                  patch.mutate({
                    direction: event.target.value as SyncDirection,
                  })
                }
              >
                {(["both", "push"] as const).map((value) => (
                  <option key={value} value={value}>
                    {t(DIRECTION_KEYS[value])}
                  </option>
                ))}
              </select>
            </label>
            <label className="grid gap-1">
              {t("workspace.sync.advanced.conflict")}
              <select
                className={selectCls}
                value={sync.conflict_policy}
                disabled={busy}
                onChange={(event) =>
                  patch.mutate({
                    conflict_policy: event.target.value as SyncConflictPolicy,
                  })
                }
              >
                {(Object.keys(CONFLICT_KEYS) as SyncConflictPolicy[]).map(
                  (value) => (
                    <option key={value} value={value}>
                      {t(CONFLICT_KEYS[value])}
                    </option>
                  ),
                )}
              </select>
            </label>
            <label className="grid gap-1">
              {t("workspace.sync.advanced.delete")}
              <select
                className={selectCls}
                value={sync.delete_policy}
                disabled={busy}
                onChange={(event) =>
                  patch.mutate({
                    delete_policy: event.target.value as SyncDeletePolicy,
                  })
                }
              >
                {(Object.keys(DELETE_KEYS) as SyncDeletePolicy[]).map(
                  (value) => (
                    <option key={value} value={value}>
                      {t(DELETE_KEYS[value])}
                    </option>
                  ),
                )}
              </select>
            </label>
          </div>
        </details>
      )}

      {message && !consentOpen && (
        <p
          role={message.kind === "error" ? "alert" : "status"}
          className={
            message.kind === "error"
              ? "rounded-lg border border-[var(--um-danger-border)] bg-[var(--um-danger-fill-soft)] px-3 py-2 text-xs text-[var(--um-danger-text)]"
              : "text-xs text-[var(--um-ink-secondary)]"
          }
        >
          {message.text}
        </p>
      )}

      <SyncConsentDialog
        open={consentOpen}
        sourceName={source.name}
        contacts={source.kind === "contacts"}
        busy={patch.isPending}
        error={message?.kind === "error" ? message.text : null}
        onCancel={() => {
          setConsentOpen(false);
          setMessage(null);
        }}
        onConfirm={() =>
          patch.mutate({ direction: "both", consent: buildSyncConsent() })
        }
      />
    </div>
  );
}
