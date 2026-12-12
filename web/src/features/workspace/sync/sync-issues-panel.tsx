import { formatH23DateTime } from "@/lib/format-h23";
import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { EmptyState } from "@/components/ui/empty-state";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { getMailboxAddress } from "@/features/webmail/mailbox-api";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { cn } from "@/lib/utils";
import { CheckCircle2 } from "lucide-react";
import { davSourcesKey, type DAVSource } from "../dav-sources";
import {
  actOnSyncIssue,
  keepUpstreamOutbox,
  listSyncIssues,
  releaseUserReviewOutbox,
  resendNotification,
  syncIssuesKey,
} from "./sync-api";
import { SyncConfirmProvider } from "./sync-confirm-provider";
import {
  isSyncConfirmCancelled,
  runWithSyncConfirm,
} from "./sync-confirm-flow";
import { conflictReasonKey, safeText, syncReasonKey } from "./sync-labels";
import type { SyncIssue, SyncIssueAction, SyncIssueKind } from "./sync-types";

const TABS: SyncIssueKind[] = ["failed", "conflict", "held"];
const TAB_KEYS: Record<SyncIssueKind, string> = {
  failed: "workspace.sync.issues.tab_failed",
  conflict: "workspace.sync.issues.tab_conflict",
  held: "workspace.sync.issues.tab_held",
};
const EMPTY_KEYS: Record<SyncIssueKind, string> = {
  failed: "workspace.sync.issues.empty_failed",
  conflict: "workspace.sync.issues.empty_conflict",
  held: "workspace.sync.issues.empty_held",
};
const LOSER_KEYS = {
  local: "workspace.sync.issues.loser_local",
  remote: "workspace.sync.issues.loser_remote",
} as const;

/** 冲突快照里允许展示的字段（规范化模型，不含原文）。其余字段不渲染。 */
const SNAPSHOT_FIELDS: Array<[string, string]> = [
  ["summary", "workspace.sync.field.summary"],
  ["starts_at", "workspace.sync.field.starts_at"],
  ["ends_at", "workspace.sync.field.ends_at"],
  ["location", "workspace.sync.field.location"],
  ["display_name", "workspace.sync.field.display_name"],
];

type RowIssue = SyncIssue & {
  loser?: "local" | "remote";
  snapshot?: Record<string, unknown>;
  /** client 模式调度通知失败时由后端给出，用于「重新发送」。 */
  ledger_id?: number;
  notify_mode?: "server" | "client" | "none";
};

function daysLeft(expiresAt: string | undefined): number | null {
  if (!expiresAt) return null;
  const ms = Date.parse(expiresAt) - Date.now();
  if (!Number.isFinite(ms)) return null;
  return Math.max(0, Math.ceil(ms / 86_400_000));
}

function parseOutboxIssueId(issueId: string): number | null {
  if (!issueId.startsWith("o")) return null;
  const n = Number(issueId.slice(1));
  return Number.isInteger(n) && n > 0 ? n : null;
}

