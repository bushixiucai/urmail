import type {
  MailboxCalendar,
  OccurrenceOverride,
  PeopleEvent,
} from "@/features/webmail/mailbox-people-api";

export type CalendarViewMode = "month" | "week" | "day" | "agenda";

export interface CalendarOccurrence {
  key: string;
  event: PeopleEvent;
  override?: OccurrenceOverride;
  recurrenceId: string;
  isRecurring: boolean;
  summary: string;
  description: string;
  location: string;
  startsAt: string;
  endsAt: string;
  startMs: number;
  endMs: number;
  allDay: boolean;
  status: string;
  calendarId: number;
  color: string;
}

export interface TimedLayoutBlock {
  occurrence: CalendarOccurrence;
  colIndex: number;
  colCount: number;
  topPct: number;
  heightPct: number;
}

export const CALENDAR_COLORS = [
  "#C4704F",
  "#2563EB",
  "#15803D",
  "#D97706",
  "#7C3AED",
  "#0D9488",
  "#DC2626",
  "#52525B",
] as const;

export const COMMON_TIMEZONES = [
  "UTC",
  "Asia/Shanghai",
  "Asia/Tokyo",
  "Asia/Singapore",
  "Asia/Hong_Kong",
  "Asia/Seoul",
  "America/New_York",
  "America/Chicago",
  "America/Denver",
  "America/Los_Angeles",
  "Europe/London",
  "Europe/Paris",
  "Europe/Berlin",
  "Australia/Sydney",
] as const;

export const REMINDER_PRESETS: readonly { value: number; labelKey: string }[] =
  [
    { value: 0, labelKey: "webmail_next.calendar_reminder_0" },
    { value: 5, labelKey: "webmail_next.calendar_reminder_5" },
    { value: 15, labelKey: "webmail_next.calendar_reminder_15" },
    { value: 30, labelKey: "webmail_next.calendar_reminder_30" },
    { value: 60, labelKey: "webmail_next.calendar_reminder_60" },
    { value: 1440, labelKey: "webmail_next.calendar_reminder_1440" },
  ];

export function getLocalTimezone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
  } catch {
    return "UTC";
  }
}

export function startOfDayLocal(date: Date): Date {
  return new Date(
    date.getFullYear(),
    date.getMonth(),
    date.getDate(),
    0,
    0,
    0,
    0,
  );
}

export function addDaysLocal(date: Date, days: number): Date {
  return new Date(
    date.getFullYear(),
    date.getMonth(),
    date.getDate() + days,
    date.getHours(),
    date.getMinutes(),
    date.getSeconds(),
    date.getMilliseconds(),
  );
}

export function addMonthsLocal(date: Date, months: number): Date {
  const targetMonth = date.getMonth() + months;
  const candidate = new Date(date.getFullYear(), targetMonth, 1);
  const maxDay = new Date(
    candidate.getFullYear(),
    candidate.getMonth() + 1,
    0,
  ).getDate();
  return new Date(
    candidate.getFullYear(),
    candidate.getMonth(),
    Math.min(date.getDate(), maxDay),
    0,
    0,
    0,
    0,
  );
}

export function startOfWeekMonday(date: Date): Date {
  const d = startOfDayLocal(date);
  const day = d.getDay(); // 0=Sun, 1=Mon, ...
  const diff = day === 0 ? -6 : 1 - day;
  return addDaysLocal(d, diff);
}

export function getMonthGridDays(anchor: Date): Date[] {
  const firstOfMonth = new Date(anchor.getFullYear(), anchor.getMonth(), 1);
  const lastOfMonth = new Date(anchor.getFullYear(), anchor.getMonth() + 1, 0);
  const gridStart = startOfWeekMonday(firstOfMonth);
  const gridEndWeekStart = startOfWeekMonday(lastOfMonth);
  const gridEnd = addDaysLocal(gridEndWeekStart, 6);
  const days: Date[] = [];
  let cursor = gridStart;
  while (cursor.getTime() <= gridEnd.getTime()) {
    days.push(cursor);
    cursor = addDaysLocal(cursor, 1);
  }
  return days;
}

export function isSameLocalDay(a: Date, b: Date): boolean {
  return (
    a.getFullYear() === b.getFullYear() &&
    a.getMonth() === b.getMonth() &&
    a.getDate() === b.getDate()
  );
}

export function formatLocalDateKey(date: Date): string {
  const y = String(date.getFullYear()).padStart(4, "0");
  const m = String(date.getMonth() + 1).padStart(2, "0");
  const d = String(date.getDate()).padStart(2, "0");
  return `${y}-${m}-${d}`;
}

