import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { MemoryRouter } from "react-router-dom";
import * as mailboxApi from "@/features/webmail/mailbox-api";
import { TasksPage } from "./tasks-page";
import type { WorkspaceTask } from "./types";

const toastMock = vi.hoisted(() => vi.fn());

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string) => key,
    i18n: { language: "en", exists: () => true },
  }),
}));

vi.mock("@/components/ui/toast", () => ({
  useToast: () => ({
    toast: toastMock,
    toasts: [],
    dismiss: vi.fn(),
  }),
}));

vi.mock("@/lib/api/use-api-error-message", () => ({
  useApiErrorMessage: () => (err: unknown) =>
    err instanceof Error ? err.message : "Error",
}));

vi.mock("@/features/webmail/mailbox-api", async (importOriginal) => {
  const actual = await importOriginal<typeof mailboxApi>();
  return {
    ...actual,
    mailboxRequest: vi.fn(),
  };
});

const SAMPLE_TASKS: WorkspaceTask[] = [
  {
    id: 1,
    title: "Prepare Q4 budget",
    description: "Collect department numbers",
    status: "todo",
    priority: "high",
    due_at: "2026-12-20T23:59:59Z",
    assignee_email: "alice@acme.test",
    scope_type: "team",
    source_subject: "Fwd: Q4 Budget Review",
    source_folder: "INBOX",
    source_message_uid: 101,
    created_at: "2026-12-01T10:00:00Z",
    updated_at: "2026-12-01T10:00:00Z",
  },
  {
    id: 2,
    title: "Rotate DKIM keys",
    description: "Update DNS TXT record",
    status: "in_progress",
    priority: "urgent",
    assignee_email: "bob@acme.test",
    scope_type: "department",
    created_at: "2026-12-02T10:00:00Z",
    updated_at: "2026-12-02T10:00:00Z",
  },
  {
    id: 3,
    title: "Archive old onboarding docs",
    description: "",
    status: "done",
    priority: "low",
    scope_type: "personal",
    created_at: "2026-12-03T10:00:00Z",
    updated_at: "2026-12-03T10:00:00Z",
  },
];

function renderTasks(initialEntries = ["/workspace/tasks"]) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter initialEntries={initialEntries}>
        <TasksPage />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  vi.clearAllMocks();
});

afterEach(() => {
  cleanup();
});

