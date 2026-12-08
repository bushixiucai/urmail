export const loadConsoleLayout = () => import("@/app/layouts/console-layout");

export const loadWorkspaceShell = () =>
  import("@/features/workspace/workspace-shell");

export function prefetchConsoleShell(): void {
  void loadConsoleLayout().catch(() => {});
}

export function prefetchWorkspaceShell(): void {
  void loadWorkspaceShell().catch(() => {});
}
