import { createElement, lazy, Suspense } from "react";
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
  completeMailSourceOAuth,
  deleteMailSourceMessages,
  getMailSourceAttachmentUrl,
  getMailSourceMessage,
  getMailSourceStatus,
  getUnifiedMailSourceInbox,
  listMailSourceAccounts,
  listMailSourceFolders,
  listMailSourceMessages,
  MAIL_SOURCE_CAPABILITY,
  markMailSourceRead,
  markMailSourceStarred,
  resolveMailSourceAuthStatus,
  sendMailSourceMessage,
  syncMailSourceAccount,
  type MailSourceApiAccount,
  type MailSourceApiMessageSummary,
} from "./api";
const LazyMailSourceAccountsSection = lazy(() =>
  import("./settings-section").then((m) => ({
    default: m.MailSourceAccountsSection,
  })),
);

const EXTENSION_ID = "mail-source";
const SOURCE_ID = "mail-source";
const SETTINGS_TAB_ID = "external_accounts";

let oauthHandled = false;

function mapAccount(acct: MailSourceApiAccount): MailSourceAccount {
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
    authStatus: resolveMailSourceAuthStatus(acct),
    lastSyncUnix: acct.last_sync_unix,
    lastError: acct.last_error,
  };
}

function mapSummary(m: MailSourceApiMessageSummary): MailSourceMessageSummary {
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

export function registerMailSourceExtension(): void {
  registerWebmailExtension({
    pluginId: EXTENSION_ID,
    capability: MAIL_SOURCE_CAPABILITY,
    onMount: () => {
      if (oauthHandled || typeof window === "undefined") return;
      const params = new URLSearchParams(window.location.search);
      const pluginOAuthId = params.get("plugin_oauth_id");
      const oauthErr = params.get("error");
      const code = params.get("code");
      const state = params.get("state");
      if (!pluginOAuthId || (!oauthErr && (!code || !state))) return;

      oauthHandled = true;
      params.delete("plugin_oauth_id");
      params.delete("error");
      params.delete("code");
      params.delete("state");
      const nextSearch = params.toString();
      const cleanUrl = `${window.location.pathname}${nextSearch ? `?${nextSearch}` : ""}${window.location.hash}`;
      window.history.replaceState(window.history.state, "", cleanUrl);

      if (oauthErr) {
        console.error("[mail-source] OAuth error:", oauthErr);
        return;
      }
      if (!code || !state) return;

      void completeMailSourceOAuth(code, state, pluginOAuthId)
        .then(() => {
          window.dispatchEvent(
            new CustomEvent(WEBMAIL_EXTENSIONS_REFRESH_EVENT),
          );
        })
        .catch((err: unknown) => {
          console.error("[mail-source] OAuth callback failed:", err);
        });
    },
    settingsTabs: [
      {
        id: SETTINGS_TAB_ID,
        labelKey: "webmail_next.external_mail.nav_label",
        fallbackLabel: "External Mail",
        iconName: "mail-plus",
        isVisible: async () => {
          const st = await getMailSourceStatus().catch(() => ({
            enabled: false,
            allow_user_binding: false,
          }));
          return Boolean(st.enabled && st.allow_user_binding);
        },
        render: () =>
          createElement(
            Suspense,
            { fallback: null },
            createElement(LazyMailSourceAccountsSection),
          ),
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
          const st = await getMailSourceStatus().catch(() => ({
            enabled: false,
            allow_user_binding: false,
          }));
          return Boolean(st.enabled && st.allow_user_binding);
        },
        listAccounts: async () => {
          const list = await listMailSourceAccounts();
          return list.map(mapAccount);
        },
        listFolders: async (accountId) => {
          const folders = await listMailSourceFolders(accountId);
          return folders.map((f) => ({
            id: f.id,
            name: f.name,
            specialUse: f.special_use,
            unreadCount: f.unread_count,
            totalCount: f.total_count,
          }));
        },
        listMessages: async (accountId, params) => {
          const res = await listMailSourceMessages(accountId, {
            folder: params.folder,
            q: params.q,
            cursor: params.cursor,
            limit: params.limit,
            offset: params.offset,
            refresh: params.refresh,
          });
          return {
            messages: res.messages.map((m) =>
              mapSummary({ ...m, account_id: m.account_id || accountId }),
            ),
            total: res.total,
            nextCursor: res.next_cursor,
          };
        },
        getUnifiedMessages: async (params) => {
          const res = await getUnifiedMailSourceInbox({
            q: params.q,
            unread_only: params.unreadOnly,
            starred_only: params.starredOnly,
            limit: params.limit,
            offset: params.offset,
          });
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
        getMessage: async (
          accountId,
          msgId,
        ): Promise<MailSourceMessageDetail> => {
          const res = await getMailSourceMessage(accountId, msgId);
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
        getAttachmentUrl: getMailSourceAttachmentUrl,
        markRead: markMailSourceRead,
        markStarred: markMailSourceStarred,
        deleteMessages: deleteMailSourceMessages,
        syncAccount: syncMailSourceAccount,
        sendMessage: async (accountId, payload) => {
          await sendMailSourceMessage(accountId, {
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

registerMailSourceExtension();