export function formatLocalDateTimeInput(date: Date): string {
  const hh = String(date.getHours()).padStart(2, "0");
  const mm = String(date.getMinutes()).padStart(2, "0");
  return `${formatLocalDateKey(date)}T${hh}:${mm}`;
}

export function computeFetchRange(
  view: CalendarViewMode,
  anchor: Date,
): { start: Date; end: Date; startISO: string; endISO: string } {
  if (view === "month") {
    const days = getMonthGridDays(anchor);
    const start = days[0];
    const end = addDaysLocal(days[days.length - 1], 1);
    return {
      start,
      end,
      startISO: start.toISOString(),
      endISO: end.toISOString(),
    };
  }
  if (view === "week") {
    const start = startOfWeekMonday(anchor);
    const end = addDaysLocal(start, 7);
    return {
      start,
      end,
      startISO: start.toISOString(),
      endISO: end.toISOString(),
    };
  }
  if (view === "day") {
    const start = startOfDayLocal(anchor);
    const end = addDaysLocal(start, 1);
    return {
      start,
      end,
      startISO: start.toISOString(),
      endISO: end.toISOString(),
    };
  }
  // agenda: 30-day rolling window from anchor
  const start = startOfDayLocal(anchor);
  const end = addDaysLocal(start, 30);
  return {
    start,
    end,
    startISO: start.toISOString(),
    endISO: end.toISOString(),
  };
}

export function expandEventsToOccurrences(
  events: PeopleEvent[],
  calendarsById: Map<number, MailboxCalendar>,
  defaultCalendarId: number,
  rangeStartMs: number,
  rangeEndMs: number,
  visibleCalendarIds?: Set<number>,
  searchQuery?: string,
): CalendarOccurrence[] {
  const needle = searchQuery?.trim().toLowerCase() ?? "";
  const results: CalendarOccurrence[] = [];

  for (const event of events) {
    const calId = event.calendar_id ?? defaultCalendarId;
    if (visibleCalendarIds && !visibleCalendarIds.has(calId)) {
      continue;
    }
    const color = calendarsById.get(calId)?.color || CALENDAR_COLORS[0];
    const isRecurring = Boolean(event.rrule?.trim());

    if (event.instances && event.instances.length > 0) {
      for (const inst of event.instances) {
        if (inst.status === "cancelled") continue;
        const startMs = Date.parse(inst.starts_at);
        const endMs = Date.parse(inst.ends_at);
        if (!Number.isFinite(startMs) || !Number.isFinite(endMs)) continue;
        if (endMs <= rangeStartMs || startMs >= rangeEndMs) continue;
        const summary = inst.summary || event.summary;
        const description = inst.description ?? event.description ?? "";
        const location = inst.location ?? event.location ?? "";
        if (
          needle &&
          !summary.toLowerCase().includes(needle) &&
          !location.toLowerCase().includes(needle) &&
          !description.toLowerCase().includes(needle)
        ) {
          continue;
        }
        results.push({
          key: `${event.id}:${inst.recurrence_id || inst.starts_at}`,
          event,
          override: inst,
          recurrenceId: inst.recurrence_id || inst.starts_at,
          isRecurring,
          summary,
          description,
          location,
          startsAt: inst.starts_at,
          endsAt: inst.ends_at,
          startMs,
          endMs,
          allDay: inst.all_day,
          status: inst.status || event.status,
          calendarId: calId,
          color,
        });
      }
      continue;
    }

    if (event.occurrences && event.occurrences.length > 0) {
      const baseStart = Date.parse(event.starts_at);
      const baseEnd = Date.parse(event.ends_at);
      const duration = Math.max(60000, baseEnd - baseStart);
      for (const occStart of event.occurrences) {
        const override = event.recurrence_overrides?.find(
          (ov) => ov.recurrence_id === occStart,
        );
        if (override?.status === "cancelled") continue;
        const startsAt = override ? override.starts_at : occStart;
        const startMs = Date.parse(startsAt);
        const endsAt = override
          ? override.ends_at
          : new Date(startMs + duration).toISOString();
        const endMs = Date.parse(endsAt);
        if (!Number.isFinite(startMs) || !Number.isFinite(endMs)) continue;
        if (endMs <= rangeStartMs || startMs >= rangeEndMs) continue;
        const summary = override?.summary || event.summary;
        const description = override?.description ?? event.description ?? "";
        const location = override?.location ?? event.location ?? "";
        if (
          needle &&
          !summary.toLowerCase().includes(needle) &&
          !location.toLowerCase().includes(needle) &&
          !description.toLowerCase().includes(needle)
        ) {
          continue;
        }
        results.push({
          key: `${event.id}:${occStart}`,
          event,
          override,
          recurrenceId: occStart,
          isRecurring,
          summary,
          description,
          location,
          startsAt,
          endsAt,
          startMs,
          endMs,
          allDay: override ? override.all_day : event.all_day,
          status: override?.status || event.status,
          calendarId: calId,
          color,
        });
      }
      continue;
    }

    if (event.status === "cancelled") continue;
    const startMs = Date.parse(event.starts_at);
    const endMs = Date.parse(event.ends_at);
    if (!Number.isFinite(startMs) || !Number.isFinite(endMs)) continue;
    if (endMs <= rangeStartMs || startMs >= rangeEndMs) continue;
    if (
      needle &&
      !event.summary.toLowerCase().includes(needle) &&
      !(event.location ?? "").toLowerCase().includes(needle) &&
      !(event.description ?? "").toLowerCase().includes(needle)
    ) {
      continue;
    }
    results.push({
      key: `${event.id}:${event.starts_at}`,
      event,
      recurrenceId: "",
      isRecurring,
      summary: event.summary,
      description: event.description ?? "",
      location: event.location ?? "",
      startsAt: event.starts_at,
      endsAt: event.ends_at,
      startMs,
      endMs,
      allDay: event.all_day,
      status: event.status,
      calendarId: calId,
      color,
    });
  }

  results.sort((a, b) => {
    if (a.startMs !== b.startMs) return a.startMs - b.startMs;
    if (a.allDay !== b.allDay) return a.allDay ? -1 : 1;
    return b.endMs - b.startMs - (a.endMs - a.startMs);
  });

  return results;
}

