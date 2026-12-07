import { ApiRequestError } from "@/lib/api/client";
import { mailboxRequest } from "@/features/webmail/mailbox-api";
import {
  fetchMailboxPluginCapabilities,
  isCapabilityAvailable,
} from "../registry";
import type { MailSourceProvider, MailSourceTlsMode } from "./presets";

export const MAIL_SOURCE_CAPABILITY = "mail.source@1";
const MAIL_SOURCE_CAPABILITY_BASE = `/api/v1/mailbox/capabilities/${MAIL_SOURCE_CAPABILITY}`;

export type MailSourceAccountAuthStatus = "ok" | "reauth_required" | "error";

export interface MailSourceStatus {
  enabled: boolean;
  allow_user_binding: boolean;
  max_accounts_per_mailbox?: number;
  google_oauth_enabled?: boolean;
  msgraph_oauth_enabled?: boolean;
  oauth_providers?: {
    gmail?: boolean;
    msgraph?: boolean;
  };
  sync_interval_seconds?: number;
  sync_window_days?: number;
}

export interface MailSourceApiAddress {
  name?: string;
  email: string;
}

export interface MailSourceApiAccount {
  id: string;
  mailbox_id?: number;
  provider: MailSourceProvider | string;
  email: string;
  display_name?: string;
  enabled: boolean;
  imap_host?: string;
  imap_port?: number;
  imap_tls_mode?: MailSourceTlsMode | string;
  smtp_host?: string;
  smtp_port?: number;
  smtp_tls_mode?: MailSourceTlsMode | string;
  username?: string;
  has_credentials?: boolean;
  auth_status?: MailSourceAccountAuthStatus | string;
  last_sync_unix?: number;
  last_error?: string;
}

export interface MailSourceAccountInput {
  provider?: MailSourceProvider | string;
  email: string;
  display_name?: string;
  enabled?: boolean;
  imap_host?: string;
  imap_port?: number;
  imap_tls_mode?: MailSourceTlsMode | string;
  smtp_host?: string;
  smtp_port?: number;
  smtp_tls_mode?: MailSourceTlsMode | string;
  username?: string;
  password?: string;
}

export interface MailSourceAccountTestResult {
  ok: boolean;
  imap_ok?: boolean;
  smtp_ok?: boolean;
  error?: string;
  message?: string;
}

export interface MailSourceApiFolder {
  id: string;
  name: string;
  delimiter?: string;
  special_use?: string;
  flags?: string[];
  unread_count: number;
  total_count: number;
  uid_validity?: number;
}

export interface MailSourceApiAttachmentMeta {
  part_id: string;
  filename: string;
  content_type: string;
  size_bytes: number;
  content_id?: string;
  inline?: boolean;
}

export interface MailSourceApiMessageSummary {
  linked_account_id?: number;
  account_id?: string;
  provider?: string;
  account_email?: string;
  provider_native_id: string;
  thread_id?: string;
  folder_labels?: string[];
  subject: string;
  from?: MailSourceApiAddress[];
  to?: MailSourceApiAddress[];
  snippet?: string;
  flags?: string[];
  read: boolean;
  starred: boolean;
  has_attachments: boolean;
  size_bytes: number;
  date?: string;
  internal_date?: string;
  message_id?: string;
  in_reply_to?: string;
  uid_validity?: number;
}

export interface MailSourceApiMessageDetail extends MailSourceApiMessageSummary {
  cc?: MailSourceApiAddress[];
  bcc?: MailSourceApiAddress[];
  reply_to?: MailSourceApiAddress[];
  text_body?: string;
  html_body?: string;
  attachments?: MailSourceApiAttachmentMeta[];
}

export interface MailSourceUnifiedMessage extends MailSourceApiMessageSummary {
  account_id: string;
  provider: string;
  account_email: string;
  sort_unix: number;
}

export interface MailSourceUnifiedInboxResponse {
  messages: MailSourceUnifiedMessage[];
  total: number;
  has_more: boolean;
}

export interface MailSourceListMessagesResponse {
  messages: MailSourceApiMessageSummary[];
  next_cursor?: string;
  total: number;
}

export interface MailSourceOutgoingAttachment {
  filename: string;
  content_type: string;
  content_b64: string;
}

export interface MailSourceSendMessagePayload {
  from?: string;
  to: string[];
  cc?: string[];
  bcc?: string[];
  subject: string;
  text_body?: string;
  html_body?: string;
  in_reply_to?: string;
  attachments?: MailSourceOutgoingAttachment[];
}

