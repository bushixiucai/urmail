/**
 * Shared React Query keys for unified Workspace cache coherence across
 * Home, Shell badges, Mail, Calendar, Tasks, Notes, Quota, and Apps.
 */
export const workspaceKeys = {
  all: ["workspace"] as const,
  foldersAll: ["workspace", "folders"] as const,
  folders: (scope: string) => ["workspace", "folders", scope] as const,
  recentMail: (scope: string) => ["workspace", "recent-mail", scope] as const,
  quota: (scope: string) => ["workspace", "quota", scope] as const,
  tasks: (scope: string) => ["workspace", "tasks", scope] as const,
  noteSpaces: (scope: string) => ["workspace", "note-spaces", scope] as const,
  notesBySpace: (scope: string, spaceId: number) =>
    ["workspace", "notes", scope, spaceId] as const,
  recentNotes: (scope: string, limit = 5) =>
    ["workspace", "notes-recent", scope, limit] as const,
  events: (scope: string, startISO?: string, endISO?: string) =>
    startISO && endISO
      ? (["workspace", "events", scope, startISO, endISO] as const)
      : (["workspace", "events", scope] as const),
  appContributions: (scope: string) =>
    ["workspace", "app-contributions", scope.toLowerCase()] as const,
  apps: (scope: string) => ["workspace", "apps", scope] as const,
  mcpConfirmations: (scope: string) =>
    ["workspace", "mcp-confirmations", scope] as const,
};
