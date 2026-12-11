import { render, screen, cleanup } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import * as mailboxApi from "@/features/webmail/mailbox-api";
import { WebmailNextEntry } from "./webmail-next-entry";
import {
  mailListQueryKey,
  MAIL_LIST_PAGE_SIZE,
  prefetchMailList,
} from "./prefetch";

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (k: string) => k,
    i18n: { language: "en", resolvedLanguage: "en" },
  }),
}));

vi.mock("@/app/theme-provider", () => ({
  useThemeMode: () => ({
    mode: "light",
    resolvedTheme: "light",
    setMode: vi.fn(),
  }),
  ThemeProvider: ({ children }: { children: React.ReactNode }) => children,
}));

vi.mock("@/components/account-menu", () => ({ AccountMenu: () => null }));

vi.mock("@/features/webmail/mailbox-api", async (importOriginal) => {
  const actual = await importOriginal<typeof mailboxApi>();
  return {
    ...actual,
    listFolders: vi.fn(),
    listMessages: vi.fn(),
    getMessage: vi.fn(),
    getMailboxSettings: vi.fn(),
    getMailboxRules: vi.fn(),
    getMailboxQuota: vi.fn(),
    listScheduledSends: vi.fn(),
    hasMailboxSession: vi.fn(),
    getMailboxAddress: vi.fn(),
  };
});

const PAGE = {
  messages: [
    {
      uid: 301,
      subject: "Prefetched subject",
      from: [{ name: "Sender", email: "sender@example.com" }],
      date: "2026-11-06T10:00:00Z",
      flags: ["\\Seen"],
      size: 1024,
    },
  ],
  total: 1,
  limit: 50,
  offset: 0,
  uid_validity: 7,
};

const newClient = () =>
  new QueryClient({ defaultOptions: { queries: { retry: false } } });

describe("prefetchMailList", () => {
  beforeEach(() => {
    vi.mocked(mailboxApi.hasMailboxSession).mockReturnValue(true);
    vi.mocked(mailboxApi.getMailboxAddress).mockReturnValue("Me@Example.com");
    vi.mocked(mailboxApi.listMessages).mockResolvedValue(PAGE as never);
    vi.mocked(mailboxApi.listFolders).mockResolvedValue({
      folders: [{ name: "Inbox", name_enc: "INBOX", delimiter: "/" }],
    });
    vi.mocked(mailboxApi.getMailboxQuota).mockRejectedValue(new Error("q"));
    vi.mocked(mailboxApi.getMailboxSettings).mockResolvedValue({
      preferences: {},
    } as never);
    vi.mocked(mailboxApi.getMailboxRules).mockResolvedValue({
      rules: {},
      version: 1,
    } as never);
    vi.mocked(mailboxApi.listScheduledSends).mockResolvedValue({ items: [] });
  });
  afterEach(() => {
    cleanup();
    vi.clearAllMocks();
  });

  it("builds the workbench list key (folder, sort, order, query, scope)", () => {
    expect(
      mailListQueryKey({
        folder: "INBOX",
        sortKey: "date",
        sortOrder: "desc",
        query: "",
        isCrossFolder: false,
        mailboxScope: "me@example.com",
      }),
    ).toEqual([
      "webmail",
      "messages",
      "INBOX",
      "date",
      "desc",
      "",
      false,
      "me@example.com",
    ]);
    expect(
      mailListQueryKey({
        folder: "INBOX",
        sortKey: "date",
        sortOrder: "desc",
        query: "x",
        isCrossFolder: true,
        mailboxScope: "",
      })[2],
    ).toBe("cross-folder");
  });

  it("requests the default INBOX page once and caches it under the key", async () => {
    const client = newClient();
    await Promise.all([prefetchMailList(client), prefetchMailList(client)]);
    await prefetchMailList(client); // fresh → no refetch
    expect(mailboxApi.listMessages).toHaveBeenCalledTimes(1);
    expect(mailboxApi.listMessages).toHaveBeenCalledWith(
      "INBOX",
      {
        limit: MAIL_LIST_PAGE_SIZE,
        cursor: undefined,
        conversations: true,
        sort: "date",
        order: "desc",
        q: "",
        thread: true,
      },
      expect.anything(),
    );
    const data = client.getQueryData(
      mailListQueryKey({
        folder: "INBOX",
        sortKey: "date",
        sortOrder: "desc",
        query: "",
        isCrossFolder: false,
        mailboxScope: "me@example.com",
      }),
    );
    expect(data).toBeTruthy();
  });

  it("does nothing without a mailbox session and never throws on failure", async () => {
    vi.mocked(mailboxApi.hasMailboxSession).mockReturnValue(false);
    const client = newClient();
    await prefetchMailList(client);
    expect(mailboxApi.listMessages).not.toHaveBeenCalled();

    vi.mocked(mailboxApi.hasMailboxSession).mockReturnValue(true);
    vi.mocked(mailboxApi.listMessages).mockRejectedValue(new Error("boom"));
    await expect(prefetchMailList(client)).resolves.toBeUndefined();
  });

  it("is joined by the workbench: one request, rows rendered from the prefetched page", async () => {
    const client = newClient();
    await prefetchMailList(client);
    expect(mailboxApi.listMessages).toHaveBeenCalledTimes(1);
    render(
      <QueryClientProvider client={client}>
        <MemoryRouter initialEntries={["/workspace/mail"]}>
          <WebmailNextEntry />
        </MemoryRouter>
      </QueryClientProvider>,
    );
    await screen.findByTestId("mail-row-301");
    expect(mailboxApi.listMessages).toHaveBeenCalledTimes(1);
  });

  it("entry render starts the list request before the workbench effects", async () => {
    const client = newClient();
    render(
      <QueryClientProvider client={client}>
        <MemoryRouter initialEntries={["/workspace/mail"]}>
          <WebmailNextEntry />
        </MemoryRouter>
      </QueryClientProvider>,
    );
    await screen.findByTestId("mail-row-301");
    // Entry prefetch + workbench subscription share ONE in-flight request.
    expect(mailboxApi.listMessages).toHaveBeenCalledTimes(1);
  });
});
