import { ApiRequestError, parseApiErrorPayload } from "@/lib/api/client";
import {
  getMailboxToken,
  mailboxRequest,
  type MailboxAttendee,
} from "./mailbox-api";
import {
  announceSyncApplied,
  runWithSyncConfirm,
} from "@/features/workspace/sync/sync-confirm-flow";
import {
  grantHeaders,
  withSyncAck,
  type SyncGrant,
} from "@/features/workspace/sync/sync-api";

export interface ContactAddress {
  street?: string;
  city?: string;
  region?: string;
  postal_code?: string;
  country?: string;
  label?: string;
}

export interface PeopleContact {
  id: number;
  addressbook_id: number;
  version: number;
  display_name: string;
  given_name: string;
  family_name: string;
  emails: { address: string; label?: string }[];
  phones: { number: string; label?: string }[];
  note: string;
  organization?: string;
  department?: string;
  job_title?: string;
  addresses?: ContactAddress[];
  birthday?: string;
  photo?: string;
  vcard_extra?: Record<string, unknown>;
  group_ids?: number[];
  created_at?: string;
  updated_at?: string;
}
export type ContactDraft = Pick<
  PeopleContact,
  "display_name" | "given_name" | "family_name" | "emails" | "phones" | "note"
> & {
  organization?: string;
  department?: string;
  job_title?: string;
  addresses?: ContactAddress[];
  birthday?: string;
  photo?: string;
  vcard_extra?: Record<string, unknown>;
  group_ids?: number[];
};
export interface PeopleGroup {
  id: number;
  addressbook_id: number;
  name: string;
  count?: number;
}
export interface RecentRecipient {
  id: number;
  email: string;
  display_name: string;
  use_count: number;
  last_used_at: string;
  created_at: string;
}
export interface DuplicateContactGroup {
  reason: "email" | "phone" | "name";
  key: string;
  contacts: PeopleContact[];
}
export interface MailboxCalendar {
  id: number;
  name: string;
  timezone: string;
  color: string;
  version: number;
  is_default: boolean;
  created_at?: string;
  updated_at?: string;
}
export interface CalendarDraft {
  name: string;
  timezone?: string;
  color?: string;
}
export interface OccurrenceOverride {
  recurrence_id: string;
  summary: string;
  description: string;
  location: string;
  starts_at: string;
  ends_at: string;
  all_day: boolean;
  status: string;
}
export interface PeopleEvent {
  id: number;
  calendar_id?: number;
  version: number;
  uid: string;
  summary: string;
  description: string;
  location: string;
  starts_at: string;
  ends_at: string;
  all_day: boolean;
  timezone: string;
  rrule: string;
  status: string;
  reminders?: number[];
  occurrences: string[];
  instances: OccurrenceOverride[];
  attendees: MailboxAttendee[];
  recurrence_overrides: OccurrenceOverride[] | null;
  /**
   * M5（可选）：事件所在日历被可写链路覆盖时才有（C.0.4·A）。
   * `class` ∈ personal | organizer | attendee | foreign；`lock_reason` 为稳定码，非空表示锁定只读；
   * `link_id` 是覆盖该日历的链路；`writable` 是在不考虑确认流程时成员当前能否编辑这条。
   */
  sync?: {
    class?: string;
    lock_reason?: string;
    link_id?: number;
    writable?: boolean;
  };
}
export type EventDraft = Pick<
  PeopleEvent,
  | "summary"
  | "description"
  | "location"
  | "starts_at"
  | "ends_at"
  | "all_day"
  | "timezone"
  | "rrule"
  | "status"
