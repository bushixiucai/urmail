import type { ReactNode } from "react";

export type MailSourceAuthStatus = "ok" | "reauth_required" | "error";

export interface MailSourceAccount {
  id: string;
  sourceId: string;
  email: string;
  displayName?: string;
  providerLabel?: string;
  authStatus: MailSourceAuthStatus;
  lastSyncUnix?: number;
  lastError?: string;
}

export interface MailSourceFolder {
  id: string;
  name: string;
  specialUse?: string;
  unreadCount: number;
  totalCount: number;
}

export interface MailSourceAddress {
  name?: string;
  email: string;
}

export interface MailSourceMessageSummary {
  accountId: string;
  sourceId: string;
  accountEmail?: string;
  id: string;
  subject: string;
  from?: MailSourceAddress[];
  to?: MailSourceAddress[];
  snippet?: string;
  read: boolean;
  starred: boolean;
  hasAttachments: boolean;
  date?: string;
  sortUnix: number;
  messageId?: string;
}

export interface MailSourceAttachment {
  partId: string;
  filename: string;
  contentType: string;
  sizeBytes: number;
}

export interface MailSourceMessageDetail extends MailSourceMessageSummary {
  cc?: MailSourceAddress[];
  bcc?: MailSourceAddress[];
  textBody?: string;
  htmlBody?: string;
  attachments?: MailSourceAttachment[];
}

export interface MailSourceSendPayload {
  from?: string;
  to: string[];
  cc?: string[];
  bcc?: string[];
  subject: string;
  textBody?: string;
  htmlBody?: string;
  inReplyTo?: string;
  attachments?: Array<{
    filename: string;
    contentType: string;
    contentBase64: string;
  }>;
}

export type ExtensionIconName = "mail-plus" | "plug" | "sparkles" | "settings";

export interface WebmailSettingsTabContribution {
  id: string;
  labelKey: string;
  fallbackLabel?: string;
  iconName?: ExtensionIconName;
  isVisible?: () => Promise<boolean> | boolean;
  render: () => ReactNode;
}

export interface MailSourceStatus {
  supportsUnifiedInbox?: boolean;
  allowUserBinding?: boolean;
  uiLabels?: Record<string, string>;
}

export interface WebmailMailSourceContribution {
  id: string;
  labelKey: string;
  fallbackLabel?: string;
  supportsComposeFrom?: boolean;
  settingsTabId?: string;
  getStatus?: () => Promise<MailSourceStatus>;
  canAddAccount?: () => Promise<boolean> | boolean;
  listAccounts: () => Promise<MailSourceAccount[]>;
  listFolders: (accountId: string) => Promise<MailSourceFolder[]>;
  listMessages: (
    accountId: string,
    params: {
      folder?: string;
      q?: string;
      cursor?: string;
      limit?: number;
      offset?: number;
      refresh?: boolean;
    },
  ) => Promise<{
    messages: MailSourceMessageSummary[];
    total: number;
    nextCursor?: string;
  }>;
  getUnifiedMessages?: (params: {
    q?: string;
    unreadOnly?: boolean;
    starredOnly?: boolean;
    limit?: number;
    offset?: number;
  }) => Promise<{
    messages: MailSourceMessageSummary[];
    total: number;
    hasMore?: boolean;
  }>;
  getMessage: (
    accountId: string,
    msgId: string,
  ) => Promise<MailSourceMessageDetail>;
  getAttachmentUrl: (
    accountId: string,
    msgId: string,
    partId: string,
  ) => string;
  markRead: (accountId: string, ids: string[], read: boolean) => Promise<void>;
  markStarred: (
    accountId: string,
    ids: string[],
    starred: boolean,
  ) => Promise<void>;
  deleteMessages: (accountId: string, ids: string[]) => Promise<void>;
  syncAccount?: (
    accountId: string,
  ) => Promise<{ ok: boolean; synced?: number; error?: string }>;
  sendMessage: (
    accountId: string,
    payload: MailSourceSendPayload,
  ) => Promise<void>;
}

export interface WebmailExtension {
  pluginId: string;
  capability?: string;
  settingsTabs?: WebmailSettingsTabContribution[];
  mailSources?: WebmailMailSourceContribution[];
  onMount?: () => void | (() => void);
}

export const UNIFIED_INBOX_VIEW = "__unified_inbox__";

export function sourceFolderKey(
  sourceId: string,
  accountId: string,
  folderId: string,
): string {
  return `__ext__:${encodeURIComponent(sourceId)}:${encodeURIComponent(accountId)}:${encodeURIComponent(folderId)}`;
}

export function parseSourceFolderKey(
  value: string,
): { sourceId: string; accountId: string; folderId: string } | null {
  if (!value.startsWith("__ext__:")) return null;
  const parts = value.slice("__ext__:".length).split(":");
  if (parts.length < 3) return null;
  try {
    return {
      sourceId: decodeURIComponent(parts[0]),
      accountId: decodeURIComponent(parts[1]),
      folderId: decodeURIComponent(parts.slice(2).join(":")),
    };
  } catch {
    return null;
  }
}
