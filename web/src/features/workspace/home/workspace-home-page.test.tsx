import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import * as mailboxApi from "@/features/webmail/mailbox-api";
import * as notesApi from "@/features/workspace/notes/api";
import * as tasksApi from "@/features/workspace/tasks/api";
import type { WorkspaceTask } from "@/features/workspace/tasks/types";
import { WorkspaceHomePage } from "./workspace-home-page";

const authMock = vi.hoisted(() => ({
  value: {
    isAuthenticated: true,
    isAdmin: false,
    admin: null as null | { is_super_admin: boolean },
    user: {
      id: 1,
      email: "alice@acme.test",
      display_name: "Alice Chen",
      locale: "en",
    },
  },
}));

const toastMock = vi.hoisted(() => ({
  success: vi.fn(),
  error: vi.fn(),
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string, opts?: Record<string, unknown>) => {
      if (opts?.name) return `${key}:${String(opts.name)}`;
      if (opts?.count != null) return `${key}:${String(opts.count)}`;
      return key;
    },
    i18n: { language: "en", exists: () => true },
  }),
}));

vi.mock("@/app/auth-context", () => ({
  useOptionalAuth: () => authMock.value,
}));

vi.mock("@/components/ui/toast", () => ({
  toast: Object.assign(vi.fn(), toastMock),
}));

vi.mock("@/features/webmail/mailbox-api", async (importOriginal) => {
  const actual = await importOriginal<typeof mailboxApi>();
  return {
    ...actual,
    listFolders: vi.fn(),
    listMessages: vi.fn(),
    listEvents: vi.fn(),
    getMailboxQuota: vi.fn(),
    mailboxRequest: vi.fn(),
    getMailboxAddress: vi.fn(() => "alice@acme.test"),
  };
});

vi.mock("@/features/workspace/tasks/api", () => ({
  listTasks: vi.fn(),
  createTask: vi.fn(),
  updateTask: vi.fn(),
}));

vi.mock("@/features/workspace/notes/api", () => ({
  listRecentNotes: vi.fn(),
}));

