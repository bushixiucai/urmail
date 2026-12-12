import { useEffect, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import {
  AlertTriangle,
  ArrowLeft,
  Clock,
  RefreshCw,
  ShieldAlert,
  ShieldCheck,
} from "lucide-react";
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
import { EmptyState } from "@/components/ui/empty-state";
import { Skeleton } from "@/components/ui/skeleton";
import { toast } from "@/components/ui/toast";
import {
  vellumCard,
  vellumTag,
  vellumTagAmber,
} from "@/features/workspace/components/vellum";
import { WorkspacePageHeader } from "@/features/workspace/components/workspace-page-header";
import {
  getMailboxAddress,
  mailboxRequest,
} from "@/features/webmail/mailbox-api";
import { ApiRequestError, clearApiEtagCache } from "@/lib/api/client";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { workspaceKeys } from "@/lib/query/workspace-keys";
import { cn } from "@/lib/utils";
import {
  ARGS_MAX_CHARS,
  ARGS_PREVIEW_CHARS,
  displayName,
  formatArgs,
  formatCountdown,
  isDecidable,
  remainingMs,
  sourceKey,
} from "./mcp-confirmations-model";
import {
  MCP_CONFIRMATIONS_PATH,
  useMcpConfirmationsQuery,
  type McpConfirmation,
} from "./use-mcp-confirmations";

const POLL_INTERVAL_MS = 10_000;

const btnBase = "h-[34px] rounded-lg px-3 text-[13px] font-medium";
const btnSecondary = cn(
  btnBase,
  "border-[var(--um-border-strong)] bg-[var(--um-surface)] text-[var(--um-ink)] hover:bg-[var(--um-surface-subtle)]",
);

/** Re-render once per second so the expiry countdowns stay live. */
function useNow(intervalMs = 1000): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const id = window.setInterval(() => setNow(Date.now()), intervalMs);
    return () => window.clearInterval(id);
  }, [intervalMs]);
  return now;
}

/** Arguments block: sanitized, truncated, rendered strictly as text. */
function ArgsBlock({
  item,
  expanded,
  testId,
}: {
  item: McpConfirmation;
  expanded: boolean;
  testId: string;
}) {
  const { t } = useTranslation();
  const args = formatArgs(item, expanded ? ARGS_MAX_CHARS : ARGS_PREVIEW_CHARS);
  if (args.empty) {
    return (
      <p
        data-testid={testId}
        className="text-[13px] italic text-[var(--um-ink-muted)]"
      >
        {t("workspace.mcp_confirmations.args_empty", {
          defaultValue: "No arguments",
        })}
      </p>
    );
  }
  return (
    <div className="space-y-1">
      <pre
        data-testid={testId}
        className="max-h-64 overflow-auto whitespace-pre-wrap break-all rounded-lg bg-[var(--um-surface-muted)] p-3 font-mono text-xs text-[var(--um-ink)]"
      >
        {args.text}
      </pre>
      {args.truncated && (
        <p className="text-xs text-[var(--um-ink-muted)]">
          {t("workspace.mcp_confirmations.args_truncated", {
            count: args.total,
            defaultValue: "Truncated, {{count}} characters in total",
          })}
        </p>
      )}
    </div>
  );
}