describe("TasksPage", () => {
  it("renders tasks in list view with source email badge and switches to board view", async () => {
    vi.mocked(mailboxApi.mailboxRequest).mockResolvedValueOnce({
      tasks: SAMPLE_TASKS,
    });

    renderTasks(["/workspace/tasks"]);

    await waitFor(() => {
      expect(screen.getByTestId("tasks-list-view")).toBeTruthy();
    });

    expect(screen.getByText("Prepare Q4 budget")).toBeTruthy();
    expect(screen.getByTestId("task-source-badge-1").textContent).toContain(
      "Fwd: Q4 Budget Review",
    );
    expect(screen.getByTestId("task-source-badge-1").getAttribute("href")).toBe(
      "/workspace/mail/read?folder=INBOX&uid=101",
    );
    expect(screen.queryByTestId("task-source-badge-2")).toBeNull();

    // Switch to Kanban board view
    fireEvent.click(screen.getByTestId("tasks-view-board-btn"));
    expect(screen.getByTestId("tasks-board-view")).toBeTruthy();
    expect(screen.getByTestId("tasks-board-column-todo")).toBeTruthy();
    expect(screen.getByTestId("tasks-board-column-in_progress")).toBeTruthy();
    expect(screen.getByTestId("tasks-board-column-done")).toBeTruthy();
    expect(screen.getByTestId("tasks-board-column-archived")).toBeTruthy();
    expect(screen.getByTestId("task-card-1")).toBeTruthy();
    expect(screen.getByTestId("task-card-2")).toBeTruthy();
    expect(screen.getByTestId("task-card-3")).toBeTruthy();
  });

  it("creates, edits, and deletes a task", async () => {
    const createdTask: WorkspaceTask = {
      id: 10,
      title: "Ship W4 frontend",
      description: "Tasks and Notes UI",
      status: "todo",
      priority: "medium",
      scope_type: "personal",
      created_at: "2026-12-07T12:00:00Z",
      updated_at: "2026-12-07T12:00:00Z",
    };

    const updatedTask: WorkspaceTask = {
      ...createdTask,
      title: "Ship W4 frontend v2",
    };

    let currentTasks: WorkspaceTask[] = [];
    vi.mocked(mailboxApi.mailboxRequest).mockImplementation(
      async (_path, opts) => {
        if (opts?.method === "POST") {
          currentTasks = [createdTask, ...currentTasks];
          return { task: createdTask };
        }
        if (opts?.method === "PATCH") {
          currentTasks = currentTasks.map((t) =>
            t.id === updatedTask.id ? updatedTask : t,
          );
          return { task: updatedTask };
        }
        if (opts?.method === "DELETE") {
          currentTasks = currentTasks.filter((t) => t.id !== 10);
          return undefined;
        }
        return { tasks: currentTasks };
      },
    );

    renderTasks(["/workspace/tasks"]);

    await waitFor(() => {
      expect(screen.getByTestId("tasks-new-btn")).toBeTruthy();
    });

    // Create task
    fireEvent.click(screen.getByTestId("tasks-new-btn"));
    expect(screen.getByTestId("task-dialog")).toBeTruthy();

    fireEvent.change(screen.getByTestId("task-title-input"), {
      target: { value: "Ship W4 frontend" },
    });
    fireEvent.change(screen.getByTestId("task-description-input"), {
      target: { value: "Tasks and Notes UI" },
    });
    fireEvent.click(screen.getByTestId("task-dialog-submit"));

    await waitFor(() => {
      expect(screen.getByTestId("task-row-10")).toBeTruthy();
    });
    expect(mailboxApi.mailboxRequest).toHaveBeenCalledWith(
      "/api/v1/mailbox/workspace/tasks",
      expect.objectContaining({
        method: "POST",
        body: expect.objectContaining({
          title: "Ship W4 frontend",
          description: "Tasks and Notes UI",
        }),
      }),
    );

    // Edit task
    fireEvent.click(screen.getByTestId("task-edit-10"));
    fireEvent.change(screen.getByTestId("task-title-input"), {
      target: { value: "Ship W4 frontend v2" },
    });
    fireEvent.click(screen.getByTestId("task-dialog-submit"));

    await waitFor(() => {
      expect(screen.getByText("Ship W4 frontend v2")).toBeTruthy();
    });
    expect(mailboxApi.mailboxRequest).toHaveBeenCalledWith(
      "/api/v1/mailbox/workspace/tasks/10",
      expect.objectContaining({
        method: "PATCH",
        body: expect.objectContaining({ title: "Ship W4 frontend v2" }),
      }),
    );

    // Delete task via confirmation dialog
    fireEvent.click(screen.getByTestId("task-delete-10"));
    const confirmButtons = screen.getAllByRole("button", {
      name: "action.delete",
    });
    fireEvent.click(confirmButtons[confirmButtons.length - 1]);
    await waitFor(() => {
      expect(screen.queryByTestId("task-row-10")).toBeNull();
    });
    expect(mailboxApi.mailboxRequest).toHaveBeenCalledWith(
      "/api/v1/mailbox/workspace/tasks/10",
      { method: "DELETE" },
    );
  });

  it("handles mail-to-task handoff query params and posts to /from-email", async () => {
    const emailTask: WorkspaceTask = {
      id: 22,
      title: "Contract Renewal",
      description: "",
      status: "todo",
      priority: "medium",
      assignee_email: "legal@acme.test",
      scope_type: "personal",
      source_folder: "INBOX",
      source_message_uid: 42,
      source_subject: "Contract Renewal",
      created_at: "2026-12-07T12:00:00Z",
      updated_at: "2026-12-07T12:00:00Z",
    };

    let currentTasks: WorkspaceTask[] = [];
    vi.mocked(mailboxApi.mailboxRequest).mockImplementation(
      async (_path, opts) => {
        if (opts?.method === "POST") {
          currentTasks = [emailTask, ...currentTasks];
          return { task: emailTask };
        }
        return { tasks: currentTasks };
      },
    );

    renderTasks([
      "/workspace/tasks?from_subject=Contract%20Renewal&assignee=legal%40acme.test&from_folder=INBOX&from_uid=42",
    ]);

    await waitFor(() => {
      expect(screen.getByTestId("task-dialog")).toBeTruthy();
    });

    expect(
      (screen.getByTestId("task-title-input") as HTMLInputElement).value,
    ).toBe("Contract Renewal");
    expect(
      (screen.getByTestId("task-assignee-input") as HTMLInputElement).value,
    ).toBe("legal@acme.test");
    expect(
      screen.getByTestId("task-dialog-source-badge").textContent,
    ).toContain("Contract Renewal");

    fireEvent.click(screen.getByTestId("task-dialog-submit"));

    await waitFor(() => {
      expect(screen.getByTestId("task-row-22")).toBeTruthy();
    });
    expect(mailboxApi.mailboxRequest).toHaveBeenCalledWith(
      "/api/v1/mailbox/workspace/tasks/from-email",
      expect.objectContaining({
        method: "POST",
        body: expect.objectContaining({
          title: "Contract Renewal",
          assignee_email: "legal@acme.test",
          source_folder: "INBOX",
          source_message_uid: 42,
          source_subject: "Contract Renewal",
        }),
      }),
    );
  });

  it("applies ?assignee= query param as filter chip", async () => {
    vi.mocked(mailboxApi.mailboxRequest).mockResolvedValueOnce({
      tasks: SAMPLE_TASKS,
    });

    renderTasks(["/workspace/tasks?assignee=alice%40acme.test"]);

    await waitFor(() => {
      expect(screen.getByTestId("tasks-list-view")).toBeTruthy();
    });

    expect(
      screen.getByTestId("tasks-assignee-filter-chip").textContent,
    ).toContain("alice@acme.test");
    expect(screen.getByTestId("task-row-1")).toBeTruthy();
    expect(screen.queryByTestId("task-row-2")).toBeNull();
  });

  it("opens create dialog on ?new=1&assignee= and opens edit dialog on ?task=", async () => {
    vi.mocked(mailboxApi.mailboxRequest).mockResolvedValue({
      tasks: SAMPLE_TASKS,
    });

    const { unmount } = renderTasks([
      "/workspace/tasks?new=1&assignee=bob%40acme.test",
    ]);

    await waitFor(() => {
      expect(screen.getByTestId("task-dialog")).toBeTruthy();
    });
    expect(
      (screen.getByTestId("task-assignee-input") as HTMLInputElement).value,
    ).toBe("bob@acme.test");
    unmount();

    renderTasks(["/workspace/tasks?task=1"]);
    await waitFor(() => {
      expect(screen.getByTestId("task-dialog")).toBeTruthy();
    });
    expect(
      (screen.getByTestId("task-title-input") as HTMLInputElement).value,
    ).toBe("Prepare Q4 budget");
  });

  it("opens edit dialog when clicking list or board task titles and shows clear-filters empty state in board view", async () => {
    vi.mocked(mailboxApi.mailboxRequest).mockResolvedValueOnce({
      tasks: SAMPLE_TASKS,
    });

    renderTasks(["/workspace/tasks"]);

    await waitFor(() => {
      expect(screen.getByTestId("task-title-1")).toBeTruthy();
    });

    // Click task title in list view -> opens edit dialog
    fireEvent.click(screen.getByTestId("task-title-1"));
    expect(screen.getByTestId("task-dialog")).toBeTruthy();
    expect(
      (screen.getByTestId("task-title-input") as HTMLInputElement).value,
    ).toBe("Prepare Q4 budget");
    fireEvent.keyDown(document, { key: "Escape" });

    // Switch to board view and click card title -> opens edit dialog
    fireEvent.click(screen.getByTestId("tasks-view-board-btn"));
    fireEvent.click(screen.getByTestId("task-card-title-2"));
    expect(screen.getByTestId("task-dialog")).toBeTruthy();
    expect(
      (screen.getByTestId("task-title-input") as HTMLInputElement).value,
    ).toBe("Rotate DKIM keys");
    fireEvent.keyDown(document, { key: "Escape" });

    // Filter to 0 tasks in board view -> shows EmptyState with Clear filters button
    fireEvent.change(screen.getByTestId("tasks-search-input"), {
      target: { value: "nonexistent-query-xyz" },
    });
    expect(screen.queryByTestId("tasks-board-view")).toBeNull();
    const clearBtn = screen.getByTestId("tasks-clear-filters-btn");
    fireEvent.click(clearBtn);
    expect(screen.getByTestId("tasks-board-view")).toBeTruthy();
  });
});
