import { describe, expect, it } from "vitest";
import { render, screen } from "@testing-library/react";
import {
  CalendarAppDataProvider,
  ContactsAppDataProvider,
  MailAppDataProvider,
  NotesAppDataProvider,
  TasksAppDataProvider,
  useActiveMessage,
  useActiveTask,
  useAddressBooks,
  useCalendarEvents,
  useCalendars,
  useComposeDraft,
  useContactDetail,
  useMailboxes,
  useMessageList,
  useNoteEditor,
  useNotesList,
  useTaskLists,
} from "./apps";

function MailConsumer() {
  const mailboxes = useMailboxes();
  const list = useMessageList();
  const active = useActiveMessage();
  const compose = useComposeDraft();
  return (
    <div>
      <span data-testid="mail-folder">{mailboxes.activeFolder}</span>
      <span data-testid="mail-count">{list.messages.length}</span>
      <span data-testid="mail-active">{active.message?.subject ?? "none"}</span>
      <span data-testid="mail-compose">
        {compose.draft?.subject ?? "closed"}
      </span>
    </div>
  );
}

function CalendarConsumer() {
  const cals = useCalendars();
  const events = useCalendarEvents();
  return (
    <div>
      <span data-testid="cal-count">{cals.calendars.length}</span>
      <span data-testid="cal-events">{events.events.length}</span>
    </div>
  );
}

function ContactsConsumer() {
  const books = useAddressBooks();
  const detail = useContactDetail();
  return (
    <div>
      <span data-testid="books-count">{books.addressBooks.length}</span>
      <span data-testid="contact-name">
        {detail.contact?.display_name ?? "none"}
      </span>
    </div>
  );
}

function TasksConsumer() {
  const lists = useTaskLists();
  const active = useActiveTask();
  return (
    <div>
      <span data-testid="tasks-count">{lists.tasks.length}</span>
      <span data-testid="task-active">{active.task?.title ?? "none"}</span>
    </div>
  );
}

function NotesConsumer() {
  const list = useNotesList();
  const editor = useNoteEditor();
  return (
    <div>
      <span data-testid="notes-count">{list.notes.length}</span>
      <span data-testid="note-title">{editor.title || "empty"}</span>
    </div>
  );
}

describe("@urmail/sdk/apps data hooks", () => {
  it("returns safe defaults outside providers", () => {
    render(
      <>
        <MailConsumer />
        <CalendarConsumer />
        <ContactsConsumer />
        <TasksConsumer />
        <NotesConsumer />
      </>,
    );

    expect(screen.getByTestId("mail-folder").textContent).toBe("INBOX");
    expect(screen.getByTestId("mail-count").textContent).toBe("0");
    expect(screen.getByTestId("mail-active").textContent).toBe("none");
    expect(screen.getByTestId("mail-compose").textContent).toBe("closed");
    expect(screen.getByTestId("cal-count").textContent).toBe("0");
    expect(screen.getByTestId("cal-events").textContent).toBe("0");
    expect(screen.getByTestId("books-count").textContent).toBe("0");
    expect(screen.getByTestId("contact-name").textContent).toBe("none");
    expect(screen.getByTestId("tasks-count").textContent).toBe("0");
    expect(screen.getByTestId("task-active").textContent).toBe("none");
    expect(screen.getByTestId("notes-count").textContent).toBe("0");
    expect(screen.getByTestId("note-title").textContent).toBe("empty");
  });

  it("exposes live app data through providers", () => {
    render(
      <>
        <MailAppDataProvider
          mailboxes={{
            folders: [{ name: "Sent", name_enc: "Sent" }],
            activeFolder: "Sent",
            isLoading: false,
          }}
          messageList={{
            messages: [
              {
                uid: 10,
                subject: "Hello",
                sender: "Alice",
                senderEmail: "alice@example.com",
                isUnread: true,
                isStarred: false,
                hasAttachments: false,
              },
            ],
            query: { folder: "Sent" },
            selectedUids: [10],
            isLoading: false,
          }}
          activeMessage={{
            message: {
              uid: 10,
              folder: "Sent",
              subject: "Hello",
            },
            isLoading: false,
          }}
          composeDraft={{
            draft: {
              isOpen: true,
              to: ["bob@example.com"],
              cc: [],
              bcc: [],
              subject: "Draft Subj",
              text: "Hi",
              html: "",
              isPlainText: true,
              attachments: [],
            },
          }}
        >
          <MailConsumer />
        </MailAppDataProvider>

        <CalendarAppDataProvider
          calendars={{
            calendars: [{ id: "1", name: "Work" }],
            activeCalendarId: "1",
            isLoading: false,
          }}
          events={{
            events: [
              {
                uid: "ev-1",
                summary: "Standup",
                start: "2026-12-09T09:00:00Z",
                end: "2026-12-09T09:30:00Z",
              },
            ],
            selectedEvent: null,
            isLoading: false,
          }}
        >
          <CalendarConsumer />
        </CalendarAppDataProvider>

        <ContactsAppDataProvider
          addressBooks={{
            addressBooks: [{ id: "org", name: "Org" }],
            activeAddressBookId: "org",
            isLoading: false,
          }}
          contactDetail={{
            contact: {
              id: 1,
              display_name: "Alice Smith",
              emails: ["alice@example.com"],
            },
            isLoading: false,
          }}
        >
          <ContactsConsumer />
        </ContactsAppDataProvider>

        <TasksAppDataProvider
          taskLists={{
            tasks: [
              {
                id: 5,
                title: "Ship M2",
                status: "in_progress",
                priority: "high",
              },
            ],
            isLoading: false,
          }}
          activeTask={{
            task: {
              id: 5,
              title: "Ship M2",
              status: "in_progress",
              priority: "high",
            },
            isLoading: false,
          }}
        >
          <TasksConsumer />
        </TasksAppDataProvider>

        <NotesAppDataProvider
          notesList={{
            spaces: [{ id: 1, name: "Team", visibility: "team" }],
            notes: [
              {
                id: 7,
                space_id: 1,
                title: "Spec",
                content_md: "# Spec",
                version: 1,
              },
            ],
            activeSpaceId: 1,
            isLoading: false,
          }}
          noteEditor={{
            note: {
              id: 7,
              space_id: 1,
              title: "Spec",
              content_md: "# Spec",
              version: 1,
            },
            title: "Spec",
            content: "# Spec",
            isDirty: false,
            isSaving: false,
          }}
        >
          <NotesConsumer />
        </NotesAppDataProvider>
      </>,
    );

    expect(screen.getByTestId("mail-folder").textContent).toBe("Sent");
    expect(screen.getByTestId("mail-count").textContent).toBe("1");
    expect(screen.getByTestId("mail-active").textContent).toBe("Hello");
    expect(screen.getByTestId("mail-compose").textContent).toBe("Draft Subj");
    expect(screen.getByTestId("cal-count").textContent).toBe("1");
    expect(screen.getByTestId("cal-events").textContent).toBe("1");
    expect(screen.getByTestId("books-count").textContent).toBe("1");
    expect(screen.getByTestId("contact-name").textContent).toBe("Alice Smith");
    expect(screen.getByTestId("tasks-count").textContent).toBe("1");
    expect(screen.getByTestId("task-active").textContent).toBe("Ship M2");
    expect(screen.getByTestId("notes-count").textContent).toBe("1");
    expect(screen.getByTestId("note-title").textContent).toBe("Spec");
  });
});
