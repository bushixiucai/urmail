import { useState } from "react";
import { useTranslation } from "react-i18next";
import {
  Calendar,
  Check,
  Clock,
  Copy,
  ExternalLink,
  MapPin,
  Pencil,
  Repeat,
  Trash2,
  Users,
  Video,
} from "lucide-react";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { getMailboxAddress } from "@/features/webmail/mailbox-api";
import { WorkspaceUIActions } from "@/features/workspace/ui-actions";
import type { MailboxCalendar } from "@/features/webmail/mailbox-people-api";
import {
  type CalendarOccurrence,
  extractMeetingUrl,
  formatInclusiveAllDayRange,
} from "./calendar-utils";
import {
  calDialogContent,
  calDialogFooter,
  calDialogHeader,
  calDialogTitle,
  calPrimaryBtn,
  calSecondaryBtn,
} from "./calendar-styles";

import {
  eventClassKey,
  lockReasonKey,
} from "@/features/workspace/sync/sync-labels";

interface CalendarEventPreviewProps {
  occurrence: CalendarOccurrence | null;
  calendarsById: Map<number, MailboxCalendar>;
  busy?: boolean;
  readOnly?: boolean;
  onClose: () => void;
  onEdit: (occ: CalendarOccurrence) => void;
  onDelete: (occ: CalendarOccurrence) => void;
  onQuickRsvp?: (
    occ: CalendarOccurrence,
    partstat: "accepted" | "tentative" | "declined",
  ) => Promise<void> | void;
}

const RSVP_LABEL_KEY: Record<string, string> = {
  accepted: "page.webmail.invitation_status_accepted",
  tentative: "page.webmail.invitation_status_tentative",
  declined: "page.webmail.invitation_status_declined",
  "needs-action": "page.webmail.invitation_status_needs-action",
};

