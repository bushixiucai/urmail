import { useBuiltinAccess } from "../builtin-access";
import { useMemo, useState, type FormEvent, type ReactNode } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import {
  AlertCircle,
  Calendar,
  CheckSquare,
  FileText,
  HardDrive,
  Inbox,
  Mail,
  PenSquare,
  Plus,
  RefreshCw,
  StickyNote,
} from "lucide-react";
import { useOptionalAuth } from "@/app/auth-context";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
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
} from "@/features/workspace/home/workspace-home-widgets";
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
      <div className="mb-2 text-muted-foreground/70">{icon}</div>
      <p className="text-sm text-muted-foreground">{title}</p>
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
      className="flex flex-col items-center justify-center gap-3 rounded-lg border border-dashed border-border bg-card/50 px-4 py-8 text-center"
    >
      <div className="flex items-center gap-2 text-sm text-muted-foreground">
        <AlertCircle className="h-4 w-4 text-destructive" />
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
            className="group flex h-full flex-col justify-center gap-1 px-4 py-3 transition-colors duration-150 hover:bg-accent/50 focus:outline-none focus-visible:bg-accent/50"
          >
            <div className="text-xs font-medium text-muted-foreground truncate">
              {t("workspace.home.kpi_unread_mail")}
            </div>
            {foldersQuery.isLoading ? (
              <Skeleton className="h-7 w-10" />
            ) : foldersQuery.isError ? (
              <span className="text-sm text-destructive">—</span>
            ) : (
              <div className="flex items-center gap-1.5">
                <p
                  className={cn(
                    "text-2xl font-semibold leading-tight tracking-tight tabular-nums",
                    unreadMailCount > 0
                      ? "text-foreground"
                      : "text-muted-foreground",
                  )}
                >
                  {unreadMailCount}
                </p>
                {unreadMailCount > 0 && (
                  <span
                    aria-hidden="true"
                    className="h-1.5 w-1.5 rounded-full bg-primary"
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
            className="group flex h-full flex-col justify-center gap-1.5 px-5 py-3.5 transition-colors duration-150 hover:bg-accent/50 focus:outline-none focus-visible:bg-accent/50"
          >
            <div className="text-xs font-medium text-muted-foreground truncate">
              {t("workspace.home.kpi_today_events")}
            </div>
            {eventsQuery.isLoading ? (
              <Skeleton className="h-7 w-10" />
            ) : eventsQuery.isError ? (
              <span className="text-sm text-destructive">—</span>
            ) : (
              <p
                className={cn(
                  "text-2xl font-semibold leading-tight tracking-tight tabular-nums",
                  todayEventsCount > 0
                    ? "text-foreground"
                    : "text-muted-foreground",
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
            className="group flex h-full flex-col justify-center gap-1.5 px-5 py-3.5 transition-colors duration-150 hover:bg-accent/50 focus:outline-none focus-visible:bg-accent/50"
          >
            <div className="text-xs font-medium text-muted-foreground truncate">
              {t("workspace.home.kpi_open_tasks")}
            </div>
            {tasksQuery.isLoading ? (
              <Skeleton className="h-7 w-14" />
            ) : tasksQuery.isError ? (
              <span className="text-sm text-destructive">—</span>
            ) : (
              <div className="flex items-center gap-2">
                <p
                  className={cn(
                    "text-2xl font-semibold leading-tight tracking-tight tabular-nums",
                    openTasksCount > 0
                      ? "text-foreground"
                      : "text-muted-foreground",
                  )}
                >
                  {openTasksCount}
                </p>
                {overdueTasksCount > 0 && (
                  <Badge
                    variant="destructive"
                    data-testid="kpi-overdue-badge"
                    className="px-1.5 py-0 text-[11px]"
                  >
                    {t("workspace.home.kpi_overdue_badge", {
                      count: overdueTasksCount,
                    })}
                  </Badge>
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
        render: () => (
          <Link
            to="/workspace/settings?tab=quota"
            data-testid="kpi-storage"
            className="group flex h-full min-w-0 flex-col justify-center gap-1.5 px-5 py-3.5 transition-colors duration-150 hover:bg-accent/50 focus:outline-none focus-visible:bg-accent/50"
          >
            <div className="text-xs font-medium text-muted-foreground truncate">
              {t("workspace.home.kpi_storage")}
            </div>
            {quotaQuery.isLoading ? (
              <Skeleton className="h-7 w-20" />
            ) : quotaQuery.isError ? (
              <span className="text-sm text-destructive">—</span>
            ) : quotaQuery.data && quotaQuery.data.quota_bytes > 0 ? (
              <div className="space-y-1.5">
                <div className="flex min-w-0 items-baseline justify-between gap-1.5">
                  <div className="flex min-w-0 items-baseline gap-1.5">
                    <p
                      className={cn(
                        "shrink-0 text-2xl font-semibold leading-tight tracking-tight tabular-nums",
                        quotaQuery.data.used_bytes > 0
                          ? "text-foreground"
                          : "text-muted-foreground",
                      )}
                    >
                      {formatBytes(quotaQuery.data.used_bytes)}
                    </p>
                    <span className="truncate text-xs tabular-nums text-muted-foreground">
                      / {formatBytes(quotaQuery.data.quota_bytes)}
                    </span>
                  </div>
                  <span className="shrink-0 text-xs tabular-nums text-muted-foreground">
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
                </div>
                <div className="h-1 w-full overflow-hidden rounded-full bg-muted">
                  <div
                    className="h-full rounded-full bg-foreground/60 transition-all"
                    style={{
                      width: `${Math.min(
                        100,
                        Math.max(
                          4,
                          Math.round(
                            (quotaQuery.data.used_bytes /
                              quotaQuery.data.quota_bytes) *
                              100,
                          ),
                        ),
                      )}%`,
                    }}
                  />
                </div>
              </div>
            ) : quotaQuery.data ? (
              <div className="flex min-w-0 items-baseline gap-1.5">
                <p
                  className={cn(
                    "shrink-0 text-2xl font-semibold leading-tight tracking-tight tabular-nums",
                    quotaQuery.data.used_bytes > 0
                      ? "text-foreground"
                      : "text-muted-foreground",
                  )}
                >
                  {formatBytes(quotaQuery.data.used_bytes)}
                </p>
                <span className="truncate text-xs text-muted-foreground">
                  / {t("workspace.home.kpi_storage_unlimited")}
                </span>
              </div>
            ) : (
              <p className="truncate text-2xl font-semibold leading-tight tracking-tight text-muted-foreground">
                {t("workspace.home.kpi_storage_unlimited")}
              </p>
            )}
          </Link>
        ),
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
            <Card
              data-testid="section-recent-mail"
              className="rounded-xl border-border bg-card shadow-none"
            >
              <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-3">
                <CardTitle className="text-[15px] font-semibold tracking-tight">
                  {t("workspace.home.section_recent_mail")}
                </CardTitle>
                <Link
                  to="/workspace/mail"
                  className="text-xs font-medium text-primary hover:underline"
                >
                  {t("workspace.home.view_all")}
                </Link>
              </CardHeader>
              <CardContent>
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
                  <ul className="divide-y divide-border">
                    {filteredMsgs.map((msg) => {
                      const isUnread = !hasFlag(msg.flags, "\\Seen");
                      const sender = formatSenderName(msg.from) || "—";
                      const subject =
                        msg.subject?.trim() || t("workspace.home.no_subject");
                      const folderEnc = msg.folder_enc || inboxFolderEnc;
                      const readUrl = `/workspace/mail/read?folder=${encodeURIComponent(folderEnc)}&uid=${msg.uid}`;
                      return (
                        <li key={`${folderEnc}-${msg.uid}`}>
                          <Link
                            to={readUrl}
                            data-testid={`recent-mail-item-${msg.uid}`}
                            className="-mx-2 flex items-start justify-between gap-3 rounded-md px-2 py-2.5 transition-colors hover:bg-accent/50"
                          >
                            <div className="flex min-w-0 items-start gap-2">
                              {isUnread && (
                                <span
                                  aria-hidden="true"
                                  className="mt-1.5 h-1.5 w-1.5 shrink-0 rounded-full bg-primary"
                                />
                              )}
                              <div className="min-w-0">
                                <p
                                  className={cn(
                                    "truncate text-sm",
                                    isUnread
                                      ? "font-semibold text-foreground"
                                      : "font-normal text-foreground/85",
                                  )}
                                >
                                  {subject}
                                </p>
                                <p className="truncate text-xs text-muted-foreground">
                                  {sender}
                                </p>
                              </div>
                            </div>
                            <span className="shrink-0 text-xs tabular-nums text-muted-foreground">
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
              </CardContent>
            </Card>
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
            <Card
              data-testid="section-schedule"
              className="rounded-xl border-border bg-card shadow-none"
            >
              <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-3">
                <CardTitle className="text-[15px] font-semibold tracking-tight">
                  {t("workspace.home.section_schedule")}
                </CardTitle>
                <Link
                  to="/workspace/calendar"
                  className="text-xs font-medium text-primary hover:underline"
                >
                  {t("workspace.home.view_all")}
                </Link>
              </CardHeader>
              <CardContent>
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
                      <Button asChild variant="outline" size="sm">
                        <Link
                          to="/workspace/calendar?new=1"
                          data-testid="empty-schedule-new-event-btn"
                        >
                          <Plus className="mr-1.5 h-3.5 w-3.5" />
                          {t("workspace.home.quick_new_event")}
                        </Link>
                      </Button>
                    }
                  />
                ) : (
                  <ul className="divide-y divide-border">
                    {items.map((ev) => (
                      <li key={ev.id}>
                        <Link
                          to={`/workspace/calendar?event=${ev.id}&date=${ev.starts_at.slice(0, 10)}`}
                          data-testid={`schedule-event-item-${ev.id}`}
                          className="-mx-2 flex items-baseline gap-3 rounded-md px-2 py-2.5 transition-colors hover:bg-accent/50"
                        >
                          <span className="w-24 shrink-0 text-xs tabular-nums text-muted-foreground">
                            {formatEventDayLabel(ev.starts_at)}{" "}
                            {formatH23TimeShort(ev.starts_at)}
                          </span>
                          <div className="min-w-0 flex-1">
                            <p className="truncate text-sm font-medium text-foreground">
                              {ev.summary}
                            </p>
                            <p className="mt-0.5 text-xs tabular-nums text-muted-foreground">
                              {formatH23TimeShort(ev.starts_at)} –{" "}
                              {formatH23TimeShort(ev.ends_at)}
                            </p>
                          </div>
                        </Link>
                      </li>
                    ))}
                  </ul>
                )}
              </CardContent>
            </Card>
          );
        },
      },
      {
        id: "core:my-tasks",
        titleKey: "workspace.home.section_my_tasks",
        icon: <CheckSquare className="h-3.5 w-3.5" />,
        defaultSize: "1x1",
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
            <Card
              data-testid="section-my-tasks"
              className="rounded-xl border-border bg-card shadow-none"
            >
              <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-3">
                <CardTitle className="text-[15px] font-semibold tracking-tight">
                  {t("workspace.home.section_my_tasks")}
                </CardTitle>
                <Link
                  to="/workspace/tasks"
                  className="text-xs font-medium text-primary hover:underline"
                >
                  {t("workspace.home.view_all")}
                </Link>
              </CardHeader>
              <CardContent className="space-y-4">
                <form
                  onSubmit={handleQuickTaskSubmit}
                  className="flex items-center gap-2"
                >
                  <Input
                    value={quickTaskTitle}
                    onChange={(e) => setQuickTaskTitle(e.target.value)}
                    placeholder={t("workspace.home.quick_task_placeholder")}
                    data-testid="quick-task-input"
                    aria-label={t("workspace.home.quick_task_placeholder")}
                  />
                  <Button
                    type="submit"
                    size="sm"
                    disabled={
                      !quickTaskTitle.trim() || createTaskMutation.isPending
                    }
                    data-testid="quick-task-add-btn"
                    className="shrink-0 disabled:bg-muted disabled:text-muted-foreground disabled:opacity-100"
                  >
                    <Plus className="mr-1 h-4 w-4" />
                    {t("workspace.home.quick_task_add")}
                  </Button>
                </form>

                {tasksQuery.isLoading ? (
                  <ListSkeleton rows={4} />
                ) : tasksQuery.isError ? (
                  <SectionError
                    testId="my-tasks-error"
                    onRetry={() => void tasksQuery.refetch()}
                  />
                ) : items.length === 0 ? (
                  <WidgetEmptyState
                    icon={<CheckSquare className="h-5 w-5" />}
                    title={t("workspace.home.empty_tasks")}
                  />
                ) : (
                  <ul className="divide-y divide-border">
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
                          className="flex items-center justify-between gap-3 py-2.5"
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
                              className="truncate text-sm font-medium text-foreground hover:underline"
                            >
                              {task.title}
                            </Link>
                          </div>

                          <div className="flex shrink-0 items-center gap-1.5">
                            {isOverdue && (
                              <Badge variant="destructive">
                                {t("workspace.home.task_due_overdue")}
                              </Badge>
                            )}
                            {isDueToday && (
                              <Badge variant="warning">
                                {t("workspace.home.task_due_today")}
                              </Badge>
                            )}
                            <Badge variant="outline">
                              {t(`workspace.tasks.priority.${task.priority}`, {
                                defaultValue: task.priority,
                              })}
                            </Badge>
                          </div>
                        </li>
                      );
                    })}
                  </ul>
                )}
              </CardContent>
            </Card>
          );
        },
      },
      {
        id: "core:recent-notes",
        titleKey: "workspace.home.section_recent_notes",
        icon: <StickyNote className="h-3.5 w-3.5" />,
        defaultSize: "2x1",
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
            <Card
              data-testid="section-recent-notes"
              className="rounded-xl border-border bg-card shadow-none"
            >
              <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-3">
                <CardTitle className="text-[15px] font-semibold tracking-tight">
                  {t("workspace.home.section_recent_notes")}
                </CardTitle>
                <Link
                  to="/workspace/notes"
                  className="text-xs font-medium text-primary hover:underline"
                >
                  {t("workspace.home.view_all")}
                </Link>
              </CardHeader>
              <CardContent>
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
                      <Button asChild variant="outline" size="sm">
                        <Link
                          to="/workspace/notes?new=1"
                          data-testid="empty-notes-new-note-btn"
                        >
                          <Plus className="mr-1.5 h-3.5 w-3.5" />
                          {t("workspace.home.quick_new_note")}
                        </Link>
                      </Button>
                    }
                  />
                ) : (
                  <ul className="divide-y divide-border">
                    {items.map((note) => (
                      <li key={note.id}>
                        <Link
                          to={`/workspace/notes?space=${note.space_id}&note=${note.id}`}
                          data-testid={`recent-note-item-${note.id}`}
                          className="-mx-2 flex items-center justify-between gap-3 rounded-md px-2 py-2.5 transition-colors hover:bg-accent/50"
                        >
                          <div className="flex min-w-0 items-center gap-2">
                            <StickyNote className="h-4 w-4 shrink-0 text-muted-foreground" />
                            <span className="truncate text-sm font-medium text-foreground">
                              {note.title?.trim() ||
                                t("workspace.home.untitled_note")}
                            </span>
                            {note.space_name && (
                              <Badge variant="secondary">
                                {note.space_name}
                              </Badge>
                            )}
                          </div>
                          <span className="shrink-0 text-xs tabular-nums text-muted-foreground">
                            {formatH23Date(note.updated_at)}
                          </span>
                        </Link>
                      </li>
                    ))}
                  </ul>
                )}
              </CardContent>
            </Card>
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
          <Card
            data-testid="section-storage-quota"
            className="rounded-xl border-border bg-card shadow-none"
          >
            <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-3">
              <CardTitle className="text-[15px] font-semibold tracking-tight">
                {t("workspace.home.widget_storage_title")}
              </CardTitle>
              <Link
                to="/workspace/settings?tab=quota"
                className="text-xs font-medium text-primary hover:underline"
              >
                {t("workspace.home.view_all")}
              </Link>
            </CardHeader>
            <CardContent>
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
                    <span className="text-2xl font-semibold tabular-nums text-foreground">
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
                    <span className="text-xs tabular-nums text-muted-foreground">
                      {formatBytes(quotaQuery.data.used_bytes)} /{" "}
                      {formatBytes(quotaQuery.data.quota_bytes)}
                    </span>
                  </div>
                  <div className="h-2 w-full overflow-hidden rounded-full bg-muted">
                    <div
                      className="h-full rounded-full bg-primary transition-all"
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
                  <p className="text-lg font-semibold text-foreground">
                    {t("workspace.home.widget_storage_unlimited")}
                  </p>
                  {quotaQuery.data && (
                    <p className="text-xs tabular-nums text-muted-foreground">
                      {t("workspace.home.widget_storage_used")}:{" "}
                      {formatBytes(quotaQuery.data.used_bytes)}
                    </p>
                  )}
                </div>
              )}
            </CardContent>
          </Card>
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
      className="mx-auto w-full max-w-[1160px] space-y-6 px-4 py-6 sm:px-6 lg:px-8"
    >
      {/* Header */}
      <header className="flex flex-col gap-4 border-b border-border/70 pb-5 sm:flex-row sm:items-end sm:justify-between motion-safe:animate-in motion-safe:fade-in-0 motion-safe:slide-in-from-bottom-1 duration-200">
        <div className="space-y-1">
          <p className="text-xs text-muted-foreground tabular-nums">
            {formattedToday}
          </p>
          <h1
            data-testid="workspace-home-greeting"
            className="text-[26px] font-semibold leading-tight tracking-tight text-foreground"
          >
            {greetingText}
          </h1>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <Button
            asChild
            size="sm"
            data-testid="quick-action-compose"
            className="transition-transform active:scale-[0.97]"
          >
            <Link to="/workspace/mail/compose">
              <PenSquare className="mr-1.5 h-4 w-4" />
              {t("workspace.home.quick_compose")}
            </Link>
          </Button>
          {builtinAccess.tasks && (
            <Button
              asChild
              variant="outline"
              size="sm"
              data-testid="quick-action-task"
              className="bg-card transition-transform active:scale-[0.97]"
            >
              <Link to="/workspace/tasks?new=1">
                <CheckSquare className="mr-1.5 h-4 w-4" />
                {t("workspace.home.quick_new_task")}
              </Link>
            </Button>
          )}
          {builtinAccess.notes && (
            <Button
              asChild
              variant="outline"
              size="sm"
              data-testid="quick-action-note"
              className="bg-card transition-transform active:scale-[0.97]"
            >
              <Link to="/workspace/notes?new=1">
                <FileText className="mr-1.5 h-4 w-4" />
                {t("workspace.home.quick_new_note")}
              </Link>
            </Button>
          )}
          <Button
            asChild
            variant="outline"
            size="sm"
            data-testid="quick-action-event"
            className="bg-card transition-transform active:scale-[0.97]"
          >
            <Link to="/workspace/calendar?new=1">
              <Calendar className="mr-1.5 h-4 w-4" />
              {t("workspace.home.quick_new_event")}
            </Link>
          </Button>
        </div>
      </header>

      {/* Sortable core home widgets (KPI strip + masonry overview). */}
      <div className="motion-safe:animate-in motion-safe:fade-in-0 motion-safe:slide-in-from-bottom-1 duration-200 delay-75 fill-mode-both">
        <WorkspaceHomeWidgets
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
    </div>
  );
}

export function WorkspaceHomePage() {
  const HomeTemplate = WorkspaceHomePageDefault;
  return <HomeTemplate />;
}
