import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { Mail } from "lucide-react";
import { Badge } from "@/components/ui/badge";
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
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import type {
  TaskPriority,
  TaskScopeType,
  TaskStatus,
  WorkspaceTask,
} from "./types";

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
        className="sm:max-w-lg border-border bg-background text-foreground"
      >
        <DialogHeader>
          <DialogTitle>
            {isEdit
              ? t("workspace.tasks.dialog.edit_title")
              : t("workspace.tasks.dialog.create_title")}
          </DialogTitle>
          <DialogDescription>
            {isEdit
              ? t("workspace.tasks.dialog.edit_desc")
              : t("workspace.tasks.dialog.create_desc")}
          </DialogDescription>
        </DialogHeader>

        <form onSubmit={(e) => void handleSubmit(e)} className="space-y-4">
          {sourceSubject && (
            <div
              data-testid="task-dialog-source-badge"
              className="flex items-center gap-2 rounded-md border border-border bg-muted/50 px-3 py-2 text-xs"
            >
              <Mail className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
              <span className="text-muted-foreground">
                {t("workspace.tasks.source_email_label")}:
              </span>
              <Badge variant="secondary" className="truncate max-w-[280px]">
                {sourceSubject}
              </Badge>
            </div>
          )}

          <div className="space-y-1.5">
            <label
              htmlFor="task-title-input"
              className="text-xs font-medium text-foreground"
            >
              {t("workspace.tasks.field.title")}
            </label>
            <Input
              id="task-title-input"
              data-testid="task-title-input"
              value={title}
              onChange={(e) => setTitle(e.target.value)}
              placeholder={t("workspace.tasks.field.title_placeholder")}
              autoFocus
            />
            {validationError && (
              <p className="text-xs text-destructive">{validationError}</p>
            )}
          </div>

          <div className="space-y-1.5">
            <label
              htmlFor="task-description-input"
              className="text-xs font-medium text-foreground"
            >
              {t("workspace.tasks.field.description")}
            </label>
            <textarea
              id="task-description-input"
              data-testid="task-description-input"
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              rows={3}
              placeholder={t("workspace.tasks.field.description_placeholder")}
              className="flex w-full rounded-md border border-input bg-background px-3 py-2 text-sm shadow-sm placeholder:text-muted-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50"
            />
          </div>

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <div className="space-y-1.5">
              <label className="text-xs font-medium text-foreground">
                {t("workspace.tasks.field.status")}
              </label>
              <Select
                value={status}
                onValueChange={(v) => setStatus(v as TaskStatus)}
              >
                <SelectTrigger data-testid="task-status-select">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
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
              <label className="text-xs font-medium text-foreground">
                {t("workspace.tasks.field.priority")}
              </label>
              <Select
                value={priority}
                onValueChange={(v) => setPriority(v as TaskPriority)}
              >
                <SelectTrigger data-testid="task-priority-select">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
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
              <label
                htmlFor="task-due-input"
                className="text-xs font-medium text-foreground"
              >
                {t("workspace.tasks.field.due_date")}
              </label>
              <Input
                id="task-due-input"
                data-testid="task-due-input"
                type="date"
                value={dueAt}
                onChange={(e) => setDueAt(e.target.value)}
              />
            </div>

            <div className="space-y-1.5">
              <label className="text-xs font-medium text-foreground">
                {t("workspace.tasks.field.scope")}
              </label>
              <Select
                value={scopeType}
                onValueChange={(v) => setScopeType(v as TaskScopeType)}
              >
                <SelectTrigger data-testid="task-scope-select">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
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
            <label
              htmlFor="task-assignee-input"
              className="text-xs font-medium text-foreground"
            >
              {t("workspace.tasks.field.assignee")}
            </label>
            <Input
              id="task-assignee-input"
              data-testid="task-assignee-input"
              type="email"
              value={assigneeEmail}
              onChange={(e) => setAssigneeEmail(e.target.value)}
              placeholder={t("workspace.tasks.field.assignee_placeholder")}
            />
          </div>

          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              onClick={() => onOpenChange(false)}
              disabled={saving}
            >
              {t("action.cancel")}
            </Button>
            <Button
              type="submit"
              data-testid="task-dialog-submit"
              disabled={saving}
            >
              {saving
                ? t("action.saving")
                : isEdit
                  ? t("action.save")
                  : t("workspace.tasks.action.create")}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
