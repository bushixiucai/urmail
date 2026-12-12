import { cleanup, render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, describe, expect, it, vi } from "vitest";
import type {
  MailboxCalendar,
  PeopleEvent,
} from "@/features/webmail/mailbox-people-api";
import { CalendarEventPreview } from "./calendar-event-preview";
import type { CalendarOccurrence } from "./calendar-utils";

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string, opts?: Record<string, unknown>) =>
      opts && Object.keys(opts).length > 0
        ? `${key}|${JSON.stringify(opts)}`
        : key,
    i18n: { language: "en", exists: () => false },
  }),
}));

function occurrence(sync?: PeopleEvent["sync"]): CalendarOccurrence {
  const event = {
    id: 7,
    version: 2,
    summary: "Board",
    starts_at: "2026-12-14T09:00:00Z",
    ends_at: "2026-12-14T10:00:00Z",
    all_day: false,
    timezone: "UTC",
    attendees: [],
    ...(sync ? { sync } : {}),
  } as unknown as PeopleEvent;
  return {
    key: "7",
    event,
    recurrenceId: "",
    isRecurring: false,
    summary: "Board",
    description: "",
    location: "",
    startsAt: event.starts_at,
    endsAt: event.ends_at,
    startMs: Date.parse(event.starts_at),
    endMs: Date.parse(event.ends_at),
    allDay: false,
    status: "confirmed",
    calendarId: 1,
    color: "#000000",
  };
}

function renderPreview(occ: CalendarOccurrence, readOnly = false) {
  const client = new QueryClient();
  return render(
    <QueryClientProvider client={client}>
      <CalendarEventPreview
        occurrence={occ}
        calendarsById={new Map<number, MailboxCalendar>()}
        readOnly={readOnly}
        onClose={vi.fn()}
        onEdit={vi.fn()}
        onDelete={vi.fn()}
      />
    </QueryClientProvider>,
  );
}

afterEach(() => cleanup());

describe("CalendarEventPreview · locked items", () => {
  it("an editable event shows edit and delete", () => {
    renderPreview(occurrence({ class: "personal" }));
    expect(screen.getByTestId("btn-preview-edit")).toBeTruthy();
    expect(screen.getByTestId("btn-preview-delete")).toBeTruthy();
    expect(screen.queryByTestId("calendar-preview-readonly")).toBeNull();
  });

  it("a locked event is read-only and explains the stable lock reason", () => {
    renderPreview(occurrence({ class: "foreign", lock_reason: "DELEGATED" }));
    expect(screen.queryByTestId("btn-preview-edit")).toBeNull();
    expect(screen.queryByTestId("btn-preview-delete")).toBeNull();
    const hint = screen.getByTestId("calendar-preview-readonly");
    expect(hint.textContent).toContain("workspace.sync.locked_hint");
    expect(hint.textContent).toContain("workspace.sync.lock.DELEGATED");
  });

  it("unknown lock reasons never leak the raw code", () => {
    renderPreview(occurrence({ lock_reason: "SOMETHING_NEW" }));
    const hint = screen.getByTestId("calendar-preview-readonly");
    expect(hint.textContent).toContain("workspace.sync.lock.unknown");
    expect(hint.textContent).not.toContain("SOMETHING_NEW");
  });

  it("a read-only mirror keeps the generic read-only message", () => {
    renderPreview(occurrence(), true);
    expect(screen.getByTestId("calendar-preview-readonly").textContent).toBe(
      "workspace.dav.read_only",
    );
  });
});
