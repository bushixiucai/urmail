import { useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Repeat } from "lucide-react";
import { Button } from "@/components/ui/button";
import {
  addDaysLocal,
  buildLocalDateFromDayAndMinutes,
  type CalendarOccurrence,
  diffCalendarDays,
  formatHourLabel,
  formatLocalDateKey,
  isSameLocalDay,
  layoutTimedOccurrences,
  safeFormatDate,
  snapMinutes,
  startOfDayLocal,
} from "./calendar-utils";
import { eventSoftBackground } from "./calendar-styles";

interface CalendarTimeGridProps {
  days: Date[];
  occurrences: CalendarOccurrence[];
  onCreateSlot: (startDate: Date, endDate: Date) => void;
  onCreateAllDay?: (date: Date) => void;
  onSelectOccurrence: (occ: CalendarOccurrence) => void;
  onDoubleClickOccurrence?: (occ: CalendarOccurrence) => void;
  onRescheduleOccurrence: (
    occ: CalendarOccurrence,
    newStartMs: number,
    newEndMs: number,
  ) => void;
  /** Key of the occurrence currently previewed (rendered as a paper card). */
  selectedKey?: string | null;
}

const HOUR_HEIGHT = 48; // px per hour -> 24h = 1152px
const TOTAL_HEIGHT = HOUR_HEIGHT * 24;

type DragInteraction =
  | {
      kind: "move";
      occ: CalendarOccurrence;
      startX: number;
      startY: number;
      origDayIndex: number;
      origStartMinutes: number;
      dragOffsetFromOccStartMinutes: number;
      durationMinutes: number;
      moved: boolean;
      previewDayIndex: number;
      previewStartMinutes: number;
    }
  | {
      kind: "resize";
      occ: CalendarOccurrence;
      day: Date;
      startY: number;
      startMinutes: number;
      origEndMinutes: number;
      moved: boolean;
      previewEndMinutes: number;
    }
  | {
      kind: "resize-top";
      occ: CalendarOccurrence;
      day: Date;
      startY: number;
      origStartMinutes: number;
      endMinutes: number;
      moved: boolean;
      previewStartMinutes: number;
    }
  | {
      kind: "create";
      dayIndex: number;
      startY: number;
      anchorMinutes: number;
      currentMinutes: number;
      moved: boolean;
    };