function IssueRow({
  issue,
  sourceName,
  busy,
  onAction,
  onConfirmHeld,
  onUserReview,
  onResend,
}: {
  issue: RowIssue;
  sourceName: string;
  busy: boolean;
  onAction: (issue: RowIssue, action: SyncIssueAction) => void;
  onConfirmHeld: (issue: RowIssue) => void;
  onUserReview: (outboxId: number, mode: "release" | "keep-upstream") => void;
  onResend: (issue: RowIssue) => void;
}) {
  const { t } = useTranslation();
  const [discarding, setDiscarding] = useState(false);
  const left = daysLeft(issue.expires_at);
  const reasonKey =
    issue.kind === "conflict"
      ? conflictReasonKey(issue.reason)
      : syncReasonKey(issue.reason);
  const snapshotLines = SNAPSHOT_FIELDS.flatMap(([field, labelKey]) => {
    const value = issue.snapshot?.[field];
    return typeof value === "string" && value
      ? [{ field, labelKey, value: safeText(value, 160) }]
      : [];
  });
  return (
    <li className="space-y-2 px-4 py-3" data-testid={`sync-issue-${issue.id}`}>
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div className="min-w-0 space-y-0.5">
          <p className="truncate text-[13px] font-semibold text-[var(--um-ink)]">
            {/* 条目标题来自用户 / 来源内容：按文本渲染。 */}
            {safeText(issue.title, 160) || t("workspace.sync.issues.untitled")}
          </p>
          <p className="text-xs text-[var(--um-ink-secondary)]">
            {t(reasonKey)}
          </p>
          <p className="text-xs text-[var(--um-ink-muted)]">
            {safeText(sourceName, 80)}
            {" · "}
            {formatH23DateTime(issue.detected_at)}
            {left !== null &&
              " · " + t("workspace.sync.issues.days_left", { count: left })}
          </p>
          {issue.kind === "conflict" && issue.loser && (
            <p className="text-xs font-medium text-[var(--um-warning-text)]">
              {t(LOSER_KEYS[issue.loser])}
            </p>
          )}
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {issue.kind === "failed" && (
            <>
              <Button
                type="button"
                size="sm"
                variant="outline"
                disabled={busy}
                onClick={() => onAction(issue, "retry")}
              >
                {t("workspace.sync.issues.retry")}
              </Button>
              {issue.ledger_id && issue.notify_mode === "client" && (
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  disabled={busy}
                  onClick={() => onResend(issue)}
                >
                  {t("workspace.sync.issues.resend")}
                </Button>
              )}
              <Button
                type="button"
                size="sm"
                variant="ghost"
                disabled={busy}
                onClick={() => onAction(issue, "dismiss")}
              >
                {t("workspace.sync.issues.keep_local")}
              </Button>
              {discarding ? (
                <>
                  <Button
                    type="button"
                    size="sm"
                    variant="destructive"
                    disabled={busy}
                    onClick={() => {
                      setDiscarding(false);
                      onAction(issue, "discard");
                    }}
                  >
                    {t("workspace.sync.issues.discard_confirm")}
                  </Button>
                  <Button
                    type="button"
                    size="sm"
                    variant="ghost"
                    onClick={() => setDiscarding(false)}
                  >
                    {t("workspace.sync.issues.cancel")}
                  </Button>
                </>
              ) : (
                <Button
                  type="button"
                  size="sm"
                  variant="ghost"
                  disabled={busy}
                  onClick={() => setDiscarding(true)}
                >
                  {t("workspace.sync.issues.discard")}
                </Button>
              )}
            </>
          )}
          {issue.kind === "conflict" && (
            <>
              <Button
                type="button"
                size="sm"
                variant="outline"
                disabled={busy}
                onClick={() => onAction(issue, "restore")}
              >
                {t("workspace.sync.issues.restore")}
              </Button>
              <Button
                type="button"
                size="sm"
                variant="ghost"
                disabled={busy}
                onClick={() => onAction(issue, "dismiss")}
              >
                {t("workspace.sync.issues.dismiss")}
              </Button>
            </>
          )}
          {issue.kind === "held" &&
            (() => {
              const outboxId = parseOutboxIssueId(issue.id);
              if (issue.reason === "USER_REVIEW" && outboxId !== null) {
                return (
                  <>
                    <Button
                      type="button"
                      size="sm"
                      variant="destructive"
                      disabled={busy}
                      onClick={() => onUserReview(outboxId, "release")}
                    >
                      {t("workspace.sync.issues.release_user_review")}
                    </Button>
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      disabled={busy}
                      onClick={() => onUserReview(outboxId, "keep-upstream")}
                    >
                      {t("workspace.sync.issues.keep_upstream")}
                    </Button>
                  </>
                );
              }
              return (
                <>
                  <Button
                    type="button"
                    size="sm"
                    variant="destructive"
                    disabled={busy}
                    onClick={() => onConfirmHeld(issue)}
                  >
                    {t("workspace.sync.issues.confirm_delete")}
                  </Button>
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    disabled={busy}
                    onClick={() => onAction(issue, "dismiss")}
                  >
                    {t("workspace.sync.issues.abandon_restore")}
                  </Button>
                </>
              );
            })()}
        </div>
      </div>
      {issue.kind === "conflict" && snapshotLines.length > 0 && (
        <dl
          className="grid gap-x-3 gap-y-0.5 rounded-lg bg-[var(--um-surface-muted)] p-2 text-xs sm:grid-cols-[auto_1fr]"
          aria-label={t("workspace.sync.issues.snapshot_aria")}
        >
          {snapshotLines.map((line) => (
            <div key={line.field} className="contents">
              <dt className="text-[var(--um-ink-muted)]">{t(line.labelKey)}</dt>
              <dd className="break-all text-[var(--um-ink)]">{line.value}</dd>
            </div>
          ))}
        </dl>
      )}
    </li>
  );
}

