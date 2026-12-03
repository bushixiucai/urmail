// web/src/features/webmail-next/hooks/use-thread-members.ts
import {
  useInfiniteQuery,
  useQueryClient,
  type InfiniteData,
} from "@tanstack/react-query";
import { ApiRequestError } from "@/lib/api/client";
import { useEffect, useState } from "react";
import {
  fetchThreadMembers,
  THREAD_LOAD_STEP,
  type ThreadMemberSummary,
  type ThreadMembersResponse,
} from "../lib/thread-members-api";

export interface ThreadMembersState {
  /** All loaded members, oldest→newest (server order preserved). */
  members: ThreadMemberSummary[];
  /** Full member count (incl. Sent, incl. unloaded pages). */
  total: number;
  bounded: boolean;
  conversationId?: string;
  /** Unread count, origin-folder members only. */
  unreadCount: number;
  /** False when the thread start has been reached (summary bar done). */
  hasMoreOlder: boolean;
  /** Unloaded newer members exist (deep-anchored window). */
  hasMoreNewer: boolean;
  /** Unloaded newer member count (latest window reports 0). */
  newerCount: number;
  /** members.length on error-free loads; 0 while loading. */
  loadedCount: number;
  /** total - loaded - newer (≥0); top summary bar count. */
  earlierCount: number;
  isLoading: boolean;
  isError: boolean;
  error: unknown;
  isLoadingEarlier: boolean;
  loadEarlier: () => void;
  /** Jump to the latest window (the "更新的 N 封" entry). */
  loadNewer: () => void;
  refetch: () => void;
}

interface UseThreadMembersArgs {
  originFolderEnc: string | null;
  /** Any known member uid of the thread (list row root uid works). */
  originUid: number | null;
  /** Selected member to keep inside the initial window. */
  anchorUid?: number | null;
  conversationId?: string;
  uidValidity?: number;
  enabled?: boolean;
}

type WindowCursor =
  { before?: string; after?: string; conversationId?: string } | undefined;

function flattenPages(data: InfiniteData<ThreadMembersResponse> | undefined) {
  const seen = new Set<string>();
  const members = (data?.pages ?? [])
    .flatMap((p) => p.messages)
    .filter((m) => {
      const key = JSON.stringify([m.folder_enc, m.uid_validity, m.uid]);
      if (seen.has(key)) return false;
      seen.add(key);
      return true;
    });
  return {
    members,
    initial: data?.pages[data.pageParams.indexOf(undefined)] ?? data?.pages[0],
    oldestPage: data?.pages[0],
    newestPage: data?.pages.at(-1),
  };
}

/**
 * Data layer for the reading-pane thread stack (C1 skeleton). Loads the
 * anchored window from the cross-folder members endpoint and progressively
 * back-fills older pages via the `oldest` keyset cursor.
 */
export function useThreadMembers({
  originFolderEnc,
  originUid,
  anchorUid,
  conversationId,
  uidValidity,
  enabled = true,
}: UseThreadMembersArgs): ThreadMembersState {
  const canLoad = enabled && originFolderEnc != null && originUid != null;

  // "loadNewer" re-fetches the default (latest) window; the anchor resets
  // whenever a different thread is opened.
  const [anchorMode, setAnchorMode] = useState<"args" | "latest">("args");
  useEffect(() => {
    setAnchorMode("args");
  }, [originFolderEnc, originUid]);
  const effectiveAnchor = anchorMode === "latest" ? undefined : anchorUid;

  const client = useQueryClient();
  const queryKey = [
    "thread-members",
    originFolderEnc,
    originUid,
    effectiveAnchor ?? null,
    conversationId ?? null,
    uidValidity ?? null,
  ] as const;
  const query = useInfiniteQuery({
    queryKey,
    enabled: canLoad,
    staleTime: 10_000,
    initialPageParam: undefined as WindowCursor,
    queryFn: ({ pageParam, signal }) =>
      fetchThreadMembers(originFolderEnc!, originUid!, {
        limit: THREAD_LOAD_STEP,
        conversationId,
        uidValidity,
        ...(pageParam ?? { anchorUid: effectiveAnchor ?? undefined }),
        signal,
      }),
    getNextPageParam: (last): WindowCursor =>
      conversationId && last.has_more_newer && last.newest
        ? { after: last.newest, conversationId: last.conversation_id }
        : undefined,
    getPreviousPageParam: (first): WindowCursor =>
      first.has_more_older && first.oldest
        ? { before: first.oldest, conversationId: first.conversation_id }
        : undefined,
  });

  const { data, isLoading, isError, error, fetchPreviousPage, refetch } = query;
  const { members, initial, oldestPage, newestPage } = flattenPages(
    canLoad ? data : undefined,
  );
  const hasMoreOlder = oldestPage?.has_more_older ?? true;
  const total = initial?.total ?? members.length;
  const unreadCount = initial?.unread_count ?? 0;
  const loadedCount = members.length;
  const newerCount = newestPage?.newer_count ?? 0;
  const hasMoreNewer = newestPage?.has_more_newer ?? false;
  const earlierCount = Math.max(total - loadedCount - newerCount, 0);

  const loadEarlier = () => {
    if (!canLoad || !hasMoreOlder || query.isFetchingPreviousPage) return;
    void fetchPreviousPage();
  };

  return {
    members,
    total,
    unreadCount,
    bounded: initial?.scope === "bounded",
    conversationId: initial?.conversation_id,
    hasMoreOlder,
    hasMoreNewer,
    newerCount,
    loadedCount,
    earlierCount,
    isLoading: canLoad ? isLoading : false,
    isError: canLoad ? isError : false,
    error,
    isLoadingEarlier: query.isFetchingPreviousPage,
    loadEarlier,
    loadNewer: () => {
      if (!canLoad) return;
      if (conversationId) {
        if (query.hasNextPage && !query.isFetching) void query.fetchNextPage();
      } else setAnchorMode("latest");
    },
    refetch: () => {
      if (!canLoad) return; // no manual refetch against a disabled gate
      if (
        conversationId &&
        error instanceof ApiRequestError &&
        error.status === 409
      ) {
        void client.resetQueries({ queryKey, exact: true });
        return;
      }
      if (query.isFetchPreviousPageError) void fetchPreviousPage();
      else if (query.isFetchNextPageError) void query.fetchNextPage();
      else void refetch();
    },
  };
}