> & {
  calendar_id?: number;
  attendees: string[];
  reminders?: number[];
  recurrence_id?: string;
  recurrence_overrides?: OccurrenceOverride[];
  /**
   * 重复事件的编辑范围（仅被可写链路覆盖的日历上由服务端解释）：
   * `thisandfuture` 一次提交「此次及之后」，服务端负责截断旧系列并新建后续系列（此时不得携带 recurrence_overrides）。
   */
  scope?: "this" | "all" | "thisandfuture";
};
const root = "/api/v1/mailbox";
export const peopleContacts = (
  cursor = 0,
  signal?: AbortSignal,
  opts?: { q?: string; group_id?: number },
) => {
  const params = new URLSearchParams({ cursor: String(cursor) });
  if (opts?.q) params.set("q", opts.q);
  if (opts?.group_id && opts.group_id > 0) {
    params.set("group_id", String(opts.group_id));
  }
  return mailboxRequest<{ contacts: PeopleContact[]; next_cursor: number }>(
    `${root}/contacts?${params}`,
    { signal },
  );
};
export const savePeopleContact = (
  draft: ContactDraft,
  existing?: PeopleContact,
) =>
  mailboxRequest<PeopleContact>(
    `${root}/contacts${existing ? "/" + existing.id : ""}`,
    {
      method: existing ? "PUT" : "POST",
      body: { ...draft, ...(existing ? { version: existing.version } : {}) },
    },
  );
/** 删除联系人：被可写链路覆盖的通讯录会在响应里带撤销入口（outbox_id / undo_until），交给撤销条。 */
export const deletePeopleContact = async (contact: PeopleContact) => {
  const result = await mailboxRequest<unknown>(
    `${root}/contacts/${contact.id}?version=${contact.version}`,
    { method: "DELETE" },
  );
  announceSyncApplied(result);
  return result;
};
export const bulkPeopleContacts = (
  body: {
    action: "delete" | "add_group" | "remove_group";
    contact_ids: number[];
    versions?: Record<string, number>;
    group_id?: number;
  },
  opts?: { batchConfirmed?: boolean },
) =>
  mailboxRequest<{
    ok: boolean;
    affected: number;
    skipped?: number;
    held_for_review?: boolean;
  }>(`${root}/contacts/bulk`, {
    method: "POST",
    body,
    ...(opts?.batchConfirmed
      ? { headers: { "X-UrMail-Batch-Confirm": "1" } }
      : {}),
  });
export const peopleGroups = () =>
  mailboxRequest<{ groups: PeopleGroup[] }>(`${root}/contacts/groups`);
export const createPeopleGroup = (name: string) =>
  mailboxRequest<PeopleGroup>(`${root}/contacts/groups`, {
    method: "POST",
    body: { name },
  });
export const renamePeopleGroup = (id: number, name: string) =>
  mailboxRequest<PeopleGroup>(`${root}/contacts/groups/${id}`, {
    method: "PUT",
    body: { name },
  });
export const deletePeopleGroup = (id: number) =>
  mailboxRequest(`${root}/contacts/groups/${id}`, { method: "DELETE" });
export const recentRecipients = (limit = 50, signal?: AbortSignal) =>
  mailboxRequest<{ recipients: RecentRecipient[] }>(
    `${root}/contacts/recent?limit=${limit}`,
    { signal },
  );
export const deleteRecentRecipient = (id: number) =>
  mailboxRequest<{ deleted: boolean }>(`${root}/contacts/recent/${id}`, {
    method: "DELETE",
  });
export const contactDuplicates = (signal?: AbortSignal) =>
  mailboxRequest<{ groups: DuplicateContactGroup[] }>(
    `${root}/contacts/duplicates`,
    { signal },
  );
export const mergeContacts = (body: {
  primary_id: number;
  secondary_ids: number[];
  field_overrides?: Partial<ContactDraft>;
}) =>
  mailboxRequest<{
    contact: PeopleContact;
    merged_count: number;
    held_for_review?: boolean;
  }>(`${root}/contacts/merge`, {
    method: "POST",
    body,
  });
export const peopleGroupMembers = (id: number) =>
  mailboxRequest<{ contacts: PeopleContact[] }>(
    `${root}/contacts/groups/${id}/members`,
  );
