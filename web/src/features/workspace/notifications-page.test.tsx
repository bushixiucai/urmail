import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  fireEvent,
  render,
  screen,
  waitFor,
  cleanup,
} from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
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
        <NotificationsPage />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

it("marks an unread item and keeps the validated target link", async () => {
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
  expect(
    (await screen.findByText("comment")).closest("a")?.getAttribute("href"),
  ).toBe("/workspace/notes?note=7&space=1");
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

it("locks mandatory in-app security alerts and permits explicit external opt-in", async () => {
  const rows = [
    {
      source_app: "core:security",
      type_id: "security.alert",
      channel: "inapp",
      enabled: true,
      mandatory: true,
    },
    {
      source_app: "core:mail",
      type_id: "mail.received",
      channel: "plugin:channel/chat",
      enabled: false,
      mandatory: false,
    },
  ];
  vi.mocked(mailboxRequest).mockImplementation(async () => ({
    preferences: rows,
  }));
  open("/workspace/notifications/preferences");
  const boxes = await screen.findAllByRole("checkbox");
  expect((boxes[0] as HTMLInputElement).disabled).toBe(true);
  fireEvent.click(boxes[1]);
  await waitFor(() =>
    expect(mailboxRequest).toHaveBeenCalledWith(
      "/api/v1/workspace/notifications/preferences",
      { method: "PUT", body: { ...rows[1], enabled: true } },
    ),
  );
});
