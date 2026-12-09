import { useMemo } from "react";
import { useWorkspaceTheme } from "@/features/workspace/workspace-shell";
import type {
  MailSourceAccount,
  MailSourceFolder,
  MailSourceMessageDetail,
  MailSourceMessageSummary,
  MailSourceSendPayload,
  WebmailMailSourceContribution,
} from "@/features/webmail-next/extensions/types";
import {
  buildCapabilityUrl,
  callCapability,
  getCapabilityProviders,
} from "./capability-client";

const MAIL_SOURCE_CAP = "mail.source@1";

interface RawAccount {
  id: string;
  email: string;
  display_name?: string;
  provider?: string;
  provider_label?: string;
  auth_status?: string;
  last_sync_unix?: number;
  last_error?: string;
}

interface RawFolder {
  id?: string;
  name: string;
  special_use?: string;
  unread_count?: number;
  total_count?: number;
}

interface RawAddress {
  name?: string;
  email: string;
}

interface RawMessageSummary {
  account_id?: string;
  account_email?: string;
  id: string;
  subject?: string;
  from?: RawAddress[];
  to?: RawAddress[];
  snippet?: string;
  read?: boolean;
  starred?: boolean;
  has_attachments?: boolean;
  date?: string;
  sort_unix?: number;
  message_id?: string;
}

interface RawMessageDetail extends RawMessageSummary {
  cc?: RawAddress[];
  bcc?: RawAddress[];
  text_body?: string;
  html_body?: string;
  attachments?: Array<{
    part_id: string;
    filename: string;
    content_type: string;
    size_bytes: number;
  }>;
}

function mapSummary(
  sourceId: string,
  fallbackAccountId: string,
  raw: RawMessageSummary,
): MailSourceMessageSummary {
  return {
    accountId: raw.account_id || fallbackAccountId,
    sourceId,
    accountEmail: raw.account_email,
    id: raw.id,
    subject: raw.subject ?? "",
    from: raw.from,
    to: raw.to,
    snippet: raw.snippet,
    read: Boolean(raw.read),
    starred: Boolean(raw.starred),
    hasAttachments: Boolean(raw.has_attachments),
    date: raw.date,
    sortUnix: raw.sort_unix ?? 0,
    messageId: raw.message_id,
  };
}

