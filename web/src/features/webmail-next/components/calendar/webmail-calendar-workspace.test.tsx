import { cleanup, fireEvent, render, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ApiRequestError } from "@/lib/api/client";
import type {
  MailboxCalendar,
  PeopleEvent,
} from "@/features/webmail/mailbox-people-api";
import { WebmailCalendarWorkspace } from "./webmail-calendar-workspace";

if (typeof globalThis.PointerEvent === "undefined") {
  globalThis.PointerEvent = MouseEvent as unknown as typeof PointerEvent;
}

const mocks = vi.hoisted(() => ({
  peopleCalendars: vi.fn(),
  createPeopleCalendar: vi.fn(),
  updatePeopleCalendar: vi.fn(),
  deletePeopleCalendar: vi.fn(),
  peopleEvents: vi.fn(),
  savePeopleEvent: vi.fn(),
  deletePeopleEvent: vi.fn(),
  sendPeopleEventInvitations: vi.fn(),
  downloadPeopleFile: vi.fn(),
  previewPeopleImport: vi.fn(),
  commitPeopleImport: vi.fn(),
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string, opts?: Record<string, unknown>) =>
      opts && "count" in opts ? `${key}:${opts.count}` : key,
    i18n: { language: "en", exists: () => false },
  }),
}));

vi.mock("@/features/webmail/mailbox-people-api", async (original) => ({
  ...(await original<typeof import("@/features/webmail/mailbox-people-api")>()),
  peopleCalendars: mocks.peopleCalendars,
  createPeopleCalendar: mocks.createPeopleCalendar,
  updatePeopleCalendar: mocks.updatePeopleCalendar,
  deletePeopleCalendar: mocks.deletePeopleCalendar,
  peopleEvents: mocks.peopleEvents,
  savePeopleEvent: mocks.savePeopleEvent,
  deletePeopleEvent: mocks.deletePeopleEvent,
  sendPeopleEventInvitations: mocks.sendPeopleEventInvitations,
  downloadPeopleFile: mocks.downloadPeopleFile,
  previewPeopleImport: mocks.previewPeopleImport,
  commitPeopleImport: mocks.commitPeopleImport,
}));

vi.mock("@/features/webmail/mailbox-api", async (original) => ({
  ...(await original<typeof import("@/features/webmail/mailbox-api")>()),
  searchCorporateContacts: vi.fn().mockResolvedValue({ contacts: [] }),
}));

let sampleCalendars: MailboxCalendar[];
let sampleEvents: PeopleEvent[];

function makeTodayAt(hour: number, minute = 0, dayOffset = 0): string {
  const now = new Date();
  const d = new Date(
    now.getFullYear(),
    now.getMonth(),
    now.getDate() + dayOffset,
    hour,
    minute,
    0,
    0,
  );
  return d.toISOString();
}