export const addPeopleGroupMember = (
  group: PeopleGroup,
  contact: PeopleContact,
) =>
  mailboxRequest(`${root}/contacts/groups/members`, {
    method: "POST",
    body: {
      group_id: group.id,
      contact_id: contact.id,
      group_addressbook_id: group.addressbook_id,
      contact_addressbook_id: contact.addressbook_id,
    },
  });
export const removePeopleGroupMember = (
  group: PeopleGroup,
  contact: PeopleContact,
) =>
  mailboxRequest(`${root}/contacts/groups/${group.id}/members/${contact.id}`, {
    method: "DELETE",
  });
export const peopleCalendars = (signal?: AbortSignal) =>
  mailboxRequest<{ calendars: MailboxCalendar[] }>(`${root}/calendars`, {
    signal,
  });
export const createPeopleCalendar = (draft: CalendarDraft) =>
  mailboxRequest<MailboxCalendar>(`${root}/calendars`, {
    method: "POST",
    body: draft,
  });
export const updatePeopleCalendar = (id: number, draft: CalendarDraft) =>
  mailboxRequest<MailboxCalendar>(`${root}/calendars/${id}`, {
    method: "PUT",
    body: draft,
  });
export const deletePeopleCalendar = (id: number) =>
  mailboxRequest<{ deleted: boolean }>(`${root}/calendars/${id}`, {
    method: "DELETE",
  });
export const peopleEvents = (
  start: string,
  end: string,
  cursor = 0,
  opts?: { calendar_id?: number; q?: string; signal?: AbortSignal },
) => {
  const params = new URLSearchParams({
    start,
    end,
    cursor: String(cursor),
  });
  if (opts?.calendar_id && opts.calendar_id > 0) {
    params.set("calendar_id", String(opts.calendar_id));
  }
  if (opts?.q) {
    params.set("q", opts.q);
  }
  return mailboxRequest<{ events: PeopleEvent[]; next_cursor: number }>(
    `${root}/calendars/events?${params}`,
    { signal: opts?.signal },
  );
};
/**
 * 保存日程。含参会人的可写来源日程需要服务端强制的二次确认：
 * 先直接提交；服务端以 428 `SYNC_CONFIRM_REQUIRED` 要求确认时，经 `sync-preview` 取名单与令牌，
 * 由确认对话框收集确认项后带 `X-Urmail-Sync-Confirm` 重新提交（见 workspace/sync）。
 */
export const savePeopleEvent = (draft: EventDraft, existing?: PeopleEvent) => {
  const path = `${root}/calendars/events${existing ? "/" + existing.id : ""}`;
  const scope =
    draft.scope ?? (draft.recurrence_id ? "this" : ("all" as const));
  // 「此次及之后」由服务端拆分系列，编辑结果本身不带覆盖：请求体与预览都不发送 recurrence_overrides。
  const payload: EventDraft =
    scope === "thisandfuture"
      ? (({ recurrence_overrides: _drop, ...rest }) => rest)(draft)
      : draft;
  const apply = (grant?: SyncGrant) =>
    mailboxRequest<PeopleEvent>(path, {
      method: existing ? "PUT" : "POST",
      body: withSyncAck(
        {
          ...payload,
          ...(existing ? { version: existing.version } : {}),
        },
        grant,
      ),
      headers: grantHeaders(grant),
    });
  return runWithSyncConfirm({
    apply,
    preview: existing
      ? {
          kind: "event",
          id: existing.id,
          body: {
            op: "update",
            version: existing.version,
            scope,
            ...(draft.recurrence_id
              ? { recurrence_id: draft.recurrence_id }
              : {}),
            changes: { ...payload },
          },
        }
      : {
          kind: "create",
          body: {
            op: "create",
            calendar_id: draft.calendar_id ?? 0,
            event: payload,
          },
        },
  });
};
export const sendPeopleEventInvitations = (id: number, version: number) =>
  mailboxRequest<{ queued: number; version: number }>(
    `${root}/calendars/events/${id}/invitations`,
    {
      method: "POST",
      body: { version },
    },
  );
