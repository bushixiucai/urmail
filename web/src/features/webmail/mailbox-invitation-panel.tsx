import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import {
  AlertTriangle,
  Calendar,
  CheckCircle2,
  Clock,
  ExternalLink,
  MapPin,
  Repeat,
  ShieldCheck,
  User,
} from "lucide-react";
import { Button } from "@/components/ui/button";
import { ApiRequestError } from "@/lib/api/client";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import {
  getMailboxAddress,
  getMailboxToken,
  mailboxRequest,
} from "./mailbox-api";
import { workspaceKeys } from "@/lib/query/workspace-keys";
import { isSyncConfirmCancelled } from "@/features/workspace/sync/sync-confirm-flow";
import { rsvpPeopleEvent } from "./mailbox-people-api";

export type CalendarInvitationAction =
  | "accept"
  | "decline"
  | "tentative"
  | "apply_update"
  | "apply_cancel"
  | "apply_reply"
  | "copy_personal";

/** 邮件里的「接受 / 拒绝 / 待定」对应的 RSVP 应答。 */
const RSVP_PARTSTAT: Partial<
  Record<CalendarInvitationAction, "accepted" | "declined" | "tentative">
> = { accept: "accepted", decline: "declined", tentative: "tentative" };

/** 事件所在日历被可写链路覆盖时，邮件入口被服务端收敛（409）或要求确认（428）：改走带确认的 RSVP。 */
const SCHED_REDIRECT_CODES = new Set([
  "SYNC_SCHEDULING_MANAGED",
  "SYNC_CONFIRM_REQUIRED",
]);

export interface CalendarMailInvitation {
  source_digest: string;
  notification_status?: "none" | "sent" | "uncertain";
  verification: "verified" | "unverified";
  verification_reason: string;
  method: "PUBLISH" | "REQUEST" | "REPLY" | "CANCEL";
  uid: string;
  sequence: number;
  organizer: string;
  from: string;
  recipient: string;
  recurrence_id: string;
  event: {
    summary: string;
    description: string;
    location: string;
    starts_at: string;
    ends_at: string;
    timezone: string;
    all_day: boolean;
    rrule: string;
  } | null;
  linked_event: { id: number; version: number; response: string } | null;
  actions: CalendarInvitationAction[];
}

interface Props {
  folderEnc: string;
  uid: number;
  uidValidity: number;
  onCalendarChanged?: () => void;
}

const ACTION_LABEL_KEY: Record<CalendarInvitationAction, string> = {
  accept: "invitation.action.accept",
  decline: "invitation.action.decline",
  tentative: "invitation.action.tentative",
  apply_update: "invitation.action.apply_update",
  apply_cancel: "invitation.action.apply_cancel",
  apply_reply: "invitation.action.apply_reply",
  copy_personal: "invitation.action.copy_personal",
};

export function MailboxInvitationPanel(props: Props) {
  return (
    <InvitationPanelBody
      key={`${props.folderEnc}:${props.uidValidity}:${props.uid}`}
      {...props}
    />
  );
}

