import { ApiRequestError, getCSRFToken } from "@/lib/api/client";
import { getTelegramWebApp } from "./telegram-sdk";

export type TgContentPolicy =
  "notify_only" | "summary" | "full_body" | "allow_send";

export type TgPolicyOp = "action" | "summarize" | "read" | "send";

export function tgPolicyAllows(
  policy: TgContentPolicy | string | undefined,
  op: TgPolicyOp,
): boolean {
  if (!policy) return true;
  switch (op) {
    case "action":
      return (
        policy === "notify_only" ||
        policy === "summary" ||
        policy === "full_body" ||
        policy === "allow_send"
      );
    case "summarize":
      return (
        policy === "summary" ||
        policy === "full_body" ||
        policy === "allow_send"
      );
    case "read":
      return policy === "full_body" || policy === "allow_send";
    case "send":
      return policy === "allow_send";
    default:
      return false;
  }
}

export interface TgMailboxBinding {
  id: number;
  tenant_id: number;
  mailbox_id: number;
  mailbox_address: string;
  telegram_chat_id: number;
  telegram_username?: string;
  locale: string;
  is_default: boolean;
  notify_enabled: boolean;
  auto_summary_on_match: boolean;
  content_policy?: TgContentPolicy;
  filters?: {
    senders: string[];
    folders: string[];
  };
}

export interface TgAuthResponse {
  token: string;
  expires_at: string;
  bot_username?: string;
  ops_authorized?: boolean;
  content_policy?: TgContentPolicy;
  telegram_user: {
    id: number;
    username?: string;
    first_name?: string;
    last_name?: string;
    language_code?: string;
  };
  bindings: TgMailboxBinding[];
}

export interface TgBindPreviewResponse {
  mode: "credentials" | "token";
  kind: "mailbox" | "panel";
  confirm_token?: string;
  mailbox_id?: number;
  mailbox_address?: string;
  email?: string;
  display_name?: string;
  expires_at: string;
}

export interface TgFolder {
  name: string;
  delimiter?: string;
  flags?: string[];
  unread?: number;
  unseen?: number;
  total?: number;
  messages?: number;
}

export interface TgMessageItem {
  mailbox_id?: number;
  mailbox_address?: string;
  folder?: string;
  uid: number;
  uid_validity?: number;
  subject: string;
  from: string;
  to?: string;
  snippet?: string;
  unread: boolean;
  flagged: boolean;
  has_attachments: boolean;
  date?: string;
}

export interface TgMessageListResponse {
  mailbox_id: number;
  mailbox_address: string;
  folder: string;
  total: number;
  has_more: boolean;
  messages: TgMessageItem[];
}

export interface TgUnifiedMessageListResponse {
  total: number;
  has_more: boolean;
  mailboxes_count: number;
  messages: TgMessageItem[];
}

export interface TgAttachmentMeta {
  part_id?: string;
  filename: string;
  content_type?: string;
  size_bytes: number;
}

export interface TgMessageDetail {
  tenant_id: number;
  mailbox_id: number;
  folder: string;
  uid: number;
  uid_validity: number;
  subject: string;
  from: { name?: string; email: string }[];
  to?: { name?: string; email: string }[];
  cc?: { name?: string; email: string }[];
  reply_to?: { name?: string; email: string }[];
  date?: string;
  message_id?: string;
  text: string;
  html?: string;
  has_remote_images?: boolean;
  remote_images_loaded?: boolean;
  unread?: boolean;
  flagged?: boolean;
  attachments?: TgAttachmentMeta[];
}

export interface TgMailboxPreferences {
  allow_all_remote_images: boolean;
  trusted_image_senders: string[];
  signature_text: string;
  quota_used_bytes: number;
  quota_limit_bytes: number;
}

export interface TgSummarizeResponse {
  summary_text?: string;
  summary?: unknown;
  model?: string;
}

export interface TgContactItem {
  email: string;
  display_name?: string;
  use_count: number;
}

export interface TgOpsStatus {
  queue_depth: number;
  deferred_count: number;
  last_backup_status: string;
  last_backup_at?: string;
  last_backup_bytes?: number;
  last_backup_duration_ms?: number;
  last_backup_error?: string;
  service_health?: Record<string, string>;
  domains?: number;
  mailboxes?: number;
  aliases?: number;
  admins?: number;
  tg_bindings?: number;
  mailbox_storage_bytes?: number;
  mailbox_quota_bytes?: number;
  delivery_24h?: {
    sent: number;
    deferred: number;
    bounced: number;
  };
  tls_certs?: {
    total: number;
    expiring_soon: number;
    error_count: number;
    next_expiry_at?: string;
  };
  outbox_pending?: number;
  outbox_failed?: number;
  checked_at?: string;
}

export interface TgSendAttachment {
  filename: string;
  content_type: string;
  content_base64: string;
}

