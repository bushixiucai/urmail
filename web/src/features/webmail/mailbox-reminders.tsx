import { useContext, useEffect, useRef, useState } from "react";
import {
  QueryClientContext,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { Bell, Calendar, Clock, RefreshCw, X } from "lucide-react";
import { getMailboxAddress } from "./mailbox-api";
import { Button } from "@/components/ui/button";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import {
  acknowledgeMailboxReminder,
  mailboxReminders,
  type MailboxReminder,
} from "./mailbox-people-api";

function useReminderFeed() {
  const { t, i18n } = useTranslation();
  const cache = useQueryClient();
  const apiError = useApiErrorMessage();
  const queryKey = ["mailbox-reminders", getMailboxAddress()] as const;
  const [pending, setPending] = useState<number[]>([]);
  const [error, setError] = useState("");

  const reminders = useQuery({
    queryKey,
    queryFn: mailboxReminders,
    refetchInterval: 30000,
    refetchIntervalInBackground: false,
    retry: false,
  });

  const acknowledge = async (id: number) => {
    if (pending.includes(id)) return false;
    setPending((current) => [...current, id]);
    setError("");
    try {
      const result = await acknowledgeMailboxReminder(id);
      if (!result.acknowledged) throw new Error("REQUEST_FAILED");
      cache.setQueryData<Awaited<ReturnType<typeof mailboxReminders>>>(
        queryKey,
        (current) =>
          current && {
            reminders: current.reminders.filter((item) => item.id !== id),
          },
      );
      await cache.invalidateQueries({ queryKey });
      return true;
    } catch (failure) {
      setError(apiError(failure));
      return false;
    } finally {
      setPending((current) => current.filter((value) => value !== id));
    }
  };

  const formatTime = (instant: string, timezone: string) => {
    try {
      return new Intl.DateTimeFormat(i18n.language, {
        dateStyle: "medium",
        timeStyle: "short",
        timeZone: timezone || "UTC",
      }).format(new Date(instant));
    } catch {
      return t("reminders.time_unavailable");
    }
  };

  const formatRelative = (instant: string) => {
    const targetMs = Date.parse(instant);
    if (!Number.isFinite(targetMs)) return "";
    const diffMinutes = Math.round((targetMs - Date.now()) / 60000);
    if (Math.abs(diffMinutes) > 1440) return "";
    try {
      const rtf = new Intl.RelativeTimeFormat(i18n.language, {
        numeric: "auto",
      });
      if (Math.abs(diffMinutes) < 60) {
        return rtf.format(diffMinutes, "minute");
      }
      return rtf.format(Math.round(diffMinutes / 60), "hour");
    } catch {
      return "";
    }
  };

  const rows: MailboxReminder[] = reminders.error
    ? []
    : (reminders.data?.reminders.filter((item) => !item.payload.acknowledged) ??
      []);

  return {
    reminders,
    rows,
    pending,
    error,
    apiError,
    acknowledge,
    formatTime,
    formatRelative,
  };
}

export function MailboxReminders({
  hideWhenEmpty = false,
}: {
  hideWhenEmpty?: boolean;
} = {}) {
  const { t } = useTranslation();
  const { reminders, rows, pending, error, apiError, acknowledge, formatTime } =
    useReminderFeed();

  if (
    hideWhenEmpty &&
    !error &&
    !reminders.error &&
    rows.length === 0 &&
    !reminders.isPending
  ) {
    return null;
  }

  return (
    <section
      aria-label={t("reminders.title")}
      className={`space-y-2.5 rounded-lg border p-3 text-sm transition-all shadow-2xs ${
        rows.length > 0
          ? "border-[var(--vellum-warning-border)] bg-[var(--vellum-ground)]"
          : "border-[var(--vellum-border)] bg-[var(--vellum-ground)]"
      }`}
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          {rows.length > 0 ? (
            <span className="flex h-6 w-6 items-center justify-center rounded-md bg-[var(--vellum-ai-accent-soft)] text-[var(--vellum-ai-accent-strong)]">
              <Bell className="h-3.5 w-3.5 animate-pulse" />
            </span>
          ) : (
            <span className="flex h-6 w-6 items-center justify-center rounded-md bg-[var(--vellum-surface-muted)] text-[var(--vellum-ink-secondary)]">
              <Calendar className="h-3.5 w-3.5" />
            </span>
          )}
          <h2 className="font-semibold text-sm text-[var(--vellum-ink)]">
            {t("reminders.title")}
          </h2>
          {rows.length > 0 && (
            <span className="rounded-full bg-[var(--vellum-ai-accent-soft)] px-2 py-0.5 text-xs font-semibold text-[var(--vellum-ai-accent-strong)]">
              {rows.length}
            </span>
          )}
        </div>
        <Button
          type="button"
          size="sm"
          variant="ghost"
          className="h-7 px-2 text-xs text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-row-hover)] hover:text-[var(--vellum-ink)]"
          disabled={reminders.isFetching}
          onClick={() => void reminders.refetch()}
        >
          <RefreshCw
            className={`h-3 w-3 mr-1 ${reminders.isFetching ? "animate-spin" : ""}`}
          />
          {t("reminders.refresh")}
        </Button>
      </div>

      <p className="text-xs text-[var(--vellum-ink-secondary)]">
        {t("reminders.display_only")}
      </p>

      {(error || reminders.error) && (
        <p role="alert" className="text-xs text-destructive">
          {error || apiError(reminders.error)}
        </p>
      )}

      {reminders.isPending ? (
        <p role="status" className="text-xs text-[var(--vellum-ink-secondary)]">
          {t("state.loading")}
        </p>
      ) : !reminders.error && rows.length === 0 ? (
        <p className="text-xs text-[var(--vellum-ink-secondary)]">
          {t("reminders.empty")}
        </p>
      ) : null}

      {rows.length > 0 && (
        <ul className="divide-y divide-[var(--vellum-border)]">
          {rows.map((item) => (
            <li key={item.id} className="space-y-1.5 py-2 first:pt-1 last:pb-0">
              <div className="flex items-start justify-between gap-2">
                <div>
                  <p className="break-words font-medium text-xs sm:text-sm text-[var(--vellum-ink)]">
                    {item.payload.summary}
                  </p>
                  <p className="text-xs text-[var(--vellum-ink-secondary)]">
                    {formatTime(item.payload.starts_at, item.payload.timezone)}{" "}
                    · {item.payload.timezone}
                  </p>
                </div>
              </div>
              <div className="flex flex-wrap items-center gap-2 pt-1">
                <Button
                  type="button"
                  size="sm"
                  className="h-7 px-2.5 text-xs font-medium bg-[var(--vellum-cta)] text-[var(--vellum-cta-foreground)] hover:bg-[var(--vellum-cta-hover)]"
                  disabled={pending.includes(item.id)}
                  onClick={() => void acknowledge(item.id)}
                >
                  {t("reminders.acknowledge")}
                </Button>
                <Button
                  variant="outline"
                  size="sm"
                  className="h-7 px-2.5 text-xs border-[var(--vellum-border)] bg-[var(--vellum-surface-muted)] hover:bg-[var(--vellum-row-hover)]"
                  asChild
                >
                  <Link to="/webmail/people?tab=calendar">
                    {t("reminders.open_calendar")}
                  </Link>
                </Button>
              </div>
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}

export function WebmailReminderBell({
  onOpenCalendar,
}: {
  onOpenCalendar: () => void;
}) {
  const queryClient = useContext(QueryClientContext);
  if (!queryClient) return null;
  return <WebmailReminderBellInner onOpenCalendar={onOpenCalendar} />;
}

function WebmailReminderBellInner({
  onOpenCalendar,
}: {
  onOpenCalendar: () => void;
}) {
  const { t } = useTranslation();
  const {
    reminders,
    rows,
    pending,
    error,
    apiError,
    acknowledge,
    formatTime,
    formatRelative,
  } = useReminderFeed();
  const [open, setOpen] = useState(false);
  const [activeToastIds, setActiveToastIds] = useState<number[]>([]);
  const seenToastIdsRef = useRef<Set<number>>(new Set());
  const containerRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    const newIds: number[] = [];
    for (const item of rows) {
      if (!seenToastIdsRef.current.has(item.id)) {
        seenToastIdsRef.current.add(item.id);
        newIds.push(item.id);
      }
    }
    if (newIds.length > 0) {
      setActiveToastIds((prev) => [...prev, ...newIds]);
    }
  }, [rows]);

  useEffect(() => {
    if (rows.length === 0 && activeToastIds.length > 0) {
      setActiveToastIds([]);
      return;
    }
    const liveIds = new Set(rows.map((r) => r.id));
    setActiveToastIds((prev) => {
      const next = prev.filter((id) => liveIds.has(id));
      return next.length === prev.length ? prev : next;
    });
  }, [rows, activeToastIds.length]);

  useEffect(() => {
    if (!open) return;
    const handlePointerDown = (event: MouseEvent) => {
      if (
        containerRef.current &&
        !containerRef.current.contains(event.target as Node)
      ) {
        setOpen(false);
      }
    };
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        setOpen(false);
      }
    };
    document.addEventListener("mousedown", handlePointerDown);
    document.addEventListener("keydown", handleKeyDown);
    return () => {
      document.removeEventListener("mousedown", handlePointerDown);
      document.removeEventListener("keydown", handleKeyDown);
    };
  }, [open]);

  const dismissToastOnly = (id: number) => {
    setActiveToastIds((prev) => prev.filter((item) => item !== id));
  };

  const handleAcknowledge = async (id: number) => {
    const ok = await acknowledge(id);
    if (ok) {
      dismissToastOnly(id);
    }
  };

  const activeToasts = rows
    .filter((item) => activeToastIds.includes(item.id))
    .slice(0, 2);

  return (
    <>
      <div ref={containerRef} className="relative">
        <button
          type="button"
          data-testid="webmail-reminder-bell"
          aria-label={t("webmail_next.calendar_reminders")}
          aria-expanded={open}
          onClick={() => setOpen((prev) => !prev)}
          className="relative flex h-8 w-8 items-center justify-center rounded-md border border-transparent text-[var(--vellum-ink-secondary)] transition-colors hover:border-[var(--vellum-border)] hover:bg-[var(--vellum-row-hover)] hover:text-[var(--vellum-ink)]"
        >
          <Bell className="h-4 w-4" />
          {rows.length > 0 && (
            <span
              data-testid="webmail-reminder-badge"
              className="absolute -top-0.5 -right-0.5 flex h-4 min-w-4 items-center justify-center rounded-full bg-[var(--vellum-ai-accent-strong)] px-1 text-[10px] font-semibold leading-none text-white"
            >
              {rows.length}
            </span>
          )}
        </button>

        {open && (
          <div
            role="dialog"
            aria-label={t("webmail_next.calendar_reminders_due")}
            data-testid="webmail-reminder-popover"
            className="absolute right-0 top-full z-50 mt-1.5 w-80 max-w-[calc(100vw-2rem)] rounded-xl border border-[var(--vellum-border)] bg-[var(--vellum-ground)] p-3 text-sm text-[var(--vellum-ink)] shadow-lg"
          >
            <div className="flex items-center justify-between gap-2 border-b border-[var(--vellum-border)] pb-2">
              <div className="flex items-center gap-2">
                <Bell className="h-3.5 w-3.5 text-[var(--vellum-ai-accent-strong)]" />
                <span className="text-xs font-semibold text-[var(--vellum-ink)]">
                  {t("webmail_next.calendar_reminders_due")}
                </span>
                {rows.length > 0 && (
                  <span className="rounded-full bg-[var(--vellum-ai-accent-soft)] px-1.5 py-0.5 text-[11px] font-semibold text-[var(--vellum-ai-accent-strong)]">
                    {rows.length}
                  </span>
                )}
              </div>
              <button
                type="button"
                aria-label={t("reminders.refresh")}
                disabled={reminders.isFetching}
                onClick={() => void reminders.refetch()}
                className="rounded p-1 text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-row-hover)] hover:text-[var(--vellum-ink)] disabled:opacity-50"
              >
                <RefreshCw
                  className={`h-3.5 w-3.5 ${reminders.isFetching ? "animate-spin" : ""}`}
                />
              </button>
            </div>

            {(error || reminders.error) && (
              <p
                role="alert"
                className="mt-2 rounded-md border border-[var(--vellum-danger-border)] bg-[var(--vellum-danger-fill-soft)] px-2.5 py-1.5 text-xs text-[var(--vellum-danger-text)]"
              >
                {error || apiError(reminders.error)}
              </p>
            )}

            {rows.length === 0 && !reminders.error ? (
              <p className="py-5 text-center text-xs text-[var(--vellum-ink-secondary)]">
                {t("webmail_next.calendar_reminders_empty")}
              </p>
            ) : (
              <ul className="mt-2 max-h-72 divide-y divide-[var(--vellum-border)] overflow-y-auto">
                {rows.map((item) => {
                  const rel = formatRelative(item.payload.starts_at);
                  return (
                    <li key={item.id} className="space-y-2 py-2.5 first:pt-1">
                      <div>
                        <p className="break-words text-xs font-semibold text-[var(--vellum-ink)]">
                          {item.payload.summary}
                        </p>
                        <p className="mt-0.5 flex items-center gap-1 text-[11px] text-[var(--vellum-ink-secondary)]">
                          <Clock className="h-3 w-3 shrink-0 text-[var(--vellum-ai-accent-strong)]" />
                          <span>
                            {formatTime(
                              item.payload.starts_at,
                              item.payload.timezone,
                            )}
                            {rel ? ` · ${rel}` : ""}
                          </span>
                        </p>
                      </div>
                      <div className="flex items-center gap-2">
                        <Button
                          type="button"
                          size="sm"
                          disabled={pending.includes(item.id)}
                          onClick={() => void handleAcknowledge(item.id)}
                          className="h-7 rounded-md bg-[var(--vellum-cta)] px-2.5 text-xs font-medium text-[var(--vellum-cta-foreground)] hover:bg-[var(--vellum-cta-hover)]"
                        >
                          {t("webmail_next.calendar_reminder_ack")}
                        </Button>
                        <Button
                          type="button"
                          size="sm"
                          variant="outline"
                          onClick={() => {
                            setOpen(false);
                            onOpenCalendar();
                          }}
                          className="h-7 rounded-md border-[var(--vellum-border)] bg-[var(--vellum-surface-muted)] px-2.5 text-xs font-medium text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)]"
                        >
                          {t("webmail_next.calendar_reminder_open")}
                        </Button>
                      </div>
                    </li>
                  );
                })}
              </ul>
            )}
          </div>
        )}
      </div>

      {activeToasts.length > 0 && (
        <div
          aria-live="polite"
          className="fixed bottom-16 md:bottom-4 right-4 z-50 flex w-80 max-w-[calc(100vw-2rem)] flex-col gap-2"
        >
          {activeToasts.map((item) => {
            const rel = formatRelative(item.payload.starts_at);
            return (
              <div
                key={item.id}
                role="status"
                data-testid={`webmail-reminder-toast-${item.id}`}
                className="rounded-xl border border-[var(--vellum-border)] bg-[var(--vellum-ground)] p-3 text-sm text-[var(--vellum-ink)] shadow-lg"
              >
                <div className="flex items-start justify-between gap-2">
                  <div className="flex items-start gap-2.5 min-w-0">
                    <span className="mt-0.5 flex h-6 w-6 shrink-0 items-center justify-center rounded-md bg-[var(--vellum-ai-accent-soft)] text-[var(--vellum-ai-accent-strong)]">
                      <Bell className="h-3.5 w-3.5" />
                    </span>
                    <div className="min-w-0">
                      <p className="truncate text-xs font-semibold text-[var(--vellum-ink)]">
                        {item.payload.summary}
                      </p>
                      <p className="mt-0.5 text-[11px] text-[var(--vellum-ink-secondary)]">
                        {formatTime(
                          item.payload.starts_at,
                          item.payload.timezone,
                        )}
                        {rel ? ` · ${rel}` : ""}
                      </p>
                    </div>
                  </div>
                  <button
                    type="button"
                    aria-label={t("action.close")}
                    onClick={() => dismissToastOnly(item.id)}
                    className="rounded p-0.5 text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-row-hover)] hover:text-[var(--vellum-ink)]"
                  >
                    <X className="h-3.5 w-3.5" />
                  </button>
                </div>
                <div className="mt-2.5 flex items-center gap-2 pl-8">
                  <Button
                    type="button"
                    size="sm"
                    disabled={pending.includes(item.id)}
                    onClick={() => void handleAcknowledge(item.id)}
                    className="h-7 rounded-md bg-[var(--vellum-cta)] px-2.5 text-xs font-medium text-[var(--vellum-cta-foreground)] hover:bg-[var(--vellum-cta-hover)]"
                  >
                    {t("webmail_next.calendar_reminder_ack")}
                  </Button>
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    onClick={() => {
                      dismissToastOnly(item.id);
                      onOpenCalendar();
                    }}
                    className="h-7 rounded-md border-[var(--vellum-border)] bg-[var(--vellum-surface-muted)] px-2.5 text-xs font-medium text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)]"
                  >
                    {t("webmail_next.calendar_reminder_open")}
                  </Button>
                </div>
              </div>
            );
          })}
        </div>
      )}
    </>
  );
}
