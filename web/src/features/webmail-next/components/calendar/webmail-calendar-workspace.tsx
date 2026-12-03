import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  useInfiniteQuery,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import {
  ArrowLeft,
  Calendar as CalendarIcon,
  ChevronLeft,
  ChevronRight,
  Download,
  PanelLeft,
  Plus,
  Search,
  Upload,
} from "lucide-react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import {
  createPeopleCalendar,
  deletePeopleCalendar,
  deletePeopleEvent,
  downloadPeopleFile,
  peopleCalendars,
  peopleEvents,
  savePeopleEvent,
  updatePeopleCalendar,
  type CalendarDraft,
  type MailboxCalendar,
  type PeopleEvent,
} from "@/features/webmail/mailbox-people-api";
import {
  addDaysLocal,
  addMonthsLocal,
  type CalendarOccurrence,
  type CalendarViewMode,
  computeFetchRange,
  expandEventsToOccurrences,
  startOfWeekMonday,
} from "./calendar-utils";
import { CalendarSidebar } from "./calendar-sidebar";
import { CalendarMonthView } from "./calendar-month-view";
import { CalendarTimeGrid } from "./calendar-time-grid";
import { CalendarAgendaView } from "./calendar-agenda-view";
import {
  CalendarEventModal,
  type EventModalInitialTarget,
} from "./calendar-event-modal";
import { CalendarImportModal } from "./calendar-import-modal";
import {
  CalendarRecurrencePrompt,
  type RecurrenceScope,
} from "./calendar-recurrence-prompt";

interface WebmailCalendarWorkspaceProps {
  onBackToMail: () => void;
  initialView?: CalendarViewMode;
}

type PendingRecurrenceAction =
  | { kind: "edit"; occ: CalendarOccurrence }
  | { kind: "delete"; occ: CalendarOccurrence }
  | {
      kind: "reschedule";
      occ: CalendarOccurrence;
      newStartMs: number;
      newEndMs: number;
    };

const VIEW_MODES: readonly {
  id: CalendarViewMode;
  labelKey: string;
}[] = [
  { id: "month", labelKey: "webmail_next.calendar_view_month" },
  { id: "week", labelKey: "webmail_next.calendar_view_week" },
  { id: "day", labelKey: "webmail_next.calendar_view_day" },
  { id: "agenda", labelKey: "webmail_next.calendar_view_agenda" },
];

