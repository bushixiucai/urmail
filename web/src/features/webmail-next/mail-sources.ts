import {
  listMessages,
  mailboxRequest,
  type MailboxAddress,
} from "@/features/webmail/mailbox-api";

export interface MailSource {
  plugin_id: string;
  id: string;
  name: string;
}
export interface SourceAccount {
  source: MailSource;
  id: string;
  email: string;
  displayName?: string;
  unreadCount?: number;
}
export interface SourceFolder {
  id: string;
  name?: string;
  special_use?: string;
  delimiter?: string;
  total_count?: number;
  unread?: number;
  unseen?: number;
  unread_count?: number;
  flags?: string[];
}
export interface SourceMessage {
  id: string;
  account: SourceAccount | null;
  folder: string;
  subject: string;
  from: MailboxAddress[];
  to?: MailboxAddress[] | string;
  date: string;
  read: boolean;
  starred: boolean;
  snippet?: string;
  has_attachments?: boolean;
  thread_id?: string;
  size_bytes?: number;
  flags?: string[];
  uidValidity?: number;
}
export interface SourceSummary {
  provider_native_id: string;
  subject: string;
  from?: MailboxAddress[];
  to?: MailboxAddress[] | string;
  internal_date?: string;
  date?: string;
  read: boolean;
  starred: boolean;
  snippet?: string;
  has_attachments?: boolean;
  thread_id?: string;
  size_bytes?: number;
  flags?: string[];
}
export interface SourceDetail extends SourceSummary {
  to?: MailboxAddress[] | string;
  reply_to?: MailboxAddress[];
  message_id?: string;
  html_body?: string;
  text_body?: string;
  attachments?: { part_id: string; filename: string }[];
}
export function sourceFolderKey(account: SourceAccount, folder: string) {
  return [
    "source",
    account.source.plugin_id,
    account.source.id,
    account.id,
    folder,
  ]
    .map(encodeURIComponent)
    .join(":");
}
export function sourceAccountKey(account: SourceAccount) {
  return sourceFolderKey(account, "");
}
export function parseSourceFolder(
  activeFolder: string,
  accounts: SourceAccount[],
): { account: SourceAccount; folder: string } | null {
  for (const account of accounts) {
    const prefix = sourceFolderKey(account, "");
    if (!activeFolder.startsWith(prefix)) continue;
    try {
      const folder = decodeURIComponent(activeFolder.slice(prefix.length));
      return { account, folder: folder || "INBOX" };
    } catch {
      return null;
    }
  }
  return null;
}

const PRIMARY_COLOR_INDEX = 3;
const EXTERNAL_COLOR_PALETTE = [6, 1, 5, 2, 7, 4, 0] as const;

function hashAccountKey(input: string): number {
  let hash = 2166136261;
  for (let i = 0; i < input.length; i += 1) {
    hash ^= input.charCodeAt(i);
    hash = Math.imul(hash, 16777619);
  }
  return hash >>> 0;
}

