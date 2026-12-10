import { useEffect } from "react";
import { useLocation } from "react-router-dom";
import { isExtensionRuntimeLeaking } from "@urmail/sdk";

/**
 * Route-level backstop for the extension isolation contract.
 *
 * Workspace extensions execute in the page's JS realm. When the router leaves
 * `/workspace/*` through a path that did not use `leaveWorkspace` (for example
 * a `<Navigate>` from a guard, or a plain `<Link>`), the document would carry
 * live extension code into `/login` or `/console`. This guard detects that
 * situation and replaces the SPA transition with a full document load of the
 * same URL, which starts from a clean realm.
 */
export function ExtensionRuntimeGuard() {
  const location = useLocation();
  const leaking = isExtensionRuntimeLeaking(location.pathname);

  useEffect(() => {
    if (!leaking) return;
    window.location.replace(
      `${location.pathname}${location.search}${location.hash}`,
    );
  }, [leaking, location.pathname, location.search, location.hash]);

  return null;
}
