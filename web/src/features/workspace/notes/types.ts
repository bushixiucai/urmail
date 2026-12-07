export type NoteSpaceVisibility = "personal" | "department" | "group" | "team";

export interface NoteSpace {
  id: number;
  tenant_id?: number;
  name: string;
  visibility: NoteSpaceVisibility;
  scope_id?: number | null;
  owner_mailbox_id?: number;
  created_at: string;
  updated_at: string;
}

export interface LinkedMessageRef {
  folder?: string;
  uid?: number;
  subject: string;
}

export interface WorkspaceNote {
  id: number;
  tenant_id?: number;
  space_id: number;
  title: string;
  content_md: string;
  author_mailbox_id?: number;
  author_email?: string;
  updated_by_mailbox_id?: number | null;
  version: number;
  linked_task_ids: number[];
  linked_message_refs: LinkedMessageRef[];
  created_at: string;
  updated_at: string;
}

export interface NoteRevision {
  id: number;
  note_id: number;
  version: number;
  title: string;
  content_md: string;
  editor_mailbox_id?: number | null;
  editor_email?: string | null;
  created_at: string;
}

export interface NoteComment {
  id: number;
  note_id: number;
  author_mailbox_id?: number;
  author_email?: string;
  body: string;
  created_at: string;
  updated_at: string;
}

export interface NoteAttachment {
  id: number;
  note_id: number;
  filename: string;
  mime_type: string;
  size_bytes: number;
  url?: string;
  markdown?: string;
}

export interface CreateSpaceInput {
  name: string;
  visibility: NoteSpaceVisibility;
  scope_id?: number | null;
}

export interface CreateNoteInput {
  space_id: number;
  title: string;
  content_md?: string;
  linked_task_ids?: number[];
  linked_message_refs?: LinkedMessageRef[];
}

export interface UpdateNoteInput {
  title?: string;
  content_md?: string;
  linked_task_ids?: number[];
  linked_message_refs?: LinkedMessageRef[];
}
