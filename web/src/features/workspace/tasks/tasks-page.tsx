import { WorkspaceUIActions } from "@/features/workspace/ui-actions";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { TasksAppDataProvider } from "@urmail/sdk";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useSearchParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import {
  Calendar,
  CheckCircle2,
  Circle,
  Edit3,
  Kanban,
  List,
  Mail,
  Plus,
  Search,
  Trash2,
  User,
  X,
} from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { EmptyState } from "@/components/ui/empty-state";
import { Input } from "@/components/ui/input";
import { ConfirmDialog } from "@/components/ui/notice-dialog";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { useToast } from "@/components/ui/toast";
import { getMailboxAddress } from "@/features/webmail/mailbox-api";
import { WorkspacePageHeader } from "@/features/workspace/components/workspace-page-header";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { workspaceKeys } from "@/lib/query/workspace-keys";
import {
  createTask,
  createTaskFromEmail,
  deleteTask,
  listTasks,
  updateTask,
} from "./api";
import { TaskDialog, type TaskFormValues } from "./task-dialog";
import type { TaskPriority, TaskStatus, WorkspaceTask } from "./types";

type ViewMode = "list" | "board";

const BOARD_COLUMNS: TaskStatus[] = ["todo", "in_progress", "done", "archived"];

const PRIORITY_BADGE_VARIANTS: Record<
  TaskPriority,
  "outline" | "secondary" | "warning" | "destructive"
> = {
  low: "outline",
  medium: "secondary",
  high: "warning",
  urgent: "destructive",
};

function formatDueDate(iso?: string | null): string | null {
  if (!iso) return null;
  const match = /^(\d{4}-\d{2}-\d{2})/.exec(iso);
  return match ? match[1] : iso;
}

