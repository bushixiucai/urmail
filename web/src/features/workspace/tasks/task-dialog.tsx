import { WorkspaceUIActions } from "@/features/workspace/ui-actions";
import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { Mail } from "lucide-react";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { cn } from "@/lib/utils";
import { vellumTag } from "@/features/workspace/components/vellum";
import type {
  TaskPriority,
  TaskScopeType,
  TaskStatus,
  WorkspaceTask,
} from "./types";

const FIELD =
  "rounded-lg border-[var(--um-border-strong)] bg-[var(--um-ground)] text-[13px] text-[var(--um-ink)] shadow-none placeholder:text-[var(--um-ink-muted)] focus-visible:ring-[var(--brand-primary)]";
const LABEL = "text-xs font-medium text-[var(--um-ink-secondary)]";
const SELECT_CONTENT =
  "border-[var(--um-border)] bg-[var(--um-surface)] text-[var(--um-ink)]";

export interface TaskFormValues {
  title: string;
  description: string;
  status: TaskStatus;
  priority: TaskPriority;
  due_at: string;
  assignee_email: string;
  scope_type: TaskScopeType;
  source_folder?: string | null;
  source_message_uid?: number | null;
  source_subject?: string | null;
}

export interface TaskDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  editingTask: WorkspaceTask | null;
  initialPrefill?: Partial<TaskFormValues> | null;
  saving?: boolean;
  onSubmit: (values: TaskFormValues) => Promise<void> | void;
}

function toDateInputValue(iso?: string | null): string {
  if (!iso) return "";
  const match = /^(\d{4}-\d{2}-\d{2})/.exec(iso);
  return match ? match[1] : "";
}

