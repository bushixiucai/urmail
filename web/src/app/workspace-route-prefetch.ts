/**
 * Route-chunk prefetching for the unified Workspace (/workspace/*).
 *
 * The workspace pages are `lazy()` routes. Without prefetching, clicking a
 * nav item first downloads the page chunk (e.g. webmail-next-entry, 333KB) and
 * only then its ~40 dependency chunks, and only after all of that executes does
 * the page start its API calls. Warming the chunks on intent (hover / focus /
 * touch) and during idle time after the shell mounts removes that waterfall.
 *
 * `loadWorkspaceRoute` is the single source of truth for the import specifiers:
 * App.tsx builds its `lazy()` components from it, so a prefetch always hits the
 * same module (and the same in-flight promise) as the real navigation.
 */

import { queryClient } from "@/lib/query-client";

export type WorkspaceRouteId =
  | "home"
  | "mail"
  | "calendar"
  | "contacts"
  | "tasks"
  | "notes"
  | "apps"
  | "settings";

type Loader = () => Promise<unknown>;

export const workspaceRouteLoaders = {
  home: () => import("@/features/workspace/home/workspace-home-page"),
  mail: () => import("@/features/webmail-next/webmail-next-entry"),
  calendar: () => import("@/features/webmail-next/calendar-entry"),
  contacts: () => import("@/features/workspace/workspace-contacts-page"),
  tasks: () => import("@/features/workspace/tasks/tasks-page"),
  notes: () => import("@/features/workspace/notes/notes-page"),
  apps: () => import("@/features/workspace/apps/workspace-apps-page"),
  settings: () =>
    import("@/features/workspace/settings/workspace-settings-page"),
} satisfies Record<WorkspaceRouteId, Loader>;

/** Optional data prefetchers (warm React Query caches) per route. */
type DataPrefetcher = () => void | Promise<unknown>;
const dataPrefetchers: Partial<Record<WorkspaceRouteId, DataPrefetcher>> = {
  // Default INBOX list (the view /workspace/mail opens with). prefetch.ts is
  // intentionally light (no workbench chunk) and dedupes fresh / in-flight
  // queries, so repeated hovers are cheap.
  mail: () =>
    import("@/features/webmail-next/prefetch").then((m) =>
      m.prefetchMailList(queryClient),
    ),
};

/**
 * Integration point for page-owned data prefetch (e.g. the mail list). A page
 * module registers its prefetcher here; it runs together with the chunk
 * prefetch on nav intent. It must be cheap, idempotent and swallow its errors.
 */
export function registerWorkspaceDataPrefetch(
  id: WorkspaceRouteId,
  fn: DataPrefetcher,
): void {
  dataPrefetchers[id] = fn;
}

interface NetworkInformationLike {
  saveData?: boolean;
  effectiveType?: string;
}

/** False on Save-Data or 2g-class connections: only prefetch on explicit intent. */
function allowIdlePrefetch(): boolean {
  if (typeof navigator === "undefined") return false;
  const conn = (
    navigator as Navigator & { connection?: NetworkInformationLike }
  ).connection;
  if (!conn) return true;
  if (conn.saveData) return false;
  return !(conn.effectiveType === "slow-2g" || conn.effectiveType === "2g");
}

/** Hover/focus intent is a strong signal; only Save-Data suppresses it. */
function allowIntentPrefetch(): boolean {
  if (typeof navigator === "undefined") return false;
  const conn = (
    navigator as Navigator & { connection?: NetworkInformationLike }
  ).connection;
  return !conn?.saveData;
}

const started = new Set<WorkspaceRouteId>();

function runChunk(id: WorkspaceRouteId): void {
  if (started.has(id)) return;
  started.add(id);
  void workspaceRouteLoaders[id]().catch(() => {
    // Allow a later retry (e.g. transient offline); the real navigation goes
    // through lazyWithRetry and surfaces errors properly.
    started.delete(id);
  });
}

function runData(id: WorkspaceRouteId): void {
  try {
    void Promise.resolve(dataPrefetchers[id]?.()).catch(() => {});
  } catch {
    // Prefetch is best-effort.
  }
}

/** Warm one route's chunk graph (and data, when registered) on user intent. */
export function prefetchWorkspaceRoute(id: WorkspaceRouteId): void {
  if (!allowIntentPrefetch()) return;
  runChunk(id);
  runData(id);
}

/** Map a nav item `to` path onto a route id (undefined for non-prefetchable). */
export function workspaceRouteIdForPath(
  pathname: string,
): WorkspaceRouteId | undefined {
  const p = pathname.replace(/\/+$/, "");
  if (p === "/workspace") return "home";
  const m = /^\/workspace\/([^/]+)/.exec(p);
  switch (m?.[1]) {
    case "mail":
      return "mail";
    case "calendar":
      return "calendar";
    case "contacts":
    case "directory":
      return "contacts";
    case "tasks":
      return "tasks";
    case "notes":
      return "notes";
    case "apps":
      return "apps";
    case "settings":
      return "settings";
    default:
      return undefined;
  }
}

/** Handlers to spread on a nav link. */
export function workspacePrefetchHandlers(to: string) {
  const id = workspaceRouteIdForPath(to);
  if (!id) return {};
  const run = () => prefetchWorkspaceRoute(id);
  return { onMouseEnter: run, onFocus: run, onTouchStart: run };
}

const IDLE_ORDER: WorkspaceRouteId[] = [
  "mail",
  "calendar",
  "tasks",
  "notes",
  "contacts",
  "apps",
  "settings",
];

type IdleWindow = Window & {
  requestIdleCallback?: (cb: () => void, opts?: { timeout: number }) => number;
  cancelIdleCallback?: (handle: number) => void;
};

let idleScheduled = false;

/**
 * After the shell is interactive, warm the remaining workspace route chunks one
 * at a time during idle periods (never concurrently with user work). Returns a
 * cancel function; safe to call repeatedly (runs at most once per page load).
 */
export function scheduleWorkspaceIdlePrefetch(
  skip?: WorkspaceRouteId,
): () => void {
  if (idleScheduled || typeof window === "undefined" || !allowIdlePrefetch()) {
    return () => {};
  }
  idleScheduled = true;
  const w = window as IdleWindow;
  const queue = IDLE_ORDER.filter((id) => id !== skip && !started.has(id));
  let handle = 0;
  let cancelled = false;

  const schedule = (fn: () => void, timeout: number) => {
    if (w.requestIdleCallback) {
      handle = w.requestIdleCallback(fn, { timeout });
    } else {
      handle = window.setTimeout(fn, 200);
    }
  };

  const step = () => {
    if (cancelled) return;
    const id = queue.shift();
    if (!id) return;
    runChunk(id);
    schedule(step, 4000);
  };
  // Let first paint and the initial API burst settle before starting.
  const startTimer = window.setTimeout(() => schedule(step, 4000), 1200);

  return () => {
    cancelled = true;
    idleScheduled = false;
    window.clearTimeout(startTimer);
    if (w.cancelIdleCallback) w.cancelIdleCallback(handle);
    else window.clearTimeout(handle);
  };
}

/**
 * Cold start: begin downloading the shell/page chunks for the URL we are about
 * to render right away, instead of waiting for the auth probe + guard render
 * (which is what currently gates the first lazy import).
 */
export function warmInitialRoute(
  pathname: string,
  loadShell: () => Promise<unknown>,
): void {
  if (!pathname.startsWith("/workspace")) return;
  void loadShell().catch(() => {});
  const id = workspaceRouteIdForPath(pathname);
  if (id) runChunk(id);
}
