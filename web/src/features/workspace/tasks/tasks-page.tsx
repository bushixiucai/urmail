import { WorkspaceUIActions } from "@/features/workspace/ui-actions";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { TasksAppDataProvider } from "@urmail/sdk";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useSearchParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import {
  Calendar,
  Check,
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
import { Button } from "@/components/ui/button";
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
import {
  vellumCard,
  vellumCardHead,
  vellumCardTitle,
  vellumTag,
  vellumTagAmber,
  vellumTagTerracotta,
} from "@/features/workspace/components/vellum";
import { cn } from "@/lib/utils";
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

/** Ink-on-paper primary / secondary buttons (explicit tokens: dialogs portal outside .um-shell). */
const BTN_PRIMARY =
  "h-9 gap-1.5 rounded-lg bg-[var(--um-cta)] px-3.5 text-[13px] font-medium text-[var(--um-cta-foreground)] hover:bg-[var(--um-cta-hover)]";
const BTN_SECONDARY =
  "h-9 rounded-lg border-[var(--um-border-strong)] bg-[var(--um-surface)] px-3.5 text-[13px] font-medium text-[var(--um-ink)] hover:bg-[var(--um-surface-subtle)]";
const SEGMENT_BASE =
  "h-7 gap-1.5 rounded-full px-3 text-xs font-medium text-[var(--um-ink-secondary)] hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)]";
const SEGMENT_ACTIVE =
  "bg-[var(--um-nav-active)] font-semibold text-[var(--um-ink)] hover:bg-[var(--um-nav-active)]";
const PILL_SELECT =
  "h-9 rounded-full border-[var(--um-border-strong)] bg-[var(--um-surface)] px-3.5 text-[13px] text-[var(--um-ink)] shadow-none focus-visible:ring-[var(--brand-primary)]";
const QUIET_SELECT =
  "rounded-lg border-transparent bg-transparent px-2 text-xs text-[var(--um-ink-secondary)] shadow-none hover:border-[var(--um-border-strong)] hover:bg-[var(--um-surface)] focus-visible:ring-[var(--brand-primary)]";
const SELECT_CONTENT =
  "border-[var(--um-border)] bg-[var(--um-surface)] text-[var(--um-ink)]";
const ICON_BTN =
  "h-8 w-8 rounded-lg text-[var(--um-ink-muted)] hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)]";
/** 16px / 5px radius ink-outlined checkbox; hit area extended for touch. */
const TASK_CB =
  "relative grid h-4 w-4 shrink-0 place-items-center rounded-[5px] border-[1.5px] border-[var(--um-ink-muted)] text-[var(--um-ground)] transition-colors after:absolute after:-inset-2 after:content-[''] hover:border-[var(--um-ink)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--brand-primary)]";
const TASK_CB_DONE = "border-[var(--um-ink)] bg-[var(--um-ink)]";

function formatDueDate(iso?: string | null): string | null {
  if (!iso) return null;
  const match = /^(\d{4}-\d{2}-\d{2})/.exec(iso);
  return match ? match[1] : iso;
}

function todayIso(): string {
  const d = new Date();
  const mm = String(d.getMonth() + 1).padStart(2, "0");
  const dd = String(d.getDate()).padStart(2, "0");
  return `${d.getFullYear()}-${mm}-${dd}`;
}

function isOverdue(dueLabel: string | null, status: TaskStatus): boolean {
  if (!dueLabel || status === "done" || status === "archived") return false;
  return /^\d{4}-\d{2}-\d{2}$/.test(dueLabel) && dueLabel < todayIso();
}

/** urgent = terracotta, high = amber, others = neutral soft tag. */
function PriorityTag({ priority }: { priority: TaskPriority }) {
  const { t } = useTranslation();
  const cls =
    priority === "urgent"
      ? vellumTagTerracotta
      : priority === "high"
        ? vellumTagAmber
        : vellumTag;
  return (
    <span className={cls}>{t(`workspace.tasks.priority.${priority}`)}</span>
  );
}

function SourceTag({
  task,
  compact = false,
}: {
  task: WorkspaceTask;
  compact?: boolean;
}) {
  if (!task.source_subject) return null;
  const width = compact ? "max-w-full" : "max-w-[260px]";
  const inner = (
    <>
      <Mail className="mr-1 h-3 w-3 shrink-0" />
      <span className="truncate">{task.source_subject}</span>
    </>
  );
  if (task.source_folder && task.source_message_uid) {
    return (
      <Link
        to={`/workspace/mail/read?folder=${encodeURIComponent(task.source_folder)}&uid=${task.source_message_uid}`}
        data-testid={`task-source-badge-${task.id}`}
        className={cn(
          vellumTag,
          width,
          "underline-offset-4 transition-colors hover:text-[var(--um-ink)] hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--brand-primary)]",
        )}
      >
        {inner}
      </Link>
    );
  }
  return (
    <span
      data-testid={`task-source-badge-${task.id}`}
      className={cn(vellumTag, width)}
    >
      {inner}
    </span>
  );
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
        className="flex h-full min-h-0 flex-1 flex-col overflow-hidden bg-[var(--um-ground)] text-[var(--um-ink)]"
      >
        <div className="mx-auto flex h-full min-h-0 w-full max-w-6xl flex-col gap-5 px-4 py-5 md:px-8 md:py-7">
          <WorkspacePageHeader
            title={t("workspace.tasks.title")}
            subtitle={t("workspace.tasks.subtitle")}
            className="px-0 pb-5 pt-0 md:px-0"
            actions={
              <>
                <div
                  role="group"
                  aria-label={t("workspace.tasks.view_mode_label")}
                  className="inline-flex rounded-full border border-[var(--um-border-strong)] bg-[var(--um-surface)] p-0.5"
                >
                  <Button
                    type="button"
                    size="sm"
                    variant="ghost"
                    aria-pressed={viewMode === "list"}
                    data-testid="tasks-view-list-btn"
                    onClick={() => setViewMode("list")}
                    className={cn(
                      SEGMENT_BASE,
                      viewMode === "list" && SEGMENT_ACTIVE,
                    )}
                  >
                    <List className="h-3.5 w-3.5" />
                    {t("workspace.tasks.view.list")}
                  </Button>
                  <Button
                    type="button"
                    size="sm"
                    variant="ghost"
                    aria-pressed={viewMode === "board"}
                    data-testid="tasks-view-board-btn"
                    onClick={() => setViewMode("board")}
                    className={cn(
                      SEGMENT_BASE,
                      viewMode === "board" && SEGMENT_ACTIVE,
                    )}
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
                  className={BTN_PRIMARY}
                >
                  <Plus className="h-4 w-4" />
                  {t("workspace.tasks.action.create")}
                </Button>
              </>
            }
          />

          <div className="flex flex-wrap items-center gap-2">
            <div className="relative min-w-[200px] max-w-xs flex-1 max-md:max-w-none">
              <Search className="pointer-events-none absolute left-3 top-2.5 h-4 w-4 text-[var(--um-ink-muted)]" />
              <Input
                data-testid="tasks-search-input"
                value={searchQuery}
                onChange={(e) => setSearchQuery(e.target.value)}
                placeholder={t("workspace.tasks.filter.search_placeholder")}
                className="h-9 rounded-full border-[var(--um-border-strong)] bg-[var(--um-surface)] pl-9 text-[13px] text-[var(--um-ink)] shadow-none placeholder:text-[var(--um-ink-muted)] focus-visible:ring-[var(--brand-primary)]"
              />
            </div>

            {viewMode === "list" && (
              <Select value={statusFilter} onValueChange={setStatusFilter}>
                <SelectTrigger
                  data-testid="tasks-status-filter"
                  className={cn(PILL_SELECT, "w-[150px]")}
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent className={SELECT_CONTENT}>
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
                className={cn(PILL_SELECT, "w-[150px]")}
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent className={SELECT_CONTENT}>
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
              <span
                data-testid="tasks-assignee-filter-chip"
                className="inline-flex h-9 items-center gap-1.5 rounded-full border border-[var(--um-border-strong)] bg-[var(--um-surface-muted)] pl-3 pr-2 text-xs text-[var(--um-ink)]"
              >
                <User className="h-3 w-3 text-[var(--um-ink-muted)]" />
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
                  className="inline-flex h-5 w-5 items-center justify-center rounded-full text-[var(--um-ink-muted)] transition-colors hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--brand-primary)]"
                >
                  <X className="h-3 w-3" />
                </button>
              </span>
            )}
          </div>

          {loading ? (
            <div
              data-testid="tasks-loading"
              className="flex flex-1 items-center justify-center text-[13px] text-[var(--um-ink-muted)]"
            >
              {t("workspace.tasks.loading")}
            </div>
          ) : filteredTasks.length === 0 ? (
            <div
              className={cn(
                vellumCard,
                "flex flex-col items-center justify-center px-6 py-14 text-center",
              )}
            >
              <h3 className="text-sm font-semibold tracking-[-0.01em] text-[var(--um-ink)]">
                {t("workspace.tasks.empty_title")}
              </h3>
              <p className="mt-1.5 max-w-sm text-[13px] leading-relaxed text-[var(--um-ink-muted)]">
                {t("workspace.tasks.empty_desc")}
              </p>
              <div className="mt-5 flex flex-wrap items-center justify-center gap-2">
                {hasActiveFilters && (
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    data-testid="tasks-clear-filters-btn"
                    onClick={clearFilters}
                    className={BTN_SECONDARY}
                  >
                    {t("search.clear_all")}
                  </Button>
                )}
                <Button
                  type="button"
                  size="sm"
                  onClick={openCreateDialog}
                  className={BTN_PRIMARY}
                >
                  <Plus className="h-4 w-4" />
                  {t("workspace.tasks.action.create")}
                </Button>
              </div>
            </div>
          ) : viewMode === "list" ? (
            <div className="min-h-0 flex-1 overflow-auto pb-2">
              <div
                data-testid="tasks-list-view"
                className={cn(vellumCard, "flex flex-col overflow-hidden px-1")}
              >
                {filteredTasks.map((task) => {
                  const dueLabel = formatDueDate(task.due_at);
                  const isDone = task.status === "done";
                  const overdue = isOverdue(dueLabel, task.status);
                  return (
                    <div
                      key={task.id}
                      data-testid={`task-row-${task.id}`}
                      className="flex flex-wrap items-center justify-between gap-x-3 gap-y-2 border-b border-[var(--um-border)] px-3 py-3 transition-colors last:border-b-0 hover:bg-[var(--um-row-hover)]"
                    >
                      <div className="flex min-w-0 flex-1 items-start gap-3">
                        <button
                          type="button"
                          role="checkbox"
                          aria-checked={isDone}
                          data-testid={`task-toggle-${task.id}`}
                          aria-label={t("workspace.tasks.action.toggle_done")}
                          onClick={() =>
                            void handleStatusChange(
                              task,
                              isDone ? "todo" : "done",
                            )
                          }
                          className={cn(
                            TASK_CB,
                            "mt-0.5",
                            isDone && TASK_CB_DONE,
                          )}
                        >
                          {isDone && (
                            <Check className="h-3 w-3" strokeWidth={3} />
                          )}
                        </button>

                        <div className="min-w-0 flex-1 space-y-1">
                          <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
                            <button
                              type="button"
                              data-testid={`task-title-${task.id}`}
                              onClick={() => openEditDialog(task)}
                              className={cn(
                                "rounded-sm text-left text-[13.5px] font-medium focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--brand-primary)] hover:underline underline-offset-4",
                                isDone
                                  ? "text-[var(--um-ink-muted)] line-through"
                                  : "text-[var(--um-ink)]",
                              )}
                            >
                              {task.title}
                            </button>

                            <PriorityTag priority={task.priority} />

                            <span className={vellumTag}>
                              {t(`workspace.tasks.scope.${task.scope_type}`)}
                            </span>

                            <SourceTag task={task} />
                          </div>

                          {task.description && (
                            <p className="line-clamp-1 text-xs text-[var(--um-ink-muted)]">
                              {task.description}
                            </p>
                          )}

                          <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-[var(--um-ink-muted)]">
                            {task.assignee_email && (
                              <span className="inline-flex items-center gap-1">
                                <User className="h-3 w-3" />
                                {task.assignee_email}
                              </span>
                            )}
                            {dueLabel && (
                              <span
                                className={cn(
                                  "inline-flex items-center gap-1 tabular-nums",
                                  overdue && vellumTagTerracotta,
                                )}
                              >
                                <Calendar className="h-3 w-3" />
                                {dueLabel}
                              </span>
                            )}
                          </div>
                        </div>
                      </div>

                      <div className="flex shrink-0 items-center gap-1.5 max-md:w-full max-md:pl-7">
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
                            className={cn(QUIET_SELECT, "h-8 w-[118px]")}
                          >
                            <SelectValue />
                          </SelectTrigger>
                          <SelectContent className={SELECT_CONTENT}>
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
                          className={ICON_BTN}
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
                          className={cn(
                            ICON_BTN,
                            "hover:text-[var(--um-danger-strong)]",
                          )}
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </Button>
                      </div>
                    </div>
                  );
                })}
              </div>
            </div>
          ) : (
            <div
              data-testid="tasks-board-view"
              className="grid min-h-0 flex-1 grid-cols-1 content-start gap-4 overflow-auto pb-2 md:grid-cols-2 xl:grid-cols-4"
            >
              {BOARD_COLUMNS.map((columnStatus) => {
                const colTasks = tasksByStatus[columnStatus];
                return (
                  <section
                    key={columnStatus}
                    data-testid={`tasks-board-column-${columnStatus}`}
                    className={cn(
                      vellumCard,
                      "flex min-h-[200px] flex-col bg-[var(--um-surface-subtle)] px-3.5 pb-3.5 pt-3",
                    )}
                  >
                    <div className={cn(vellumCardHead, "mb-3")}>
                      <h2 className={vellumCardTitle}>
                        {t(`workspace.tasks.status.${columnStatus}`)}
                      </h2>
                      <span className={cn(vellumTag, "tabular-nums")}>
                        {colTasks.length}
                      </span>
                    </div>
                    <div className="flex flex-1 flex-col gap-2.5">
                      {colTasks.length === 0 ? (
                        <div className="flex flex-1 items-center justify-center p-4 text-center text-xs text-[var(--um-ink-muted)]">
                          {t("workspace.tasks.board.empty_column")}
                        </div>
                      ) : (
                        colTasks.map((task) => {
                          const dueLabel = formatDueDate(task.due_at);
                          const isDone = task.status === "done";
                          const overdue = isOverdue(dueLabel, task.status);
                          return (
                            <div
                              key={task.id}
                              data-testid={`task-card-${task.id}`}
                              className="space-y-2 rounded-lg border border-[var(--um-border)] bg-[var(--um-surface)] p-3"
                            >
                              <div className="flex items-start justify-between gap-2">
                                <button
                                  type="button"
                                  data-testid={`task-card-title-${task.id}`}
                                  onClick={() => openEditDialog(task)}
                                  className={cn(
                                    "rounded-sm text-left text-[13.5px] font-medium leading-snug underline-offset-4 hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--brand-primary)]",
                                    isDone
                                      ? "text-[var(--um-ink-muted)] line-through"
                                      : "text-[var(--um-ink)]",
                                  )}
                                >
                                  {task.title}
                                </button>
                                <div className="flex shrink-0 items-center gap-0.5">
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
                                    className={cn(ICON_BTN, "h-6 w-6")}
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
                                    className={cn(
                                      ICON_BTN,
                                      "h-6 w-6 hover:text-[var(--um-danger-strong)]",
                                    )}
                                  >
                                    <Trash2 className="h-3 w-3" />
                                  </Button>
                                </div>
                              </div>

                              {task.description && (
                                <p className="line-clamp-2 text-xs text-[var(--um-ink-muted)]">
                                  {task.description}
                                </p>
                              )}

                              <div className="flex flex-wrap items-center gap-1.5">
                                <PriorityTag priority={task.priority} />
                                <span className={vellumTag}>
                                  {t(
                                    `workspace.tasks.scope.${task.scope_type}`,
                                  )}
                                </span>
                                <SourceTag task={task} compact />
                              </div>

                              <div className="flex flex-wrap items-center justify-between gap-2 border-t border-[var(--um-border)] pt-2 text-[11px] text-[var(--um-ink-muted)]">
                                <div className="flex min-w-0 flex-wrap items-center gap-2">
                                  {task.assignee_email && (
                                    <span className="inline-flex max-w-[140px] items-center gap-1 truncate">
                                      <User className="h-3 w-3 shrink-0" />
                                      {task.assignee_email}
                                    </span>
                                  )}
                                  {dueLabel && (
                                    <span
                                      className={cn(
                                        "inline-flex items-center gap-1 tabular-nums",
                                        overdue && vellumTagTerracotta,
                                      )}
                                    >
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
                                  <SelectTrigger
                                    className={cn(
                                      QUIET_SELECT,
                                      "h-6 w-[105px] px-2 text-[11px]",
                                    )}
                                  >
                                    <SelectValue />
                                  </SelectTrigger>
                                  <SelectContent className={SELECT_CONTENT}>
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
                    </div>
                  </section>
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
