import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  Check,
  ChevronLeft,
  ChevronRight,
  Copy,
  Link2,
  Pencil,
  Plus,
  Trash2,
} from "lucide-react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import type {
  CalendarDraft,
  MailboxCalendar,
} from "@/features/webmail/mailbox-people-api";
import {
  addMonthsLocal,
  CALENDAR_COLORS,
  COMMON_TIMEZONES,
  formatLocalDateKey,
  getLocalTimezone,
  getMonthGridDays,
  getWeekdayHeaderKeys,
  isSameLocalDay,
  safeFormatDate,
  type WeekStartDay,
} from "./calendar-utils";

interface CalendarSidebarProps {
  selectedDate: Date;
  onSelectDate: (date: Date) => void;
  calendars: MailboxCalendar[];
  visibleCalendarIds: Set<number>;
  onToggleCalendar: (id: number) => void;
  onCreateCalendar: (draft: CalendarDraft) => Promise<void>;
  onUpdateCalendar: (id: number, draft: CalendarDraft) => Promise<void>;
  onDeleteCalendar: (id: number) => Promise<void>;
  weekStartsOn?: WeekStartDay;
  onWeekStartsOnChange?: (value: WeekStartDay) => void;
  eventDateKeys?: Set<string>;
  busy?: boolean;
}