export function layoutTimedOccurrences(
  items: CalendarOccurrence[],
  dayStartMs: number,
  dayEndMs: number,
): TimedLayoutBlock[] {
  const spanMs = dayEndMs - dayStartMs;
  if (spanMs <= 0 || items.length === 0) return [];

  const clipped = items
    .map((occ) => {
      const start = Math.max(dayStartMs, occ.startMs);
      const end = Math.min(dayEndMs, Math.max(start + 15 * 60000, occ.endMs));
      return { occ, start, end };
    })
    .filter((entry) => entry.end > entry.start)
    .sort((a, b) => {
      if (a.start !== b.start) return a.start - b.start;
      return b.end - a.end;
    });

  // Partition into overlap clusters
  const clusters: (typeof clipped)[] = [];
  let currentCluster: typeof clipped = [];
  let clusterEnd = -Infinity;

  for (const item of clipped) {
    if (currentCluster.length === 0 || item.start < clusterEnd) {
      currentCluster.push(item);
      clusterEnd = Math.max(clusterEnd, item.end);
    } else {
      clusters.push(currentCluster);
      currentCluster = [item];
      clusterEnd = item.end;
    }
  }
  if (currentCluster.length > 0) {
    clusters.push(currentCluster);
  }

  const output: TimedLayoutBlock[] = [];
  for (const cluster of clusters) {
    const columnEnds: number[] = [];
    const placed: {
      item: (typeof clipped)[number];
      colIndex: number;
    }[] = [];

    for (const item of cluster) {
      let col = columnEnds.findIndex((end) => end <= item.start);
      if (col === -1) {
        col = columnEnds.length;
        columnEnds.push(item.end);
      } else {
        columnEnds[col] = item.end;
      }
      placed.push({ item, colIndex: col });
    }

    const colCount = Math.max(1, columnEnds.length);
    for (const entry of placed) {
      const topPct = ((entry.item.start - dayStartMs) / spanMs) * 100;
      const heightPct = Math.max(
        (15 * 60000 * 100) / spanMs,
        ((entry.item.end - entry.item.start) / spanMs) * 100,
      );
      output.push({
        occurrence: entry.item.occ,
        colIndex: entry.colIndex,
        colCount,
        topPct,
        heightPct,
      });
    }
  }

  return output;
}

export function snapMinutes(minutes: number, step = 15): number {
  const clamped = Math.max(0, Math.min(1440, minutes));
  return Math.round(clamped / step) * step;
}

export function formatHourLabel(hour: number): string {
  return `${String(hour).padStart(2, "0")}:00`;
}
