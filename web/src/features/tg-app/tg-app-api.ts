import { ApiRequestError } from "@/lib/api/client";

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
  filters?: {
    senders: string[];
    folders: string[];
  };
}

export interface TgAuthResponse {
  token: string;
  expires_at: string;
  bot_username?: string;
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
  total?: number;
}

export interface TgMessageItem {
  uid: number;
  uid_validity?: number;
  subject: string;
  from: string;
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
  date?: string;
  message_id?: string;
  text: string;
  html?: string;
  unread?: boolean;
  flagged?: boolean;
  attachments?: TgAttachmentMeta[];
}

export interface TgSummarizeResponse {
  summary_text?: string;
  summary?: unknown;
  model?: string;
}

let tgToken = "";

export function setTgToken(tok: string): void {
  tgToken = tok;
}

export function getTgToken(): string {
  return tgToken;
}

async function tgFetch<T>(
  path: string,
  options: { method?: string; body?: unknown; auth?: boolean } = {},
): Promise<T> {
  const headers: Record<string, string> = {
    Accept: "application/json",
  };
  if (options.body !== undefined) {
    headers["Content-Type"] = "application/json";
  }
  if (options.auth !== false && tgToken) {
    headers.Authorization = `Bearer ${tgToken}`;
  }
  const res = await fetch(path, {
    method: options.method ?? "GET",
    headers,
    body: options.body !== undefined ? JSON.stringify(options.body) : undefined,
    cache: "no-store",
  });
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

export function deleteTgBinding(mailboxId: number): Promise<{ status: string }> {
  return tgFetch(`/api/v1/tg-app/bindings/${mailboxId}`, {
    method: "DELETE",
  });
}

export function listTgFolders(mailboxId: number): Promise<{ folders: TgFolder[] }> {
  return tgFetch(`/api/v1/tg-app/mailboxes/${mailboxId}/folders`);
}

export function listTgMessages(
  mailboxId: number,
  params: { folder?: string; unread_only?: boolean; q?: string; limit?: number; offset?: number } = {},
): Promise<TgMessageListResponse> {
  const sp = new URLSearchParams();
  if (params.folder) sp.set("folder", params.folder);
  if (params.unread_only) sp.set("unread_only", "true");
  if (params.q) sp.set("q", params.q);
  if (params.limit) sp.set("limit", String(params.limit));
  if (params.offset) sp.set("offset", String(params.offset));
  return tgFetch(`/api/v1/tg-app/mailboxes/${mailboxId}/messages?${sp.toString()}`);
}

export function readTgMessage(
  mailboxId: number,
  uid: number,
  folder = "INBOX",
): Promise<TgMessageDetail> {
  return tgFetch(
    `/api/v1/tg-app/mailboxes/${mailboxId}/messages/${uid}?folder=${encodeURIComponent(folder)}`,
  );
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
  action: "read" | "unread" | "star" | "unstar" | "archive" | "spam" | "delete",
): Promise<{ status: string }> {
  return tgFetch(`/api/v1/tg-app/mailboxes/${mailboxId}/messages/${uid}/action`, {
    method: "POST",
    body: { folder, action },
  });
}

export function sendTgMail(
  mailboxId: number,
  payload: { to: string[]; cc?: string[]; subject: string; body: string; in_reply_to?: string },
): Promise<{ status: string; message_id?: string }> {
  return tgFetch(`/api/v1/tg-app/mailboxes/${mailboxId}/send`, {
    method: "POST",
    body: payload,
  });
}

export async function downloadTgAttachment(
  mailboxId: number,
  uid: number,
  folder: string,
  partId: string,
  filename: string,
): Promise<void> {
  const res = await fetch(
    `/api/v1/tg-app/mailboxes/${mailboxId}/messages/${uid}/attachments/${encodeURIComponent(partId)}?folder=${encodeURIComponent(folder)}`,
    {
      headers: tgToken ? { Authorization: `Bearer ${tgToken}` } : {},
    },
  );
  if (!res.ok) throw new Error(`HTTP ${res.status}`);
  const blob = await res.blob();
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = filename || "attachment";
  document.body.appendChild(a);
  a.click();
  a.remove();
  URL.revokeObjectURL(url);
}
