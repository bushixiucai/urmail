import {
  getMailboxToken,
  mailboxRequest,
} from "@/features/webmail/mailbox-api";
import {
  ApiRequestError,
  getCSRFToken,
  parseApiErrorPayload,
} from "@/lib/api/client";
import type {
  CreateNoteInput,
  CreateSpaceInput,
  NoteAttachment,
  NoteComment,
  NoteRevision,
  NoteSpace,
  UpdateNoteInput,
  WorkspaceNote,
} from "./types";

const SPACES_PATH = "/api/v1/mailbox/workspace/note-spaces";
const NOTES_PATH = "/api/v1/mailbox/workspace/notes";

export async function listNoteSpaces(): Promise<NoteSpace[]> {
  const res = await mailboxRequest<NoteSpace[] | { spaces?: NoteSpace[] }>(
    SPACES_PATH,
  );
  return Array.isArray(res) ? res : (res.spaces ?? []);
}

export async function createNoteSpace(
  input: CreateSpaceInput,
): Promise<NoteSpace> {
  const res = await mailboxRequest<NoteSpace | { space: NoteSpace }>(
    SPACES_PATH,
    { method: "POST", body: input },
  );
  return "space" in res && res.space ? res.space : (res as NoteSpace);
}

export async function updateNoteSpace(
  id: number,
  input: { name: string },
): Promise<NoteSpace> {
  const res = await mailboxRequest<NoteSpace | { space: NoteSpace }>(
    `${SPACES_PATH}/${id}`,
    { method: "PATCH", body: input },
  );
  return "space" in res && res.space ? res.space : (res as NoteSpace);
}

export async function deleteNoteSpace(id: number): Promise<void> {
  await mailboxRequest<unknown>(`${SPACES_PATH}/${id}`, { method: "DELETE" });
}

export async function listNotes(spaceId: number): Promise<WorkspaceNote[]> {
  const res = await mailboxRequest<
    WorkspaceNote[] | { notes?: WorkspaceNote[] }
  >(`${NOTES_PATH}?space_id=${encodeURIComponent(String(spaceId))}`);
  return Array.isArray(res) ? res : (res.notes ?? []);
}

export type RecentWorkspaceNote = WorkspaceNote & { space_name?: string };

export async function listRecentNotes(
  limit = 5,
): Promise<RecentWorkspaceNote[]> {
  const res = await mailboxRequest<
    RecentWorkspaceNote[] | { notes?: RecentWorkspaceNote[] }
  >(`${NOTES_PATH}?recent=${encodeURIComponent(String(limit))}`);
  return Array.isArray(res) ? res : (res.notes ?? []);
}

export async function createNote(
  input: CreateNoteInput,
): Promise<WorkspaceNote> {
  const res = await mailboxRequest<WorkspaceNote | { note: WorkspaceNote }>(
    NOTES_PATH,
    { method: "POST", body: input },
  );
  return "note" in res && res.note ? res.note : (res as WorkspaceNote);
}

export async function updateNote(
  id: number,
  input: UpdateNoteInput,
): Promise<WorkspaceNote> {
  const res = await mailboxRequest<WorkspaceNote | { note: WorkspaceNote }>(
    `${NOTES_PATH}/${id}`,
    { method: "PATCH", body: input },
  );
  return "note" in res && res.note ? res.note : (res as WorkspaceNote);
}

export async function deleteNote(id: number): Promise<void> {
  await mailboxRequest<unknown>(`${NOTES_PATH}/${id}`, { method: "DELETE" });
}

export async function uploadNoteAttachment(
  noteId: number,
  file: File,
): Promise<{ attachment: NoteAttachment; url: string; markdown: string }> {
  const form = new FormData();
  form.append("file", file);

  const headers: Record<string, string> = { Accept: "application/json" };
  const token = getMailboxToken();
  if (token) headers.Authorization = `Bearer ${token}`;
  const csrf = getCSRFToken();
  if (csrf) headers["X-CSRF-Token"] = csrf;

  const response = await fetch(`${NOTES_PATH}/${noteId}/attachments`, {
    method: "POST",
    headers,
    credentials: "include",
    body: form,
  });

  if (!response.ok) {
    let parsed = null;
    try {
      parsed = parseApiErrorPayload(await response.json());
    } catch {
      // ignore parse failure
    }
    throw new ApiRequestError(
      response.status,
      parsed ?? {
        error: { code: "INTERNAL_ERROR", message: "error.INTERNAL_ERROR" },
      },
    );
  }

  const data = (await response.json()) as
    | NoteAttachment
    | { attachment: NoteAttachment; url?: string; markdown?: string };
  const attachment =
    "attachment" in data && data.attachment
      ? data.attachment
      : (data as NoteAttachment);
  const url =
    ("url" in data && data.url) ||
    attachment.url ||
    `${NOTES_PATH}/${noteId}/attachments/${attachment.id}`;
  const markdown =
    ("markdown" in data && data.markdown) ||
    attachment.markdown ||
    `![${attachment.filename || file.name}](${url})`;

  return { attachment, url, markdown };
}

export async function listNoteRevisions(
  noteId: number,
): Promise<NoteRevision[]> {
  const res = await mailboxRequest<
    NoteRevision[] | { revisions?: NoteRevision[] }
  >(`${NOTES_PATH}/${noteId}/revisions`);
  return Array.isArray(res) ? res : (res.revisions ?? []);
}

export async function restoreNoteRevision(
  noteId: number,
  revisionId: number,
): Promise<WorkspaceNote> {
  const res = await mailboxRequest<WorkspaceNote | { note: WorkspaceNote }>(
    `${NOTES_PATH}/${noteId}/revisions/${revisionId}/restore`,
    { method: "POST" },
  );
  return "note" in res && res.note ? res.note : (res as WorkspaceNote);
}

export async function listNoteComments(noteId: number): Promise<NoteComment[]> {
  const res = await mailboxRequest<
    NoteComment[] | { comments?: NoteComment[] }
  >(`${NOTES_PATH}/${noteId}/comments`);
  return Array.isArray(res) ? res : (res.comments ?? []);
}

export async function createNoteComment(
  noteId: number,
  body: string,
): Promise<NoteComment> {
  const res = await mailboxRequest<NoteComment | { comment: NoteComment }>(
    `${NOTES_PATH}/${noteId}/comments`,
    { method: "POST", body: { body } },
  );
  return "comment" in res && res.comment ? res.comment : (res as NoteComment);
}

export async function deleteNoteComment(
  noteId: number,
  commentId: number,
): Promise<void> {
  await mailboxRequest<unknown>(
    `${NOTES_PATH}/${noteId}/comments/${commentId}`,
    { method: "DELETE" },
  );
}
