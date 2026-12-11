import { useMemo } from "react";
import { useTranslation } from "react-i18next";
import {
  Calendar,
  Download,
  MapPin,
  Pencil,
  Plus,
  Repeat,
  Trash2,
  Users,
} from "lucide-react";
import { Button } from "@/components/ui/button";
import type { MailboxCalendar } from "@/features/webmail/mailbox-people-api";
import {
  type CalendarOccurrence,
  formatLocalDateKey,
  isSameLocalDay,
} from "./calendar-utils";
import { calPrimaryBtn } from "./calendar-styles";

interface CalendarAgendaViewProps {
  occurrences: CalendarOccurrence[];
  calendarsById: Map<number, MailboxCalendar>;
  onSelectOccurrence: (occ: CalendarOccurrence) => void;
  onEditOccurrence?: (occ: CalendarOccurrence) => void;
  onDeleteOccurrence: (occ: CalendarOccurrence) => void;
  onExportEvent: (eventId: number, summary: string) => void;
  onCreateNew: () => void;
  /** Key of the occurrence currently previewed. */
  selectedKey?: string | null;
}

export function CalendarAgendaView({
  occurrences,
  calendarsById,
  onSelectOccurrence,
  onEditOccurrence,
  onDeleteOccurrence,
  onExportEvent,
  onCreateNew,
  selectedKey = null,
}: CalendarAgendaViewProps) {
  const { t, i18n } = useTranslation();
  const today = new Date();

  const grouped = useMemo(() => {
    const groups: {
      dateKey: string;
      date: Date;
      items: CalendarOccurrence[];
    }[] = [];
    const byKey = new Map<string, (typeof groups)[number]>();

    for (const occ of occurrences) {
      const date = new Date(occ.startMs);
      const dateKey = formatLocalDateKey(date);
      let group = byKey.get(dateKey);
      if (!group) {
        group = { dateKey, date, items: [] };
        byKey.set(dateKey, group);
        groups.push(group);
      }
      group.items.push(occ);
    }
    return groups;
  }, [occurrences]);

  const formatDateHeader = (date: Date) => {
    try {
      return new Intl.DateTimeFormat(i18n.language, {
        weekday: "long",
        month: "long",
        day: "numeric",
        year: "numeric",
      }).format(date);
    } catch {
      return date.toISOString().slice(0, 10);
    }
  };

  // Format times in the browser's local timezone so they align with the local
  // date headers above (matching Month, Week, and Day views).
  const formatTimeSpan = (occ: CalendarOccurrence) => {
    if (occ.allDay) return t("people.all_day");
    const formatInstant = (ms: number) => {
      const date = new Date(ms);
      try {
        return new Intl.DateTimeFormat(i18n.language, {
          hour: "2-digit",
          minute: "2-digit",
          hour12: false,
        }).format(date);
      } catch {
        try {
          return new Intl.DateTimeFormat("en", {
            hour: "2-digit",
            minute: "2-digit",
            hour12: false,
            timeZone: "UTC",
          }).format(date);
        } catch {
          return date.toISOString();
        }
      }
    };
    return `${formatInstant(occ.startMs)} – ${formatInstant(occ.endMs)}`;
  };

  if (grouped.length === 0) {
    return (
      <div
        data-testid="calendar-agenda-view"
        className="flex flex-1 flex-col items-center justify-center gap-3 bg-[var(--um-ground)] p-8 text-center"
      >
        <span className="flex h-11 w-11 items-center justify-center rounded-full border border-[var(--um-border)] bg-[var(--um-surface)] text-[var(--um-ink-muted)]">
          <Calendar className="h-5 w-5" />
        </span>
        <p className="max-w-sm text-sm text-[var(--um-ink-secondary)]">
          {t("people.events_empty")}
        </p>
        <Button
          type="button"
          size="sm"
          onClick={onCreateNew}
          className={calPrimaryBtn}
        >
          <Plus className="mr-1.5 h-3.5 w-3.5" />
          {t("webmail_next.calendar_new_event")}
        </Button>
      </div>
    );
  }

  return (
    <div
      data-testid="calendar-agenda-view"
      className="flex-1 overflow-y-auto bg-[var(--um-ground)] p-3 sm:p-6"
    >
      <div className="mx-auto max-w-4xl space-y-6">
        {grouped.map((group) => {
          const isToday = isSameLocalDay(group.date, today);
          return (
            <section key={group.dateKey} className="space-y-2">
              <header className="flex items-center gap-2 pb-0.5">
                {isToday && (
                  <span className="rounded-full bg-[var(--um-cta)] px-2 py-0.5 text-[11px] font-semibold text-[var(--um-cta-foreground)]">
                    {t("webmail_next.calendar_today")}
                  </span>
                )}
                <h3 className="text-xs font-medium tracking-[0.02em] text-[var(--um-ink-muted)]">
                  {formatDateHeader(group.date)}
                </h3>
              </header>

              <ul className="divide-y divide-[var(--um-border)] overflow-hidden rounded-xl border border-[var(--um-border)] bg-[var(--um-surface)] shadow-[var(--um-shadow-card)]">
                {group.items.map((occ) => {
                  const calName = calendarsById.get(occ.calendarId)?.name;
                  const attendeeCount = occ.event.attendees?.length ?? 0;
                  return (
                    <li
                      key={occ.key}
                      data-testid={`agenda-event-${occ.event.id}`}
                      className={`flex flex-wrap items-center justify-between gap-3 px-4 py-3 transition-colors ${
                        selectedKey === occ.key
                          ? "bg-[var(--um-surface-subtle)]"
                          : "hover:bg-[var(--um-row-hover)]"
                      }`}
                    >
                      <div
                        role="button"
                        tabIndex={0}
                        onClick={() => onSelectOccurrence(occ)}
                        onDoubleClick={() =>
                          (onEditOccurrence ?? onSelectOccurrence)(occ)
                        }
                        onKeyDown={(e) => {
                          if (e.key === "Enter" || e.key === " ") {
                            e.preventDefault();
                            onSelectOccurrence(occ);
                          }
                        }}
                        className="flex min-w-0 flex-1 cursor-pointer items-start gap-3 text-left"
                      >
                        <span
                          aria-hidden="true"
                          className="mt-0.5 h-9 w-0.5 shrink-0 rounded-full"
                          style={{ backgroundColor: occ.color }}
                        />
                        <div className="min-w-0 flex-1 space-y-1">
                          <div className="flex flex-wrap items-center gap-2">
                            <span className="text-xs tabular-nums text-[var(--um-ink-muted)]">
                              {formatTimeSpan(occ)}
                            </span>
                            {calName && (
                              <span className="rounded-md bg-[var(--um-surface-muted)] px-1.5 py-0.5 text-[11px] text-[var(--um-ink-secondary)]">
                                {calName}
                              </span>
                            )}
                            {occ.isRecurring && (
                              <span
                                title={occ.event.rrule}
                                className="inline-flex items-center text-[var(--um-ink-secondary)]"
                              >
                                <Repeat className="h-3.5 w-3.5" />
                              </span>
                            )}
                          </div>

                          <p className="break-words text-[13.5px] font-medium text-[var(--um-ink)]">
                            {occ.summary}
                          </p>

                          {(occ.location || attendeeCount > 0) && (
                            <div className="flex flex-wrap items-center gap-3 text-xs text-[var(--um-ink-muted)]">
                              {occ.location && (
                                <span className="inline-flex items-center gap-1">
                                  <MapPin className="h-3.5 w-3.5 shrink-0" />
                                  <span>{occ.location}</span>
                                </span>
                              )}
                              {attendeeCount > 0 && (
                                <span className="inline-flex items-center gap-1">
                                  <Users className="h-3.5 w-3.5 shrink-0" />
                                  <span>{attendeeCount}</span>
                                </span>
                              )}
                            </div>
                          )}
                        </div>
                      </div>

                      <div className="flex items-center gap-1 shrink-0">
                        <Button
                          type="button"
                          size="sm"
                          variant="ghost"
                          aria-label={t("action.edit")}
                          onClick={() =>
                            (onEditOccurrence ?? onSelectOccurrence)(occ)
                          }
                          className="h-8 px-2 text-xs text-[var(--um-ink-secondary)] hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)]"
                        >
                          <Pencil className="h-3.5 w-3.5" />
                        </Button>
                        <Button
                          type="button"
                          size="sm"
                          variant="ghost"
                          aria-label={t("webmail_next.calendar_export_event")}
                          onClick={() =>
                            onExportEvent(occ.event.id, occ.summary)
                          }
                          className="h-8 px-2 text-xs text-[var(--um-ink-secondary)] hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)]"
                        >
                          <Download className="h-3.5 w-3.5" />
                        </Button>
                        <Button
                          type="button"
                          size="sm"
                          variant="ghost"
                          aria-label={t("action.delete")}
                          onClick={() => onDeleteOccurrence(occ)}
                          className="h-8 px-2 text-xs text-[var(--um-ink-secondary)] hover:bg-[var(--um-danger-fill-soft)] hover:text-[var(--um-danger-text)]"
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </Button>
                      </div>
                    </li>
                  );
                })}
              </ul>
            </section>
          );
        })}
      </div>
    </div>
  );
}