export function resolveMailSourceAuthStatus(
  account: MailSourceApiAccount,
): MailSourceAccountAuthStatus {
  if (
    account.auth_status === "ok" ||
    account.auth_status === "reauth_required" ||
    account.auth_status === "error"
  ) {
    return account.auth_status;
  }
  const err = (account.last_error ?? "").toLowerCase();
  if (!err) return "ok";
  if (
    err.includes("reauth") ||
    err.includes("token") ||
    err.includes("oauth") ||
    err.includes("401") ||
    err.includes("unauthorized") ||
    err.includes("invalid_grant")
  ) {
    return "reauth_required";
  }
  return "error";
}

export async function getMailSourceStatus(): Promise<MailSourceStatus> {
  const capabilities = await fetchMailboxPluginCapabilities();
  if (!isCapabilityAvailable(capabilities, MAIL_SOURCE_CAPABILITY)) {
    return { enabled: false, allow_user_binding: false };
  }
  try {
    const res = await mailboxRequest<MailSourceStatus>(
      `${MAIL_SOURCE_CAPABILITY_BASE}/status`,
    );
    return {
      ...res,
      google_oauth_enabled: Boolean(
        res.google_oauth_enabled ?? res.oauth_providers?.gmail,
      ),
      msgraph_oauth_enabled: Boolean(
        res.msgraph_oauth_enabled ?? res.oauth_providers?.msgraph,
      ),
    };
  } catch (err) {
    if (
      err instanceof ApiRequestError &&
      (err.status === 404 || err.status === 503)
    ) {
      return { enabled: false, allow_user_binding: false };
    }
    throw err;
  }
}

export async function listMailSourceAccounts(): Promise<
  MailSourceApiAccount[]
> {
  const res = await mailboxRequest<{ accounts?: MailSourceApiAccount[] }>(
    `${MAIL_SOURCE_CAPABILITY_BASE}/accounts`,
  );
  return res.accounts ?? [];
}

export async function testMailSourceAccount(
  payload: MailSourceAccountInput,
): Promise<MailSourceAccountTestResult> {
  return mailboxRequest<MailSourceAccountTestResult>(
    `${MAIL_SOURCE_CAPABILITY_BASE}/accounts/test`,
    {
      method: "POST",
      body: payload,
    },
  );
}

export async function createMailSourceAccount(
  payload: MailSourceAccountInput,
): Promise<MailSourceApiAccount> {
  const res = await mailboxRequest<
    { account?: MailSourceApiAccount } & MailSourceApiAccount
  >(`${MAIL_SOURCE_CAPABILITY_BASE}/accounts`, {
    method: "POST",
    body: payload,
  });
  return res.account ?? res;
}

export async function updateMailSourceAccount(
  id: string,
  payload: Partial<MailSourceAccountInput>,
): Promise<MailSourceApiAccount> {
  const res = await mailboxRequest<
    { account?: MailSourceApiAccount } & MailSourceApiAccount
  >(`${MAIL_SOURCE_CAPABILITY_BASE}/accounts/${encodeURIComponent(id)}`, {
    method: "PATCH",
    body: payload,
  });
  return res.account ?? res;
}

export async function deleteMailSourceAccount(id: string): Promise<void> {
  await mailboxRequest<{ ok?: boolean }>(
    `${MAIL_SOURCE_CAPABILITY_BASE}/accounts/${encodeURIComponent(id)}`,
    {
      method: "DELETE",
    },
  );
}

export async function syncMailSourceAccount(
  id: string,
): Promise<{ ok: boolean; synced?: number; error?: string }> {
  return mailboxRequest<{ ok: boolean; synced?: number; error?: string }>(
    `${MAIL_SOURCE_CAPABILITY_BASE}/accounts/${encodeURIComponent(id)}/sync`,
    {
      method: "POST",
    },
  );
}

export async function startMailSourceOAuth(
  provider: "gmail" | "msgraph",
  redirectUri?: string,
): Promise<{ auth_url: string; state?: string }> {
  return mailboxRequest<{ auth_url: string; state?: string }>(
    `${MAIL_SOURCE_CAPABILITY_BASE}/oauth/start`,
    {
      method: "POST",
      body: {
        provider,
        ...(redirectUri ? { redirect_uri: redirectUri } : {}),
      },
    },
  );
}

export async function completeMailSourceOAuth(
  code: string,
  state: string,
  pluginOAuthId?: string,
): Promise<{ account: MailSourceApiAccount }> {
  return mailboxRequest<{ account: MailSourceApiAccount }>(
    `${MAIL_SOURCE_CAPABILITY_BASE}/oauth/callback`,
    {
      method: "POST",
      body: {
        code,
        state,
        ...(pluginOAuthId ? { plugin_oauth_id: pluginOAuthId } : {}),
      },
    },
  );
}