function renderHome() {
  const queryClient = new QueryClient({
    defaultOptions: {
      queries: {
        retry: false,
      },
    },
  });
  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter initialEntries={["/workspace"]}>
        <WorkspaceHomePage />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

function setupDefaultMocks() {
  const now = new Date();
  const todayIso = new Date(
    now.getFullYear(),
    now.getMonth(),
    now.getDate(),
    14,
    0,
    0,
  ).toISOString();
  const todayEndIso = new Date(
    now.getFullYear(),
    now.getMonth(),
    now.getDate(),
    15,
    0,
    0,
  ).toISOString();
  const yesterdayIso = new Date(
    now.getFullYear(),
    now.getMonth(),
    now.getDate() - 1,
    12,
    0,
    0,
  ).toISOString();

  vi.mocked(mailboxApi.listFolders).mockResolvedValue({
    folders: [
      {
        name: "INBOX",
        name_enc: "INBOX",
        delimiter: "/",
        messages: 12,
        unseen: 4,
      },
    ],
  });

  vi.mocked(mailboxApi.listMessages).mockResolvedValue({
    messages: [
      {
        uid: 101,
        uid_validity: 7,
        subject: "Q4 Planning",
        from: [{ name: "Bob", email: "bob@acme.test" }],
        date: todayIso,
        flags: [],
        size: 1024,
      },
      {
        uid: 102,
        uid_validity: 7,
        subject: "Read Receipt",
        from: [{ email: "carol@acme.test" }],
        date: yesterdayIso,
        flags: ["\\Seen"],
        size: 512,
      },
    ],
    total: 2,
    limit: 5,
    offset: 0,
  });

  vi.mocked(mailboxApi.listEvents).mockResolvedValue({
    events: [
      {
        id: 11,
        version: 1,
        summary: "Design Sync",
        starts_at: todayIso,
        ends_at: todayEndIso,
      },
    ],
  });

  const sampleTasks: WorkspaceTask[] = [
    {
      id: 1,
      title: "Overdue task",
      description: "",
      status: "todo",
      priority: "medium",
      due_at: yesterdayIso,
      scope_type: "personal",
      created_at: yesterdayIso,
      updated_at: yesterdayIso,
    },
    {
      id: 2,
      title: "Review PR",
      description: "",
      status: "in_progress",
      priority: "urgent",
      scope_type: "team",
      created_at: todayIso,
      updated_at: todayIso,
    },
    {
      id: 3,
      title: "Completed task",
      description: "",
      status: "done",
      priority: "low",
      scope_type: "personal",
      created_at: todayIso,
      updated_at: todayIso,
    },
  ];
  vi.mocked(tasksApi.listTasks).mockResolvedValue(sampleTasks);

  vi.mocked(notesApi.listRecentNotes).mockResolvedValue([
    {
      id: 21,
      space_id: 5,
      space_name: "Engineering",
      title: "Architecture Notes",
      content_md: "# Overview",
      version: 1,
      linked_task_ids: [],
      linked_message_refs: [],
      created_at: todayIso,
      updated_at: todayIso,
    },
  ]);

  vi.mocked(mailboxApi.getMailboxQuota).mockResolvedValue({
    used_bytes: 512 * 1024 * 1024,
    quota_bytes: 1024 * 1024 * 1024,
  });

  vi.mocked(mailboxApi.mailboxRequest).mockResolvedValue({
    apps: [
      {
        plugin_id: "urmail-ai",
        name: "urMail AI",
        connected: true,
      },
      {
        plugin_id: "telegram-bot",
        name: "Telegram Bot",
        connected: false,
      },
    ],
  });
}

beforeEach(() => {
  vi.clearAllMocks();
  authMock.value = {
    isAuthenticated: true,
    isAdmin: false,
    admin: null,
    user: {
      id: 1,
      email: "alice@acme.test",
      display_name: "Alice Chen",
      locale: "en",
    },
  };
  setupDefaultMocks();
});

afterEach(() => {
  cleanup();
});

describe("WorkspaceHomePage", () => {
  it("renders greeting and quick action links", async () => {
    renderHome();

    expect(screen.getByTestId("workspace-home-greeting").textContent).toContain(
      "Alice Chen",
    );
    expect(
      screen.getByTestId("quick-action-compose").getAttribute("href"),
    ).toBe("/workspace/mail/compose");
    expect(screen.getByTestId("quick-action-task").getAttribute("href")).toBe(
      "/workspace/tasks?new=1",
    );
    expect(screen.getByTestId("quick-action-note").getAttribute("href")).toBe(
      "/workspace/notes?new=1",
    );
    expect(screen.getByTestId("quick-action-event").getAttribute("href")).toBe(
      "/workspace/calendar?new=1",
    );
  });

  it("displays 4 KPI cards with unread count, today events, open tasks + overdue badge, and storage", async () => {
    renderHome();

    await waitFor(() => {
      expect(screen.getByTestId("kpi-unread-mail").textContent).toContain("4");
    });

    expect(screen.getByTestId("kpi-today-events").textContent).toContain("1");
    expect(screen.getByTestId("kpi-open-tasks").textContent).toContain("2");
    expect(screen.getByTestId("kpi-overdue-badge").textContent).toContain(
      "workspace.home.kpi_overdue_badge:1",
    );
    expect(screen.getByTestId("kpi-storage").textContent).toContain("50%");
    expect(screen.getByTestId("kpi-storage").textContent).toContain("512 MB");
    expect(screen.getByTestId("kpi-storage").textContent).toContain("1.0 GB");
    expect(screen.getByTestId("kpi-storage").getAttribute("href")).toBe(
      "/workspace/settings?tab=quota",
    );
  });

  it("renders recent mail list and links to standalone read route", async () => {
    renderHome();

    await waitFor(() => {
      expect(screen.getByTestId("recent-mail-item-101")).toBeTruthy();
    });

    const firstMail = screen.getByTestId("recent-mail-item-101");
    expect(firstMail.textContent).toContain("Q4 Planning");
    expect(firstMail.textContent).toContain("Bob");
    expect(firstMail.textContent).not.toContain("<bob@acme.test>");
    expect(firstMail.getAttribute("href")).toBe(
      "/workspace/mail/read?folder=INBOX&uid=101",
    );

    const secondMail = screen.getByTestId("recent-mail-item-102");
    expect(secondMail.textContent).toContain("Read Receipt");
    expect(secondMail.textContent).toContain("carol@acme.test");
  });

  it("creates a quick task and completes an existing task via checkbox", async () => {
    vi.mocked(tasksApi.createTask).mockResolvedValue({
      id: 99,
      title: "Follow up with team",
      description: "",
      status: "todo",
      priority: "medium",
      scope_type: "personal",
      created_at: new Date().toISOString(),
      updated_at: new Date().toISOString(),
    });
    vi.mocked(tasksApi.updateTask).mockResolvedValue({
      id: 1,
      title: "Overdue task",
      description: "",
      status: "done",
      priority: "medium",
      scope_type: "personal",
      created_at: new Date().toISOString(),
      updated_at: new Date().toISOString(),
    });

    renderHome();

    await waitFor(() => {
      expect(screen.getByTestId("home-task-item-1")).toBeTruthy();
    });

    const input = screen.getByTestId("quick-task-input") as HTMLInputElement;
    fireEvent.change(input, { target: { value: "Follow up with team" } });
    fireEvent.click(screen.getByTestId("quick-task-add-btn"));

    await waitFor(() => {
      expect(tasksApi.createTask).toHaveBeenCalledWith({
        title: "Follow up with team",
        scope_type: "personal",
        status: "todo",
        priority: "medium",
      });
    });
    expect(toastMock.success).toHaveBeenCalledWith(
      "workspace.home.task_created",
    );

    fireEvent.click(screen.getByTestId("home-task-checkbox-1"));
    await waitFor(() => {
      expect(tasksApi.updateTask).toHaveBeenCalledWith(1, { status: "done" });
    });
    expect(toastMock.success).toHaveBeenCalledWith(
      "workspace.home.task_completed",
    );
  });

  it("renders upcoming schedule and recent notes in masonry overview without bottom apps or admin console cards", async () => {
    authMock.value = {
      ...authMock.value,
      isAdmin: true,
      admin: { is_super_admin: true },
    };
    renderHome();

    await waitFor(() => {
      expect(screen.getByTestId("schedule-event-item-11")).toBeTruthy();
      expect(screen.getByTestId("recent-note-item-21")).toBeTruthy();
    });

    expect(screen.getByTestId("home-kpi-widgets-grid")).toBeTruthy();
    expect(screen.getByTestId("home-widgets-grid")).toBeTruthy();
    expect(screen.queryByTestId("section-apps")).toBeNull();
    expect(screen.queryByTestId("section-admin-console")).toBeNull();
    expect(screen.queryByTestId("workspace-app-item-urmail-ai")).toBeNull();

    expect(screen.getByTestId("schedule-event-item-11").textContent).toContain(
      "Design Sync",
    );
    expect(
      screen.getByTestId("schedule-event-item-11").getAttribute("href"),
    ).toMatch(/^\/workspace\/calendar\?event=11&date=\d{4}-\d{2}-\d{2}$/);
    expect(screen.getByTestId("recent-note-item-21").textContent).toContain(
      "Architecture Notes",
    );
    expect(screen.getByTestId("recent-note-item-21").textContent).toContain(
      "Engineering",
    );
    expect(screen.getByTestId("recent-note-item-21").getAttribute("href")).toBe(
      "/workspace/notes?space=5&note=21",
    );
  });

  it("isolates partial API failures with retry UI while keeping other sections intact", async () => {
    vi.mocked(mailboxApi.listMessages).mockRejectedValue(
      new Error("IMAP timeout"),
    );

    renderHome();

    await waitFor(
      () => {
        expect(screen.getByTestId("recent-mail-error")).toBeTruthy();
      },
      { timeout: 3000 },
    );

    expect(screen.getByTestId("home-task-item-1")).toBeTruthy();
    expect(screen.getByTestId("schedule-event-item-11")).toBeTruthy();
    expect(screen.getByTestId("recent-note-item-21")).toBeTruthy();
  });

  it("renders i18n priority badge and handles task completion error without leaving checkbox checked", async () => {
    vi.mocked(tasksApi.updateTask).mockRejectedValue(new Error("Server error"));

    renderHome();

    await waitFor(() => {
      expect(screen.getByTestId("home-task-item-1")).toBeTruthy();
    });

    expect(screen.getByTestId("home-task-item-1").textContent).toContain(
      "workspace.tasks.priority.medium",
    );

    const checkbox = screen.getByTestId(
      "home-task-checkbox-1",
    ) as HTMLButtonElement;
    expect(checkbox.getAttribute("aria-checked")).toBe("false");

    fireEvent.click(checkbox);

    await waitFor(() => {
      expect(toastMock.error).toHaveBeenCalledWith("workspace.home.load_error");
    });
    expect(checkbox.getAttribute("aria-checked")).toBe("false");
    expect(checkbox.disabled).toBe(false);
  });

  it("renders calm empty schedule state with direct new event CTA and clear disabled add button", async () => {
    vi.mocked(mailboxApi.listEvents).mockResolvedValue({ events: [] });

    renderHome();

    await waitFor(() => {
      expect(screen.getByTestId("empty-schedule-new-event-btn")).toBeTruthy();
    });

    const newEventLink = screen.getByTestId("empty-schedule-new-event-btn");
    expect(newEventLink.getAttribute("href")).toBe("/workspace/calendar?new=1");
    expect(
      screen
        .getByTestId("section-schedule")
        .innerHTML.includes("border-dashed"),
    ).toBe(false);

    const addBtn = screen.getByTestId(
      "quick-task-add-btn",
    ) as HTMLButtonElement;
    expect(addBtn.disabled).toBe(true);
    expect(addBtn.className).toContain("disabled:opacity-50");
  });
  it("hides drag handles and size toggles until the header Edit home button is used", async () => {
    renderHome();

    await waitFor(() => {
      expect(screen.getByTestId("section-recent-mail")).toBeTruthy();
    });

    // Default: no editing affordances are mounted.
    expect(screen.queryByTestId(/^widget-drag-handle-/)).toBeNull();
    expect(screen.queryByTestId(/^widget-size-toggle-/)).toBeNull();
    expect(screen.queryByTestId("home-widgets-edit-bar")).toBeNull();

    const editBtn = screen.getByTestId("customize-home-widgets-btn");
    expect(editBtn.textContent).toContain("workspace.home.edit_layout");
    fireEvent.click(editBtn);

    // Edit mode: handles and size toggles appear; header button becomes "done".
    expect(
      screen.getByTestId("widget-drag-handle-core:unread-mail"),
    ).toBeTruthy();
    expect(
      screen.getByTestId("widget-size-toggle-core:unread-mail"),
    ).toBeTruthy();
    expect(screen.getByTestId("home-widgets-edit-bar")).toBeTruthy();
    expect(screen.queryByTestId("customize-home-widgets-btn")).toBeNull();
    const doneBtn = screen.getByTestId("save-home-widgets-btn");
    expect(doneBtn.textContent).toContain("workspace.home.done_editing");

    fireEvent.click(doneBtn);

    await waitFor(() => {
      expect(screen.queryByTestId(/^widget-drag-handle-/)).toBeNull();
    });
    expect(screen.queryByTestId(/^widget-size-toggle-/)).toBeNull();
    expect(screen.queryByTestId("home-widgets-edit-bar")).toBeNull();
    expect(screen.getByTestId("customize-home-widgets-btn")).toBeTruthy();
  });
});