function PendingCard({
  item,
  now,
  busy,
  onApprove,
  onDeny,
}: {
  item: McpConfirmation;
  now: number;
  busy: boolean;
  onApprove: (item: McpConfirmation) => void;
  onDeny: (item: McpConfirmation) => void;
}) {
  const { t } = useTranslation();
  const [expanded, setExpanded] = useState(false);
  const left = remainingMs(item, now);
  const expired = left <= 0;
  const decidable = isDecidable(item, now);
  const approved = item.status === "approved";
  const source = sourceKey(item.auth_type);
  const preview = formatArgs(item, ARGS_PREVIEW_CHARS);
  const id = item.confirm_id;

  return (
    <li
      data-testid={`mcp-confirmation-${id}`}
      className={cn(vellumCard, "space-y-3 p-4")}
    >
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div className="min-w-0 space-y-0.5">
          <h2 className="flex flex-wrap items-center gap-2 text-sm font-semibold text-[var(--um-ink)]">
            <span data-testid={`mcp-confirmation-app-${id}`}>
              {displayName(item.plugin_id)}
            </span>
            <span className="text-[var(--um-ink-muted)]" aria-hidden="true">
              ·
            </span>
            <span
              className="font-mono text-[13px]"
              data-testid={`mcp-confirmation-tool-${id}`}
            >
              {displayName(item.tool_id)}
            </span>
            <span className={cn(vellumTagAmber, "gap-1")}>
              <AlertTriangle className="h-3 w-3" aria-hidden="true" />
              {t("workspace.mcp_confirmations.risk_destructive", {
                defaultValue: "Destructive",
              })}
            </span>
          </h2>
          <p
            className="text-xs text-[var(--um-ink-muted)]"
            data-testid={`mcp-confirmation-source-${id}`}
          >
            {t("workspace.mcp_confirmations.requested_by", {
              source: t(source.key, { defaultValue: source.defaultValue }),
              defaultValue: "Requested by: {{source}}",
            })}
          </p>
        </div>
        <span
          className={cn(
            expired ? vellumTag : vellumTagAmber,
            "shrink-0 gap-1 tabular-nums",
          )}
          data-testid={`mcp-confirmation-countdown-${id}`}
        >
          <Clock className="h-3 w-3" aria-hidden="true" />
          {expired
            ? t("workspace.mcp_confirmations.expired", {
                defaultValue: "Expired",
              })
            : t("workspace.mcp_confirmations.expires_in", {
                time: formatCountdown(left),
                defaultValue: "Expires in {{time}}",
              })}
        </span>
      </div>

      <div className="space-y-1">
        <div className="text-xs font-medium text-[var(--um-ink-secondary)]">
          {t("workspace.mcp_confirmations.args_label", {
            defaultValue: "Arguments",
          })}
        </div>
        <ArgsBlock
          item={item}
          expanded={expanded}
          testId={`mcp-confirmation-args-${id}`}
        />
        {(preview.truncated || expanded) && (
          <button
            type="button"
            className="text-xs font-medium text-[var(--um-ink-secondary)] underline-offset-4 hover:text-[var(--um-ink)] hover:underline"
            onClick={() => setExpanded((v) => !v)}
            data-testid={`mcp-confirmation-toggle-${id}`}
          >
            {expanded
              ? t("workspace.mcp_confirmations.args_collapse", {
                  defaultValue: "Show less",
                })
              : t("workspace.mcp_confirmations.args_expand", {
                  defaultValue: "Show all arguments",
                })}
          </button>
        )}
      </div>

      {approved ? (
        <p
          className="flex items-center gap-1.5 border-t border-[var(--um-border)] pt-3 text-[13px] text-[var(--um-ink-secondary)]"
          data-testid={`mcp-confirmation-approved-${id}`}
        >
          <ShieldCheck className="h-4 w-4" aria-hidden="true" />
          {t("workspace.mcp_confirmations.approved_waiting", {
            defaultValue:
              "Approved. It runs once when the client retries within the time left; the client cannot change the arguments.",
          })}
        </p>
      ) : (
        <div className="flex flex-wrap items-center justify-between gap-2 border-t border-[var(--um-border)] pt-3">
          <p className="text-xs text-[var(--um-ink-muted)]">
            {expired
              ? t("workspace.mcp_confirmations.expired_hint", {
                  defaultValue:
                    "This request expired and can no longer be approved. It disappears after the next refresh.",
                })
              : t("workspace.mcp_confirmations.recognise_hint", {
                  defaultValue:
                    "Only approve actions you just asked your AI client to do.",
                })}
          </p>
          <div className="flex gap-2">
            <Button
              type="button"
              variant="outline"
              size="sm"
              className={btnSecondary}
              disabled={busy || !decidable}
              onClick={() => onDeny(item)}
              data-testid={`mcp-confirmation-deny-${id}`}
            >
              {t("workspace.mcp_confirmations.deny", { defaultValue: "Deny" })}
            </Button>
            <Button
              type="button"
              variant="destructive"
              size="sm"
              className={btnBase}
              disabled={busy || !decidable}
              onClick={() => onApprove(item)}
              data-testid={`mcp-confirmation-approve-${id}`}
            >
              {t("workspace.mcp_confirmations.approve", {
                defaultValue: "Approve…",
              })}
            </Button>
          </div>
        </div>
      )}
    </li>
  );
}

/** Second, explicit confirmation before a destructive call is released. */
function ApproveDialog({
  item,
  expired,
  busy,
  onCancel,
  onConfirm,
}: {
  item: McpConfirmation | null;
  expired: boolean;
  busy: boolean;
  onCancel: () => void;
  onConfirm: (item: McpConfirmation) => void;
}) {
  return (
    <Dialog open={Boolean(item)} onOpenChange={(o) => !o && onCancel()}>
      <DialogContent className="max-w-lg" data-testid="mcp-approve-dialog">
        {item && (
          <ApproveDialogBody
            // The acknowledgement must never carry over between requests.
            key={item.confirm_id}
            item={item}
            expired={expired}
            busy={busy}
            onCancel={onCancel}
            onConfirm={onConfirm}
          />
        )}
      </DialogContent>
    </Dialog>
  );
}

