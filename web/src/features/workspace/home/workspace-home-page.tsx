import { useMemo, useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import {
  AlertCircle,
  Blocks,
  Calendar,
  CheckSquare,
  Contact,
  FileText,
  HardDrive,
  Inbox,
  Mail,
  PenSquare,
  Plus,
  RefreshCw,
  ShieldCheck,
  StickyNote,
} from "lucide-react";
import { useOptionalAuth } from "@/app/auth-context";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { EmptyState } from "@/components/ui/empty-state";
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
  mailboxRequest,
} from "@/features/webmail/mailbox-api";
import {
  normalizeWorkspaceApps,
  type WorkspaceAppsResponse,
} from "@/features/workspace/apps/workspace-apps-page";
import { listNoteSpaces, listNotes } from "@/features/workspace/notes/api";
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

export function WorkspaceHomePage() {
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
    try {
      return new Intl.DateTimeFormat(i18n.language || undefined, {
        weekday: "long",
        month: "long",
        day: "numeric",
      }).format(now);
    } catch {
      return formatH23Date(now);
    }
  }, [i18n.language, now]);

  const foldersQuery = useQuery({
    queryKey: ["workspace", "home", "folders", mailboxScope],
    queryFn: () => listFolders({ withCounts: true }),
    staleTime: QUERY_STALE_TIME,
    retry: 1,
  });

  const messagesQuery = useQuery({
    queryKey: ["workspace", "home", "recent-mail", mailboxScope],
    queryFn: () =>
      listMessages("INBOX", { limit: 5, sort: "date", order: "desc" }),
    staleTime: QUERY_STALE_TIME,
    retry: 1,
  });

  const eventsQuery = useQuery({
    queryKey: [
      "workspace",
      "home",
      "schedule",
      mailboxScope,
      startOfTodayISO,
      endOfPlus3DaysISO,
    ],
    queryFn: () => listEvents(startOfTodayISO, endOfPlus3DaysISO),
    staleTime: QUERY_STALE_TIME,
    retry: 1,
  });

  const tasksQuery = useQuery({
    queryKey: ["workspace", "home", "tasks", mailboxScope],
    queryFn: () => listTasks(),
    staleTime: QUERY_STALE_TIME,
    retry: 1,
  });

  const notesQuery = useQuery({
    queryKey: ["workspace", "home", "notes", mailboxScope],
    queryFn: async () => {
      const spaces = await listNoteSpaces();
      const targetSpaces = spaces.slice(0, 5);
      if (targetSpaces.length === 0) return [];
      const spaceNameById = new Map(targetSpaces.map((s) => [s.id, s.name]));
      const results = await Promise.allSettled(
        targetSpaces.map((space) => listNotes(space.id)),
      );
      const fulfilled = results.filter(
        (
          r,
        ): r is PromiseFulfilledResult<Awaited<ReturnType<typeof listNotes>>> =>
          r.status === "fulfilled",
      );
      if (fulfilled.length === 0) {
        const firstRejected = results.find(
          (r): r is PromiseRejectedResult => r.status === "rejected",
        );
        throw firstRejected?.reason ?? new Error("Failed to load notes");
      }
      return fulfilled
        .flatMap((r) => r.value)
        .map((note) => ({
          ...note,
          spaceName: spaceNameById.get(note.space_id) ?? "",
        }))
        .sort(
          (a, b) =>
            new Date(b.updated_at).getTime() - new Date(a.updated_at).getTime(),
        )
        .slice(0, 5);
    },
    staleTime: QUERY_STALE_TIME,
    retry: 1,
  });

  const quotaQuery = useQuery({
    queryKey: ["workspace", "home", "quota", mailboxScope],
    queryFn: () => getMailboxQuota(),
    staleTime: QUERY_STALE_TIME,
    retry: 1,
  });

  const appsQuery = useQuery({
    queryKey: ["workspace", "home", "apps", mailboxScope],
    queryFn: async () => {
      const res = await mailboxRequest<WorkspaceAppsResponse>(
        "/api/v1/mailbox/workspace/apps",
      );
      return normalizeWorkspaceApps(res);
    },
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
        queryKey: ["workspace", "home", "tasks"],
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
        queryKey: ["workspace", "home", "tasks"],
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

  const recentMessages = useMemo(
    () => (messagesQuery.data?.messages ?? []).slice(0, 5),
    [messagesQuery.data],
  );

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

  const upcomingEvents = useMemo(
    () => sortedEvents.slice(0, 6),
    [sortedEvents],
  );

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

  const isAdminUser = Boolean(
    auth?.isAuthenticated && (auth.isAdmin || auth.admin),
  );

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

  const coreApps = useMemo(
    () => [
      {
        id: "mail",
        label: t("workspace.nav.mail", { defaultValue: "Mail" }),
        to: "/workspace/mail",
        icon: Mail,
      },
      {
        id: "calendar",
        label: t("workspace.nav.calendar", { defaultValue: "Calendar" }),
        to: "/workspace/calendar",
        icon: Calendar,
      },
      {
        id: "contacts",
        label: t("workspace.nav.contacts", { defaultValue: "Contacts" }),
        to: "/workspace/contacts",
        icon: Contact,
      },
      {
        id: "tasks",
        label: t("workspace.nav.tasks", { defaultValue: "Tasks" }),
        to: "/workspace/tasks",
        icon: CheckSquare,
      },
      {
        id: "notes",
        label: t("workspace.nav.notes", { defaultValue: "Notes" }),
        to: "/workspace/notes",
        icon: StickyNote,
      },
    ],
    [t],
  );

  return (
    <div
      data-testid="workspace-home-page"
      className="mx-auto w-full max-w-6xl space-y-6 px-4 py-6 sm:px-6 lg:px-8"
    >
      {/* Header */}
      <header className="flex flex-col gap-4 sm:flex-row sm:items-center sm:justify-between">
        <div className="space-y-1">
          <h1
            data-testid="workspace-home-greeting"
            className="text-2xl font-semibold tracking-tight text-foreground"
          >
            {greetingText}
          </h1>
          <p className="text-sm text-muted-foreground">{formattedToday}</p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <Button asChild size="sm" data-testid="quick-action-compose">
            <Link to="/workspace/mail/compose">
              <PenSquare className="mr-1.5 h-4 w-4" />
              {t("workspace.home.quick_compose")}
            </Link>
          </Button>
          <Button
            asChild
            variant="outline"
            size="sm"
            data-testid="quick-action-task"
          >
            <Link to="/workspace/tasks">
              <CheckSquare className="mr-1.5 h-4 w-4" />
              {t("workspace.home.quick_new_task")}
            </Link>
          </Button>
          <Button
            asChild
            variant="outline"
            size="sm"
            data-testid="quick-action-note"
          >
            <Link to="/workspace/notes">
              <FileText className="mr-1.5 h-4 w-4" />
              {t("workspace.home.quick_new_note")}
            </Link>
          </Button>
          <Button
            asChild
            variant="outline"
            size="sm"
            data-testid="quick-action-event"
          >
            <Link to="/workspace/calendar">
              <Calendar className="mr-1.5 h-4 w-4" />
              {t("workspace.home.quick_new_event")}
            </Link>
          </Button>
        </div>
      </header>

      {/* 4-column KPI strip */}
      <section
        aria-label={t("workspace.nav.home")}
        className="grid grid-cols-2 gap-3 lg:grid-cols-4"
      >
        {/* Unread mail */}
        <Link
          to="/workspace/mail"
          data-testid="kpi-unread-mail"
          className="group block focus:outline-none"
        >
          <Card className="h-full transition-colors group-hover:border-primary/50">
            <CardContent className="flex items-center justify-between p-4">
              <div className="space-y-1">
                <p className="text-xs font-medium text-muted-foreground">
                  {t("workspace.home.kpi_unread_mail")}
                </p>
                {foldersQuery.isLoading ? (
                  <Skeleton className="h-7 w-12" />
                ) : foldersQuery.isError ? (
                  <span className="text-sm text-destructive">—</span>
                ) : (
                  <p className="text-2xl font-semibold tabular-nums text-foreground">
                    {unreadMailCount}
                  </p>
                )}
              </div>
              <div className="flex h-9 w-9 items-center justify-center rounded-lg bg-primary/10 text-primary">
                <Inbox className="h-4 w-4" />
              </div>
            </CardContent>
          </Card>
        </Link>

        {/* Today's events */}
        <Link
          to="/workspace/calendar"
          data-testid="kpi-today-events"
          className="group block focus:outline-none"
        >
          <Card className="h-full transition-colors group-hover:border-primary/50">
            <CardContent className="flex items-center justify-between p-4">
              <div className="space-y-1">
                <p className="text-xs font-medium text-muted-foreground">
                  {t("workspace.home.kpi_today_events")}
                </p>
                {eventsQuery.isLoading ? (
                  <Skeleton className="h-7 w-12" />
                ) : eventsQuery.isError ? (
                  <span className="text-sm text-destructive">—</span>
                ) : (
                  <p className="text-2xl font-semibold tabular-nums text-foreground">
                    {todayEventsCount}
                  </p>
                )}
              </div>
              <div className="flex h-9 w-9 items-center justify-center rounded-lg bg-primary/10 text-primary">
                <Calendar className="h-4 w-4" />
              </div>
            </CardContent>
          </Card>
        </Link>

        {/* Open tasks */}
        <Link
          to="/workspace/tasks"
          data-testid="kpi-open-tasks"
          className="group block focus:outline-none"
        >
          <Card className="h-full transition-colors group-hover:border-primary/50">
            <CardContent className="flex items-center justify-between p-4">
              <div className="space-y-1">
                <p className="text-xs font-medium text-muted-foreground">
                  {t("workspace.home.kpi_open_tasks")}
                </p>
                {tasksQuery.isLoading ? (
                  <Skeleton className="h-7 w-16" />
                ) : tasksQuery.isError ? (
                  <span className="text-sm text-destructive">—</span>
                ) : (
                  <div className="flex items-center gap-2">
                    <p className="text-2xl font-semibold tabular-nums text-foreground">
                      {openTasksCount}
                    </p>
                    {overdueTasksCount > 0 && (
                      <Badge
                        variant="destructive"
                        data-testid="kpi-overdue-badge"
                      >
                        {t("workspace.home.kpi_overdue_badge", {
                          count: overdueTasksCount,
                        })}
                      </Badge>
                    )}
                  </div>
                )}
              </div>
              <div className="flex h-9 w-9 items-center justify-center rounded-lg bg-primary/10 text-primary">
                <CheckSquare className="h-4 w-4" />
              </div>
            </CardContent>
          </Card>
        </Link>

        {/* Storage */}
        <Link
          to="/workspace/settings"
          data-testid="kpi-storage"
          className="group block focus:outline-none"
        >
          <Card className="h-full transition-colors group-hover:border-primary/50">
            <CardContent className="flex items-center justify-between p-4">
              <div className="min-w-0 space-y-1">
                <p className="text-xs font-medium text-muted-foreground">
                  {t("workspace.home.kpi_storage")}
                </p>
                {quotaQuery.isLoading ? (
                  <Skeleton className="h-7 w-24" />
                ) : quotaQuery.isError ? (
                  <span className="text-sm text-destructive">—</span>
                ) : quotaQuery.data && quotaQuery.data.quota_bytes > 0 ? (
                  <div>
                    <p className="truncate text-lg font-semibold tabular-nums text-foreground">
                      {Math.min(
                        100,
                        Math.round(
                          (quotaQuery.data.used_bytes /
                            quotaQuery.data.quota_bytes) *
                            100,
                        ),
                      )}
                      %
                    </p>
                    <p className="truncate text-xs tabular-nums text-muted-foreground">
                      {formatBytes(quotaQuery.data.used_bytes)} /{" "}
                      {formatBytes(quotaQuery.data.quota_bytes)}
                    </p>
                  </div>
                ) : (
                  <div>
                    <p className="truncate text-lg font-semibold text-foreground">
                      {t("workspace.home.kpi_storage_unlimited")}
                    </p>
                    {quotaQuery.data && (
                      <p className="truncate text-xs tabular-nums text-muted-foreground">
                        {formatBytes(quotaQuery.data.used_bytes)}
                      </p>
                    )}
                  </div>
                )}
              </div>
              <div className="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-primary/10 text-primary">
                <HardDrive className="h-4 w-4" />
              </div>
            </CardContent>
          </Card>
        </Link>
      </section>

      {/* Main 3-column grid */}
      <div className="grid grid-cols-1 gap-6 lg:grid-cols-3">
        {/* Left column (2 cols) */}
        <div className="space-y-6 lg:col-span-2">
          {/* Recent mail */}
          <Card data-testid="section-recent-mail">
            <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-3">
              <CardTitle className="text-base font-semibold">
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
              ) : recentMessages.length === 0 ? (
                <EmptyState
                  icon={<Mail className="h-5 w-5" />}
                  title={t("workspace.home.empty_mail")}
                />
              ) : (
                <ul className="divide-y divide-border">
                  {recentMessages.map((msg) => {
                    const isUnread = !hasFlag(msg.flags, "\\Seen");
                    const sender = formatFrom(msg.from) || "—";
                    const subject =
                      msg.subject?.trim() || t("workspace.home.no_subject");
                    const folderEnc = msg.folder_enc || inboxFolderEnc;
                    const readUrl = `/workspace/mail/read?folder=${encodeURIComponent(folderEnc)}&uid=${msg.uid}`;
                    return (
                      <li key={`${folderEnc}-${msg.uid}`}>
                        <Link
                          to={readUrl}
                          data-testid={`recent-mail-item-${msg.uid}`}
                          className="flex items-start justify-between gap-3 rounded-md px-2 py-2.5 transition-colors hover:bg-accent/50"
                        >
                          <div className="flex min-w-0 items-start gap-2.5">
                            <span
                              aria-hidden="true"
                              className={cn(
                                "mt-1.5 h-2 w-2 shrink-0 rounded-full",
                                isUnread ? "bg-primary" : "bg-transparent",
                              )}
                            />
                            <div className="min-w-0">
                              <p
                                className={cn(
                                  "truncate text-sm text-foreground",
                                  isUnread ? "font-semibold" : "font-medium",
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

          {/* My tasks */}
          <Card data-testid="section-my-tasks">
            <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-3">
              <CardTitle className="text-base font-semibold">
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
              ) : topTasks.length === 0 ? (
                <EmptyState
                  icon={<CheckSquare className="h-5 w-5" />}
                  title={t("workspace.home.empty_tasks")}
                />
              ) : (
                <ul className="divide-y divide-border">
                  {topTasks.map((task) => {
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
                            to="/workspace/tasks"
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

          {/* Recent notes */}
          <Card data-testid="section-recent-notes">
            <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-3">
              <CardTitle className="text-base font-semibold">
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
              ) : !notesQuery.data || notesQuery.data.length === 0 ? (
                <EmptyState
                  icon={<StickyNote className="h-5 w-5" />}
                  title={t("workspace.home.empty_notes")}
                />
              ) : (
                <ul className="divide-y divide-border">
                  {notesQuery.data.map((note) => (
                    <li key={note.id}>
                      <Link
                        to="/workspace/notes"
                        data-testid={`recent-note-item-${note.id}`}
                        className="flex items-center justify-between gap-3 rounded-md px-2 py-2.5 transition-colors hover:bg-accent/50"
                      >
                        <div className="flex min-w-0 items-center gap-2">
                          <StickyNote className="h-4 w-4 shrink-0 text-muted-foreground" />
                          <span className="truncate text-sm font-medium text-foreground">
                            {note.title?.trim() ||
                              t("workspace.home.untitled_note")}
                          </span>
                          {note.spaceName && (
                            <Badge variant="secondary">{note.spaceName}</Badge>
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
        </div>

        {/* Right column (1 col) */}
        <div className="space-y-6">
          {/* Upcoming schedule */}
          <Card data-testid="section-schedule">
            <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-3">
              <CardTitle className="text-base font-semibold">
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
              ) : upcomingEvents.length === 0 ? (
                <EmptyState
                  icon={<Calendar className="h-5 w-5" />}
                  title={t("workspace.home.empty_schedule")}
                />
              ) : (
                <ul className="divide-y divide-border">
                  {upcomingEvents.map((ev) => (
                    <li key={ev.id}>
                      <Link
                        to="/workspace/calendar"
                        data-testid={`schedule-event-item-${ev.id}`}
                        className="block rounded-md px-2 py-2.5 transition-colors hover:bg-accent/50"
                      >
                        <p className="truncate text-sm font-medium text-foreground">
                          {ev.summary}
                        </p>
                        <p className="mt-0.5 text-xs tabular-nums text-muted-foreground">
                          {formatEventDayLabel(ev.starts_at)} ·{" "}
                          {formatH23TimeShort(ev.starts_at)} –{" "}
                          {formatH23TimeShort(ev.ends_at)}
                        </p>
                      </Link>
                    </li>
                  ))}
                </ul>
              )}
            </CardContent>
          </Card>

          {/* Workspace apps */}
          <Card data-testid="section-apps">
            <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-3">
              <CardTitle className="text-base font-semibold">
                {t("workspace.home.section_apps")}
              </CardTitle>
              <Link
                to="/workspace/apps"
                className="text-xs font-medium text-primary hover:underline"
              >
                {t("workspace.home.manage_apps")}
              </Link>
            </CardHeader>
            <CardContent className="space-y-4">
              <div>
                <p className="mb-2 text-xs font-medium text-muted-foreground">
                  {t("workspace.home.core_apps_label")}
                </p>
                <div className="grid grid-cols-2 gap-2">
                  {coreApps.map((item) => {
                    const Icon = item.icon;
                    return (
                      <Link
                        key={item.id}
                        to={item.to}
                        className="flex items-center gap-2 rounded-md border border-border bg-background px-2.5 py-2 text-xs font-medium text-foreground transition-colors hover:bg-accent"
                      >
                        <Icon className="h-3.5 w-3.5 text-primary" />
                        <span className="truncate">{item.label}</span>
                      </Link>
                    );
                  })}
                </div>
              </div>

              <div>
                <p className="mb-2 text-xs font-medium text-muted-foreground">
                  {t("workspace.home.plugin_apps_label")}
                </p>
                {appsQuery.isLoading ? (
                  <ListSkeleton rows={2} />
                ) : appsQuery.isError ? (
                  <SectionError
                    testId="apps-error"
                    onRetry={() => void appsQuery.refetch()}
                  />
                ) : !appsQuery.data || appsQuery.data.length === 0 ? (
                  <EmptyState
                    icon={<Blocks className="h-5 w-5" />}
                    title={t("workspace.home.empty_apps")}
                  />
                ) : (
                  <ul className="space-y-2">
                    {appsQuery.data.map((app) => (
                      <li key={app.plugin_id}>
                        <Link
                          to={`/workspace/apps/${encodeURIComponent(app.plugin_id)}`}
                          data-testid={`workspace-app-item-${app.plugin_id}`}
                          className="flex items-center justify-between gap-2 rounded-md border border-border px-2.5 py-2 transition-colors hover:bg-accent/50"
                        >
                          <span className="truncate text-sm font-medium text-foreground">
                            {app.name?.trim() || app.plugin_id}
                          </span>
                          <Badge
                            variant={app.connected ? "success" : "secondary"}
                          >
                            {app.connected
                              ? t("workspace.home.app_status_connected")
                              : t("workspace.home.app_status_available")}
                          </Badge>
                        </Link>
                      </li>
                    ))}
                  </ul>
                )}
              </div>
            </CardContent>
          </Card>

          {/* Admin Console card */}
          {isAdminUser && (
            <Card data-testid="section-admin-console">
              <CardHeader className="pb-2">
                <div className="flex items-center gap-2">
                  <ShieldCheck className="h-4 w-4 text-primary" />
                  <CardTitle className="text-base font-semibold">
                    {t("workspace.home.section_admin_title")}
                  </CardTitle>
                </div>
                <CardDescription>
                  {t("workspace.home.section_admin_desc")}
                </CardDescription>
              </CardHeader>
              <CardContent>
                <Button asChild variant="outline" size="sm" className="w-full">
                  <Link to="/console">
                    {t("workspace.home.section_admin_cta")}
                  </Link>
                </Button>
              </CardContent>
            </Card>
          )}
        </div>
      </div>
    </div>
  );
}