export const rsvpPeopleEvent = (
  id: number,
  partstat: "accepted" | "tentative" | "declined",
  version?: number,
) =>
  runWithSyncConfirm({
    apply: (grant?: SyncGrant) =>
      mailboxRequest<PeopleEvent>(`${root}/calendars/events/${id}/rsvp`, {
        method: "POST",
        body: withSyncAck({ partstat }, grant),
        headers: grantHeaders(grant),
      }),
    preview: {
      kind: "event",
      id,
      body: {
        op: "rsvp",
        partstat,
        ...(version !== undefined ? { version } : {}),
      },
    },
  });
export const deletePeopleEvent = (
  event: PeopleEvent,
  recurrence?: string,
  notify = false,
) =>
  runWithSyncConfirm({
    apply: (grant?: SyncGrant) =>
      mailboxRequest<unknown>(
        `${root}/calendars/events/${event.id}?${new URLSearchParams({ version: String(event.version), ...(recurrence ? { recurrence_id: recurrence } : {}), ...(notify ? { notify: "attendees" } : {}) })}`,
        {
          method: "DELETE",
          ...(grant?.ack ? { body: withSyncAck({}, grant) } : {}),
          headers: grantHeaders(grant),
        },
      ),
    preview: {
      kind: "event",
      id: event.id,
      body: {
        op: "delete",
        version: event.version,
        scope: recurrence ? "this" : "all",
        ...(recurrence ? { recurrence_id: recurrence } : {}),
      },
    },
  });

export interface MetadataImportInput {
  kind: "contacts" | "calendar";
  format: "vcf" | "ics" | "csv";
  content: string;
  mode: "skip" | "keep_both";
  digest?: string;
}
export interface MetadataImportResult {
  digest: string;
  valid: number;
  added: number;
  skipped: number;
  errors: { index: number; key: string }[];
  names?: string[];
  committed: boolean;
}
export const previewPeopleImport = (
  body: MetadataImportInput,
  signal?: AbortSignal,
) =>
  mailboxRequest<MetadataImportResult>(`${root}/data/import/preview`, {
    method: "POST",
    body,
    signal,
  });
export const commitPeopleImport = (
  body: MetadataImportInput,
  key: string,
  signal?: AbortSignal,
) =>
  mailboxRequest<MetadataImportResult>(`${root}/data/import/commit`, {
    method: "POST",
    body,
    idempotencyKey: key,
    signal,
  });
export const peopleImportHistory = () =>
  mailboxRequest<{
    imports: {
      id: number;
      kind: string;
      idempotency_key: string;
      result: MetadataImportResult;
    }[];
  }>(`${root}/data/imports`);

export async function downloadPeopleFile(path: string, filename: string) {
  const token = getMailboxToken();
  const headers: Record<string, string> = {};
  if (token) headers.Authorization = `Bearer ${token}`;
  const response = await fetch(root + path, {
    headers,
    cache: "no-store",
    credentials: "include",
  });
  if (!response.ok) {
    const parsed = parseApiErrorPayload(
      await response.json().catch(() => null),
    );
    throw new ApiRequestError(
      response.status,
      parsed ?? {
        error: { code: "REQUEST_FAILED", message: "error.REQUEST_FAILED" },
      },
    );
  }
  const objectUrl = URL.createObjectURL(await response.blob());
  const anchor = document.createElement("a");
  anchor.href = objectUrl;
  anchor.download = filename;
  document.body.appendChild(anchor);
  anchor.click();
  anchor.remove();
  setTimeout(() => URL.revokeObjectURL(objectUrl), 1000);
}

export interface MailboxReminder {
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
}
export const mailboxReminders = () =>
  mailboxRequest<{ reminders: MailboxReminder[] }>(
    `${root}/calendars/reminders`,
  );
export const acknowledgeMailboxReminder = (id: number) =>
  mailboxRequest<{ acknowledged: boolean }>(
    `${root}/calendars/reminders/${id}/ack`,
    {
      method: "POST",
      body: {},
    },
  );