export function TasksPageDefault() {
  const { t } = useTranslation();
  const { toast } = useToast();
  const formatApiError = useApiErrorMessage();
  const toastRef = useRef(toast);
  toastRef.current = toast;
  const formatApiErrorRef = useRef(formatApiError);
  formatApiErrorRef.current = formatApiError;
  const [searchParams, setSearchParams] = useSearchParams();
  const queryClient = useQueryClient();
  const mailboxScope = (getMailboxAddress() || "").toLowerCase();
  const tasksQueryKey = useMemo(
    () => workspaceKeys.tasks(mailboxScope),
    [mailboxScope],
  );

  const tasksQuery = useQuery({
    queryKey: tasksQueryKey,
    queryFn: () => listTasks(),
  });
  const tasks = useMemo(() => tasksQuery.data ?? [], [tasksQuery.data]);
  const loading = tasksQuery.isLoading;

  useEffect(() => {
    if (tasksQuery.isError && tasksQuery.error) {
      toastRef.current({
        variant: "destructive",
        title: formatApiErrorRef.current(tasksQuery.error),
      });
    }
  }, [tasksQuery.isError, tasksQuery.error]);

  const [saving, setSaving] = useState(false);
  const [viewMode, setViewMode] = useState<ViewMode>("list");
  const [searchQuery, setSearchQuery] = useState("");
  const [statusFilter, setStatusFilter] = useState<string>("all");
  const [scopeFilter, setScopeFilter] = useState<string>("all");
  const [assigneeFilter, setAssigneeFilter] = useState("");

  const [dialogOpen, setDialogOpen] = useState(false);
  const [editingTask, setEditingTask] = useState<WorkspaceTask | null>(null);
  const [prefill, setPrefill] = useState<Partial<TaskFormValues> | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<WorkspaceTask | null>(null);

  const handoffConsumedRef = useRef(false);
  const taskDeepLinkConsumedRef = useRef(false);

  useEffect(() => {
    if (handoffConsumedRef.current) return;
    const fromSubject = searchParams.get("from_subject")?.trim() || "";
    const assignee = searchParams.get("assignee")?.trim() || "";
    const isNew = searchParams.get("new") === "1";
    const fromFolder = searchParams.get("from_folder")?.trim() || "";
    const fromUidRaw = searchParams.get("from_uid")?.trim() || "";
    const fromUid =
      fromUidRaw && /^\d+$/.test(fromUidRaw) ? Number(fromUidRaw) : null;

    if (fromSubject) {
      handoffConsumedRef.current = true;
      setEditingTask(null);
      setPrefill({
        title: fromSubject,
        assignee_email: assignee,
        source_subject: fromSubject,
        source_folder: fromFolder || null,
        source_message_uid: fromUid,
      });
      setDialogOpen(true);
    } else if (isNew) {
      handoffConsumedRef.current = true;
      setEditingTask(null);
      setPrefill(assignee ? { assignee_email: assignee } : null);
      setDialogOpen(true);
    } else if (assignee) {
      handoffConsumedRef.current = true;
      setAssigneeFilter(assignee);
    }
  }, [searchParams]);

  useEffect(() => {
    if (taskDeepLinkConsumedRef.current || tasksQuery.isLoading) return;
    const taskIdRaw = searchParams.get("task")?.trim() || "";
    if (!taskIdRaw || !/^\d+$/.test(taskIdRaw)) return;
    const targetId = Number(taskIdRaw);
    const matched = tasks.find((item) => item.id === targetId);
    if (matched) {
      taskDeepLinkConsumedRef.current = true;
      setEditingTask(matched);
      setPrefill(null);
      setDialogOpen(true);
    }
  }, [searchParams, tasks, tasksQuery.isLoading]);

  const clearHandoffParams = useCallback(() => {
    if (
      searchParams.has("from_subject") ||
      searchParams.has("from_folder") ||
      searchParams.has("from_uid") ||
      searchParams.has("new") ||
      searchParams.has("task")
    ) {
      const next = new URLSearchParams(searchParams);
      next.delete("from_subject");
      next.delete("from_folder");
      next.delete("from_uid");
      next.delete("new");
      next.delete("task");
      setSearchParams(next, { replace: true });
    }
  }, [searchParams, setSearchParams]);

  const openCreateDialog = () => {
    setEditingTask(null);
    setPrefill(assigneeFilter ? { assignee_email: assigneeFilter } : null);
    setDialogOpen(true);
  };

  const openEditDialog = (task: WorkspaceTask) => {
    setEditingTask(task);
    setPrefill(null);
    setDialogOpen(true);
  };

  const handleSubmitDialog = async (values: TaskFormValues) => {
    setSaving(true);
    try {
      if (editingTask) {
        const updated = await updateTask(editingTask.id, {
          title: values.title,
          description: values.description,
          status: values.status,
          priority: values.priority,
          due_at: values.due_at || null,
          assignee_email: values.assignee_email || null,
          scope_type: values.scope_type,
        });
        queryClient.setQueryData<WorkspaceTask[]>(tasksQueryKey, (prev = []) =>
          prev.map((item) => (item.id === updated.id ? updated : item)),
        );
        void queryClient.invalidateQueries({ queryKey: tasksQueryKey });
        toast({
          variant: "success",
          title: t("workspace.tasks.toast.updated"),
        });
      } else if (values.source_subject) {
        const created = await createTaskFromEmail({
          title: values.title,
          description: values.description,
          status: values.status,
          priority: values.priority,
          due_at: values.due_at || null,
          assignee_email: values.assignee_email || null,
          scope_type: values.scope_type,
          source_folder: values.source_folder ?? null,
          source_message_uid: values.source_message_uid ?? null,
          source_subject: values.source_subject,
        });
        queryClient.setQueryData<WorkspaceTask[]>(
          tasksQueryKey,
          (prev = []) => [created, ...prev],
        );
        void queryClient.invalidateQueries({ queryKey: tasksQueryKey });
        clearHandoffParams();
        toast({
          variant: "success",
          title: t("workspace.tasks.toast.created"),
        });
      } else {
        const created = await createTask({
          title: values.title,
          description: values.description,
          status: values.status,
          priority: values.priority,
          due_at: values.due_at || null,
          assignee_email: values.assignee_email || null,
          scope_type: values.scope_type,
        });
        queryClient.setQueryData<WorkspaceTask[]>(
          tasksQueryKey,
          (prev = []) => [created, ...prev],
        );
        void queryClient.invalidateQueries({ queryKey: tasksQueryKey });
        clearHandoffParams();
        toast({
          variant: "success",
          title: t("workspace.tasks.toast.created"),
        });
      }
      setDialogOpen(false);
    } catch (err) {
      toast({
        variant: "destructive",
        title: formatApiError(err),
      });
    } finally {
      setSaving(false);
    }
  };

  const handleStatusChange = async (
    task: WorkspaceTask,
    nextStatus: TaskStatus,
  ) => {
    if (task.status === nextStatus) return;
    const previous = task.status;
    queryClient.setQueryData<WorkspaceTask[]>(tasksQueryKey, (prev = []) =>
      prev.map((item) =>
        item.id === task.id ? { ...item, status: nextStatus } : item,
      ),
    );
    try {
      const updated = await updateTask(task.id, { status: nextStatus });
      queryClient.setQueryData<WorkspaceTask[]>(tasksQueryKey, (prev = []) =>
        prev.map((item) => (item.id === updated.id ? updated : item)),
      );
      void queryClient.invalidateQueries({ queryKey: tasksQueryKey });
    } catch (err) {
      queryClient.setQueryData<WorkspaceTask[]>(tasksQueryKey, (prev = []) =>
        prev.map((item) =>
          item.id === task.id ? { ...item, status: previous } : item,
        ),
      );
      toast({
        variant: "destructive",
        title: formatApiError(err),
      });
    }
  };

  const handleConfirmDeleteTask = async () => {
    if (!deleteTarget) return;
    const target = deleteTarget;
    try {
      await deleteTask(target.id);
      queryClient.setQueryData<WorkspaceTask[]>(tasksQueryKey, (prev = []) =>
        prev.filter((item) => item.id !== target.id),
      );
      void queryClient.invalidateQueries({ queryKey: tasksQueryKey });
      setDeleteTarget(null);
      toast({
        variant: "success",
        title: t("workspace.tasks.toast.deleted"),
      });
    } catch (err) {
      toast({
        variant: "destructive",
        title: formatApiError(err),
      });
    }
  };

  const filteredTasks = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    const assigneeQ = assigneeFilter.trim().toLowerCase();
    return tasks.filter((task) => {
      if (
        viewMode === "list" &&
        statusFilter !== "all" &&
        task.status !== statusFilter
      ) {
        return false;
      }
      if (scopeFilter !== "all" && task.scope_type !== scopeFilter) {
        return false;
      }
      if (assigneeQ) {
        const email = (task.assignee_email ?? "").toLowerCase();
        if (!email.includes(assigneeQ)) return false;
      }
      if (q) {
        const haystack = [
          task.title,
          task.description,
          task.source_subject ?? "",
          task.assignee_email ?? "",
        ]
          .join(" ")
          .toLowerCase();
        if (!haystack.includes(q)) return false;
      }
      return true;
    });
  }, [tasks, viewMode, statusFilter, scopeFilter, assigneeFilter, searchQuery]);

  const tasksByStatus = useMemo(() => {
    const map: Record<TaskStatus, WorkspaceTask[]> = {
      todo: [],
      in_progress: [],
      done: [],
      archived: [],
    };
    for (const task of filteredTasks) {
      map[task.status]?.push(task);
    }
    return map;
  }, [filteredTasks]);

  const hasActiveFilters = Boolean(
    searchQuery.trim() ||
    scopeFilter !== "all" ||
    assigneeFilter.trim() ||
    (viewMode === "list" && statusFilter !== "all"),
  );

  const clearFilters = () => {
    setSearchQuery("");
    setStatusFilter("all");
    setScopeFilter("all");
    setAssigneeFilter("");
    if (searchParams.has("assignee")) {
      const next = new URLSearchParams(searchParams);
      next.delete("assignee");
      setSearchParams(next, { replace: true });
    }
  };

  return (
    <TasksAppDataProvider
      taskLists={{
        tasks: filteredTasks,
        activeStatusFilter: statusFilter,
        activeScopeFilter: scopeFilter,
        isLoading: loading,
        refresh: () =>
          void queryClient.invalidateQueries({ queryKey: tasksQueryKey }),
      }}
      activeTask={{
        task: editingTask,
        isLoading: saving,
        selectTask: (tItem) => {
          if (!tItem) {
            setEditingTask(null);
            return;
          }
          const found = tasks.find((x) => x.id === tItem.id);
          if (found) openEditDialog(found);
        },
        updateTask: async (id, patch) => {
          const updated = await updateTask(id, patch as Partial<WorkspaceTask>);
          queryClient.setQueryData<WorkspaceTask[]>(
            tasksQueryKey,
            (prev = []) =>
              prev.map((item) => (item.id === updated.id ? updated : item)),
          );
        },
      }}
    >
      <div
        data-testid="workspace-tasks-page"
        className="flex h-full min-h-0 flex-1 flex-col overflow-hidden"
      >
        <div className="mx-auto flex h-full min-h-0 w-full max-w-6xl flex-col gap-4 p-4 md:p-6">
          <WorkspacePageHeader
            title={t("workspace.tasks.title")}
            subtitle={t("workspace.tasks.subtitle")}
            borderless
            className="px-0 py-0 md:px-0"
            actions={
              <>
                <div
                  role="group"
                  aria-label={t("workspace.tasks.view_mode_label")}
                  className="inline-flex rounded-md border border-border bg-muted/40 p-0.5"
                >
                  <Button
                    type="button"
                    size="sm"
                    variant={viewMode === "list" ? "secondary" : "ghost"}
                    data-testid="tasks-view-list-btn"
                    onClick={() => setViewMode("list")}
                    className="h-7 gap-1.5 px-2.5 text-xs"
                  >
                    <List className="h-3.5 w-3.5" />
                    {t("workspace.tasks.view.list")}
                  </Button>
                  <Button
                    type="button"
                    size="sm"
                    variant={viewMode === "board" ? "secondary" : "ghost"}
                    data-testid="tasks-view-board-btn"
                    onClick={() => setViewMode("board")}
                    className="h-7 gap-1.5 px-2.5 text-xs"
                  >
                    <Kanban className="h-3.5 w-3.5" />
                    {t("workspace.tasks.view.board")}
                  </Button>
                </div>

                <Button
                  type="button"
                  size="sm"
                  data-testid="tasks-new-btn"
                  onClick={openCreateDialog}
                  className="h-8 gap-1.5"
                >
                  <Plus className="h-4 w-4" />
                  {t("workspace.tasks.action.create")}
                </Button>
              </>
            }
          />

          <div className="flex flex-wrap items-center gap-2">
            <div className="relative min-w-[200px] flex-1 max-w-xs">
              <Search className="pointer-events-none absolute left-2.5 top-2.5 h-4 w-4 text-muted-foreground" />
              <Input
                data-testid="tasks-search-input"
                value={searchQuery}
                onChange={(e) => setSearchQuery(e.target.value)}
                placeholder={t("workspace.tasks.filter.search_placeholder")}
                className="h-9 pl-8 text-sm"
              />
            </div>

            {viewMode === "list" && (
              <Select value={statusFilter} onValueChange={setStatusFilter}>
                <SelectTrigger
                  data-testid="tasks-status-filter"
                  className="h-9 w-[150px]"
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="all">
                    {t("workspace.tasks.filter.all_statuses")}
                  </SelectItem>
                  <SelectItem value="todo">
                    {t("workspace.tasks.status.todo")}
                  </SelectItem>
                  <SelectItem value="in_progress">
                    {t("workspace.tasks.status.in_progress")}
                  </SelectItem>
                  <SelectItem value="done">
                    {t("workspace.tasks.status.done")}
                  </SelectItem>
                  <SelectItem value="archived">
                    {t("workspace.tasks.status.archived")}
                  </SelectItem>
                </SelectContent>
              </Select>
            )}

            <Select value={scopeFilter} onValueChange={setScopeFilter}>
              <SelectTrigger
                data-testid="tasks-scope-filter"
                className="h-9 w-[150px]"
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="all">
                  {t("workspace.tasks.filter.all_scopes")}
                </SelectItem>
                <SelectItem value="personal">
                  {t("workspace.tasks.scope.personal")}
                </SelectItem>
                <SelectItem value="department">
                  {t("workspace.tasks.scope.department")}
                </SelectItem>
                <SelectItem value="group">
                  {t("workspace.tasks.scope.group")}
                </SelectItem>
                <SelectItem value="team">
                  {t("workspace.tasks.scope.team")}
                </SelectItem>
              </SelectContent>
            </Select>

            {assigneeFilter && (
              <Badge
                variant="secondary"
                data-testid="tasks-assignee-filter-chip"
                className="gap-1.5 py-1 text-xs"
              >
                <User className="h-3 w-3" />
                <span>{assigneeFilter}</span>
                <button
                  type="button"
                  onClick={() => {
                    setAssigneeFilter("");
                    if (searchParams.has("assignee")) {
                      const next = new URLSearchParams(searchParams);
                      next.delete("assignee");
                      setSearchParams(next, { replace: true });
                    }
                  }}
                  aria-label={t("action.clear")}
                  className="ml-1 inline-flex items-center rounded-sm hover:text-foreground"
                >
                  <X className="h-3 w-3" />
                </button>
              </Badge>
            )}
          </div>

          {loading ? (
            <div
              data-testid="tasks-loading"
              className="flex flex-1 items-center justify-center text-sm text-muted-foreground"
            >
              {t("workspace.tasks.loading")}
            </div>
          ) : filteredTasks.length === 0 ? (
            <EmptyState
              title={t("workspace.tasks.empty_title")}
              description={t("workspace.tasks.empty_desc")}
              action={
                <div className="flex flex-wrap items-center justify-center gap-2">
                  {hasActiveFilters && (
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      data-testid="tasks-clear-filters-btn"
                      onClick={clearFilters}
                    >
                      {t("search.clear_all")}
                    </Button>
                  )}
                  <Button type="button" size="sm" onClick={openCreateDialog}>
                    <Plus className="mr-1.5 h-4 w-4" />
                    {t("workspace.tasks.action.create")}
                  </Button>
                </div>
              }
            />
          ) : viewMode === "list" ? (
            <div
              data-testid="tasks-list-view"
              className="flex flex-col divide-y divide-border overflow-auto rounded-lg border border-border bg-card"
            >
              {filteredTasks.map((task) => {
                const dueLabel = formatDueDate(task.due_at);
                const isDone = task.status === "done";
                return (
                  <div
                    key={task.id}
                    data-testid={`task-row-${task.id}`}
                    className="flex flex-wrap items-center justify-between gap-3 px-4 py-3 hover:bg-muted/30 transition-colors"
                  >
                    <div className="flex min-w-0 flex-1 items-start gap-3">
                      <button
                        type="button"
                        data-testid={`task-toggle-${task.id}`}
                        aria-label={t("workspace.tasks.action.toggle_done")}
                        onClick={() =>
                          void handleStatusChange(
                            task,
                            isDone ? "todo" : "done",
                          )
                        }
                        className="mt-0.5 shrink-0 text-muted-foreground hover:text-primary transition-colors"
                      >
                        {isDone ? (
                          <CheckCircle2 className="h-4 w-4 text-primary" />
                        ) : (
                          <Circle className="h-4 w-4" />
                        )}
                      </button>

                      <div className="min-w-0 flex-1 space-y-1">
                        <div className="flex flex-wrap items-center gap-2">
                          <button
                            type="button"
                            data-testid={`task-title-${task.id}`}
                            onClick={() => openEditDialog(task)}
                            className={`text-left text-sm font-medium hover:underline focus-visible:outline-none focus-visible:underline ${
                              isDone
                                ? "line-through text-muted-foreground"
                                : "text-foreground"
                            }`}
                          >
                            {task.title}
                          </button>

                          <Badge
                            variant={PRIORITY_BADGE_VARIANTS[task.priority]}
                          >
                            {t(`workspace.tasks.priority.${task.priority}`)}
                          </Badge>

                          <Badge variant="outline" className="text-[11px]">
                            {t(`workspace.tasks.scope.${task.scope_type}`)}
                          </Badge>

                          {task.source_subject &&
                            (task.source_folder && task.source_message_uid ? (
                              <Link
                                to={`/workspace/mail/read?folder=${encodeURIComponent(task.source_folder)}&uid=${task.source_message_uid}`}
                                data-testid={`task-source-badge-${task.id}`}
                                className="inline-flex max-w-[260px] items-center gap-1 rounded-md border border-transparent bg-secondary px-2 py-0.5 text-[11px] font-semibold text-secondary-foreground transition-colors hover:bg-secondary/80"
                              >
                                <Mail className="h-3 w-3 shrink-0" />
                                <span className="truncate">
                                  {task.source_subject}
                                </span>
                              </Link>
                            ) : (
                              <Badge
                                variant="secondary"
                                data-testid={`task-source-badge-${task.id}`}
                                className="gap-1 text-[11px] max-w-[260px] truncate"
                              >
                                <Mail className="h-3 w-3 shrink-0" />
                                <span className="truncate">
                                  {task.source_subject}
                                </span>
                              </Badge>
                            ))}
                        </div>

                        {task.description && (
                          <p className="line-clamp-1 text-xs text-muted-foreground">
                            {task.description}
                          </p>
                        )}

                        <div className="flex flex-wrap items-center gap-3 text-xs text-muted-foreground">
                          {task.assignee_email && (
                            <span className="inline-flex items-center gap-1">
                              <User className="h-3 w-3" />
                              {task.assignee_email}
                            </span>
                          )}
                          {dueLabel && (
                            <span className="inline-flex items-center gap-1 tabular-nums">
                              <Calendar className="h-3 w-3" />
                              {dueLabel}
                            </span>
                          )}
                        </div>
                      </div>
                    </div>

                    <div className="flex items-center gap-2 shrink-0">
                      <WorkspaceUIActions
                        point="tasks.item.actions"
                        context={{ task_id: task.id }}
                      />
                      <Select
                        value={task.status}
                        onValueChange={(v) =>
                          void handleStatusChange(task, v as TaskStatus)
                        }
                      >
                        <SelectTrigger
                          data-testid={`task-row-status-${task.id}`}
                          className="h-8 w-[125px] text-xs"
                        >
                          <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                          {BOARD_COLUMNS.map((col) => (
                            <SelectItem key={col} value={col}>
                              {t(`workspace.tasks.status.${col}`)}
                            </SelectItem>
                          ))}
                        </SelectContent>
                      </Select>

                      <Button
                        type="button"
                        size="icon"
                        variant="ghost"
                        data-testid={`task-edit-${task.id}`}
                        aria-label={t("action.edit")}
                        onClick={() => openEditDialog(task)}
                        className="h-8 w-8"
                      >
                        <Edit3 className="h-3.5 w-3.5" />
                      </Button>
                      <Button
                        type="button"
                        size="icon"
                        variant="ghost"
                        data-testid={`task-delete-${task.id}`}
                        aria-label={t("action.delete")}
                        onClick={() => setDeleteTarget(task)}
                        className="h-8 w-8 text-muted-foreground hover:text-destructive"
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </Button>
                    </div>
                  </div>
                );
              })}
            </div>
          ) : (
            <div
              data-testid="tasks-board-view"
              className="grid min-h-0 flex-1 grid-cols-1 gap-4 overflow-auto md:grid-cols-2 xl:grid-cols-4"
            >
              {BOARD_COLUMNS.map((columnStatus) => {
                const colTasks = tasksByStatus[columnStatus];
                return (
                  <Card
                    key={columnStatus}
                    data-testid={`tasks-board-column-${columnStatus}`}
                    className="flex min-h-[260px] flex-col border-border bg-muted/20"
                  >
                    <CardHeader className="flex flex-row items-center justify-between space-y-0 border-b border-border px-3 py-2.5">
                      <CardTitle className="text-xs font-semibold text-foreground">
                        {t(`workspace.tasks.status.${columnStatus}`)}
                      </CardTitle>
                      <Badge
                        variant="secondary"
                        className="text-[11px] tabular-nums"
                      >
                        {colTasks.length}
                      </Badge>
                    </CardHeader>
                    <CardContent className="flex flex-1 flex-col gap-2.5 overflow-auto p-3">
                      {colTasks.length === 0 ? (
                        <div className="flex flex-1 items-center justify-center p-4 text-center text-xs text-muted-foreground">
                          {t("workspace.tasks.board.empty_column")}
                        </div>
                      ) : (
                        colTasks.map((task) => {
                          const dueLabel = formatDueDate(task.due_at);
                          return (
                            <div
                              key={task.id}
                              data-testid={`task-card-${task.id}`}
                              className="rounded-md border border-border bg-card p-3 shadow-sm space-y-2"
                            >
                              <div className="flex items-start justify-between gap-2">
                                <button
                                  type="button"
                                  data-testid={`task-card-title-${task.id}`}
                                  onClick={() => openEditDialog(task)}
                                  className="text-left text-sm font-medium text-foreground leading-snug hover:underline focus-visible:outline-none focus-visible:underline"
                                >
                                  {task.title}
                                </button>
                                <div className="flex items-center gap-0.5 shrink-0">
                                  <WorkspaceUIActions
                                    point="tasks.item.actions"
                                    context={{ task_id: task.id }}
                                  />
                                  <Button
                                    type="button"
                                    size="icon"
                                    variant="ghost"
                                    data-testid={`task-card-edit-${task.id}`}
                                    aria-label={t("action.edit")}
                                    onClick={() => openEditDialog(task)}
                                    className="h-6 w-6"
                                  >
                                    <Edit3 className="h-3 w-3" />
                                  </Button>
                                  <Button
                                    type="button"
                                    size="icon"
                                    variant="ghost"
                                    data-testid={`task-card-delete-${task.id}`}
                                    aria-label={t("action.delete")}
                                    onClick={() => setDeleteTarget(task)}
                                    className="h-6 w-6 text-muted-foreground hover:text-destructive"
                                  >
                                    <Trash2 className="h-3 w-3" />
                                  </Button>
                                </div>
                              </div>

                              {task.description && (
                                <p className="line-clamp-2 text-xs text-muted-foreground">
                                  {task.description}
                                </p>
                              )}

                              <div className="flex flex-wrap items-center gap-1.5">
                                <Badge
                                  variant={
                                    PRIORITY_BADGE_VARIANTS[task.priority]
                                  }
                                >
                                  {t(
                                    `workspace.tasks.priority.${task.priority}`,
                                  )}
                                </Badge>
                                <Badge
                                  variant="outline"
                                  className="text-[11px]"
                                >
                                  {t(
                                    `workspace.tasks.scope.${task.scope_type}`,
                                  )}
                                </Badge>

                                {task.source_subject &&
                                  (task.source_folder &&
                                  task.source_message_uid ? (
                                    <Link
                                      to={`/workspace/mail/read?folder=${encodeURIComponent(task.source_folder)}&uid=${task.source_message_uid}`}
                                      data-testid={`task-source-badge-${task.id}`}
                                      className="inline-flex max-w-full items-center gap-1 rounded-md border border-transparent bg-secondary px-2 py-0.5 text-[11px] font-semibold text-secondary-foreground transition-colors hover:bg-secondary/80"
                                    >
                                      <Mail className="h-3 w-3 shrink-0" />
                                      <span className="truncate">
                                        {task.source_subject}
                                      </span>
                                    </Link>
                                  ) : (
                                    <Badge
                                      variant="secondary"
                                      data-testid={`task-source-badge-${task.id}`}
                                      className="gap-1 text-[11px] max-w-full truncate"
                                    >
                                      <Mail className="h-3 w-3 shrink-0" />
                                      <span className="truncate">
                                        {task.source_subject}
                                      </span>
                                    </Badge>
                                  ))}
                              </div>

                              <div className="flex flex-wrap items-center justify-between gap-2 pt-1 text-[11px] text-muted-foreground">
                                <div className="flex flex-wrap items-center gap-2 min-w-0">
                                  {task.assignee_email && (
                                    <span className="inline-flex items-center gap-1 truncate max-w-[140px]">
                                      <User className="h-3 w-3 shrink-0" />
                                      {task.assignee_email}
                                    </span>
                                  )}
                                  {dueLabel && (
                                    <span className="inline-flex items-center gap-1 tabular-nums">
                                      <Calendar className="h-3 w-3 shrink-0" />
                                      {dueLabel}
                                    </span>
                                  )}
                                </div>

                                <Select
                                  value={task.status}
                                  onValueChange={(v) =>
                                    void handleStatusChange(
                                      task,
                                      v as TaskStatus,
                                    )
                                  }
                                >
                                  <SelectTrigger className="h-6 w-[105px] px-2 text-[11px]">
                                    <SelectValue />
                                  </SelectTrigger>
                                  <SelectContent>
                                    {BOARD_COLUMNS.map((col) => (
                                      <SelectItem key={col} value={col}>
                                        {t(`workspace.tasks.status.${col}`)}
                                      </SelectItem>
                                    ))}
                                  </SelectContent>
                                </Select>
                              </div>
                            </div>
                          );
                        })
                      )}
                    </CardContent>
                  </Card>
                );
              })}
            </div>
          )}
        </div>

        <TaskDialog
          open={dialogOpen}
          onOpenChange={(open) => {
            setDialogOpen(open);
            if (!open) clearHandoffParams();
          }}
          editingTask={editingTask}
          initialPrefill={prefill}
          saving={saving}
          onSubmit={handleSubmitDialog}
        />

        <ConfirmDialog
          open={Boolean(deleteTarget)}
          onOpenChange={(open) => {
            if (!open) setDeleteTarget(null);
          }}
          title={t("action.delete")}
          description={deleteTarget?.title}
          confirmLabel={t("action.delete")}
          destructive
          onConfirm={handleConfirmDeleteTask}
        />
      </div>
    </TasksAppDataProvider>
  );
}

export function TasksPage() {
  const Template = TasksPageDefault;
  return <Template />;
}

export default TasksPage;
