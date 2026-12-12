import { FormEvent, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Bell, Download, Repeat, Send, Trash2, Users } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { ApiRequestError } from "@/lib/api/client";
import { SyncEditNotice } from "@/features/workspace/sync/sync-edit-notice";
import { useSyncAwareApiError } from "@/features/workspace/sync/use-sync-api-error";
import {
  deletePeopleEvent,
  downloadPeopleFile,
  savePeopleEvent,
  sendPeopleEventInvitations,
  type EventDraft,
  type MailboxCalendar,
  type OccurrenceOverride,
  type PeopleEvent,
} from "@/features/webmail/mailbox-people-api";
import {
  formatZonedInput,
  zonedInputToISO,
} from "@/features/webmail/people-time";
import { WebmailRecipientChips } from "@/features/webmail-next/components/webmail-recipient-chips";
import {
  addDaysToDateKey,
  COMMON_TIMEZONES,
  diffDateKeys,
  formatLocalDateKey,
  formatLocalDateTimeInput,
  getLocalTimezone,
  REMINDER_PRESETS,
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
  defaultRRuleState,
  parseRRule,
  type ParsedRRule,
  type RRuleFreq,
  serializeRRule,
  WEEKDAY_LABEL_KEY,
  WEEKDAYS,
} from "./rrule";

export interface EventModalInitialTarget {
  mode: "create" | "edit";
  event?: PeopleEvent;
  override?: OccurrenceOverride;
  recurrenceId?: string;
  initialStart?: Date;
  initialEnd?: Date;
  initialAllDay?: boolean;
  initialSummary?: string;
  defaultCalendarId?: number;
}

interface CalendarEventModalProps {
  open: boolean;
  target: EventModalInitialTarget | null;
  calendars: MailboxCalendar[];
  onClose: () => void;
  onSaved: (notice: string) => Promise<void> | void;
}

const REPEAT_LABEL_KEY: Record<
  "DAILY" | "WEEKLY" | "MONTHLY" | "YEARLY",
  string
> = {
  DAILY: "people.repeat_daily",
  WEEKLY: "people.repeat_weekly",
  MONTHLY: "people.repeat_monthly",
  YEARLY: "people.repeat_yearly",
};

const EVENT_STATUS_KEY: Record<string, string> = {
  confirmed: "people.status_confirmed",
  tentative: "people.status_tentative",
  cancelled: "people.status_cancelled",
};

const RSVP_LABEL_KEY: Record<string, string> = {
  accepted: "page.webmail.invitation_status_accepted",
  tentative: "page.webmail.invitation_status_tentative",
  declined: "page.webmail.invitation_status_declined",
  "needs-action": "page.webmail.invitation_status_needs-action",
};

function isAmbiguousDstError(err: unknown): boolean {
  if (!(err instanceof ApiRequestError)) return false;
  return /dst|ambiguous|repeated_time/i.test(`${err.code} ${err.message}`);
}

