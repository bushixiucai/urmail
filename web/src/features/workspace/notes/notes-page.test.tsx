import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { MemoryRouter } from "react-router-dom";
import * as mailboxApi from "@/features/webmail/mailbox-api";
import { NotesPage } from "./notes-page";
import type {
  NoteComment,
  NoteRevision,
  NoteSpace,
  WorkspaceNote,
} from "./types";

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
    getMailboxToken: () => "mb-tok-1",
    mailboxRequest: vi.fn(),
  };
});

const SAMPLE_SPACES: NoteSpace[] = [
  {
    id: 1,
    name: "My Notes",
    visibility: "personal",
    created_at: "2026-12-01T10:00:00Z",
    updated_at: "2026-12-01T10:00:00Z",
  },
  {
    id: 2,
    name: "Engineering",
    visibility: "team",
    created_at: "2026-12-01T10:00:00Z",
    updated_at: "2026-12-01T10:00:00Z",
  },
];

const SAMPLE_NOTES: WorkspaceNote[] = [
  {
    id: 10,
    space_id: 1,
    title: "Release Checklist",
    content_md: "# Launch Plan\n\n- Verify **migrations**",
    version: 2,
    linked_task_ids: [42],
    linked_message_refs: [
      { subject: "Release Signoff", folder: "INBOX", uid: 7 },
    ],
    created_at: "2026-12-01T10:00:00Z",
    updated_at: "2026-12-01T10:00:00Z",
  },
];