export type TgMailAction =
  "read" | "unread" | "star" | "unstar" | "archive" | "spam" | "delete";

let tgToken = "";
let reauthPromise: Promise<boolean> | null = null;

export function setTgToken(tok: string): void {
  tgToken = tok;
}

export function getTgToken(): string {
  return tgToken;
}

async function trySilentReauth(): Promise<boolean> {
  if (reauthPromise) return reauthPromise;
  const initData = getTelegramWebApp()?.initData?.trim() ?? "";
  if (!initData) return false;
  reauthPromise = (async () => {
    try {
      const auth = await authenticateMiniApp(initData);
      if (auth?.token) {
        tgToken = auth.token;
        return true;
      }
      return false;
    } catch {
      return false;
    } finally {
      reauthPromise = null;
    }
  })();
  return reauthPromise;
}

async function tgFetch<T>(
  path: string,
  options: {
    method?: string;
    body?: unknown;
    auth?: boolean;
    _retried?: boolean;
  } = {},
): Promise<T> {
  const method = options.method ?? "GET";
  const headers: Record<string, string> = {
    Accept: "application/json",
  };
  if (options.body !== undefined) {
    headers["Content-Type"] = "application/json";
  }
  const csrf = getCSRFToken();
  if (csrf && method !== "GET") {
    headers["X-CSRF-Token"] = csrf;
  }
  if (options.auth !== false && tgToken) {
    headers.Authorization = `Bearer ${tgToken}`;
  }
  const res = await fetch(path, {
    method,
    headers,
    credentials: "include",
    body: options.body !== undefined ? JSON.stringify(options.body) : undefined,
    cache: "no-store",
  });
  if (res.status === 401 && options.auth !== false && !options._retried) {
    const refreshed = await trySilentReauth();
    if (refreshed) {
      return tgFetch<T>(path, { ...options, _retried: true });
    }
  }
  if (!res.ok) {
    let code = `HTTP_${res.status}`;
    let message = code;
    try {
      const payload = (await res.json()) as {
        error?: { code?: string; message?: string };
      };
      if (payload?.error?.code) code = payload.error.code;
      if (payload?.error?.message) message = payload.error.message;
    } catch {
      // ignore json parse error
    }
    throw new ApiRequestError(res.status, { error: { code, message } });
  }
  return (await res.json()) as T;
}

export function authenticateMiniApp(initData: string): Promise<TgAuthResponse> {
  return tgFetch<TgAuthResponse>("/api/v1/tg-app/auth", {
    method: "POST",
    body: { init_data: initData },
    auth: false,
  });
}

export function getTgOpsStatus(): Promise<TgOpsStatus> {
  return tgFetch<TgOpsStatus>("/api/v1/tg-app/ops/status");
}

export function previewMailboxBind(payload: {
  bind_token?: string;
  email?: string;
  password?: string;
  totp_code?: string;
}): Promise<TgBindPreviewResponse> {
  return tgFetch<TgBindPreviewResponse>("/api/v1/tg-app/bind/preview", {
    method: "POST",
    body: payload,
  });
}

export function confirmMailboxBind(payload: {
  bind_token?: string;
  confirm_token?: string;
}): Promise<{ kind: string; binding?: TgMailboxBinding }> {
  return tgFetch("/api/v1/tg-app/bind/confirm", {
    method: "POST",
    body: payload,
  });
}

export function updateTgBinding(
  mailboxId: number,
  patch: {
    notify_enabled?: boolean;
    is_default?: boolean;
    auto_summary_on_match?: boolean;
    filters?: { senders: string[]; folders: string[] };
  },
): Promise<{ binding: TgMailboxBinding }> {
  return tgFetch(`/api/v1/tg-app/bindings/${mailboxId}`, {
    method: "PATCH",
    body: patch,
  });
}

export function deleteTgBinding(
  mailboxId: number,
): Promise<{ status: string }> {
  return tgFetch(`/api/v1/tg-app/bindings/${mailboxId}`, {
    method: "DELETE",
  });
}

export function listTgFolders(
  mailboxId: number,
): Promise<{ folders: TgFolder[] }> {
  return tgFetch(`/api/v1/tg-app/mailboxes/${mailboxId}/folders`);
}

export function listTgMessages(
  mailboxId: number,
  params: {
    folder?: string;
    unread_only?: boolean;
    starred_only?: boolean;
    q?: string;
    limit?: number;
    offset?: number;
  } = {},
): Promise<TgMessageListResponse> {
  const sp = new URLSearchParams();
  if (params.folder) sp.set("folder", params.folder);
  if (params.unread_only) sp.set("unread_only", "true");
  if (params.starred_only) sp.set("starred_only", "true");
  if (params.q) sp.set("q", params.q);
  if (params.limit) sp.set("limit", String(params.limit));
  if (params.offset) sp.set("offset", String(params.offset));
  return tgFetch(
    `/api/v1/tg-app/mailboxes/${mailboxId}/messages?${sp.toString()}`,
  );
}

