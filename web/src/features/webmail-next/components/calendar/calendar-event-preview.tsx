import { useState, type ReactNode } from "react";
import { useHookRegistry } from "@urmail/hooks";
import { isNodeList } from "@/lib/hook-validators";
import { ExtensionNodeList, Region } from "@urmail/ui";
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
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { getMailboxAddress } from "@/features/webmail/mailbox-api";
import type { MailboxCalendar } from "@/features/webmail/mailbox-people-api";
import {
  type CalendarOccurrence,
  extractMeetingUrl,
  formatInclusiveAllDayRange,
} from "./calendar-utils";

interface CalendarEventPreviewProps {
  occurrence: CalendarOccurrence | null;
  calendarsById: Map<number, MailboxCalendar>;
  busy?: boolean;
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
  onClose,
  onEdit,
  onDelete,
  onQuickRsvp,
}: CalendarEventPreviewProps) {
  const { t, i18n } = useTranslation();
  const hooks = useHookRegistry();
  const [copiedUrl, setCopiedUrl] = useState(false);

  if (!occurrence) return null;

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
        className="sm:max-w-md border-[var(--um-border)] bg-[var(--um-ground)] text-[var(--um-ink)]"
      >
        <DialogHeader className="space-y-1.5">
          <div className="flex flex-wrap items-center gap-2 pr-6">
            <span
              aria-hidden="true"
              className="h-3 w-3 shrink-0 rounded-full"
              style={{ backgroundColor: occurrence.color }}
            />
            {calendarName && (
              <Badge
                variant="outline"
                className="border-[var(--um-border)] bg-[var(--um-surface-muted)] text-[11px] font-medium text-[var(--um-ink-secondary)]"
              >
                <Calendar className="mr-1 h-3 w-3" />
                {calendarName}
              </Badge>
            )}
            {occurrence.isRecurring && (
              <Badge
                variant="outline"
                className="border-[var(--um-border)] bg-[var(--um-surface-muted)] text-[11px] font-medium text-[var(--um-ink-secondary)]"
              >
                <Repeat className="mr-1 h-3 w-3" />
                {t("people.repeat")}
              </Badge>
            )}
          </div>
          <DialogTitle className="break-words text-base font-semibold text-[var(--um-ink)]">
            {occurrence.summary}
          </DialogTitle>
        </DialogHeader>

        <div className="space-y-3 text-xs text-[var(--um-ink)]">
          {/* Date & Time */}
          <div className="flex items-start gap-2 text-[var(--um-ink-secondary)]">
            <Clock className="mt-0.5 h-3.5 w-3.5 shrink-0 text-[var(--um-ai-accent-strong)]" />
            <span>{formatTimeRange()}</span>
          </div>

          {/* Location */}
          {occurrence.location && (
            <div className="flex items-start gap-2 text-[var(--um-ink-secondary)]">
              <MapPin className="mt-0.5 h-3.5 w-3.5 shrink-0" />
              <span className="break-words">{occurrence.location}</span>
            </div>
          )}

          {/* Meeting URL */}
          {meetingUrl && (
            <div className="flex items-center justify-between gap-2 rounded-lg border border-[var(--um-border)] bg-[var(--um-surface-muted)] px-2.5 py-2">
              <a
                href={meetingUrl}
                target="_blank"
                rel="noopener noreferrer"
                className="inline-flex min-w-0 flex-1 items-center gap-1.5 font-medium text-[var(--um-ai-accent-strong)] hover:underline"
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
            <p className="max-h-24 overflow-y-auto whitespace-pre-wrap break-words rounded-md border border-[var(--um-border)] bg-[var(--um-surface)] p-2 text-[var(--um-ink-secondary)]">
              {occurrence.description}
            </p>
          )}

          {/* Attendees + Quick RSVP */}
          {attendees.length > 0 && (
            <div className="space-y-2 rounded-lg border border-[var(--um-border)] bg-[var(--um-surface-muted)] p-2.5">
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
                    <Badge
                      key={att.email}
                      variant="outline"
                      className="border-[var(--um-border)] bg-[var(--um-surface)] text-[11px] font-normal text-[var(--um-ink)]"
                    >
                      <span className="font-mono">{att.email}</span>
                      <span className="ml-1 text-[var(--um-ink-secondary)]">
                        · {t(statusKey)}
                      </span>
                    </Badge>
                  );
                })}
              </div>

              {onQuickRsvp && (
                <div className="flex flex-wrap items-center gap-1.5 pt-1 border-t border-[var(--um-border)]">
                  <Button
                    type="button"
                    size="sm"
                    variant={
                      currentPartstat === "accepted" ? "default" : "outline"
                    }
                    disabled={busy}
                    onClick={() => void onQuickRsvp(occurrence, "accepted")}
                    className="h-7 px-2.5 text-[11px]"
                  >
                    {t("invitation.action.accept")}
                  </Button>
                  <Button
                    type="button"
                    size="sm"
                    variant={
                      currentPartstat === "tentative" ? "default" : "outline"
                    }
                    disabled={busy}
                    onClick={() => void onQuickRsvp(occurrence, "tentative")}
                    className="h-7 px-2.5 text-[11px]"
                  >
                    {t("invitation.action.tentative")}
                  </Button>
                  <Button
                    type="button"
                    size="sm"
                    variant={
                      currentPartstat === "declined" ? "default" : "outline"
                    }
                    disabled={busy}
                    onClick={() => void onQuickRsvp(occurrence, "declined")}
                    className="h-7 px-2.5 text-[11px]"
                  >
                    {t("invitation.action.decline")}
                  </Button>
                </div>
              )}
            </div>
          )}

          <ExtensionNodeList
            namespace="filter:calendar.event.fields"
            resetKey={occurrence.event?.id}
            nodes={hooks.applyFiltersChecked<ReactNode[]>(
              "calendar.event.fields",
              [],
              isNodeList,
              {
                occurrence,
                event: occurrence.event,
              },
            )}
          />
        </div>

        <DialogFooter className="flex flex-wrap items-center justify-between gap-2 pt-2">
          <div className="flex flex-wrap items-center gap-2">
            <Button
              type="button"
              size="sm"
              variant="destructive"
              data-testid="btn-preview-delete"
              disabled={busy}
              onClick={() => {
                onClose();
                onDelete(occurrence);
              }}
              className="text-xs"
            >
              <Trash2 className="mr-1.5 h-3.5 w-3.5" />
              {t("action.delete")}
            </Button>
            <Region
              name="workspace.calendar.event.actions"
              layout="horizontal"
              context={{
                occurrence,
                event: occurrence.event,
                event_id: occurrence.event.id,
                calendar_id: occurrence.calendarId,
                summary: occurrence.summary,
                starts_at: occurrence.startsAt,
                ends_at: occurrence.endsAt,
              }}
            />
          </div>
          <div className="flex items-center gap-2">
            <Button
              type="button"
              size="sm"
              variant="outline"
              onClick={onClose}
              className="border-[var(--um-border)] bg-[var(--um-surface-muted)] text-xs hover:bg-[var(--um-row-hover)]"
            >
              {t("action.close")}
            </Button>
            <Button
              type="button"
              size="sm"
              data-testid="btn-preview-edit"
              onClick={() => {
                onClose();
                onEdit(occurrence);
              }}
              className="bg-[var(--um-cta)] text-xs text-[var(--um-cta-foreground)] hover:bg-[var(--um-cta-hover)]"
            >
              <Pencil className="mr-1.5 h-3.5 w-3.5" />
              {t("action.edit")}
            </Button>
          </div>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