export function CalendarTimeGrid({
  days,
  occurrences,
  onCreateSlot,
  onCreateAllDay,
  onSelectOccurrence,
  onDoubleClickOccurrence,
  onRescheduleOccurrence,
  selectedKey = null,
}: CalendarTimeGridProps) {
  const { t, i18n } = useTranslation();
  const scrollRef = useRef<HTMLDivElement>(null);
  const columnsRef = useRef<HTMLDivElement>(null);
  const [interaction, setInteraction] = useState<DragInteraction | null>(null);
  const interactionRef = useRef<DragInteraction | null>(null);
  const [draggedAllDay, setDraggedAllDay] = useState<CalendarOccurrence | null>(
    null,
  );
  const [allDayDragOverKey, setAllDayDragOverKey] = useState<string | null>(
    null,
  );
  const [nowMs, setNowMs] = useState(() => Date.now());

  const today = useMemo(() => new Date(nowMs), [nowMs]);

  useEffect(() => {
    const id = window.setInterval(() => setNowMs(Date.now()), 60000);
    return () => window.clearInterval(id);
  }, []);

  // Auto-scroll to 08:00 on mount / view mode change
  useEffect(() => {
    if (scrollRef.current) {
      scrollRef.current.scrollTop = HOUR_HEIGHT * 8;
    }
  }, [days.length]);

  const setActiveInteraction = (next: DragInteraction | null) => {
    interactionRef.current = next;
    setInteraction(next);
  };

  const hasActiveInteraction = Boolean(interaction);

  useEffect(() => {
    if (!hasActiveInteraction) return;

    const handlePointerMove = (e: PointerEvent) => {
      const current = interactionRef.current;
      if (!current) return;

      const clientX = e.clientX ?? 0;
      const clientY = e.clientY ?? 0;
      const gridRect = columnsRef.current?.getBoundingClientRect();
      const gridHeight =
        gridRect && gridRect.height > 0 ? gridRect.height : TOTAL_HEIGHT;
      const pxPerMinute = gridHeight / 1440;

      if (current.kind === "move") {
        const dist = Math.hypot(
          clientX - current.startX,
          clientY - current.startY,
        );
        const moved = current.moved || dist > 4;
        const deltaMinutes = (clientY - current.startY) / pxPerMinute;
        const nextStart = snapMinutes(
          Math.max(
            0,
            Math.min(
              1440 - Math.min(current.durationMinutes, 1440),
              current.origStartMinutes + deltaMinutes,
            ),
          ),
          15,
        );
        let nextDayIdx = current.origDayIndex;
        if (gridRect && gridRect.width > 0 && days.length > 1) {
          const relX = Math.max(
            0,
            Math.min(gridRect.width - 1, clientX - gridRect.left),
          );
          nextDayIdx = Math.max(
            0,
            Math.min(
              days.length - 1,
              Math.floor((relX / gridRect.width) * days.length),
            ),
          );
        }
        setActiveInteraction({
          ...current,
          moved,
          previewDayIndex: nextDayIdx,
          previewStartMinutes: nextStart,
        });
      } else if (current.kind === "resize") {
        const dist = Math.abs(clientY - current.startY);
        const moved = current.moved || dist > 2;
        const deltaMinutes = (clientY - current.startY) / pxPerMinute;
        const nextEnd = Math.max(
          current.startMinutes + 15,
          Math.min(
            1440,
            snapMinutes(current.origEndMinutes + deltaMinutes, 15),
          ),
        );
        setActiveInteraction({
          ...current,
          moved,
          previewEndMinutes: nextEnd,
        });
      } else if (current.kind === "resize-top") {
        const dist = Math.abs(clientY - current.startY);
        const moved = current.moved || dist > 2;
        const deltaMinutes = (clientY - current.startY) / pxPerMinute;
        const nextStart = Math.max(
          0,
          Math.min(
            current.endMinutes - 15,
            snapMinutes(current.origStartMinutes + deltaMinutes, 15),
          ),
        );
        setActiveInteraction({
          ...current,
          moved,
          previewStartMinutes: nextStart,
        });
      } else if (current.kind === "create") {
        const dist = Math.abs(clientY - current.startY);
        const moved = current.moved || dist > 4;
        const deltaMinutes = (clientY - current.startY) / pxPerMinute;
        const nextMinutes = snapMinutes(
          current.anchorMinutes + deltaMinutes,
          15,
        );
        setActiveInteraction({
          ...current,
          moved,
          currentMinutes: nextMinutes,
        });
      }
    };

    const handlePointerUp = () => {
      const current = interactionRef.current;
      setActiveInteraction(null);
      if (!current) return;

      if (current.kind === "move") {
        if (!current.moved) {
          onSelectOccurrence(current.occ);
          return;
        }
        const targetDay = days[current.previewDayIndex];
        const actualStartMinutes =
          current.previewStartMinutes - current.dragOffsetFromOccStartMinutes;
        const newStartMs = buildLocalDateFromDayAndMinutes(
          targetDay,
          actualStartMinutes,
        ).getTime();
        const durationMs = Math.max(
          15 * 60000,
          current.occ.endMs - current.occ.startMs,
        );
        const newEndMs = newStartMs + durationMs;
        if (
          newStartMs !== current.occ.startMs ||
          newEndMs !== current.occ.endMs
        ) {
          onRescheduleOccurrence(current.occ, newStartMs, newEndMs);
        }
      } else if (current.kind === "resize") {
        if (!current.moved) return;
        const newEndMs = buildLocalDateFromDayAndMinutes(
          current.day,
          current.previewEndMinutes,
        ).getTime();
        const minEndMs = current.occ.startMs + 15 * 60000;
        const finalEndMs = Math.max(minEndMs, newEndMs);
        if (finalEndMs !== current.occ.endMs) {
          onRescheduleOccurrence(current.occ, current.occ.startMs, finalEndMs);
        }
      } else if (current.kind === "resize-top") {
        if (!current.moved) return;
        const newStartMs = buildLocalDateFromDayAndMinutes(
          current.day,
          current.previewStartMinutes,
        ).getTime();
        const maxStartMs = current.occ.endMs - 15 * 60000;
        const finalStartMs = Math.min(maxStartMs, newStartMs);
        if (finalStartMs !== current.occ.startMs) {
          onRescheduleOccurrence(current.occ, finalStartMs, current.occ.endMs);
        }
      } else if (current.kind === "create") {
        const day = days[current.dayIndex];
        const startMin = current.moved
          ? Math.min(current.anchorMinutes, current.currentMinutes)
          : current.anchorMinutes;
        const endMin = current.moved
          ? Math.max(
              startMin + 15,
              Math.max(current.anchorMinutes, current.currentMinutes),
            )
          : Math.min(1440, startMin + 60);
        onCreateSlot(
          buildLocalDateFromDayAndMinutes(day, startMin),
          buildLocalDateFromDayAndMinutes(day, endMin),
        );
      }
    };

    window.addEventListener("pointermove", handlePointerMove);
    window.addEventListener("pointerup", handlePointerUp);
    window.addEventListener("pointercancel", handlePointerUp);
    return () => {
      window.removeEventListener("pointermove", handlePointerMove);
      window.removeEventListener("pointerup", handlePointerUp);
      window.removeEventListener("pointercancel", handlePointerUp);
    };
  }, [
    hasActiveInteraction,
    days,
    onCreateSlot,
    onRescheduleOccurrence,
    onSelectOccurrence,
  ]);

  const allDayOccurrences = useMemo(
    () => occurrences.filter((occ) => occ.allDay),
    [occurrences],
  );
  const timedOccurrences = useMemo(
    () => occurrences.filter((occ) => !occ.allDay),
    [occurrences],
  );

  const formatTimeShort = (ms: number) =>
    safeFormatDate(ms, i18n.language, {
      hour: "2-digit",
      minute: "2-digit",
      hour12: false,
    });

  const formatDayHeading = (day: Date) =>
    safeFormatDate(day, i18n.language, {
      weekday: "short",
      day: "numeric",
    });

  const currentMinutesNow = today.getHours() * 60 + today.getMinutes();
  const currentTimePct = (currentMinutesNow / 1440) * 100;

  return (
    <div
      data-testid={
        days.length === 1 ? "calendar-day-view" : "calendar-week-view"
      }
      className="flex flex-1 flex-col overflow-x-auto overflow-y-hidden bg-[var(--um-surface)]"
    >
      <div
        className={`flex flex-1 flex-col overflow-hidden ${
          days.length > 1 ? "min-w-[640px]" : ""
        }`}
      >
        {/* Column Day Headers + All-Day Strip */}
        <div className="shrink-0 border-b border-[var(--um-border)] bg-[var(--um-surface)]">
          <div className="flex">
            <div className="w-14 shrink-0 border-r border-[var(--um-border)]" />
            <div
              className="grid flex-1"
              style={{
                gridTemplateColumns: `repeat(${days.length}, minmax(0, 1fr))`,
              }}
            >
              {days.map((day) => {
                const key = formatLocalDateKey(day);
                const isToday = isSameLocalDay(day, today);
                return (
                  <div
                    key={key}
                    className="border-r border-[var(--um-border)] last:border-r-0 px-2 py-2 text-center"
                  >
                    <span
                      className={`inline-flex items-center justify-center rounded-full px-2.5 py-0.5 text-xs tabular-nums ${
                        isToday
                          ? "bg-[var(--um-cta)] font-semibold text-[var(--um-cta-foreground)]"
                          : "font-medium text-[var(--um-ink-secondary)]"
                      }`}
                    >
                      {formatDayHeading(day)}
                    </span>
                  </div>
                );
              })}
            </div>
          </div>

          {/* All-day strip (always interactive) */}
          <div className="flex border-t border-[var(--um-border)] bg-[var(--um-surface)]">
            <div className="flex w-14 shrink-0 items-center justify-end border-r border-[var(--um-border)] pr-2 text-[10px] font-medium text-[var(--um-ink-muted)]">
              {t("people.all_day")}
            </div>
            <div
              className="grid flex-1"
              style={{
                gridTemplateColumns: `repeat(${days.length}, minmax(0, 1fr))`,
              }}
            >
              {days.map((day) => {
                const key = formatLocalDateKey(day);
                const dayStart = startOfDayLocal(day).getTime();
                const dayEnd = addDaysLocal(startOfDayLocal(day), 1).getTime();
                const dayAllDay = allDayOccurrences.filter(
                  (occ) => occ.startMs < dayEnd && occ.endMs > dayStart,
                );
                const isDropTarget = allDayDragOverKey === key;
                return (
                  <div
                    key={key}
                    data-testid={`allday-cell-${key}`}
                    onClick={() => onCreateAllDay?.(day)}
                    onDragOver={(e) => {
                      if (!draggedAllDay) return;
                      e.preventDefault();
                      if (allDayDragOverKey !== key) setAllDayDragOverKey(key);
                    }}
                    onDragLeave={() => {
                      if (allDayDragOverKey === key) setAllDayDragOverKey(null);
                    }}
                    onDrop={(e) => {
                      e.preventDefault();
                      setAllDayDragOverKey(null);
                      if (!draggedAllDay) return;
                      const origStartDay = startOfDayLocal(
                        new Date(draggedAllDay.startMs),
                      );
                      const deltaDays = diffCalendarDays(origStartDay, day);
                      const targetOcc = draggedAllDay;
                      setDraggedAllDay(null);
                      if (deltaDays === 0) return;
                      const deltaMs = deltaDays * 86400000;
                      onRescheduleOccurrence(
                        targetOcc,
                        targetOcc.startMs + deltaMs,
                        targetOcc.endMs + deltaMs,
                      );
                    }}
                    className={`flex min-h-[28px] cursor-pointer flex-col gap-1 border-r border-[var(--um-border)] last:border-r-0 p-1 transition-colors ${
                      isDropTarget
                        ? "bg-[var(--um-surface-muted)]"
                        : "hover:bg-[var(--um-row-hover)]"
                    }`}
                  >
                    {dayAllDay.map((occ) => (
                      <Button
                        key={occ.key}
                        type="button"
                        variant="ghost"
                        draggable
                        data-testid={`allday-event-${occ.event.id}`}
                        onDragStart={(e) => {
                          e.stopPropagation();
                          setDraggedAllDay(occ);
                          e.dataTransfer?.setData("text/plain", occ.key);
                        }}
                        onDragEnd={() => {
                          setDraggedAllDay(null);
                          setAllDayDragOverKey(null);
                        }}
                        onClick={(e) => {
                          e.stopPropagation();
                          onSelectOccurrence(occ);
                        }}
                        onDoubleClick={(e) => {
                          e.stopPropagation();
                          onDoubleClickOccurrence?.(occ);
                        }}
                        className={`h-auto w-full justify-start truncate rounded-md border-l-2 px-1.5 py-0.5 text-left text-[11px] font-medium text-[var(--um-ink)] hover:text-[var(--um-ink)] ${
                          selectedKey === occ.key
                            ? "shadow-[var(--um-shadow-card)] ring-1 ring-[var(--um-border-strong)]"
                            : ""
                        }`}
                        style={{
                          backgroundColor:
                            selectedKey === occ.key
                              ? "var(--um-surface)"
                              : eventSoftBackground(occ.color),
                          borderLeftColor: occ.color,
                        }}
                      >
                        <span className="truncate">{occ.summary}</span>
                      </Button>
                    ))}
                  </div>
                );
              })}
            </div>
          </div>
        </div>

        {/* Scrollable 24-hour Timeline */}
        <div ref={scrollRef} className="flex-1 overflow-y-auto">
          <div
            className="flex relative"
            style={{ height: `${TOTAL_HEIGHT}px` }}
          >
            {/* Hour gutter */}
            <div className="w-14 shrink-0 border-r border-[var(--um-border)] bg-[var(--um-surface)] select-none">
              {Array.from({ length: 24 }, (_, hour) => (
                <div
                  key={hour}
                  className="relative pr-2 text-right text-[10px] tabular-nums text-[var(--um-ink-muted)]"
                  style={{ height: `${HOUR_HEIGHT}px` }}
                >
                  <span className="-top-2 relative">
                    {formatHourLabel(hour)}
                  </span>
                </div>
              ))}
            </div>

            {/* Day columns */}
            <div
              ref={columnsRef}
              className="grid flex-1 relative"
              style={{
                gridTemplateColumns: `repeat(${days.length}, minmax(0, 1fr))`,
              }}
            >
              {days.map((day, dayIndex) => {
                const key = formatLocalDateKey(day);
                const dayStart = startOfDayLocal(day).getTime();
                const dayEnd = addDaysLocal(startOfDayLocal(day), 1).getTime();
                const isToday = isSameLocalDay(day, today);

                const dayItems = timedOccurrences.filter(
                  (occ) => occ.startMs < dayEnd && occ.endMs > dayStart,
                );
                const blocks = layoutTimedOccurrences(
                  dayItems,
                  dayStart,
                  dayEnd,
                );

                return (
                  <div
                    key={key}
                    data-testid={`timegrid-day-${key}`}
                    onPointerDown={(e) => {
                      if ((e.button ?? 0) !== 0) return;
                      const rect = e.currentTarget.getBoundingClientRect();
                      const relY =
                        rect.height > 0
                          ? Math.max(
                              0,
                              Math.min(
                                rect.height,
                                (e.clientY ?? 0) - rect.top,
                              ),
                            )
                          : HOUR_HEIGHT * 9;
                      const minutes = snapMinutes(
                        (relY / (rect.height || TOTAL_HEIGHT)) * 1440,
                        15,
                      );
                      setActiveInteraction({
                        kind: "create",
                        dayIndex,
                        startY: e.clientY ?? 0,
                        anchorMinutes: Math.min(1425, minutes),
                        currentMinutes: Math.min(1440, minutes + 60),
                        moved: false,
                      });
                    }}
                    className="relative border-r border-[var(--um-border)] last:border-r-0 select-none"
                  >
                    {/* Hour grid hairlines */}
                    {Array.from({ length: 24 }, (_, hour) => (
                      <div
                        key={hour}
                        className="border-b border-[var(--um-border)]"
                        style={{ height: `${HOUR_HEIGHT}px` }}
                      />
                    ))}

                    {/* Current time accent hairline */}
                    {isToday && (
                      <div
                        aria-hidden="true"
                        className="pointer-events-none absolute left-0 right-0 z-20 flex items-center"
                        style={{ top: `${currentTimePct}%` }}
                      >
                        <span className="-ml-1 h-2 w-2 rounded-full bg-[var(--um-warning-strong)]" />
                        <span className="h-[1.5px] flex-1 bg-[var(--um-warning-strong)]" />
                      </div>
                    )}

                    {/* Drag-to-create preview */}
                    {interaction?.kind === "create" &&
                      interaction.moved &&
                      interaction.dayIndex === dayIndex && (
                        <div
                          className="pointer-events-none absolute left-1 right-1 z-20 rounded-md border border-dashed border-[var(--um-border-strong)] bg-[var(--um-surface-muted)]/80"
                          style={{
                            top: `${(Math.min(interaction.anchorMinutes, interaction.currentMinutes) / 1440) * 100}%`,
                            height: `${(Math.max(15, Math.abs(interaction.currentMinutes - interaction.anchorMinutes)) / 1440) * 100}%`,
                          }}
                        />
                      )}

                    {/* Ghost preview when moving onto this day */}
                    {interaction?.kind === "move" &&
                      interaction.moved &&
                      interaction.previewDayIndex === dayIndex && (
                        <div
                          className="pointer-events-none absolute left-1 right-1 z-30 rounded-md border border-dashed border-[var(--um-border-strong)] bg-[var(--um-surface-muted)]/90 px-1.5 py-0.5 text-[11px] font-medium text-[var(--um-ink)]"
                          style={{
                            top: `${(interaction.previewStartMinutes / 1440) * 100}%`,
                            height: `${(Math.max(15, interaction.durationMinutes) / 1440) * 100}%`,
                          }}
                        >
                          {interaction.occ.summary}
                        </div>
                      )}

                    {/* Event blocks */}
                    {blocks.map((block) => {
                      const { occurrence: occ } = block;
                      const isBeingResizedBottom =
                        interaction?.kind === "resize" &&
                        interaction.occ.key === occ.key;
                      const isBeingResizedTop =
                        interaction?.kind === "resize-top" &&
                        interaction.occ.key === occ.key;
                      const isBeingMoved =
                        interaction?.kind === "move" &&
                        interaction.moved &&
                        interaction.occ.key === occ.key;

                      const effectiveTopPct = isBeingResizedTop
                        ? (interaction.previewStartMinutes / 1440) * 100
                        : block.topPct;
                      const effectiveHeightPct = isBeingResizedBottom
                        ? ((interaction.previewEndMinutes -
                            interaction.startMinutes) /
                            1440) *
                          100
                        : isBeingResizedTop
                          ? ((interaction.endMinutes -
                              interaction.previewStartMinutes) /
                              1440) *
                            100
                          : block.heightPct;

                      const widthPct = 100 / block.colCount;
                      const leftPct = block.colIndex * widthPct;

                      const segmentOffsetMinutes = Math.round(
                        (occ.startMs - dayStart) / 60000,
                      );
                      const origStartMinutes = Math.max(
                        0,
                        segmentOffsetMinutes,
                      );
                      const dragOffsetFromOccStartMinutes =
                        origStartMinutes - segmentOffsetMinutes;
                      const origEndMinutes = Math.min(
                        1440,
                        Math.max(
                          origStartMinutes + 15,
                          Math.round((occ.endMs - dayStart) / 60000),
                        ),
                      );

                      return (
                        <div
                          key={occ.key}
                          data-testid={`timegrid-event-${occ.event.id}`}
                          onDoubleClick={(e) => {
                            e.stopPropagation();
                            onDoubleClickOccurrence?.(occ);
                          }}
                          onPointerDown={(e) => {
                            if ((e.button ?? 0) !== 0) return;
                            e.stopPropagation();
                            setActiveInteraction({
                              kind: "move",
                              occ,
                              startX: e.clientX ?? 0,
                              startY: e.clientY ?? 0,
                              origDayIndex: dayIndex,
                              origStartMinutes,
                              dragOffsetFromOccStartMinutes,
                              durationMinutes: Math.max(
                                15,
                                Math.round((occ.endMs - occ.startMs) / 60000),
                              ),
                              moved: false,
                              previewDayIndex: dayIndex,
                              previewStartMinutes: origStartMinutes,
                            });
                          }}
                          className={`group absolute z-10 flex flex-col justify-between overflow-hidden rounded-md px-1.5 py-0.5 text-left transition-[opacity,box-shadow] cursor-grab active:cursor-grabbing ${
                            selectedKey === occ.key
                              ? "z-20 border border-[var(--um-border-strong)] shadow-[var(--um-shadow-card)]"
                              : "border border-transparent hover:shadow-[var(--um-shadow-card)]"
                          } ${isBeingMoved ? "opacity-40" : ""}`}
                          style={{
                            top: `${effectiveTopPct}%`,
                            height: `${effectiveHeightPct}%`,
                            left: `calc(${leftPct}% + 2px)`,
                            width: `calc(${widthPct}% - 4px)`,
                            borderLeftWidth: "2px",
                            borderLeftColor: occ.color,
                            backgroundColor:
                              selectedKey === occ.key
                                ? "var(--um-surface)"
                                : eventSoftBackground(occ.color),
                          }}
                        >
                          {/* Top 15m snap resize handle */}
                          <div
                            data-testid={`event-resize-top-handle-${occ.event.id}`}
                            onPointerDown={(e) => {
                              if ((e.button ?? 0) !== 0) return;
                              e.stopPropagation();
                              setActiveInteraction({
                                kind: "resize-top",
                                occ,
                                day,
                                startY: e.clientY ?? 0,
                                origStartMinutes,
                                endMinutes: origEndMinutes,
                                moved: false,
                                previewStartMinutes: origStartMinutes,
                              });
                            }}
                            className="h-2 w-full shrink-0 cursor-ns-resize rounded-t opacity-60 sm:opacity-0 sm:group-hover:opacity-100 flex items-center justify-center"
                          >
                            <span className="h-0.5 w-6 rounded-full bg-[var(--um-border-strong)]" />
                          </div>

                          <div className="min-w-0 flex-1 overflow-hidden">
                            <div className="flex items-center gap-1">
                              <span className="truncate text-[11px] font-medium text-[var(--um-ink)]">
                                {occ.summary}
                              </span>
                              {occ.isRecurring && (
                                <Repeat className="h-2.5 w-2.5 shrink-0 text-[var(--um-ink-secondary)]" />
                              )}
                            </div>
                            <div className="truncate text-[10px] tabular-nums text-[var(--um-ink-secondary)]">
                              {formatTimeShort(occ.startMs)} –{" "}
                              {formatTimeShort(occ.endMs)}
                            </div>
                            {occ.location && (
                              <div className="truncate text-[10px] text-[var(--um-ink-secondary)]">
                                {occ.location}
                              </div>
                            )}
                          </div>

                          {/* Bottom 15m snap resize handle */}
                          <div
                            data-testid={`event-resize-handle-${occ.event.id}`}
                            onPointerDown={(e) => {
                              if ((e.button ?? 0) !== 0) return;
                              e.stopPropagation();
                              setActiveInteraction({
                                kind: "resize",
                                occ,
                                day,
                                startY: e.clientY ?? 0,
                                startMinutes: origStartMinutes,
                                origEndMinutes,
                                moved: false,
                                previewEndMinutes: origEndMinutes,
                              });
                            }}
                            className="h-2 w-full shrink-0 cursor-ns-resize rounded-b opacity-60 sm:opacity-0 sm:group-hover:opacity-100 flex items-center justify-center"
                          >
                            <span className="h-0.5 w-6 rounded-full bg-[var(--um-border-strong)]" />
                          </div>
                        </div>
                      );
                    })}
                  </div>
                );
              })}
            </div>
          </div>
        </div>
      </div>
    </div>
  );
}