function HeldConfirmDialog({
  issue,
  busy,
  error,
  onCancel,
  onConfirm,
}: {
  issue: RowIssue | null;
  busy: boolean;
  error: string | null;
  onCancel: () => void;
  onConfirm: (password: string) => void;
}) {
  const { t } = useTranslation();
  const [password, setPassword] = useState("");
  return (
    <Dialog
      open={issue !== null}
      onOpenChange={(next) => {
        if (!next && !busy) {
          setPassword("");
          onCancel();
        }
      }}
    >
      <DialogContent className="max-w-md" data-testid="sync-held-dialog">
        <DialogHeader>
          <DialogTitle>{t("workspace.sync.issues.held_title")}</DialogTitle>
          <DialogDescription>
            {t("workspace.sync.issues.held_description")}
          </DialogDescription>
        </DialogHeader>
        <div className="grid gap-1.5">
          <Label htmlFor="sync-held-password" className="text-[13px]">
            {t("workspace.sync.issues.held_password")}
          </Label>
          <Input
            id="sync-held-password"
            type="password"
            autoComplete="current-password"
            value={password}
            onChange={(event) => setPassword(event.target.value)}
          />
        </div>
        {error && (
          <p role="alert" className="text-xs text-[var(--um-danger-text)]">
            {error}
          </p>
        )}
        <DialogFooter className="gap-2 sm:gap-2">
          <Button
            type="button"
            variant="outline"
            disabled={busy}
            onClick={() => {
              setPassword("");
              onCancel();
            }}
          >
            {t("workspace.sync.issues.cancel")}
          </Button>
          <Button
            type="button"
            variant="destructive"
            disabled={busy}
            onClick={() => {
              const value = password;
              setPassword("");
              onConfirm(value);
            }}
          >
            {t("workspace.sync.issues.confirm_delete")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function SyncIssuesPanelInner({ sources }: { sources: DAVSource[] }) {
  const { t } = useTranslation();
  const apiError = useApiErrorMessage();
  const queryClient = useQueryClient();
  const scope = (getMailboxAddress() ?? "").toLowerCase();
  const [tab, setTab] = useState<SyncIssueKind>("failed");
  const [heldTarget, setHeldTarget] = useState<RowIssue | null>(null);
  const [error, setError] = useState<string | null>(null);

  const issues = useQuery({
    queryKey: syncIssuesKey(scope, tab),
    queryFn: ({ signal }) => listSyncIssues(tab, { signal }),
    enabled: Boolean(scope),
  });
  const names = new Map(sources.map((s) => [s.id, s.name]));
  const countFor = (kind: SyncIssueKind): number =>
    sources.reduce((sum, s) => {
      const c = s.sync?.counts;
      if (!c) return sum;
      return (
        sum +
        (kind === "failed"
          ? (c.failed ?? 0)
          : kind === "conflict"
            ? (c.conflicts ?? 0)
            : (c.held ?? 0))
      );
    }, 0);

  const refresh = () => {
    void queryClient.invalidateQueries({ queryKey: ["workspace-sync-issues"] });
    void queryClient.invalidateQueries({ queryKey: davSourcesKey() });
  };

  const act = useMutation({
    mutationFn: (vars: {
      issue: RowIssue;
      action: SyncIssueAction;
      password?: string;
    }) =>
      actOnSyncIssue(
        vars.issue.id,
        vars.action,
        vars.password ? { reauth_password: vars.password } : undefined,
      ),
    onSuccess: () => {
      setError(null);
      setHeldTarget(null);
    },
    onError: (err) => setError(apiError(err)),
    onSettled: refresh,
  });

  const userReviewAct = useMutation<
    unknown,
    unknown,
    { outboxId: number; mode: "release" | "keep-upstream" }
  >({
    mutationFn: ({ outboxId, mode }) =>
      mode === "release"
        ? releaseUserReviewOutbox(outboxId)
        : keepUpstreamOutbox(outboxId),
    onSuccess: () => {
      setError(null);
      refresh();
    },
    onError: (err) => setError(apiError(err)),
  });

  const resend = async (issue: RowIssue) => {
    if (!issue.ledger_id || !issue.local_id) return;
    const ledgerId = issue.ledger_id;
    try {
      await runWithSyncConfirm({
        mode: "preview",
        preview: {
          kind: "event",
          id: issue.local_id,
          body: { op: "resend", ledger_id: ledgerId },
        },
        apply: (grant) =>
          grant
            ? resendNotification(ledgerId, grant)
            : Promise.reject(new Error("confirmation token required")),
      });
      setError(null);
      refresh();
    } catch (err) {
      if (!isSyncConfirmCancelled(err)) setError(apiError(err));
    }
  };

  const items = (issues.data?.items ?? []) as RowIssue[];

  return (
    <section
      className="space-y-3 rounded-xl border border-[var(--um-border)] bg-[var(--um-surface)] p-5 shadow-[var(--um-shadow-card)]"
      data-testid="sync-issues-panel"
      aria-labelledby="sync-issues-heading"
    >
      <div className="space-y-1">
        <h2
          id="sync-issues-heading"
          className="text-sm font-semibold text-[var(--um-ink)]"
        >
          {t("workspace.sync.issues.title")}
        </h2>
        <p className="text-xs text-[var(--um-ink-muted)]">
          {t("workspace.sync.issues.description")}
        </p>
      </div>
      <div
        role="tablist"
        aria-label={t("workspace.sync.issues.tabs_aria")}
        className="flex flex-wrap gap-1 border-b border-[var(--um-border)]"
      >
        {TABS.map((kind) => {
          const count = countFor(kind);
          return (
            <button
              key={kind}
              type="button"
              role="tab"
              id={`sync-issues-tab-${kind}`}
              aria-selected={tab === kind}
              aria-controls="sync-issues-tabpanel"
              tabIndex={tab === kind ? 0 : -1}
              onClick={() => {
                setTab(kind);
                setError(null);
              }}
              className={cn(
                "-mb-px border-b-2 px-3 py-2 text-[13px] transition-colors",
                tab === kind
                  ? "border-[var(--um-ink)] font-semibold text-[var(--um-ink)]"
                  : "border-transparent text-[var(--um-ink-secondary)] hover:text-[var(--um-ink)]",
              )}
            >
              {t(TAB_KEYS[kind])}
              {count > 0 && (
                <span className="ml-1.5 rounded-full bg-[var(--um-surface-muted)] px-1.5 text-[11px] tabular-nums">
                  {count}
                </span>
              )}
            </button>
          );
        })}
      </div>
      <div
        role="tabpanel"
        id="sync-issues-tabpanel"
        aria-labelledby={`sync-issues-tab-${tab}`}
      >
        {issues.isPending && (
          <p role="status" className="text-xs text-[var(--um-ink-muted)]">
            {t("workspace.sync.issues.loading")}
          </p>
        )}
        {issues.isError && (
          <p role="alert" className="text-xs text-[var(--um-danger-text)]">
            {apiError(issues.error)}
          </p>
        )}
        {!issues.isPending && !issues.isError && items.length === 0 && (
          <EmptyState
            icon={<CheckCircle2 className="h-5 w-5" />}
            title={t(EMPTY_KEYS[tab])}
            description={t("workspace.sync.issues.empty_description")}
          />
        )}
        {items.length > 0 && (
          <ul className="divide-y divide-[var(--um-border)] overflow-hidden rounded-lg border border-[var(--um-border)]">
            {items.map((issue) => (
              <IssueRow
                key={issue.id}
                issue={issue}
                sourceName={names.get(issue.source_id) ?? ""}
                busy={act.isPending || userReviewAct.isPending}
                onAction={(row, action) => act.mutate({ issue: row, action })}
                onConfirmHeld={setHeldTarget}
                onUserReview={(outboxId, mode) =>
                  userReviewAct.mutate({ outboxId, mode })
                }
                onResend={(row) => void resend(row)}
              />
            ))}
          </ul>
        )}
      </div>
      {error && !heldTarget && (
        <p
          role="alert"
          className="rounded-lg border border-[var(--um-danger-border)] bg-[var(--um-danger-fill-soft)] px-3 py-2 text-xs text-[var(--um-danger-text)]"
        >
          {error}
        </p>
      )}
      <HeldConfirmDialog
        issue={heldTarget}
        busy={act.isPending}
        error={heldTarget ? error : null}
        onCancel={() => {
          setHeldTarget(null);
          setError(null);
        }}
        onConfirm={(password) => {
          if (heldTarget) {
            act.mutate({
              issue: heldTarget,
              action: "confirm",
              ...(password ? { password } : {}),
            });
          }
        }}
      />
    </section>
  );
}

/** 同步问题：失败 / 冲突版本 / 待确认删除三个标签（设计 §17.1）。 */
export function SyncIssuesPanel({ sources }: { sources: DAVSource[] }) {
  return (
    <SyncConfirmProvider>
      <SyncIssuesPanelInner sources={sources} />
    </SyncConfirmProvider>
  );
}
