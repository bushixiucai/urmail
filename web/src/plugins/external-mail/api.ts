import { ApiRequestError } from "@/lib/api/client";
import { mailboxRequest } from "@/features/webmail/mailbox-api";
import type { ExternalProvider, ExternalTlsMode } from "./presets";

export type ExternalAuthStatus = "ok" | "reauth_required" | "error";

export interface ExternalMailStatus {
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

export interface ExternalAddress {
  name?: string;
  email: string;
}

export interface ExternalAccount {
  id: string;
  mailbox_id?: number;
  provider: ExternalProvider | string;
  email: string;
  display_name?: string;
  enabled: boolean;
  imap_host?: string;
  imap_port?: number;
  imap_tls_mode?: ExternalTlsMode | string;
  smtp_host?: string;
  smtp_port?: number;
  smtp_tls_mode?: ExternalTlsMode | string;
  username?: string;
  has_credentials?: boolean;
  auth_status?: ExternalAuthStatus | string;
  last_sync_unix?: number;
  last_error?: string;
}

export interface ExternalAccountInput {
  provider?: ExternalProvider | string;
  email: string;
  display_name?: string;
  enabled?: boolean;
  imap_host?: string;
  imap_port?: number;
  imap_tls_mode?: ExternalTlsMode | string;
  smtp_host?: string;
  smtp_port?: number;
  smtp_tls_mode?: ExternalTlsMode | string;
  username?: string;
  password?: string;
}

export interface ExternalAccountTestResult {
  ok: boolean;
  imap_ok?: boolean;
  smtp_ok?: boolean;
  error?: string;
  message?: string;
}

export interface ExternalFolder {
  id: string;
  name: string;
  delimiter?: string;
  special_use?: string;
  flags?: string[];
  unread_count: number;
  total_count: number;
  uid_validity?: number;
}

export interface ExternalAttachmentMeta {
  part_id: string;
  filename: string;
  content_type: string;
  size_bytes: number;
  content_id?: string;
  inline?: boolean;
}

export interface ExternalMessageSummary {
  linked_account_id?: number;
  account_id?: string;
  provider?: string;
  account_email?: string;
  provider_native_id: string;
  thread_id?: string;
  folder_labels?: string[];
  subject: string;
  from?: ExternalAddress[];
  to?: ExternalAddress[];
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

export interface ExternalMessageDetail extends ExternalMessageSummary {
  cc?: ExternalAddress[];
  bcc?: ExternalAddress[];
  reply_to?: ExternalAddress[];
  text_body?: string;
  html_body?: string;
  attachments?: ExternalAttachmentMeta[];
}

export interface ExternalUnifiedMessage extends ExternalMessageSummary {
  account_id: string;
  provider: string;
  account_email: string;
  sort_unix: number;
}

export interface ExternalUnifiedInboxResponse {
  messages: ExternalUnifiedMessage[];
  total: number;
  has_more: boolean;
}

export interface ExternalListMessagesResponse {
  messages: ExternalMessageSummary[];
  next_cursor?: string;
  total: number;
}

export interface ExternalOutgoingAttachment {
  filename: string;
  content_type: string;
  content_b64: string;
}

export interface ExternalSendMessagePayload {
  from?: string;
  to: string[];
  cc?: string[];
  bcc?: string[];
  subject: string;
  text_body?: string;
  html_body?: string;
  in_reply_to?: string;
  attachments?: ExternalOutgoingAttachment[];
}

export function resolveExternalAuthStatus(
  account: ExternalAccount,
): ExternalAuthStatus {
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

export async function getExternalStatus(): Promise<ExternalMailStatus> {
  try {
    const res = await mailboxRequest<ExternalMailStatus>(
      "/api/v1/mailbox/external/status",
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

export async function listExternalAccounts(): Promise<ExternalAccount[]> {
  const res = await mailboxRequest<{ accounts?: ExternalAccount[] }>(
    "/api/v1/mailbox/external/accounts",
  );
  return res.accounts ?? [];
}

export async function testExternalAccount(
  payload: ExternalAccountInput,
): Promise<ExternalAccountTestResult> {
  return mailboxRequest<ExternalAccountTestResult>(
    "/api/v1/mailbox/external/accounts/test",
    {
      method: "POST",
      body: payload,
    },
  );
}

export async function createExternalAccount(
  payload: ExternalAccountInput,
): Promise<ExternalAccount> {
  const res = await mailboxRequest<{ account?: ExternalAccount } & ExternalAccount>(
    "/api/v1/mailbox/external/accounts",
    {
      method: "POST",
      body: payload,
    },
  );
  return res.account ?? res;
}

export async function updateExternalAccount(
  id: string,
  payload: Partial<ExternalAccountInput>,
): Promise<ExternalAccount> {
  const res = await mailboxRequest<{ account?: ExternalAccount } & ExternalAccount>(
    `/api/v1/mailbox/external/accounts/${encodeURIComponent(id)}`,
    {
      method: "PATCH",
      body: payload,
    },
  );
  return res.account ?? res;
}

export async function deleteExternalAccount(id: string): Promise<void> {
  await mailboxRequest<{ ok?: boolean }>(
    `/api/v1/mailbox/external/accounts/${encodeURIComponent(id)}`,
    {
      method: "DELETE",
    },
  );
}

export async function syncExternalAccount(
  id: string,
): Promise<{ ok: boolean; synced?: number; error?: string }> {
  return mailboxRequest<{ ok: boolean; synced?: number; error?: string }>(
    `/api/v1/mailbox/external/accounts/${encodeURIComponent(id)}/sync`,
    {
      method: "POST",
    },
  );
}

export async function startExternalOAuth(
  provider: "gmail" | "msgraph",
  redirectUri?: string,
): Promise<{ auth_url: string; state?: string }> {
  return mailboxRequest<{ auth_url: string; state?: string }>(
    "/api/v1/mailbox/external/oauth/start",
    {
      method: "POST",
      body: {
        provider,
        ...(redirectUri ? { redirect_uri: redirectUri } : {}),
      },
    },
  );
}

export async function completeExternalOAuth(
  code: string,
  state: string,
): Promise<{ account: ExternalAccount }> {
  return mailboxRequest<{ account: ExternalAccount }>(
    "/api/v1/mailbox/external/oauth/callback",
    {
      method: "POST",
      body: { code, state },
    },
  );
}

export async function listExternalFolders(
  accountId: string,
): Promise<ExternalFolder[]> {
  const res = await mailboxRequest<{ folders?: ExternalFolder[] }>(
    `/api/v1/mailbox/external/accounts/${encodeURIComponent(accountId)}/folders`,
  );
  return res.folders ?? [];
}

export async function listExternalMessages(
  accountId: string,
  params: {
    folder?: string;
    q?: string;
    cursor?: string;
    limit?: number;
    offset?: number;
  } = {},
): Promise<ExternalListMessagesResponse> {
  const search = new URLSearchParams();
  if (params.folder) search.set("folder", params.folder);
  if (params.q) search.set("q", params.q);
  if (params.cursor) search.set("cursor", params.cursor);
  if (params.limit != null) search.set("limit", String(params.limit));
  if (params.offset != null) search.set("offset", String(params.offset));
  const qs = search.toString();
  const res = await mailboxRequest<ExternalListMessagesResponse>(
    `/api/v1/mailbox/external/accounts/${encodeURIComponent(accountId)}/messages${qs ? `?${qs}` : ""}`,
  );
  return {
    messages: res.messages ?? [],
    next_cursor: res.next_cursor,
    total: res.total ?? 0,
  };
}

export async function getExternalMessage(
  accountId: string,
  msgId: string,
): Promise<{ message: ExternalMessageDetail; cached?: boolean }> {
  return mailboxRequest<{ message: ExternalMessageDetail; cached?: boolean }>(
    `/api/v1/mailbox/external/accounts/${encodeURIComponent(accountId)}/messages/${encodeURIComponent(msgId)}`,
  );
}

export function getExternalAttachmentUrl(
  accountId: string,
  msgId: string,
  partId: string,
): string {
  return `/api/v1/mailbox/external/accounts/${encodeURIComponent(accountId)}/messages/${encodeURIComponent(msgId)}/attachments/${encodeURIComponent(partId)}`;
}

export async function markExternalRead(
  accountId: string,
  ids: string[],
  read: boolean,
): Promise<void> {
  await mailboxRequest<{ ok?: boolean }>(
    `/api/v1/mailbox/external/accounts/${encodeURIComponent(accountId)}/messages/read`,
    {
      method: "POST",
      body: { ids, read },
    },
  );
}

export async function markExternalStarred(
  accountId: string,
  ids: string[],
  starred: boolean,
): Promise<void> {
  await mailboxRequest<{ ok?: boolean }>(
    `/api/v1/mailbox/external/accounts/${encodeURIComponent(accountId)}/messages/star`,
    {
      method: "POST",
      body: { ids, starred },
    },
  );
}

export async function deleteExternalMessages(
  accountId: string,
  ids: string[],
): Promise<void> {
  await mailboxRequest<{ ok?: boolean }>(
    `/api/v1/mailbox/external/accounts/${encodeURIComponent(accountId)}/messages/delete`,
    {
      method: "POST",
      body: { ids },
    },
  );
}

export async function sendExternalMessage(
  accountId: string,
  payload: ExternalSendMessagePayload,
): Promise<void> {
  await mailboxRequest<{ ok?: boolean }>(
    `/api/v1/mailbox/external/accounts/${encodeURIComponent(accountId)}/send`,
    {
      method: "POST",
      body: payload,
    },
  );
}

export async function getUnifiedExternalInbox(
  params: {
    folder?: string;
    q?: string;
    limit?: number;
    offset?: number;
  } = {},
): Promise<ExternalUnifiedInboxResponse> {
  const search = new URLSearchParams();
  if (params.folder) search.set("folder", params.folder);
  if (params.q) search.set("q", params.q);
  if (params.limit != null) search.set("limit", String(params.limit));
  if (params.offset != null) search.set("offset", String(params.offset));
  const qs = search.toString();
  const res = await mailboxRequest<ExternalUnifiedInboxResponse>(
    `/api/v1/mailbox/external/unified-inbox${qs ? `?${qs}` : ""}`,
  );
  return {
    messages: res.messages ?? [],
    total: res.total ?? 0,
    has_more: Boolean(res.has_more),
  };
}