export function listTgUnifiedMessages(
  params: {
    unread_only?: boolean;
    starred_only?: boolean;
    q?: string;
    limit?: number;
  } = {},
): Promise<TgUnifiedMessageListResponse> {
  const sp = new URLSearchParams();
  if (params.unread_only) sp.set("unread_only", "true");
  if (params.starred_only) sp.set("starred_only", "true");
  if (params.q) sp.set("q", params.q);
  if (params.limit) sp.set("limit", String(params.limit));
  return tgFetch(`/api/v1/tg-app/messages/unified?${sp.toString()}`);
}

export function readTgMessage(
  mailboxId: number,
  uid: number,
  folder = "INBOX",
  opts: {
    loadImages?: boolean;
    markSeen?: boolean;
    theme?: "light" | "dark";
  } = {},
): Promise<TgMessageDetail> {
  const sp = new URLSearchParams();
  sp.set("folder", folder);
  if (opts.loadImages === true) sp.set("load_images", "1");
  else if (opts.loadImages === false) sp.set("load_images", "0");
  if (opts.markSeen === false) sp.set("mark_seen", "0");
  if (opts.theme) sp.set("theme", opts.theme);
  return tgFetch(
    `/api/v1/tg-app/mailboxes/${mailboxId}/messages/${uid}?${sp.toString()}`,
  );
}

export function getTgMailboxPreferences(
  mailboxId: number,
): Promise<TgMailboxPreferences> {
  return tgFetch(`/api/v1/tg-app/mailboxes/${mailboxId}/preferences`);
}

export function updateTgMailboxPreferences(
  mailboxId: number,
  patch: {
    allow_all_remote_images?: boolean;
    add_trusted_sender?: string;
    remove_trusted_sender?: string;
  },
): Promise<TgMailboxPreferences> {
  return tgFetch(`/api/v1/tg-app/mailboxes/${mailboxId}/preferences`, {
    method: "PATCH",
    body: patch,
  });
}

export function moveTgMessage(
  mailboxId: number,
  uid: number,
  folder: string,
  targetFolder: string,
): Promise<{ status: string }> {
  return tgFetch(`/api/v1/tg-app/mailboxes/${mailboxId}/messages/${uid}/move`, {
    method: "POST",
    body: { folder, target_folder: targetFolder },
  });
}

export function summarizeTgMessage(
  mailboxId: number,
  uid: number,
  folder = "INBOX",
): Promise<TgSummarizeResponse> {
  return tgFetch(
    `/api/v1/tg-app/mailboxes/${mailboxId}/messages/${uid}/summarize?folder=${encodeURIComponent(folder)}`,
    { method: "POST", body: {} },
  );
}

export function performTgMailAction(
  mailboxId: number,
  uid: number,
  folder: string,
  action: TgMailAction,
): Promise<{ status: string }> {
  return tgFetch(
    `/api/v1/tg-app/mailboxes/${mailboxId}/messages/${uid}/action`,
    {
      method: "POST",
      body: { folder, action },
    },
  );
}

export function batchTgMailAction(
  mailboxId: number,
  folder: string,
  uids: number[],
  action: TgMailAction,
): Promise<{ status: string; count: number }> {
  return tgFetch(
    `/api/v1/tg-app/mailboxes/${mailboxId}/messages/batch-action`,
    {
      method: "POST",
      body: { folder, uids, action },
    },
  );
}

export function createTgAttachmentLink(
  mailboxId: number,
  uid: number,
  folder: string,
  partId: string,
): Promise<{ url: string; expires_at: string }> {
  return tgFetch(
    `/api/v1/tg-app/mailboxes/${mailboxId}/messages/${uid}/attachments/${encodeURIComponent(partId)}/link?folder=${encodeURIComponent(folder)}`,
    { method: "POST", body: {} },
  );
}

export function listTgContacts(
  mailboxId: number,
  q = "",
  limit = 12,
): Promise<{ contacts: TgContactItem[] }> {
  const sp = new URLSearchParams();
  if (q.trim()) sp.set("q", q.trim());
  sp.set("limit", String(limit));
  return tgFetch(
    `/api/v1/tg-app/mailboxes/${mailboxId}/contacts?${sp.toString()}`,
  );
}

export function sendTgMail(
  mailboxId: number,
  payload: {
    to: string[];
    cc?: string[];
    bcc?: string[];
    subject: string;
    body: string;
    in_reply_to?: string;
    references?: string;
    attachments?: TgSendAttachment[];
  },
): Promise<{ status: string; message_id?: string }> {
  return tgFetch(`/api/v1/tg-app/mailboxes/${mailboxId}/send`, {
    method: "POST",
    body: payload,
  });
}
