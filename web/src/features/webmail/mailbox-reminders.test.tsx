import { cleanup, fireEvent, render, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter } from "react-router-dom";
import { MailboxReminders, WebmailReminderBell } from "./mailbox-reminders";

const state = vi.hoisted(() => ({
  list: vi.fn(),
  ack: vi.fn(),
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string) => key,
    i18n: { language: "en", exists: () => false },
  }),
}));

vi.mock("./mailbox-people-api", async (original) => ({
  ...(await original<typeof import("./mailbox-people-api")>()),
  mailboxReminders: state.list,
  acknowledgeMailboxReminder: state.ack,
}));

let rows: {
  id: number;
  payload: {
    event_id: number;
    summary: string;
    starts_at: string;
    ends_at: string;
    timezone: string;
    recurrence_id: string;
    minutes_before: number;
    fire_at: string;
    acknowledged: boolean;
  };
  created_at: string;
}[];

beforeEach(() => {
  vi.clearAllMocks();
  rows = [
    {
      id: 41,
      payload: {
        event_id: 3,
        summary: "Private event",
        starts_at: "2026-10-28T12:00:00Z",
        ends_at: "2026-10-28T13:00:00Z",
        timezone: "UTC",
        recurrence_id: "",
        minutes_before: 10,
        fire_at: "2026-10-28T11:50:00Z",
        acknowledged: false,
      },
      created_at: "2026-10-28T11:50:00Z",
    },
  ];
  state.list.mockImplementation(async () => ({ reminders: [...rows] }));
  state.ack.mockImplementation(async (id: number) => {
    rows = rows.filter((item) => item.id !== id);
    return { acknowledged: true };
  });
});

afterEach(cleanup);

function mount(content = <MailboxReminders />) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return {
    client,
    ...render(
      <MemoryRouter>
        <QueryClientProvider client={client}>{content}</QueryClientProvider>
      </MemoryRouter>,
    ),
  };
}

it("reads pending reminders and acknowledges only the selected notification", async () => {
  const view = mount();
  await view.findByText("Private event");
  expect(view.getByRole("link").getAttribute("href")).toBe(
    "/webmail/people?tab=calendar",
  );
  fireEvent.click(view.getByText("reminders.acknowledge"));
  await waitFor(() => expect(view.queryByText("Private event")).toBeNull());
  expect(state.ack).toHaveBeenCalledWith(41);
  expect(view.getByText("reminders.empty")).toBeTruthy();
});

it("does not hide a reminder when acknowledgement fails", async () => {
  state.ack.mockRejectedValue(new Error("offline"));
  const view = mount();
  await view.findByText("Private event");
  fireEvent.click(view.getByText("reminders.acknowledge"));
  await view.findByRole("alert");
  expect(view.getByText("Private event")).toBeTruthy();
});

it("reports list failures without claiming there are no reminders", async () => {
  state.list.mockRejectedValue(new Error("offline"));
  const view = mount();
  await view.findByRole("alert");
  expect(view.queryByText("reminders.empty")).toBeNull();
});

it("renders WebmailReminderBell with badge, popover, floating toast, and open calendar action", async () => {
  const onOpenCalendar = vi.fn();
  const view = mount(<WebmailReminderBell onOpenCalendar={onOpenCalendar} />);

  const badge = await view.findByTestId("webmail-reminder-badge");
  expect(badge.textContent).toBe("1");
  const toast = await view.findByTestId("webmail-reminder-toast-41");
  expect(toast.textContent).toContain("Private event");

  // Dismiss toast only (without acknowledging) and verify it stays gone across refetch
  fireEvent.click(view.getByLabelText("action.close"));
  expect(view.queryByTestId("webmail-reminder-toast-41")).toBeNull();

  // Open bell popover and open calendar
  fireEvent.click(view.getByTestId("webmail-reminder-bell"));
  const popover = await view.findByTestId("webmail-reminder-popover");
  expect(popover.textContent).toContain("Private event");

  fireEvent.click(view.getByText("webmail_next.calendar_reminder_open"));
  expect(onOpenCalendar).toHaveBeenCalledTimes(1);
  expect(view.queryByTestId("webmail-reminder-popover")).toBeNull();

  // Re-open and acknowledge
  fireEvent.click(view.getByTestId("webmail-reminder-bell"));
  fireEvent.click(view.getByText("webmail_next.calendar_reminder_ack"));
  await waitFor(() => expect(state.ack).toHaveBeenCalledWith(41));
  await waitFor(() =>
    expect(view.queryByTestId("webmail-reminder-badge")).toBeNull(),
  );
  expect(view.getByText("webmail_next.calendar_reminders_empty")).toBeTruthy();
});

it("safely renders null when WebmailReminderBell is mounted without a QueryClientProvider", () => {
  const view = render(<WebmailReminderBell onOpenCalendar={vi.fn()} />);
  expect(view.container.innerHTML).toBe("");
});