export function getAccountColorClass(
  account: SourceAccount | null,
  allAccounts: SourceAccount[] = [],
): string {
  if (!account) return `um-label-dot-${PRIMARY_COLOR_INDEX}`;
  const targetKey = sourceAccountKey(account);
  const used = new Set<number>();
  for (const item of allAccounts) {
    const key = sourceAccountKey(item);
    const start = hashAccountKey(key) % EXTERNAL_COLOR_PALETTE.length;
    for (let step = 0; step < EXTERNAL_COLOR_PALETTE.length; step += 1) {
      const candidate =
        EXTERNAL_COLOR_PALETTE[(start + step) % EXTERNAL_COLOR_PALETTE.length];
      if (!used.has(candidate) || used.size >= EXTERNAL_COLOR_PALETTE.length) {
        used.add(candidate);
        if (key === targetKey) return `um-label-dot-${candidate}`;
        break;
      }
    }
  }
  const fallback =
    EXTERNAL_COLOR_PALETTE[
      hashAccountKey(targetKey) % EXTERNAL_COLOR_PALETTE.length
    ];
  return `um-label-dot-${fallback}`;
}
export function sourceCall<T>(
  source: MailSource,
  operation: string,
  body: object,
  signal?: AbortSignal,
): Promise<T> {
  const provider = [source.plugin_id, source.id]
    .map(encodeURIComponent)
    .join("/");
  return mailboxRequest<T>(
    `/api/v1/mailbox/sources/mail/${provider}/${operation}`,
    { method: "POST", body, signal },
  );
}
export async function loadSourceAccounts(signal?: AbortSignal) {
  const { sources } = await mailboxRequest<{ sources: MailSource[] }>(
    "/api/v1/mailbox/sources/mail",
    { signal },
  );
  const lists = await Promise.all(
    sources.map(async (source) => {
      const { accounts } = await sourceCall<{
        accounts: {
          id: string;
          email: string;
          enabled: boolean;
          name?: string;
          display_name?: string;
          unread_count?: number;
          unseen?: number;
        }[];
      }>(source, "accounts", {}, signal);
      return accounts
        .filter((account) => account.enabled)
        .map((account) => ({
          id: account.id,
          email: account.email,
          displayName: account.display_name || account.name || undefined,
          unreadCount:
            typeof account.unread_count === "number"
              ? account.unread_count
              : typeof account.unseen === "number"
                ? account.unseen
                : undefined,
          source,
        }));
    }),
  );
  return lists.flat();
}
export interface Feed {
  account: SourceAccount | null;
  folder: string;
  cursor?: string | number;
  done?: boolean;
  buffer: SourceMessage[];
}
interface Page {
  messages: SourceMessage[];
  cursor?: string | number;
}
async function fetchPage(
  feed: Feed,
  q: string,
  limit: number,
  signal?: AbortSignal,
): Promise<Page> {
  const { account, folder, cursor } = feed;
  if (!account) {
    const page = await listMessages(
      folder,
      {
        limit,
        q,
        sort: "arrival",
        order: "desc",
        cursor: typeof cursor === "number" ? cursor : undefined,
        pageToken: typeof cursor === "string" ? cursor : undefined,
      },
      signal,
    );
    if (page.cursor_reset) throw new Error("MAIL_SOURCE_CURSOR_RESET");
    return {
      messages: page.messages.map((m) => ({
        id: String(m.uid),
        account: null,
        folder,
        uidValidity: m.uid_validity ?? page.uid_validity,
        subject: m.subject,
        from: m.from ?? [],
        date: m.internal_date ?? m.received_date ?? m.date ?? "",
        read: m.flags.includes("\\Seen"),
        starred: m.flags.includes("\\Flagged"),
      })),
      cursor: page.next_page_token || page.next_cursor || undefined,
    };
  }
  const page = await sourceCall<{
    messages: SourceSummary[];
    next_cursor?: string;
  }>(
    account.source,
    "list",
    { account_id: account.id, folder, limit, q, cursor },
    signal,
  );
  return {
    messages: page.messages.map((m) => ({
      id: m.provider_native_id,
      account,
      folder,
      subject: m.subject,
      from: m.from ?? [],
      to: m.to,
      date: m.internal_date ?? m.date ?? "",
      read: m.read,
      starred: m.starred,
      snippet: m.snippet,
      has_attachments: m.has_attachments,
      thread_id: m.thread_id,
      size_bytes: m.size_bytes,
      flags: m.flags,
    })),
    cursor: page.next_cursor || undefined,
  };
}

export interface SendSourceMailInput {
  to: string[];
  cc?: string[];
  bcc?: string[];
  subject: string;
  text_body?: string;
  html_body?: string;
  in_reply_to?: string;
  attachments?: {
    filename: string;
    content_type: string;
    content_b64: string;
  }[];
}

export function sendSourceMail(
  account: SourceAccount,
  input: SendSourceMailInput,
  signal?: AbortSignal,
) {
  return sourceCall(
    account.source,
    "send",
    {
      account_id: account.id,
      from: account.email,
      to: input.to,
      cc: input.cc?.length ? input.cc : undefined,
      bcc: input.bcc?.length ? input.bcc : undefined,
      subject: input.subject,
      text_body: input.text_body ?? "",
      html_body: input.html_body || undefined,
      in_reply_to: input.in_reply_to || undefined,
      attachments: input.attachments ?? [],
    },
    signal,
  );
}
function feedKey(feed: Feed) {
  return feed.account
    ? sourceFolderKey(feed.account, feed.folder)
    : `local:${feed.folder}`;
}
// Retain unused rows and the upstream continuation independently for each source.
// At each step, select the newest available head; fetching the next page of an
// exhausted buffer before comparing prevents a fast source from skipping rows.
export async function mergeMailFeeds(
  feeds: Feed[],
  q: string,
  signal?: AbortSignal,
  limit = 30,
  load = fetchPage,
) {
  const state = feeds.map((f) => ({ ...f, buffer: [...f.buffer] }));
  const messages: SourceMessage[] = [];
  let emptyPageRounds = 0;
  while (messages.length < limit) {
    await Promise.all(
      state
        .filter((f) => !f.done && f.buffer.length === 0)
        .map(async (f) => {
          const page = await load(f, q, limit, signal);
          if (page.cursor !== undefined && page.cursor === f.cursor)
            throw new Error("MAIL_SOURCE_CURSOR_RESET");
          f.cursor = page.cursor;
          f.done = page.cursor === undefined;
          f.buffer = page.messages;
        }),
    );
    if (state.some((f) => !f.done && f.buffer.length === 0)) {
      if (++emptyPageRounds >= 8) break;
      continue;
    }
    const candidates = state.filter((f) => f.buffer.length > 0);
    if (!candidates.length) break;
    candidates.sort(
      (a, b) =>
        (Date.parse(b.buffer[0].date) || 0) -
          (Date.parse(a.buffer[0].date) || 0) ||
        feedKey(a).localeCompare(feedKey(b), "en"),
    );
    messages.push(candidates[0].buffer.shift()!);
  }
  return {
    messages,
    next: state.some((f) => !f.done || f.buffer.length > 0) ? state : undefined,
  };
}