export async function listMailSourceFolders(
  accountId: string,
): Promise<MailSourceApiFolder[]> {
  const res = await mailboxRequest<{ folders?: MailSourceApiFolder[] }>(
    `${MAIL_SOURCE_CAPABILITY_BASE}/accounts/${encodeURIComponent(accountId)}/folders`,
  );
  return res.folders ?? [];
}

export async function listMailSourceMessages(
  accountId: string,
  params: {
    folder?: string;
    q?: string;
    cursor?: string;
    limit?: number;
    offset?: number;
    refresh?: boolean;
  } = {},
): Promise<MailSourceListMessagesResponse> {
  const search = new URLSearchParams();
  if (params.folder) search.set("folder", params.folder);
  if (params.q) search.set("q", params.q);
  if (params.cursor) search.set("cursor", params.cursor);
  if (params.limit != null) search.set("limit", String(params.limit));
  if (params.offset != null) search.set("offset", String(params.offset));
  if (params.refresh) search.set("refresh", "1");
  const qs = search.toString();
  const res = await mailboxRequest<MailSourceListMessagesResponse>(
    `${MAIL_SOURCE_CAPABILITY_BASE}/accounts/${encodeURIComponent(accountId)}/messages${qs ? `?${qs}` : ""}`,
  );
  return {
    messages: res.messages ?? [],
    next_cursor: res.next_cursor,
    total: res.total ?? 0,
  };
}

export async function getMailSourceMessage(
  accountId: string,
  msgId: string,
): Promise<{ message: MailSourceApiMessageDetail; cached?: boolean }> {
  return mailboxRequest<{
    message: MailSourceApiMessageDetail;
    cached?: boolean;
  }>(
    `${MAIL_SOURCE_CAPABILITY_BASE}/accounts/${encodeURIComponent(accountId)}/messages/${encodeURIComponent(msgId)}`,
  );
}

export function getMailSourceAttachmentUrl(
  accountId: string,
  msgId: string,
  partId: string,
): string {
  return `${MAIL_SOURCE_CAPABILITY_BASE}/accounts/${encodeURIComponent(accountId)}/messages/${encodeURIComponent(msgId)}/attachments/${encodeURIComponent(partId)}`;
}

export async function markMailSourceRead(
  accountId: string,
  ids: string[],
  read: boolean,
): Promise<void> {
  await mailboxRequest<{ ok?: boolean }>(
    `${MAIL_SOURCE_CAPABILITY_BASE}/accounts/${encodeURIComponent(accountId)}/messages/read`,
    {
      method: "POST",
      body: { ids, read },
    },
  );
}

export async function markMailSourceStarred(
  accountId: string,
  ids: string[],
  starred: boolean,
): Promise<void> {
  await mailboxRequest<{ ok?: boolean }>(
    `${MAIL_SOURCE_CAPABILITY_BASE}/accounts/${encodeURIComponent(accountId)}/messages/star`,
    {
      method: "POST",
      body: { ids, starred },
    },
  );
}

export async function deleteMailSourceMessages(
  accountId: string,
  ids: string[],
): Promise<void> {
  await mailboxRequest<{ ok?: boolean }>(
    `${MAIL_SOURCE_CAPABILITY_BASE}/accounts/${encodeURIComponent(accountId)}/messages/delete`,
    {
      method: "POST",
      body: { ids },
    },
  );
}

export async function sendMailSourceMessage(
  accountId: string,
  payload: MailSourceSendMessagePayload,
): Promise<void> {
  await mailboxRequest<{ ok?: boolean }>(
    `${MAIL_SOURCE_CAPABILITY_BASE}/accounts/${encodeURIComponent(accountId)}/send`,
    {
      method: "POST",
      body: payload,
    },
  );
}

export async function getUnifiedMailSourceInbox(
  params: {
    folder?: string;
    q?: string;
    unread_only?: boolean;
    starred_only?: boolean;
    limit?: number;
    offset?: number;
  } = {},
): Promise<MailSourceUnifiedInboxResponse> {
  const search = new URLSearchParams();
  if (params.folder) search.set("folder", params.folder);
  if (params.q) search.set("q", params.q);
  if (params.unread_only) search.set("unread_only", "true");
  if (params.starred_only) search.set("starred_only", "true");
  if (params.limit != null) search.set("limit", String(params.limit));
  if (params.offset != null) search.set("offset", String(params.offset));
  const qs = search.toString();
  const res = await mailboxRequest<MailSourceUnifiedInboxResponse>(
    `${MAIL_SOURCE_CAPABILITY_BASE}/unified-inbox${qs ? `?${qs}` : ""}`,
  );
  return {
    messages: res.messages ?? [],
    total: res.total ?? 0,
    has_more: Boolean(res.has_more),
  };
}
