import { useState } from "react";
import { useTranslation } from "react-i18next";
import { Repeat, X } from "lucide-react";
import {
  addDaysLocal,
  type CalendarOccurrence,
  formatLocalDateKey,
  getMonthGridDays,
  isSameLocalDay,
  startOfDayLocal,
} from "./calendar-utils";

interface CalendarMonthViewProps {
  anchorDate: Date;
  occurrences: CalendarOccurrence[];
  onCreateAtDate: (date: Date) => void;
  onSelectOccurrence: (occ: CalendarOccurrence) => void;
  onRescheduleOccurrence: (
    occ: CalendarOccurrence,
    newStartMs: number,
    newEndMs: number,
  ) => void;
}

const WEEKDAY_HEADER_KEYS = [
  "webmail_next.calendar_week_mon",
  "webmail_next.calendar_week_tue",
  "webmail_next.calendar_week_wed",
  "webmail_next.calendar_week_thu",
  "webmail_next.calendar_week_fri",
  "webmail_next.calendar_week_sat",
  "webmail_next.calendar_week_sun",
] as const;

const MAX_VISIBLE_PER_DAY = 3;

export function CalendarMonthView({
  anchorDate,
  occurrences,
  onCreateAtDate,
  onSelectOccurrence,
  onRescheduleOccurrence,
}: CalendarMonthViewProps) {
  const { t, i18n } = useTranslation();
  const [draggedOcc, setDraggedOcc] = useState<CalendarOccurrence | null>(null);
  const [dragOverKey, setDragOverKey] = useState<string | null>(null);
  const [morePopoverDayKey, setMorePopoverDayKey] = useState<string | null>(
    null,
  );

  const days = getMonthGridDays(anchorDate);
  const today = new Date();
  const weeks = Math.ceil(days.length / 7);

  const formatTimeShort = (ms: number) =>
    new Intl.DateTimeFormat(i18n.language, {
      hour: "2-digit",
      minute: "2-digit",
      hour12: false,
    }).format(new Date(ms));

  const eventsForDay = (day: Date) => {
    const dayStart = startOfDayLocal(day).getTime();
    const dayEnd = addDaysLocal(startOfDayLocal(day), 1).getTime();
    return occurrences.filter(
      (occ) => occ.startMs < dayEnd && occ.endMs > dayStart,
    );
  };

  const handleDropOnDay = (targetDay: Date) => {
    setDragOverKey(null);
    if (!draggedOcc) return;
    const origStartDate = startOfDayLocal(new Date(draggedOcc.startMs));
    const targetStartDate = startOfDayLocal(targetDay);
    const dayDeltaMs = targetStartDate.getTime() - origStartDate.getTime();
    setDraggedOcc(null);
    if (dayDeltaMs === 0) return;
    const duration = Math.max(60000, draggedOcc.endMs - draggedOcc.startMs);
    const newStartMs = draggedOcc.startMs + dayDeltaMs;
    const newEndMs = newStartMs + duration;
    onRescheduleOccurrence(draggedOcc, newStartMs, newEndMs);
  };

  return (
    <div
      data-testid="calendar-month-view"
      className="flex flex-1 flex-col overflow-hidden bg-[var(--vellum-ground)]"
    >
      {/* Weekday headers */}
      <div className="grid grid-cols-7 border-b border-[var(--vellum-border)] bg-[var(--vellum-surface-muted)]">
        {WEEKDAY_HEADER_KEYS.map((key) => (
          <div
            key={key}
            className="border-r border-[var(--vellum-border)] last:border-r-0 px-2 py-2 text-center text-xs font-semibold uppercase tracking-wide text-[var(--vellum-ink-secondary)]"
          >
            {t(key)}
          </div>
        ))}
      </div>

      {/* Month grid */}
      <div
        className="grid flex-1 grid-cols-7 overflow-y-auto"
        style={{ gridTemplateRows: `repeat(${weeks}, minmax(112px, 1fr))` }}
      >
        {days.map((day) => {
          const key = formatLocalDateKey(day);
          const inMonth = day.getMonth() === anchorDate.getMonth();
          const isToday = isSameLocalDay(day, today);
          const dayEvents = eventsForDay(day);
          const visible = dayEvents.slice(0, MAX_VISIBLE_PER_DAY);
          const hiddenCount = dayEvents.length - visible.length;
          const isDragOver = dragOverKey === key;

          return (
            <div
              key={key}
              data-testid={`month-day-${key}`}
              onClick={() => {
                setMorePopoverDayKey(null);
                onCreateAtDate(day);
              }}
              onDragOver={(e) => {
                if (!draggedOcc) return;
                e.preventDefault();
                if (dragOverKey !== key) setDragOverKey(key);
              }}
              onDragLeave={() => {
                if (dragOverKey === key) setDragOverKey(null);
              }}
              onDrop={(e) => {
                e.preventDefault();
                handleDropOnDay(day);
              }}
              className={`relative flex flex-col border-b border-r border-[var(--vellum-border)] p-1.5 transition-colors cursor-pointer ${
                isDragOver
                  ? "bg-[var(--vellum-ai-accent-soft)]"
                  : inMonth
                    ? "bg-[var(--vellum-ground)] hover:bg-[var(--vellum-row-hover)]"
                    : "bg-[var(--vellum-surface-muted)] hover:bg-[var(--vellum-row-hover)]"
              }`}
            >
              <div className="mb-1 flex items-center justify-between">
                <span
                  className={`inline-flex h-6 w-6 items-center justify-center rounded-full text-xs font-medium ${
                    isToday
                      ? "bg-[var(--vellum-ai-accent-strong)] font-semibold text-white"
                      : inMonth
                        ? "text-[var(--vellum-ink)]"
                        : "text-[var(--vellum-ink-muted)]"
                  }`}
                >
                  {day.getDate()}
                </span>
              </div>

              <div className="flex flex-1 flex-col gap-1 overflow-hidden">
                {visible.map((occ) => (
                  <button
                    key={occ.key}
                    type="button"
                    draggable
                    data-testid={`month-event-${occ.event.id}`}
                    onDragStart={(e) => {
                      e.stopPropagation();
                      setDraggedOcc(occ);
                      e.dataTransfer?.setData("text/plain", occ.key);
                    }}
                    onDragEnd={() => {
                      setDraggedOcc(null);
                      setDragOverKey(null);
                    }}
                    onClick={(e) => {
                      e.stopPropagation();
                      onSelectOccurrence(occ);
                    }}
                    className={`group flex w-full items-center gap-1 rounded px-1.5 py-0.5 text-left text-[11px] leading-tight transition-opacity hover:opacity-90 ${
                      occ.allDay
                        ? "text-white font-medium"
                        : "bg-[var(--vellum-surface)] border border-[var(--vellum-border)] text-[var(--vellum-ink)]"
                    }`}
                    style={
                      occ.allDay
                        ? { backgroundColor: occ.color }
                        : { borderLeftWidth: "3px", borderLeftColor: occ.color }
                    }
                  >
                    {!occ.allDay && (
                      <span className="shrink-0 font-mono text-[10px] text-[var(--vellum-ink-secondary)]">
                        {formatTimeShort(occ.startMs)}
                      </span>
                    )}
                    <span className="min-w-0 flex-1 truncate font-medium">
                      {occ.summary}
                    </span>
                    {occ.isRecurring && (
                      <Repeat className="h-2.5 w-2.5 shrink-0 opacity-75" />
                    )}
                  </button>
                ))}

                {hiddenCount > 0 && (
                  <button
                    type="button"
                    data-testid={`month-more-${key}`}
                    onClick={(e) => {
                      e.stopPropagation();
                      setMorePopoverDayKey((prev) =>
                        prev === key ? null : key,
                      );
                    }}
                    className="w-full rounded px-1.5 py-0.5 text-left text-[11px] font-medium text-[var(--vellum-ai-accent-strong)] hover:bg-[var(--vellum-row-hover)]"
                  >
                    {t("webmail_next.calendar_more_events", {
                      count: hiddenCount,
                    })}
                  </button>
                )}
              </div>

              {/* +N more popover */}
              {morePopoverDayKey === key && (
                <div
                  data-testid={`month-more-popover-${key}`}
                  onClick={(e) => e.stopPropagation()}
                  className="absolute left-1 right-1 top-8 z-30 rounded-lg border border-[var(--vellum-border)] bg-[var(--vellum-ground)] p-2 shadow-lg"
                >
                  <div className="mb-1.5 flex items-center justify-between border-b border-[var(--vellum-border)] pb-1">
                    <span className="text-xs font-semibold text-[var(--vellum-ink)]">
                      {new Intl.DateTimeFormat(i18n.language, {
                        month: "short",
                        day: "numeric",
                      }).format(day)}
                    </span>
                    <button
                      type="button"
                      aria-label={t("action.close")}
                      onClick={() => setMorePopoverDayKey(null)}
                      className="rounded p-0.5 text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-row-hover)]"
                    >
                      <X className="h-3 w-3" />
                    </button>
                  </div>
                  <div className="flex max-h-40 flex-col gap-1 overflow-y-auto">
                    {dayEvents.map((occ) => (
                      <button
                        key={occ.key}
                        type="button"
                        onClick={() => {
                          setMorePopoverDayKey(null);
                          onSelectOccurrence(occ);
                        }}
                        className="flex w-full items-center gap-1 rounded border border-[var(--vellum-border)] bg-[var(--vellum-surface)] px-1.5 py-1 text-left text-[11px] text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)]"
                        style={{
                          borderLeftWidth: "3px",
                          borderLeftColor: occ.color,
                        }}
                      >
                        {!occ.allDay && (
                          <span className="shrink-0 font-mono text-[10px] text-[var(--vellum-ink-secondary)]">
                            {formatTimeShort(occ.startMs)}
                          </span>
                        )}
                        <span className="min-w-0 flex-1 truncate font-medium">
                          {occ.summary}
                        </span>
                      </button>
                    ))}
                  </div>
                </div>
              )}
            </div>
          );
        })}
      </div>
    </div>
  );
}
