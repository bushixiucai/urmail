import { useBuiltinAccess } from "../builtin-access";
import { WorkspaceUIActions } from "@/features/workspace/ui-actions";
import {
  useMemo,
  useRef,
  useState,
  type FormEvent,
  type ReactNode,
} from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import {
  AlertCircle,
  ArrowRight,
  Calendar,
  Check,
  CheckSquare,
  FileText,
  HardDrive,
  Inbox,
  Mail,
  PenSquare,
  Plus,
  RefreshCw,
  SlidersHorizontal,
  StickyNote,
} from "lucide-react";
import { useOptionalAuth } from "@/app/auth-context";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Skeleton } from "@/components/ui/skeleton";
import { toast } from "@/components/ui/toast";
import {
  formatFrom,
  getMailboxAddress,
  getMailboxQuota,
  hasFlag,
  listEvents,
  listFolders,
  listMessages,
} from "@/features/webmail/mailbox-api";
import {
  WorkspaceHomeWidgets,
  type CoreHomeWidgetDefinition,
  type WorkspaceHomeWidgetsHandle,
} from "@/features/workspace/home/workspace-home-widgets";
import {
  vellumCard,
  vellumCardHead,
  vellumCardTitle,
  vellumEyebrow,
  vellumInput,
  vellumLink,
  vellumPageTitle,
  vellumTag,
  vellumTagAmber,
  vellumTagTerracotta,
} from "@/features/workspace/components/vellum";
import { useWorkspaceTheme } from "@/features/workspace/workspace-theme-context";
import { usePublicBrand } from "@/components/brand/public-brand";
import { listRecentNotes } from "@/features/workspace/notes/api";
import { workspaceKeys } from "@/lib/query/workspace-keys";
import {
  createTask,
  listTasks,
  updateTask,
} from "@/features/workspace/tasks/api";
import type {
  TaskPriority,
  WorkspaceTask,
} from "@/features/workspace/tasks/types";
import { formatBytes } from "@/lib/format-bytes";
import { formatH23Date, formatH23TimeShort } from "@/lib/format-h23";
import { cn } from "@/lib/utils";

const QUERY_STALE_TIME = 30_000;

const PRIORITY_RANK: Record<TaskPriority, number> = {
  urgent: 0,
  high: 1,
  medium: 2,
  low: 3,
};

function getDayBounds(now: Date) {
  const startOfToday = new Date(
    now.getFullYear(),
    now.getMonth(),
    now.getDate(),
    0,
    0,
    0,
    0,
  );
  const startOfTomorrow = new Date(startOfToday);
  startOfTomorrow.setDate(startOfTomorrow.getDate() + 1);

  const endOfPlus3Days = new Date(startOfToday);
  endOfPlus3Days.setDate(endOfPlus3Days.getDate() + 4);
  endOfPlus3Days.setMilliseconds(-1);

  return {
    startOfToday,
    startOfTomorrow,
    endOfPlus3Days,
    startOfTodayISO: startOfToday.toISOString(),
    endOfPlus3DaysISO: endOfPlus3Days.toISOString(),
  };
}

function getGreetingKey(hour: number): string {
  if (hour < 12) return "workspace.home.greeting_morning";
  if (hour < 18) return "workspace.home.greeting_afternoon";
  return "workspace.home.greeting_evening";
}

function formatMessageTime(value?: string): string {
  if (!value) return "—";
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return "—";
  const now = new Date();
  const isToday =
    date.getFullYear() === now.getFullYear() &&
    date.getMonth() === now.getMonth() &&
    date.getDate() === now.getDate();
  return isToday ? formatH23TimeShort(date) : formatH23Date(date);
}

