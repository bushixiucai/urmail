import { useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { AlertTriangle, Globe, ShieldAlert, UserPlus } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { changeFieldKey, safeText } from "./sync-labels";
import type {
  SyncAck,
  SyncAckFlag,
  SyncPlan,
  SyncPreviewResponse,
  SyncRecipient,
} from "./sync-types";

export type SyncConfirmNotice =
  "stale" | "expired" | "used" | "too_early" | "ack" | null;

const NOTICE_KEYS: Record<Exclude<SyncConfirmNotice, null>, string> = {
  stale: "workspace.sync.confirm.notice_stale",
  expired: "workspace.sync.confirm.notice_expired",
  used: "workspace.sync.confirm.notice_used",
  too_early: "workspace.sync.confirm.notice_too_early",
  ack: "workspace.sync.confirm.notice_ack",
};

const ORIGIN_KEYS = {
  existing: "workspace.sync.confirm.origin_existing",
  added: "workspace.sync.confirm.origin_added",
  removed: "workspace.sync.confirm.origin_removed",
} as const;

const METHOD_KEYS = {
  REQUEST: "workspace.sync.confirm.method_request",
  UPDATE: "workspace.sync.confirm.method_update",
  CANCEL: "workspace.sync.confirm.method_cancel",
  REPLY: "workspace.sync.confirm.method_reply",
} as const;

const SCOPE_KEYS = {
  this: "workspace.sync.confirm.scope_this",
  all: "workspace.sync.confirm.scope_all",
  thisandfuture: "workspace.sync.confirm.scope_thisandfuture",
} as const;

const ACK_KEYS = {
  external: "workspace.sync.confirm.ack_external",
  no_notification: "workspace.sync.confirm.ack_no_notification",
  unverified: "workspace.sync.confirm.ack_unverified",
} as const;

const WARNING_KEYS: Record<string, string> = {
  SCHEDULING_UNVERIFIED: "workspace.sync.confirm.warning_unverified",
};

/** 确认按钮的最短停留上限（毫秒）：服务端 `earliest_consume_at` 约 1 秒，时钟偏差时也不会无限禁用。 */
const MAX_DWELL_MS = 3000;

function recipientTotal(plan: SyncPlan): number {
  return plan.recipient_count ?? plan.recipients?.length ?? 0;
}

function RecipientRow({ recipient }: { recipient: SyncRecipient }) {
  const { t } = useTranslation();
  return (
    <li
      className="flex flex-wrap items-center gap-x-2 gap-y-1 py-1.5 text-[13px]"
      data-testid="sync-confirm-recipient"
    >
      {/* 地址来自用户 / 来源输入：始终按文本渲染，<bdi> 隔离方向控制字符。 */}
      <bdi className="break-all font-medium text-[var(--um-ink)]">
        {safeText(recipient.address, 320)}
      </bdi>
      {recipient.external && (
        <Badge variant="warning">
          <Globe className="h-3 w-3" aria-hidden="true" />
          {t("workspace.sync.confirm.external")}
        </Badge>
      )}
      {recipient.cold && (
        <Badge variant="warning">
          <UserPlus className="h-3 w-3" aria-hidden="true" />
          {t("workspace.sync.confirm.cold")}
        </Badge>
      )}
      {recipient.origin && ORIGIN_KEYS[recipient.origin] && (
        <Badge
          variant={recipient.origin === "removed" ? "destructive" : "outline"}
        >
          {t(ORIGIN_KEYS[recipient.origin])}
        </Badge>
      )}
      {recipient.method && METHOD_KEYS[recipient.method] && (
        <span className="text-xs text-[var(--um-ink-muted)]">
          {t(METHOD_KEYS[recipient.method])}
        </span>
      )}
    </li>
  );
}

export interface SyncConfirmDialogProps {
  preview: SyncPreviewResponse;
  notice?: SyncConfirmNotice;
  /** 服务端通过 SYNC_CONFIRM_ACK_REQUIRED 追加 / 覆盖的确认项。 */
  extraAck?: SyncAckFlag[];
  submitting: boolean;
  /** 已本地化的内联错误（非令牌类失败）。 */
  error?: string | null;
  onConfirm: (ack: SyncAck) => void;
  onCancel: () => void;
}

/**
 * 日程通知二次确认对话框（设计 §17.1 八点）。
 * 本组件只呈现服务端预览并收集确认项；不判断「是否需要确认」，也不替代服务端校验。
 * 父级应以令牌作 `key`，使勾选 / 输入在重新预览后不会沿用。
 */
export function SyncConfirmDialog({
  preview,
  notice = null,
  extraAck,
  submitting,
  error,
  onConfirm,
  onCancel,
}: SyncConfirmDialogProps) {
  const { t } = useTranslation();
  const plan = preview.plan;
  const contentRef = useRef<HTMLDivElement | null>(null);
  const total = recipientTotal(plan);
  const recipients = plan.recipients ?? [];
  const required = useMemo(() => {
    const merged = new Set<SyncAckFlag>(plan.required_ack ?? []);
    for (const flag of extraAck ?? []) merged.add(flag);
    return merged;
  }, [plan.required_ack, extraAck]);

  const [checked, setChecked] = useState<Record<string, boolean>>({});
  const [typed, setTyped] = useState("");
  const [password, setPassword] = useState("");
  const [dwellDone, setDwellDone] = useState(false);

  // 最短停留：服务端 earliest_consume_at 之前不可提交（服务端同样强制，425）。
  const earliest = preview.confirm?.earliest_consume_at;
  useEffect(() => {
    const at = earliest ? Date.parse(earliest) : NaN;
    const wait = Number.isFinite(at)
      ? Math.min(Math.max(at - Date.now(), 0), MAX_DWELL_MS)
      : 0;
    if (wait <= 0) {
      setDwellDone(true);
      return;
    }
    setDwellDone(false);
    const id = window.setTimeout(() => setDwellDone(true), wait);
    return () => window.clearTimeout(id);
  }, [earliest]);

  // 密码只存在于本组件状态中；卸载（关闭 / 取消 / 成功）即丢弃。
  const typedNumber = /^\d{1,6}$/.test(typed.trim())
    ? Number(typed.trim())
    : null;
  const checkboxFlags = (
    ["external", "no_notification", "unverified"] as const
  ).filter((f) => required.has(f));
  const checkboxesOk = checkboxFlags.every((f) => checked[f] === true);
  const typedOk = !required.has("retyped_count") || typedNumber === total;
  const reauthOk = !required.has("reauth") || password.length > 0;
  const canSubmit =
    dwellDone && checkboxesOk && typedOk && reauthOk && !submitting;

  const submit = () => {
    if (!canSubmit) return;
    const ack: SyncAck = { flags: [...required] };
    if (required.has("retyped_count") && typedNumber !== null) {
      ack.typed_count = typedNumber;
    }
    if (required.has("reauth")) ack.reauth_password = password;
    onConfirm(ack);
  };

  const sender = plan.sender;
  const senderText =
    sender?.kind === "source"
      ? t("workspace.sync.confirm.sender_source", {
          name: safeText(sender.label, 120),
        })
      : sender?.kind === "mailbox"
        ? t("workspace.sync.confirm.sender_mailbox", {
            name: safeText(sender.label, 120),
          })
        : t("workspace.sync.confirm.sender_nobody");
  const notifies = total > 0 && sender?.kind !== "nobody";
  const messages = plan.messages_per_recipient ?? 1;

  return (
    <Dialog
      open
      onOpenChange={(next) => {
        if (!next && !submitting) onCancel();
      }}
    >
      <DialogContent
        ref={contentRef}
        className="max-h-[90vh] max-w-xl overflow-y-auto"
        data-testid="sync-confirm-dialog"
        // 不给任何按钮默认焦点：焦点落在对话框容器上（仍被焦点陷阱圈住）。
        onOpenAutoFocus={(event) => {
          event.preventDefault();
          contentRef.current?.focus();
        }}
        onKeyDown={(event) => {
          // 回车不触发确认（输入框里的回车也不会提交）。
          if (event.key === "Enter" && event.target instanceof HTMLElement) {
            if (event.target.tagName !== "BUTTON") event.preventDefault();
          }
        }}
      >
        <DialogHeader>
          <DialogTitle>
            {notifies
              ? t("workspace.sync.confirm.title_notify", { count: total })
              : t("workspace.sync.confirm.title_none")}
          </DialogTitle>
          <DialogDescription>
            {t("workspace.sync.confirm.description")}
          </DialogDescription>
        </DialogHeader>

        {notice && (
          <p
            role="alert"
            data-testid="sync-confirm-notice"
            className="flex items-start gap-2 rounded-lg border border-[var(--um-warning-border)] bg-[var(--um-warning-fill)] px-3 py-2 text-xs text-[var(--um-warning-text)]"
          >
            <AlertTriangle
              className="mt-0.5 h-3.5 w-3.5 shrink-0"
              aria-hidden="true"
            />
            {t(NOTICE_KEYS[notice])}
          </p>
        )}

        <p
          className="text-sm font-medium text-[var(--um-ink)]"
          data-testid="sync-confirm-sender"
        >
          {senderText}
        </p>

        {(plan.warnings ?? []).map((code) => (
          <p
            key={code}
            role="note"
            className="flex items-start gap-2 text-xs text-[var(--um-warning-text)]"
          >
            <ShieldAlert
              className="mt-0.5 h-3.5 w-3.5 shrink-0"
              aria-hidden="true"
            />
            {t(WARNING_KEYS[code] ?? "workspace.sync.confirm.warning_other")}
          </p>
        ))}

        {plan.scope && (
          <section
            className="space-y-1 text-[13px]"
            data-testid="sync-confirm-scope"
          >
            <h3 className="text-xs font-semibold text-[var(--um-ink-secondary)]">
              {t("workspace.sync.confirm.scope_heading")}
            </h3>
            <p className="text-[var(--um-ink)]">
              {t(SCOPE_KEYS[plan.scope] ?? SCOPE_KEYS.all)}
              {plan.affected_instances !== undefined && plan.scope !== "this"
                ? " · " +
                  t("workspace.sync.confirm.instances", {
                    count: plan.affected_instances,
                  })
                : ""}
            </p>
            {(plan.existing_overrides ?? 0) > 0 && (
              <p className="text-xs text-[var(--um-ink-muted)]">
                {t("workspace.sync.confirm.overrides_untouched", {
                  count: plan.existing_overrides,
                })}
              </p>
            )}
          </section>
        )}

        {recipients.length > 0 && (
          <section className="space-y-1">
            <h3 className="text-xs font-semibold text-[var(--um-ink-secondary)]">
              {t("workspace.sync.confirm.recipients_heading", {
                count: total,
              })}
            </h3>
            <ul
              aria-label={t("workspace.sync.confirm.recipients_aria", {
                count: total,
              })}
              className="max-h-56 divide-y divide-[var(--um-border)] overflow-y-auto rounded-lg border border-[var(--um-border)] px-3"
              data-testid="sync-confirm-recipients"
            >
              {recipients.map((r, index) => (
                <RecipientRow key={`${index}-${r.address}`} recipient={r} />
              ))}
            </ul>
          </section>
        )}

        {notifies && (
          <p
            className="text-xs text-[var(--um-ink-secondary)]"
            data-testid="sync-confirm-totals"
          >
            {t("workspace.sync.confirm.totals", {
              total: total * messages,
              count: total,
              messages,
            })}
            {messages > 1 && (
              <>
                {" "}
                {t("workspace.sync.confirm.messages_each", { count: messages })}
              </>
            )}
            {plan.limits?.daily_remaining !== undefined &&
              " " +
                t("workspace.sync.confirm.limits", {
                  daily: plan.limits.daily_remaining,
                  cold: plan.limits.cold_remaining ?? 0,
                })}
          </p>
        )}

        {(plan.changes ?? []).length > 0 && (
          <section className="space-y-1" data-testid="sync-confirm-changes">
            <h3 className="flex items-center gap-2 text-xs font-semibold text-[var(--um-ink-secondary)]">
              {t("workspace.sync.confirm.changes_heading")}
              {plan.significant && (
                <Badge variant="warning">
                  {t("workspace.sync.confirm.significant")}
                </Badge>
              )}
            </h3>
            <ul className="space-y-1 text-[13px]">
              {(plan.changes ?? []).map((change, index) => {
                const labelKey = changeFieldKey(change.field);
                return (
                  <li key={`${index}-${change.field}`}>
                    <span className="font-medium text-[var(--um-ink)]">
                      {labelKey ? t(labelKey) : safeText(change.field, 60)}
                    </span>
                    {": "}
                    <span className="text-[var(--um-ink-muted)] line-through">
                      {safeText(change.from, 160) ||
                        t("workspace.sync.confirm.empty_value")}
                    </span>
                    {" → "}
                    <span className="text-[var(--um-ink)]">
                      {safeText(change.to, 160) ||
                        t("workspace.sync.confirm.empty_value")}
                    </span>
                  </li>
                );
              })}
            </ul>
          </section>
        )}

        <p className="text-xs text-[var(--um-ink-muted)]">
          {t("workspace.sync.confirm.undo_window", {
            seconds: plan.undo_window_seconds ?? 120,
          })}
        </p>

        {(checkboxFlags.length > 0 ||
          required.has("retyped_count") ||
          required.has("reauth")) && (
          <fieldset className="space-y-3 rounded-lg border border-[var(--um-border)] p-3">
            <legend className="px-1 text-xs font-semibold text-[var(--um-ink-secondary)]">
              {t("workspace.sync.confirm.ack_heading")}
            </legend>
            {checkboxFlags.map((flag) => (
              <label
                key={flag}
                className="flex items-start gap-2 text-[13px] text-[var(--um-ink)]"
              >
                <Checkbox
                  className="mt-0.5"
                  checked={checked[flag] === true}
                  onCheckedChange={(value) =>
                    setChecked((prev) => ({ ...prev, [flag]: value === true }))
                  }
                  data-testid={`sync-ack-${flag}`}
                />
                <span>{t(ACK_KEYS[flag])}</span>
              </label>
            ))}
            {required.has("retyped_count") && (
              <div className="grid gap-1.5">
                <Label
                  htmlFor="sync-confirm-typed-count"
                  className="text-[13px] font-medium"
                >
                  {t("workspace.sync.confirm.retyped_label")}
                </Label>
                <Input
                  id="sync-confirm-typed-count"
                  inputMode="numeric"
                  autoComplete="off"
                  value={typed}
                  onChange={(event) => setTyped(event.target.value)}
                  aria-invalid={typed !== "" && !typedOk}
                  aria-describedby="sync-confirm-typed-hint"
                  className="h-9 w-32"
                />
                <p
                  id="sync-confirm-typed-hint"
                  className="text-xs text-[var(--um-ink-muted)]"
                >
                  {typed !== "" && !typedOk
                    ? t("workspace.sync.confirm.retyped_mismatch")
                    : t("workspace.sync.confirm.retyped_hint")}
                </p>
              </div>
            )}
            {required.has("reauth") && (
              <div className="grid gap-1.5">
                <Label
                  htmlFor="sync-confirm-reauth"
                  className="text-[13px] font-medium"
                >
                  {t("workspace.sync.confirm.reauth_label")}
                </Label>
                <Input
                  id="sync-confirm-reauth"
                  type="password"
                  autoComplete="current-password"
                  value={password}
                  onChange={(event) => setPassword(event.target.value)}
                  className="h-9"
                />
              </div>
            )}
          </fieldset>
        )}

        {error && (
          <p
            role="alert"
            data-testid="sync-confirm-error"
            className="rounded-lg border border-[var(--um-danger-border)] bg-[var(--um-danger-fill-soft)] px-3 py-2 text-xs text-[var(--um-danger-text)]"
          >
            {error}
          </p>
        )}

        <DialogFooter className="gap-2 sm:gap-2">
          <Button
            type="button"
            variant="outline"
            disabled={submitting}
            onClick={onCancel}
            data-testid="sync-confirm-cancel"
          >
            {t("workspace.sync.confirm.cancel")}
          </Button>
          <Button
            type="button"
            disabled={!canSubmit}
            onClick={submit}
            onKeyDown={(event) => {
              // 回车不触发确认；空格 / 鼠标点击仍可。
              if (event.key === "Enter") event.preventDefault();
            }}
            data-testid="sync-confirm-submit"
          >
            {submitting
              ? t("workspace.sync.confirm.submitting")
              : t("workspace.sync.confirm.submit")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
