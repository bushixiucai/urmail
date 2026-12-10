import {
  hasLoadedWorkspaceExtensions,
  unloadAllWorkspaceExtensions,
} from "./esm-loader";
import { isWorkspaceRoute } from "./workspace-route";

export interface LeaveWorkspaceOptions {
  /** SPA navigation used when no extension code was ever loaded. */
  navigate?: (to: string, options?: { replace?: boolean }) => void;
  /** Forwarded to `navigate` for the clean (SPA) path. */
  replace?: boolean;
}

/**
 * Leaves `/workspace/*` (sign-out, `/console`, `/login`, expired session).
 *
 * Extension ESM runs in the document's JS realm: unloading removes hook and
 * region registrations but cannot undo module-level state, timers or event
 * listeners. Whenever extension code may be live we therefore unload what we
 * can and perform a full document load, so `/login` and `/console` always
 * start from a clean realm. Without extension code a normal SPA navigation is
 * used.
 */
export function leaveWorkspace(
  to: string,
  options: LeaveWorkspaceOptions = {},
): void {
  const dirty = hasLoadedWorkspaceExtensions();
  try {
    unloadAllWorkspaceExtensions();
  } catch (err) {
    console.warn("[sdk/leave-workspace] unload failed:", err);
  }
  if (dirty && typeof window !== "undefined") {
    window.location.assign(to);
    return;
  }
  if (options.navigate) {
    options.navigate(to, options.replace ? { replace: true } : undefined);
    return;
  }
  if (typeof window !== "undefined") {
    window.location.assign(to);
  }
}

/**
 * True when the document still carries extension code but the current path is
 * no longer a workspace route, i.e. a navigation escaped through a path that
 * did not use `leaveWorkspace` (for instance a router `<Navigate>`).
 */
export function isExtensionRuntimeLeaking(pathname: string): boolean {
  return !isWorkspaceRoute(pathname) && hasLoadedWorkspaceExtensions();
}