function ApproveDialogBody({
  item,
  expired,
  busy,
  onCancel,
  onConfirm,
}: {
  item: McpConfirmation;
  expired: boolean;
  busy: boolean;
  onCancel: () => void;
  onConfirm: (item: McpConfirmation) => void;
}) {
  const { t } = useTranslation();
  const [ack, setAck] = useState(false);
  const source = sourceKey(item.auth_type);
  const ackLabel = t("workspace.mcp_confirmations.approve_ack", {
    defaultValue:
      "I checked the app, tool and arguments, and I authorize this action myself",
  });
  return (
    <>
      <DialogHeader>
        <DialogTitle className="flex items-center gap-2">
          <ShieldAlert className="h-5 w-5" aria-hidden="true" />
          {t("workspace.mcp_confirmations.approve_title", {
            defaultValue: "Approve this destructive action?",
          })}
        </DialogTitle>
        <DialogDescription>
          {t("workspace.mcp_confirmations.approve_desc", {
            defaultValue:
              "Once approved, the MCP client can run exactly the action below once, within the time left. The action may delete or irreversibly change data and cannot be undone from urMail.",
          })}
        </DialogDescription>
      </DialogHeader>
      <div className="space-y-3">
        <div className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-1 text-[13px]">
          <span className="text-[var(--um-ink-muted)]">
            {t("workspace.mcp_confirmations.field_app", {
              defaultValue: "App",
            })}
          </span>
          <span data-testid="mcp-approve-app">
            {displayName(item.plugin_id)}
          </span>
          <span className="text-[var(--um-ink-muted)]">
            {t("workspace.mcp_confirmations.field_tool", {
              defaultValue: "Tool",
            })}
          </span>
          <span className="font-mono" data-testid="mcp-approve-tool">
            {displayName(item.tool_id)}
          </span>
          <span className="text-[var(--um-ink-muted)]">
            {t("workspace.mcp_confirmations.field_source", {
              defaultValue: "Requested by",
            })}
          </span>
          <span>{t(source.key, { defaultValue: source.defaultValue })}</span>
        </div>
        <ArgsBlock item={item} expanded testId="mcp-approve-args" />
        {expired ? (
          <p
            role="alert"
            className="text-[13px] text-[var(--um-danger-text)]"
            data-testid="mcp-approve-expired"
          >
            {t("workspace.mcp_confirmations.approve_expired", {
              defaultValue:
                "This request has expired and can no longer be approved.",
            })}
          </p>
        ) : (
          <label className="flex cursor-pointer items-start gap-2 text-[13px]">
            <Checkbox
              checked={ack}
              onCheckedChange={(v) => setAck(Boolean(v))}
              data-testid="mcp-approve-ack"
              aria-label={ackLabel}
            />
            <span>{ackLabel}</span>
          </label>
        )}
      </div>
      <DialogFooter>
        <Button
          type="button"
          variant="outline"
          onClick={onCancel}
          disabled={busy}
        >
          {t("action.cancel", { defaultValue: "Cancel" })}
        </Button>
        <Button
          type="button"
          variant="destructive"
          disabled={busy || expired || !ack}
          onClick={() => onConfirm(item)}
          data-testid="mcp-approve-confirm"
        >
          {t("workspace.mcp_confirmations.approve_confirm", {
            defaultValue: "Approve once",
          })}
        </Button>
      </DialogFooter>
    </>
  );
}

type Decision = "approve" | "deny";