export function createCapabilityMailSource(
  providerId: string,
): WebmailMailSourceContribution {
  return {
    id: providerId,
    labelKey: `plugin.${providerId}.name`,
    fallbackLabel: providerId,
    supportsComposeFrom: true,
    settingsTabId: `plugin:${providerId}`,
    async getStatus() {
      try {
        const res = await callCapability<{
          supports_unified_inbox?: boolean;
          allow_user_binding?: boolean;
          ui_labels?: Record<string, string>;
        }>(MAIL_SOURCE_CAP, "/status", { provider: providerId });
        return {
          supportsUnifiedInbox: res?.supports_unified_inbox !== false,
          allowUserBinding: res?.allow_user_binding !== false,
          uiLabels:
            res?.ui_labels && typeof res.ui_labels === "object"
              ? res.ui_labels
              : undefined,
        };
      } catch {
        return { supportsUnifiedInbox: false, allowUserBinding: false };
      }
    },
    async canAddAccount() {
      try {
        const res = await callCapability<{ allow_user_binding?: boolean }>(
          MAIL_SOURCE_CAP,
          "/status",
          { provider: providerId },
        );
        return res?.allow_user_binding !== false;
      } catch {
        return false;
      }
    },
    async listAccounts(): Promise<MailSourceAccount[]> {
      const res = await callCapability<{ accounts?: RawAccount[] }>(
        MAIL_SOURCE_CAP,
        "/accounts",
        { provider: providerId },
      );
      return (res?.accounts ?? []).map((a) => ({
        id: a.id,
        sourceId: providerId,
        email: a.email,
        displayName: a.display_name,
        providerLabel: a.provider_label ?? a.provider,
        authStatus:
          a.auth_status === "reauth_required"
            ? "reauth_required"
            : a.auth_status === "error"
              ? "error"
              : "ok",
        lastSyncUnix: a.last_sync_unix,
        lastError: a.last_error,
      }));
    },
    async listFolders(accountId: string): Promise<MailSourceFolder[]> {
      const res = await callCapability<{ folders?: RawFolder[] }>(
        MAIL_SOURCE_CAP,
        `/accounts/${encodeURIComponent(accountId)}/folders`,
        { provider: providerId },
      );
      return (res?.folders ?? []).map((f) => ({
        id: f.id ?? f.name,
        name: f.name,
        specialUse: f.special_use,
        unreadCount: f.unread_count ?? 0,
        totalCount: f.total_count ?? 0,
      }));
    },
    async listMessages(accountId, params) {
      const res = await callCapability<{
        messages?: RawMessageSummary[];
        total?: number;
        next_cursor?: string;
      }>(
        MAIL_SOURCE_CAP,
        `/accounts/${encodeURIComponent(accountId)}/messages`,
        {
          provider: providerId,
          query: {
            folder: params.folder,
            q: params.q,
            cursor: params.cursor,
            limit: params.limit,
            offset: params.offset,
            refresh: params.refresh ? 1 : undefined,
          },
        },
      );
      return {
        messages: (res?.messages ?? []).map((m) =>
          mapSummary(providerId, accountId, m),
        ),
        total: res?.total ?? 0,
        nextCursor: res?.next_cursor,
      };
    },
    async getUnifiedMessages(params) {
      const res = await callCapability<{
        messages?: RawMessageSummary[];
        total?: number;
        has_more?: boolean;
      }>(MAIL_SOURCE_CAP, "/unified-inbox", {
        provider: providerId,
        query: {
          q: params.q,
          unread_only: params.unreadOnly ? 1 : undefined,
          starred_only: params.starredOnly ? 1 : undefined,
          limit: params.limit,
          offset: params.offset,
        },
      });
      return {
        messages: (res?.messages ?? []).map((m) =>
          mapSummary(providerId, m.account_id ?? "", m),
        ),
        total: res?.total ?? 0,
        hasMore: res?.has_more,
      };
    },
    async getMessage(accountId, msgId): Promise<MailSourceMessageDetail> {
      const res = await callCapability<
        { message?: RawMessageDetail } & RawMessageDetail
      >(
        MAIL_SOURCE_CAP,
        `/accounts/${encodeURIComponent(accountId)}/messages/${encodeURIComponent(msgId)}`,
        { provider: providerId },
      );
      const m = res?.message ?? res;
      return {
        ...mapSummary(providerId, accountId, m),
        cc: m.cc,
        bcc: m.bcc,
        textBody: m.text_body,
        htmlBody: m.html_body,
        attachments: (m.attachments ?? []).map((att) => ({
          partId: att.part_id,
          filename: att.filename,
          contentType: att.content_type,
          sizeBytes: att.size_bytes,
        })),
      };
    },
    getAttachmentUrl(accountId, msgId, partId) {
      return buildCapabilityUrl(
        MAIL_SOURCE_CAP,
        `/accounts/${encodeURIComponent(accountId)}/messages/${encodeURIComponent(msgId)}/attachments/${encodeURIComponent(partId)}`,
        { provider: providerId },
      );
    },
    async markRead(accountId, ids, read) {
      await callCapability(
        MAIL_SOURCE_CAP,
        `/accounts/${encodeURIComponent(accountId)}/messages/read`,
        {
          method: "POST",
          provider: providerId,
          body: { ids, read },
        },
      );
    },
    async markStarred(accountId, ids, starred) {
      await callCapability(
        MAIL_SOURCE_CAP,
        `/accounts/${encodeURIComponent(accountId)}/messages/star`,
        {
          method: "POST",
          provider: providerId,
          body: { ids, starred },
        },
      );
    },
    async deleteMessages(accountId, ids) {
      await callCapability(
        MAIL_SOURCE_CAP,
        `/accounts/${encodeURIComponent(accountId)}/messages/delete`,
        {
          method: "POST",
          provider: providerId,
          body: { ids },
        },
      );
    },
    async syncAccount(accountId) {
      return callCapability<{ ok: boolean; synced?: number; error?: string }>(
        MAIL_SOURCE_CAP,
        `/accounts/${encodeURIComponent(accountId)}/sync`,
        { method: "POST", provider: providerId },
      );
    },
    async sendMessage(accountId, payload: MailSourceSendPayload) {
      await callCapability(
        MAIL_SOURCE_CAP,
        `/accounts/${encodeURIComponent(accountId)}/send`,
        {
          method: "POST",
          provider: providerId,
          body: {
            from: payload.from,
            to: payload.to,
            cc: payload.cc,
            bcc: payload.bcc,
            subject: payload.subject,
            text_body: payload.textBody,
            html_body: payload.htmlBody,
            in_reply_to: payload.inReplyTo,
            attachments: payload.attachments?.map((a) => ({
              filename: a.filename,
              content_type: a.contentType,
              content_base64: a.contentBase64,
            })),
          },
        },
      );
    },
  };
}

export function useMailSources(): {
  providers: string[];
  sources: WebmailMailSourceContribution[];
} {
  const workspaceTheme = useWorkspaceTheme();
  const providers = getCapabilityProviders(
    workspaceTheme?.capabilities,
    MAIL_SOURCE_CAP,
  );
  const key = providers.join(",");
  const sources = useMemo(
    () => providers.map((id) => createCapabilityMailSource(id)),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [key],
  );
  return { providers, sources };
}
