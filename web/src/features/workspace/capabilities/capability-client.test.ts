import { describe, expect, it, vi, beforeEach } from "vitest";
import {
  buildCapabilityUrl,
  getCapabilityProviders,
} from "./capability-client";
import { createCapabilityMailSource } from "./mail-source-client";

const mockMailboxRequest = vi.fn();

vi.mock("@/features/webmail/mailbox-api", () => ({
  mailboxRequest: (...args: unknown[]) => mockMailboxRequest(...args),
}));

describe("capability-client & mail-source-client", () => {
  beforeEach(() => {
    mockMailboxRequest.mockReset();
  });

  it("builds capability URLs with provider and query parameters", () => {
    expect(
      buildCapabilityUrl("mail.source@1", "/accounts/acc-1/messages", {
        provider: "imap-sync",
        query: { folder: "INBOX", limit: 25, empty: undefined },
      }),
    ).toBe(
      "/api/v1/mailbox/capabilities/mail.source%401/accounts/acc-1/messages?provider=imap-sync&folder=INBOX&limit=25",
    );
  });

  it("extracts providers list safely from capabilities map", () => {
    expect(
      getCapabilityProviders(
        { "mail.source@1": ["p1", "p2"], "ai.assistant@1": ["ai-1"] },
        "mail.source@1",
      ),
    ).toEqual(["p1", "p2"]);
    expect(getCapabilityProviders(undefined, "mail.source@1")).toEqual([]);
  });

  it("maps accounts, folders, and unified inbox via mail.source@1", async () => {
    mockMailboxRequest
      .mockResolvedValueOnce({
        accounts: [
          {
            id: "ext-1",
            email: "user@gmail.com",
            display_name: "Personal Gmail",
            provider: "gmail",
            auth_status: "ok",
          },
        ],
      })
      .mockResolvedValueOnce({
        folders: [
          { id: "INBOX", name: "Inbox", unread_count: 3, total_count: 10 },
        ],
      })
      .mockResolvedValueOnce({
        messages: [
          {
            account_id: "ext-1",
            account_email: "user@gmail.com",
            id: "msg-1",
            subject: "Hello External",
            read: false,
            starred: true,
            has_attachments: false,
            sort_unix: 1700000000,
          },
        ],
        total: 1,
        has_more: false,
      });

    const src = createCapabilityMailSource("ext-provider");
    const accounts = await src.listAccounts();
    expect(accounts).toHaveLength(1);
    expect(accounts[0]).toMatchObject({
      id: "ext-1",
      sourceId: "ext-provider",
      email: "user@gmail.com",
      authStatus: "ok",
    });

    const folders = await src.listFolders("ext-1");
    expect(folders).toEqual([
      {
        id: "INBOX",
        name: "Inbox",
        specialUse: undefined,
        unreadCount: 3,
        totalCount: 10,
      },
    ]);

    const unified = await src.getUnifiedMessages?.({ limit: 20 });
    expect(unified?.messages[0]).toMatchObject({
      accountId: "ext-1",
      sourceId: "ext-provider",
      subject: "Hello External",
      starred: true,
    });
  });
});
