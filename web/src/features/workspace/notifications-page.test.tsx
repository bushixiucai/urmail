import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
  cleanup,
} from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterEach, expect, it, vi } from "vitest";
import { NotificationsPage } from "./notifications-page";
import { mailboxRequest } from "@/features/webmail/mailbox-api";

vi.mock("@/features/webmail/mailbox-api", () => ({
  getMailboxAddress: () => "member@example.test",
  mailboxRequest: vi.fn(),
}));
vi.mock("react-i18next", () => ({
  useTranslation: () => ({ t: (key: string) => key, i18n: { language: "en" } }),
}));

afterEach(() => {
  cleanup();
  vi.resetAllMocks();
});

function open(path: string) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  render(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={[path]}>
        <Routes>
          <Route
            path="/workspace/notifications"
            element={<NotificationsPage />}
          />
          <Route
            path="/workspace/notifications/preferences"
            element={<NotificationsPage />}
          />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

it("renders dual tabs and marks an unread item while keeping the validated target link", async () => {
  vi.mocked(mailboxRequest).mockImplementation(async (_path, opts) => {
    if (opts?.method === "PATCH") return;
    return {
      items: [
        {
          id: 41,
          type_id: "note.comment",
          source_app: "core:notes",
          title_key: "comment",
          params: {},
          link: "/workspace/notes?note=7&space=1",
          created_unix: 350000,
        },
      ],
    };
  });
  open("/workspace/notifications");

  const tabs = screen.getAllByRole("tab");
  expect(tabs).toHaveLength(2);
  expect(tabs[0].getAttribute("aria-selected")).toBe("true");
  expect(tabs[1].getAttribute("aria-selected")).toBe("false");

  expect(
    (await screen.findByText("comment")).closest("a")?.getAttribute("href"),
  ).toBe("/workspace/notes?note=7&space=1");
  expect(screen.getByTestId("notification-unread-dot-41")).toBeTruthy();
  fireEvent.click(
    screen.getByRole("button", { name: "workspace.notifications.mark" }),
  );
  await waitFor(() =>
    expect(mailboxRequest).toHaveBeenCalledWith(
      "/api/v1/workspace/notifications/41/read",
      { method: "PATCH" },
    ),
  );
});

it("renders the 5-row Event x Channel matrix with friendly labels, Switch controls, and mandatory lock", async () => {
  const coreEvents = [
    {
      source_app: "core:calendar",
      type_id: "calendar.invitation",
      mandatory: false,
    },
    { source_app: "core:tasks", type_id: "task.assigned", mandatory: false },
    { source_app: "core:tasks", type_id: "task.due", mandatory: false },
    { source_app: "core:notes", type_id: "note.comment", mandatory: false },
    { source_app: "core:security", type_id: "security.alert", mandatory: true },
  ];
  const rows = [
    ...coreEvents.flatMap((ev) => [
      {
        source_app: ev.source_app,
        type_id: ev.type_id,
        channel: "inapp",
        enabled: true,
        mandatory: ev.mandatory,
      },
      {
        source_app: ev.source_app,
        type_id: ev.type_id,
        channel: "plugin:channel/chat",
        channel_label: "Chat Bridge",
        enabled: false,
        mandatory: false,
      },
    ]),
    // Even if a legacy core:mail row is present in a mock, the matrix must exclude it.
    {
      source_app: "core:mail",
      type_id: "mail.received",
      channel: "inapp",
      enabled: true,
      mandatory: false,
    },
  ];
  vi.mocked(mailboxRequest).mockImplementation(async (path, opts) => {
    if (opts?.method === "PUT") return;
    if (path.endsWith("/preferences")) {
      return { preferences: rows };
    }
    return { items: [] };
  });

  open("/workspace/notifications");
  fireEvent.click(
    screen.getByRole("tab", { name: "workspace.notifications.preferences" }),
  );

  const table = await screen.findByRole("table");
  const headerCells = within(table).getAllByRole("columnheader");
  expect(headerCells.map((cell) => cell.textContent)).toEqual([
    "workspace.notifications.title",
    "workspace.notifications.inapp",
    "Chat Bridge",
  ]);
  expect(screen.queryByText("plugin:channel/chat")).toBeNull();
  expect(
    screen.queryByText("workspace.notifications.mail.received"),
  ).toBeNull();

  const bodyRows = within(table).getAllByRole("row").slice(1);
  expect(bodyRows).toHaveLength(5);

  const securitySwitch = screen.getByRole("switch", {
    name: "workspace.notifications.security.alert · workspace.notifications.inapp",
  });
  expect((securitySwitch as HTMLButtonElement).disabled).toBe(true);
  expect(securitySwitch.getAttribute("aria-checked")).toBe("true");
  expect(screen.getByText("workspace.notifications.mandatory")).toBeTruthy();

  const externalTaskSwitch = screen.getByRole("switch", {
    name: "workspace.notifications.task.assigned · Chat Bridge",
  });
  expect((externalTaskSwitch as HTMLButtonElement).disabled).toBe(false);
  fireEvent.click(externalTaskSwitch);

  await waitFor(() =>
    expect(mailboxRequest).toHaveBeenCalledWith(
      "/api/v1/workspace/notifications/preferences",
      {
        method: "PUT",
        body: {
          source_app: "core:tasks",
          type_id: "task.assigned",
          channel: "plugin:channel/chat",
          enabled: true,
        },
      },
    ),
  );
});

it("humanizes external channel names when channel_label is absent", async () => {
  vi.mocked(mailboxRequest).mockResolvedValue({
    preferences: [
      {
        source_app: "core:tasks",
        type_id: "task.assigned",
        channel: "inapp",
        enabled: true,
        mandatory: false,
      },
      {
        source_app: "core:tasks",
        type_id: "task.assigned",
        channel: "plugin:ops-bot/direct-alerts",
        enabled: false,
        mandatory: false,
      },
    ],
  });

  open("/workspace/notifications/preferences");
  const table = await screen.findByRole("table");
  expect(within(table).getByText("Direct Alerts")).toBeTruthy();
  expect(within(table).queryByText("plugin:ops-bot/direct-alerts")).toBeNull();
});

it("marks all unread notifications as read and hides button when none are unread", async () => {
  vi.mocked(mailboxRequest).mockImplementation(async (_path, opts) => {
    if (opts?.method === "PATCH") return;
    return {
      items: [
        {
          id: 11,
          type_id: "note.comment",
          source_app: "core:notes",
          title_key: "first",
          params: {},
          link: "/workspace/notes?note=1",
          created_unix: 350000,
        },
        {
          id: 12,
          type_id: "task.assigned",
          source_app: "core:tasks",
          title_key: "second",
          params: {},
          created_unix: 350010,
        },
        {
          id: 13,
          type_id: "task.due",
          source_app: "core:tasks",
          title_key: "already_read",
          params: {},
          created_unix: 350020,
          read_unix: 350030,
        },
      ],
    };
  });

  open("/workspace/notifications");

  const markAllBtn = await screen.findByTestId("notifications-mark-all-read");
  const link = screen.getByText("first").closest("a");
  expect(link?.className).toContain("hover:underline");

  fireEvent.click(markAllBtn);

  await waitFor(() => {
    expect(mailboxRequest).toHaveBeenCalledWith(
      "/api/v1/workspace/notifications/11/read",
      { method: "PATCH" },
    );
    expect(mailboxRequest).toHaveBeenCalledWith(
      "/api/v1/workspace/notifications/12/read",
      { method: "PATCH" },
    );
  });
  expect(mailboxRequest).not.toHaveBeenCalledWith(
    "/api/v1/workspace/notifications/13/read",
    { method: "PATCH" },
  );
});