export function WebmailCalendarWorkspace({
  onBackToMail,
  initialView = "month",
}: WebmailCalendarWorkspaceProps) {
  const { t, i18n } = useTranslation();
  const cache = useQueryClient();
  const apiError = useApiErrorMessage();

  const [view, setView] = useState<CalendarViewMode>(initialView);
  const [anchorDate, setAnchorDate] = useState<Date>(() => new Date());
  const [sidebarOpen, setSidebarOpen] = useState(true);
  const [searchInput, setSearchInput] = useState("");
  const [debouncedSearch, setDebouncedSearch] = useState("");
  const [visibleCalendarIds, setVisibleCalendarIds] = useState<Set<number>>(
    () => new Set(),
  );
  const knownCalendarIdsRef = useRef<Set<number>>(new Set());

  const [modalTarget, setModalTarget] =
    useState<EventModalInitialTarget | null>(null);
  const [importOpen, setImportOpen] = useState(false);
  const [pendingRecurrence, setPendingRecurrence] =
    useState<PendingRecurrenceAction | null>(null);
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState("");
  const [error, setError] = useState("");

  useEffect(() => {
    const timer = window.setTimeout(() => {
      setDebouncedSearch(searchInput.trim());
    }, 220);
    return () => window.clearTimeout(timer);
  }, [searchInput]);

  const calendarsQuery = useQuery({
    queryKey: ["people-calendars"],
    queryFn: ({ signal }) => peopleCalendars(signal),
    retry: false,
  });

  const calendars: MailboxCalendar[] = useMemo(
    () => calendarsQuery.data?.calendars ?? [],
    [calendarsQuery.data],
  );

  useEffect(() => {
    if (calendars.length === 0) return;
    const newlyDiscovered = calendars.filter(
      (c) => !knownCalendarIdsRef.current.has(c.id),
    );
    if (newlyDiscovered.length === 0) return;
    for (const cal of newlyDiscovered) {
      knownCalendarIdsRef.current.add(cal.id);
    }
    setVisibleCalendarIds((prev) => {
      const next = new Set(prev);
      for (const cal of newlyDiscovered) {
        next.add(cal.id);
      }
      return next;
    });
  }, [calendars]);

  const calendarsById = useMemo(() => {
    const map = new Map<number, MailboxCalendar>();
    for (const cal of calendars) map.set(cal.id, cal);
    return map;
  }, [calendars]);

  const defaultCalendarId = useMemo(
    () => calendars.find((c) => c.is_default)?.id ?? calendars[0]?.id ?? 0,
    [calendars],
  );

  const range = useMemo(
    () => computeFetchRange(view, anchorDate),
    [view, anchorDate],
  );

  const eventsQuery = useInfiniteQuery({
    queryKey: ["people-events", range.startISO, range.endISO, debouncedSearch],
    queryFn: ({ pageParam, signal }) =>
      peopleEvents(range.startISO, range.endISO, pageParam, {
        ...(debouncedSearch ? { q: debouncedSearch } : {}),
        signal,
      }),
    initialPageParam: 0,
    getNextPageParam: (last) => last.next_cursor || undefined,
  });

  const hasNextPage = eventsQuery.hasNextPage;
  const isFetchingNextPage = eventsQuery.isFetchingNextPage;
  const fetchNextPage = eventsQuery.fetchNextPage;
  useEffect(() => {
    if (hasNextPage && !isFetchingNextPage) {
      void fetchNextPage();
    }
  }, [hasNextPage, isFetchingNextPage, fetchNextPage]);

  const rawEvents: PeopleEvent[] = useMemo(
    () => eventsQuery.data?.pages.flatMap((page) => page.events) ?? [],
    [eventsQuery.data],
  );

  const effectiveVisibleIds = useMemo(() => {
    if (calendars.length === 0) return undefined;
    return visibleCalendarIds;
  }, [calendars.length, visibleCalendarIds]);

  const occurrences = useMemo(
    () =>
      expandEventsToOccurrences(
        rawEvents,
        calendarsById,
        defaultCalendarId,
        range.start.getTime(),
        range.end.getTime(),
        effectiveVisibleIds,
        searchInput,
      ),
    [
      rawEvents,
      calendarsById,
      defaultCalendarId,
      range.start,
      range.end,
      effectiveVisibleIds,
      searchInput,
    ],
  );

  const refreshEvents = useCallback(async () => {
    await cache.invalidateQueries({ queryKey: ["people-events"] });
  }, [cache]);

  const navigateStep = (direction: -1 | 1) => {
    setAnchorDate((prev) => {
      if (view === "month") return addMonthsLocal(prev, direction);
      if (view === "week") return addDaysLocal(prev, direction * 7);
      if (view === "day") return addDaysLocal(prev, direction);
      return addDaysLocal(prev, direction * 30);
    });
  };

  const formattedHeading = useMemo(() => {
    if (view === "month") {
      return new Intl.DateTimeFormat(i18n.language, {
        year: "numeric",
        month: "long",
      }).format(anchorDate);
    }
    if (view === "week") {
      const start = startOfWeekMonday(anchorDate);
      const end = addDaysLocal(start, 6);
      const fmtStart = new Intl.DateTimeFormat(i18n.language, {
        month: "short",
        day: "numeric",
      }).format(start);
      const fmtEnd = new Intl.DateTimeFormat(i18n.language, {
        month: "short",
        day: "numeric",
        year: "numeric",
      }).format(end);
      return `${fmtStart} – ${fmtEnd}`;
    }
    if (view === "day") {
      return new Intl.DateTimeFormat(i18n.language, {
        weekday: "long",
        month: "long",
        day: "numeric",
        year: "numeric",
      }).format(anchorDate);
    }
    const end = addDaysLocal(anchorDate, 29);
    return `${new Intl.DateTimeFormat(i18n.language, {
      month: "short",
      day: "numeric",
    }).format(anchorDate)} – ${new Intl.DateTimeFormat(i18n.language, {
      month: "short",
      day: "numeric",
      year: "numeric",
    }).format(end)}`;
  }, [view, anchorDate, i18n.language]);

  const handleToggleCalendar = (id: number) => {
    setVisibleCalendarIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };

  const handleCreateCalendar = async (draft: CalendarDraft) => {
    const created = await createPeopleCalendar(draft);
    setVisibleCalendarIds((prev) => new Set(prev).add(created.id));
    await cache.invalidateQueries({ queryKey: ["people-calendars"] });
  };

  const handleUpdateCalendar = async (id: number, draft: CalendarDraft) => {
    await updatePeopleCalendar(id, draft);
    await cache.invalidateQueries({ queryKey: ["people-calendars"] });
  };

  const handleDeleteCalendar = async (id: number) => {
    await deletePeopleCalendar(id);
    setVisibleCalendarIds((prev) => {
      const next = new Set(prev);
      next.delete(id);
      return next;
    });
    await Promise.all([
      cache.invalidateQueries({ queryKey: ["people-calendars"] }),
      cache.invalidateQueries({ queryKey: ["people-events"] }),
    ]);
  };

  const commitReschedule = useCallback(
    async (
      occ: CalendarOccurrence,
      newStartMs: number,
      newEndMs: number,
      scope: RecurrenceScope,
    ) => {
      if (busy) return;
      setBusy(true);
      setError("");
      setNotice("");
      try {
        const ev = occ.event;
        const attendeeEmails = (ev.attendees ?? []).map((a) => a.email);
        if (scope === "single" && occ.isRecurring) {
          await savePeopleEvent(
            {
              ...(ev.calendar_id ? { calendar_id: ev.calendar_id } : {}),
              summary: occ.summary,
              description: occ.description,
              location: occ.location,
              starts_at: new Date(newStartMs).toISOString(),
              ends_at: new Date(newEndMs).toISOString(),
              all_day: occ.allDay,
              timezone: ev.timezone || "UTC",
              status: occ.status || ev.status || "confirmed",
              rrule: ev.rrule,
              attendees: attendeeEmails,
              recurrence_id: occ.recurrenceId || occ.startsAt,
            },
            ev,
          );
        } else {
          const deltaStart = newStartMs - occ.startMs;
          const duration = Math.max(60000, newEndMs - newStartMs);
          const baseStart = Date.parse(ev.starts_at) + deltaStart;
          const baseEnd = baseStart + duration;
          await savePeopleEvent(
            {
              ...(ev.calendar_id ? { calendar_id: ev.calendar_id } : {}),
              summary: ev.summary,
              description: ev.description ?? "",
              location: ev.location ?? "",
              starts_at: new Date(baseStart).toISOString(),
              ends_at: new Date(baseEnd).toISOString(),
              all_day: ev.all_day,
              timezone: ev.timezone || "UTC",
              status: ev.status || "confirmed",
              rrule: ev.rrule ?? "",
              attendees: attendeeEmails,
              ...(ev.reminders ? { reminders: ev.reminders } : {}),
              ...(ev.recurrence_overrides
                ? { recurrence_overrides: ev.recurrence_overrides }
                : {}),
            },
            ev,
          );
        }
        await refreshEvents();
        setNotice(t("webmail_next.calendar_rescheduled"));
      } catch (err) {
        setError(apiError(err));
      } finally {
        setBusy(false);
      }
    },
    [apiError, busy, refreshEvents, t],
  );

  const handleSelectOccurrence = useCallback((occ: CalendarOccurrence) => {
    if (occ.isRecurring) {
      setPendingRecurrence({ kind: "edit", occ });
      return;
    }
    setModalTarget({
      mode: "edit",
      event: occ.event,
    });
  }, []);

  const handleDeleteOccurrence = useCallback(
    async (occ: CalendarOccurrence) => {
      if (occ.isRecurring) {
        setPendingRecurrence({ kind: "delete", occ });
        return;
      }
      if (busy) return;
      setBusy(true);
      setError("");
      try {
        await deletePeopleEvent(occ.event);
        await refreshEvents();
        setNotice(t("webmail_next.calendar_rescheduled"));
      } catch (err) {
        setError(apiError(err));
      } finally {
        setBusy(false);
      }
    },
    [apiError, busy, refreshEvents, t],
  );

  const handleRescheduleOccurrence = useCallback(
    (occ: CalendarOccurrence, newStartMs: number, newEndMs: number) => {
      if (occ.isRecurring) {
        setPendingRecurrence({
          kind: "reschedule",
          occ,
          newStartMs,
          newEndMs,
        });
        return;
      }
      void commitReschedule(occ, newStartMs, newEndMs, "series");
    },
    [commitReschedule],
  );

  const handleRecurrenceChoice = async (scope: RecurrenceScope) => {
    const action = pendingRecurrence;
    setPendingRecurrence(null);
    if (!action) return;

    if (action.kind === "edit") {
      if (scope === "single") {
        setModalTarget({
          mode: "edit",
          event: action.occ.event,
          override: action.occ.override ?? {
            recurrence_id: action.occ.recurrenceId || action.occ.startsAt,
            summary: action.occ.summary,
            description: action.occ.description,
            location: action.occ.location,
            starts_at: action.occ.startsAt,
            ends_at: action.occ.endsAt,
            all_day: action.occ.allDay,
            status: action.occ.status,
          },
          recurrenceId: action.occ.recurrenceId || action.occ.startsAt,
        });
      } else {
        setModalTarget({
          mode: "edit",
          event: action.occ.event,
        });
      }
      return;
    }

    if (action.kind === "delete") {
      if (busy) return;
      setBusy(true);
      setError("");
      try {
        await deletePeopleEvent(
          action.occ.event,
          scope === "single"
            ? action.occ.recurrenceId || action.occ.startsAt
            : undefined,
        );
        await refreshEvents();
        setNotice(t("webmail_next.calendar_rescheduled"));
      } catch (err) {
        setError(apiError(err));
      } finally {
        setBusy(false);
      }
      return;
    }

    if (action.kind === "reschedule") {
      await commitReschedule(
        action.occ,
        action.newStartMs,
        action.newEndMs,
        scope,
      );
    }
  };

  const handleCreateAtDate = useCallback(
    (date: Date) => {
      const start = new Date(
        date.getFullYear(),
        date.getMonth(),
        date.getDate(),
        9,
        0,
        0,
        0,
      );
      const end = new Date(
        date.getFullYear(),
        date.getMonth(),
        date.getDate(),
        10,
        0,
        0,
        0,
      );
      setModalTarget({
        mode: "create",
        initialStart: start,
        initialEnd: end,
        defaultCalendarId,
      });
    },
    [defaultCalendarId],
  );

  const handleCreateSlot = useCallback(
    (startDate: Date, endDate: Date) => {
      setModalTarget({
        mode: "create",
        initialStart: startDate,
        initialEnd: endDate,
        defaultCalendarId,
      });
    },
    [defaultCalendarId],
  );

  const handleExportICS = async () => {
    setError("");
    try {
      const params = new URLSearchParams({
        from: range.startISO,
        to: range.endISO,
      });
      if (visibleCalendarIds.size === 1) {
        const [onlyId] = [...visibleCalendarIds];
        if (onlyId > 0) params.set("calendar_id", String(onlyId));
      }
      await downloadPeopleFile(
        `/calendars/export.ics?${params.toString()}`,
        "calendar.ics",
      );
    } catch (err) {
      setError(apiError(err));
    }
  };

  const handleExportSingleEvent = async (eventId: number, summary: string) => {
    setError("");
    try {
      const safeName =
        (summary || "event")
          .replace(/[^a-zA-Z0-9_-]+/g, "-")
          .replace(/^-|-$/g, "") || "event";
      await downloadPeopleFile(
        `/calendars/events/${eventId}/ics`,
        `${safeName}.ics`,
      );
    } catch (err) {
      setError(apiError(err));
    }
  };

  const weekDays = useMemo(() => {
    const monday = startOfWeekMonday(anchorDate);
    return Array.from({ length: 7 }, (_, idx) => addDaysLocal(monday, idx));
  }, [anchorDate]);

  const singleDay = useMemo(() => [anchorDate], [anchorDate]);

  return (
    <section
      data-testid="webmail-calendar-workspace"
      className="flex h-full flex-1 flex-col overflow-hidden bg-[var(--vellum-ground)] text-[var(--vellum-ink)]"
    >
      {/* Top Toolbar */}
      <header className="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--vellum-border)] bg-[var(--vellum-surface-muted)] px-3 py-2 shrink-0">
        <div className="flex flex-wrap items-center gap-2">
          <button
            type="button"
            data-testid="btn-calendar-back-to-mail"
            onClick={onBackToMail}
            className="flex items-center gap-1.5 rounded-md border border-[var(--vellum-border)] bg-[var(--vellum-ground)] px-2.5 py-1.5 text-xs font-medium text-[var(--vellum-ink)] transition-colors hover:bg-[var(--vellum-row-hover)]"
          >
            <ArrowLeft className="h-3.5 w-3.5" />
            <span>{t("people.back_to_mail")}</span>
          </button>

          <button
            type="button"
            aria-label={t("webmail_next.calendar_my_calendars")}
            onClick={() => setSidebarOpen((o) => !o)}
            className="flex h-8 w-8 items-center justify-center rounded-md border border-[var(--vellum-border)] bg-[var(--vellum-ground)] text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-row-hover)] md:hidden"
          >
            <PanelLeft className="h-4 w-4" />
          </button>

          <div className="hidden sm:flex items-center gap-1.5 px-1 text-sm font-semibold text-[var(--vellum-ink)]">
            <CalendarIcon className="h-4 w-4 text-[var(--vellum-ai-accent-strong)]" />
            <span>{t("webmail_next.calendar_title")}</span>
          </div>

          <div className="flex items-center gap-1">
            <Button
              type="button"
              size="sm"
              variant="outline"
              onClick={() => setAnchorDate(new Date())}
              className="h-8 border-[var(--vellum-border)] bg-[var(--vellum-ground)] px-2.5 text-xs font-medium text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)]"
            >
              {t("webmail_next.calendar_today")}
            </Button>
            <button
              type="button"
              data-testid="btn-calendar-prev"
              aria-label={t("page.webmail.prev_page")}
              onClick={() => navigateStep(-1)}
              className="flex h-8 w-8 items-center justify-center rounded-md border border-[var(--vellum-border)] bg-[var(--vellum-ground)] text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-row-hover)] hover:text-[var(--vellum-ink)]"
            >
              <ChevronLeft className="h-4 w-4" />
            </button>
            <button
              type="button"
              data-testid="btn-calendar-next"
              aria-label={t("page.webmail.next_page")}
              onClick={() => navigateStep(1)}
              className="flex h-8 w-8 items-center justify-center rounded-md border border-[var(--vellum-border)] bg-[var(--vellum-ground)] text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-row-hover)] hover:text-[var(--vellum-ink)]"
            >
              <ChevronRight className="h-4 w-4" />
            </button>
          </div>

          <h2
            data-testid="calendar-heading"
            className="px-1 text-sm font-semibold text-[var(--vellum-ink)]"
          >
            {formattedHeading}
          </h2>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {/* Search */}
          <div className="relative w-40 sm:w-48">
            <Search className="pointer-events-none absolute left-2.5 top-2 h-3.5 w-3.5 text-[var(--vellum-ink-secondary)]" />
            <Input
              type="search"
              value={searchInput}
              onChange={(e) => setSearchInput(e.target.value)}
              placeholder={t("webmail_next.calendar_search")}
              aria-label={t("webmail_next.calendar_search")}
              className="h-8 border-[var(--vellum-border)] bg-[var(--vellum-ground)] pl-8 pr-2 text-xs"
            />
          </div>

          {/* 4-View Switcher */}
          <div
            role="tablist"
            aria-label={t("webmail_next.calendar_title")}
            className="flex items-center rounded-lg border border-[var(--vellum-border)] bg-[var(--vellum-ground)] p-0.5 text-xs"
          >
            {VIEW_MODES.map((item) => {
              const active = view === item.id;
              return (
                <button
                  key={item.id}
                  type="button"
                  role="tab"
                  aria-selected={active}
                  data-testid={`calendar-view-tab-${item.id}`}
                  onClick={() => setView(item.id)}
                  className={`rounded-md px-2.5 py-1 font-medium transition-colors ${
                    active
                      ? "bg-[var(--vellum-cta)] text-[var(--vellum-cta-foreground)] shadow-2xs"
                      : "text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)]"
                  }`}
                >
                  {t(item.labelKey)}
                </button>
              );
            })}
          </div>

          {/* Import / Export / New Event */}
          <Button
            type="button"
            size="sm"
            variant="outline"
            onClick={() => setImportOpen(true)}
            className="h-8 border-[var(--vellum-border)] bg-[var(--vellum-ground)] px-2.5 text-xs text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)]"
          >
            <Upload className="mr-1.5 h-3.5 w-3.5" />
            <span className="hidden lg:inline">
              {t("webmail_next.calendar_import_btn")}
            </span>
          </Button>

          <Button
            type="button"
            size="sm"
            variant="outline"
            onClick={() => void handleExportICS()}
            className="h-8 border-[var(--vellum-border)] bg-[var(--vellum-ground)] px-2.5 text-xs text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)]"
          >
            <Download className="mr-1.5 h-3.5 w-3.5" />
            <span className="hidden lg:inline">
              {t("webmail_next.calendar_export_ics")}
            </span>
          </Button>

          <Button
            type="button"
            size="sm"
            data-testid="btn-calendar-new-event"
            onClick={() =>
              setModalTarget({
                mode: "create",
                initialStart: new Date(
                  anchorDate.getFullYear(),
                  anchorDate.getMonth(),
                  anchorDate.getDate(),
                  9,
                  0,
                  0,
                  0,
                ),
                initialEnd: new Date(
                  anchorDate.getFullYear(),
                  anchorDate.getMonth(),
                  anchorDate.getDate(),
                  10,
                  0,
                  0,
                  0,
                ),
                defaultCalendarId,
              })
            }
            className="h-8 bg-[var(--vellum-cta)] px-3 text-xs font-medium text-[var(--vellum-cta-foreground)] hover:bg-[var(--vellum-cta-hover)]"
          >
            <Plus className="mr-1.5 h-3.5 w-3.5" />
            <span>{t("webmail_next.calendar_new_event")}</span>
          </Button>
        </div>
      </header>

      {(error || eventsQuery.error || calendarsQuery.error || notice) && (
        <div className="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--vellum-border)] bg-[var(--vellum-ground)] px-4 py-1.5 text-xs">
          {(error || eventsQuery.error || calendarsQuery.error) && (
            <span role="alert" className="text-[var(--vellum-danger-text)]">
              {error || apiError(eventsQuery.error || calendarsQuery.error)}
            </span>
          )}
          {notice && !error && (
            <span
              role="status"
              className="font-medium text-[var(--vellum-success-text)]"
            >
              {notice}
            </span>
          )}
        </div>
      )}

      {/* Main Split: Left Sidebar + 4-View Surface */}
      <div className="flex flex-1 flex-col md:flex-row overflow-hidden">
        {sidebarOpen && (
          <CalendarSidebar
            selectedDate={anchorDate}
            onSelectDate={(date) => setAnchorDate(date)}
            calendars={calendars}
            visibleCalendarIds={visibleCalendarIds}
            onToggleCalendar={handleToggleCalendar}
            onCreateCalendar={handleCreateCalendar}
            onUpdateCalendar={handleUpdateCalendar}
            onDeleteCalendar={handleDeleteCalendar}
            busy={busy}
          />
        )}

        <main className="flex flex-1 flex-col overflow-hidden">
          {view === "month" && (
            <CalendarMonthView
              anchorDate={anchorDate}
              occurrences={occurrences}
              onCreateAtDate={handleCreateAtDate}
              onSelectOccurrence={handleSelectOccurrence}
              onRescheduleOccurrence={handleRescheduleOccurrence}
            />
          )}

          {view === "week" && (
            <CalendarTimeGrid
              days={weekDays}
              occurrences={occurrences}
              onCreateSlot={handleCreateSlot}
              onSelectOccurrence={handleSelectOccurrence}
              onRescheduleOccurrence={handleRescheduleOccurrence}
            />
          )}

          {view === "day" && (
            <CalendarTimeGrid
              days={singleDay}
              occurrences={occurrences}
              onCreateSlot={handleCreateSlot}
              onSelectOccurrence={handleSelectOccurrence}
              onRescheduleOccurrence={handleRescheduleOccurrence}
            />
          )}

          {view === "agenda" && (
            <CalendarAgendaView
              occurrences={occurrences}
              calendarsById={calendarsById}
              onSelectOccurrence={handleSelectOccurrence}
              onDeleteOccurrence={(occ) => void handleDeleteOccurrence(occ)}
              onExportEvent={(id, summary) =>
                void handleExportSingleEvent(id, summary)
              }
              onCreateNew={() => handleCreateAtDate(anchorDate)}
            />
          )}
        </main>
      </div>

      {/* Create / Edit Event Modal */}
      <CalendarEventModal
        open={Boolean(modalTarget)}
        target={modalTarget}
        calendars={calendars}
        onClose={() => setModalTarget(null)}
        onSaved={async (msg) => {
          setNotice(msg);
          await refreshEvents();
        }}
      />

      {/* Import .ics / .csv Modal */}
      <CalendarImportModal
        open={importOpen}
        onOpenChange={setImportOpen}
        onImported={refreshEvents}
      />

      {/* Recurring Instance Scope Prompt */}
      <CalendarRecurrencePrompt
        open={Boolean(pendingRecurrence)}
        mode={pendingRecurrence?.kind === "delete" ? "delete" : "edit"}
        summary={pendingRecurrence?.occ.summary ?? ""}
        onSelect={(scope) => void handleRecurrenceChoice(scope)}
        onCancel={() => setPendingRecurrence(null)}
      />
    </section>
  );
}
