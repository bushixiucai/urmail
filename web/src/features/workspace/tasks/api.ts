import { mailboxRequest } from "@/features/webmail/mailbox-api";
import type {
  TaskCreateInput,
  TaskFromEmailInput,
  TaskListParams,
  TaskUpdateInput,
  WorkspaceTask,
} from "./types";

const BASE_PATH = "/api/v1/mailbox/workspace/tasks";

function unwrapList(
  res: WorkspaceTask[] | { tasks?: WorkspaceTask[] },
): WorkspaceTask[] {
  if (Array.isArray(res)) return res;
  return res.tasks ?? [];
}

function unwrapTask(
  res: WorkspaceTask | { task: WorkspaceTask },
): WorkspaceTask {
  if ("task" in res && res.task) return res.task;
  return res as WorkspaceTask;
}

export async function listTasks(
  params?: TaskListParams,
): Promise<WorkspaceTask[]> {
  const qs = new URLSearchParams();
  if (params?.status) qs.set("status", params.status);
  if (params?.priority) qs.set("priority", params.priority);
  if (params?.scope_type) qs.set("scope_type", params.scope_type);
  if (params?.assignee) qs.set("assignee", params.assignee);
  if (params?.q) qs.set("q", params.q);
  const query = qs.toString();
  const path = query ? `${BASE_PATH}?${query}` : BASE_PATH;
  const res = await mailboxRequest<
    WorkspaceTask[] | { tasks?: WorkspaceTask[] }
  >(path);
  return unwrapList(res);
}

export async function createTask(
  input: TaskCreateInput,
): Promise<WorkspaceTask> {
  const res = await mailboxRequest<WorkspaceTask | { task: WorkspaceTask }>(
    BASE_PATH,
    {
      method: "POST",
      body: input,
    },
  );
  return unwrapTask(res);
}

export async function createTaskFromEmail(
  input: TaskFromEmailInput,
): Promise<WorkspaceTask> {
  const res = await mailboxRequest<WorkspaceTask | { task: WorkspaceTask }>(
    `${BASE_PATH}/from-email`,
    {
      method: "POST",
      body: input,
    },
  );
  return unwrapTask(res);
}

export async function updateTask(
  id: number,
  input: TaskUpdateInput,
): Promise<WorkspaceTask> {
  const res = await mailboxRequest<WorkspaceTask | { task: WorkspaceTask }>(
    `${BASE_PATH}/${id}`,
    {
      method: "PATCH",
      body: input,
    },
  );
  return unwrapTask(res);
}

export async function deleteTask(id: number): Promise<void> {
  await mailboxRequest<unknown>(`${BASE_PATH}/${id}`, {
    method: "DELETE",
  });
}