export function McpConfirmationsPage() {
  const { t } = useTranslation();
  const errorMessage = useApiErrorMessage();
  const queryClient = useQueryClient();
  const now = useNow();
  const query = useMcpConfirmationsQuery({ refetchInterval: POLL_INTERVAL_MS });
  const [target, setTarget] = useState<McpConfirmation | null>(null);
  const items = query.data ?? [];
  const mailboxScope = (getMailboxAddress() || "").toLowerCase();

  const refresh = async () => {
    clearApiEtagCache();
    await queryClient.invalidateQueries({
      queryKey: workspaceKeys.mcpConfirmations(mailboxScope),
    });
  };

  const decide = useMutation({
    mutationFn: async ({
      item,
      decision,
    }: {
      item: McpConfirmation;
      decision: Decision;
    }) =>
      mailboxRequest<unknown>(
        `${MCP_CONFIRMATIONS_PATH}/${encodeURIComponent(item.confirm_id)}/${decision}`,
        { method: "POST" },
      ),
    onSuccess: async (_res, { decision }) => {
      setTarget(null);
      toast.success(
        decision === "approve"
          ? t("workspace.mcp_confirmations.approved_toast", {
              defaultValue:
                "Approved. The client can now run it once; ask it to retry.",
            })
          : t("workspace.mcp_confirmations.denied_toast", {
              defaultValue: "Denied. The action will not run.",
            }),
      );
      await refresh();
    },
    onError: async (err) => {
      setTarget(null);
      // 404 (gone) / 409 (already decided or expired): the list is stale.
      if (
        err instanceof ApiRequestError &&
        (err.status === 404 || err.status === 409)
      ) {
        toast.warning(
          t("workspace.mcp_confirmations.already_handled", {
            defaultValue:
              "This request was already handled or has expired. The list was refreshed.",
          }),
        );
        await refresh();
        return;
      }
      toast.error(errorMessage(err));
    },
  });

  const busy = decide.isPending;

  return (
    <div
      data-testid="workspace-mcp-confirmations-view"
      className="flex flex-1 flex-col overflow-auto"
    >
      <div className="mx-auto flex w-full max-w-[860px] flex-col gap-5 px-4 py-5 md:px-9 md:py-8">
        <WorkspacePageHeader
          title={t("workspace.mcp_confirmations.title", {
            defaultValue: "Pending MCP tool calls",
          })}
          subtitle={t("workspace.mcp_confirmations.desc", {
            defaultValue:
              "An external AI client asked an app to run a destructive action. Nothing runs until you approve it here.",
          })}
          className="px-0 pb-3 pt-0 md:px-0"
          borderless
          actions={
            <>
              <Button
                asChild
                variant="outline"
                size="sm"
                className={btnSecondary}
              >
                <Link to="/workspace/apps">
                  <ArrowLeft className="mr-1.5 h-4 w-4" />
                  {t("workspace.apps.back_to_apps", {
                    defaultValue: "Back to apps",
                  })}
                </Link>
              </Button>
              <Button
                type="button"
                variant="outline"
                size="sm"
                className={btnSecondary}
                disabled={query.isFetching}
                onClick={() => void refresh()}
                data-testid="mcp-confirmations-refresh"
              >
                <RefreshCw
                  className={cn(
                    "mr-1.5 h-4 w-4",
                    query.isFetching && "animate-spin",
                  )}
                />
                {t("workspace.apps.refresh", { defaultValue: "Refresh" })}
              </Button>
            </>
          }
        />

        {query.isLoading ? (
          <div data-testid="mcp-confirmations-loading" className="space-y-3">
            <Skeleton className="h-32 w-full rounded-xl" />
            <Skeleton className="h-32 w-full rounded-xl" />
          </div>
        ) : query.isError ? (
          <div
            role="alert"
            data-testid="mcp-confirmations-error"
            className={cn(vellumCard, "space-y-3 p-4")}
          >
            <p className="text-sm font-semibold text-[var(--um-danger-text)]">
              {t("workspace.mcp_confirmations.load_error", {
                defaultValue: "Could not load pending confirmations",
              })}
            </p>
            <p className="text-[13px] text-[var(--um-ink-secondary)]">
              {errorMessage(query.error)}
            </p>
            <Button
              type="button"
              variant="outline"
              size="sm"
              className={btnSecondary}
              onClick={() => void query.refetch()}
            >
              {t("workspace.apps.retry", { defaultValue: "Retry" })}
            </Button>
          </div>
        ) : items.length === 0 ? (
          <EmptyState
            icon={<ShieldCheck className="h-6 w-6" />}
            className="rounded-xl border-solid border-[var(--um-border)] bg-[var(--um-surface)] shadow-[var(--um-shadow-card)]"
            title={t("workspace.mcp_confirmations.empty_title", {
              defaultValue: "Nothing is waiting for you",
            })}
            description={t("workspace.mcp_confirmations.empty_desc", {
              defaultValue:
                "When an AI client asks an app to run a destructive action, the request shows up here for 10 minutes.",
            })}
          />
        ) : (
          <ul className="space-y-3" data-testid="mcp-confirmations-list">
            {items.map((item) => (
              <PendingCard
                key={item.confirm_id}
                item={item}
                now={now}
                busy={busy}
                onApprove={setTarget}
                onDeny={(it) => decide.mutate({ item: it, decision: "deny" })}
              />
            ))}
          </ul>
        )}
      </div>

      <ApproveDialog
        item={target}
        expired={target ? !isDecidable(target, now) : false}
        busy={busy}
        onCancel={() => !busy && setTarget(null)}
        onConfirm={(item) => decide.mutate({ item, decision: "approve" })}
      />
    </div>
  );
}
