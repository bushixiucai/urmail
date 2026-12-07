import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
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

    render(
      <MemoryRouter>
        <NotesPage />
      </MemoryRouter>,
    );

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
    expect(screen.getByTestId("note-linked-task-42").textContent).toContain(
      "#42",
    );
    expect(screen.getByTestId("note-linked-email-0").textContent).toContain(
      "Release Signoff",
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

    vi.mocked(mailboxApi.mailboxRequest)
      .mockResolvedValueOnce({ spaces: SAMPLE_SPACES }) // initial spaces
      .mockResolvedValueOnce({ notes: SAMPLE_NOTES }) // notes for space 1
      .mockResolvedValueOnce({ space: newSpace }) // POST /note-spaces
      .mockResolvedValueOnce({ notes: [] }) // notes for space 3
      .mockResolvedValueOnce({ note: newNote }) // POST /notes
      .mockResolvedValueOnce({ note: savedNote }); // PATCH /notes/20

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

    render(
      <MemoryRouter>
        <NotesPage />
      </MemoryRouter>,
    );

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

    vi.mocked(mailboxApi.mailboxRequest)
      .mockResolvedValueOnce({ spaces: SAMPLE_SPACES })
      .mockResolvedValueOnce({ notes: SAMPLE_NOTES })
      .mockResolvedValueOnce({ revisions }) // GET revisions
      .mockResolvedValueOnce({ note: restoredNote }) // POST restore
      .mockResolvedValueOnce({ revisions }) // reload revisions after restore
      .mockResolvedValueOnce({ comments }) // GET comments
      .mockResolvedValueOnce({ comment: addedComment }) // POST comment
      .mockResolvedValueOnce(undefined); // DELETE comment

    render(
      <MemoryRouter>
        <NotesPage />
      </MemoryRouter>,
    );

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
    await waitFor(() => {
      expect(screen.queryByTestId("note-comment-70")).toBeNull();
    });
  });
});