export function CalendarSidebar({
  selectedDate,
  onSelectDate,
  calendars,
  visibleCalendarIds,
  onToggleCalendar,
  onCreateCalendar,
  onUpdateCalendar,
  onDeleteCalendar,
  weekStartsOn = "monday",
  onWeekStartsOnChange,
  eventDateKeys,
  busy = false,
}: CalendarSidebarProps) {
  const { t, i18n } = useTranslation();
  const apiError = useApiErrorMessage();
  const [miniMonth, setMiniMonth] = useState(
    () => new Date(selectedDate.getFullYear(), selectedDate.getMonth(), 1),
  );
  const [editorOpen, setEditorOpen] = useState(false);
  const [editingCal, setEditingCal] = useState<MailboxCalendar | null>(null);
  const [calName, setCalName] = useState("");
  const [calTimezone, setCalTimezone] = useState(getLocalTimezone);
  const [calColor, setCalColor] = useState<string>(CALENDAR_COLORS[0]);
  const [calSaving, setCalSaving] = useState(false);
  const [calError, setCalError] = useState("");
  const [deleteTarget, setDeleteTarget] = useState<MailboxCalendar | null>(
    null,
  );
  const [copiedCaldav, setCopiedCaldav] = useState(false);

  const caldavUrl =
    typeof window !== "undefined"
      ? `${window.location.origin}/caldav/`
      : "/caldav/";

  const handleCopyCaldav = async () => {
    try {
      await navigator.clipboard?.writeText(caldavUrl);
      setCopiedCaldav(true);
      window.setTimeout(() => setCopiedCaldav(false), 1800);
    } catch {
      // Clipboard unavailable in restricted/test contexts
    }
  };

  useEffect(() => {
    setMiniMonth(
      new Date(selectedDate.getFullYear(), selectedDate.getMonth(), 1),
    );
  }, [selectedDate]);

  const today = new Date();
  const miniDays = getMonthGridDays(miniMonth, weekStartsOn);
  const weekdayHeaderKeys = getWeekdayHeaderKeys(weekStartsOn);
  const miniTitle = safeFormatDate(miniMonth, i18n.language, {
    year: "numeric",
    month: "long",
  });

  const openCreateModal = () => {
    setEditingCal(null);
    setCalName("");
    setCalTimezone(getLocalTimezone());
    setCalColor(CALENDAR_COLORS[calendars.length % CALENDAR_COLORS.length]);
    setCalError("");
    setEditorOpen(true);
  };

  const openEditModal = (cal: MailboxCalendar) => {
    setEditingCal(cal);
    setCalName(cal.name);
    setCalTimezone(cal.timezone || getLocalTimezone());
    setCalColor(cal.color || CALENDAR_COLORS[0]);
    setCalError("");
    setEditorOpen(true);
  };

  const submitCalendar = async (e: React.FormEvent) => {
    e.preventDefault();
    const trimmed = calName.trim();
    if (!trimmed || calSaving) return;
    setCalSaving(true);
    setCalError("");
    try {
      const normalizedColor = /^#[0-9a-fA-F]{6}$/.test(calColor.trim())
        ? calColor.trim()
        : CALENDAR_COLORS[0];
      const draft: CalendarDraft = {
        name: trimmed,
        timezone: calTimezone.trim() || getLocalTimezone(),
        color: normalizedColor,
      };
      if (editingCal) {
        await onUpdateCalendar(editingCal.id, draft);
      } else {
        await onCreateCalendar(draft);
      }
      setEditorOpen(false);
    } catch (err) {
      setCalError(apiError(err));
    } finally {
      setCalSaving(false);
    }
  };

  const confirmDelete = async () => {
    if (!deleteTarget || calSaving) return;
    setCalSaving(true);
    setCalError("");
    try {
      await onDeleteCalendar(deleteTarget.id);
      setDeleteTarget(null);
    } catch (err) {
      setCalError(apiError(err));
    } finally {
      setCalSaving(false);
    }
  };

  return (
    <aside
      data-testid="calendar-sidebar"
      className="w-full md:w-[230px] shrink-0 border-b md:border-b-0 md:border-r border-[var(--vellum-border)] bg-[var(--vellum-ground)] p-3 flex flex-col gap-5 overflow-y-auto"
    >
      {/* Mini Calendar */}
      <div className="space-y-2">
        <div className="flex items-center justify-between px-1">
          <span className="text-xs font-semibold text-[var(--vellum-ink)]">
            {miniTitle}
          </span>
          <div className="flex items-center gap-0.5">
            <button
              type="button"
              aria-label={t("page.webmail.prev_page")}
              onClick={() => setMiniMonth((m) => addMonthsLocal(m, -1))}
              className="flex h-6 w-6 items-center justify-center rounded-md text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-row-hover)] hover:text-[var(--vellum-ink)]"
            >
              <ChevronLeft className="h-3.5 w-3.5" />
            </button>
            <button
              type="button"
              aria-label={t("page.webmail.next_page")}
              onClick={() => setMiniMonth((m) => addMonthsLocal(m, 1))}
              className="flex h-6 w-6 items-center justify-center rounded-md text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-row-hover)] hover:text-[var(--vellum-ink)]"
            >
              <ChevronRight className="h-3.5 w-3.5" />
            </button>
          </div>
        </div>

        <div className="grid grid-cols-7 gap-0.5 text-center">
          {weekdayHeaderKeys.map((key) => (
            <div
              key={key}
              className="py-1 text-[10px] font-medium uppercase tracking-wide text-[var(--vellum-ink-secondary)]"
            >
              {t(key)}
            </div>
          ))}
          {miniDays.map((day) => {
            const inMonth = day.getMonth() === miniMonth.getMonth();
            const isToday = isSameLocalDay(day, today);
            const isSelected = isSameLocalDay(day, selectedDate);
            const key = formatLocalDateKey(day);
            const hasEvents = Boolean(eventDateKeys?.has(key));
            return (
              <button
                key={key}
                type="button"
                data-testid={`mini-day-${key}`}
                onClick={() => onSelectDate(day)}
                className={`relative mx-auto flex h-7 w-7 flex-col items-center justify-center rounded-full text-xs transition-colors ${
                  isSelected
                    ? "bg-[var(--vellum-cta)] font-semibold text-[var(--vellum-cta-foreground)]"
                    : isToday
                      ? "border border-[var(--vellum-ai-accent-strong)] bg-[var(--vellum-ai-accent-soft)] font-semibold text-[var(--vellum-ai-accent-strong)]"
                      : inMonth
                        ? "text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)]"
                        : "text-[var(--vellum-ink-muted)] hover:bg-[var(--vellum-row-hover)]"
                }`}
              >
                <span className="leading-none">{day.getDate()}</span>
                {hasEvents && (
                  <span
                    aria-hidden="true"
                    data-testid={`mini-dot-${key}`}
                    className={`mt-0.5 h-1 w-1 rounded-full ${
                      isSelected
                        ? "bg-[var(--vellum-cta-foreground)]"
                        : "bg-[var(--vellum-ai-accent-strong)]"
                    }`}
                  />
                )}
              </button>
            );
          })}
        </div>
      </div>

      {/* My Calendars */}
      <div className="space-y-2 border-t border-[var(--vellum-border)] pt-4">
        <div className="flex items-center justify-between px-1">
          <h3 className="text-xs font-semibold uppercase tracking-wider text-[var(--vellum-ink-secondary)]">
            {t("webmail_next.calendar_my_calendars")}
          </h3>
          <button
            type="button"
            data-testid="btn-create-calendar"
            aria-label={t("webmail_next.calendar_create")}
            disabled={busy}
            onClick={openCreateModal}
            className="flex h-6 w-6 items-center justify-center rounded-md text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-row-hover)] hover:text-[var(--vellum-ink)] disabled:opacity-50"
          >
            <Plus className="h-3.5 w-3.5" />
          </button>
        </div>

        <ul className="space-y-1">
          {calendars.map((cal) => {
            const visible = visibleCalendarIds.has(cal.id);
            const canDelete = calendars.length > 1;
            const indicatorColor = cal.color || "var(--brand-primary, #2563eb)";
            return (
              <li
                key={cal.id}
                data-testid={`sidebar-calendar-${cal.id}`}
                className="group flex items-center justify-between gap-1.5 rounded-lg px-2 py-1.5 text-xs hover:bg-[var(--vellum-row-hover)]"
              >
                <label className="flex min-w-0 flex-1 cursor-pointer items-center gap-2">
                  <input
                    type="checkbox"
                    checked={visible}
                    onChange={() => onToggleCalendar(cal.id)}
                    aria-label={cal.name}
                    className="sr-only"
                  />
                  <span
                    aria-hidden="true"
                    className="flex h-4 w-4 shrink-0 items-center justify-center rounded border transition-colors"
                    style={{
                      backgroundColor: visible ? indicatorColor : "transparent",
                      borderColor: indicatorColor,
                    }}
                  >
                    {visible && <Check className="h-3 w-3 text-white" />}
                  </span>
                  <span className="truncate font-medium text-[var(--vellum-ink)]">
                    {cal.name}
                  </span>
                </label>

                <div className="flex items-center gap-0.5 opacity-100 md:opacity-0 md:group-hover:opacity-100 focus-within:opacity-100 transition-opacity">
                  <button
                    type="button"
                    aria-label={t("webmail_next.calendar_edit")}
                    onClick={() => openEditModal(cal)}
                    className="rounded p-1 text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-border)] hover:text-[var(--vellum-ink)]"
                  >
                    <Pencil className="h-3 w-3" />
                  </button>
                  <button
                    type="button"
                    aria-label={t("webmail_next.calendar_delete")}
                    disabled={!canDelete || busy}
                    onClick={() => {
                      setCalError("");
                      setDeleteTarget(cal);
                    }}
                    className="rounded p-1 text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-border)] hover:text-[var(--vellum-danger-strong)] disabled:opacity-30 disabled:pointer-events-none"
                  >
                    <Trash2 className="h-3 w-3" />
                  </button>
                </div>
              </li>
            );
          })}
        </ul>

        <button
          type="button"
          onClick={openCreateModal}
          disabled={busy}
          className="flex w-full items-center gap-1.5 rounded-lg border border-dashed border-[var(--vellum-border-strong)] px-2.5 py-1.5 text-xs font-medium text-[var(--vellum-ink-secondary)] transition-colors hover:border-[var(--vellum-ai-accent-strong)] hover:bg-[var(--vellum-row-hover)] hover:text-[var(--vellum-ink)]"
        >
          <Plus className="h-3.5 w-3.5 text-[var(--vellum-ai-accent-strong)]" />
          <span>{t("webmail_next.calendar_create")}</span>
        </button>
      </div>

      {/* Week Start Preference */}
      {onWeekStartsOnChange && (
        <div className="space-y-1.5 border-t border-[var(--vellum-border)] pt-4">
          <span className="block px-1 text-[11px] font-semibold uppercase tracking-wider text-[var(--vellum-ink-secondary)]">
            {t("webmail_next.calendar_week_starts_on")}
          </span>
          <div className="grid grid-cols-2 gap-1 rounded-lg border border-[var(--vellum-border)] bg-[var(--vellum-surface-muted)] p-0.5 text-xs">
            {(["monday", "sunday"] as const).map((opt) => {
              const active = weekStartsOn === opt;
              return (
                <button
                  key={opt}
                  type="button"
                  data-testid={`btn-week-start-${opt}`}
                  aria-pressed={active}
                  onClick={() => onWeekStartsOnChange(opt)}
                  className={`rounded-md px-2 py-1 font-medium transition-colors ${
                    active
                      ? "bg-[var(--vellum-cta)] text-[var(--vellum-cta-foreground)] shadow-2xs"
                      : "text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)]"
                  }`}
                >
                  {t(
                    opt === "monday"
                      ? "webmail_next.calendar_week_mon"
                      : "webmail_next.calendar_week_sun",
                  )}
                </button>
              );
            })}
          </div>
        </div>
      )}

      {/* CalDAV Sync URL Card */}
      <div
        data-testid="calendar-caldav-card"
        className="mt-auto space-y-1.5 rounded-lg border border-[var(--vellum-border)] bg-[var(--vellum-surface-muted)] p-2.5 text-xs"
      >
        <div className="flex items-center justify-between gap-1">
          <span className="inline-flex items-center gap-1.5 font-semibold text-[var(--vellum-ink)]">
            <Link2 className="h-3.5 w-3.5 text-[var(--vellum-ai-accent-strong)]" />
            <span>{t("webmail_next.calendar_caldav_title")}</span>
          </span>
          <button
            type="button"
            data-testid="btn-copy-caldav-url"
            aria-label={t("webmail_next.calendar_copy_url")}
            onClick={() => void handleCopyCaldav()}
            className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] font-medium text-[var(--vellum-ai-accent-strong)] hover:bg-[var(--vellum-row-hover)]"
          >
            {copiedCaldav ? (
              <>
                <Check className="h-3 w-3 text-[var(--vellum-success-text)]" />
                <span>{t("webmail_next.calendar_copied")}</span>
              </>
            ) : (
              <>
                <Copy className="h-3 w-3" />
                <span>{t("webmail_next.calendar_copy_url")}</span>
              </>
            )}
          </button>
        </div>
        <p className="truncate font-mono text-[11px] text-[var(--vellum-ink-secondary)]">
          {caldavUrl}
        </p>
      </div>

      {/* Create / Edit Calendar Modal */}
      <Dialog open={editorOpen} onOpenChange={setEditorOpen}>
        <DialogContent className="sm:max-w-md border-[var(--vellum-border)] bg-[var(--vellum-ground)] text-[var(--vellum-ink)]">
          <DialogHeader>
            <DialogTitle>
              {editingCal
                ? t("webmail_next.calendar_edit")
                : t("webmail_next.calendar_create")}
            </DialogTitle>
          </DialogHeader>
          <form onSubmit={submitCalendar} className="space-y-4">
            <label className="grid gap-1.5 text-xs font-medium text-[var(--vellum-ink)]">
              {t("webmail_next.calendar_name")}
              <Input
                value={calName}
                onChange={(e) => setCalName(e.target.value)}
                required
                maxLength={120}
                className="border-[var(--vellum-border)] bg-[var(--vellum-surface)]"
              />
            </label>

            <label className="grid gap-1.5 text-xs font-medium text-[var(--vellum-ink)]">
              {t("people.timezone")}
              <Input
                value={calTimezone}
                list="calendar-sidebar-timezones"
                onChange={(e) => setCalTimezone(e.target.value)}
                required
                maxLength={100}
                className="border-[var(--vellum-border)] bg-[var(--vellum-surface)]"
              />
              <datalist id="calendar-sidebar-timezones">
                {COMMON_TIMEZONES.map((tz) => (
                  <option key={tz} value={tz} />
                ))}
              </datalist>
            </label>

            <div className="space-y-2">
              <span className="block text-xs font-medium text-[var(--vellum-ink)]">
                {t("webmail_next.calendar_color")}
              </span>
              <div className="flex flex-wrap items-center gap-2">
                {CALENDAR_COLORS.map((swatch) => (
                  <button
                    key={swatch}
                    type="button"
                    aria-label={swatch}
                    onClick={() => setCalColor(swatch)}
                    className={`h-6 w-6 rounded-full border-2 transition-transform ${
                      calColor.toLowerCase() === swatch.toLowerCase()
                        ? "scale-110 border-[var(--vellum-ink)]"
                        : "border-transparent"
                    }`}
                    style={{ backgroundColor: swatch }}
                  />
                ))}
                <Input
                  aria-label={t("webmail_next.calendar_color")}
                  value={calColor}
                  onChange={(e) => setCalColor(e.target.value)}
                  maxLength={7}
                  className="h-7 w-24 border-[var(--vellum-border)] bg-[var(--vellum-surface)] font-mono text-xs"
                />
              </div>
            </div>

            {calError && (
              <p
                role="alert"
                className="text-xs text-[var(--vellum-danger-text)]"
              >
                {calError}
              </p>
            )}

            <DialogFooter>
              <Button
                type="button"
                variant="outline"
                disabled={calSaving}
                onClick={() => setEditorOpen(false)}
                className="border-[var(--vellum-border)] bg-[var(--vellum-surface-muted)] hover:bg-[var(--vellum-row-hover)]"
              >
                {t("action.cancel")}
              </Button>
              <Button
                type="submit"
                disabled={calSaving || !calName.trim()}
                className="bg-[var(--vellum-cta)] text-[var(--vellum-cta-foreground)] hover:bg-[var(--vellum-cta-hover)]"
              >
                {t("action.save")}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* Delete Calendar Confirm Modal */}
      <Dialog
        open={Boolean(deleteTarget)}
        onOpenChange={(open) => {
          if (!open) {
            setCalError("");
            setDeleteTarget(null);
          }
        }}
      >
        <DialogContent className="sm:max-w-md border-[var(--vellum-border)] bg-[var(--vellum-ground)] text-[var(--vellum-ink)]">
          <DialogHeader>
            <DialogTitle>{t("webmail_next.calendar_delete")}</DialogTitle>
            <DialogDescription className="text-[var(--vellum-ink-secondary)]">
              {deleteTarget
                ? t("webmail_next.calendar_delete_confirm", {
                    name: deleteTarget.name,
                  })
                : ""}
            </DialogDescription>
          </DialogHeader>
          {calError && (
            <p
              role="alert"
              className="text-xs text-[var(--vellum-danger-text)]"
            >
              {calError}
            </p>
          )}
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              disabled={calSaving}
              onClick={() => {
                setCalError("");
                setDeleteTarget(null);
              }}
              className="border-[var(--vellum-border)] bg-[var(--vellum-surface-muted)] hover:bg-[var(--vellum-row-hover)]"
            >
              {t("action.cancel")}
            </Button>
            <Button
              type="button"
              variant="destructive"
              disabled={calSaving}
              onClick={() => void confirmDelete()}
            >
              {t("action.delete")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </aside>
  );
}