export function CalendarEventModal({
  open,
  target,
  calendars,
  onClose,
  onSaved,
}: CalendarEventModalProps) {
  const { t, i18n } = useTranslation();
  const apiError = useSyncAwareApiError();

  const [calendarId, setCalendarId] = useState<number>(0);
  const [summary, setSummary] = useState("");
  const [allDay, setAllDay] = useState(false);
  const [startInput, setStartInput] = useState("");
  const [endInput, setEndInput] = useState("");
  const [timezone, setTimezone] = useState(getLocalTimezone);
  const [location, setLocation] = useState("");
  const [description, setDescription] = useState("");
  const [status, setStatus] = useState("confirmed");
  const [rruleState, setRruleState] = useState<ParsedRRule>(defaultRRuleState);
  const [clearExceptions, setClearExceptions] = useState(false);
  const [attendees, setAttendees] = useState<string[]>([]);
  const [reminders, setReminders] = useState<number[]>([]);
  const [customReminderInput, setCustomReminderInput] = useState("");
  const [disambiguation, setDisambiguation] = useState<"earlier" | "later">(
    "earlier",
  );
  const [showDstPrompt, setShowDstPrompt] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [deleting, setDeleting] = useState(false);
  const [notifyCancel, setNotifyCancel] = useState(false);
  const [persistedEvent, setPersistedEvent] = useState<PeopleEvent | undefined>(
    undefined,
  );

  const calendarsRef = useRef(calendars);
  calendarsRef.current = calendars;

  const existingEvent = target?.mode === "edit" ? target.event : undefined;
  const activeEvent = persistedEvent ?? existingEvent;
  const occurrenceId = target?.recurrenceId || undefined;

  useEffect(() => {
    if (!open || !target) {
      setPersistedEvent(undefined);
      return;
    }
    setError("");
    setShowDstPrompt(false);
    setDisambiguation("earlier");
    setDeleting(false);
    setNotifyCancel(false);
    setClearExceptions(false);
    setPersistedEvent(target.mode === "edit" ? target.event : undefined);

    const availableCalendars = calendarsRef.current;

    if (target.mode === "create" || !target.event) {
      const tz = getLocalTimezone();
      const baseStart =
        target.initialStart ??
        new Date(Math.ceil(Date.now() / 3600000) * 3600000);
      const baseEnd =
        target.initialEnd ?? new Date(baseStart.getTime() + 3600000);
      const isAllDay = Boolean(target.initialAllDay);
      setCalendarId(target.defaultCalendarId ?? availableCalendars[0]?.id ?? 0);
      setSummary(target.initialSummary ?? "");
      setAllDay(isAllDay);
      setTimezone(tz);
      setStartInput(formatZonedInput(baseStart.toISOString(), tz, isAllDay));
      setEndInput(formatZonedInput(baseEnd.toISOString(), tz, isAllDay));
      setLocation("");
      setDescription("");
      setStatus("confirmed");
      setRruleState(defaultRRuleState());
      setAttendees([]);
      setReminders([]);
      setCustomReminderInput("");
      return;
    }

    const ev = target.event;
    const item = target.override ?? ev;
    const tz = ev.timezone || getLocalTimezone();
    setCalendarId(
      ev.calendar_id ??
        target.defaultCalendarId ??
        availableCalendars[0]?.id ??
        0,
    );
    setSummary(item.summary || "");
    setAllDay(item.all_day);
    setTimezone(tz);
    const startVal = formatZonedInput(item.starts_at, tz, item.all_day);
    const rawEndVal = formatZonedInput(item.ends_at, tz, item.all_day);
    if (item.all_day) {
      const inclusiveEnd =
        rawEndVal > startVal ? addDaysToDateKey(rawEndVal, -1) : startVal;
      setStartInput(startVal);
      setEndInput(inclusiveEnd);
    } else {
      setStartInput(startVal);
      setEndInput(rawEndVal);
    }
    setLocation(item.location ?? "");
    setDescription(item.description ?? "");
    setStatus(item.status || "confirmed");
    setRruleState(
      target.recurrenceId ? defaultRRuleState() : parseRRule(ev.rrule ?? ""),
    );
    setAttendees((ev.attendees ?? []).map((a) => a.email));
    setReminders(ev.reminders ?? []);
    setCustomReminderInput("");
  }, [open, target]);

  useEffect(() => {
    if (open && calendarId === 0 && calendars[0]?.id) {
      setCalendarId(calendars[0].id);
    }
  }, [open, calendarId, calendars]);

  if (!open || !target) return null;

  const formatOccurrenceLabel = (instant: string) => {
    try {
      return new Intl.DateTimeFormat(i18n.language, {
        timeZone: timezone || "UTC",
        dateStyle: "medium",
        timeStyle: "short",
      }).format(new Date(instant));
    } catch {
      return instant;
    }
  };

  const toggleAllDay = (checked: boolean) => {
    setAllDay(checked);
    const startDatePart =
      startInput.slice(0, 10) || formatLocalDateKey(new Date());
    const rawEndDatePart = endInput.slice(0, 10) || startDatePart;
    const endDatePart =
      rawEndDatePart >= startDatePart ? rawEndDatePart : startDatePart;
    if (checked) {
      setStartInput(startDatePart);
      setEndInput(endDatePart);
    } else {
      setStartInput(`${startDatePart}T09:00`);
      setEndInput(`${endDatePart}T10:00`);
    }
  };

  const handleStartInputChange = (nextStart: string) => {
    setStartInput(nextStart);
    if (allDay) {
      if (
        /^\d{4}-\d{2}-\d{2}$/.test(nextStart) &&
        /^\d{4}-\d{2}-\d{2}$/.test(endInput) &&
        nextStart > endInput
      ) {
        const span = Math.max(0, diffDateKeys(startInput, endInput));
        setEndInput(addDaysToDateKey(nextStart, span));
      }
      return;
    }
    const parseLocalDT = (val: string): number => {
      const m = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})$/.exec(val);
      if (!m) return NaN;
      return new Date(
        Number(m[1]),
        Number(m[2]) - 1,
        Number(m[3]),
        Number(m[4]),
        Number(m[5]),
        0,
        0,
      ).getTime();
    };
    const nextStartMs = parseLocalDT(nextStart);
    const prevStartMs = parseLocalDT(startInput);
    const prevEndMs = parseLocalDT(endInput);
    if (
      Number.isFinite(nextStartMs) &&
      Number.isFinite(prevEndMs) &&
      nextStartMs >= prevEndMs
    ) {
      const durationMs =
        Number.isFinite(prevStartMs) && prevEndMs > prevStartMs
          ? prevEndMs - prevStartMs
          : 3600000;
      setEndInput(formatLocalDateTimeInput(new Date(nextStartMs + durationMs)));
    }
  };

  const addCustomReminder = () => {
    const parsed = Math.round(Number(customReminderInput));
    if (!Number.isFinite(parsed) || parsed < 0 || parsed > 40320) return;
    setReminders((prev) =>
      prev.includes(parsed) ? prev : [...prev, parsed].sort((a, b) => a - b),
    );
    setCustomReminderInput("");
  };

  const toggleWeekday = (wd: (typeof WEEKDAYS)[number]) => {
    setRruleState((prev) => {
      const exists = prev.byDay.includes(wd);
      const next = exists
        ? prev.byDay.filter((d) => d !== wd)
        : WEEKDAYS.filter((d) => d === wd || prev.byDay.includes(d));
      return { ...prev, byDay: next };
    });
  };

  const toggleReminderPreset = (minutes: number) => {
    setReminders((prev) =>
      prev.includes(minutes)
        ? prev.filter((m) => m !== minutes)
        : [...prev, minutes].sort((a, b) => a - b),
    );
  };

  const submitSave = async (sendInvites: boolean) => {
    if (busy) return;
    setBusy(true);
    setError("");
    try {
      const startsAt = zonedInputToISO(startInput, timezone, disambiguation);
      const effectiveEndInput = allDay
        ? addDaysToDateKey(endInput, 1)
        : endInput;
      if (allDay && endInput < startInput)
        throw new Error("INVALID_LOCAL_TIME");
      const endsAt = zonedInputToISO(
        effectiveEndInput,
        timezone,
        disambiguation,
      );
      if (endsAt <= startsAt) throw new Error("INVALID_LOCAL_TIME");

      const rrule = occurrenceId
        ? (activeEvent?.rrule ?? "")
        : serializeRRule(rruleState, { preserveExdate: !clearExceptions });

      const draft: EventDraft = {
        ...(calendarId > 0 ? { calendar_id: calendarId } : {}),
        summary: summary.trim(),
        description,
        location,
        starts_at: startsAt,
        ends_at: endsAt,
        all_day: allDay,
        timezone,
        status,
        rrule,
        attendees,
        ...(!occurrenceId ? { reminders: [...new Set(reminders)] } : {}),
        ...(occurrenceId
          ? { recurrence_id: occurrenceId }
          : activeEvent?.recurrence_overrides
            ? {
                recurrence_overrides: clearExceptions
                  ? []
                  : activeEvent.recurrence_overrides,
              }
            : {}),
      };

      const saved = await savePeopleEvent(draft, activeEvent);
      setPersistedEvent(saved);
      await onSaved(t("people.saved"));
      if (sendInvites && attendees.length > 0 && !occurrenceId) {
        const inviteRes = await sendPeopleEventInvitations(
          saved.id,
          saved.version,
        );
        await onSaved(
          t("page.webmail.invitation_sent", {
            count: inviteRes.queued,
          }),
        );
      }
      onClose();
    } catch (err) {
      if (isAmbiguousDstError(err)) {
        setShowDstPrompt(true);
      }
      setError(
        err instanceof Error && err.message === "INVALID_LOCAL_TIME"
          ? t("people.invalid_time")
          : apiError(err),
      );
    } finally {
      setBusy(false);
    }
  };

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    void submitSave(false);
  };

  const handleConfirmDelete = async () => {
    if (!activeEvent || busy) return;
    setBusy(true);
    setError("");
    try {
      await deletePeopleEvent(
        activeEvent,
        occurrenceId,
        !occurrenceId && notifyCancel,
      );
      setDeleting(false);
      await onSaved(t("webmail_next.calendar_deleted"));
      onClose();
    } catch (err) {
      setError(apiError(err));
    } finally {
      setBusy(false);
    }
  };

  const handleExportEvent = async () => {
    if (!activeEvent) return;
    try {
      const safeName =
        (activeEvent.summary || "event")
          .replace(/[^a-zA-Z0-9_-]+/g, "-")
          .replace(/^-|-$/g, "") || "event";
      await downloadPeopleFile(
        `/calendars/events/${activeEvent.id}/ics`,
        `${safeName}.ics`,
      );
    } catch (err) {
      setError(apiError(err));
    }
  };

  const nonPresetReminders = reminders.filter(
    (m) => !REMINDER_PRESETS.some((p) => p.value === m),
  );

  return (
    <>
      <Dialog
        open={open}
        onOpenChange={(next) => {
          if (!next && !busy) onClose();
        }}
      >
        <DialogContent
          data-testid="calendar-event-modal"
          className={`max-h-[90vh] overflow-y-auto sm:max-w-2xl ${calDialogContent}`}
        >
          <DialogHeader className={calDialogHeader}>
            <DialogTitle className={calDialogTitle}>
              {occurrenceId
                ? t("people.edit_occurrence")
                : activeEvent
                  ? t("people.edit_event")
                  : t("webmail_next.calendar_new_event")}
            </DialogTitle>
            {occurrenceId && (
              <DialogDescription className="pt-1 text-xs text-[var(--um-ink-secondary)]">
                {t("people.occurrence_help", {
                  time: formatOccurrenceLabel(occurrenceId),
                })}
              </DialogDescription>
            )}
          </DialogHeader>

          <form onSubmit={handleSubmit} className="space-y-4 px-5 pb-0 pt-4">
            <SyncEditNotice calendarId={calendarId} />
            {/* Title */}
            <label className="grid gap-1 text-xs font-medium text-[var(--um-ink-secondary)]">
              {t("webmail_next.calendar_event_summary")}
              <Input
                value={summary}
                required
                maxLength={500}
                onChange={(e) => setSummary(e.target.value)}
                className="border-[var(--um-border-strong)] bg-[var(--um-ground)] text-sm shadow-none"
              />
            </label>

            {/* Calendar selector & All-day */}
            <div className="grid gap-3 sm:grid-cols-2 items-end">
              {calendars.length > 0 && (
                <div className="grid gap-1 text-xs font-medium text-[var(--um-ink-secondary)]">
                  <span>{t("webmail_next.calendar_belong")}</span>
                  <Select
                    value={String(calendarId)}
                    disabled={Boolean(occurrenceId)}
                    onValueChange={(val) => setCalendarId(Number(val))}
                  >
                    <SelectTrigger
                      aria-label={t("webmail_next.calendar_belong")}
                      className="h-9 border-[var(--um-border-strong)] bg-[var(--um-ground)] px-2.5 text-xs shadow-none"
                    >
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      {calendars.map((cal) => (
                        <SelectItem key={cal.id} value={String(cal.id)}>
                          {cal.name}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </div>
              )}

              <label className="flex h-9 items-center gap-2 text-xs font-medium text-[var(--um-ink-secondary)] cursor-pointer">
                <Switch checked={allDay} onCheckedChange={toggleAllDay} />
                <span>{t("people.all_day")}</span>
              </label>
            </div>

            {/* Starts / Ends */}
            <div className="grid gap-3 sm:grid-cols-2">
              <label className="grid gap-1 text-xs font-medium text-[var(--um-ink-secondary)]">
                {t("people.starts")}
                <Input
                  type={allDay ? "date" : "datetime-local"}
                  value={startInput}
                  required
                  onChange={(e) => handleStartInputChange(e.target.value)}
                  className="border-[var(--um-border-strong)] bg-[var(--um-ground)] text-xs shadow-none"
                />
              </label>
              <label className="grid gap-1 text-xs font-medium text-[var(--um-ink-secondary)]">
                {t("people.ends")}
                <Input
                  type={allDay ? "date" : "datetime-local"}
                  value={endInput}
                  required
                  onChange={(e) => setEndInput(e.target.value)}
                  className="border-[var(--um-border-strong)] bg-[var(--um-ground)] text-xs shadow-none"
                />
              </label>
            </div>

            {/* Timezone & Status */}
            <div className="grid gap-3 sm:grid-cols-2">
              <label className="grid gap-1 text-xs font-medium text-[var(--um-ink-secondary)]">
                {t("people.timezone")}
                <Input
                  value={timezone}
                  list="um-calendar-timezones"
                  required
                  maxLength={100}
                  onChange={(e) => setTimezone(e.target.value)}
                  className="border-[var(--um-border-strong)] bg-[var(--um-ground)] text-xs shadow-none"
                />
                <datalist id="um-calendar-timezones">
                  {COMMON_TIMEZONES.map((tz) => (
                    <option key={tz} value={tz} />
                  ))}
                </datalist>
              </label>

              <div className="grid gap-1 text-xs font-medium text-[var(--um-ink-secondary)]">
                <span>{t("people.event_status")}</span>
                <Select value={status} onValueChange={setStatus}>
                  <SelectTrigger
                    aria-label={t("people.event_status")}
                    className="h-9 border-[var(--um-border-strong)] bg-[var(--um-ground)] px-2.5 text-xs shadow-none"
                  >
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {(["confirmed", "tentative", "cancelled"] as const).map(
                      (st) => (
                        <SelectItem key={st} value={st}>
                          {t(EVENT_STATUS_KEY[st])}
                        </SelectItem>
                      ),
                    )}
                  </SelectContent>
                </Select>
              </div>
            </div>

            {/* Conditional DST Disambiguation (shown only on ambiguous/DST conflict) */}
            {showDstPrompt && (
              <div
                data-testid="dst-disambiguation-field"
                className="grid gap-1 rounded-lg border border-[var(--um-warning-border)] bg-[var(--um-warning-fill)] p-3 text-xs font-medium text-[var(--um-warning-text)]"
              >
                <span>{t("people.repeated_time")}</span>
                <Select
                  value={disambiguation}
                  onValueChange={(val) =>
                    setDisambiguation(val as "earlier" | "later")
                  }
                >
                  <SelectTrigger
                    aria-label={t("people.repeated_time")}
                    className="h-8 border-[var(--um-border-strong)] bg-[var(--um-ground)] px-2 text-xs text-[var(--um-ink)]"
                  >
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="earlier">
                      {t("people.earlier")}
                    </SelectItem>
                    <SelectItem value="later">{t("people.later")}</SelectItem>
                  </SelectContent>
                </Select>
              </div>
            )}

            {/* Full RRULE Recurrence Editor */}
            {!occurrenceId && (
              <div className="space-y-3 rounded-xl border border-[var(--um-border)] bg-[var(--um-surface-subtle)] p-3">
                <div className="flex items-center gap-2 text-xs font-semibold text-[var(--um-ink)]">
                  <Repeat className="h-3.5 w-3.5 text-[var(--um-ink-muted)]" />
                  <span>{t("people.repeat")}</span>
                </div>

                <div className="grid gap-3 sm:grid-cols-2">
                  <label className="grid gap-1 text-xs font-medium">
                    {t("people.repeat")}
                    <select
                      aria-label={t("people.repeat")}
                      value={rruleState.freq}
                      onChange={(e) => {
                        const freq = e.target.value as RRuleFreq;
                        setRruleState((prev) => ({
                          ...prev,
                          freq,
                          isCustom: freq === "CUSTOM",
                        }));
                      }}
                      className="h-9 rounded-lg border border-[var(--um-border-strong)] bg-[var(--um-ground)] px-3 text-xs text-[var(--um-ink)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--brand-primary)]"
                    >
                      <option value="">{t("people.no_repeat")}</option>
                      {(["DAILY", "WEEKLY", "MONTHLY", "YEARLY"] as const).map(
                        (freq) => (
                          <option key={freq} value={freq}>
                            {t(REPEAT_LABEL_KEY[freq])}
                          </option>
                        ),
                      )}
                      {rruleState.isCustom && (
                        <option value="CUSTOM">
                          {t("people.custom_repeat")}
                        </option>
                      )}
                    </select>
                  </label>

                  {rruleState.freq && rruleState.freq !== "CUSTOM" && (
                    <label className="grid gap-1 text-xs font-medium">
                      {t("people.interval")}
                      <Input
                        type="number"
                        min={1}
                        max={366}
                        value={rruleState.interval}
                        onChange={(e) =>
                          setRruleState((prev) => ({
                            ...prev,
                            interval: Math.max(1, Number(e.target.value) || 1),
                          }))
                        }
                        className="h-8 border-[var(--um-border-strong)] bg-[var(--um-ground)] text-xs shadow-none"
                      />
                    </label>
                  )}
                </div>

                {rruleState.freq === "WEEKLY" && (
                  <div className="flex flex-wrap gap-1.5">
                    {WEEKDAYS.map((wd) => {
                      const active = rruleState.byDay.includes(wd);
                      return (
                        <Button
                          key={wd}
                          type="button"
                          size="sm"
                          variant={active ? "default" : "outline"}
                          data-testid={`rrule-weekday-${wd}`}
                          aria-pressed={active}
                          onClick={() => toggleWeekday(wd)}
                          className={`h-7 rounded-md px-2.5 py-1 text-xs font-medium transition-colors ${
                            active
                              ? "border-[var(--um-cta)] bg-[var(--um-cta)] text-[var(--um-cta-foreground)] hover:bg-[var(--um-cta-hover)]"
                              : "border-[var(--um-border)] bg-[var(--um-surface)] text-[var(--um-ink-secondary)] hover:bg-[var(--um-row-hover)]"
                          }`}
                        >
                          {t(WEEKDAY_LABEL_KEY[wd])}
                        </Button>
                      );
                    })}
                  </div>
                )}

                {rruleState.freq && rruleState.freq !== "CUSTOM" && (
                  <div className="grid gap-3 sm:grid-cols-2 items-end">
                    <div className="grid gap-1 text-xs font-medium">
                      <span>{t("webmail_next.calendar_repeat_end")}</span>
                      <Select
                        value={rruleState.endMode}
                        onValueChange={(val) =>
                          setRruleState((prev) => ({
                            ...prev,
                            endMode: val as "never" | "until" | "count",
                            untilDate:
                              val === "until" && !prev.untilDate
                                ? startInput.slice(0, 10) ||
                                  formatLocalDateKey(new Date())
                                : prev.untilDate,
                          }))
                        }
                      >
                        <SelectTrigger
                          aria-label={t("webmail_next.calendar_repeat_end")}
                          className="h-8 border-[var(--um-border-strong)] bg-[var(--um-ground)] px-2 text-xs"
                        >
                          <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                          <SelectItem value="never">
                            {t("webmail_next.calendar_repeat_never")}
                          </SelectItem>
                          <SelectItem value="until">
                            {t("webmail_next.calendar_repeat_until")}
                          </SelectItem>
                          <SelectItem value="count">
                            {t("webmail_next.calendar_repeat_count")}
                          </SelectItem>
                        </SelectContent>
                      </Select>
                    </div>

                    {rruleState.endMode === "until" && (
                      <Input
                        type="date"
                        aria-label={t("webmail_next.calendar_repeat_until")}
                        value={rruleState.untilDate}
                        onChange={(e) =>
                          setRruleState((prev) => ({
                            ...prev,
                            untilDate: e.target.value,
                          }))
                        }
                        required
                        className="h-8 border-[var(--um-border-strong)] bg-[var(--um-ground)] text-xs shadow-none"
                      />
                    )}

                    {rruleState.endMode === "count" && (
                      <Input
                        type="number"
                        aria-label={t("webmail_next.calendar_repeat_count")}
                        min={1}
                        max={400}
                        value={rruleState.count}
                        onChange={(e) =>
                          setRruleState((prev) => ({
                            ...prev,
                            count: Math.max(
                              1,
                              Math.min(400, Number(e.target.value) || 1),
                            ),
                          }))
                        }
                        required
                        className="h-8 border-[var(--um-border-strong)] bg-[var(--um-ground)] text-xs shadow-none"
                      />
                    )}
                  </div>
                )}

                {rruleState.freq === "CUSTOM" && (
                  <p className="font-mono text-[11px] text-[var(--um-ink-secondary)] break-all">
                    {rruleState.originalRule}
                  </p>
                )}

                {Boolean(
                  activeEvent?.recurrence_overrides?.length ||
                  rruleState.extraParts.length > 0 ||
                  rruleState.isCustom,
                ) && (
                  <label className="flex items-start gap-2 text-xs text-[var(--um-ink-secondary)] cursor-pointer">
                    <Checkbox
                      checked={clearExceptions}
                      onCheckedChange={(checked) =>
                        setClearExceptions(checked === true)
                      }
                    />
                    <span>{t("people.clear_exceptions")}</span>
                  </label>
                )}
              </div>
            )}

            {/* Location */}
            <label className="grid gap-1 text-xs font-medium text-[var(--um-ink-secondary)]">
              {t("people.location")}
              <Input
                maxLength={500}
                value={location}
                onChange={(e) => setLocation(e.target.value)}
                className="border-[var(--um-border-strong)] bg-[var(--um-ground)] text-xs shadow-none"
              />
            </label>

            {/* Human-Friendly Reminder Presets */}
            {!occurrenceId && (
              <div className="space-y-2 rounded-xl border border-[var(--um-border)] bg-[var(--um-surface-subtle)] p-3">
                <div className="flex items-center gap-2 text-xs font-semibold text-[var(--um-ink)]">
                  <Bell className="h-3.5 w-3.5 text-[var(--um-ink-muted)]" />
                  <span>{t("webmail_next.calendar_reminders")}</span>
                </div>
                <div className="flex flex-wrap gap-1.5">
                  <Button
                    type="button"
                    size="sm"
                    variant={reminders.length === 0 ? "default" : "outline"}
                    aria-pressed={reminders.length === 0}
                    onClick={() => setReminders([])}
                    className={`h-7 rounded-full px-2.5 py-1 text-xs font-medium transition-colors ${
                      reminders.length === 0
                        ? "border-[var(--um-cta)] bg-[var(--um-cta)] text-[var(--um-cta-foreground)] hover:bg-[var(--um-cta-hover)]"
                        : "border-[var(--um-border)] bg-[var(--um-surface)] text-[var(--um-ink-secondary)] hover:bg-[var(--um-row-hover)]"
                    }`}
                  >
                    {t("webmail_next.calendar_reminder_none")}
                  </Button>
                  {REMINDER_PRESETS.map((preset) => {
                    const active = reminders.includes(preset.value);
                    return (
                      <Button
                        key={preset.value}
                        type="button"
                        size="sm"
                        variant={active ? "default" : "outline"}
                        aria-pressed={active}
                        onClick={() => toggleReminderPreset(preset.value)}
                        className={`h-7 rounded-full px-2.5 py-1 text-xs font-medium transition-colors ${
                          active
                            ? "border-[var(--um-cta)] bg-[var(--um-cta)] text-[var(--um-cta-foreground)] hover:bg-[var(--um-cta-hover)]"
                            : "border-[var(--um-border)] bg-[var(--um-surface)] text-[var(--um-ink-secondary)] hover:bg-[var(--um-row-hover)]"
                        }`}
                      >
                        {t(preset.labelKey)}
                      </Button>
                    );
                  })}
                  {nonPresetReminders.map((val) => (
                    <Button
                      key={val}
                      type="button"
                      size="sm"
                      variant="default"
                      aria-pressed={true}
                      onClick={() => toggleReminderPreset(val)}
                      className="h-7 rounded-full border border-[var(--um-cta)] bg-[var(--um-cta)] px-2.5 py-1 text-xs font-medium text-[var(--um-cta-foreground)] hover:bg-[var(--um-cta-hover)]"
                    >
                      {t("reminders.minutes", { number: val })}
                    </Button>
                  ))}
                </div>
                <div className="flex items-center gap-2 pt-1">
                  <Input
                    type="number"
                    min={0}
                    max={40320}
                    value={customReminderInput}
                    onChange={(e) => setCustomReminderInput(e.target.value)}
                    onKeyDown={(e) => {
                      if (e.key === "Enter") {
                        e.preventDefault();
                        addCustomReminder();
                      }
                    }}
                    placeholder={t(
                      "webmail_next.calendar_reminder_custom_minutes",
                    )}
                    aria-label={t(
                      "webmail_next.calendar_reminder_custom_minutes",
                    )}
                    data-testid="input-custom-reminder"
                    className="h-7 w-40 border-[var(--um-border-strong)] bg-[var(--um-ground)] text-xs shadow-none"
                  />
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    data-testid="btn-add-custom-reminder"
                    disabled={customReminderInput.trim() === ""}
                    onClick={addCustomReminder}
                    className="h-7 border-[var(--um-border)] bg-[var(--um-surface)] px-2.5 text-xs hover:bg-[var(--um-row-hover)]"
                  >
                    {t("webmail_next.calendar_reminder_add")}
                  </Button>
                </div>
              </div>
            )}

            {/* Attendees via WebmailRecipientChips + Stored RSVP Badges */}
            {!occurrenceId && (
              <div className="space-y-2 rounded-xl border border-[var(--um-border)] bg-[var(--um-surface-subtle)] p-3">
                <WebmailRecipientChips
                  label={t("webmail_next.calendar_attendees_label")}
                  recipients={attendees}
                  onChange={setAttendees}
                  testId="calendar-attendees-input"
                />

                {Boolean(activeEvent?.attendees?.length) && (
                  <div className="space-y-1 pt-1">
                    <div className="flex items-center gap-1.5 text-[11px] font-medium text-[var(--um-ink-secondary)]">
                      <Users className="h-3 w-3" />
                      <span>{t("page.webmail.invitation_attendees")}</span>
                    </div>
                    <div className="flex flex-wrap gap-1.5">
                      {activeEvent!.attendees.map((att) => {
                        const statusKey =
                          RSVP_LABEL_KEY[att.partstat] ??
                          RSVP_LABEL_KEY["needs-action"];
                        return (
                          <span
                            key={att.email}
                            className="inline-flex items-center gap-1.5 rounded-md bg-[var(--um-surface-muted)] px-1.5 py-0.5 text-[11px] text-[var(--um-ink)]"
                          >
                            <span>{att.email}</span>
                            <span className="text-[var(--um-ink-secondary)]">
                              · {t(statusKey)}
                            </span>
                          </span>
                        );
                      })}
                    </div>
                  </div>
                )}
              </div>
            )}

            {/* Description */}
            <label className="grid gap-1 text-xs font-medium text-[var(--um-ink-secondary)]">
              {t("people.description")}
              <textarea
                maxLength={8000}
                value={description}
                onChange={(e) => setDescription(e.target.value)}
                className="min-h-20 w-full rounded-lg border border-[var(--um-border-strong)] bg-[var(--um-ground)] px-3 py-2 text-xs text-[var(--um-ink)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--brand-primary)]"
              />
            </label>

            {error && (
              <p
                role="alert"
                className="rounded-lg border border-[var(--um-danger-border)] bg-[var(--um-danger-fill-soft)] px-3 py-2 text-xs text-[var(--um-danger-text)]"
              >
                {error}
              </p>
            )}

            <DialogFooter className="-mx-5 flex flex-wrap items-center justify-between gap-2 border-t border-[var(--um-border)] px-5 py-3 sm:justify-between sm:space-x-0">
              <div className="flex flex-wrap items-center gap-2">
                {activeEvent && (
                  <>
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      disabled={busy}
                      onClick={() => void handleExportEvent()}
                      className={calSecondaryBtn}
                    >
                      <Download className="mr-1.5 h-3.5 w-3.5" />
                      {t("webmail_next.calendar_export_event")}
                    </Button>
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      disabled={busy}
                      onClick={() => setDeleting(true)}
                      className="h-8 rounded-lg border-[var(--um-danger-border)] bg-[var(--um-surface)] text-xs text-[var(--um-danger-text)] shadow-none hover:bg-[var(--um-danger-fill-soft)] hover:text-[var(--um-danger-text)]"
                    >
                      <Trash2 className="mr-1.5 h-3.5 w-3.5" />
                      {t(
                        occurrenceId
                          ? "people.cancel_occurrence"
                          : "action.delete",
                      )}
                    </Button>
                  </>
                )}
              </div>

              <div className="flex flex-wrap items-center gap-2">
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  disabled={busy}
                  onClick={onClose}
                  className={calSecondaryBtn}
                >
                  {t("action.cancel")}
                </Button>
                <Button
                  type="submit"
                  size="sm"
                  disabled={busy || !summary.trim()}
                  className={calPrimaryBtn}
                >
                  {t("action.save")}
                </Button>
                {!occurrenceId && attendees.length > 0 && (
                  <Button
                    type="button"
                    size="sm"
                    disabled={busy || !summary.trim()}
                    onClick={() => void submitSave(true)}
                    className={calSecondaryBtn}
                  >
                    <Send className="mr-1.5 h-3.5 w-3.5" />
                    {t("webmail_next.calendar_save_send")}
                  </Button>
                )}
              </div>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* Delete Confirmation Dialog */}
      <Dialog open={deleting} onOpenChange={setDeleting}>
        <DialogContent className={`sm:max-w-md ${calDialogContent}`}>
          <DialogHeader className={calDialogHeader}>
            <DialogTitle className={calDialogTitle}>
              {t(
                occurrenceId
                  ? "people.cancel_occurrence"
                  : "people.delete_event",
              )}
            </DialogTitle>
            <DialogDescription className="pt-1 text-xs text-[var(--um-ink-secondary)]">
              {t(
                occurrenceId
                  ? "people.cancel_occurrence_help"
                  : "people.delete_event_help",
              )}
            </DialogDescription>
          </DialogHeader>

          {!occurrenceId && Boolean(activeEvent?.attendees?.length) && (
            <label className="flex items-center gap-2 px-5 pt-4 text-xs text-[var(--um-ink)]">
              <Checkbox
                checked={notifyCancel}
                onCheckedChange={(checked) => setNotifyCancel(checked === true)}
              />
              <span>{t("people.notify_cancel")}</span>
            </label>
          )}

          <DialogFooter className={`mt-4 ${calDialogFooter}`}>
            <Button
              type="button"
              variant="outline"
              disabled={busy}
              onClick={() => setDeleting(false)}
              className={calSecondaryBtn}
            >
              {t("action.cancel")}
            </Button>
            <Button
              type="button"
              variant="destructive"
              disabled={busy}
              onClick={() => void handleConfirmDelete()}
            >
              {t(occurrenceId ? "people.cancel_occurrence" : "action.delete")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}