function parseSenderDisplay(raw: string): string {
  const trimmed = raw.trim();
  if (!trimmed) return "";
  const angleMatch = trimmed.match(/^(.*?)<([^>]+)>$/);
  if (angleMatch) {
    const display = angleMatch[1]
      .trim()
      .replace(/^["']+|["']+$/g, "")
      .trim();
    const email = angleMatch[2].trim();
    return display || email;
  }
  return trimmed.replace(/^["']+|["']+$/g, "").trim();
}

function formatSenderName(from: Parameters<typeof formatFrom>[0]): string {
  const formatted = formatFrom(from);
  if (!formatted) return "";
  return parseSenderDisplay(formatted);
}

const btnBase =
  "vellum-press inline-flex h-9 items-center gap-[7px] whitespace-nowrap rounded-lg px-3.5 text-[13px] font-medium focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--brand-primary)] disabled:pointer-events-none";
/** Secondary: hairline-strong border on paper surface. */
const btnSecondary = cn(
  btnBase,
  "border border-[var(--um-border-strong)] bg-[var(--um-surface)] text-[var(--um-ink)] hover:bg-[var(--um-surface-subtle)]",
);
/** Primary: solid ink (resolves to --um-cta inside .um-shell). */
const btnPrimary = cn(
  btnBase,
  "bg-[var(--um-cta)] text-[var(--um-cta-foreground)] hover:bg-[var(--um-cta-hover)]",
);
/** Quiet text action next to the button pair. */
const btnQuiet = cn(
  btnBase,
  "px-2.5 text-[var(--um-ink-secondary)] hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)]",
);
/** Hairline-divided list row with a quiet hover wash. */
const rowLinkClass =
  "flex rounded-lg px-1 py-[11px] transition-colors hover:bg-[var(--um-row-hover)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--brand-primary)]";

function PaperCard({
  testId,
  title,
  linkTo,
  linkLabel,
  children,
}: {
  testId: string;
  title: string;
  linkTo: string;
  linkLabel: string;
  children: ReactNode;
}) {
  return (
    <section
      data-testid={testId}
      className={cn(vellumCard, "px-[22px] py-[18px]")}
    >
      <div className={vellumCardHead}>
        <h2 className={vellumCardTitle}>{title}</h2>
        <Link
          to={linkTo}
          className={cn(vellumLink, "inline-flex items-center gap-1")}
        >
          {linkLabel}
          <ArrowRight className="h-3 w-3" aria-hidden="true" />
        </Link>
      </div>
      {children}
    </section>
  );
}

function WidgetEmptyState({
  icon,
  title,
  action,
}: {
  icon: ReactNode;
  title: string;
  action?: ReactNode;
}) {
  return (
    <div className="flex flex-col items-center justify-center py-6 text-center">
      <div className="mb-2 text-[var(--um-ink-muted)]">{icon}</div>
      <p className="text-sm text-[var(--um-ink-muted)]">{title}</p>
      {action && <div className="mt-3">{action}</div>}
    </div>
  );
}

function SectionError({
  onRetry,
  testId,
}: {
  onRetry: () => void;
  testId: string;
}) {
  const { t } = useTranslation();
  return (
    <div
      data-testid={testId}
      className="flex flex-col items-center justify-center gap-3 rounded-lg border border-dashed border-[var(--um-border-strong)] bg-[var(--um-surface-subtle)] px-4 py-8 text-center"
    >
      <div className="flex items-center gap-2 text-sm text-[var(--um-ink-muted)]">
        <AlertCircle className="h-4 w-4 text-[var(--um-danger-strong)]" />
        <span>{t("workspace.home.load_error")}</span>
      </div>
      <Button variant="outline" size="sm" onClick={onRetry}>
        <RefreshCw className="mr-1.5 h-3.5 w-3.5" />
        {t("workspace.home.retry")}
      </Button>
    </div>
  );
}

function ListSkeleton({ rows = 4 }: { rows?: number }) {
  return (
    <div className="space-y-3">
      {Array.from({ length: rows }).map((_, idx) => (
        <div key={idx} className="flex items-center justify-between gap-3">
          <div className="flex-1 space-y-1.5">
            <Skeleton className="h-4 w-3/5" />
            <Skeleton className="h-3 w-2/5" />
          </div>
          <Skeleton className="h-3 w-12" />
        </div>
      ))}
    </div>
  );
}

function WorkspaceHomePageDefault() {
  const builtinAccess = useBuiltinAccess();
  const { t, i18n } = useTranslation();
  const auth = useOptionalAuth();
  const queryClient = useQueryClient();
  const [quickTaskTitle, setQuickTaskTitle] = useState("");
  const [completingTaskId, setCompletingTaskId] = useState<number | null>(null);
  const [editingLayout, setEditingLayout] = useState(false);
  const widgetsRef = useRef<WorkspaceHomeWidgetsHandle>(null);
  const publicBrand = usePublicBrand();
  const workspaceTheme = useWorkspaceTheme();
  const teamName =
    workspaceTheme?.themeIdentity?.site_name?.trim() ||
    publicBrand?.name?.trim() ||
    "";

  const mailboxAddress = auth?.user?.email || getMailboxAddress() || "";
  const mailboxScope = mailboxAddress.toLowerCase();
  const displayName =
    auth?.user?.display_name?.trim() || mailboxAddress.split("@")[0] || "";

  const now = useMemo(() => new Date(), []);
  const { startOfToday, startOfTomorrow, startOfTodayISO, endOfPlus3DaysISO } =
    useMemo(() => getDayBounds(now), [now]);

  const greetingText = t(getGreetingKey(now.getHours()), {
    name: displayName || t("workspace.nav.home"),
  });

  const formattedToday = useMemo(() => {
    const lang = i18n.language || undefined;
    try {
      if (lang && lang.toLowerCase().startsWith("zh")) {
        const datePart = new Intl.DateTimeFormat(lang, {
          month: "long",
          day: "numeric",
        }).format(now);
        const weekdayPart = new Intl.DateTimeFormat(lang, {
          weekday: "long",
        }).format(now);
        return `${datePart} · ${weekdayPart}`;
      }
      return new Intl.DateTimeFormat(lang, {
        weekday: "long",
        month: "long",
        day: "numeric",
      }).format(now);
    } catch {
      return formatH23Date(now);
    }
  }, [i18n.language, now]);

  const eyebrow = teamName ? `${formattedToday} · ${teamName}` : formattedToday;

  const foldersQuery = useQuery({
    queryKey: workspaceKeys.folders(mailboxScope),
    queryFn: () => listFolders({ withCounts: true }),
    staleTime: QUERY_STALE_TIME,
    retry: 1,
  });

  const messagesQuery = useQuery({
    queryKey: workspaceKeys.recentMail(mailboxScope),
    queryFn: () =>
      listMessages("INBOX", { limit: 7, sort: "date", order: "desc" }),
    staleTime: QUERY_STALE_TIME,
    retry: 1,
  });

  const eventsQuery = useQuery({
    queryKey: workspaceKeys.events(
      mailboxScope,
      startOfTodayISO,
      endOfPlus3DaysISO,
    ),
    queryFn: () => listEvents(startOfTodayISO, endOfPlus3DaysISO),
    staleTime: QUERY_STALE_TIME,
    retry: 1,
  });

  const tasksQuery = useQuery({
    queryKey: workspaceKeys.tasks(mailboxScope),
    enabled: builtinAccess.tasks,
    queryFn: () => listTasks(),
    staleTime: QUERY_STALE_TIME,
    retry: 1,
  });

  const notesQuery = useQuery({
    queryKey: workspaceKeys.recentNotes(mailboxScope, 5),
    enabled: builtinAccess.notes,
    queryFn: async () => (await listRecentNotes(5)).slice(0, 5),
    staleTime: QUERY_STALE_TIME,
    retry: 1,
  });

  const quotaQuery = useQuery({
    queryKey: workspaceKeys.quota(mailboxScope),
    queryFn: () => getMailboxQuota(),
    staleTime: QUERY_STALE_TIME,
    retry: 1,
  });

  const createTaskMutation = useMutation({
    mutationFn: (title: string) =>
      createTask({
        title,
        scope_type: "personal",
        status: "todo",
        priority: "medium",
      }),
    onSuccess: () => {
      setQuickTaskTitle("");
      void queryClient.invalidateQueries({
        queryKey: workspaceKeys.tasks(mailboxScope),
      });
      toast.success(t("workspace.home.task_created"));
    },
    onError: () => {
      toast.error(t("workspace.home.load_error"));
    },
  });

  const completeTaskMutation = useMutation({
    mutationFn: (taskId: number) => updateTask(taskId, { status: "done" }),
    onMutate: (taskId) => {
      setCompletingTaskId(taskId);
    },
    onSuccess: () => {
      void queryClient.invalidateQueries({
        queryKey: workspaceKeys.tasks(mailboxScope),
      });
      toast.success(t("workspace.home.task_completed"));
    },
    onError: () => {
      toast.error(t("workspace.home.load_error"));
    },
    onSettled: () => {
      setCompletingTaskId(null);
    },
  });

  const inboxFolder = useMemo(() => {
    const folders = foldersQuery.data?.folders ?? [];
    return folders.find((f) => f.name.toUpperCase() === "INBOX");
  }, [foldersQuery.data]);

  const inboxFolderEnc = inboxFolder?.name_enc || "INBOX";
  const unreadMailCount = inboxFolder?.unseen ?? 0;

  const sortedEvents = useMemo(() => {
    const raw = eventsQuery.data?.events ?? [];
    return [...raw].sort(
      (a, b) =>
        new Date(a.starts_at).getTime() - new Date(b.starts_at).getTime(),
    );
  }, [eventsQuery.data]);

  const todayEventsCount = useMemo(() => {
    return sortedEvents.filter((ev) => {
      const startMs = new Date(ev.starts_at).getTime();
      return (
        startMs >= startOfToday.getTime() && startMs < startOfTomorrow.getTime()
      );
    }).length;
  }, [sortedEvents, startOfToday, startOfTomorrow]);

  const { openTasksCount, overdueTasksCount, topTasks } = useMemo(() => {
    const allTasks = tasksQuery.data ?? [];
    const open = allTasks.filter(
      (task) => task.status !== "done" && task.status !== "archived",
    );
    const todayStartMs = startOfToday.getTime();
    const tomorrowStartMs = startOfTomorrow.getTime();

    const classifyDue = (task: WorkspaceTask) => {
      if (!task.due_at) return 2;
      const dueMs = new Date(task.due_at).getTime();
      if (Number.isNaN(dueMs)) return 2;
      if (dueMs < todayStartMs) return 0; // overdue
      if (dueMs < tomorrowStartMs) return 1; // due today
      return 2;
    };

    const overdueCount = open.filter(
      (task) => task.due_at && new Date(task.due_at).getTime() < todayStartMs,
    ).length;

    const sorted = [...open].sort((a, b) => {
      const dueDiff = classifyDue(a) - classifyDue(b);
      if (dueDiff !== 0) return dueDiff;
      const priDiff =
        (PRIORITY_RANK[a.priority] ?? 9) - (PRIORITY_RANK[b.priority] ?? 9);
      if (priDiff !== 0) return priDiff;
      return (
        new Date(b.updated_at).getTime() - new Date(a.updated_at).getTime()
      );
    });

    return {
      openTasksCount: open.length,
      overdueTasksCount: overdueCount,
      topTasks: sorted.slice(0, 6),
    };
  }, [tasksQuery.data, startOfToday, startOfTomorrow]);

  const handleQuickTaskSubmit = (e: FormEvent) => {
    e.preventDefault();
    const trimmed = quickTaskTitle.trim();
    if (!trimmed || createTaskMutation.isPending) return;
    createTaskMutation.mutate(trimmed);
  };

  const formatEventDayLabel = (startsAt: string) => {
    const start = new Date(startsAt);
    if (Number.isNaN(start.getTime())) return "—";
    const startDay = new Date(
      start.getFullYear(),
      start.getMonth(),
      start.getDate(),
    ).getTime();
    if (startDay === startOfToday.getTime()) {
      return t("workspace.home.today_label");
    }
    if (startDay === startOfTomorrow.getTime()) {
      return t("workspace.home.tomorrow_label");
    }
    return formatH23Date(start);
  };

  const kpiCellClass =
    "group flex h-full min-w-0 flex-col justify-center px-5 py-4 transition-colors duration-150 hover:bg-[var(--um-surface-subtle)] focus:outline-none focus-visible:bg-[var(--um-surface-subtle)] focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-[var(--brand-primary)]";
  const kpiLabelClass = "mb-1.5 truncate text-xs text-[var(--um-ink-muted)]";
  const kpiNumClass =
    "text-2xl font-semibold leading-[1.15] tracking-[-0.02em] tabular-nums";

  const coreWidgets = useMemo<CoreHomeWidgetDefinition[]>(
    () => [
      {
        id: "core:kpi-unread-mail",
        titleKey: "workspace.home.kpi_unread_mail",
        icon: <Inbox className="h-3.5 w-3.5" />,
        slot: "kpi",
        defaultSize: "1x1",
        defaultEnabled: true,
        render: () => (
          <Link
            to="/workspace/mail"
            data-testid="kpi-unread-mail"
            className={kpiCellClass}
          >
            <div className={kpiLabelClass}>
              {t("workspace.home.kpi_unread_mail")}
            </div>
            {foldersQuery.isLoading ? (
              <Skeleton className="h-7 w-10" />
            ) : foldersQuery.isError ? (
              <span className="text-sm text-[var(--um-danger-text)]">—</span>
            ) : (
              <div className="flex items-baseline gap-2">
                <p
                  className={cn(
                    kpiNumClass,
                    unreadMailCount > 0
                      ? "text-[var(--um-ink)]"
                      : "text-[var(--um-ink-muted)]",
                  )}
                >
                  {unreadMailCount}
                </p>
                {unreadMailCount > 0 && (
                  <span
                    aria-hidden="true"
                    className="inline-block h-[7px] w-[7px] self-center rounded-full bg-[var(--brand-primary)]"
                  />
                )}
              </div>
            )}
          </Link>
        ),
      },
      {
        id: "core:kpi-today-events",
        titleKey: "workspace.home.kpi_today_events",
        icon: <Calendar className="h-3.5 w-3.5" />,
        slot: "kpi",
        defaultSize: "1x1",
        defaultEnabled: true,
        render: () => (
          <Link
            to="/workspace/calendar"
            data-testid="kpi-today-events"
            className={kpiCellClass}
          >
            <div className={kpiLabelClass}>
              {t("workspace.home.kpi_today_events")}
            </div>
            {eventsQuery.isLoading ? (
              <Skeleton className="h-7 w-10" />
            ) : eventsQuery.isError ? (
              <span className="text-sm text-[var(--um-danger-text)]">—</span>
            ) : (
              <p
                className={cn(
                  kpiNumClass,
                  todayEventsCount > 0
                    ? "text-[var(--um-ink)]"
                    : "text-[var(--um-ink-muted)]",
                )}
              >
                {todayEventsCount}
              </p>
            )}
          </Link>
        ),
      },
      {
        id: "core:kpi-open-tasks",
        titleKey: "workspace.home.kpi_open_tasks",
        icon: <CheckSquare className="h-3.5 w-3.5" />,
        slot: "kpi",
        defaultSize: "1x1",
        defaultEnabled: true,
        render: () => (
          <Link
            to="/workspace/tasks"
            data-testid="kpi-open-tasks"
            className={kpiCellClass}
          >
            <div className={kpiLabelClass}>
              {t("workspace.home.kpi_open_tasks")}
            </div>
            {tasksQuery.isLoading ? (
              <Skeleton className="h-7 w-14" />
            ) : tasksQuery.isError ? (
              <span className="text-sm text-[var(--um-danger-text)]">—</span>
            ) : (
              <div className="flex items-baseline gap-2">
                <p
                  className={cn(
                    kpiNumClass,
                    openTasksCount > 0
                      ? "text-[var(--um-ink)]"
                      : "text-[var(--um-ink-muted)]",
                  )}
                >
                  {openTasksCount}
                </p>
                {overdueTasksCount > 0 && (
                  <span
                    data-testid="kpi-overdue-badge"
                    className="rounded-full bg-[var(--um-warning-fill)] px-[7px] py-0.5 text-[11px] font-medium text-[var(--um-warning-text)]"
                  >
                    {t("workspace.home.kpi_overdue_badge", {
                      count: overdueTasksCount,
                    })}
                  </span>
                )}
              </div>
            )}
          </Link>
        ),
      },
      {
        id: "core:kpi-storage",
        titleKey: "workspace.home.kpi_storage",
        icon: <HardDrive className="h-3.5 w-3.5" />,
        slot: "kpi",
        defaultSize: "1x1",
        defaultEnabled: true,
        render: () => {
          const quota = quotaQuery.data;
          const usedPercent =
            quota && quota.quota_bytes > 0
              ? Math.min(
                  100,
                  Math.round((quota.used_bytes / quota.quota_bytes) * 100),
                )
              : 0;
          return (
            <Link
              to="/workspace/settings?tab=quota"
              data-testid="kpi-storage"
              className={kpiCellClass}
            >
              <div className={kpiLabelClass}>
                {t("workspace.home.kpi_storage")}
              </div>
              {quotaQuery.isLoading ? (
                <Skeleton className="h-7 w-20" />
              ) : quotaQuery.isError ? (
                <span className="text-sm text-[var(--um-danger-text)]">—</span>
              ) : quota && quota.quota_bytes > 0 ? (
                <div>
                  <div className="flex min-w-0 flex-wrap items-baseline gap-x-1.5 gap-y-0.5">
                    <p
                      className={cn(
                        "shrink-0 text-[17px] font-semibold leading-[1.3] tracking-[-0.02em] tabular-nums",
                        quota.used_bytes > 0
                          ? "text-[var(--um-ink)]"
                          : "text-[var(--um-ink-muted)]",
                      )}
                    >
                      {formatBytes(quota.used_bytes)}
                    </p>
                    <span className="whitespace-nowrap text-[13px] tabular-nums text-[var(--um-ink-muted)]">
                      / {formatBytes(quota.quota_bytes)}
                    </span>
                    <span className="ml-auto shrink-0 text-xs tabular-nums text-[var(--um-ink-muted)]">
                      {usedPercent}%
                    </span>
                  </div>
                  <div
                    className="mt-2 h-1 w-full overflow-hidden rounded-full bg-[var(--um-surface-subtle)]"
                    aria-hidden="true"
                  >
                    <div
                      className="h-full rounded-full bg-[var(--um-ink-secondary)] transition-[width]"
                      style={{
                        width: `${Math.max(usedPercent, quota.used_bytes > 0 ? 3 : 0)}%`,
                      }}
                    />
                  </div>
                </div>
              ) : quota ? (
                <div className="flex min-w-0 items-baseline gap-1.5">
                  <p
                    className={cn(
                      "shrink-0 text-[17px] font-semibold leading-[1.3] tracking-[-0.02em] tabular-nums",
                      quota.used_bytes > 0
                        ? "text-[var(--um-ink)]"
                        : "text-[var(--um-ink-muted)]",
                    )}
                  >
                    {formatBytes(quota.used_bytes)}
                  </p>
                  <span className="truncate text-[13px] text-[var(--um-ink-muted)]">
                    / {t("workspace.home.kpi_storage_unlimited")}
                  </span>
                </div>
              ) : (
                <p className="truncate text-[17px] font-semibold leading-[1.3] text-[var(--um-ink-muted)]">
                  {t("workspace.home.kpi_storage_unlimited")}
                </p>
              )}
            </Link>
          );
        },
      },
      {
        id: "core:unread-mail",
        titleKey: "workspace.home.section_recent_mail",
        icon: <Mail className="h-3.5 w-3.5" />,
        defaultSize: "2x1",
        defaultEnabled: true,
        defaultConfig: { limit: 7, unread_only: false },
        configSchema: {
          type: "object",
          properties: {
            limit: {
              type: "number",
              title_key: "workspace.home.widget_opt_limit",
              minimum: 1,
              maximum: 20,
              default: 7,
            },
            unread_only: {
              type: "boolean",
              title_key: "workspace.home.widget_opt_unread_only",
              default: false,
            },
          },
        },
        render: ({ config }) => {
          const limit =
            typeof config.limit === "number" && config.limit > 0
              ? Math.min(20, config.limit)
              : 7;
          const unreadOnly = Boolean(config.unread_only);
          const allMsgs = messagesQuery.data?.messages ?? [];
          const filteredMsgs = (
            unreadOnly
              ? allMsgs.filter((m) => !hasFlag(m.flags, "\\Seen"))
              : allMsgs
          ).slice(0, limit);

          return (
            <PaperCard
              testId="section-recent-mail"
              title={t("workspace.home.section_recent_mail")}
              linkTo="/workspace/mail"
              linkLabel={t("workspace.home.view_all")}
            >
              {messagesQuery.isLoading ? (
                <ListSkeleton rows={4} />
              ) : messagesQuery.isError ? (
                <SectionError
                  testId="recent-mail-error"
                  onRetry={() => void messagesQuery.refetch()}
                />
              ) : filteredMsgs.length === 0 ? (
                <WidgetEmptyState
                  icon={<Mail className="h-5 w-5" />}
                  title={t("workspace.home.empty_mail")}
                />
              ) : (
                <ul>
                  {filteredMsgs.map((msg) => {
                    const isUnread = !hasFlag(msg.flags, "\\Seen");
                    const sender = formatSenderName(msg.from) || "—";
                    const subject =
                      msg.subject?.trim() || t("workspace.home.no_subject");
                    const folderEnc = msg.folder_enc || inboxFolderEnc;
                    const readUrl = `/workspace/mail/read?folder=${encodeURIComponent(folderEnc)}&uid=${msg.uid}`;
                    return (
                      <li
                        key={`${folderEnc}-${msg.uid}`}
                        className="border-b border-[var(--um-border)] last:border-b-0"
                      >
                        <Link
                          to={readUrl}
                          data-testid={`recent-mail-item-${msg.uid}`}
                          className={cn(rowLinkClass, "items-baseline gap-3.5")}
                        >
                          <div className="min-w-0 flex-1">
                            <div
                              className={cn(
                                "flex items-center gap-[7px] text-[13px]",
                                isUnread
                                  ? "font-semibold text-[var(--um-ink)]"
                                  : "font-normal text-[var(--um-ink-secondary)]",
                              )}
                            >
                              {isUnread && (
                                <span
                                  aria-hidden="true"
                                  className="h-[7px] w-[7px] shrink-0 rounded-full bg-[var(--brand-primary)]"
                                />
                              )}
                              <span className="truncate">{sender}</span>
                            </div>
                            <p className="mt-0.5 truncate text-[13.5px] text-[var(--um-ink-secondary)]">
                              {subject}
                            </p>
                          </div>
                          <span className="shrink-0 whitespace-nowrap text-[11.5px] tabular-nums text-[var(--um-ink-muted)]">
                            {formatMessageTime(
                              msg.date ||
                                msg.received_date ||
                                msg.internal_date,
                            )}
                          </span>
                        </Link>
                      </li>
                    );
                  })}
                </ul>
              )}
            </PaperCard>
          );
        },
      },
      {
        id: "core:upcoming-events",
        titleKey: "workspace.home.section_schedule",
        icon: <Calendar className="h-3.5 w-3.5" />,
        defaultSize: "1x1",
        defaultEnabled: true,
        defaultConfig: { limit: 6, days_ahead: 3 },
        configSchema: {
          type: "object",
          properties: {
            limit: {
              type: "number",
              title_key: "workspace.home.widget_opt_limit",
              minimum: 1,
              maximum: 20,
              default: 6,
            },
            days_ahead: {
              type: "number",
              title_key: "workspace.home.widget_opt_days_ahead",
              minimum: 1,
              maximum: 14,
              default: 3,
            },
          },
        },
        render: ({ config }) => {
          const limit =
            typeof config.limit === "number" && config.limit > 0
              ? Math.min(20, config.limit)
              : 6;
          const daysAhead =
            typeof config.days_ahead === "number" && config.days_ahead > 0
              ? config.days_ahead
              : 3;
          const cutoffMs =
            startOfToday.getTime() + (daysAhead + 1) * 24 * 60 * 60 * 1000;
          const items = sortedEvents
            .filter((ev) => {
              const ms = new Date(ev.starts_at).getTime();
              return Number.isNaN(ms) || ms < cutoffMs;
            })
            .slice(0, limit);

          return (
            <PaperCard
              testId="section-schedule"
              title={t("workspace.home.section_schedule")}
              linkTo="/workspace/calendar"
              linkLabel={t("workspace.home.view_all")}
            >
              {eventsQuery.isLoading ? (
                <ListSkeleton rows={3} />
              ) : eventsQuery.isError ? (
                <SectionError
                  testId="schedule-error"
                  onRetry={() => void eventsQuery.refetch()}
                />
              ) : items.length === 0 ? (
                <WidgetEmptyState
                  icon={<Calendar className="h-5 w-5" />}
                  title={t("workspace.home.empty_schedule")}
                  action={
                    <Link
                      to="/workspace/calendar?new=1"
                      data-testid="empty-schedule-new-event-btn"
                      className={btnSecondary}
                    >
                      <Plus className="h-3.5 w-3.5" />
                      {t("workspace.home.quick_new_event")}
                    </Link>
                  }
                />
              ) : (
                <ul>
                  {items.map((ev) => (
                    <li
                      key={ev.id}
                      className="border-b border-[var(--um-border)] last:border-b-0"
                    >
                      <Link
                        to={`/workspace/calendar?event=${ev.id}&date=${ev.starts_at.slice(0, 10)}`}
                        data-testid={`schedule-event-item-${ev.id}`}
                        className={cn(rowLinkClass, "gap-3.5")}
                      >
                        <span className="w-[84px] shrink-0 pt-px text-xs tabular-nums text-[var(--um-ink-muted)]">
                          {formatEventDayLabel(ev.starts_at)}{" "}
                          {formatH23TimeShort(ev.starts_at)}
                        </span>
                        <div className="min-w-0 flex-1">
                          <p className="truncate text-[13.5px] font-medium text-[var(--um-ink)]">
                            {ev.summary}
                          </p>
                          <p className="mt-0.5 text-xs tabular-nums text-[var(--um-ink-muted)]">
                            {formatH23TimeShort(ev.starts_at)} –{" "}
                            {formatH23TimeShort(ev.ends_at)}
                          </p>
                        </div>
                      </Link>
                    </li>
                  ))}
                </ul>
              )}
            </PaperCard>
          );
        },
      },
      {
        id: "core:my-tasks",
        titleKey: "workspace.home.section_my_tasks",
        icon: <CheckSquare className="h-3.5 w-3.5" />,
        defaultSize: "2x1",
        defaultEnabled: true,
        defaultConfig: { limit: 6 },
        configSchema: {
          type: "object",
          properties: {
            limit: {
              type: "number",
              title_key: "workspace.home.widget_opt_limit",
              minimum: 1,
              maximum: 20,
              default: 6,
            },
          },
        },
        render: ({ config }) => {
          const limit =
            typeof config.limit === "number" && config.limit > 0
              ? Math.min(20, config.limit)
              : 6;
          const items = topTasks.slice(0, limit);

          return (
            <PaperCard
              testId="section-my-tasks"
              title={t("workspace.home.section_my_tasks")}
              linkTo="/workspace/tasks"
              linkLabel={t("workspace.home.view_all")}
            >
              <form
                onSubmit={handleQuickTaskSubmit}
                className="flex items-center gap-2 border-b border-[var(--um-border)] pb-3 pt-2.5"
              >
                <input
                  value={quickTaskTitle}
                  onChange={(e) => setQuickTaskTitle(e.target.value)}
                  placeholder={t("workspace.home.quick_task_placeholder")}
                  data-testid="quick-task-input"
                  aria-label={t("workspace.home.quick_task_placeholder")}
                  className={cn(vellumInput, "min-w-0 flex-1")}
                />
                <button
                  type="submit"
                  disabled={
                    !quickTaskTitle.trim() || createTaskMutation.isPending
                  }
                  data-testid="quick-task-add-btn"
                  className={cn(
                    btnSecondary,
                    "h-[34px] shrink-0 disabled:cursor-not-allowed disabled:opacity-50",
                  )}
                >
                  <Plus className="h-3.5 w-3.5" />
                  {t("workspace.home.quick_task_add")}
                </button>
              </form>

              {tasksQuery.isLoading ? (
                <div className="pt-3">
                  <ListSkeleton rows={4} />
                </div>
              ) : tasksQuery.isError ? (
                <div className="pt-3">
                  <SectionError
                    testId="my-tasks-error"
                    onRetry={() => void tasksQuery.refetch()}
                  />
                </div>
              ) : items.length === 0 ? (
                <WidgetEmptyState
                  icon={<CheckSquare className="h-5 w-5" />}
                  title={t("workspace.home.empty_tasks")}
                />
              ) : (
                <ul>
                  {items.map((task) => {
                    const dueMs = task.due_at
                      ? new Date(task.due_at).getTime()
                      : NaN;
                    const isOverdue =
                      !Number.isNaN(dueMs) && dueMs < startOfToday.getTime();
                    const isDueToday =
                      !Number.isNaN(dueMs) &&
                      dueMs >= startOfToday.getTime() &&
                      dueMs < startOfTomorrow.getTime();

                    return (
                      <li
                        key={task.id}
                        data-testid={`home-task-item-${task.id}`}
                        className="flex items-center justify-between gap-3 border-b border-[var(--um-border)] py-2.5 last:border-b-0"
                      >
                        <div className="flex min-w-0 items-center gap-2.5">
                          <Checkbox
                            aria-label={task.title}
                            data-testid={`home-task-checkbox-${task.id}`}
                            checked={completingTaskId === task.id}
                            disabled={completingTaskId === task.id}
                            onCheckedChange={() =>
                              completeTaskMutation.mutate(task.id)
                            }
                          />
                          <Link
                            to={`/workspace/tasks?task=${task.id}`}
                            className="truncate text-[13.5px] text-[var(--um-ink)] hover:underline underline-offset-4"
                          >
                            {task.title}
                          </Link>
                        </div>

                        <div className="flex shrink-0 items-center gap-1.5">
                          {isOverdue && (
                            <span className={vellumTagTerracotta}>
                              {t("workspace.home.task_due_overdue")}
                            </span>
                          )}
                          {isDueToday && (
                            <span className={vellumTagAmber}>
                              {t("workspace.home.task_due_today")}
                            </span>
                          )}
                          <span
                            className={
                              task.priority === "urgent"
                                ? vellumTagTerracotta
                                : task.priority === "high"
                                  ? vellumTagAmber
                                  : vellumTag
                            }
                          >
                            {t(`workspace.tasks.priority.${task.priority}`, {
                              defaultValue: task.priority,
                            })}
                          </span>
                        </div>
                      </li>
                    );
                  })}
                </ul>
              )}
            </PaperCard>
          );
        },
      },
      {
        id: "core:recent-notes",
        titleKey: "workspace.home.section_recent_notes",
        icon: <StickyNote className="h-3.5 w-3.5" />,
        defaultSize: "1x1",
        defaultEnabled: true,
        defaultConfig: { limit: 5 },
        configSchema: {
          type: "object",
          properties: {
            limit: {
              type: "number",
              title_key: "workspace.home.widget_opt_limit",
              minimum: 1,
              maximum: 20,
              default: 5,
            },
          },
        },
        render: ({ config }) => {
          const limit =
            typeof config.limit === "number" && config.limit > 0
              ? Math.min(20, config.limit)
              : 5;
          const items = (notesQuery.data ?? []).slice(0, limit);

          return (
            <PaperCard
              testId="section-recent-notes"
              title={t("workspace.home.section_recent_notes")}
              linkTo="/workspace/notes"
              linkLabel={t("workspace.home.view_all")}
            >
              {notesQuery.isLoading ? (
                <ListSkeleton rows={3} />
              ) : notesQuery.isError ? (
                <SectionError
                  testId="recent-notes-error"
                  onRetry={() => void notesQuery.refetch()}
                />
              ) : items.length === 0 ? (
                <WidgetEmptyState
                  icon={<StickyNote className="h-5 w-5" />}
                  title={t("workspace.home.empty_notes")}
                  action={
                    <Link
                      to="/workspace/notes?new=1"
                      data-testid="empty-notes-new-note-btn"
                      className={btnSecondary}
                    >
                      <Plus className="h-3.5 w-3.5" />
                      {t("workspace.home.quick_new_note")}
                    </Link>
                  }
                />
              ) : (
                <ul>
                  {items.map((note) => (
                    <li
                      key={note.id}
                      className="border-b border-[var(--um-border)] last:border-b-0"
                    >
                      <Link
                        to={`/workspace/notes?space=${note.space_id}&note=${note.id}`}
                        data-testid={`recent-note-item-${note.id}`}
                        className={cn(rowLinkClass, "items-center gap-3")}
                      >
                        <div className="flex min-w-0 items-center gap-2">
                          <span className="truncate text-[13.5px] font-medium text-[var(--um-ink)]">
                            {note.title?.trim() ||
                              t("workspace.home.untitled_note")}
                          </span>
                          {note.space_name && (
                            <span className={cn(vellumTag, "shrink-0")}>
                              {note.space_name}
                            </span>
                          )}
                        </div>
                        <span className="shrink-0 text-[11.5px] tabular-nums text-[var(--um-ink-muted)]">
                          {formatH23Date(note.updated_at)}
                        </span>
                      </Link>
                    </li>
                  ))}
                </ul>
              )}
            </PaperCard>
          );
        },
      },
      {
        id: "core:storage-quota",
        titleKey: "workspace.home.widget_storage_title",
        icon: <HardDrive className="h-3.5 w-3.5" />,
        defaultSize: "1x1",
        defaultEnabled: false,
        render: () => (
          <PaperCard
            testId="section-storage-quota"
            title={t("workspace.home.widget_storage_title")}
            linkTo="/workspace/settings?tab=quota"
            linkLabel={t("workspace.home.view_all")}
          >
            <div className="pt-3">
              {quotaQuery.isLoading ? (
                <Skeleton className="h-10 w-full" />
              ) : quotaQuery.isError ? (
                <SectionError
                  testId="storage-quota-error"
                  onRetry={() => void quotaQuery.refetch()}
                />
              ) : quotaQuery.data && quotaQuery.data.quota_bytes > 0 ? (
                <div className="space-y-2">
                  <div className="flex items-baseline justify-between gap-2">
                    <span className="text-2xl font-semibold tabular-nums text-[var(--um-ink)]">
                      {Math.min(
                        100,
                        Math.round(
                          (quotaQuery.data.used_bytes /
                            quotaQuery.data.quota_bytes) *
                            100,
                        ),
                      )}
                      %
                    </span>
                    <span className="text-xs tabular-nums text-[var(--um-ink-muted)]">
                      {formatBytes(quotaQuery.data.used_bytes)} /{" "}
                      {formatBytes(quotaQuery.data.quota_bytes)}
                    </span>
                  </div>
                  <div className="h-1 w-full overflow-hidden rounded-full bg-[var(--um-surface-subtle)]">
                    <div
                      className="h-full rounded-full bg-[var(--um-ink-secondary)] transition-[width]"
                      style={{
                        width: `${Math.min(
                          100,
                          Math.round(
                            (quotaQuery.data.used_bytes /
                              quotaQuery.data.quota_bytes) *
                              100,
                          ),
                        )}%`,
                      }}
                    />
                  </div>
                </div>
              ) : (
                <div className="space-y-1">
                  <p className="text-lg font-semibold text-[var(--um-ink)]">
                    {t("workspace.home.widget_storage_unlimited")}
                  </p>
                  {quotaQuery.data && (
                    <p className="text-xs tabular-nums text-[var(--um-ink-muted)]">
                      {t("workspace.home.widget_storage_used")}:{" "}
                      {formatBytes(quotaQuery.data.used_bytes)}
                    </p>
                  )}
                </div>
              )}
            </div>
          </PaperCard>
        ),
      },
    ],
    [
      foldersQuery.isLoading,
      foldersQuery.isError,
      unreadMailCount,
      todayEventsCount,
      openTasksCount,
      overdueTasksCount,
      messagesQuery.data,
      messagesQuery.isLoading,
      messagesQuery.isError,
      inboxFolderEnc,
      eventsQuery.isLoading,
      eventsQuery.isError,
      sortedEvents,
      startOfToday,
      startOfTomorrow,
      tasksQuery.isLoading,
      tasksQuery.isError,
      topTasks,
      quickTaskTitle,
      createTaskMutation.isPending,
      completingTaskId,
      notesQuery.data,
      notesQuery.isLoading,
      notesQuery.isError,
      quotaQuery.data,
      quotaQuery.isLoading,
      quotaQuery.isError,
      t,
    ],
  );

  return (
    <div
      data-testid="workspace-home-page"
      className="mx-auto flex w-full max-w-[1080px] flex-col gap-[26px] px-4 py-[18px] md:px-9 md:pb-10 md:pt-8"
    >
      {/* Header */}
      <header className="flex flex-col gap-4 border-b border-[var(--um-border)] pb-[18px] sm:flex-row sm:items-end sm:justify-between motion-safe:animate-in motion-safe:fade-in-0 motion-safe:slide-in-from-bottom-1 duration-200">
        <div className="min-w-0">
          <p className={cn(vellumEyebrow, "mb-1 tabular-nums")}>{eyebrow}</p>
          <h1
            data-testid="workspace-home-greeting"
            className={cn(vellumPageTitle, "truncate")}
          >
            {greetingText}
          </h1>
        </div>

        <div className="flex flex-wrap items-center gap-2.5">
          {builtinAccess.tasks && (
            <Link
              to="/workspace/tasks?new=1"
              data-testid="quick-action-task"
              className={btnQuiet}
            >
              <CheckSquare className="h-3.5 w-3.5" />
              {t("workspace.home.quick_new_task")}
            </Link>
          )}
          {builtinAccess.notes && (
            <Link
              to="/workspace/notes?new=1"
              data-testid="quick-action-note"
              className={btnQuiet}
            >
              <FileText className="h-3.5 w-3.5" />
              {t("workspace.home.quick_new_note")}
            </Link>
          )}
          <button
            type="button"
            data-testid={
              editingLayout
                ? "save-home-widgets-btn"
                : "customize-home-widgets-btn"
            }
            aria-pressed={editingLayout}
            onClick={() =>
              editingLayout
                ? widgetsRef.current?.finishEditing()
                : widgetsRef.current?.startEditing()
            }
            className={btnSecondary}
          >
            {editingLayout ? (
              <Check className="h-3.5 w-3.5" />
            ) : (
              <SlidersHorizontal className="h-3.5 w-3.5" />
            )}
            {editingLayout
              ? t("workspace.home.done_editing")
              : t("workspace.home.edit_layout")}
          </button>
          <Link
            to="/workspace/calendar?new=1"
            data-testid="quick-action-event"
            className={btnSecondary}
          >
            <Calendar className="h-3.5 w-3.5" />
            {t("workspace.home.quick_new_event")}
          </Link>
          <Link
            to="/workspace/mail/compose"
            data-testid="quick-action-compose"
            className={btnPrimary}
          >
            <PenSquare className="h-3.5 w-3.5" />
            {t("workspace.home.quick_compose")}
          </Link>
        </div>
      </header>

      {/* Sortable core home widgets (KPI strip + 7:5 overview). */}
      <div className="motion-safe:animate-in motion-safe:fade-in-0 motion-safe:slide-in-from-bottom-1 duration-200 delay-75 fill-mode-both">
        <WorkspaceHomeWidgets
          ref={widgetsRef}
          externalEditTrigger
          onEditingChange={setEditingLayout}
          coreWidgets={coreWidgets.filter(
            (widget) =>
              (builtinAccess.tasks ||
                (widget.id !== "core:kpi-open-tasks" &&
                  widget.id !== "core:my-tasks")) &&
              (builtinAccess.notes || widget.id !== "core:recent-notes"),
          )}
          mailboxScope={mailboxScope}
        />
      </div>

      {/* App-provided `home.widgets` panels (sandboxed iframes). */}
      <div
        data-testid="home-plugin-widgets"
        className="empty:hidden motion-safe:animate-in motion-safe:fade-in-0 duration-200"
      >
        <WorkspaceUIActions point="home.widgets" display="panel" context={{}} />
      </div>
    </div>
  );
}

export function WorkspaceHomePage() {
  const HomeTemplate = WorkspaceHomePageDefault;
  return <HomeTemplate />;
}
