export type TaskStatus = "todo" | "in_progress" | "done" | "archived";

export type TaskPriority = "low" | "medium" | "high" | "urgent";

export type TaskScopeType = "personal" | "department" | "group" | "team";

export interface WorkspaceTask {
  id: number;
  tenant_id?: number;
  creator_mailbox_id?: number;
  creator_email?: string;
  assignee_mailbox_id?: number | null;
  assignee_email?: string | null;
  title: string;
  description: string;
  status: TaskStatus;
  priority: TaskPriority;
  due_at?: string | null;
  position?: number;
  scope_type: TaskScopeType;
  scope_id?: number | null;
  source_folder?: string | null;
  source_message_uid?: number | null;
  source_subject?: string | null;
  created_at: string;
  updated_at: string;
}

export interface TaskListParams {
  status?: TaskStatus;
  priority?: TaskPriority;
  scope_type?: TaskScopeType;
  assignee?: string;
  q?: string;
}

export interface TaskCreateInput {
  title: string;
  description?: string;
  status?: TaskStatus;
  priority?: TaskPriority;
  due_at?: string | null;
  assignee_email?: string | null;
  assignee_mailbox_id?: number | null;
  scope_type?: TaskScopeType;
  scope_id?: number | null;
  source_folder?: string | null;
  source_message_uid?: number | null;
  source_subject?: string | null;
}

export interface TaskFromEmailInput {
  title: string;
  description?: string;
  status?: TaskStatus;
  priority?: TaskPriority;
  due_at?: string | null;
  assignee_email?: string | null;
  scope_type?: TaskScopeType;
  scope_id?: number | null;
  source_folder?: string | null;
  source_message_uid?: number | null;
  source_subject: string;
}

export interface TaskUpdateInput {
  title?: string;
  description?: string;
  status?: TaskStatus;
  priority?: TaskPriority;
  due_at?: string | null;
  position?: number;
  assignee_email?: string | null;
  assignee_mailbox_id?: number | null;
  scope_type?: TaskScopeType;
  scope_id?: number | null;
}
