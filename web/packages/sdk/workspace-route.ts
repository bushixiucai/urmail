/**
 * Returns true when the pathname belongs to the workspace surface, the only
 * route family in which same-origin extension ESM is allowed to execute.
 */
export function isWorkspaceRoute(pathname?: string): boolean {
  const path =
    pathname ??
    (typeof window !== "undefined" ? window.location.pathname : "/");
  return path === "/workspace" || path.startsWith("/workspace/");
}