function InvitationPanelBody(props: Props) {
  const { t, i18n } = useTranslation();
  const cache = useQueryClient();
  const apiError = useApiErrorMessage();
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  const [completed, setCompleted] = useState("");
  const [lastAction, setLastAction] = useState<CalendarInvitationAction | null>(
    null,
  );

  const source = {
    folder_enc: props.folderEnc,
    uid: props.uid,
    uid_validity: props.uidValidity,
  };
  const sourceKey = `${props.folderEnc}:${props.uidValidity}:${props.uid}`;
  const key = ["mailbox-invitation", getMailboxToken(), sourceKey] as const;

  const invitation = useQuery({
    queryKey: key,
    queryFn: ({ signal }) =>
      mailboxRequest<CalendarMailInvitation>(
        `/api/v1/mailbox/calendars/invitations?${new URLSearchParams({
          folder_enc: props.folderEnc,
          uid: String(props.uid),
          uid_validity: String(props.uidValidity),
        })}`,
        { signal },
      ),
    enabled: props.uid > 0 && props.uidValidity > 0,
    retry: false,
  });

  const data = invitation.data;

  const apply = async (action: CalendarInvitationAction) => {
    if (!data || pending) return;
    setPending(true);
    setError("");
    try {
      let applied = false;
      try {
        const result = await mailboxRequest<{
          applied: boolean;
          notification_status: string;
          sent_copy?: string;
        }>("/api/v1/mailbox/calendars/invitations", {
          method: "POST",
          body: {
            source,
            source_digest: data.source_digest,
            action,
            expected_version: data.linked_event?.version ?? 0,
            confirmed: true,
          },
        });
        applied = result.applied;
      } catch (reason) {
        const partstat = RSVP_PARTSTAT[action];
        if (
          !(reason instanceof ApiRequestError) ||
          !SCHED_REDIRECT_CODES.has(reason.code ?? "") ||
          !partstat ||
          !data.linked_event
        ) {
          throw reason;
        }
        // 服务端强制确认：由全局确认对话框收集确认项，令牌随 RSVP 一起提交。
        await rsvpPeopleEvent(
          data.linked_event.id,
          partstat,
          data.linked_event.version,
        );
        applied = true;
      }
      if (!applied) throw new Error("REQUEST_FAILED");
      setCompleted(sourceKey);
      setLastAction(action);
      const mailboxScope = (getMailboxAddress() || "").toLowerCase();
      await Promise.all([
        cache.invalidateQueries({ queryKey: ["people-events"] }),
        cache.invalidateQueries({
          queryKey: workspaceKeys.events(mailboxScope),
        }),
        cache.invalidateQueries({ queryKey: key }),
      ]);
      props.onCalendarChanged?.();
    } catch (reason) {
      if (isSyncConfirmCancelled(reason)) return;
      if (
        reason instanceof ApiRequestError &&
        reason.code === "MAILBOX_SEND_UNCERTAIN"
      ) {
        setCompleted(sourceKey);
      }
      setError(apiError(reason));
    } finally {
      setPending(false);
    }
  };

  if (
    invitation.error instanceof ApiRequestError &&
    invitation.error.code === "CALENDAR_INVITATION_NOT_FOUND"
  ) {
    return null;
  }

  if (invitation.isError) {
    return (
      <p
        role="alert"
        className="rounded-lg border border-[var(--um-danger-border)] bg-[var(--um-danger-fill-soft)] px-3 py-2 text-sm text-[var(--um-danger-text)]"
      >
        {apiError(invitation.error)}
      </p>
    );
  }

  if (!data) return null;

  const formatDate = (value: string, allDay = false) => {
    const date = new Date(value);
    try {
      return new Intl.DateTimeFormat(i18n.language, {
        dateStyle: "medium",
        ...(allDay ? {} : { timeStyle: "short" as const }),
        timeZone: data.event?.timezone || "UTC",
      }).format(date);
    } catch {
      try {
        return new Intl.DateTimeFormat(i18n.language, {
          dateStyle: "medium",
          ...(allDay ? {} : { timeStyle: "short" as const }),
          timeZone: "UTC",
        }).format(date);
      } catch {
        return Number.isFinite(date.getTime()) ? date.toISOString() : value;
      }
    }
  };

  const isPrimaryAction = (action: CalendarInvitationAction) =>
    action === "accept" ||
    action === "apply_update" ||
    action === "apply_reply" ||
    action === "copy_personal";

  return (
    <section
      key={sourceKey}
      aria-label={t("invitation.title")}
      className="space-y-3 rounded-xl border border-[var(--um-border)] bg-[var(--um-surface)] p-4 text-sm text-[var(--um-ink)] shadow-[var(--um-shadow-card)]"
    >
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--um-border)] pb-2.5">
        <div className="flex items-center gap-2">
          <span className="flex h-7 w-7 items-center justify-center rounded-lg border border-[var(--um-border)] bg-[var(--um-surface-muted)] text-[var(--um-ai-accent-strong)]">
            <Calendar className="h-4 w-4" />
          </span>
          <h3 className="font-semibold text-[var(--um-ink)]">
            {t("invitation.title")}
          </h3>
          {data.verification === "verified" ? (
            <span className="inline-flex items-center gap-1 rounded-full border border-[var(--um-success-border)] bg-[var(--um-success-fill)] px-2 py-0.5 text-xs font-medium text-[var(--um-success-text)]">
              <ShieldCheck className="h-3 w-3 shrink-0" />
              <span>{t("invitation.verified")}</span>
            </span>
          ) : (
            <span className="inline-flex items-center gap-1 rounded-full border border-[var(--um-warning-border)] bg-[var(--um-warning-fill)] px-2 py-0.5 text-xs font-medium text-[var(--um-warning-text)]">
              <AlertTriangle className="h-3 w-3 shrink-0" />
              <span>{t("invitation.unverified")}</span>
            </span>
          )}
        </div>
        <Link
          className="inline-flex items-center gap-1 rounded-md border border-[var(--um-border)] bg-[var(--um-surface-muted)] px-2.5 py-1 text-xs font-medium text-[var(--um-ink)] transition-colors hover:bg-[var(--um-row-hover)]"
          to={
            data.linked_event?.id && data.event?.starts_at
              ? `/workspace/calendar?event=${data.linked_event.id}&date=${encodeURIComponent(data.event.starts_at.slice(0, 10))}`
              : "/workspace/calendar"
          }
        >
          <span>{t("webmail_next.app_calendar")}</span>
          <ExternalLink className="h-3 w-3 text-[var(--um-ink-secondary)]" />
        </Link>
      </div>

      {data.event && (
        <div className="space-y-1.5 rounded-lg border border-[var(--um-border)] bg-[var(--um-surface-muted)] p-3">
          <p className="break-words text-sm font-semibold text-[var(--um-ink)]">
            {data.event.summary}
          </p>
          <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-[var(--um-ink-secondary)]">
            <span className="inline-flex items-center gap-1.5">
              <Clock className="h-3.5 w-3.5 shrink-0 text-[var(--um-ai-accent-strong)]" />
              <span>
                {formatDate(data.event.starts_at, data.event.all_day)} –{" "}
                {formatDate(data.event.ends_at, data.event.all_day)} (
                {data.event.timezone})
              </span>
            </span>
            {data.event.location && (
              <span className="inline-flex items-center gap-1.5 break-words">
                <MapPin className="h-3.5 w-3.5 shrink-0 text-[var(--um-ink-secondary)]" />
                <span>{data.event.location}</span>
              </span>
            )}
            {data.organizer && (
              <span className="inline-flex items-center gap-1.5 break-words">
                <User className="h-3.5 w-3.5 shrink-0 text-[var(--um-ink-secondary)]" />
                <span>
                  {t("invitation.organizer", { address: data.organizer })}
                </span>
              </span>
            )}
          </div>
        </div>
      )}

      {!data.event && data.organizer && (
        <p className="break-words text-xs text-[var(--um-ink-secondary)]">
          {t("invitation.organizer", { address: data.organizer })}
        </p>
      )}

      {data.recurrence_id && (
        <p className="inline-flex items-center gap-1.5 text-xs text-[var(--um-ink-secondary)]">
          <Repeat className="h-3.5 w-3.5 shrink-0 text-[var(--um-ai-accent-strong)]" />
          <span>{t("invitation.single_occurrence")}</span>
        </p>
      )}

      {data.notification_status === "uncertain" && (
        <p
          role="alert"
          className="rounded-lg border border-[var(--um-warning-border)] bg-[var(--um-warning-fill)] px-3 py-2 text-xs text-[var(--um-warning-text)]"
        >
          {t("invitation.uncertain")}
        </p>
      )}

      {error && (
        <p
          role="alert"
          className="rounded-lg border border-[var(--um-danger-border)] bg-[var(--um-danger-fill-soft)] px-3 py-2 text-xs text-[var(--um-danger-text)]"
        >
          {error}
        </p>
      )}

      {completed === sourceKey && (
        <p
          role="status"
          className="inline-flex items-center gap-1.5 rounded-lg border border-[var(--um-success-border)] bg-[var(--um-success-fill)] px-3 py-1.5 text-xs font-medium text-[var(--um-success-text)]"
        >
          <CheckCircle2 className="h-3.5 w-3.5 shrink-0" />
          <span>
            {t(error ? "invitation.uncertain" : "invitation.applied")}
          </span>
        </p>
      )}

      {data.actions.length > 0 ? (
        <div className="flex flex-wrap items-center gap-2 pt-0.5">
          {data.actions.map((action) => {
            const primary = isPrimaryAction(action);
            const isSelected = completed === sourceKey && lastAction === action;
            return (
              <Button
                key={action}
                type="button"
                size="sm"
                variant={primary || isSelected ? "default" : "outline"}
                aria-pressed={isSelected || undefined}
                disabled={pending}
                onClick={() => void apply(action)}
                className={
                  isSelected
                    ? "h-8 rounded-lg border-transparent bg-[var(--um-ai-accent-strong)] px-3 text-xs font-medium text-white hover:opacity-90"
                    : primary
                      ? "h-8 rounded-lg border-transparent bg-[var(--um-cta)] px-3 text-xs font-medium text-[var(--um-cta-foreground)] hover:bg-[var(--um-cta-hover)]"
                      : "h-8 rounded-lg border-[var(--um-border)] bg-[var(--um-surface-muted)] px-3 text-xs font-medium text-[var(--um-ink)] hover:bg-[var(--um-row-hover)]"
                }
              >
                {t(ACTION_LABEL_KEY[action])}
              </Button>
            );
          })}
        </div>
      ) : (
        completed !== sourceKey &&
        data.notification_status !== "uncertain" && (
          <p className="text-xs text-[var(--um-ink-secondary)]">
            {t("invitation.no_action")}
          </p>
        )
      )}
    </section>
  );
}
