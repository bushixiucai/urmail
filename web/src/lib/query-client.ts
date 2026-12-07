import { QueryClient } from "@tanstack/react-query";
import { clearApiEtagCache } from "@/lib/api/client";
import { subscribeAuthSync } from "@/lib/auth-sync";

export const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      staleTime: 30_000,
      retry: 1,
      refetchOnWindowFocus: false,
    },
  },
});

/**
 * Purge all in-memory client caches (React Query + API ETag revalidation cache)
 * on login, logout, or account switch so no stale data bleeds across users.
 */
export function purgeClientSessionCaches(): void {
  clearApiEtagCache();
  queryClient.clear();
}

// Keep all open tabs synchronized when another tab logs in or out.
subscribeAuthSync(() => {
  purgeClientSessionCaches();
});
