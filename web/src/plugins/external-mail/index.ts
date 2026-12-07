import { createElement } from "react";
import {
  registerWebmailExtension,
  WEBMAIL_EXTENSIONS_REFRESH_EVENT,
} from "@/features/webmail-next/extensions/registry";
import type {
  MailSourceAccount,
  MailSourceMessageDetail,
  MailSourceMessageSummary,
} from "@/features/webmail-next/extensions/types";
import {
  completeExternalOAuth,
  deleteExternalMessages,
  getExternalAttachmentUrl,
  getExternalMessage,
  getExternalStatus,
  getUnifiedExternalInbox,
  listExternalAccounts,
  listExternalFolders,
  listExternalMessages,
  markExternalRead,
  markExternalStarred,
  resolveExternalAuthStatus,
  sendExternalMessage,
  syncExternalAccount,
  type ExternalAccount,
  type ExternalMessageSummary,
} from "./api";
import { ExternalAccountsSection } from "./settings-section";

const PLUGIN_ID = "external-mail";
const SOURCE_ID = "external-mail";
const SETTINGS_TAB_ID = "external_accounts";

let oauthHandled = false;

function mapAccount(acct: ExternalAccount): MailSourceAccount {
  return {
    id: acct.id,
    sourceId: SOURCE_ID,
    email: acct.email,
    displayName: acct.display_name,
    providerLabel:
      acct.provider === "gmail"
        ? "Gmail"
        : acct.provider === "msgraph"
          ? "Microsoft"
          : acct.imap_host || "IMAP/SMTP",
    authStatus: resolveExternalAuthStatus(acct),
    lastSyncUnix: acct.last_sync_unix,
    lastError: acct.last_error,
  };
}

function mapSummary(m: ExternalMessageSummary): MailSourceMessageSummary {
  const dateStr = m.date || m.internal_date;
  const parsed = dateStr ? Date.parse(dateStr) : 0;
  return {
    accountId: m.account_id ?? "",
    sourceId: SOURCE_ID,
    accountEmail: m.account_email,
    id: m.provider_native_id,
    subject: m.subject,
    from: m.from,
    to: m.to,
    snippet: m.snippet,
    read: m.read,
    starred: Boolean(m.starred),
    hasAttachments: Boolean(m.has_attachments),
    date: dateStr,
    sortUnix: Number.isFinite(parsed) ? parsed : 0,
    messageId: m.message_id,
  };
}

export function registerExternalMailPlugin(): void {
  registerWebmailExtension({
    pluginId: PLUGIN_ID,
    onMount: () => {
      if (oauthHandled || typeof window === "undefined") return;
      const params = new URLSearchParams(window.location.search);
      const oauthErr = params.get("external_oauth_error");
      const code = params.get("external_oauth_code");
      const state = params.get("external_oauth_state");
      if (!oauthErr && (!code || !state)) return;

      oauthHandled = true;
      params.delete("external_oauth_error");
      params.delete("external_oauth_code");
      params.delete("external_oauth_state");
      const nextSearch = params.toString();
      const cleanUrl = `${window.location.pathname}${nextSearch ? `?${nextSearch}` : ""}${window.location.hash}`;
      window.history.replaceState(window.history.state, "", cleanUrl);

      if (oauthErr) {
        console.error("[external-mail] OAuth error:", oauthErr);
        return;
      }
      if (!code || !state) return;

      void completeExternalOAuth(code, state)
        .then(() => {
          window.dispatchEvent(new CustomEvent(WEBMAIL_EXTENSIONS_REFRESH_EVENT));
        })
        .catch((err: unknown) => {
          console.error("[external-mail] OAuth callback failed:", err);
        });
    },
    settingsTabs: [
      {
        id: SETTINGS_TAB_ID,
        labelKey: "webmail_next.external_mail.nav_label",
        fallbackLabel: "External Mail",
        iconName: "mail-plus",
        isVisible: async () => {
          const st = await getExternalStatus().catch(() => ({
            enabled: false,
            allow_user_binding: false,
          }));
          return Boolean(st.enabled && st.allow_user_binding);
        },
        render: () => createElement(ExternalAccountsSection),
      },
    ],
    mailSources: [
      {
        id: SOURCE_ID,
        labelKey: "webmail_next.external_mail.sidebar_title",
        fallbackLabel: "External Mail",
        supportsComposeFrom: true,
        settingsTabId: SETTINGS_TAB_ID,
        canAddAccount: async () => {
          const st = await getExternalStatus().catch(() => ({
            enabled: false,
            allow_user_binding: false,
          }));
          return Boolean(st.enabled && st.allow_user_binding);
        },
        listAccounts: async () => {
          const list = await listExternalAccounts();
          return list.map(mapAccount);
        },
        listFolders: async (accountId) => {
          const folders = await listExternalFolders(accountId);
          return folders.map((f) => ({
            id: f.id,
            name: f.name,
            unreadCount: f.unread_count,
            totalCount: f.total_count,
          }));
        },
        listMessages: async (accountId, params) => {
          const res = await listExternalMessages(accountId, params);
          return {
            messages: res.messages.map((m) =>
              mapSummary({ ...m, account_id: m.account_id || accountId }),
            ),
            total: res.total,
          };
        },
        getUnifiedMessages: async (params) => {
          const res = await getUnifiedExternalInbox(params);
          return {
            messages: res.messages.map((m) => {
              const mapped = mapSummary(m);
              if (m.sort_unix) mapped.sortUnix = m.sort_unix * 1000;
              return mapped;
            }),
            total: res.total,
            hasMore: res.has_more,
          };
        },
        getMessage: async (accountId, msgId): Promise<MailSourceMessageDetail> => {
          const res = await getExternalMessage(accountId, msgId);
          const d = res.message;
          return {
            ...mapSummary({ ...d, account_id: d.account_id || accountId }),
            cc: d.cc,
            bcc: d.bcc,
            textBody: d.text_body,
            htmlBody: d.html_body,
            attachments: (d.attachments ?? []).map((att) => ({
              partId: att.part_id,
              filename: att.filename,
              contentType: att.content_type,
              sizeBytes: att.size_bytes,
            })),
          };
        },
        getAttachmentUrl: getExternalAttachmentUrl,
        markRead: markExternalRead,
        markStarred: markExternalStarred,
        deleteMessages: deleteExternalMessages,
        syncAccount: syncExternalAccount,
        sendMessage: async (accountId, payload) => {
          await sendExternalMessage(accountId, {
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
              content_b64: a.contentBase64,
            })),
          });
        },
      },
    ],
  });
}

registerExternalMailPlugin();