beforeEach(() => {
  vi.clearAllMocks();
  sampleCalendars = [
    {
      id: 1,
      name: "Work",
      timezone: "UTC",
      color: "#C4704F",
      version: 1,
      is_default: true,
    },
    {
      id: 2,
      name: "Personal",
      timezone: "UTC",
      color: "#2563EB",
      version: 1,
      is_default: false,
    },
  ];
  sampleEvents = [
    {
      id: 101,
      calendar_id: 1,
      version: 3,
      uid: "standup@urmail",
      summary: "Daily Standup",
      description: "Sync",
      location: "Room A",
      starts_at: makeTodayAt(9, 0),
      ends_at: makeTodayAt(10, 0),
      all_day: false,
      timezone: "UTC",
      rrule: "FREQ=DAILY;COUNT=5",
      status: "confirmed",
      reminders: [15],
      occurrences: [makeTodayAt(9, 0)],
      instances: [
        {
          recurrence_id: makeTodayAt(9, 0),
          summary: "Daily Standup",
          description: "Sync",
          location: "Room A",
          starts_at: makeTodayAt(9, 0),
          ends_at: makeTodayAt(10, 0),
          all_day: false,
          status: "confirmed",
        },
      ],
      attendees: [{ email: "alice@example.test", partstat: "accepted" }],
      recurrence_overrides: [],
    },
    {
      id: 102,
      calendar_id: 2,
      version: 1,
      uid: "lunch@urmail",
      summary: "Team Lunch",
      description: "",
      location: "Bistro",
      starts_at: makeTodayAt(12, 0),
      ends_at: makeTodayAt(13, 0),
      all_day: false,
      timezone: "UTC",
      rrule: "",
      status: "confirmed",
      reminders: [],
      occurrences: [],
      instances: [],
      attendees: [],
      recurrence_overrides: [],
    },
  ];

  mocks.peopleCalendars.mockImplementation(async () => ({
    calendars: [...sampleCalendars],
  }));
  mocks.createPeopleCalendar.mockImplementation(async (draft) => ({
    id: 3,
    name: draft.name,
    timezone: draft.timezone || "UTC",
    color: draft.color || "#15803D",
    version: 1,
    is_default: false,
  }));
  mocks.updatePeopleCalendar.mockResolvedValue({ ...sampleCalendars[0] });
  mocks.deletePeopleCalendar.mockResolvedValue({ deleted: true });
  mocks.peopleEvents.mockImplementation(async () => ({
    events: [...sampleEvents],
    next_cursor: 0,
  }));
  mocks.savePeopleEvent.mockImplementation(async (draft, existing) => ({
    id: existing?.id ?? 200,
    version: (existing?.version ?? 0) + 1,
    uid: existing?.uid ?? "new@urmail",
    ...draft,
    occurrences: [],
    instances: [],
    attendees: (draft.attendees ?? []).map((email: string) => ({
      email,
      partstat: "needs-action",
    })),
    recurrence_overrides: [],
  }));
  mocks.deletePeopleEvent.mockResolvedValue({ deleted: true });
  mocks.sendPeopleEventInvitations.mockResolvedValue({
    queued: 1,
    version: 1,
  });
  mocks.downloadPeopleFile.mockResolvedValue(undefined);
  mocks.previewPeopleImport.mockResolvedValue({
    digest: "abc",
    valid: 1,
    added: 0,
    skipped: 0,
    errors: [],
    names: ["Imported Event"],
    committed: false,
  });
  mocks.commitPeopleImport.mockResolvedValue({
    digest: "abc",
    valid: 1,
    added: 1,
    skipped: 0,
    errors: [],
    committed: true,
  });
});

afterEach(cleanup);

function mount(initialView?: "month" | "week" | "day" | "agenda") {
  const onBackToMail = vi.fn();
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  const view = render(
    <QueryClientProvider client={client}>
      <WebmailCalendarWorkspace
        onBackToMail={onBackToMail}
        initialView={initialView}
      />
    </QueryClientProvider>,
  );
  return { ...view, onBackToMail, client };
}

