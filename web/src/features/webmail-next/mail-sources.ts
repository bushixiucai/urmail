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
}
export interface SourceMessage {
  id: string;
  account: SourceAccount | null;
  folder: string;
  subject: string;
  from: MailboxAddress[];
  date: string;
  read: boolean;
  starred: boolean;
  uidValidity?: number;
}
interface SourceSummary {
  provider_native_id: string;
  subject: string;
  from?: MailboxAddress[];
  internal_date?: string;
  date?: string;
  read: boolean;
  starred: boolean;
}
export interface SourceDetail extends SourceSummary {
  to?: MailboxAddress[];
  reply_to?: MailboxAddress[];
  message_id?: string;
  html_body?: string;
  text_body?: string;
  attachments?: { part_id: string; filename: string }[];
}
export const allSourcesInbox = "source:inbox";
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
        accounts: { id: string; email: string; enabled: boolean }[];
      }>(source, "accounts", {}, signal);
      return accounts
        .filter((account) => account.enabled)
        .map((account) => ({ id: account.id, email: account.email, source }));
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
      date: m.internal_date ?? m.date ?? "",
      read: m.read,
      starred: m.starred,
    })),
    cursor: page.next_cursor || undefined,
  };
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