export function TaskDialog({
  open,
  onOpenChange,
  editingTask,
  initialPrefill,
  saving = false,
  onSubmit,
}: TaskDialogProps) {
  const { t } = useTranslation();

  const [title, setTitle] = useState("");
  const [description, setDescription] = useState("");
  const [status, setStatus] = useState<TaskStatus>("todo");
  const [priority, setPriority] = useState<TaskPriority>("medium");
  const [dueAt, setDueAt] = useState("");
  const [assigneeEmail, setAssigneeEmail] = useState("");
  const [scopeType, setScopeType] = useState<TaskScopeType>("personal");
  const [sourceSubject, setSourceSubject] = useState<string | null>(null);
  const [sourceFolder, setSourceFolder] = useState<string | null>(null);
  const [sourceMessageUid, setSourceMessageUid] = useState<number | null>(null);
  const [validationError, setValidationError] = useState<string | null>(null);

  useEffect(() => {
    if (!open) return;
    setValidationError(null);
    if (editingTask) {
      setTitle(editingTask.title);
      setDescription(editingTask.description ?? "");
      setStatus(editingTask.status);
      setPriority(editingTask.priority);
      setDueAt(toDateInputValue(editingTask.due_at));
      setAssigneeEmail(editingTask.assignee_email ?? "");
      setScopeType(editingTask.scope_type);
      setSourceSubject(editingTask.source_subject ?? null);
      setSourceFolder(editingTask.source_folder ?? null);
      setSourceMessageUid(editingTask.source_message_uid ?? null);
    } else {
      setTitle(initialPrefill?.title ?? "");
      setDescription(initialPrefill?.description ?? "");
      setStatus(initialPrefill?.status ?? "todo");
      setPriority(initialPrefill?.priority ?? "medium");
      setDueAt(initialPrefill?.due_at ?? "");
      setAssigneeEmail(initialPrefill?.assignee_email ?? "");
      setScopeType(initialPrefill?.scope_type ?? "personal");
      setSourceSubject(initialPrefill?.source_subject ?? null);
      setSourceFolder(initialPrefill?.source_folder ?? null);
      setSourceMessageUid(initialPrefill?.source_message_uid ?? null);
    }
  }, [open, editingTask, initialPrefill]);

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    const trimmed = title.trim();
    if (!trimmed) {
      setValidationError(t("workspace.tasks.validation.title_required"));
      return;
    }
    setValidationError(null);
    await onSubmit({
      title: trimmed,
      description: description.trim(),
      status,
      priority,
      due_at: dueAt ? `${dueAt}T23:59:59Z` : "",
      assignee_email: assigneeEmail.trim(),
      scope_type: scopeType,
      source_folder: sourceFolder,
      source_message_uid: sourceMessageUid,
      source_subject: sourceSubject,
    });
  };

  const isEdit = Boolean(editingTask);

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        data-testid="task-dialog"
        className="gap-0 overflow-hidden rounded-xl border-[var(--um-border)] bg-[var(--um-surface)] p-0 text-[var(--um-ink)] shadow-[var(--um-shadow-card)] sm:max-w-lg sm:rounded-xl"
      >
        <DialogHeader className="border-b border-[var(--um-border)] px-6 pb-4 pt-5 pr-12">
          <DialogTitle className="text-[17px] font-semibold leading-snug tracking-[-0.015em] text-[var(--um-ink)]">
            {isEdit
              ? t("workspace.tasks.dialog.edit_title")
              : t("workspace.tasks.dialog.create_title")}
          </DialogTitle>
          <DialogDescription className="text-[13px] text-[var(--um-ink-muted)]">
            {isEdit
              ? t("workspace.tasks.dialog.edit_desc")
              : t("workspace.tasks.dialog.create_desc")}
          </DialogDescription>
        </DialogHeader>

        <form
          onSubmit={(e) => void handleSubmit(e)}
          className="flex max-h-[calc(100dvh-9rem)] flex-col"
        >
          <div className="min-h-0 flex-1 space-y-4 overflow-y-auto px-6 py-5">
            {sourceSubject && (
              <div
                data-testid="task-dialog-source-badge"
                className="flex items-center gap-2 rounded-lg border border-[var(--um-border)] bg-[var(--um-surface-subtle)] px-3 py-2 text-xs"
              >
                <Mail className="h-3.5 w-3.5 shrink-0 text-[var(--um-ink-muted)]" />
                <span className="text-[var(--um-ink-muted)]">
                  {t("workspace.tasks.source_email_label")}:
                </span>
                <span className={cn(vellumTag, "max-w-[280px] truncate")}>
                  {sourceSubject}
                </span>
              </div>
            )}

            <div className="space-y-1.5">
              <Label htmlFor="task-title-input" className={LABEL}>
                {t("workspace.tasks.field.title")}
              </Label>
              <Input
                id="task-title-input"
                data-testid="task-title-input"
                value={title}
                onChange={(e) => setTitle(e.target.value)}
                placeholder={t("workspace.tasks.field.title_placeholder")}
                autoFocus
                className={cn(FIELD, "h-9")}
              />
              {validationError && (
                <p className="text-xs text-[var(--um-danger-strong)]">
                  {validationError}
                </p>
              )}
            </div>

            <div className="space-y-1.5">
              <div className="flex items-center justify-between gap-2">
                <Label htmlFor="task-description-input" className={LABEL}>
                  {t("workspace.tasks.field.description")}
                </Label>
              </div>
              <Textarea
                id="task-description-input"
                data-testid="task-description-input"
                value={description}
                onChange={(e) => setDescription(e.target.value)}
                rows={3}
                placeholder={t("workspace.tasks.field.description_placeholder")}
                className={cn(FIELD, "min-h-0 leading-relaxed")}
              />
            </div>

            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <div className="space-y-1.5">
                <Label className={LABEL}>
                  {t("workspace.tasks.field.status")}
                </Label>
                <Select
                  value={status}
                  onValueChange={(v) => setStatus(v as TaskStatus)}
                >
                  <SelectTrigger
                    data-testid="task-status-select"
                    className={cn(FIELD, "h-9")}
                  >
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent className={SELECT_CONTENT}>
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
              </div>

              <div className="space-y-1.5">
                <Label className={LABEL}>
                  {t("workspace.tasks.field.priority")}
                </Label>
                <Select
                  value={priority}
                  onValueChange={(v) => setPriority(v as TaskPriority)}
                >
                  <SelectTrigger
                    data-testid="task-priority-select"
                    className={cn(FIELD, "h-9")}
                  >
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent className={SELECT_CONTENT}>
                    <SelectItem value="low">
                      {t("workspace.tasks.priority.low")}
                    </SelectItem>
                    <SelectItem value="medium">
                      {t("workspace.tasks.priority.medium")}
                    </SelectItem>
                    <SelectItem value="high">
                      {t("workspace.tasks.priority.high")}
                    </SelectItem>
                    <SelectItem value="urgent">
                      {t("workspace.tasks.priority.urgent")}
                    </SelectItem>
                  </SelectContent>
                </Select>
              </div>
            </div>

            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <div className="space-y-1.5">
                <Label htmlFor="task-due-input" className={LABEL}>
                  {t("workspace.tasks.field.due_date")}
                </Label>
                <Input
                  id="task-due-input"
                  data-testid="task-due-input"
                  type="date"
                  value={dueAt}
                  onChange={(e) => setDueAt(e.target.value)}
                  className={cn(FIELD, "h-9")}
                />
              </div>

              <div className="space-y-1.5">
                <Label className={LABEL}>
                  {t("workspace.tasks.field.scope")}
                </Label>
                <Select
                  value={scopeType}
                  onValueChange={(v) => setScopeType(v as TaskScopeType)}
                >
                  <SelectTrigger
                    data-testid="task-scope-select"
                    className={cn(FIELD, "h-9")}
                  >
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent className={SELECT_CONTENT}>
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
              </div>
            </div>

            <div className="space-y-1.5">
              <Label htmlFor="task-assignee-input" className={LABEL}>
                {t("workspace.tasks.field.assignee")}
              </Label>
              <Input
                id="task-assignee-input"
                data-testid="task-assignee-input"
                type="email"
                value={assigneeEmail}
                onChange={(e) => setAssigneeEmail(e.target.value)}
                placeholder={t("workspace.tasks.field.assignee_placeholder")}
                className={cn(FIELD, "h-9")}
              />
            </div>
          </div>

          {isEdit && editingTask && (
            <div className="px-6 pb-3 empty:hidden">
              <WorkspaceUIActions
                point="tasks.item.detail"
                display="panel"
                context={{ task_id: editingTask.id }}
              />
            </div>
          )}

          <DialogFooter className="flex flex-row flex-wrap items-center justify-between gap-2 border-t border-[var(--um-border)] bg-[var(--um-surface-subtle)] px-6 py-3.5 sm:space-x-0">
            {isEdit && editingTask ? (
              <WorkspaceUIActions
                point="tasks.item.actions"
                context={{ task_id: editingTask.id }}
              />
            ) : (
              <span />
            )}
            <div className="flex items-center gap-2">
              <Button
                type="button"
                variant="outline"
                onClick={() => onOpenChange(false)}
                disabled={saving}
                className="h-9 rounded-lg border-[var(--um-border-strong)] bg-[var(--um-surface)] px-3.5 text-[13px] font-medium text-[var(--um-ink)] hover:bg-[var(--um-surface-subtle)]"
              >
                {t("action.cancel")}
              </Button>
              <Button
                type="submit"
                data-testid="task-dialog-submit"
                disabled={saving}
                className="h-9 rounded-lg bg-[var(--um-cta)] px-4 text-[13px] font-medium text-[var(--um-cta-foreground)] hover:bg-[var(--um-cta-hover)]"
              >
                {saving
                  ? t("action.saving")
                  : isEdit
                    ? t("action.save")
                    : t("workspace.tasks.action.create")}
              </Button>
            </div>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
