// web/src/features/webmail-next/prefetch.ts
//
// Mail-list prefetch + the single source of truth for the message-list query
// (key / page fetcher / next-page cursor). The workbench consumes the same
// helpers, so a prefetched page always lands under the exact key the workbench
// subscribes to and is joined (in flight) or reused (fresh) instead of being
// requested twice.
//
// Kept deliberately light: it must stay importable from the workspace shell
// (hover / idle prefetch) without pulling the workbench chunk.

import type { QueryClient } from "@tanstack/react-query";
import {
  getMailboxAddress,
  hasMailboxSession,
  listMessages,
  type MailboxListResponse,
  type MailboxSortKey,
} from "@/features/webmail/mailbox-api";

/** Page size of a single-folder list request. */
export const MAIL_LIST_PAGE_SIZE = 50;

/** Matches the workbench `staleTime`: a fresh prefetch is not re-requested. */
export const MAIL_LIST_STALE_MS = 10_000;

export interface MailListKeyInput {
  /** Encoded folder (name_enc) or "cross-folder" for mixed search results. */
  folder: string;
  sortKey: MailboxSortKey;
  sortOrder: "asc" | "desc";
  /** Committed search query ("" for a plain folder view). */
  query: string;
  isCrossFolder: boolean;
  /** Lower-cased mailbox address (`getMailboxAddress() || ""`). */
  mailboxScope: string;
}

/** React Query key of the (infinite) message-list query. */
export function mailListQueryKey({
  folder,
  sortKey,
  sortOrder,
  query,
  isCrossFolder,
  mailboxScope,
}: MailListKeyInput) {
  return [
    "webmail",
    "messages",
    isCrossFolder ? "cross-folder" : folder,
    sortKey,
    sortOrder,
    query,
    isCrossFolder,
    mailboxScope,
  ] as const;
}

/** Fetches one page of a single-folder list (shared with the workbench). */
export function fetchMailListPage(
  folder: string,
  {
    pageParam,
    sortKey,
    sortOrder,
    query,
    signal,
  }: {
    pageParam: number | string;
    sortKey: MailboxSortKey;
    sortOrder: "asc" | "desc";
    query: string;
    signal?: AbortSignal;
  },
): Promise<MailboxListResponse> {
  return listMessages(
    folder,
    {
      limit: MAIL_LIST_PAGE_SIZE,
      cursor:
        typeof pageParam === "number" && pageParam > 0 ? pageParam : undefined,
      ...(typeof pageParam === "string" && { pageToken: pageParam }),
      conversations: true,
      sort: sortKey,
      order: sortOrder,
      q: query,
      thread: true,
    },
    signal,
  );
}

/** `getNextPageParam` of the message-list infinite query. */
export function nextMailListPageParam(
  last: MailboxListResponse,
  _pages: unknown,
  _param: unknown,
  params: Array<number | string>,
): number | string | undefined {
  const next = last.next_page_token || last.next_cursor;
  return next && !params.includes(next) ? next : undefined;
}

/**
 * Warms the default INBOX list (date desc, no search) — exactly the view
 * `/workspace/mail` opens with. Safe to call repeatedly (hover, idle, route
 * entry): a fresh or in-flight query is not requested again. Resolves without
 * throwing; a failed prefetch simply leaves the workbench to fetch normally.
 *
 *   prefetchMailList(queryClient): Promise<void>
 *
 * Call it only when the target URL carries no `folder` / `q` params.
 */
export function prefetchMailList(queryClient: QueryClient): Promise<void> {
  if (!hasMailboxSession()) return Promise.resolve();
  const folder = "INBOX";
  const sortKey: MailboxSortKey = "date";
  const sortOrder = "desc";
  const query = "";
  return queryClient
    .prefetchInfiniteQuery({
      queryKey: mailListQueryKey({
        folder,
        sortKey,
        sortOrder,
        query,
        isCrossFolder: false,
        mailboxScope: (getMailboxAddress() || "").toLowerCase(),
      }),
      initialPageParam: 0 as number | string,
      staleTime: MAIL_LIST_STALE_MS,
      queryFn: ({ pageParam, signal }) =>
        fetchMailListPage(folder, {
          pageParam,
          sortKey,
          sortOrder,
          query,
          signal,
        }),
      getNextPageParam: nextMailListPageParam,
    })
    .catch(() => undefined);
}
