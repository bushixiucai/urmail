import {
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { CalendarAppDataProvider, type CalendarSourceItem } from "@urmail/sdk";
import { UNSAFE_LocationContext } from "react-router-dom";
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
  MoreHorizontal,
  PanelLeft,
  Plus,
  Search,
  Upload,
  X,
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
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Input } from "@/components/ui/input";
import { ConfirmDialog } from "@/components/ui/notice-dialog";
import { useSyncAwareApiError } from "@/features/workspace/sync/use-sync-api-error";
import { workspaceKeys } from "@/lib/query/workspace-keys";
import { getMailboxAddress } from "@/features/webmail/mailbox-api";
import {
  createPeopleCalendar,
  deletePeopleCalendar,
  deletePeopleEvent,
  downloadPeopleFile,
  peopleCalendars,
  peopleEvents,
  rsvpPeopleEvent,
  savePeopleEvent,
  updatePeopleCalendar,
  type CalendarDraft,
  type MailboxCalendar,
  type PeopleEvent,
} from "@/features/webmail/mailbox-people-api";
import {
  addDaysLocal,
  addDaysToDateKey,
  addMonthsLocal,
  type CalendarOccurrence,
  type CalendarViewMode,
  computeFetchRange,
  expandEventsToOccurrences,
  formatLocalDateKey,
  loadWeekStartPreference,
  safeFormatDate,
  saveWeekStartPreference,
  startOfDayLocal,
  startOfWeek,
  type WeekStartDay,
} from "./calendar-utils";
import { CalendarSidebar } from "./calendar-sidebar";
import {
  calDialogContent,
  calDialogFooter,
  calDialogHeader,
  calDialogTitle,
  calGhostBtn,
  calInput,
  calPrimaryBtn,
  calSecondaryBtn,
  calSegGroup,
  calSegItem,
  calSegItemActive,
  calSegItemIdle,
} from "./calendar-styles";
import { CalendarMonthView } from "./calendar-month-view";
import { CalendarTimeGrid } from "./calendar-time-grid";
import { CalendarAgendaView } from "./calendar-agenda-view";
import {
  CalendarEventModal,
  type EventModalInitialTarget,
} from "./calendar-event-modal";
import { CalendarEventPreview } from "./calendar-event-preview";
import {
  isSourceWritable,
  useDAVSources,
} from "@/features/workspace/dav-sources";
import { CalendarImportModal } from "./calendar-import-modal";
import {
  CalendarRecurrencePrompt,
  type RecurrenceScope,
} from "./calendar-recurrence-prompt";
import { parseRRule, serializeRRule } from "./rrule";