function renderNotes(initialEntries = ["/workspace/notes"]) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter initialEntries={initialEntries}>
        <NotesPage />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  vi.clearAllMocks();
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe("NotesPage", () => {
  it("renders spaces, notes, live markdown preview, and linked task/email chips", async () => {
    vi.mocked(mailboxApi.mailboxRequest)
      .mockResolvedValueOnce({ spaces: SAMPLE_SPACES })
      .mockResolvedValueOnce({ notes: SAMPLE_NOTES });

    renderNotes();

    await waitFor(() => {
      expect(screen.getByTestId("note-space-item-1")).toBeTruthy();
      expect(screen.getByTestId("note-item-10")).toBeTruthy();
    });

    expect(screen.getByTestId("note-space-item-2").textContent).toContain(
      "Engineering",
    );
    expect(
      (screen.getByTestId("note-title-input") as HTMLInputElement).value,
    ).toBe("Release Checklist");

    // Split preview renders markdown heading and bold text
    const preview = screen.getByTestId("note-preview-pane");
    expect(preview.textContent).toContain("Launch Plan");
    expect(preview.textContent).toContain("Verify migrations");

    // Linked task and linked email chips
    const taskChip = screen.getByTestId("note-linked-task-42");
    expect(taskChip.textContent).toContain("#42");
    expect(taskChip.querySelector("a")?.getAttribute("href")).toBe(
      "/workspace/tasks?task=42",
    );
    const emailChip = screen.getByTestId("note-linked-email-0");
    expect(emailChip.textContent).toContain("Release Signoff");
    expect(emailChip.querySelector("a")?.getAttribute("href")).toBe(
      "/workspace/mail/read?folder=INBOX&uid=7",
    );
  });

  it("creates a space, creates a note, uploads an image attachment, and saves", async () => {
    const newSpace: NoteSpace = {
      id: 3,
      name: "Security Ops",
      visibility: "department",
      created_at: "2026-12-07T10:00:00Z",
      updated_at: "2026-12-07T10:00:00Z",
    };

    const newNote: WorkspaceNote = {
      id: 20,
      space_id: 3,
      title: "workspace.notes.untitled",
      content_md: "",
      version: 1,
      linked_task_ids: [],
      linked_message_refs: [],
      created_at: "2026-12-07T10:00:00Z",
      updated_at: "2026-12-07T10:00:00Z",
    };

    const savedNote: WorkspaceNote = {
      ...newNote,
      title: "Incident Runbook",
      content_md:
        "![diagram.png](/api/v1/mailbox/workspace/notes/20/attachments/99)",
      version: 2,
    };

    let spacesList = [...SAMPLE_SPACES];
    let notesBySpace: Record<number, WorkspaceNote[]> = { 1: SAMPLE_NOTES };

    vi.mocked(mailboxApi.mailboxRequest).mockImplementation(
      async (path, opts) => {
        if (path === "/api/v1/mailbox/workspace/note-spaces") {
          if (opts?.method === "POST") {
            spacesList = [...spacesList, newSpace];
            notesBySpace = { ...notesBySpace, 3: [] };
            return { space: newSpace };
          }
          return { spaces: spacesList };
        }
        if (path.startsWith("/api/v1/mailbox/workspace/notes?space_id=")) {
          const sid = Number(
            new URLSearchParams(path.split("?")[1]).get("space_id"),
          );
          return { notes: notesBySpace[sid] ?? [] };
        }
        if (
          path === "/api/v1/mailbox/workspace/notes" &&
          opts?.method === "POST"
        ) {
          notesBySpace = { ...notesBySpace, 3: [newNote] };
          return { note: newNote };
        }
        if (
          path === "/api/v1/mailbox/workspace/notes/20" &&
          opts?.method === "PATCH"
        ) {
          notesBySpace = { ...notesBySpace, 3: [savedNote] };
          return { note: savedNote };
        }
        return {};
      },
    );

    const fetchMock = vi.fn().mockResolvedValueOnce({
      ok: true,
      status: 201,
      json: async () => ({
        attachment: {
          id: 99,
          note_id: 20,
          filename: "diagram.png",
          mime_type: "image/png",
          size_bytes: 128,
        },
        url: "/api/v1/mailbox/workspace/notes/20/attachments/99",
        markdown:
          "![diagram.png](/api/v1/mailbox/workspace/notes/20/attachments/99)",
      }),
    });
    vi.stubGlobal("fetch", fetchMock);

    renderNotes();

    await waitFor(() => {
      expect(screen.getByTestId("notes-new-space-btn")).toBeTruthy();
    });

    // Create space
    fireEvent.click(screen.getByTestId("notes-new-space-btn"));
    fireEvent.change(screen.getByTestId("note-space-name-input"), {
      target: { value: "Security Ops" },
    });
    fireEvent.click(screen.getByTestId("note-space-submit"));

    await waitFor(() => {
      expect(screen.getByTestId("note-space-item-3")).toBeTruthy();
    });

    // Create note
    fireEvent.click(screen.getByTestId("notes-new-note-btn"));
    await waitFor(() => {
      expect(screen.getByTestId("note-item-20")).toBeTruthy();
    });

    // Upload image attachment
    const file = new File(["png"], "diagram.png", { type: "image/png" });
    fireEvent.change(screen.getByTestId("note-image-input"), {
      target: { files: [file] },
    });

    await waitFor(() => {
      expect(
        (screen.getByTestId("note-markdown-editor") as HTMLTextAreaElement)
          .value,
      ).toContain(
        "![diagram.png](/api/v1/mailbox/workspace/notes/20/attachments/99)",
      );
    });

    // Update title and save
    fireEvent.change(screen.getByTestId("note-title-input"), {
      target: { value: "Incident Runbook" },
    });
    fireEvent.click(screen.getByTestId("note-save-btn"));

    await waitFor(() => {
      expect(mailboxApi.mailboxRequest).toHaveBeenCalledWith(
        "/api/v1/mailbox/workspace/notes/20",
        expect.objectContaining({
          method: "PATCH",
          body: expect.objectContaining({
            title: "Incident Runbook",
          }),
        }),
      );
    });
  });

  it("opens revisions and comments panels, restores a revision, and manages comments", async () => {
    const revisions: NoteRevision[] = [
      {
        id: 50,
        note_id: 10,
        version: 1,
        title: "Old Checklist",
        content_md: "# Initial Draft",
        editor_email: "alice@acme.test",
        created_at: "2026-12-01T09:00:00Z",
      },
    ];

    const restoredNote: WorkspaceNote = {
      ...SAMPLE_NOTES[0],
      title: "Old Checklist",
      content_md: "# Initial Draft",
      version: 3,
    };

    const comments: NoteComment[] = [
      {
        id: 70,
        note_id: 10,
        author_email: "bob@acme.test",
        body: "Looks good!",
        created_at: "2026-12-01T11:00:00Z",
        updated_at: "2026-12-01T11:00:00Z",
      },
    ];

    const addedComment: NoteComment = {
      id: 71,
      note_id: 10,
      author_email: "alice@acme.test",
      body: "Updated section 2",
      created_at: "2026-12-01T12:00:00Z",
      updated_at: "2026-12-01T12:00:00Z",
    };

    let currentNotes = [...SAMPLE_NOTES];
    vi.mocked(mailboxApi.mailboxRequest).mockImplementation(
      async (path, opts) => {
        if (path === "/api/v1/mailbox/workspace/note-spaces") {
          return { spaces: SAMPLE_SPACES };
        }
        if (path.startsWith("/api/v1/mailbox/workspace/notes?space_id=")) {
          return { notes: currentNotes };
        }
        if (path === "/api/v1/mailbox/workspace/notes/10/revisions") {
          return { revisions };
        }
        if (
          path === "/api/v1/mailbox/workspace/notes/10/revisions/50/restore" &&
          opts?.method === "POST"
        ) {
          currentNotes = [restoredNote];
          return { note: restoredNote };
        }
        if (path === "/api/v1/mailbox/workspace/notes/10/comments") {
          if (opts?.method === "POST") return { comment: addedComment };
          return { comments };
        }
        if (
          path === "/api/v1/mailbox/workspace/notes/10/comments/70" &&
          opts?.method === "DELETE"
        ) {
          return undefined;
        }
        return {};
      },
    );

    renderNotes();

    await waitFor(() => {
      expect(screen.getByTestId("note-revisions-btn")).toBeTruthy();
    });

    // Open revisions panel and restore
    fireEvent.click(screen.getByTestId("note-revisions-btn"));
    await waitFor(() => {
      expect(screen.getByTestId("note-revision-50")).toBeTruthy();
    });

    fireEvent.click(screen.getByTestId("note-restore-revision-50"));
    await waitFor(() => {
      expect(
        (screen.getByTestId("note-title-input") as HTMLInputElement).value,
      ).toBe("Old Checklist");
    });

    // Open comments panel, add comment, delete comment
    fireEvent.click(screen.getByTestId("note-comments-btn"));
    await waitFor(() => {
      expect(screen.getByTestId("note-comment-70")).toBeTruthy();
    });

    fireEvent.change(screen.getByTestId("note-comment-input"), {
      target: { value: "Updated section 2" },
    });
    fireEvent.click(screen.getByTestId("note-comment-submit"));

    await waitFor(() => {
      expect(screen.getByTestId("note-comment-71")).toBeTruthy();
    });

    fireEvent.click(screen.getByTestId("note-comment-delete-70"));
    const confirmDialog = await screen.findByRole("dialog");
    expect(confirmDialog.textContent).toContain("Looks good!");
    fireEvent.click(
      within(confirmDialog).getByRole("button", { name: "action.delete" }),
    );
    await waitFor(() => {
      expect(screen.queryByTestId("note-comment-70")).toBeNull();
    });
  });

  it("shows header, unsaved dot, Cmd/Ctrl+S save, and link-email Enter/Escape/Cancel", async () => {
    const savedNote: WorkspaceNote = {
      ...SAMPLE_NOTES[0],
      title: "Updated Checklist",
      version: 3,
    };

    vi.mocked(mailboxApi.mailboxRequest).mockImplementation(
      async (path, opts) => {
        if (path === "/api/v1/mailbox/workspace/note-spaces") {
          return { spaces: SAMPLE_SPACES };
        }
        if (path.startsWith("/api/v1/mailbox/workspace/notes?space_id=")) {
          return { notes: SAMPLE_NOTES };
        }
        if (
          path === "/api/v1/mailbox/workspace/notes/10" &&
          opts?.method === "PATCH"
        ) {
          return { note: savedNote };
        }
        return {};
      },
    );

    renderNotes();

    await waitFor(() => {
      expect(screen.getByTestId("notes-page-header")).toBeTruthy();
      expect(screen.getByTestId("note-item-10")).toBeTruthy();
      expect(
        (screen.getByTestId("note-title-input") as HTMLInputElement).value,
      ).toBe("Release Checklist");
    });

    // Notes list shows formatted updated date instead of raw v2
    expect(screen.getByTestId("note-item-10").textContent).not.toContain("v2");

    // Unsaved dot hidden initially, appears when dirty
    expect(screen.queryByTestId("note-unsaved-dot")).toBeNull();
    fireEvent.change(screen.getByTestId("note-title-input"), {
      target: { value: "Updated Checklist" },
    });
    expect(screen.getByTestId("note-unsaved-dot")).toBeTruthy();

    // Link email inline input: Escape cancels, Enter adds
    fireEvent.click(screen.getByTestId("note-add-email-link-btn"));
    const emailInput = screen.getByTestId("note-link-email-input");
    fireEvent.keyDown(emailInput, { key: "Escape" });
    expect(screen.queryByTestId("note-link-email-input")).toBeNull();

    fireEvent.click(screen.getByTestId("note-add-email-link-btn"));
    const emailInput2 = screen.getByTestId("note-link-email-input");
    fireEvent.change(emailInput2, { target: { value: "Follow-up Thread" } });
    fireEvent.keyDown(emailInput2, { key: "Enter" });
    expect(screen.getByTestId("note-linked-email-1").textContent).toContain(
      "Follow-up Thread",
    );

    // Cmd/Ctrl+S saves the active note
    fireEvent.keyDown(window, { key: "s", ctrlKey: true });
    await waitFor(() => {
      expect(mailboxApi.mailboxRequest).toHaveBeenCalledWith(
        "/api/v1/mailbox/workspace/notes/10",
        expect.objectContaining({
          method: "PATCH",
          body: expect.objectContaining({ title: "Updated Checklist" }),
        }),
      );
    });
  });
});