export function CalendarEventPreview({
  occurrence,
  calendarsById,
  busy = false,
  readOnly: readOnlyProp = false,
  onClose,
  onEdit,
  onDelete,
  onQuickRsvp,
}: CalendarEventPreviewProps) {
  const { t, i18n } = useTranslation();
  const [copiedUrl, setCopiedUrl] = useState(false);

  if (!occurrence) return null;

  // M5：可写来源中被服务端锁定的日程（委派 / 资源参会人 / 参会人过多 / 他人组织等）只读，并说明原因。
  const lockReason = occurrence.event.sync?.lock_reason || undefined;
  const classKey = eventClassKey(occurrence.event.sync?.class);
  // writable=false 是服务端对「当前不能编辑」的总判断（锁定 / 链路方向不可写）；缺省（旧后端）按可编辑处理。
  const readOnly =
    readOnlyProp ||
    Boolean(lockReason) ||
    occurrence.event.sync?.writable === false;

  const calendarName = calendarsById.get(occurrence.calendarId)?.name;
  const meetingUrl = extractMeetingUrl(
    occurrence.location,
    occurrence.description,
  );
  const attendees = occurrence.event.attendees ?? [];
  const currentEmail = (getMailboxAddress() || "").toLowerCase();
  const currentAttendee = currentEmail
    ? attendees.find((att) => att.email.toLowerCase() === currentEmail)
    : undefined;
  const currentPartstat = currentAttendee?.partstat;
  const slotContext = {
    event_uid: occurrence.event.uid,
    calendar_id: occurrence.calendarId,
    starts_at: occurrence.startsAt,
    ends_at: occurrence.endsAt,
  };

  const formatTimeRange = () => {
    if (occurrence.allDay) {
      return `${formatInclusiveAllDayRange(
        occurrence.startsAt,
        occurrence.endsAt,
        i18n.language,
        occurrence.event.timezone || "UTC",
      )} · ${t("people.all_day")}`;
    }
    try {
      const start = new Date(occurrence.startMs);
      const end = new Date(occurrence.endMs);
      const dateStr = new Intl.DateTimeFormat(i18n.language, {
        weekday: "short",
        month: "short",
        day: "numeric",
        year: "numeric",
      }).format(start);
      const timeFmt = new Intl.DateTimeFormat(i18n.language, {
        hour: "2-digit",
        minute: "2-digit",
        hour12: false,
      });
      return `${dateStr}, ${timeFmt.format(start)} – ${timeFmt.format(end)}`;
    } catch {
      return `${occurrence.startsAt} – ${occurrence.endsAt}`;
    }
  };

  const handleCopyUrl = async () => {
    if (!meetingUrl) return;
    try {
      await navigator.clipboard?.writeText(meetingUrl);
      setCopiedUrl(true);
      window.setTimeout(() => setCopiedUrl(false), 1800);
    } catch {
      // Clipboard unavailable in test/restricted context
    }
  };

  return (
    <Dialog
      open={Boolean(occurrence)}
      onOpenChange={(next) => {
        if (!next) onClose();
      }}
    >
      <DialogContent
        data-testid="calendar-event-preview"
        className={`sm:max-w-md ${calDialogContent}`}
      >
        <DialogHeader className={`space-y-1.5 ${calDialogHeader}`}>
          <div className="flex flex-wrap items-center gap-2 pr-6">
            <span
              aria-hidden="true"
              className="h-4 w-0.5 shrink-0 rounded-full"
              style={{ backgroundColor: occurrence.color }}
            />
            {calendarName && (
              <span className="inline-flex items-center rounded-md bg-[var(--um-surface-muted)] px-1.5 py-0.5 text-[11px] text-[var(--um-ink-secondary)]">
                <Calendar className="mr-1 h-3 w-3" />
                {calendarName}
              </span>
            )}
            {occurrence.isRecurring && (
              <span className="inline-flex items-center rounded-md bg-[var(--um-surface-muted)] px-1.5 py-0.5 text-[11px] text-[var(--um-ink-secondary)]">
                <Repeat className="mr-1 h-3 w-3" />
                {t("people.repeat")}
              </span>
            )}
          </div>
          <DialogTitle
            className={`break-words text-[17px] leading-snug ${calDialogTitle}`}
          >
            {occurrence.summary}
          </DialogTitle>
        </DialogHeader>

        <div className="space-y-3 px-5 py-4 text-[13px] text-[var(--um-ink)]">
          {/* Date & Time */}
          <div className="flex items-start gap-2 text-[var(--um-ink-secondary)]">
            <Clock className="mt-0.5 h-3.5 w-3.5 shrink-0 text-[var(--um-ink-muted)]" />
            <span>{formatTimeRange()}</span>
          </div>

          {/* Location */}
          {occurrence.location && (
            <div className="flex items-start gap-2 text-[var(--um-ink-secondary)]">
              <MapPin className="mt-0.5 h-3.5 w-3.5 shrink-0 text-[var(--um-ink-muted)]" />
              <span className="break-words">{occurrence.location}</span>
            </div>
          )}

          {/* Meeting URL */}
          {meetingUrl && (
            <div className="flex items-center justify-between gap-2 rounded-lg bg-[var(--um-surface-muted)] px-2.5 py-2">
              <a
                href={meetingUrl}
                target="_blank"
                rel="noopener noreferrer"
                className="inline-flex min-w-0 flex-1 items-center gap-1.5 font-medium text-[var(--um-ink)] underline-offset-4 hover:underline"
              >
                <Video className="h-3.5 w-3.5 shrink-0" />
                <span className="truncate">{meetingUrl}</span>
                <ExternalLink className="h-3 w-3 shrink-0" />
              </a>
              <Button
                type="button"
                size="sm"
                variant="ghost"
                data-testid="btn-preview-copy-url"
                aria-label={t("webmail_next.calendar_copy_url")}
                onClick={() => void handleCopyUrl()}
                className="h-6 px-2 text-[11px] text-[var(--um-ink-secondary)] hover:bg-[var(--um-row-hover)]"
              >
                {copiedUrl ? (
                  <Check className="h-3 w-3 text-[var(--um-success-text)]" />
                ) : (
                  <Copy className="h-3 w-3" />
                )}
              </Button>
            </div>
          )}

          {/* Description */}
          {occurrence.description && (
            <p className="max-h-24 overflow-y-auto whitespace-pre-wrap break-words border-t border-[var(--um-border)] pt-3 text-[var(--um-ink-secondary)]">
              {occurrence.description}
            </p>
          )}

          {/* Attendees + Quick RSVP */}
          {attendees.length > 0 && (
            <div className="space-y-2 border-t border-[var(--um-border)] pt-3">
              <div className="flex items-center gap-1.5 text-[11px] font-medium text-[var(--um-ink-secondary)]">
                <Users className="h-3 w-3" />
                <span>
                  {t("page.webmail.invitation_attendees")} ({attendees.length})
                </span>
              </div>
              <div className="flex flex-wrap gap-1.5">
                {attendees.map((att) => {
                  const statusKey =
                    RSVP_LABEL_KEY[att.partstat] ??
                    RSVP_LABEL_KEY["needs-action"];
                  return (
                    <span
                      key={att.email}
                      className="inline-flex items-center rounded-md bg-[var(--um-surface-muted)] px-1.5 py-0.5 text-[11px] text-[var(--um-ink)]"
                    >
                      <span>{att.email}</span>
                      <span className="ml-1 text-[var(--um-ink-muted)]">
                        · {t(statusKey)}
                      </span>
                    </span>
                  );
                })}
              </div>

              {!readOnly && onQuickRsvp && (
                <div className="flex flex-wrap items-center gap-1.5 pt-1">
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    aria-pressed={currentPartstat === "accepted"}
                    disabled={busy}
                    onClick={() => void onQuickRsvp(occurrence, "accepted")}
                    className={`h-7 rounded-full px-3 text-[11px] shadow-none ${
                      currentPartstat === "accepted"
                        ? "border-[var(--um-cta)] bg-[var(--um-cta)] text-[var(--um-cta-foreground)] hover:bg-[var(--um-cta-hover)] hover:text-[var(--um-cta-foreground)]"
                        : "border-[var(--um-border-strong)] bg-[var(--um-surface)] text-[var(--um-ink)] hover:bg-[var(--um-surface-muted)]"
                    }`}
                  >
                    {t("invitation.action.accept")}
                  </Button>
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    aria-pressed={currentPartstat === "tentative"}
                    disabled={busy}
                    onClick={() => void onQuickRsvp(occurrence, "tentative")}
                    className={`h-7 rounded-full px-3 text-[11px] shadow-none ${
                      currentPartstat === "tentative"
                        ? "border-[var(--um-cta)] bg-[var(--um-cta)] text-[var(--um-cta-foreground)] hover:bg-[var(--um-cta-hover)] hover:text-[var(--um-cta-foreground)]"
                        : "border-[var(--um-border-strong)] bg-[var(--um-surface)] text-[var(--um-ink)] hover:bg-[var(--um-surface-muted)]"
                    }`}
                  >
                    {t("invitation.action.tentative")}
                  </Button>
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    aria-pressed={currentPartstat === "declined"}
                    disabled={busy}
                    onClick={() => void onQuickRsvp(occurrence, "declined")}
                    className={`h-7 rounded-full px-3 text-[11px] shadow-none ${
                      currentPartstat === "declined"
                        ? "border-[var(--um-cta)] bg-[var(--um-cta)] text-[var(--um-cta-foreground)] hover:bg-[var(--um-cta-hover)] hover:text-[var(--um-cta-foreground)]"
                        : "border-[var(--um-border-strong)] bg-[var(--um-surface)] text-[var(--um-ink)] hover:bg-[var(--um-surface-muted)]"
                    }`}
                  >
                    {t("invitation.action.decline")}
                  </Button>
                </div>
              )}
            </div>
          )}

          <WorkspaceUIActions
            point="calendar.event.detail"
            display="panel"
            context={slotContext}
          />
        </div>

        <DialogFooter
          className={`flex flex-wrap items-center justify-between gap-2 sm:justify-between sm:space-x-0 ${calDialogFooter}`}
        >
          <div className="flex flex-wrap items-center gap-2">
            <WorkspaceUIActions
              point="calendar.event.actions"
              context={slotContext}
              buttonClassName="h-8 rounded-lg text-xs"
            />
            {readOnly && (
              <p
                data-testid="calendar-preview-readonly"
                className="text-xs text-[var(--um-ink-muted)]"
              >
                {lockReason
                  ? t("workspace.sync.locked_hint", {
                      reason: t(lockReasonKey(lockReason)),
                    })
                  : t("workspace.dav.read_only")}
              </p>
            )}
            {classKey && !readOnly && (
              <p className="text-xs text-[var(--um-ink-muted)]">
                {t(classKey)}
              </p>
            )}
            {!readOnly && (
              <Button
                type="button"
                size="sm"
                variant="outline"
                data-testid="btn-preview-delete"
                disabled={busy}
                onClick={() => {
                  onClose();
                  onDelete(occurrence);
                }}
                className="h-8 rounded-lg border-[var(--um-danger-border)] bg-[var(--um-surface)] text-xs text-[var(--um-danger-text)] shadow-none hover:bg-[var(--um-danger-fill-soft)] hover:text-[var(--um-danger-text)]"
              >
                <Trash2 className="mr-1.5 h-3.5 w-3.5" />
                {t("action.delete")}
              </Button>
            )}
          </div>
          <div className="flex items-center gap-2">
            <Button
              type="button"
              size="sm"
              variant="outline"
              onClick={onClose}
              className={calSecondaryBtn}
            >
              {t("action.close")}
            </Button>
            {!readOnly && (
              <Button
                type="button"
                size="sm"
                data-testid="btn-preview-edit"
                onClick={() => {
                  onClose();
                  onEdit(occurrence);
                }}
                className={calPrimaryBtn}
              >
                <Pencil className="mr-1.5 h-3.5 w-3.5" />
                {t("action.edit")}
              </Button>
            )}
          </div>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