interface WebmailCalendarWorkspaceProps {
  onBackToMail: () => void;
  initialView?: CalendarViewMode;
  hideBackToMail?: boolean;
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

function WebmailCalendarWorkspaceDefault({
  onBackToMail,
  initialView = "month",
  hideBackToMail = false,
}: WebmailCalendarWorkspaceProps) {
  const { t, i18n } = useTranslation();
  const cache = useQueryClient();
  const apiError = useSyncAwareApiError();
  const locationCtx = useContext(UNSAFE_LocationContext);
  const mailboxScope = (getMailboxAddress() || "").toLowerCase();
  const { data: sourceData } = useDAVSources();
  const readOnlyCalendars = useMemo(
    () =>
      new Set(
        sourceData?.sources
          .filter(
            // M5：只有服务端声明「当前可写」的来源集合才可编辑；其余保持只读镜像。
            (source) => source.kind === "calendar" && !isSourceWritable(source),
          )
          .map((source) => source.collection_id),
      ),
    [sourceData],
  );

  const initialSearchParams = useMemo(() => {
    const search =
      locationCtx?.location.search ??
      (typeof window !== "undefined" ? window.location.search : "");
    return new URLSearchParams(search);
  }, [locationCtx?.location.search]);

  const [view, setView] = useState<CalendarViewMode>(initialView);
  const [anchorDate, setAnchorDate] = useState<Date>(() => {
    const dateParam = initialSearchParams.get("date")?.trim();
    if (dateParam && /^\d{4}-\d{2}-\d{2}$/.test(dateParam)) {
      const [y, m, d] = dateParam.split("-").map(Number);
      const parsed = new Date(y, m - 1, d);
      if (!Number.isNaN(parsed.getTime())) return parsed;
    }
    return new Date();
  });
  const [weekStartsOn, setWeekStartsOn] = useState<WeekStartDay>(
    loadWeekStartPreference,
  );
  const [sidebarOpen, setSidebarOpen] = useState(() =>
    typeof window !== "undefined" ? window.innerWidth >= 768 : true,
  );
  const [searchInput, setSearchInput] = useState("");
  const [debouncedSearch, setDebouncedSearch] = useState("");
  const [visibleCalendarIds, setVisibleCalendarIds] = useState<Set<number>>(
    () => new Set(),
  );
  const knownCalendarIdsRef = useRef<Set<number>>(new Set());

  const [previewOccurrence, setPreviewOccurrence] =
    useState<CalendarOccurrence | null>(null);
  const [modalTarget, setModalTarget] =
    useState<EventModalInitialTarget | null>(null);
  const [importOpen, setImportOpen] = useState(false);
  const [pendingRecurrence, setPendingRecurrence] =
    useState<PendingRecurrenceAction | null>(null);
  const [deleteConfirmTarget, setDeleteConfirmTarget] =
    useState<CalendarOccurrence | null>(null);
  const [notifyCancelOnDelete, setNotifyCancelOnDelete] = useState(false);
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState("");
  const [error, setError] = useState("");

  useEffect(() => {
    const timer = window.setTimeout(() => {
      setDebouncedSearch(searchInput.trim());
    }, 220);
    return () => window.clearTimeout(timer);
  }, [searchInput]);

  useEffect(() => {
    if (!notice) return;
    const timer = window.setTimeout(() => {
      setNotice("");
    }, 5000);
    return () => window.clearTimeout(timer);
  }, [notice]);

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
  const writableCalendars = useMemo(
    () => calendars.filter((calendar) => !readOnlyCalendars.has(calendar.id)),
    [calendars, readOnlyCalendars],
  );

  const defaultCalendarId = useMemo(
    () =>
      writableCalendars.find((c) => c.is_default)?.id ??
      writableCalendars[0]?.id ??
      0,
    [writableCalendars],
  );

  const effectiveView: CalendarViewMode = debouncedSearch ? "agenda" : view;

  const range = useMemo(() => {
    if (debouncedSearch) {
      const base = startOfDayLocal(anchorDate);
      const start = addDaysLocal(base, -180);
      const end = addDaysLocal(base, 180);
      return {
        start,
        end,
        startISO: start.toISOString(),
        endISO: end.toISOString(),
      };
    }
    return computeFetchRange(view, anchorDate, weekStartsOn);
  }, [view, anchorDate, weekStartsOn, debouncedSearch]);

  const handleWeekStartsOnChange = useCallback((next: WeekStartDay) => {
    setWeekStartsOn(next);
    saveWeekStartPreference(next);
  }, []);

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

  const nativeOccurrences = useMemo(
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

  const occurrences = nativeOccurrences;

  const calendarSources = useMemo(() => {
    const base: CalendarSourceItem[] = calendars.map((cal) => ({
      id: String(cal.id),
      name: cal.name,
      color: cal.color,
      visible: visibleCalendarIds.has(cal.id),
    }));
    return base;
  }, [calendars, visibleCalendarIds]);

  const eventDateKeys = useMemo(() => {
    const keys = new Set<string>();
    for (const occ of occurrences) {
      let cursor = startOfDayLocal(new Date(occ.startMs));
      const endLimit = Math.min(occ.endMs, cursor.getTime() + 60 * 86400000);
      while (cursor.getTime() < endLimit) {
        keys.add(formatLocalDateKey(cursor));
        cursor = addDaysLocal(cursor, 1);
      }
      if (occ.endMs <= occ.startMs) {
        keys.add(formatLocalDateKey(cursor));
      }
    }
    return keys;
  }, [occurrences]);

  const refreshEvents = useCallback(async () => {
    await Promise.all([
      cache.invalidateQueries({ queryKey: ["people-events"] }),
      cache.invalidateQueries({ queryKey: workspaceKeys.events(mailboxScope) }),
    ]);
  }, [cache, mailboxScope]);

  const navigateStep = useCallback(
    (direction: -1 | 1) => {
      setAnchorDate((prev) => {
        if (view === "month") return addMonthsLocal(prev, direction);
        if (view === "week") return addDaysLocal(prev, direction * 7);
        if (view === "day") return addDaysLocal(prev, direction);
        return addDaysLocal(prev, direction * 30);
      });
    },
    [view],
  );

  const formattedHeading = useMemo(() => {
    if (view === "month") {
      return safeFormatDate(anchorDate, i18n.language, {
        year: "numeric",
        month: "long",
      });
    }
    if (view === "week") {
      const start = startOfWeek(anchorDate, weekStartsOn);
      const end = addDaysLocal(start, 6);
      const fmtStart = safeFormatDate(start, i18n.language, {
        month: "short",
        day: "numeric",
      });
      const fmtEnd = safeFormatDate(end, i18n.language, {
        month: "short",
        day: "numeric",
        year: "numeric",
      });
      return `${fmtStart} – ${fmtEnd}`;
    }
    if (view === "day") {
      return safeFormatDate(anchorDate, i18n.language, {
        weekday: "long",
        month: "long",
        day: "numeric",
        year: "numeric",
      });
    }
    const end = addDaysLocal(anchorDate, 29);
    return `${safeFormatDate(anchorDate, i18n.language, {
      month: "short",
      day: "numeric",
    })} – ${safeFormatDate(end, i18n.language, {
      month: "short",
      day: "numeric",
      year: "numeric",
    })}`;
  }, [view, anchorDate, weekStartsOn, i18n.language]);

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
    if (readOnlyCalendars.has(id)) return;
    await updatePeopleCalendar(id, draft);
    await cache.invalidateQueries({ queryKey: ["people-calendars"] });
  };

  const handleDeleteCalendar = async (id: number) => {
    if (readOnlyCalendars.has(id)) return;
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
        if (
          scope === "following" &&
          occ.isRecurring &&
          ev.sync &&
          occ.startMs > Date.parse(ev.starts_at)
        ) {
          // 可写来源上的日历：一次提交「此次及之后」，由服务端截断旧系列并新建后续系列（只经一次确认）；
          // 编辑结果不携带 recurrence_overrides。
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
              rrule: ev.rrule ?? "",
              attendees: attendeeEmails,
              ...(ev.reminders ? { reminders: ev.reminders } : {}),
              recurrence_id: occ.recurrenceId || occ.startsAt,
              scope: "thisandfuture",
            },
            ev,
          );
          await refreshEvents();
          setNotice(t("webmail_next.calendar_rescheduled"));
          return;
        }
        if (scope === "following" && occ.isRecurring) {
          const evStartMs = Date.parse(ev.starts_at);
          if (occ.startMs > evStartMs) {
            const parsedRule = parseRRule(ev.rrule ?? "");
            if (parsedRule.freq && parsedRule.freq !== "CUSTOM") {
              const prevDayKey = addDaysToDateKey(
                formatLocalDateKey(new Date(occ.startMs)),
                -1,
              );
              const truncatedRule = serializeRRule({
                ...parsedRule,
                endMode: "until",
                untilDate: prevDayKey,
              });
              await savePeopleEvent(
                {
                  ...(ev.calendar_id ? { calendar_id: ev.calendar_id } : {}),
                  summary: ev.summary,
                  description: ev.description ?? "",
                  location: ev.location ?? "",
                  starts_at: ev.starts_at,
                  ends_at: ev.ends_at,
                  all_day: ev.all_day,
                  timezone: ev.timezone || "UTC",
                  status: ev.status || "confirmed",
                  rrule: truncatedRule,
                  attendees: attendeeEmails,
                  ...(ev.reminders ? { reminders: ev.reminders } : {}),
                },
                ev,
              );
              await savePeopleEvent({
                ...(ev.calendar_id ? { calendar_id: ev.calendar_id } : {}),
                summary: occ.summary,
                description: occ.description,
                location: occ.location,
                starts_at: new Date(newStartMs).toISOString(),
                ends_at: new Date(newEndMs).toISOString(),
                all_day: occ.allDay,
                timezone: ev.timezone || "UTC",
                status: occ.status || ev.status || "confirmed",
                rrule: ev.rrule ?? "",
                attendees: attendeeEmails,
                ...(ev.reminders ? { reminders: ev.reminders } : {}),
              });
              await refreshEvents();
              setNotice(t("webmail_next.calendar_rescheduled"));
              return;
            }
          }
        }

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
    setPreviewOccurrence(occ);
  }, []);

  const handleEditOccurrence = useCallback(
    (occ: CalendarOccurrence) => {
      if (readOnlyCalendars.has(occ.calendarId)) {
        setPreviewOccurrence(occ);
        return;
      }
      if (occ.isRecurring) {
        setPendingRecurrence({ kind: "edit", occ });
        return;
      }
      setModalTarget({
        mode: "edit",
        event: occ.event,
      });
    },
    [readOnlyCalendars],
  );

  const handleDeleteOccurrence = useCallback(
    (occ: CalendarOccurrence) => {
      if (readOnlyCalendars.has(occ.calendarId)) return;
      if (occ.isRecurring) {
        setPendingRecurrence({ kind: "delete", occ });
        return;
      }
      setNotifyCancelOnDelete(false);
      setDeleteConfirmTarget(occ);
    },
    [readOnlyCalendars],
  );

  const handleConfirmNonRecurringDelete = useCallback(async () => {
    if (!deleteConfirmTarget || busy) return;
    setBusy(true);
    setError("");
    try {
      await deletePeopleEvent(
        deleteConfirmTarget.event,
        undefined,
        notifyCancelOnDelete,
      );
      setDeleteConfirmTarget(null);
      await refreshEvents();
      setNotice(t("webmail_next.calendar_deleted"));
    } catch (err) {
      setError(apiError(err));
    } finally {
      setBusy(false);
    }
  }, [
    apiError,
    busy,
    deleteConfirmTarget,
    notifyCancelOnDelete,
    refreshEvents,
    t,
  ]);

  const handleQuickRsvp = useCallback(
    async (
      occ: CalendarOccurrence,
      partstat: "accepted" | "tentative" | "declined",
    ) => {
      if (busy) return;
      setBusy(true);
      setError("");
      try {
        const updatedEvent = await rsvpPeopleEvent(
          occ.event.id,
          partstat,
          occ.event.version,
        );
        await refreshEvents();
        setPreviewOccurrence((prev) =>
          prev && prev.key === occ.key
            ? {
                ...prev,
                event: updatedEvent ?? prev.event,
              }
            : prev,
        );
        setNotice(t("invitation.applied"));
      } catch (err) {
        setError(apiError(err));
      } finally {
        setBusy(false);
      }
    },
    [apiError, busy, refreshEvents, t],
  );

  const newParamConsumedRef = useRef(false);
  useEffect(() => {
    if (newParamConsumedRef.current) return;
    if (initialSearchParams.get("new") !== "1") return;
    newParamConsumedRef.current = true;
    const title = initialSearchParams.get("title")?.trim() || undefined;
    const start = new Date(Math.ceil(Date.now() / 3600000) * 3600000);
    const end = new Date(start.getTime() + 3600000);
    setModalTarget({
      mode: "create",
      initialStart: start,
      initialEnd: end,
      initialSummary: title,
      defaultCalendarId,
    });
  }, [initialSearchParams, defaultCalendarId]);

  const eventParamConsumedRef = useRef(false);
  useEffect(() => {
    if (eventParamConsumedRef.current || eventsQuery.isLoading) return;
    const eventIdRaw = initialSearchParams.get("event")?.trim() || "";
    if (!eventIdRaw || !/^\d+$/.test(eventIdRaw)) return;
    const targetId = Number(eventIdRaw);
    const matched = occurrences.find((occ) => occ.event.id === targetId);
    if (matched) {
      eventParamConsumedRef.current = true;
      setPreviewOccurrence(matched);
    }
  }, [initialSearchParams, occurrences, eventsQuery.isLoading]);

  const handleRescheduleOccurrence = useCallback(
    (occ: CalendarOccurrence, newStartMs: number, newEndMs: number) => {
      if (readOnlyCalendars.has(occ.calendarId)) return;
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
    [commitReschedule, readOnlyCalendars],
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
        if (
          scope === "following" &&
          action.occ.startMs > Date.parse(action.occ.event.starts_at)
        ) {
          const ev = action.occ.event;
          const parsedRule = parseRRule(ev.rrule ?? "");
          if (parsedRule.freq && parsedRule.freq !== "CUSTOM") {
            const prevDayKey = addDaysToDateKey(
              formatLocalDateKey(new Date(action.occ.startMs)),
              -1,
            );
            const truncatedRule = serializeRRule({
              ...parsedRule,
              endMode: "until",
              untilDate: prevDayKey,
            });
            await savePeopleEvent(
              {
                ...(ev.calendar_id ? { calendar_id: ev.calendar_id } : {}),
                summary: ev.summary,
                description: ev.description ?? "",
                location: ev.location ?? "",
                starts_at: ev.starts_at,
                ends_at: ev.ends_at,
                all_day: ev.all_day,
                timezone: ev.timezone || "UTC",
                status: ev.status || "confirmed",
                rrule: truncatedRule,
                attendees: (ev.attendees ?? []).map((a) => a.email),
                ...(ev.reminders ? { reminders: ev.reminders } : {}),
              },
              ev,
            );
            await refreshEvents();
            setNotice(t("webmail_next.calendar_deleted"));
            return;
          }
        }
        await deletePeopleEvent(
          action.occ.event,
          scope === "single"
            ? action.occ.recurrenceId || action.occ.startsAt
            : undefined,
        );
        await refreshEvents();
        setNotice(t("webmail_next.calendar_deleted"));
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

  const handleCreateAllDay = useCallback(
    (date: Date) => {
      setModalTarget({
        mode: "create",
        initialStart: date,
        initialEnd: date,
        initialAllDay: true,
        defaultCalendarId,
      });
    },
    [defaultCalendarId],
  );

  // Keyboard shortcuts when no modal/input is focused
  useEffect(() => {
    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.metaKey || e.ctrlKey || e.altKey) return;
      if (
        modalTarget ||
        importOpen ||
        pendingRecurrence ||
        deleteConfirmTarget ||
        previewOccurrence
      ) {
        return;
      }
      const target = e.target as HTMLElement | null;
      if (
        target &&
        (target.tagName === "INPUT" ||
          target.tagName === "TEXTAREA" ||
          target.tagName === "SELECT" ||
          target.isContentEditable)
      ) {
        return;
      }
      switch (e.key) {
        case "t":
          e.preventDefault();
          setAnchorDate(new Date());
          break;
        case "m":
          e.preventDefault();
          setView("month");
          break;
        case "w":
          e.preventDefault();
          setView("week");
          break;
        case "d":
          e.preventDefault();
          setView("day");
          break;
        case "a":
          e.preventDefault();
          setView("agenda");
          break;
        case "ArrowLeft":
          e.preventDefault();
          navigateStep(-1);
          break;
        case "ArrowRight":
          e.preventDefault();
          navigateStep(1);
          break;
        case "c":
          e.preventDefault();
          handleCreateAtDate(anchorDate);
          break;
      }
    };
    window.addEventListener("keydown", handleKeyDown);
    return () => window.removeEventListener("keydown", handleKeyDown);
  }, [
    anchorDate,
    deleteConfirmTarget,
    handleCreateAtDate,
    importOpen,
    modalTarget,
    navigateStep,
    pendingRecurrence,
    previewOccurrence,
  ]);

  const handleExportICS = async () => {
    setError("");
    try {
      const visibleList = [...visibleCalendarIds].filter((id) => id > 0);
      if (
        visibleList.length > 0 &&
        calendars.length > 0 &&
        visibleList.length < calendars.length
      ) {
        for (const calId of visibleList) {
          const calName =
            calendarsById.get(calId)?.name?.replace(/[^a-zA-Z0-9_-]+/g, "-") ||
            `calendar-${calId}`;
          const params = new URLSearchParams({ calendar_id: String(calId) });
          await downloadPeopleFile(
            `/calendars/export.ics?${params.toString()}`,
            `${calName}.ics`,
          );
        }
        return;
      }
      await downloadPeopleFile("/calendars/export.ics", "calendar.ics");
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
    const start = startOfWeek(anchorDate, weekStartsOn);
    return Array.from({ length: 7 }, (_, idx) => addDaysLocal(start, idx));
  }, [anchorDate, weekStartsOn]);

  const singleDay = useMemo(() => [anchorDate], [anchorDate]);

  return (
    <CalendarAppDataProvider
      calendars={{
        calendars: calendarSources,
        activeCalendarId: defaultCalendarId ? String(defaultCalendarId) : null,
        isLoading: calendarsQuery.isLoading,
      }}
      events={{
        events: occurrences.map((occ) => ({
          uid: occ.event.uid || occ.key,
          calendar_id: String(occ.calendarId),
          summary: occ.summary,
          description: occ.description,
          location: occ.location,
          start: occ.startsAt,
          end: occ.endsAt,
          all_day: occ.allDay,
        })),
        selectedEvent: previewOccurrence
          ? {
              uid: previewOccurrence.event.uid || previewOccurrence.key,
              calendar_id: String(previewOccurrence.calendarId),
              summary: previewOccurrence.summary,
              description: previewOccurrence.description,
              location: previewOccurrence.location,
              start: previewOccurrence.startsAt,
              end: previewOccurrence.endsAt,
              all_day: previewOccurrence.allDay,
            }
          : null,
        rangeStart: range.startISO,
        rangeEnd: range.endISO,
        isLoading: eventsQuery.isLoading,
        refresh: () => void eventsQuery.refetch(),
      }}
    >
      <section
        data-testid="webmail-calendar-workspace"
        className="flex h-full flex-1 flex-col overflow-hidden bg-[var(--um-ground)] text-[var(--um-ink)]"
      >
        {/* Top Toolbar */}
        <header className="flex min-w-0 shrink-0 flex-wrap items-center justify-between gap-2 border-b border-[var(--um-border)] bg-[var(--um-ground)] px-3 py-2.5 md:px-4">
          <div className="flex flex-wrap items-center gap-2 min-w-0">
            {!hideBackToMail && (
              <Button
                type="button"
                size="sm"
                variant="outline"
                data-testid="btn-calendar-back-to-mail"
                onClick={onBackToMail}
                className={`${calGhostBtn} gap-1.5`}
              >
                <ArrowLeft className="h-3.5 w-3.5" />
                <span>{t("people.back_to_mail")}</span>
              </Button>
            )}

            <Button
              type="button"
              size="icon"
              variant="ghost"
              data-testid="btn-calendar-toggle-sidebar"
              aria-label={t("webmail_next.calendar_my_calendars")}
              aria-expanded={sidebarOpen}
              onClick={() => setSidebarOpen((o) => !o)}
              className={`${calGhostBtn} w-8 px-0`}
            >
              <PanelLeft className="h-4 w-4" />
            </Button>

            <div className="hidden sm:flex items-center gap-1.5 px-1 text-[var(--um-ink)]">
              <CalendarIcon className="h-4 w-4 text-[var(--um-ink-muted)]" />
              <h1 className="text-base font-semibold tracking-[-0.02em]">
                {t("webmail_next.calendar_title")}
              </h1>
            </div>

            <div className="flex items-center gap-1">
              <Button
                type="button"
                size="sm"
                variant="outline"
                onClick={() => setAnchorDate(new Date())}
                className={calSecondaryBtn}
              >
                {t("webmail_next.calendar_today")}
              </Button>
              <Button
                type="button"
                size="icon"
                variant="ghost"
                data-testid="btn-calendar-prev"
                aria-label={t("page.webmail.prev_page")}
                onClick={() => navigateStep(-1)}
                className={`${calGhostBtn} w-8 px-0`}
              >
                <ChevronLeft className="h-4 w-4" />
              </Button>
              <Button
                type="button"
                size="icon"
                variant="ghost"
                data-testid="btn-calendar-next"
                aria-label={t("page.webmail.next_page")}
                onClick={() => navigateStep(1)}
                className={`${calGhostBtn} w-8 px-0`}
              >
                <ChevronRight className="h-4 w-4" />
              </Button>
            </div>

            <h2
              data-testid="calendar-heading"
              className="px-1 text-[17px] font-semibold tabular-nums tracking-[-0.02em] text-[var(--um-ink)]"
            >
              {formattedHeading}
            </h2>
          </div>

          <div className="flex flex-wrap items-center gap-1.5 sm:gap-2 min-w-0">
            {/* Search */}
            <div className="relative w-28 sm:w-32 xl:w-44">
              <Search className="pointer-events-none absolute left-2.5 top-2.5 h-3.5 w-3.5 text-[var(--um-ink-muted)]" />
              <Input
                type="search"
                value={searchInput}
                onChange={(e) => setSearchInput(e.target.value)}
                placeholder={t("webmail_next.calendar_search")}
                aria-label={t("webmail_next.calendar_search")}
                className={`${calInput} h-8 pl-8 pr-2 text-xs`}
              />
            </div>

            {/* 4-View Switcher */}
            <div
              role="tablist"
              aria-label={t("webmail_next.calendar_title")}
              className={calSegGroup}
            >
              {VIEW_MODES.map((item) => {
                const active = view === item.id;
                return (
                  <Button
                    key={item.id}
                    type="button"
                    size="sm"
                    variant="ghost"
                    role="tab"
                    aria-selected={active}
                    data-testid={`calendar-view-tab-${item.id}`}
                    onClick={() => setView(item.id)}
                    className={`${calSegItem} px-2.5 sm:px-3 ${active ? calSegItemActive : calSegItemIdle}`}
                  >
                    {t(item.labelKey)}
                  </Button>
                );
              })}
            </div>

            {/* Import / Export (hidden on < sm, collapsed into dropdown) */}
            <Button
              type="button"
              size="sm"
              variant="outline"
              onClick={() => setImportOpen(true)}
              className={`hidden sm:inline-flex ${calSecondaryBtn}`}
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
              className={`hidden sm:inline-flex ${calSecondaryBtn}`}
            >
              <Download className="mr-1.5 h-3.5 w-3.5" />
              <span className="hidden lg:inline">
                {t("webmail_next.calendar_export_ics")}
              </span>
            </Button>

            {/* Compact mobile Import/Export dropdown (< sm) */}
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button
                  type="button"
                  size="icon"
                  variant="outline"
                  aria-label={t("workspace.nav.more")}
                  className={`${calSecondaryBtn} w-8 px-0 sm:hidden`}
                >
                  <MoreHorizontal className="h-4 w-4" />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                <DropdownMenuItem onClick={() => setImportOpen(true)}>
                  <Upload className="mr-2 h-3.5 w-3.5" />
                  {t("webmail_next.calendar_import_btn")}
                </DropdownMenuItem>
                <DropdownMenuItem onClick={() => void handleExportICS()}>
                  <Download className="mr-2 h-3.5 w-3.5" />
                  {t("webmail_next.calendar_export_ics")}
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>

            <Button
              type="button"
              size="sm"
              data-testid="btn-calendar-new-event"
              aria-label={t("webmail_next.calendar_new_event")}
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
              className={`${calPrimaryBtn} px-2.5 sm:px-3`}
            >
              <Plus className="h-3.5 w-3.5 sm:mr-1.5" />
              <span className="hidden sm:inline">
                {t("webmail_next.calendar_new_event")}
              </span>
            </Button>
          </div>
        </header>

        {(error || eventsQuery.error || calendarsQuery.error || notice) && (
          <div
            data-testid="calendar-status-banner"
            className="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--um-border)] bg-[var(--um-surface)] px-4 py-1.5 text-xs"
          >
            <div className="min-w-0 flex-1">
              {(error || eventsQuery.error || calendarsQuery.error) && (
                <span role="alert" className="text-[var(--um-danger-text)]">
                  {error || apiError(eventsQuery.error || calendarsQuery.error)}
                </span>
              )}
              {notice && !error && (
                <span
                  role="status"
                  className="font-medium text-[var(--um-success-text)]"
                >
                  {notice}
                </span>
              )}
            </div>
            {(notice || error) && (
              <Button
                type="button"
                size="icon"
                variant="ghost"
                data-testid="btn-calendar-dismiss-notice"
                aria-label={t("action.close")}
                onClick={() => {
                  setNotice("");
                  setError("");
                }}
                className="h-5 w-5 shrink-0 text-[var(--um-ink-secondary)] hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)]"
              >
                <X className="h-3.5 w-3.5" />
              </Button>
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
              weekStartsOn={weekStartsOn}
              onWeekStartsOnChange={handleWeekStartsOnChange}
              eventDateKeys={eventDateKeys}
              busy={busy}
              onClose={() => setSidebarOpen(false)}
            />
          )}

          <div className="flex flex-1 flex-col overflow-hidden">
            {effectiveView === "month" && (
              <CalendarMonthView
                anchorDate={anchorDate}
                occurrences={occurrences}
                weekStartsOn={weekStartsOn}
                onCreateAtDate={handleCreateAtDate}
                onSelectOccurrence={handleSelectOccurrence}
                onDoubleClickOccurrence={handleEditOccurrence}
                onRescheduleOccurrence={handleRescheduleOccurrence}
                selectedKey={previewOccurrence?.key ?? null}
              />
            )}

            {effectiveView === "week" && (
              <CalendarTimeGrid
                days={weekDays}
                occurrences={occurrences}
                onCreateSlot={handleCreateSlot}
                onCreateAllDay={handleCreateAllDay}
                onSelectOccurrence={handleSelectOccurrence}
                onDoubleClickOccurrence={handleEditOccurrence}
                onRescheduleOccurrence={handleRescheduleOccurrence}
                selectedKey={previewOccurrence?.key ?? null}
              />
            )}

            {effectiveView === "day" && (
              <CalendarTimeGrid
                days={singleDay}
                occurrences={occurrences}
                onCreateSlot={handleCreateSlot}
                onCreateAllDay={handleCreateAllDay}
                onSelectOccurrence={handleSelectOccurrence}
                onDoubleClickOccurrence={handleEditOccurrence}
                onRescheduleOccurrence={handleRescheduleOccurrence}
                selectedKey={previewOccurrence?.key ?? null}
              />
            )}

            {effectiveView === "agenda" && (
              <CalendarAgendaView
                occurrences={occurrences}
                calendarsById={calendarsById}
                onSelectOccurrence={handleSelectOccurrence}
                onEditOccurrence={handleEditOccurrence}
                onDeleteOccurrence={handleDeleteOccurrence}
                onExportEvent={(id, summary) =>
                  void handleExportSingleEvent(id, summary)
                }
                onCreateNew={() => handleCreateAtDate(anchorDate)}
                selectedKey={previewOccurrence?.key ?? null}
              />
            )}
          </div>
        </div>

        {/* Single-click Event Preview Popover */}
        <CalendarEventPreview
          occurrence={previewOccurrence}
          calendarsById={calendarsById}
          readOnly={Boolean(
            previewOccurrence &&
            readOnlyCalendars.has(previewOccurrence.calendarId),
          )}
          busy={busy}
          onClose={() => setPreviewOccurrence(null)}
          onEdit={handleEditOccurrence}
          onDelete={handleDeleteOccurrence}
          onQuickRsvp={handleQuickRsvp}
        />

        {/* Create / Edit Event Modal */}
        <CalendarEventModal
          open={Boolean(modalTarget)}
          target={modalTarget}
          calendars={writableCalendars}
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
          calendars={writableCalendars}
          defaultCalendarId={defaultCalendarId}
        />

        {/* Delete Confirmation for Non-Recurring Events */}
        {deleteConfirmTarget &&
          !deleteConfirmTarget.event.attendees?.length && (
            <ConfirmDialog
              open={Boolean(deleteConfirmTarget)}
              onOpenChange={(next) => {
                if (!next && !busy) setDeleteConfirmTarget(null);
              }}
              title={t("people.delete_event")}
              description={t("people.delete_event_help")}
              confirmLabel={t("action.delete")}
              destructive
              onConfirm={handleConfirmNonRecurringDelete}
            />
          )}

        {deleteConfirmTarget &&
          Boolean(deleteConfirmTarget.event.attendees?.length) && (
            <Dialog
              open={Boolean(deleteConfirmTarget)}
              onOpenChange={(next) => {
                if (!next && !busy) setDeleteConfirmTarget(null);
              }}
            >
              <DialogContent
                data-testid="calendar-delete-confirm-dialog"
                className={`sm:max-w-md ${calDialogContent}`}
              >
                <DialogHeader className={calDialogHeader}>
                  <DialogTitle className={calDialogTitle}>
                    {t("people.delete_event")}
                  </DialogTitle>
                  <DialogDescription className="pt-1 text-xs text-[var(--um-ink-secondary)]">
                    {t("people.delete_event_help")}
                  </DialogDescription>
                </DialogHeader>
                <label className="flex items-center gap-2 px-5 pt-4 text-xs text-[var(--um-ink)]">
                  <Checkbox
                    checked={notifyCancelOnDelete}
                    onCheckedChange={(checked) =>
                      setNotifyCancelOnDelete(checked === true)
                    }
                  />
                  <span>{t("people.notify_cancel")}</span>
                </label>
                <DialogFooter className={`mt-4 ${calDialogFooter}`}>
                  <Button
                    type="button"
                    variant="outline"
                    disabled={busy}
                    onClick={() => setDeleteConfirmTarget(null)}
                    className={calSecondaryBtn}
                  >
                    {t("action.cancel")}
                  </Button>
                  <Button
                    type="button"
                    variant="destructive"
                    disabled={busy}
                    onClick={() => void handleConfirmNonRecurringDelete()}
                  >
                    {t("action.delete")}
                  </Button>
                </DialogFooter>
              </DialogContent>
            </Dialog>
          )}

        {/* Recurring Instance Scope Prompt */}
        <CalendarRecurrencePrompt
          open={Boolean(pendingRecurrence)}
          mode={pendingRecurrence?.kind === "delete" ? "delete" : "edit"}
          summary={pendingRecurrence?.occ.summary ?? ""}
          onSelect={(scope) => void handleRecurrenceChoice(scope)}
          onCancel={() => setPendingRecurrence(null)}
        />
      </section>
    </CalendarAppDataProvider>
  );
}

export function WebmailCalendarWorkspace(props: WebmailCalendarWorkspaceProps) {
  const Template = WebmailCalendarWorkspaceDefault;
  // M5：通知二次确认对话框与撤销条的宿主由 App 级的全局宿主提供（见 SyncConfirmHostGate），
  // 令牌 / 密码只存在于宿主的 React 状态。
  return <Template {...props} />;
}