describe("WebmailCalendarWorkspace", () => {
  it("switches across Month, Week, Day, and Agenda views and returns to mail", async () => {
    const view = mount();
    await view.findByTestId("calendar-month-view");
    await view.findByText("Daily Standup");

    fireEvent.click(view.getByTestId("calendar-view-tab-week"));
    expect(view.getByTestId("calendar-week-view")).toBeTruthy();

    fireEvent.click(view.getByTestId("calendar-view-tab-day"));
    expect(view.getByTestId("calendar-day-view")).toBeTruthy();

    fireEvent.click(view.getByTestId("calendar-view-tab-agenda"));
    expect(view.getByTestId("calendar-agenda-view")).toBeTruthy();
    await view.findByText("Team Lunch");

    fireEvent.click(view.getByTestId("btn-calendar-back-to-mail"));
    expect(view.onBackToMail).toHaveBeenCalledTimes(1);
  });

  it("toggles calendar visibility and guards deleting the last calendar", async () => {
    const view = mount("agenda");
    await view.findByText("Team Lunch");

    // Uncheck Personal calendar -> Team Lunch disappears
    const personalCheckbox = view.getByLabelText("Personal");
    fireEvent.click(personalCheckbox);
    await waitFor(() => expect(view.queryByText("Team Lunch")).toBeNull());
    expect(view.getByText("Daily Standup")).toBeTruthy();

    // When only 1 calendar exists, delete button is disabled
    cleanup();
    sampleCalendars = [sampleCalendars[0]];
    const single = mount("month");
    await single.findByTestId("sidebar-calendar-1");
    const deleteBtn = single.getByLabelText("webmail_next.calendar_delete");
    expect(deleteBtn).toHaveProperty("disabled", true);
  });

  it("shows +N more popover in Month view when more than 3 events share a day", async () => {
    const now = new Date();
    const todayKey = `${now.getFullYear()}-${String(now.getMonth() + 1).padStart(2, "0")}-${String(now.getDate()).padStart(2, "0")}`;
    sampleEvents = [1, 2, 3, 4, 5].map((n) => ({
      id: 300 + n,
      calendar_id: 1,
      version: 1,
      uid: `e-${n}`,
      summary: `Burst Event ${n}`,
      description: "",
      location: "",
      starts_at: makeTodayAt(8 + n, 0),
      ends_at: makeTodayAt(9 + n, 0),
      all_day: false,
      timezone: "UTC",
      rrule: "",
      status: "confirmed",
      occurrences: [],
      instances: [],
      attendees: [],
      recurrence_overrides: [],
    }));

    const view = mount("month");
    const moreBtn = await view.findByTestId(`month-more-${todayKey}`);
    expect(moreBtn.textContent).toBe("webmail_next.calendar_more_events:2");

    fireEvent.click(moreBtn);
    const popover = await view.findByTestId(`month-more-popover-${todayKey}`);
    expect(popover.textContent).toContain("Burst Event 5");
  });

  it("prompts single occurrence vs series on recurring event edit and drag reschedule", async () => {
    const view = mount("month");
    const standupChip = await view.findByTestId("month-event-101");

    // Click recurring event -> opens preview popover -> click Edit -> prompts single vs following vs series
    fireEvent.click(standupChip);
    await view.findByTestId("calendar-event-preview");
    fireEvent.click(view.getByTestId("btn-preview-edit"));
    await view.findByTestId("calendar-recurrence-prompt");
    fireEvent.click(view.getByTestId("btn-recurrence-single"));
    await view.findByTestId("calendar-event-modal");
    expect(view.getByText("people.edit_occurrence")).toBeTruthy();
    fireEvent.click(view.getByText("action.cancel"));

    // Drag recurring event to tomorrow -> prompts single vs series -> single saves with recurrence_id & rrule intact
    const tomorrow = new Date();
    tomorrow.setDate(tomorrow.getDate() + 1);
    const targetKey = `${tomorrow.getFullYear()}-${String(tomorrow.getMonth() + 1).padStart(2, "0")}-${String(tomorrow.getDate()).padStart(2, "0")}`;
    const targetCell = view.getByTestId(`month-day-${targetKey}`);

    fireEvent.dragStart(standupChip);
    fireEvent.dragOver(targetCell);
    fireEvent.drop(targetCell);

    await view.findByTestId("calendar-recurrence-prompt");
    fireEvent.click(view.getByTestId("btn-recurrence-single"));

    await waitFor(() => expect(mocks.savePeopleEvent).toHaveBeenCalledTimes(1));
    const [draft] = mocks.savePeopleEvent.mock.calls[0];
    expect(draft.recurrence_id).toBe(makeTodayAt(9, 0));
    expect(draft.rrule).toBe("FREQ=DAILY;COUNT=5");
  });

  it("supports week/day edge resize with 15m snap", async () => {
    const view = mount("day");
    const handle = await view.findByTestId("event-resize-handle-102");

    fireEvent.pointerDown(handle, { button: 0, clientY: 576 });
    fireEvent.pointerMove(window, { clientY: 600 }); // +24px = +30m (since TOTAL_HEIGHT=1152 -> 48px/hr)
    fireEvent.pointerUp(window);

    await waitFor(() => expect(mocks.savePeopleEvent).toHaveBeenCalledTimes(1));
    const [draft] = mocks.savePeopleEvent.mock.calls[0];
    const startMs = Date.parse(draft.starts_at);
    const endMs = Date.parse(draft.ends_at);
    expect(Math.round((endMs - startMs) / 60000)).toBe(90);
  });

  it("creates event with full RRULE BYDAY, reminder presets, attendees, and Save & Send Invitations", async () => {
    const view = mount("month");
    await view.findByTestId("calendar-month-view");

    fireEvent.click(view.getByTestId("btn-calendar-new-event"));
    await view.findByTestId("calendar-event-modal");

    // DST prompt is hidden initially
    expect(view.queryByTestId("dst-disambiguation-field")).toBeNull();

    fireEvent.change(
      view.getByLabelText("webmail_next.calendar_event_summary"),
      { target: { value: "Weekly Design Review" } },
    );

    // Select Weekly + MO, WE, FR
    fireEvent.change(view.getByLabelText("people.repeat"), {
      target: { value: "WEEKLY" },
    });
    fireEvent.click(view.getByTestId("rrule-weekday-MO"));
    fireEvent.click(view.getByTestId("rrule-weekday-WE"));
    fireEvent.click(view.getByTestId("rrule-weekday-FR"));

    // Reminder preset: 15 min
    fireEvent.click(view.getByText("webmail_next.calendar_reminder_15"));

    // Attendee via WebmailRecipientChips
    const attendeeInput = view.getByTestId("calendar-attendees-input");
    fireEvent.change(attendeeInput, { target: { value: "bob@example.test" } });
    fireEvent.keyDown(attendeeInput, { key: "Enter" });

    fireEvent.click(view.getByText("webmail_next.calendar_save_send"));

    await waitFor(() => expect(mocks.savePeopleEvent).toHaveBeenCalledTimes(1));
    expect(mocks.savePeopleEvent.mock.calls[0][0].rrule).toBe(
      "FREQ=WEEKLY;BYDAY=MO,WE,FR",
    );
    expect(mocks.savePeopleEvent.mock.calls[0][0].reminders).toEqual([15]);
    expect(mocks.savePeopleEvent.mock.calls[0][0].attendees).toEqual([
      "bob@example.test",
    ]);
    await waitFor(() =>
      expect(mocks.sendPeopleEventInvitations).toHaveBeenCalledWith(200, 1),
    );
  });

  it("reveals DST disambiguation only when backend returns ambiguous DST error", async () => {
    mocks.savePeopleEvent.mockRejectedValueOnce(
      new ApiRequestError(409, {
        error: { code: "CALENDAR_DST_AMBIGUOUS", message: "DST ambiguous" },
      }),
    );

    const view = mount("month");
    await view.findByTestId("calendar-month-view");

    fireEvent.click(view.getByTestId("btn-calendar-new-event"));
    fireEvent.change(
      view.getByLabelText("webmail_next.calendar_event_summary"),
      { target: { value: "Fall Back Meeting" } },
    );
    fireEvent.click(view.getByText("action.save"));

    await view.findByTestId("dst-disambiguation-field");
  });

  it("exports calendar .ics and opens import modal", async () => {
    const view = mount("month");
    await view.findByTestId("calendar-month-view");

    fireEvent.click(view.getByText("webmail_next.calendar_export_ics"));
    await waitFor(() =>
      expect(mocks.downloadPeopleFile).toHaveBeenCalledTimes(1),
    );
    expect(mocks.downloadPeopleFile.mock.calls[0][0]).toContain(
      "/calendars/export.ics",
    );

    fireEvent.click(view.getByText("webmail_next.calendar_import_btn"));
    await view.findByTestId("calendar-import-modal");
  });

  it("preserves unsaved event modal edits when calendars refetch in the background", async () => {
    const view = mount("month");
    await view.findByTestId("calendar-month-view");

    fireEvent.click(view.getByTestId("btn-calendar-new-event"));
    const titleInput = (await view.findByLabelText(
      "webmail_next.calendar_event_summary",
    )) as HTMLInputElement;
    fireEvent.change(titleInput, { target: { value: "Draft Title Kept" } });

    await view.client.invalidateQueries({ queryKey: ["people-calendars"] });
    await waitFor(() => expect(mocks.peopleCalendars).toHaveBeenCalledTimes(2));

    expect(titleInput.value).toBe("Draft Title Kept");
  });

  it("retries Save & Send Invitations using PUT with saved version when invitation send fails", async () => {
    mocks.sendPeopleEventInvitations
      .mockRejectedValueOnce(new Error("smtp down"))
      .mockResolvedValueOnce({ queued: 1, version: 2 });

    const view = mount("month");
    await view.findByTestId("calendar-month-view");

    fireEvent.click(view.getByTestId("btn-calendar-new-event"));
    await view.findByTestId("calendar-event-modal");

    fireEvent.change(
      view.getByLabelText("webmail_next.calendar_event_summary"),
      { target: { value: "Invite Retry Meeting" } },
    );
    const attendeeInput = view.getByTestId("calendar-attendees-input");
    fireEvent.change(attendeeInput, { target: { value: "bob@example.test" } });
    fireEvent.keyDown(attendeeInput, { key: "Enter" });

    fireEvent.click(view.getByText("webmail_next.calendar_save_send"));

    await waitFor(() =>
      expect(mocks.sendPeopleEventInvitations).toHaveBeenCalledTimes(1),
    );
    await view.findByRole("alert");
    expect(view.getByTestId("calendar-event-modal")).toBeTruthy();

    fireEvent.click(view.getByText("webmail_next.calendar_save_send"));

    await waitFor(() => expect(mocks.savePeopleEvent).toHaveBeenCalledTimes(2));
    expect(mocks.savePeopleEvent.mock.calls[1][1]).toMatchObject({
      id: 200,
      version: 1,
    });
    await waitFor(() =>
      expect(mocks.sendPeopleEventInvitations).toHaveBeenCalledWith(200, 2),
    );
  });

  it("displays an error alert inside the Delete Calendar confirmation dialog when deletion fails", async () => {
    mocks.deletePeopleCalendar.mockRejectedValueOnce(
      new ApiRequestError(409, {
        error: { code: "CALENDAR_UNAVAILABLE", message: "Delete failed" },
      }),
    );

    const view = mount("month");
    const personalRow = await view.findByTestId("sidebar-calendar-2");
    const deleteBtn = personalRow.querySelector(
      'button[aria-label="webmail_next.calendar_delete"]',
    ) as HTMLButtonElement;
    fireEvent.click(deleteBtn);

    fireEvent.click(await view.findByText("action.delete"));

    await waitFor(() =>
      expect(mocks.deletePeopleCalendar).toHaveBeenCalledWith(2),
    );
    await view.findByRole("alert");
  });

  it("handles pointercancel in Day view and unsupported timezone in Agenda view safely", async () => {
    sampleEvents = [
      {
        ...sampleEvents[1],
        timezone: "Invalid/Bogus_Zone",
      },
    ];
    const view = mount("day");
    const handle = await view.findByTestId("event-resize-handle-102");

    fireEvent.pointerDown(handle, { button: 0, clientY: 576 });
    fireEvent.pointerMove(window, { clientY: 600 });
    fireEvent.pointerCancel(window);

    await waitFor(() => expect(mocks.savePeopleEvent).toHaveBeenCalledTimes(1));

    fireEvent.click(view.getByTestId("calendar-view-tab-agenda"));
    await view.findByText("Team Lunch");
  });

  it("opens preview popover with meeting URL on single-click, supports Agenda ConfirmDialog delete with deleted toast", async () => {
    sampleEvents = [
      {
        ...sampleEvents[1],
        location: "https://meet.example.test/room-42",
      },
    ];
    const view = mount("agenda");
    await view.findByText("Team Lunch");

    // Click event row -> opens preview popover with clickable meeting URL
    fireEvent.click(view.getByText("Team Lunch"));
    const preview = await view.findByTestId("calendar-event-preview");
    expect(preview.textContent).toContain("https://meet.example.test/room-42");
    fireEvent.click(view.getByTestId("btn-preview-delete"));

    // ConfirmDialog opens instead of instant delete
    expect(mocks.deletePeopleEvent).not.toHaveBeenCalled();
    fireEvent.click(await view.findByText("action.delete"));

    await waitFor(() =>
      expect(mocks.deletePeopleEvent).toHaveBeenCalledTimes(1),
    );
    await view.findByText("webmail_next.calendar_deleted");
  });

  it("edits all-day events with inclusive end date, preserves end date on toggle, and auto-shifts end time", async () => {
    const now = new Date();
    const fmtYmd = (d: Date) =>
      `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`;
    const todayYmd = fmtYmd(now);
    const tomorrowYmd = fmtYmd(
      new Date(now.getFullYear(), now.getMonth(), now.getDate() + 1),
    );
    sampleEvents = [
      {
        ...sampleEvents[1],
        id: 105,
        summary: "All Day Conf",
        starts_at: `${todayYmd}T00:00:00.000Z`,
        ends_at: `${tomorrowYmd}T00:00:00.000Z`,
        all_day: true,
        timezone: "UTC",
      },
    ];
    const view = mount("agenda");
    await view.findByText("All Day Conf");

    // Open edit via preview
    fireEvent.click(view.getByText("All Day Conf"));
    await view.findByTestId("calendar-event-preview");
    fireEvent.click(view.getByTestId("btn-preview-edit"));
    await view.findByTestId("calendar-event-modal");

    const startInput = view.getByLabelText("people.starts") as HTMLInputElement;
    const endInput = view.getByLabelText("people.ends") as HTMLInputElement;
    expect(startInput.value).toBe(todayYmd);
    expect(endInput.value).toBe(todayYmd);

    // Toggle All-Day OFF -> preserves inclusive end date (todayYmdT10:00, not +1 day)
    const allDayCheckbox = view.getByLabelText("people.all_day");
    fireEvent.click(allDayCheckbox);
    expect(startInput.value).toBe(`${todayYmd}T09:00`);
    expect(endInput.value).toBe(`${todayYmd}T10:00`);

    // Auto-shift end time when moving start past end
    fireEvent.change(startInput, { target: { value: `${todayYmd}T11:30` } });
    expect(endInput.value).toBe(`${todayYmd}T12:30`);

    // Toggle back ON and save -> sends exclusive +1 day to API
    fireEvent.click(allDayCheckbox);
    expect(endInput.value).toBe(todayYmd);
    fireEvent.click(view.getByText("action.save"));

    await waitFor(() => expect(mocks.savePeopleEvent).toHaveBeenCalledTimes(1));
    expect(mocks.savePeopleEvent.mock.calls[0][0].starts_at).toBe(
      `${todayYmd}T00:00:00.000Z`,
    );
    expect(mocks.savePeopleEvent.mock.calls[0][0].ends_at).toBe(
      `${tomorrowYmd}T00:00:00.000Z`,
    );
  });

  it("supports custom reminders, week-start preference, keyboard shortcuts, and CalDAV card", async () => {
    window.localStorage.removeItem("urmail.calendar.week_starts_on");
    const view = mount("month");
    await view.findByTestId("calendar-caldav-card");

    // Week start toggle persists to localStorage
    fireEvent.click(view.getByTestId("btn-week-start-sunday"));
    expect(window.localStorage.getItem("urmail.calendar.week_starts_on")).toBe(
      "sunday",
    );

    // Keyboard shortcuts: w -> week, a -> agenda, c -> create modal
    fireEvent.keyDown(window, { key: "w" });
    expect(view.getByTestId("calendar-week-view")).toBeTruthy();

    fireEvent.keyDown(window, { key: "a" });
    expect(view.getByTestId("calendar-agenda-view")).toBeTruthy();

    fireEvent.keyDown(window, { key: "c" });
    await view.findByTestId("calendar-event-modal");

    // Custom reminder input
    fireEvent.change(
      view.getByLabelText("webmail_next.calendar_event_summary"),
      { target: { value: "Custom Reminder Event" } },
    );
    fireEvent.change(view.getByTestId("input-custom-reminder"), {
      target: { value: "45" },
    });
    fireEvent.click(view.getByTestId("btn-add-custom-reminder"));
    fireEvent.click(view.getByText("action.save"));

    await waitFor(() => expect(mocks.savePeopleEvent).toHaveBeenCalledTimes(1));
    expect(mocks.savePeopleEvent.mock.calls[0][0].reminders).toEqual([45]);
  });
});
